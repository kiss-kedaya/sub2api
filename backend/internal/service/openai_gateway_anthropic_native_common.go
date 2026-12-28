package service

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

type openAINativeAnthropicForwardSpec struct {
	startTime                   time.Time
	originalModel               string
	billingModel                string
	upstreamModel               string
	clientStream                bool
	reasoningEffort             *string
	anthropicBody               []byte
	kimiMediaValidationEndpoint kimiMediaEndpoint
	writeError                  func(c *gin.Context, statusCode int, codeOrType, message string)
	releaseCallerBuffers        func()
	handleStreaming             func(resp *http.Response) (*OpenAIForwardResult, error)
	handleBuffered              func(resp *http.Response) (*OpenAIForwardResult, error)
}

func (s *OpenAIGatewayService) forwardViaNativeAnthropicCommon(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	spec openAINativeAnthropicForwardSpec,
) (*OpenAIForwardResult, error) {
	anthropicBody := spec.anthropicBody
	originalModel := spec.originalModel
	billingModel := spec.billingModel
	upstreamModel := spec.upstreamModel
	clientStream := spec.clientStream
	reasoningEffort := spec.reasoningEffort
	startTime := spec.startTime
	reqStream := true

	// Claude 5.x 只认 adaptive thinking；转换合成的 enabled+budget_tokens 出站前按模型名修正。
	anthropicBody = s.settingService.RewriteAnthropicThinkingForModel(ctx, anthropicBody, upstreamModel)
	// DeepSeek's Anthropic-compatible endpoint requires assistant turns with
	// tool_use to replay a thinking block (aligned with /v1/messages native path).
	if rewritten, applied := ensureDeepSeekThinkingReplayPlaceholders(anthropicBody, upstreamModel); applied {
		anthropicBody = rewritten
	}
	// 与 /v1/messages 直通路径相同的 pre-filter（DeepSeek 平台豁免，对齐直通路径）。
	if account == nil || account.Platform != PlatformDeepseek {
		anthropicBody = StripEmptyTextBlocks(anthropicBody)
		anthropicBody = FilterWebSearchHistoryBlocks(anthropicBody, upstreamModel)
	}
	if inlinedBody, inlined, inlineErr := inlineKimiMediaURLsForRequest(ctx, c, account, upstreamModel, anthropicBody, kimiMediaEndpointMessages, s.cfg); inlineErr != nil {
		writeKimiMediaValidationError(c, spec.kimiMediaValidationEndpoint, inlineErr)
		return nil, inlineErr
	} else if inlined {
		anthropicBody = inlinedBody
	}

	apiKey := strings.TrimSpace(account.GetOpenAIProtocolAPIKey())
	if apiKey == "" {
		return nil, fmt.Errorf("account %d missing api_key", account.ID)
	}
	targetURL, err := s.nativeAnthropicTargetURL(account)
	if err != nil {
		return nil, err
	}

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}

	clientCtx := openAIClientContext(ctx, c)
	upstreamCtx, releaseUpstreamCtx := detachStreamUpstreamContext(ctx, reqStream)
	upstreamReq, _, err := s.buildNativeAnthropicUpstreamRequest(upstreamCtx, c, account, anthropicBody, apiKey, targetURL)
	releaseUpstreamCtx()
	if err != nil {
		return nil, fmt.Errorf("build upstream request: %w", err)
	}

	resp, err := s.doOpenAIUpstreamWithHeaderCancel(clientCtx, upstreamReq, proxyURL, account)
	if err != nil {
		if clientErr := openAIClientErr(clientCtx); clientErr != nil {
			if errors.Is(err, errOpenAIRequestNotSent) {
				return nil, clientErr
			}
			return newClientGoneOpenAIForwardResultForProtocol(
				c, account, anthropicBody, originalModel, billingModel, upstreamModel, reasoningEffort, clientStream, startTime, incompleteProtocolAnthropic,
			), clientErr
		}
		return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, err, true)
	}
	if !reqStream || resp.StatusCode >= http.StatusBadRequest {
		resp.Body = s.openAIBufferedBodyWithCancel(clientCtx, resp.Body)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		if clientErr := openAIClientErr(clientCtx); clientErr != nil {
			return nil, clientErr
		}
		respBody, upstreamMsg := s.readOpenAIUpstreamError(resp)
		if clientErr := openAIClientErr(clientCtx); clientErr != nil {
			return nil, clientErr
		}
		safeguardHit := MarkClaudeSafeguardErrorForAccount(c, account, resp.StatusCode, respBody, nil, originalModel, billingModel, upstreamModel)
		openAISafetyHit := false
		if !safeguardHit {
			if foErr := s.failoverOpenAIUpstreamHTTPError(ctx, c, account, resp, respBody, upstreamMsg, upstreamModel, billingModel); foErr != nil {
				return nil, foErr
			}
			openAISafetyHit = MarkOpenAIUpstreamSafetyEvent(c, resp.StatusCode, respBody, resp.Header.Get("x-request-id"))
		}
		if isDeepSeekSafetyInputBlocked400(account, billingModel, upstreamModel, resp.StatusCode, respBody) {
			defer GuardUpstreamFinancialError(c, resp.StatusCode, respBody)()
			redactedBody := s.redactAgentIdentitySensitiveBody(ctx, account, respBody)
			return s.handleDeepSeekSafetyInputBlocked400(c, resp, account, anthropicBody, redactedBody, deepSeekSafetyRequestMeta{
				RequestBody:      anthropicBody,
				OriginalModel:    originalModel,
				BillingModel:     billingModel,
				UpstreamModel:    upstreamModel,
				UpstreamEndpoint: "/v1/messages",
				Stream:           clientStream,
				HasStream:        true,
				StartTime:        startTime,
				ReasoningEffort:  reasoningEffort,
			}, func(c *gin.Context, clientMsg string) {
				spec.writeError(c, http.StatusBadRequest, "invalid_request_error", clientMsg)
			})
		}
		statusCode := mapUpstreamStatusCode(resp.StatusCode)
		if safeguardHit && isBedrockContentFilterError(resp.StatusCode, respBody) {
			statusCode = http.StatusBadRequest
		}
		errType := "server_error"
		if (statusCode == http.StatusBadRequest || (safeguardHit && statusCode == http.StatusForbidden)) &&
			(safeguardHit || openAISafetyHit || GetOpsCyberPolicy(c) != nil || GetOpsOpenAISafety(c) != nil) {
			errType = "invalid_request_error"
		}
		spec.writeError(c, statusCode, errType, upstreamMsg)
		return nil, fmt.Errorf("upstream error: %d %s", resp.StatusCode, upstreamMsg)
	}

	stashCompatUpstreamRequestBodyForProtocol(c, account, anthropicBody, incompleteProtocolAnthropic)
	if clientStream {
		ctx, releaseNative := PushServiceRequestBodyRelease(ctx, c, func(_ *Account) {
			anthropicBody = nil
			spec.anthropicBody = nil
			if spec.releaseCallerBuffers != nil {
				spec.releaseCallerBuffers()
			}
		})
		defer releaseNative()
		TriggerRequestBodyRelease(ctx, c, account)
		return spec.handleStreaming(resp)
	}
	return spec.handleBuffered(resp)
}

