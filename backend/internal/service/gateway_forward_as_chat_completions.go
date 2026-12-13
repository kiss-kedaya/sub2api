package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// ForwardAsChatCompletions accepts an OpenAI Chat Completions API request body,
// converts it to Anthropic Messages format (chained via Responses format),
// forwards to the Anthropic upstream, and converts the response back to Chat
// Completions format. This enables Chat Completions clients to access Anthropic
// models through Anthropic platform groups.
func (s *GatewayService) ForwardAsChatCompletions(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	parsed *ParsedRequest,
) (*ForwardResult, error) {
	startTime := time.Now()

	// 分组级跨协议转换开关：Anthropic 平台分组收到 OpenAI 协议族请求（CC 入站），
	// 必须经 CC→Responses→Anthropic 转换链。关闭时返回携带 path/group_platform/
	// hint 的 400 PROTOCOL_MISMATCH，与 /v1/responses 同一份对外语义。
	if !CrossProtocolConversionAllowed(getAPIKeyFromContext(c)) {
		path, platform := inboundProtocolMismatchCoordinates(c, "/v1/chat/completions")
		WriteProtocolMismatchError(c, path, platform)
		return nil, CrossProtocolConversionError{}
	}

	// 1. Parse Chat Completions request
	var ccReq apicompat.ChatCompletionsRequest
	if err := json.Unmarshal(body, &ccReq); err != nil {
		return nil, fmt.Errorf("parse chat completions request: %w", err)
	}
	originalModel := ccReq.Model
	clientStream := ccReq.Stream
	includeUsage := ccReq.StreamOptions != nil && ccReq.StreamOptions.IncludeUsage

	// 2. Model mapping（提前解析，使 CC→Responses→Anthropic 默认 max_tokens 对映射后的 Kimi/MiniMax 模型也生效）
	mappedModel := originalModel
	if account.Type == AccountTypeAPIKey || account.Type == AccountTypeServiceAccount {
		mappedModel = account.GetMappedModel(originalModel)
	}
	if mappedModel == originalModel && account.Platform == PlatformAnthropic && account.Type == AccountTypeServiceAccount {
		normalized := normalizeVertexAnthropicModelID(claude.NormalizeModelID(originalModel))
		if normalized != originalModel {
			mappedModel = normalized
		}
	} else if mappedModel == originalModel && account.Platform == PlatformAnthropic && account.Type != AccountTypeAPIKey {
		normalized := claude.NormalizeModelID(originalModel)
		if normalized != originalModel {
			mappedModel = normalized
		}
	}

	// 3. Convert CC → Responses → Anthropic (chained conversion)
	anthropicReq, err := apicompat.ChatCompletionsToAnthropicRequestWithOptions(&ccReq, &apicompat.ChatCompletionsToResponsesOptions{
		TargetModel: mappedModel,
	})
	if err != nil {
		return nil, fmt.Errorf("convert chat completions to anthropic: %w", err)
	}

	// 4. Force upstream streaming
	anthropicReq.Stream = true
	reqStream := true
	anthropicReq.Model = mappedModel

	logger.L().Debug("gateway forward_as_chat_completions: model mapping applied",
		zap.Int64("account_id", account.ID),
		zap.String("original_model", originalModel),
		zap.String("mapped_model", mappedModel),
		zap.Bool("client_stream", clientStream),
	)

	// 5. Marshal Anthropic request body
	anthropicBody, err := json.Marshal(anthropicReq)
	if err != nil {
		return nil, fmt.Errorf("marshal anthropic request: %w", err)
	}

	// 6. Apply Claude Code mimicry for OAuth accounts.
	// Chat Completions 协议进来的请求永远不是 Claude Code 客户端，所以对 OAuth 账号
	// 必须完整执行 /v1/messages 主路径上的伪装链路（system 重写 + normalize + metadata 注入），
	// 否则会被 Anthropic 判为第三方应用并扣 extra usage。
	// 见 applyClaudeCodeOAuthMimicryToBody 的 godoc。
	isClaudeCode := false
	shouldMimicClaudeCode := account.IsOAuth() && !isClaudeCode

	if shouldMimicClaudeCode {
		anthropicBody = s.applyClaudeCodeOAuthMimicryToBody(ctx, c, account, anthropicBody, anthropicReq.System, mappedModel)
	}

	// Apply the same key/global TTL policy as native Messages requests.
	if updatedBody, applyTTL := s.applyAnthropicCacheTTLForRequest(ctx, c, account, anthropicBody); applyTTL {
		anthropicBody = updatedBody
	}

	// 7. Enforce cache_control block limit
	anthropicBody = enforceCacheControlLimit(anthropicBody)

	// 7b. Normalize cache_control ttl ordering (an 1h block must not follow a 5m one).
	anthropicBody = normalizeCacheControlTTLOrder(anthropicBody)

	// 7c. Claude 5.x（opus/sonnet 5.5+、fable-5）只认 adaptive thinking。
	// CC→Responses→Anthropic 转换会把客户端 reasoning.effort 合成为
	// thinking.type="enabled"+budget_tokens，直接转发必被上游 400
	// （"requires adaptive thinking"）。这里按映射后的出站模型名统一修正；
	// 「请求整流器」里的改写开关默认关闭，关闭时不碰 thinking，原样透传。
	anthropicBody = s.settingService.RewriteAnthropicThinkingForModel(ctx, anthropicBody, mappedModel)
	if inlinedBody, inlined, inlineErr := inlineKimiMediaURLsForRequest(ctx, c, account, mappedModel, anthropicBody, kimiMediaEndpointMessages, s.cfg); inlineErr != nil {
		writeKimiMediaValidationError(c, kimiMediaEndpointChatCompletions, inlineErr)
		return nil, inlineErr
	} else if inlined {
		anthropicBody = inlinedBody
	}

	// 8. Get access token
	token, tokenType, err := s.GetAccessToken(ctx, account)
	if err != nil {
		return nil, fmt.Errorf("get access token: %w", err)
	}

	// 9. Get proxy URL
	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}

	// Extract reasoning effort from CC request body. It is a pure function of the
	// request, computed before the upstream call because the result of a request the
	// client abandoned in flight carries it too.
	reasoningEffort := extractCCReasoningEffortFromBody(body, mappedModel, originalModel)
	// 国产模型默认 effort 补充：本路径是客户端 CC 请求 → Anthropic 上游，
	// 如果上游是 passback-required 国产模型 (Kimi-anthropic / GLM-anthropic / MiniMax)
	// 且客户端在 body 里传了 thinking.type=enabled，补中默认 effort。
	reasoningEffort = ApplyThinkingEnabledFallback(reasoningEffort, body, mappedModel)

	// 10. Build and send request, recovering a concurrent token rotation once.
	// The call ends with the client: a departed client closes the upstream at once.
	upstream := newAnthropicUpstreamCall(ctx, c, reqStream)
	defer upstream.close()
	var (
		upstreamReq *http.Request
		wireBody    []byte
		resp        *http.Response
	)
	for retriedRotatedToken := false; ; {
		upstreamReq, wireBody, err = s.buildUpstreamRequest(upstream.attempt(), c, account, anthropicBody, token, tokenType, mappedModel, reqStream, shouldMimicClaudeCode)
		if err != nil {
			return nil, fmt.Errorf("build upstream request: %w", err)
		}
		upstreamReq = applySelfOperatedAccountOutboundGuard(upstreamReq, account)
		upstreamStart := time.Now()
		resp, err = s.httpUpstream.DoWithTLS(upstreamReq, proxyURL, account.ID, account.Concurrency, s.tlsFPProfileService.ResolveTLSProfile(account))
		SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(upstreamStart).Milliseconds())
		releaseUpstreamRequestPayload(upstreamReq, resp)
		if err != nil {
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			// The client left: no failover, no account fault. A request that was fully
			// written to the upstream is billed for its input, estimated.
			if upstream.departedClient(err) {
				var gone *ForwardResult
				if upstream.dispatched() {
					gone = anthropicClientGoneResult(account, wireBody, originalModel, mappedModel, clientStream, startTime, nil)
					if gone != nil {
						gone.ReasoningEffort = reasoningEffort
					}
				}
				return gone, newAnthropicClientGoneError(anthropicGoneRequest, err)
			}
			if upstream.drainEnded() {
				return nil, err
			}
			transportEvent := OpsUpstreamErrorEvent{
				UpstreamURL: safeUpstreamURL(upstreamReq.URL.String()),
			}
			return nil, s.handleUpstreamTransportError(ctx, c, account, err, transportEvent)
		}
		if resp.StatusCode == http.StatusUnauthorized && !retriedRotatedToken {
			if rotatedToken := s.rotatedClaudeAccessToken(ctx, account, token); rotatedToken != "" {
				_ = resp.Body.Close()
				token = rotatedToken
				retriedRotatedToken = true
				continue
			}
		}
		break
	}
	defer func() { _ = resp.Body.Close() }()

	// 12. Handle error response with failover
	if resp.StatusCode >= 400 {
		respBody, _ := s.readUpstreamErrorBody(resp)
		_ = resp.Body.Close()
		resp.Body = io.NopCloser(bytes.NewReader(respBody))

		upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(respBody))
		upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)

		if s.shouldFailoverUpstreamResponse(resp.StatusCode, resp.Header, respBody) {
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
				ProxyID:            opsUpstreamProxyID(account),
				ProxyName:          opsUpstreamProxyName(account),
				Platform:           account.Platform,
				AccountID:          account.ID,
				AccountName:        account.Name,
				UpstreamStatusCode: resp.StatusCode,
				UpstreamRequestID:  resp.Header.Get("x-request-id"),
				Kind:               "failover",
				Message:            upstreamMsg,
			})
			shouldDisable := false
			if s.rateLimitService != nil {
				shouldDisable = s.rateLimitService.HandleUpstreamError(ctx, account, resp.StatusCode, resp.Header, respBody, mappedModel)
			}
			return nil, &UpstreamFailoverError{
				StatusCode:             resp.StatusCode,
				ResponseBody:           respBody,
				ResponseHeaders:        resp.Header.Clone(),
				RetryableOnSameAccount: !shouldDisable && PoolModeSameAccountRetry(account, resp.StatusCode, resp.Header, respBody),
			}
		}

		defer GuardUpstreamFinancialError(c, resp.StatusCode, respBody)()
		writeGatewayCCError(c, mapUpstreamStatusCode(resp.StatusCode), "server_error", upstreamMsg)
		return nil, fmt.Errorf("upstream error: %d %s", resp.StatusCode, upstreamMsg)
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 && s.rateLimitService != nil && account.IsAnthropicOAuthOrSetupToken() {
		s.rateLimitService.UpdateSessionWindow(ctx, account, resp.Header)
	}

	// 14. Handle normal response
	// Read Anthropic SSE → convert to Responses events → convert to CC format
	estimate := anthropicEstimateSource{
		account:   account,
		body:      wireBody,
		outputCap: resolveIncompleteOutputTokenCap(extractRequestedMaxOutputTokensForProtocol(wireBody, incompleteProtocolAnthropic), resolveModelMaxOutputTokens(s.billingService, account, mappedModel, originalModel)),
		model:     originalModel,
	}
	var result *ForwardResult
	var handleErr error
	if clientStream {
		var popRelease func()
		ctx, popRelease = PushServiceRequestBodyRelease(ctx, c, func(_ *Account) {
			if len(estimate.body) > 0 {
				estimate.precomputedInputToks = estimateRequestInputTokensForProtocol(estimate.body, incompleteProtocolAnthropic, mappedModel, originalModel)
				estimate.hasPrecomputed = true
			}
			estimate.body = nil
			body = nil
			anthropicBody = nil
			wireBody = nil
		})
		TriggerRequestBodyRelease(ctx, c, account)
		popRelease()
		result, handleErr = s.handleCCStreamingFromAnthropic(resp, c, originalModel, mappedModel, reasoningEffort, startTime, includeUsage, estimate)
	} else {
		result, handleErr = s.handleCCBufferedFromAnthropic(resp, c, originalModel, mappedModel, reasoningEffort, startTime, estimate)
	}

	return result, handleErr
}

