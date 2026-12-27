package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// A model mapping can hide the original model's Responses requirement. Chat
// Completions has no equivalent for video references, file_id videos, or their
// replay items.
func hasResponsesVideoInput(tools []apicompat.ResponsesTool, input json.RawMessage) bool {
	for _, tool := range tools {
		if strings.TrimSpace(tool.Type) == "video_read" {
			return true
		}
	}
	items := parseRawJSONView(input)
	if !items.IsArray() {
		return false
	}
	found := false
	items.ForEach(func(_, item gjson.Result) bool {
		typ := strings.TrimSpace(item.Get("type").String())
		if isCodexVideoCallItemType(typ) || typ == "input_video_reference" ||
			(typ == "input_video" && strings.TrimSpace(item.Get("file_id").String()) != "") {
			found = true
			return false
		}
		if content := item.Get("content"); content.IsArray() {
			content.ForEach(func(_, part gjson.Result) bool {
				pt := strings.TrimSpace(part.Get("type").String())
				if pt == "input_video_reference" ||
					(pt == "input_video" && strings.TrimSpace(part.Get("file_id").String()) != "") {
					found = true
					return false
				}
				return true
			})
		}
		return !found
	})
	return found
}

func isResponsesAudioPartChatIncompatible(part gjson.Result) bool {
	if strings.TrimSpace(part.Get("type").String()) != "input_audio" {
		return false
	}
	if strings.TrimSpace(part.Get("file_id").String()) != "" {
		return true
	}
	audioURLField := part.Get("audio_url")
	if !audioURLField.Exists() {
		return false
	}
	audioURL := strings.TrimSpace(audioURLField.String())
	if audioURLField.IsObject() {
		audioURL = strings.TrimSpace(audioURLField.Get("url").String())
	}
	if audioURL == "" {
		return false
	}
	_, _, ok := apicompat.ParseAudioDataURI(audioURL)
	return !ok
}

func hasResponsesUnsupportedAudioInput(input json.RawMessage) bool {
	items := parseRawJSONView(input)
	if !items.IsArray() {
		return false
	}
	found := false
	items.ForEach(func(_, item gjson.Result) bool {
		if isResponsesAudioPartChatIncompatible(item) {
			found = true
			return false
		}
		if content := item.Get("content"); content.IsArray() {
			content.ForEach(func(_, part gjson.Result) bool {
				if isResponsesAudioPartChatIncompatible(part) {
					found = true
					return false
				}
				return true
			})
		}
		return !found
	})
	return found
}

func hasResponsesPersistentOrClockInput(tools []apicompat.ResponsesTool, req *apicompat.ResponsesRequest, body []byte) bool {
	for _, tool := range tools {
		if strings.TrimSpace(tool.Type) == "clock" {
			return true
		}
	}
	if req != nil && req.Background != nil && *req.Background {
		return true
	}
	if p := gjson.GetBytes(body, "reasoning.experimental.persistent"); p.Exists() && p.Type != gjson.Null {
		return true
	}
	if req != nil {
		items := parseRawJSONView(req.Input)
		if items.IsArray() {
			found := false
			items.ForEach(func(_, item gjson.Result) bool {
				if strings.TrimSpace(item.Get("type").String()) == "configuration_update" {
					found = true
					return false
				}
				return true
			})
			if found {
				return true
			}
		}
	}
	return false
}