type openAINativeAnthropicBufferedSpec struct {
	account            *Account
	logPrefix          string
	incompletePath     string
	originalModel      string
	billingModel       string
	upstreamModel      string
	reasoningEffort    *string
	startTime          time.Time
	detectRawJSONError bool
	writeError         func(c *gin.Context, statusCode int, codeOrType, message string)
	onEventParsed      func(event *apicompat.AnthropicStreamEvent, payload []byte)
	beforeFinalize     func(usage *ClaudeUsage)
	convertResponse    func(finalResp *apicompat.AnthropicResponse) any
	writeExtraHeaders  func(c *gin.Context, resp *http.Response, usage *ClaudeUsage)
	transformBytes     func(respBytes []byte, usage *ClaudeUsage) ([]byte, error)
}

func (s *OpenAIGatewayService) handleNativeAnthropicBufferedCommon(
	resp *http.Response,
	c *gin.Context,
	spec openAINativeAnthropicBufferedSpec,
) (*OpenAIForwardResult, error) {
	requestID := resp.Header.Get("x-request-id")

	// The client leaving closes the upstream body immediately (no drain window);
	// input and partial output are billed from observed usage plus estimates.
	watch := newCompatClientWatch(c, resp.Body)
	defer watch.Stop()
	var tally compatAnthropicTally
	guardCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(context.Background(), c)
	sawMessageStop := false
	var readErr error

	scanner := bufio.NewScanner(watch.wrapResponse(resp).Body)
	maxLineSize := defaultMaxLineSize
	if s.cfg != nil && s.cfg.Gateway.MaxLineSize > 0 {
		maxLineSize = s.cfg.Gateway.MaxLineSize
	}
	attachSSEScannerBuffer(scanner, nil, maxLineSize)

	var finalResp *apicompat.AnthropicResponse
	var rawJSON strings.Builder
	var usage ClaudeUsage
	var outcome anthropicCompatOutcome

	// 读间隔上限：上游挂住 SSE 时中止组装（缓冲路径尚未提交响应头，可回 502）。
	streamInterval := s.anthropicNativeStreamInterval()
	pump := newAnthropicNativeLinePump(scanner, streamInterval)
	defer pump.stop()

	logReadErr := func(err error) {
		if !errors.Is(err, io.EOF) && !isGinClientContextErrorMatch(c, err) && !errors.Is(err, context.DeadlineExceeded) {
			logger.L().Warn(spec.logPrefix+": read error",
				zap.Error(err),
				zap.String("request_id", requestID),
			)
		}
	}
	onIdle := func() (*OpenAIForwardResult, error) {
		_ = resp.Body.Close()
		logger.L().Warn(spec.logPrefix+": data interval timeout",
			zap.String("request_id", requestID),
			zap.Duration("interval", streamInterval),
		)
		spec.writeError(c, http.StatusBadGateway, "server_error", "Upstream stream data interval timeout")
		return nil, fmt.Errorf("stream data interval timeout")
	}

	buildResult := func(clientGone bool) *OpenAIForwardResult {
		return &OpenAIForwardResult{
			RequestID:                requestID,
			UpstreamHeaders:          resp.Header,
			Usage:                    claudeUsageToOpenAIUsage(&usage),
			SearchCount:              anthropicNativeSearchCount(spec.account, usage.WebSearchRequests),
			NonBillableUpstreamError: outcome.failed,
			Model:                    spec.originalModel,
			BillingModel:             spec.billingModel,
			UpstreamModel:            spec.upstreamModel,
			UpstreamEndpoint:         "/v1/messages",
			ReasoningEffort:          spec.reasoningEffort,
			Stream:                   false,
			Duration:                 time.Since(spec.startTime),
			ClientDisconnect:         clientGone,
			ImageCountUnmeasured:     true,
		}
	}

	for {
		line, rerr := pump.next()
		if rerr != nil {
			if errors.Is(rerr, errAnthropicNativeStreamIdle) {
				if watch.Gone() {
					readErr = context.Canceled
					break
				}
				return onIdle()
			}
			if !errors.Is(rerr, io.EOF) {
				readErr = rerr
			}
			logReadErr(rerr)
			break
		}
		if spec.detectRawJSONError && (rawJSON.Len() > 0 || strings.HasPrefix(strings.TrimSpace(line), "{")) {
			if int64(rawJSON.Len()+len(line)+1) > resolveUpstreamResponseReadLimit(s.cfg) {
				openAITooLargeError(c)
				return nil, ErrUpstreamResponseBodyTooLarge
			}
			_, _ = rawJSON.WriteString(line)
			_ = rawJSON.WriteByte('\n')
			continue
		}
		// SSE 规范允许 `event:xxx`（冒号后无空格）：Kimi 等上游返回紧凑格式。
		eventType, ok := extractOpenAISSEEventLine(line)
		if !ok {
			continue
		}
		if eventType == "error" {
			outcome.failed = true
		}

		dataLine, rerr := pump.next()
		if rerr != nil {
			if errors.Is(rerr, errAnthropicNativeStreamIdle) {
				if watch.Gone() {
					readErr = context.Canceled
					break
				}
				return onIdle()
			}
			if !errors.Is(rerr, io.EOF) {
				readErr = rerr
			}
			logReadErr(rerr)
			break
		}
		payload, ok := extractOpenAISSEDataLine(dataLine)
		if !ok {
			continue
		}

		payloadBytes := []byte(payload)
		var event apicompat.AnthropicStreamEvent
		if err := json.Unmarshal(payloadBytes, &event); err != nil {
			continue
		}
		observedBytes := tally.AddData(payload)
		outcome.observe(&event, eventType, payloadBytes)
		if event.Type == "error" || eventType == "error" {
			if !MarkClaudeSafeguardErrorForAccount(c, spec.account, http.StatusOK, payloadBytes, &usage, spec.originalModel, spec.billingModel, spec.upstreamModel) {
				MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, payloadBytes, requestID)
			}
		} else {
			platform := ""
			if spec.account != nil {
				platform = spec.account.Platform
			}
			if MarkNativeAnthropicRefusalOrSafety(c, platform, payloadBytes, &usage, spec.originalModel, spec.billingModel, spec.upstreamModel) {
				UpdateOpsCyberPolicyUsage(c, usage.InputTokens+usage.CacheCreationInputTokens+usage.CacheReadInputTokens, usage.OutputTokens)
			}
		}
		if event.Type == "message_stop" {
			sawMessageStop = true
		}
		if event.Type == "message_start" && event.Message != nil {
			finalResp = event.Message
			mergeAnthropicUsage(&usage, event.Message.Usage)
		}
		if event.Type == "message_delta" {
			if event.Usage != nil {
				mergeAnthropicUsage(&usage, *event.Usage)
				if finalResp != nil {
					finalResp.Usage.Merge(*event.Usage)
				}
			}
			if event.Delta != nil {
				usage.noteStopReason(event.Delta.StopReason)
				if finalResp != nil {
					if event.Delta.StopReason != "" {
						finalResp.StopReason = apicompat.AnthropicStopReasonPtr(event.Delta.StopReason)
					}
					if event.Delta.StopDetails != nil {
						finalResp.StopDetails = event.Delta.StopDetails
					}
				}
			}
		}
		if spec.onEventParsed != nil {
			spec.onEventParsed(&event, payloadBytes)
		}
		if event.Type == "content_block_start" && event.ContentBlock != nil && finalResp != nil {
			finalResp.Content = append(finalResp.Content, *event.ContentBlock)
		}
		if event.Type == "content_block_delta" && event.Delta != nil && finalResp != nil && event.Index != nil {
			idx := *event.Index
			if idx >= 0 && idx < len(finalResp.Content) {
				switch event.Delta.Type {
				case "text_delta":
					finalResp.Content[idx].Text += event.Delta.Text
				case "thinking_delta":
					finalResp.Content[idx].Thinking += event.Delta.Thinking
				case "input_json_delta":
					finalResp.Content[idx].Input = appendRawJSON(finalResp.Content[idx].Input, event.Delta.PartialJSON)
				}
			}
		}
		if observedBytes > 0 {
			if topUpErr := streamBalanceGuard.ObserveStreamingOutput(guardCtx, observedBytes); topUpErr != nil {
				_ = resp.Body.Close()
				abortErr := wrapStreamOutputHoldTopUpFailure(topUpErr)
				if c != nil && c.Writer != nil && !c.Writer.Written() {
					status, errType, message := balanceHoldAbortClientError(abortErr)
					spec.writeError(c, status, errType, message)
				}
				result := buildResult(watch.Gone())
				replaceUpTo := 0
				if !tally.sawFinalOutput {
					replaceUpTo = result.Usage.OutputTokens
				}
				applyCompatIncompleteUsage(c, &result.Usage, compatIncompleteUsage{
					Path: spec.incompletePath, Model: spec.originalModel, RequestID: requestID,
					ClientGone: watch.Gone(), Cause: abortErr, OutputEstimate: tally.EstimateTokens(),
					ReplaceOutputUpTo: replaceUpTo,
				})
				return result, abortErr
			}
		}
	}

	if spec.detectRawJSONError && rawJSON.Len() > 0 && openAIExplicitUpstreamError(gjson.Parse(rawJSON.String()), "") {
		observeDeepSeekHostedUpstreamEvent(c.Request.Context(), "error")
		spec.writeError(c, http.StatusBadGateway, "upstream_error", "Upstream response failed")
		MarkResponseCommitted(c)
		return nil, fmt.Errorf("upstream response failed: invalid upstream JSON envelope")
	}
	clientGone := isGinClientStreamDisconnect(c, false, watch.Gone())
	result := buildResult(clientGone)
	if outcome.failed {
		message := sanitizeUpstreamErrorMessage(extractOpenAISSEErrorMessage(outcome.source))
		spec.writeError(c, http.StatusBadGateway, "upstream_error", message)
		MarkResponseCommitted(c)
		return result, fmt.Errorf("upstream response failed: %s", message)
	}
	if errors.Is(readErr, errOpenAISSEPanic) && !sawMessageStop {
		applyAnthropicNativeIncompleteUsage(c, result, &tally, spec.incompletePath, spec.originalModel, requestID, clientGone, errOpenAISSEPanic)
		return result, errOpenAISSEPanic
	}
	if clientGone && !sawMessageStop {
		replaceUpTo := 0
		if !tally.sawFinalOutput {
			replaceUpTo = result.Usage.OutputTokens
		}
		cause := readErr
		if cause == nil {
			cause = context.Canceled
		}
		applyCompatIncompleteUsage(c, &result.Usage, compatIncompleteUsage{
			Path: spec.incompletePath, Model: spec.originalModel, RequestID: requestID,
			ClientGone: true, Cause: cause, OutputEstimate: tally.EstimateTokens(),
			ReplaceOutputUpTo: replaceUpTo,
		})
		return result, nil
	}
	if finalResp == nil {
		spec.writeError(c, http.StatusBadGateway, "server_error", "Upstream stream ended without a response")
		return nil, fmt.Errorf("upstream stream ended without response")
	}

	if spec.beforeFinalize != nil {
		spec.beforeFinalize(&usage)
	}
	outputTokensDetails := finalResp.Usage.OutputTokensDetails
	finalResp.Usage = claudeUsageToAnthropicUsage(usage)
	finalResp.Usage.OutputTokensDetails = outputTokensDetails

	convertedResp := spec.convertResponse(finalResp)

	if s.responseHeaderFilter != nil {
		responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	}
	if spec.writeExtraHeaders != nil {
		spec.writeExtraHeaders(c, resp, &usage)
	}
	// 非流式响应必须是 application/json（上游被强制流式，透传头会污染）。
	c.Writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	if respBytes, err := json.Marshal(convertedResp); err == nil {
		respBytes = reverseToolNamesIfPresent(c, respBytes)
		if spec.transformBytes != nil {
			respBytes, err = spec.transformBytes(respBytes, &usage)
			if err != nil {
				return nil, err
			}
		}
		c.Data(http.StatusOK, "application/json; charset=utf-8", respBytes)
	} else {
		c.JSON(http.StatusOK, convertedResp)
	}

	return buildResult(false), nil
}

