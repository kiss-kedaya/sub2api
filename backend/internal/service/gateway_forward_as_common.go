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
	"go.uber.org/zap"
)

func resolveAnthropicBridgeMappedModel(account *Account, originalModel string) string {
	mappedModel := originalModel
	if account.Type == AccountTypeAPIKey || account.Type == AccountTypeServiceAccount {
		mappedModel = account.GetMappedModel(originalModel)
	}
	if mappedModel == originalModel && account.Platform == PlatformAnthropic && account.Type == AccountTypeServiceAccount {
		if normalized := normalizeVertexAnthropicModelID(claude.NormalizeModelID(originalModel)); normalized != originalModel {
			mappedModel = normalized
		}
	} else if mappedModel == originalModel && account.Platform == PlatformAnthropic && account.Type != AccountTypeAPIKey {
		if normalized := claude.NormalizeModelID(originalModel); normalized != originalModel {
			mappedModel = normalized
		}
	}
	return mappedModel
}

type anthropicBridgeForwardSpec struct {
	startTime                   time.Time
	originalModel               string
	mappedModel                 string
	clientStream                bool
	reasoningEffort             *string
	anthropicSystem             any
	anthropicBody               []byte
	kimiMediaValidationEndpoint kimiMediaEndpoint
	mergeInboundQuery           bool
	retrySignatureStrip         bool
	writeNonFailoverError       func(c *gin.Context, statusCode int, respBody []byte, upstreamMsg string)
	releaseCallerBuffers        func()
	handleStreaming             func(resp *http.Response, estimate anthropicEstimateSource) (*ForwardResult, error)
	handleBuffered              func(resp *http.Response, estimate anthropicEstimateSource) (*ForwardResult, error)
}