// forwardResponsesViaRawChatCompletions serves /v1/responses clients through an
// upstream that only supports /v1/chat/completions.
func (s *OpenAIGatewayService) forwardResponsesViaRawChatCompletions(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
) (*OpenAIForwardResult, error) {
	startTime := time.Now()
	SetActualOpenAIUpstreamEndpoint(c, "/v1/chat/completions")
	body = normalizeDeepSeekResponsesRequestBody(account, body)

	var responsesReq apicompat.ResponsesRequest
	if err := json.Unmarshal(body, &responsesReq); err != nil {
		writeOpenAIResponsesFallbackError(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return nil, fmt.Errorf("parse responses request: %w", err)
	}
	if responsesReq.MaxOutputTokens == nil {
		responsesReq.MaxOutputTokens = fallbackResponsesMaxOutputTokens(body)
	}
	originalModel := strings.TrimSpace(responsesReq.Model)
	if originalModel == "" {
		writeOpenAIResponsesFallbackError(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return nil, fmt.Errorf("missing model in request")
	}

	clientStream := responsesReq.Stream
	// custom 工具（如 codex 的 exec）降级为 function 工具转发，回程需按名字还原为
	// custom_tool_call 项，先记下名字集合；tool_search 工具同理，回程还原为
	// tool_search_call 项；namespace 子工具（如 MCP 工具）摊平转发，回程按映射还原
	// 为带 namespace 字段的 function_call 项。
	effectiveTools, err := apicompat.EffectiveResponsesTools(&responsesReq)
	if err != nil {
		writeOpenAIResponsesFallbackError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, fmt.Errorf("resolve responses tools: %w", err)
	}
	customTools := apicompat.CustomToolNames(effectiveTools)
	functionTools := apicompat.FunctionToolNames(effectiveTools)
	toolSearch := apicompat.HasToolSearchTool(effectiveTools)
	namespaceTools := apicompat.NamespaceToolNames(effectiveTools)
	localShellTools := apicompat.LocalShellToolNames(effectiveTools)

	// Resolve the upstream model and reject a local capability mismatch before the
	// lossy Responses→Chat conversion. A managed gateway returns a request-scoped
	// failover error so another, Responses-capable account can answer; only a
	// direct/single-account caller (no selector) gets the committed 400.
	billingModel := resolveOpenAIForwardModel(account, originalModel, "")
	upstreamModel := normalizeOpenAIModelForUpstream(account, billingModel)
	if err := validateGPT61SolCompatRequest(body, upstreamModel); err != nil {
		writeOpenAIResponsesFallbackError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, err
	}
	if err := prevalidateKimiResponsesMediaBeforeConversion(account, upstreamModel, body); err != nil {
		writeKimiMediaValidationError(c, kimiMediaEndpointResponses, err)
		return nil, err
	}
	unsupportedFeature := ""
	switch {
	case hasResponsesVideoInput(effectiveTools, responsesReq.Input):
		unsupportedFeature = "video input"
	case hasResponsesUnsupportedAudioInput(responsesReq.Input):
		unsupportedFeature = "audio input"
	case hasResponsesPersistentOrClockInput(effectiveTools, &responsesReq, body):
		unsupportedFeature = "persistent mode"
	case openai.RequiresResponsesForToolCalls(upstreamModel) && len(effectiveTools) > 0:
		unsupportedFeature = "tool calls"
	}
	if unsupportedFeature != "" {
		if s.accountRepo != nil {
			return nil, newOpenAIResponsesFeatureUnsupportedFailoverError(upstreamModel, unsupportedFeature)
		}
		err := fmt.Errorf("%s", openAIResponsesFeatureUnsupportedMessage(upstreamModel, unsupportedFeature))
		writeOpenAIResponsesFallbackError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, err
	}

	// 自愈回写：历史里带明文 summary 的 reasoning item 刷新进缓存，覆盖 Redis
	// 被 flush / 跨实例漂移后同 id 的 encrypted-only 副本无法再取明文的情况。
	s.recacheReasoningItemsFromInput(responsesReq.Input)

	chatReq, err := apicompat.ResponsesToChatCompletionsRequestWithOptions(&responsesReq, &apicompat.ResponsesToChatOptions{
		ReasoningContentByID:       s.reasoningContentByID,
		PreserveThinkingSwitch:     account.Platform == PlatformDeepseek,
		PreserveSafetyCheck:        account.Platform == PlatformDeepseek,
		PreservePromptCacheOptions: account.Platform == PlatformKimi,
		UseMaxTokens:               account.Platform == PlatformDeepseek || isDeepSeekModelID(upstreamModel),
	})
	if err != nil {
		writeOpenAIResponsesFallbackError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, fmt.Errorf("convert responses to chat completions: %w", err)
	}

	reasoningEffort := extractOpenAIReasoningEffortFromBody(c, body, upstreamModel, billingModel, originalModel)
	// 国产模型默认 effort 补充：需要 mappedModel 判定，推迟到 billingModel 算出之后。
	reasoningEffort = ApplyThinkingEnabledFallback(reasoningEffort, body, billingModel)
	chatReq.Model = upstreamModel
	if openai.GPT62ModelID(upstreamModel) != "" || openai.GPT63ModelID(upstreamModel) != "" {
		chatReq.Temperature = nil
		chatReq.TopP = nil
	}
	if clientStream {
		chatReq.StreamOptions = &apicompat.ChatStreamOptions{IncludeUsage: true}
	}

	chatBody, err := json.Marshal(chatReq)
	if err != nil {
		return nil, fmt.Errorf("marshal chat completions fallback request: %w", err)
	}
	chatBody, err = s.applyOpenAIFastPolicyToBody(ctx, account, upstreamModel, chatBody)
	if err != nil {
		var blocked *OpenAIFastBlockedError
		if errors.As(err, &blocked) {
			writeOpenAIFastPolicyBlockedResponse(c, blocked)
		}
		return nil, err
	}
	// /v1/responses 降级到 raw CC 的出站与 forwardAsRawChatCompletions 共用同一个
	// 独立 Ollama Cloud token 钩子；chatReq.Model 已是模型映射后的 upstreamModel。
	chatBody = clampOllamaCloudUpstreamMaxTokens(account, chatBody)
	if inlinedBody, inlined, inlineErr := inlineKimiMediaURLsForRequest(ctx, c, account, upstreamModel, chatBody, kimiMediaEndpointChatCompletions, s.cfg); inlineErr != nil {
		writeKimiMediaValidationError(c, kimiMediaEndpointResponses, inlineErr)
		return nil, inlineErr
	} else if inlined {
		chatBody = inlinedBody
	}
	// Keep the final outbound tier for usage-time reconciliation. A policy
	// filter that removes the field therefore leaves this nil.
	serviceTier := extractOpenAIServiceTierFromBody(c, chatBody)

	logger.L().Debug("openai responses: forwarding via raw chat completions",
		zap.Int64("account_id", account.ID),
		zap.String("original_model", originalModel),
		zap.String("billing_model", billingModel),
		zap.String("upstream_model", upstreamModel),
		zap.Bool("stream", clientStream),
	)
	SetOpsUpstreamModel(c, upstreamModel)

	// Build and send upstream request via the shared CC pipeline
	apiKey, targetURL, err := s.resolveCCFallbackTarget(account)
	if err != nil {
		return nil, err
	}
	clientCtx := openAIClientContext(ctx, c)
	resp, err := s.sendCCUpstreamRequest(ctx, c, account, targetURL, chatBody, clientStream, apiKey, account.GetOpenAIUserAgent(), "")
	if err != nil {
		if clientErr := openAIClientErr(clientCtx); clientErr != nil {
			if errors.Is(err, errOpenAIRequestNotSent) {
				return nil, clientErr
			}
			return newClientGoneOpenAIForwardResultForProtocol(
				c, account, body, originalModel, billingModel, upstreamModel, reasoningEffort, clientStream, startTime, incompleteProtocolOpenAIResponses,
			), clientErr
		}
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		if clientErr := openAIClientErr(clientCtx); clientErr != nil {
			return nil, clientErr
		}
		respBody, upstreamMsg, readErr := s.readOpenAIUpstreamErrorWithError(resp)
		if errors.Is(readErr, errOpenAIUpstreamWaitLimit) {
			return s.openAIStreamSilenceHTTPError(c, resp, respBody, readErr, originalModel, billingModel, upstreamModel, clientStream, startTime)
		}
		if clientErr := openAIClientErr(clientCtx); clientErr != nil {
			return nil, clientErr
		}
		if foErr := s.failoverOpenAIUpstreamHTTPError(ctx, c, account, resp, respBody, upstreamMsg, upstreamModel, billingModel); foErr != nil {
			return nil, foErr
		}
		stashDeepSeekSafetyRequestMeta(c, deepSeekSafetyRequestMeta{
			RequestBody:      firstNonEmptyBytes(takeDeepSeekSafetySentBody(c), chatBody),
			OriginalModel:    originalModel,
			BillingModel:     billingModel,
			UpstreamModel:    upstreamModel,
			UpstreamEndpoint: "/v1/chat/completions",
			Stream:           clientStream,
			StartTime:        startTime,
			ReasoningEffort:  reasoningEffort,
			ServiceTier:      resolvedOpenAIUpstreamServiceTier(c, serviceTier),
		})
		return s.handleErrorResponse(ctx, resp, c, account, chatBody, billingModel)
	}

	// Keep the client's Responses body: a request that ends without a usage report is
	// billed for the input it really sent (see applyCompatIncompleteUsage). Pass
	// upstreamModel/billingModel ahead of the client alias for 2M cap-hit lookups.
	stashCompatUpstreamRequestBodyForProtocol(c, account, body, incompleteProtocolOpenAIResponses, upstreamModel, billingModel)
	if clientStream {
		ctx, releaseFallback := PushServiceRequestBodyRelease(ctx, c, func(_ *Account) {
			body = nil
			chatBody = nil
		})
		defer releaseFallback()
		TriggerRequestBodyRelease(ctx, c, account)
		return s.streamChatCompletionsAsResponsesWithAccount(c, resp, account, originalModel, customTools, functionTools, toolSearch, namespaceTools, localShellTools, billingModel, upstreamModel, reasoningEffort, serviceTier, startTime)
	}
	return s.bufferChatCompletionsAsResponses(c, resp, originalModel, customTools, functionTools, toolSearch, namespaceTools, localShellTools, billingModel, upstreamModel, reasoningEffort, serviceTier, startTime)
}

func (s *OpenAIGatewayService) bufferChatCompletionsAsResponses(
	c *gin.Context,
	resp *http.Response,
	originalModel string,
	customTools map[string]bool,
	functionTools map[string]bool,
	toolSearch bool,
	namespaceTools map[string]apicompat.NamespacedToolName,
	localShellTools map[string]bool,
	billingModel string,
	upstreamModel string,
	reasoningEffort *string,
	serviceTier *string,
	startTime time.Time,
) (*OpenAIForwardResult, error) {
	requestID := resp.Header.Get("x-request-id")
	// The client leaving closes the upstream at once, which fails the read below. The
	// request was dispatched and accepted, so its input is still billed from an estimate.
	watch := newCompatClientWatch(c, resp.Body)
	defer watch.Stop()
	ccResp, usage, nonBillableUpstreamError, err := s.readCCUpstreamJSONResponse(c, watch.wrapResponse(resp), func(c *gin.Context, status int, errType, message string) {
		if !watch.Gone() {
			writeOpenAIResponsesFallbackError(c, status, errType, message)
		}
	})
	if err != nil && ccResp == nil {
		if errors.Is(err, errOpenAIUpstreamWaitLimit) {
			return openAIStreamSilenceResult(resp, usage, originalModel, billingModel, upstreamModel, false, startTime), err
		}
		if watch.Gone() && errors.Is(err, context.Canceled) {
			base := &OpenAIForwardResult{
				RequestID:                   requestID,
				UpstreamHeaders:             resp.Header,
				Model:                       originalModel,
				BillingModel:                billingModel,
				UpstreamModel:               upstreamModel,
				ReasoningEffort:             reasoningEffort,
				UpstreamResponseServiceTier: observedUpstreamResponseServiceTier(c),
				ServiceTier:                 resolvedOpenAIUpstreamServiceTier(c, serviceTier),
				Stream:                      false,
				Duration:                    time.Since(startTime),
				ImageCountUnmeasured:        true,
			}
			if result := compatBufferedGoneResult(c, nil, "responses_chat_buffered", base, OpenAIUsage{}, nil, err); result != nil {
				return result, nil
			}
		}
		return nil, normalizeNonClientCancelError(err)
	}
	if err == nil {
		responsesResp := apicompat.ChatCompletionsResponseToResponsesWithLocalShell(ccResp, originalModel, customTools, functionTools, toolSearch, namespaceTools, localShellTools)
		s.cacheReasoningItemsFromOutput(responsesResp.Output)

		if s.responseHeaderFilter != nil {
			responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
		}
		c.JSON(http.StatusOK, responsesResp)
	}

	policyRefusal := false
	if ccResp != nil {
		for _, ch := range ccResp.Choices {
			if isOpenAIPolicyRefusalFinishReason(ch.FinishReason) {
				policyRefusal = true
				break
			}
		}
	}
	nonBillable := nonBillableUpstreamError || (resp != nil && resp.StatusCode >= http.StatusBadRequest)
	if !nonBillable {
		if policyRefusal {
			usage.Refusal = true
		}
		deliveredOut := 0
		if usage.OutputTokens == 0 && usage.ImageOutputTokens == 0 && ccResp != nil {
			if rawCC, mErr := json.Marshal(ccResp); mErr == nil {
				deliveredOut = estimateOpenAIChatNonStreamOutputTokens(rawCC)
			}
		}
		fillCompatDeliveredOutputAndZeroInput(c, &usage, deliveredOut, nil, upstreamModel, billingModel, originalModel)
	}
	return &OpenAIForwardResult{
		RequestID:                   requestID,
		UpstreamHeaders:             resp.Header,
		Usage:                       usage,
		NonBillableUpstreamError:    nonBillable,
		PolicyRefusalBilled:         policyRefusal || usage.Refusal,
		Model:                       originalModel,
		BillingModel:                billingModel,
		UpstreamModel:               upstreamModel,
		UpstreamEndpoint:            "/v1/chat/completions",
		ReasoningEffort:             reasoningEffort,
		UpstreamResponseServiceTier: observedUpstreamResponseServiceTier(c),
		ServiceTier:                 resolvedOpenAIUpstreamServiceTier(c, serviceTier),
		Stream:                      false,
		Duration:                    time.Since(startTime),
		ImageCountUnmeasured:        true,
	}, err
}

func (s *OpenAIGatewayService) streamChatCompletionsAsResponses(
	c *gin.Context,
	resp *http.Response,
	originalModel string,
	customTools map[string]bool,
	functionTools map[string]bool,
	toolSearch bool,
	namespaceTools map[string]apicompat.NamespacedToolName,
	localShellTools map[string]bool,
	billingModel string,
	upstreamModel string,
	reasoningEffort *string,
	serviceTier *string,
	startTime time.Time,
) (*OpenAIForwardResult, error) {
	return s.streamChatCompletionsAsResponsesWithAccount(c, resp, nil, originalModel, customTools, functionTools, toolSearch, namespaceTools, localShellTools, billingModel, upstreamModel, reasoningEffort, serviceTier, startTime)
}

func (s *OpenAIGatewayService) streamChatCompletionsAsResponsesWithAccount(
	c *gin.Context,
	resp *http.Response,
	account *Account,
	originalModel string,
	customTools map[string]bool,
	functionTools map[string]bool,
	toolSearch bool,
	namespaceTools map[string]apicompat.NamespacedToolName,
	localShellTools map[string]bool,
	billingModel string,
	upstreamModel string,
	reasoningEffort *string,
	serviceTier *string,
	startTime time.Time,
) (*OpenAIForwardResult, error) {
	requestID := resp.Header.Get("x-request-id")
	writeStreamHeaders := s.newStreamHeaderWriter(c, resp.Header)

	state := apicompat.NewChatCompletionsToResponsesStreamState(originalModel)
	state.CustomTools = customTools
	state.FunctionTools = functionTools
	state.ToolSearchDeclared = toolSearch
	state.NamespaceTools = namespaceTools
	state.LocalShellTools = localShellTools
	clientDisconnected := false

	// The client leaving (its request ends, or a write to it fails) closes the upstream
	// at once: the next read fails and the scan ends. Chunks already buffered are still
	// converted, so a usage chunk that had arrived keeps its real numbers; otherwise the
	// output tallied so far and the input sent are billed from an estimate.
	watch := newCompatClientWatch(c, resp.Body)
	defer watch.Stop()
	var tally compatChatTally
	policyRefusal := false
	directOutcome := newDirectStreamOutcome(context.Background(), c, resp)
	defer directOutcome.Finish()

	writeEvents := func(events []apicompat.ResponsesStreamEvent) {
		if clientDisconnected || len(events) == 0 {
			return
		}
		writeStreamHeaders()
		directOutcome.Enable()
		directOutcome.MarkOutputCommitted()
		for _, event := range events {
			directOutcome.ObserveResponsesEvent(&event)
			sse, err := apicompat.ResponsesEventToSSE(event)
			if err != nil {
				logger.L().Warn("openai responses chat fallback: failed to marshal stream event",
					zap.Error(err),
					zap.String("request_id", requestID),
				)
				continue
			}
			if _, err := fmt.Fprint(c.Writer, sse); err != nil {
				clientDisconnected = true
				watch.Disconnect()
				logger.L().Debug("openai responses chat fallback: client disconnected, upstream closed",
					zap.Error(err),
					zap.String("request_id", requestID),
				)
				return
			}
		}
		c.Writer.Flush()
	}

	// scanCCStream reads the body through the watch, which reports the read error that
	// closing it causes as a canceled context, as the shared scanner expects.
	scan := s.scanCCStreamWithAccount(c, watch.wrapResponse(resp), account, upstreamModel, "openai responses chat fallback", requestID, startTime, func(chunk *apicompat.ChatCompletionsChunk) {
		for _, ch := range chunk.Choices {
			if ch.FinishReason != nil && isOpenAIPolicyRefusalFinishReason(*ch.FinishReason) {
				policyRefusal = true
			}
		}
		tally.AddChunk(chunk)
		events := apicompat.ChatCompletionsChunkToResponsesEvents(chunk, state)
		s.cacheReasoningItemsFromEvents(events)
		writeEvents(events)
	})

	var upstreamErr error
	// A scan ended by the silence limit has already told the client and carries its
	// own error; writing the upstream-error frame as well would send two errors.
	// A mid-stream balance abort already delivered output and must never be waived
	// as a non-billable upstream error.
	if scan.NonBillableUpstreamError && !errors.Is(scan.Err, errOpenAIUpstreamWaitLimit) && !isBalanceHoldTopUpError(scan.Err) && !errors.Is(scan.Err, errOpenAISSEPanic) {
		directOutcome.MarkFailed()
		upstreamErr = writeCompatUpstreamStreamError(c, "responses", originalModel, scan.UpstreamError)
	}

	// The stream ended without [DONE] and the client is gone: nothing more will come.
	if gone := isGinClientStreamDisconnect(c, clientDisconnected, watch.Gone()); upstreamErr != nil || scan.Err != nil || (gone && !scan.SawDone) {
		nonBillable := scan.NonBillableUpstreamError || (resp != nil && resp.StatusCode >= http.StatusBadRequest)
		if isBalanceHoldTopUpError(scan.Err) && (resp == nil || resp.StatusCode < http.StatusBadRequest) {
			nonBillable = false
		}
		result := &OpenAIForwardResult{
			RequestID:                   requestID,
			UpstreamHeaders:             resp.Header,
			Usage:                       scan.Usage,
			NonBillableUpstreamError:    nonBillable,
			PolicyRefusalBilled:         policyRefusal || scan.Usage.Refusal,
			Model:                       originalModel,
			BillingModel:                billingModel,
			UpstreamModel:               upstreamModel,
			UpstreamEndpoint:            "/v1/chat/completions",
			ReasoningEffort:             reasoningEffort,
			UpstreamResponseServiceTier: observedUpstreamResponseServiceTier(c),
			ServiceTier:                 resolvedOpenAIUpstreamServiceTier(c, serviceTier),
			Stream:                      true,
			Duration:                    time.Since(startTime),
			FirstTokenMs:                scan.FirstTokenMs,
			ClientDisconnect:            gone,
			IncompleteStream:            upstreamErr == nil && !nonBillable,
			ImageCountUnmeasured:        true,
		}
		if upstreamErr != nil {
			return result, upstreamErr
		}
		cause := scan.Err
		if cause == nil {
			cause = errors.New("missing done sentinel")
		} else if !gone {
			cause = normalizeNonClientCancelError(cause)
		}
		replaceUpTo := 0
		if !scan.SawFinalOutput {
			replaceUpTo = result.Usage.OutputTokens
		}
		applyCompatIncompleteUsage(c, &result.Usage, compatIncompleteUsage{
			Path: "responses_chat_stream", Model: originalModel, RequestID: requestID,
			ClientGone: gone, Cause: cause, OutputEstimate: tally.EstimateTokens(),
			ReplaceOutputUpTo: replaceUpTo,
		})
		if isBalanceHoldTopUpError(scan.Err) {
			if c != nil && c.Writer != nil && !c.Writer.Written() {
				status, errType, message := balanceHoldAbortClientError(scan.Err)
				writeResponsesError(c, status, errType, message)
			}
			return result, scan.Err
		}
		if errors.Is(scan.Err, errOpenAISSEPanic) {
			return result, errOpenAISSEPanic
		}
		if gone {
			return result, nil
		}
		return result, fmt.Errorf("stream usage incomplete: %w", cause)
	}
	if err := state.ValidateToolCallArguments(); err != nil {
		return &OpenAIForwardResult{
			RequestID:                   requestID,
			UpstreamHeaders:             resp.Header,
			Usage:                       scan.Usage,
			NonBillableUpstreamError:    scan.NonBillableUpstreamError,
			Model:                       originalModel,
			BillingModel:                billingModel,
			UpstreamModel:               upstreamModel,
			UpstreamEndpoint:            "/v1/chat/completions",
			ReasoningEffort:             reasoningEffort,
			UpstreamResponseServiceTier: observedUpstreamResponseServiceTier(c),
			ServiceTier:                 resolvedOpenAIUpstreamServiceTier(c, serviceTier),
			Stream:                      true,
			Duration:                    time.Since(startTime),
			FirstTokenMs:                scan.FirstTokenMs,
			ImageCountUnmeasured:        true,
		}, fmt.Errorf("invalid tool call arguments from upstream: %w", err)
	}

	finalEvents := apicompat.FinalizeChatCompletionsResponsesStream(state)
	s.cacheReasoningItemsFromEvents(finalEvents)
	writeEvents(finalEvents)
	if !clientDisconnected {
		writeStreamHeaders()
		directOutcome.Enable()
		directOutcome.MarkOutputCommitted()
		directOutcome.MarkCompleted()
		if _, err := fmt.Fprint(c.Writer, "data: [DONE]\n\n"); err != nil {
			clientDisconnected = true
		}
		if !clientDisconnected {
			c.Writer.Flush()
		}
	}
	if !scan.SawDone {
		logCCStreamMissingDoneSentinel("openai responses chat fallback", requestID)
	}

	finalUsage := scan.Usage
	nonBillable := scan.NonBillableUpstreamError || (resp != nil && resp.StatusCode >= http.StatusBadRequest)
	if !nonBillable {
		if policyRefusal {
			finalUsage.Refusal = true
		}
		deliveredOut := 0
		if finalUsage.OutputTokens == 0 && finalUsage.ImageOutputTokens == 0 {
			deliveredOut = tally.EstimateTokens()
		}
		fillCompatDeliveredOutputAndZeroInput(c, &finalUsage, deliveredOut, nil, upstreamModel, billingModel, originalModel)
	}
	return &OpenAIForwardResult{
		RequestID:                   requestID,
		UpstreamHeaders:             resp.Header,
		Usage:                       finalUsage,
		NonBillableUpstreamError:    nonBillable,
		PolicyRefusalBilled:         policyRefusal || finalUsage.Refusal,
		Model:                       originalModel,
		BillingModel:                billingModel,
		UpstreamModel:               upstreamModel,
		UpstreamEndpoint:            "/v1/chat/completions",
		ReasoningEffort:             reasoningEffort,
		UpstreamResponseServiceTier: observedUpstreamResponseServiceTier(c),
		ServiceTier:                 resolvedOpenAIUpstreamServiceTier(c, serviceTier),
		Stream:                      true,
		Duration:                    time.Since(startTime),
		FirstTokenMs:                scan.FirstTokenMs,
		ImageCountUnmeasured:        true,
	}, nil
}

func chatChunkStartsResponsesOutput(chunk *apicompat.ChatCompletionsChunk) bool {
	if chunk == nil {
		return false
	}
	for _, choice := range chunk.Choices {
		if choice.Delta.Content != nil || choice.Delta.ReasoningContent != nil || len(choice.Delta.ToolCalls) > 0 {
			return true
		}
	}
	return false
}

// responsesReasoningCacheTTL 是 reasoning 缓存（按 reasoning item id）的过期时间。
// 收敛为 12 小时，大幅降低 reasoning_content:* 对 Redis 内存/Swap 的占用；
// 仅当客户端输入回放包含明文 reasoning summary 时由 recacheReasoningItemsFromInput 刷新 TTL，
// 纯密文回放沿用该 12 小时窗口（不额外增加 Redis 写 RTT）。
const responsesReasoningCacheTTL = 12 * time.Hour

// reasoningContentByID 按 reasoning item id 回查缓存的 reasoning 全文，供
// Responses→CC 桥接在客户端不回传明文 summary（encrypted-only reasoning
// item）时回注 reasoning_content。任何失败都 fail-open 返回 ""（维持桥接原
// 行为），因为缓存只是优化而非正确性前提。
func (s *OpenAIGatewayService) reasoningContentByID(itemID string) string {
	if s == nil || s.cache == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	content, err := s.cache.GetReasoningContent(ctx, itemID)
	if err != nil {
		return ""
	}
	return content
}

// recacheReasoningItemsFromInput 把请求历史里带明文 summary 的 reasoning item
// 重新写入缓存（best-effort）。Codex 多数时候会原样回传明文 summary，借机
// 刷新 TTL 并自愈 Redis 被 flush / 跨实例漂移造成的缓存缺失。
func (s *OpenAIGatewayService) recacheReasoningItemsFromInput(inputRaw json.RawMessage) {
	if s == nil || s.cache == nil {
		return
	}
	inputRaw = bytes.TrimSpace(inputRaw)
	if len(inputRaw) == 0 || inputRaw[0] != '[' {
		return
	}
	var items []json.RawMessage
	if err := json.Unmarshal(inputRaw, &items); err != nil {
		return
	}
	for _, raw := range items {
		id, text, ok := apicompat.ExtractResponsesReasoningItem(raw)
		if !ok || id == "" || text == "" {
			continue
		}
		s.setReasoningContent(id, text)
	}
}

// cacheReasoningItemsFromEvents 从 Responses 流事件里提取完成的 reasoning
// item 写入缓存（覆盖一个流中的多个 reasoning item）。
func (s *OpenAIGatewayService) cacheReasoningItemsFromEvents(events []apicompat.ResponsesStreamEvent) {
	for _, event := range events {
		if event.Type != "response.output_item.done" || event.Item == nil {
			continue
		}
		s.cacheReasoningItem(event.Item)
	}
}

// cacheReasoningItemsFromOutput 从非流式 Responses 响应的 output 里提取
// reasoning item 写入缓存。
func (s *OpenAIGatewayService) cacheReasoningItemsFromOutput(output []apicompat.ResponsesOutput) {
	for i := range output {
		s.cacheReasoningItem(&output[i])
	}
}

func (s *OpenAIGatewayService) cacheReasoningItem(item *apicompat.ResponsesOutput) {
	if item == nil || item.Type != "reasoning" || item.ID == "" {
		return
	}
	var parts []string
	for _, sum := range item.Summary {
		if t := strings.TrimSpace(sum.Text); t != "" {
			parts = append(parts, t)
		}
	}
	if len(parts) == 0 {
		return
	}
	s.setReasoningContent(item.ID, strings.Join(parts, "\n"))
}

// setReasoningContent 写入缓存，使用 detached ctx：客户端断连后仍在 drain
// 上游流（计费需要），此时的 reasoning 也是后续轮次回注所依赖的，不能随
// 请求 ctx 一起取消。失败仅记日志，不影响转发。
func (s *OpenAIGatewayService) setReasoningContent(itemID, content string) {
	if s == nil || s.cache == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.cache.SetReasoningContent(ctx, itemID, content, responsesReasoningCacheTTL); err != nil {
		logger.L().Warn("openai responses chat fallback: cache reasoning content failed",
			zap.Error(err),
			zap.String("item_id", itemID),
		)
	}
}