type openAINativeAnthropicStreamEnv struct {
	c                *gin.Context
	resp             *http.Response
	watch            *compatClientWatch
	directOutcome    *directStreamOutcome
	usage            *ClaudeUsage
	commitHeaders    func()
	isDisconnected   func() bool
	markDisconnected func()
}

type openAINativeAnthropicStreamSpec struct {
	account           *Account
	logPrefix         string
	incompletePath    string
	errorStreamKind   string
	originalModel     string
	billingModel      string
	upstreamModel     string
	reasoningEffort   *string
	startTime         time.Time
	deferHeaders      bool
	writeExtraHeaders func(c *gin.Context, resp *http.Response)
	onRawEvent        func(event *apicompat.AnthropicStreamEvent, payload []byte)
	onUsageEvent      func(event *apicompat.AnthropicStreamEvent)
	beforeBuildUsage  func(usage *ClaudeUsage)
	emitEvent         func(env *openAINativeAnthropicStreamEnv, event *apicompat.AnthropicStreamEvent, clientGone bool)
	finalize          func(env *openAINativeAnthropicStreamEnv)
}

func (s *OpenAIGatewayService) handleNativeAnthropicStreamingCommon(
	resp *http.Response,
	c *gin.Context,
	spec openAINativeAnthropicStreamSpec,
) (*OpenAIForwardResult, error) {
	requestID := resp.Header.Get("x-request-id")

	headersCommitted := false
	directOutcome := newDirectStreamOutcome(context.Background(), c, resp)
	defer directOutcome.Finish()
	commitStreamHeaders := func() {
		if headersCommitted {
			return
		}
		headersCommitted = true
		directOutcome.Enable()
		directOutcome.MarkOutputCommitted()
		if s.responseHeaderFilter != nil {
			responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
		}
		if spec.writeExtraHeaders != nil {
			spec.writeExtraHeaders(c, resp)
		}
		c.Writer.Header().Set("Content-Type", "text/event-stream")
		c.Writer.Header().Set("Cache-Control", "no-cache")
		c.Writer.Header().Set("Connection", "keep-alive")
		c.Writer.Header().Set("X-Accel-Buffering", "no")
		c.Writer.WriteHeader(http.StatusOK)
	}
	if !spec.deferHeaders {
		commitStreamHeaders()
	}

	var usage ClaudeUsage
	var outcome anthropicCompatOutcome
	var firstTokenMs *int
	firstChunk := true
	clientDisconnected := false
	sawMessageStop := false
	var readErr error

	// The client leaving (request context ends or client write fails) closes the upstream
	// body immediately so we never drain upstream tokens after disconnect; input and partial
	// output are billed from observed usage plus estimates.
	watch := newCompatClientWatch(c, resp.Body)
	defer watch.Stop()
	var tally compatAnthropicTally
	guardCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(context.Background(), c)

	scanner := bufio.NewScanner(watch.wrapResponse(resp).Body)
	maxLineSize := defaultMaxLineSize
	if s.cfg != nil && s.cfg.Gateway.MaxLineSize > 0 {
		maxLineSize = s.cfg.Gateway.MaxLineSize
	}
	attachSSEScannerBuffer(scanner, nil, maxLineSize)

	env := &openAINativeAnthropicStreamEnv{
		c:                c,
		resp:             resp,
		watch:            watch,
		directOutcome:    directOutcome,
		usage:            &usage,
		commitHeaders:    commitStreamHeaders,
		isDisconnected:   func() bool { return clientDisconnected },
		markDisconnected: func() { clientDisconnected = true },
	}

	resultWithUsage := func() *OpenAIForwardResult {
		if spec.beforeBuildUsage != nil {
			spec.beforeBuildUsage(&usage)
		}
		nonBillable := outcome.failed || (resp != nil && resp.StatusCode >= http.StatusBadRequest)
		openUsage := claudeUsageToOpenAIUsage(&usage)
		if !nonBillable {
			deliveredOut := 0
			if openUsage.OutputTokens == 0 && openUsage.ImageOutputTokens == 0 {
				deliveredOut = tally.EstimateTokens()
			}
			fillCompatDeliveredOutputAndZeroInput(c, &openUsage, deliveredOut, nil, spec.upstreamModel, spec.billingModel, spec.originalModel)
		}
		return &OpenAIForwardResult{
			RequestID:                requestID,
			UpstreamHeaders:          resp.Header,
			Usage:                    openUsage,
			SearchCount:              anthropicNativeSearchCount(spec.account, usage.WebSearchRequests),
			NonBillableUpstreamError: nonBillable,
			Model:                    spec.originalModel,
			BillingModel:             spec.billingModel,
			UpstreamModel:            spec.upstreamModel,
			UpstreamEndpoint:         "/v1/messages",
			ReasoningEffort:          spec.reasoningEffort,
			Stream:                   true,
			Duration:                 time.Since(spec.startTime),
			FirstTokenMs:             firstTokenMs,
			ClientDisconnect:         clientDisconnected || watch.Gone(),
			IncompleteStream:         !sawMessageStop && !nonBillable,
			ImageCountUnmeasured:     true,
		}
	}

	streamInterval := s.anthropicNativeStreamInterval()
	pump := newAnthropicNativeLinePump(scanner, streamInterval)
	defer pump.stop()

	logReadErr := func(err error) {
		if !errors.Is(err, io.EOF) && !isGinClientContextErrorMatch(c, err) && !errors.Is(err, context.DeadlineExceeded) {
			logger.L().Warn(spec.logPrefix+": read error",
				zap.Error(err),
				zap.String("request_id", requestID),
			)
		}
	}
	onIdle := func() (*OpenAIForwardResult, error) {
		_ = resp.Body.Close()
		gone := clientDisconnected || watch.Gone()
		if !gone {
			logger.L().Warn(spec.logPrefix+": data interval timeout",
				zap.String("request_id", requestID),
				zap.Duration("interval", streamInterval),
			)
		}
		res := resultWithUsage()
		if gone {
			replaceUpTo := 0
			if !tally.sawFinalOutput {
				replaceUpTo = res.Usage.OutputTokens
			}
			applyCompatIncompleteUsage(c, &res.Usage, compatIncompleteUsage{
				Path: spec.incompletePath, Model: spec.originalModel, RequestID: requestID,
				ClientGone: true, Cause: context.Canceled, OutputEstimate: tally.EstimateTokens(),
				ReplaceOutputUpTo: replaceUpTo,
			})
			return res, nil
		}
		return res, fmt.Errorf("stream data interval timeout")
	}

	processAnthropicEvent := func(event *apicompat.AnthropicStreamEvent) {
		if firstChunk && event.Type == "content_block_delta" && event.Delta != nil &&
			(event.Delta.Text != "" || event.Delta.Thinking != "" || event.Delta.PartialJSON != "" || event.Delta.Content != "") {
			firstChunk = false
			ms := int(time.Since(spec.startTime).Milliseconds())
			firstTokenMs = &ms
		}

		if event.Type == "message_stop" {
			if outcome.failed {
				return
			}
			sawMessageStop = true
		}
		if event.Type == "message_delta" {
			if event.Usage != nil {
				mergeAnthropicUsage(&usage, *event.Usage)
			}
			if event.Delta != nil {
				usage.noteStopReason(event.Delta.StopReason)
			}
		}
		if event.Type == "message_start" && event.Message != nil {
			mergeAnthropicUsage(&usage, event.Message.Usage)
		}
		if spec.onUsageEvent != nil {
			spec.onUsageEvent(event)
		}

		spec.emitEvent(env, event, clientDisconnected || watch.Gone())
	}

	for {
		line, rerr := pump.next()
		if rerr != nil {
			if errors.Is(rerr, errAnthropicNativeStreamIdle) {
				return onIdle()
			}
			if !errors.Is(rerr, io.EOF) {
				readErr = rerr
			}
			logReadErr(rerr)
			break
		}
		eventType, ok := extractOpenAISSEEventLine(line)
		if !ok {
			continue
		}
		if eventType == "error" {
			outcome.failed = true
		}

		dataLine, rerr := pump.next()
		if rerr != nil {
			if errors.Is(rerr, errAnthropicNativeStreamIdle) {
				return onIdle()
			}
			if !errors.Is(rerr, io.EOF) {
				readErr = rerr
			}
			logReadErr(rerr)
			break
		}
		payload, ok := extractOpenAISSEDataLine(dataLine)
		if !ok {
			continue
		}

		payloadBytes := []byte(payload)
		var event apicompat.AnthropicStreamEvent
		if err := json.Unmarshal(payloadBytes, &event); err != nil {
			continue
		}

		observedBytes := tally.AddData(payload)
		if event.Type == "error" || eventType == "error" {
			if !MarkClaudeSafeguardErrorForAccount(c, spec.account, http.StatusOK, payloadBytes, &usage, spec.originalModel, spec.billingModel, spec.upstreamModel) {
				MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, payloadBytes, requestID)
			}
		} else {
			platform := ""
			if spec.account != nil {
				platform = spec.account.Platform
			}
			if MarkNativeAnthropicRefusalOrSafety(c, platform, payloadBytes, &usage, spec.originalModel, spec.billingModel, spec.upstreamModel) {
				UpdateOpsCyberPolicyUsage(c, usage.InputTokens+usage.CacheCreationInputTokens+usage.CacheReadInputTokens, usage.OutputTokens)
			}
		}
		if spec.onRawEvent != nil {
			spec.onRawEvent(&event, payloadBytes)
		}
		outcome.observe(&event, eventType, payloadBytes)
		processAnthropicEvent(&event)
		if observedBytes > 0 {
			if topUpErr := streamBalanceGuard.ObserveStreamingOutput(guardCtx, observedBytes); topUpErr != nil {
				_ = resp.Body.Close()
				abortErr := wrapStreamOutputHoldTopUpFailure(topUpErr)
				res := resultWithUsage()
				replaceUpTo := 0
				if !tally.sawFinalOutput {
					replaceUpTo = res.Usage.OutputTokens
				}
				applyCompatIncompleteUsage(c, &res.Usage, compatIncompleteUsage{
					Path: spec.incompletePath, Model: spec.originalModel, RequestID: requestID,
					ClientGone: clientDisconnected || watch.Gone(), Cause: abortErr, OutputEstimate: tally.EstimateTokens(),
					ReplaceOutputUpTo: replaceUpTo,
				})
				return res, abortErr
			}
		}
	}

	if outcome.failed {
		commitStreamHeaders()
		directOutcome.MarkFailed()
		return resultWithUsage(), writeCompatUpstreamStreamError(c, spec.errorStreamKind, spec.originalModel, outcome.source)
	}
	if errors.Is(readErr, errOpenAISSEPanic) && !sawMessageStop {
		res := resultWithUsage()
		applyAnthropicNativeIncompleteUsage(c, res, &tally, spec.incompletePath, spec.originalModel, requestID, clientDisconnected || watch.Gone(), errOpenAISSEPanic)
		return res, errOpenAISSEPanic
	}
	if gone := isGinClientStreamDisconnect(c, clientDisconnected, watch.Gone()); gone && !sawMessageStop {
		res := resultWithUsage()
		replaceUpTo := 0
		if !tally.sawFinalOutput {
			replaceUpTo = res.Usage.OutputTokens
		}
		cause := readErr
		if cause == nil {
			cause = context.Canceled
		}
		applyCompatIncompleteUsage(c, &res.Usage, compatIncompleteUsage{
			Path: spec.incompletePath, Model: spec.originalModel, RequestID: requestID,
			ClientGone: true, Cause: cause, OutputEstimate: tally.EstimateTokens(),
			ReplaceOutputUpTo: replaceUpTo,
		})
		return res, nil
	}

	spec.finalize(env)
	if !clientDisconnected {
		commitStreamHeaders()
	}
	return resultWithUsage(), nil
}