func (s *GatewayService) forwardAnthropicBridgeRequest(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	spec anthropicBridgeForwardSpec,
) (*ForwardResult, error) {
	anthropicBody := spec.anthropicBody
	mappedModel := spec.mappedModel
	originalModel := spec.originalModel
	clientStream := spec.clientStream
	reasoningEffort := spec.reasoningEffort
	startTime := spec.startTime
	reqStream := true

	// Apply Claude Code mimicry for OAuth accounts (OpenAI-protocol endpoints are never Claude Code clients).
	shouldMimicClaudeCode := account.IsOAuth()
	if shouldMimicClaudeCode {
		anthropicBody = s.applyClaudeCodeOAuthMimicryToBody(ctx, c, account, anthropicBody, spec.anthropicSystem, mappedModel)
	}

	// Apply the same key/global TTL policy as native Messages requests.
	if updatedBody, applyTTL := s.applyAnthropicCacheTTLForRequest(ctx, c, account, anthropicBody); applyTTL {
		anthropicBody = updatedBody
	}

	// Enforce cache_control block limit and TTL ordering.
	anthropicBody = enforceCacheControlLimit(anthropicBody)
	anthropicBody = normalizeCacheControlTTLOrder(anthropicBody)

	// Rewrite thinking for Claude 5.x adaptive-only models when enabled.
	anthropicBody = s.settingService.RewriteAnthropicThinkingForModel(ctx, anthropicBody, mappedModel)
	if inlinedBody, inlined, inlineErr := inlineKimiMediaURLsForRequest(ctx, c, account, mappedModel, anthropicBody, kimiMediaEndpointMessages, s.cfg); inlineErr != nil {
		writeKimiMediaValidationError(c, spec.kimiMediaValidationEndpoint, inlineErr)
		return nil, inlineErr
	} else if inlined {
		anthropicBody = inlinedBody
	}

	token, tokenType, err := s.GetAccessToken(ctx, account)
	if err != nil {
		return nil, fmt.Errorf("get access token: %w", err)
	}

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}

	// Build and send request, recovering a concurrent token rotation once.
	// The call ends with the client: a departed client closes the upstream at once.
	upstream := newAnthropicUpstreamCall(ctx, c, reqStream)
	defer upstream.close()
	var (
		upstreamReq *http.Request
		wireBody    []byte
		resp        *http.Response
	)
	for retriedRotatedToken, retriedSignature := false, false; ; {
		upstreamReq, wireBody, err = s.buildUpstreamRequest(upstream.attempt(), c, account, anthropicBody, token, tokenType, mappedModel, reqStream, shouldMimicClaudeCode)
		if err != nil {
			return nil, fmt.Errorf("build upstream request: %w", err)
		}
		if spec.mergeInboundQuery {
			mergeInboundQueryParams(upstreamReq, c)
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
		if spec.retrySignatureStrip && resp.StatusCode == http.StatusBadRequest && !retriedSignature {
			// A replayed signature the upstream rejects: retry once without thinking blocks.
			// This does not read the rectifier switches (Enabled, ThinkingSignatureEnabled,
			// APIKeySignatureEnabled): main never sent these blocks on this path, so an API key
			// account on default settings would otherwise get a 400 that main did not produce.
			if deletions := thinkingBlockDeletions(anthropicBody); len(deletions) > 0 {
				respBody, _ := s.readUpstreamErrorBody(resp)
				_ = resp.Body.Close()
				resp.Body = io.NopCloser(bytes.NewReader(respBody))
				// settingService only supplies the custom API key keywords and may be nil.
				if s.isThinkingBlockSignatureError(respBody) || (s.settingService != nil && s.isSignatureErrorPattern(ctx, account, respBody)) {
					if retryBody, ok := applyThinkingBlockDeletions(anthropicBody, deletions); ok {
						anthropicBody = retryBody
						retriedSignature = true
						continue
					}
				}
			}
		}
		break
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		respBody, _ := s.readUpstreamErrorBody(resp)
		_ = resp.Body.Close()
		resp.Body = io.NopCloser(bytes.NewReader(respBody))

		upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(respBody))
		upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)

		safeguardHit := MarkClaudeSafeguardError(c, claudeAccountPlatform(account), resp.StatusCode, respBody, nil)

		if !safeguardHit && s.shouldFailoverUpstreamResponse(resp.StatusCode, resp.Header, respBody) {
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
		spec.writeNonFailoverError(c, resp.StatusCode, respBody, upstreamMsg)
		return nil, fmt.Errorf("upstream error: %d %s", resp.StatusCode, upstreamMsg)
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 && s.rateLimitService != nil && account.IsAnthropicOAuthOrSetupToken() {
		s.rateLimitService.UpdateSessionWindow(ctx, account, resp.Header)
	}

	estimate := anthropicEstimateSource{
		account:   account,
		body:      wireBody,
		outputCap: resolveIncompleteOutputTokenCap(extractRequestedMaxOutputTokensForProtocol(wireBody, incompleteProtocolAnthropic), resolveModelMaxOutputTokens(s.billingService, account, mappedModel, originalModel)),
		model:     originalModel,
	}
	if clientStream {
		var popRelease func()
		ctx, popRelease = PushServiceRequestBodyRelease(ctx, c, func(_ *Account) {
			if len(estimate.body) > 0 {
				estimate.precomputedInputToks = estimateRequestInputTokensForProtocol(estimate.body, incompleteProtocolAnthropic, mappedModel, originalModel)
				estimate.hasPrecomputed = true
			}
			estimate.body = nil
			anthropicBody = nil
			spec.anthropicBody = nil
			wireBody = nil
			if spec.releaseCallerBuffers != nil {
				spec.releaseCallerBuffers()
			}
		})
		TriggerRequestBodyRelease(ctx, c, account)
		popRelease()
		return spec.handleStreaming(resp, estimate)
	}
	return spec.handleBuffered(resp, estimate)
}

type anthropicBridgeBufferedSpec struct {
	logPrefix       string
	logParseError   bool
	originalModel   string
	mappedModel     string
	reasoningEffort *string
	startTime       time.Time
	estimate        anthropicEstimateSource
	writeError      func(c *gin.Context, statusCode int, codeOrType, message string)
	convertResponse func(finalResp *apicompat.AnthropicResponse) any
	transformBytes  func(respBytes []byte) ([]byte, error)
}