// extractCCReasoningEffortFromBody reads reasoning effort from a Chat Completions
// request body. It checks both nested (reasoning.effort) and flat (reasoning_effort)
// formats used by OpenAI-compatible clients.
func extractCCReasoningEffortFromBody(body []byte, modelCandidates ...string) *string {
	raw := strings.TrimSpace(gjson.GetBytes(body, "reasoning.effort").String())
	if raw == "" {
		raw = strings.TrimSpace(gjson.GetBytes(body, "reasoning_effort").String())
	}
	if raw == "" {
		return nil
	}
	model := firstNonEmpty(modelCandidates...)
	if model == "" {
		model = strings.TrimSpace(gjson.GetBytes(body, "model").String())
	}
	normalized := normalizeOpenAIReasoningEffortForModel(raw, model)
	if normalized == "" {
		return nil
	}
	return &normalized
}

// handleCCBufferedFromAnthropic reads Anthropic SSE events, assembles the full
// response, then converts Anthropic → Responses → Chat Completions.
func (s *GatewayService) handleCCBufferedFromAnthropic(
	resp *http.Response,
	c *gin.Context,
	originalModel string,
	mappedModel string,
	reasoningEffort *string,
	startTime time.Time,
	estimate anthropicEstimateSource,
) (*ForwardResult, error) {
	requestID := resp.Header.Get("x-request-id")

	scanner := bufio.NewScanner(newUpstreamErrorFrameReader(resp.Body, resolveUpstreamResponseReadLimit(s.cfg)))
	maxLineSize := defaultMaxLineSize
	if s.cfg != nil && s.cfg.Gateway.MaxLineSize > 0 {
		maxLineSize = s.cfg.Gateway.MaxLineSize
	}
	attachSSEScannerBuffer(scanner, nil, maxLineSize)

	var finalResp *apicompat.AnthropicResponse
	var usage ClaudeUsage
	progress := &anthropicStreamProgress{}
	sawStop, sawError := false, false
	guardCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(context.Background(), c)
	// 客户端一走就关上游，不再读完整个应答。
	clientWatch := newAnthropicClientWatch(context.Background(), c, resp.Body)
	defer clientWatch.stop()

	for scanner.Scan() {
		line := scanner.Text()
		// SSE 规范允许 `event:xxx`（冒号后无空格）：Kimi 等 Anthropic 兼容上游
		// 返回紧凑格式，严格匹配 "event: " 会丢弃全部事件（#4653 同根因）。
		eventType, ok := extractOpenAISSEEventLine(line)
		if !ok {
			if anthropicDataOnlyErrorLine(line) {
				sawError = true
			}
			continue
		}
		if eventType == "error" {
			sawError = true
		}

		if !scanner.Scan() {
			break
		}
		payload, ok := extractOpenAISSEDataLine(scanner.Text())
		if !ok {
			continue
		}

		if upstreamFinancialFailureEnvelope([]byte(payload)) && WriteUpstreamFinancialError(c, 0, []byte(payload)) {
			return &ForwardResult{Usage: usage, NonBillableUpstreamError: true}, fmt.Errorf("anthropic upstream financial error")
		}

		var event apicompat.AnthropicStreamEvent
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			continue
		}
		if event.Type == "error" {
			sawError = true
		}
		progress.observeEvent(&event)
		if event.Type == "message_stop" {
			sawStop = true
		}

		// message_start carries the initial response structure and cache usage
		if event.Type == "message_start" && event.Message != nil {
			finalResp = event.Message
			mergeAnthropicUsage(&usage, event.Message.Usage)
		}

		// message_delta carries final usage and stop_reason
		if event.Type == "message_delta" {
			if event.Usage != nil {
				mergeAnthropicUsage(&usage, *event.Usage)
				if finalResp != nil && event.Usage.OutputTokensDetails != nil {
					finalResp.Usage.OutputTokensDetails = event.Usage.OutputTokensDetails
				}
			}
			if event.Delta != nil {
				usage.noteStopReason(event.Delta.StopReason)
				if event.Delta.StopReason != "" && finalResp != nil {
					finalResp.StopReason = apicompat.AnthropicStopReasonPtr(event.Delta.StopReason)
				}
				if event.Delta.StopDetails != nil && finalResp != nil {
					finalResp.StopDetails = event.Delta.StopDetails
				}
			}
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
		if observedBytes := anthropicEventOutputBytes(&event); observedBytes > 0 {
			if topUpErr := streamBalanceGuard.ObserveStreamingOutput(guardCtx, observedBytes); topUpErr != nil {
				_ = resp.Body.Close()
				if !sawStop {
					estimate.fill(&usage, progress, requestID, false, topUpErr)
				}
				status, errType, msg := balanceHoldAbortClientError(topUpErr)
				writeGatewayCCError(c, status, errType, msg)
				responseMsgID := ""
				if finalResp != nil {
					responseMsgID = normalizeUsageTraceID(finalResp.ID)
				}
				return &ForwardResult{
					RequestID:        requestID,
					ResponseMsgID:    responseMsgID,
					UpstreamHeaders:  resp.Header,
					Usage:            usage,
					Model:            originalModel,
					UpstreamModel:    mappedModel,
					ReasoningEffort:  reasoningEffort,
					Stream:           false,
					Duration:         time.Since(startTime),
					IncompleteStream: !sawStop,
					SearchCount:      usage.WebSearchRequests,
				}, wrapStreamOutputHoldTopUpFailure(topUpErr)
			}
		}
	}

	scanErr := scanner.Err()
	if drain := nonStreamDisconnectDrainFromContexts(context.Background(), c); drain != nil {
		if !sawStop && clientWatch.isGone() {
			if drain.TimedOut() {
				return nil, context.DeadlineExceeded
			}
			return nil, context.Canceled
		}
		// Non-stream drain is active and neither drain timeout nor lease-loss closed
		// the upstream body: skip the client-disconnect branch so upstream EOF/errors
		// fall through to the normal unbilled path instead of fabricating usage.
	} else if !sawStop && isGinClientStreamDisconnect(c, false, clientWatch.isGone()) {
		clientWatch.markGone()
		estimate.fill(&usage, progress, requestID, true, scanErr)
		responseMsgID := ""
		if finalResp != nil {
			responseMsgID = finalResp.ID
		}
		return &ForwardResult{
			RequestID:                requestID,
			ResponseMsgID:            responseMsgID,
			UpstreamHeaders:          resp.Header,
			Usage:                    usage,
			Model:                    originalModel,
			UpstreamModel:            mappedModel,
			ReasoningEffort:          reasoningEffort,
			Stream:                   false,
			Duration:                 time.Since(startTime),
			ClientDisconnect:         true,
			IncompleteStream:         !sawStop && !sawError,
			NonBillableUpstreamError: sawError && !sawStop,
			// Anthropic 上游已完成的检索在客户端断开时仍要收费（issue #491）。
			SearchCount: usage.WebSearchRequests,
		}, newAnthropicClientGoneError(anthropicGoneStream, scanErr)
	}
	scanErr = normalizeNonClientCancelError(scanErr)
	if scanErr != nil {
		if !errors.Is(scanErr, context.Canceled) && !errors.Is(scanErr, context.DeadlineExceeded) {
			logger.L().Warn("forward_as_cc buffered: read error",
				zap.Error(scanErr),
				zap.String("request_id", requestID),
			)
		}
	}

	if finalResp == nil {
		writeGatewayCCError(c, http.StatusBadGateway, "server_error", "Upstream stream ended without a response")
		return nil, fmt.Errorf("upstream stream ended without response")
	}

	// The client-visible answer carries what the upstream reported. When the upstream
	// ended without a final usage, only the billed copy is estimated.
	billedUsage := usage
	if !sawStop {
		estimate.fill(&billedUsage, progress, requestID, false, scanErr)
	}

	// Update usage from accumulated delta
	savedOutputDetails := finalResp.Usage.OutputTokensDetails
	finalResp.Usage = claudeUsageToAnthropicUsage(usage)
	if savedOutputDetails != nil {
		finalResp.Usage.OutputTokensDetails = savedOutputDetails
	}

	// Chain: Anthropic → Responses → Chat Completions
	responsesResp := apicompat.AnthropicToResponsesResponse(finalResp)
	ccResp := apicompat.ResponsesToChatCompletions(responsesResp, originalModel)

	if s.responseHeaderFilter != nil {
		responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	}
	// 非流式响应必须是 application/json。上游被强制流式后会返回
	// Content-Type: text/event-stream，经 WriteFilteredHeaders 透传后会污染
	// 响应头；而 c.Data/c.JSON 走 Gin 的 writeContentType（仅当头不存在时才设置），
	// 无法覆盖已存在的 SSE 头。这里显式 Set 强制改回 JSON，避免下游中间层
	// （如 new-api）按 Content-Type 误判为流式。
	c.Writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	// Marshal then bytes-replace so tool name mapping is reversed at byte level
	// (parity with Parrot non-stream flow that marshals → restore → emit).
	if respBytes, err := json.Marshal(ccResp); err == nil {
		respBytes = reverseToolNamesIfPresent(c, respBytes)
		c.Data(http.StatusOK, "application/json; charset=utf-8", respBytes)
	} else {
		c.JSON(http.StatusOK, ccResp)
	}

	if sawStop && !sawError && scanErr == nil {
		s.rateLimitService.observeModelTransientSuccess(context.Background(), c, estimate.account, mappedModel)
	}
	var responseMsgID string
	if finalResp != nil {
		responseMsgID = normalizeUsageTraceID(finalResp.ID)
	}
	return &ForwardResult{
		RequestID:                requestID,
		ResponseMsgID:            responseMsgID,
		UpstreamHeaders:          resp.Header,
		Usage:                    billedUsage,
		NonBillableUpstreamError: sawError && !sawStop,
		Model:                    originalModel,
		UpstreamModel:            mappedModel,
		ReasoningEffort:          reasoningEffort,
		Stream:                   false,
		Duration:                 time.Since(startTime),
		IncompleteStream:         !sawStop && !sawError,
		SearchCount:              billedUsage.WebSearchRequests,
	}, nil
}