func (s *GatewayService) handleAnthropicBridgeBufferedResponse(
	resp *http.Response,
	c *gin.Context,
	spec anthropicBridgeBufferedSpec,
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
		eventType, ok := parseAnthropicSSEField(line, "event")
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
		payload, ok := parseAnthropicSSEField(scanner.Text(), "data")
		if !ok {
			continue
		}

		if upstreamFinancialFailureEnvelope([]byte(payload)) && WriteUpstreamFinancialError(c, 0, []byte(payload)) {
			return &ForwardResult{Usage: usage, NonBillableUpstreamError: true}, fmt.Errorf("anthropic upstream financial error")
		}

		var event apicompat.AnthropicStreamEvent
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			if spec.logParseError {
				logger.L().Warn(spec.logPrefix+" buffered: failed to parse event",
					zap.Error(err),
					zap.String("request_id", requestID),
					zap.String("event_type", eventType),
				)
			}
			continue
		}
		if event.Type == "error" || eventType == "error" {
			sawError = true
			MarkClaudeSafeguardError(c, claudeAccountPlatform(spec.estimate.account), http.StatusOK, []byte(payload), &usage)
		} else {
			MarkClaudeRefusalPayload(c, claudeAccountPlatform(spec.estimate.account), []byte(payload), &usage)
		}
		progress.observeEvent(&event)
		if event.Type == "message_stop" {
			sawStop = true
		}

		if event.Type == "message_start" && event.Message != nil {
			finalResp = event.Message
			mergeAnthropicUsage(&usage, event.Message.Usage)
		}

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
				case "signature_delta":
					finalResp.Content[idx].Signature += event.Delta.Signature
				case "input_json_delta":
					finalResp.Content[idx].Input = appendRawJSON(finalResp.Content[idx].Input, event.Delta.PartialJSON)
				}
			}
		}
		if observedBytes := anthropicEventOutputBytes(&event); observedBytes > 0 {
			if topUpErr := streamBalanceGuard.ObserveStreamingOutput(guardCtx, observedBytes); topUpErr != nil {
				_ = resp.Body.Close()
				if !sawStop {
					spec.estimate.fill(&usage, progress, requestID, false, topUpErr)
				}
				status, code, msg := balanceHoldAbortClientError(topUpErr)
				spec.writeError(c, status, code, msg)
				responseMsgID := ""
				if finalResp != nil {
					responseMsgID = normalizeUsageTraceID(finalResp.ID)
				}
				return &ForwardResult{
					RequestID:        requestID,
					ResponseMsgID:    responseMsgID,
					UpstreamHeaders:  resp.Header,
					Usage:            usage,
					Model:            spec.originalModel,
					UpstreamModel:    spec.mappedModel,
					ReasoningEffort:  spec.reasoningEffort,
					Stream:           false,
					Duration:         time.Since(spec.startTime),
					IncompleteStream: !sawStop,
					SearchCount:      anthropicNativeSearchCount(spec.estimate.account, usage.WebSearchRequests),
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
	} else if !sawStop && isGinClientStreamDisconnect(c, false, clientWatch.isGone()) {
		clientWatch.markGone()
		spec.estimate.fill(&usage, progress, requestID, true, scanErr)
		responseMsgID := ""
		if finalResp != nil {
			responseMsgID = finalResp.ID
		}
		return &ForwardResult{
			RequestID:                requestID,
			ResponseMsgID:            responseMsgID,
			UpstreamHeaders:          resp.Header,
			Usage:                    usage,
			Model:                    spec.originalModel,
			UpstreamModel:            spec.mappedModel,
			ReasoningEffort:          spec.reasoningEffort,
			Stream:                   false,
			Duration:                 time.Since(spec.startTime),
			ClientDisconnect:         true,
			IncompleteStream:         !sawStop && !sawError,
			NonBillableUpstreamError: sawError && !sawStop,
			SearchCount:              anthropicNativeSearchCount(spec.estimate.account, usage.WebSearchRequests),
		}, newAnthropicClientGoneError(anthropicGoneStream, scanErr)
	}
	scanErr = normalizeNonClientCancelError(scanErr)
	if scanErr != nil {
		if !errors.Is(scanErr, context.Canceled) && !errors.Is(scanErr, context.DeadlineExceeded) {
			logger.L().Warn(spec.logPrefix+" buffered: read error",
				zap.Error(scanErr),
				zap.String("request_id", requestID),
			)
		}
	}

	if finalResp == nil {
		spec.writeError(c, http.StatusBadGateway, "server_error", "Upstream stream ended without a response")
		return nil, fmt.Errorf("upstream stream ended without response")
	}

	// The client-visible answer carries what the upstream reported. When the upstream
	// ended without a final usage, only the billed copy is estimated.
	billedUsage := usage
	if !sawStop {
		spec.estimate.fill(&billedUsage, progress, requestID, false, scanErr)
	}

	savedOutputDetails := finalResp.Usage.OutputTokensDetails
	finalResp.Usage = claudeUsageToAnthropicUsage(usage)
	if savedOutputDetails != nil {
		finalResp.Usage.OutputTokensDetails = savedOutputDetails
	}

	convertedResp := spec.convertResponse(finalResp)

	if s.responseHeaderFilter != nil {
		responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	}
	// 非流式响应必须是 application/json。上游被强制流式后会返回
	// Content-Type: text/event-stream，经 WriteFilteredHeaders 透传后会污染响应头。
	c.Writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	if respBytes, err := json.Marshal(convertedResp); err == nil {
		respBytes = reverseToolNamesIfPresent(c, respBytes)
		if spec.transformBytes != nil {
			respBytes, err = spec.transformBytes(respBytes)
			if err != nil {
				return nil, err
			}
		}
		c.Data(http.StatusOK, "application/json; charset=utf-8", respBytes)
	} else {
		c.JSON(http.StatusOK, convertedResp)
	}

	if sawStop && !sawError && scanErr == nil {
		s.rateLimitService.observeModelTransientSuccess(context.Background(), c, spec.estimate.account, spec.mappedModel)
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
		Model:                    spec.originalModel,
		UpstreamModel:            spec.mappedModel,
		ReasoningEffort:          spec.reasoningEffort,
		Stream:                   false,
		Duration:                 time.Since(spec.startTime),
		IncompleteStream:         !sawStop && !sawError,
		SearchCount:              anthropicNativeSearchCount(spec.estimate.account, billedUsage.WebSearchRequests),
	}, nil
}

type anthropicBridgeStreamSpec struct {
	logPrefix       string
	logParseError   bool
	originalModel   string
	mappedModel     string
	reasoningEffort *string
	startTime       time.Time
	estimate        anthropicEstimateSource
	handlePing      func(c *gin.Context, isDisconnected func() bool, markClientGone func(string)) bool
	emitEvent       func(c *gin.Context, event *apicompat.AnthropicStreamEvent, directOutcome *directStreamOutcome, isDisconnected func() bool, markClientGone func(string)) (stopNow bool, skipBalanceObserve bool)
	finalize        func(c *gin.Context, directOutcome *directStreamOutcome, isDisconnected func() bool, markClientGone func(string))
}

func (s *GatewayService) handleAnthropicBridgeStreamingResponse(
	resp *http.Response,
	c *gin.Context,
	spec anthropicBridgeStreamSpec,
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

	isDisconnected := func() bool { return clientDisconnected }
	markClientGone := func(reason string) {
		if clientDisconnected {
			return
		}
		clientDisconnected = true
		clientWatch.markGone()
		logger.L().Info(spec.logPrefix+" stream: client disconnected, upstream connection closed",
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
			Model:                    spec.originalModel,
			UpstreamModel:            spec.mappedModel,
			ReasoningEffort:          spec.reasoningEffort,
			Stream:                   true,
			Duration:                 time.Since(spec.startTime),
			FirstTokenMs:             firstTokenMs,
			ClientDisconnect:         clientDisconnected,
			IncompleteStream:         !sawStop && !sawError,
			NonBillableUpstreamError: sawError && !sawStop,
			SearchCount:              anthropicNativeSearchCount(spec.estimate.account, usage.WebSearchRequests),
		}
	}

	processEvent := func(event *apicompat.AnthropicStreamEvent) bool {
		if !clientDisconnected && clientWatch.isGoneFast() {
			markClientGone("request context ended")
		}
		if event.Type == "ping" && spec.handlePing != nil {
			if spec.handlePing(c, isDisconnected, markClientGone) {
				return false
			}
		}
		if firstChunk {
			firstChunk = false
			ms := int(time.Since(spec.startTime).Milliseconds())
			firstTokenMs = &ms
		}
		if event.Type == "error" {
			sawError = true
		}
		progress.observeEvent(event)

		if event.Type == "message_delta" && event.Usage != nil {
			mergeAnthropicUsage(&usage, *event.Usage)
		}
		if event.Type == "message_delta" && event.Delta != nil {
			usage.noteStopReason(event.Delta.StopReason)
		}
		if event.Type == "message_start" && event.Message != nil {
			if responseMsgID == "" && event.Message.ID != "" {
				responseMsgID = normalizeUsageTraceID(event.Message.ID)
			}
			mergeAnthropicUsage(&usage, event.Message.Usage)
		}
		if clientDisconnected {
			return false
		}

		stopNow, skipBalanceObserve := spec.emitEvent(c, event, directOutcome, isDisconnected, markClientGone)
		if stopNow {
			return true
		}
		if skipBalanceObserve {
			return false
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
		eventType, ok := parseAnthropicSSEField(line, "event")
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
		payload, ok := parseAnthropicSSEField(dataLine, "data")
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
			if spec.logParseError {
				logger.L().Warn(spec.logPrefix+" stream: failed to parse event",
					zap.Error(err),
					zap.String("request_id", requestID),
					zap.String("event_type", eventType),
				)
			}
			continue
		}

		if event.Type == "error" || eventType == "error" {
			sawError = true
			MarkClaudeSafeguardError(c, claudeAccountPlatform(spec.estimate.account), http.StatusOK, []byte(payload), &usage)
		} else {
			MarkClaudeRefusalPayload(c, claudeAccountPlatform(spec.estimate.account), []byte(payload), &usage)
		}

		if processEvent(&event) {
			if balanceAbortErr != nil {
				if !sawStop {
					spec.estimate.fill(&usage, progress, requestID, clientDisconnected, balanceAbortErr)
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

	if !sawStop {
		if isGinClientStreamDisconnect(c, clientDisconnected, clientWatch.isGone()) {
			markClientGone("request context ended")
			spec.estimate.fill(&usage, progress, requestID, true, readErr)
			return resultWithUsage(), newAnthropicClientGoneError(anthropicGoneStream, readErr)
		}
		readErr = normalizeNonClientCancelError(readErr)
		spec.estimate.fill(&usage, progress, requestID, false, readErr)
	}

	if err := readErr; err != nil && !errors.Is(err, io.EOF) {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			logger.L().Warn(spec.logPrefix+" stream: read error",
				zap.Error(err),
				zap.String("request_id", requestID),
			)
		}
		return resultWithUsage(), err
	}

	spec.finalize(c, directOutcome, isDisconnected, markClientGone)
	UpdateOpsCyberPolicyUsage(c, usage.InputTokens+usage.CacheCreationInputTokens+usage.CacheReadInputTokens, usage.OutputTokens)

	if sawStop && !sawError && !clientDisconnected {
		s.rateLimitService.observeModelTransientSuccess(context.Background(), c, spec.estimate.account, spec.mappedModel)
	}
	return resultWithUsage(), nil
}