// handleCCStreamingFromAnthropic reads Anthropic SSE events, converts each
// to Responses events, then to Chat Completions chunks, and writes them.
func (s *GatewayService) handleCCStreamingFromAnthropic(
	resp *http.Response,
	c *gin.Context,
	originalModel string,
	mappedModel string,
	reasoningEffort *string,
	startTime time.Time,
	includeUsage bool,
	estimate anthropicEstimateSource,
) (*ForwardResult, error) {
	requestID := resp.Header.Get("x-request-id")

	if s.responseHeaderFilter != nil {
		responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	}
	// 上游已确认 2xx 才开始允许 pre-header 心跳写下游（Messages 入口有 gate）。
	ArmOpenAIStreamSSEKeepalive(c)
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.WriteHeader(http.StatusOK)

	directOutcome := newDirectStreamOutcome(context.Background(), c, resp)
	directOutcome.Enable()
	directOutcome.MarkOutputCommitted()
	defer directOutcome.Finish()

	// Use Anthropic→Responses state machine, then convert Responses→CC
	anthState := apicompat.NewAnthropicEventToResponsesState()
	anthState.Model = originalModel
	ccState := apicompat.NewResponsesEventToChatState()
	ccState.Model = originalModel
	ccState.IncludeUsage = includeUsage

	var usage ClaudeUsage
	var firstTokenMs *int
	var responseMsgID string
	firstChunk := true
	clientDisconnected := false
	sawStop, sawError := false, false
	progress := &anthropicStreamProgress{}
	guardCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(context.Background(), c)
	var balanceAbortErr error

	scanner := bufio.NewScanner(newUpstreamErrorFrameReader(resp.Body, resolveUpstreamResponseReadLimit(s.cfg)))
	maxLineSize := defaultMaxLineSize
	if s.cfg != nil && s.cfg.Gateway.MaxLineSize > 0 {
		maxLineSize = s.cfg.Gateway.MaxLineSize
	}
	attachSSEScannerBuffer(scanner, nil, maxLineSize)
	interval := time.Duration(0)
	if s.cfg != nil && s.cfg.Gateway.StreamDataIntervalTimeout > 0 {
		interval = time.Duration(s.cfg.Gateway.StreamDataIntervalTimeout) * time.Second
	}
	pump := newAnthropicNativeLinePump(scanner, interval)
	defer pump.stop()
	defer func() { _ = resp.Body.Close() }()
	clientWatch := newAnthropicClientWatch(context.Background(), c, resp.Body)
	defer clientWatch.stop()
	// 客户端已走：立刻关上游，不再排空。已读入队列的帧仍会处理，已到达的终帧保留真实 usage。
	markClientGone := func(reason string) {
		if clientDisconnected {
			return
		}
		clientDisconnected = true
		clientWatch.markGone()
		logger.L().Info("forward_as_cc stream: client disconnected, upstream connection closed",
			zap.String("request_id", requestID),
			zap.String("reason", reason),
		)
	}

	resultWithUsage := func() *ForwardResult {
		return &ForwardResult{
			RequestID:                requestID,
			ResponseMsgID:            responseMsgID,
			UpstreamHeaders:          resp.Header,
			Usage:                    usage,
			Model:                    originalModel,
			UpstreamModel:            mappedModel,
			ReasoningEffort:          reasoningEffort,
			Stream:                   true,
			Duration:                 time.Since(startTime),
			FirstTokenMs:             firstTokenMs,
			ClientDisconnect:         clientDisconnected,
			IncompleteStream:         !sawStop && !sawError,
			NonBillableUpstreamError: sawError && !sawStop,
			SearchCount:              usage.WebSearchRequests,
		}
	}

	writeChunk := func(chunk apicompat.ChatCompletionsChunk) bool {
		if clientDisconnected {
			return false
		}
		directOutcome.ObserveChatChunk(chunk)
		sse, err := apicompat.ChatChunkToSSE(chunk)
		if err != nil {
			return false
		}
		// Reverse tool name mapping: fake → real, per-chunk bytes.Replace.
		// c 可能持有请求侧注入的 ToolNameRewrite；无则仅做静态前缀还原。
		out := string(reverseToolNamesIfPresent(c, []byte(sse)))
		if _, err := fmt.Fprint(c.Writer, out); err != nil {
			markClientGone("client write failed")
		}
		return false
	}

	processAnthropicEvent := func(event *apicompat.AnthropicStreamEvent) bool {
		if !clientDisconnected && clientWatch.isGoneFast() {
			markClientGone("request context ended")
		}
		if event.Type == "ping" {
			if clientDisconnected {
				return false
			}
			// OpenAI 流客户端不认 event: ping。改写成注释心跳，避免长请求被当断流。
			if _, err := fmt.Fprint(c.Writer, ": ping\n\n"); err != nil {
				markClientGone("client write failed")
				return false
			}
			c.Writer.Flush()
			return false
		}
		if firstChunk {
			firstChunk = false
			ms := int(time.Since(startTime).Milliseconds())
			firstTokenMs = &ms
		}
		if event.Type == "error" {
			sawError = true
		}
		progress.observeEvent(event)

		// Extract usage from message_delta
		if event.Type == "message_delta" && event.Usage != nil {
			mergeAnthropicUsage(&usage, *event.Usage)
		}
		// 违规拒答的 message_delta 可以不带 usage，stop_reason 单独记。
		if event.Type == "message_delta" && event.Delta != nil {
			usage.noteStopReason(event.Delta.StopReason)
		}
		// Also capture usage from message_start (carries cache fields)
		if event.Type == "message_start" && event.Message != nil {
			if responseMsgID == "" && event.Message.ID != "" {
				responseMsgID = normalizeUsageTraceID(event.Message.ID)
			}
			mergeAnthropicUsage(&usage, event.Message.Usage)
		}
		if clientDisconnected {
			return false
		}

		// Chain: Anthropic event → Responses events → CC chunks
		responsesEvents := apicompat.AnthropicEventToResponsesEvents(event, anthState)
		for _, resEvt := range responsesEvents {
			ccChunks := apicompat.ResponsesEventToChatChunks(&resEvt, ccState)
			for _, chunk := range ccChunks {
				if disconnected := writeChunk(chunk); disconnected {
					return true
				}
			}
		}
		if !clientDisconnected {
			c.Writer.Flush()
		}
		if observedBytes := anthropicEventOutputBytes(event); observedBytes > 0 {
			if topUpErr := streamBalanceGuard.ObserveStreamingOutput(guardCtx, observedBytes); topUpErr != nil {
				_ = resp.Body.Close()
				balanceAbortErr = wrapStreamOutputHoldTopUpFailure(topUpErr)
				return true
			}
		}
		return false
	}

	var readErr error
	for {
		line, err := pump.next()
		if err != nil {
			readErr = err
			break
		}
		// 与缓冲路径一致：接受 SSE 紧凑格式（冒号后无空格，#4653 同根因）。
		eventType, ok := extractOpenAISSEEventLine(line)
		if !ok {
			if anthropicDataOnlyErrorLine(line) {
				sawError = true
			}
			continue
		}
		if eventType == "error" {
			sawError = true
		}

		dataLine, err := pump.next()
		if err != nil {
			readErr = err
			break
		}
		payload, ok := extractOpenAISSEDataLine(dataLine)
		if !ok {
			continue
		}

		if upstreamFinancialFailureEnvelope([]byte(payload)) && (clientDisconnected || WriteUpstreamFinancialError(c, 0, []byte(payload))) {
			sawError = true
			directOutcome.MarkFailed()
			return resultWithUsage(), fmt.Errorf("anthropic upstream financial error")
		}

		var event apicompat.AnthropicStreamEvent
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			continue
		}

		if processAnthropicEvent(&event) {
			if balanceAbortErr != nil {
				if !sawStop {
					estimate.fill(&usage, progress, requestID, clientDisconnected, balanceAbortErr)
				}
				return resultWithUsage(), balanceAbortErr
			}
			return resultWithUsage(), nil
		}
		if event.Type == "message_stop" {
			sawStop = true
			break
		}
	}

	// The upstream ended without a terminal frame, so no final usage will arrive.
	// A departed client is billed for the dispatched request; an attached client
	// only for the output that was really produced.
	if !sawStop {
		if isGinClientStreamDisconnect(c, clientDisconnected, clientWatch.isGone()) {
			markClientGone("request context ended")
			estimate.fill(&usage, progress, requestID, true, readErr)
			return resultWithUsage(), newAnthropicClientGoneError(anthropicGoneStream, readErr)
		}
		readErr = normalizeNonClientCancelError(readErr)
		estimate.fill(&usage, progress, requestID, false, readErr)
	}

	if err := readErr; err != nil && !errors.Is(err, io.EOF) {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			logger.L().Warn("forward_as_cc stream: read error",
				zap.Error(err),
				zap.String("request_id", requestID),
			)
		}
		return resultWithUsage(), err
	}

	// Finalize both state machines
	finalResEvents := apicompat.FinalizeAnthropicResponsesStream(anthState)
	for _, resEvt := range finalResEvents {
		ccChunks := apicompat.ResponsesEventToChatChunks(&resEvt, ccState)
		for _, chunk := range ccChunks {
			writeChunk(chunk) //nolint:errcheck
		}
	}
	finalCCChunks := apicompat.FinalizeResponsesChatStream(ccState)
	for _, chunk := range finalCCChunks {
		writeChunk(chunk) //nolint:errcheck
	}

	// Write [DONE] marker
	if !clientDisconnected {
		directOutcome.MarkCompleted()
		if _, err := fmt.Fprint(c.Writer, "data: [DONE]\n\n"); err != nil {
			markClientGone("client write failed")
		}
		c.Writer.Flush()
	}

	if sawStop && !sawError && !clientDisconnected {
		s.rateLimitService.observeModelTransientSuccess(context.Background(), c, estimate.account, mappedModel)
	}
	return resultWithUsage(), nil
}

// writeGatewayCCError writes an error in OpenAI Chat Completions format for
// the Anthropic-upstream CC forwarding path.
func writeGatewayCCError(c *gin.Context, statusCode int, errType, message string) {
	MarkResponseCommitted(c)
	c.JSON(statusCode, gin.H{
		"error": gin.H{
			"type":    errType,
			"message": ClientUpstreamErrorMessage(message),
		},
	})
}
