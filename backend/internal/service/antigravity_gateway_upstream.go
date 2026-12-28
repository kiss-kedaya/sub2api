package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func (s *AntigravityGatewayService) upstreamConfig() *config.Config {
	if s != nil && s.settingService != nil {
		return s.settingService.cfg
	}
	return nil
}

func (s *AntigravityGatewayService) validateUpstreamBaseURL(raw string) (string, error) {
	cfg := s.upstreamConfig()
	if cfg == nil {
		normalized, err := urlvalidator.ValidateURLFormat(raw, false)
		if err != nil {
			return "", fmt.Errorf("invalid base_url: %w", err)
		}
		return normalized, nil
	}
	if !cfg.Security.URLAllowlist.Enabled {
		normalized, err := urlvalidator.ValidateURLFormat(raw, cfg.Security.URLAllowlist.AllowInsecureHTTP)
		if err != nil {
			return "", fmt.Errorf("invalid base_url: %w", err)
		}
		return normalized, nil
	}
	normalized, err := urlvalidator.ValidateHTTPSURL(raw, urlvalidator.ValidationOptions{
		AllowedHosts:     cfg.Security.URLAllowlist.UpstreamHosts,
		RequireAllowlist: true,
		AllowPrivate:     cfg.Security.URLAllowlist.AllowPrivateHosts,
	})
	if err != nil {
		return "", fmt.Errorf("invalid base_url: %w", err)
	}
	return normalized, nil
}

// ForwardUpstream 使用 base_url + /v1/messages + 双 header 认证透传上游 Claude 请求
func (s *AntigravityGatewayService) ForwardUpstream(ctx context.Context, c *gin.Context, account *Account, body []byte) (*ForwardResult, error) {
	beginUpstreamResponseModelObservation(c)
	startTime := time.Now()
	sessionID := getSessionID(c)
	prefix := logPrefix(sessionID, account.Name)

	// 获取上游配置
	baseURL := strings.TrimSpace(account.GetCredential("base_url"))
	apiKey := strings.TrimSpace(account.GetCredential("api_key"))
	if baseURL == "" || apiKey == "" {
		return nil, fmt.Errorf("upstream account missing base_url or api_key")
	}
	validatedBaseURL, err := s.validateUpstreamBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	baseURL = strings.TrimSuffix(validatedBaseURL, "/")

	// 解析请求获取模型信息
	var claudeReq antigravity.ClaudeRequest
	if err := json.Unmarshal(body, &claudeReq); err != nil {
		return nil, fmt.Errorf("parse claude request: %w", err)
	}
	if strings.TrimSpace(claudeReq.Model) == "" {
		return nil, fmt.Errorf("missing model")
	}
	originalModel := claudeReq.Model

	// 构建上游请求 URL
	upstreamURL := buildAnthropicMessagesURL(baseURL)

	// 能力维度 sanitize：Anthropic-compatible 上游透传路径也需要保证 body↔beta header
	// 对称。客户端 anthropic-beta header 不含 context-management-2025-06-27 但 body 带
	// context_management 时 strip，与 Anthropic 直连 / Bedrock / Vertex 路径保持一致。
	clientBeta := c.GetHeader("anthropic-beta")
	if sanitized, changed := sanitizeAnthropicBodyForBetaTokens(body, clientBeta); changed {
		body = sanitized
	}
	if sanitized, changed := sanitizeAnthropicFallbackFields(body, clientBeta); changed {
		body = sanitized
	}
	body = applyOutboundMaxOutputTokensCap(ctx, c, s.settingService, nil, account, body, incompleteProtocolAnthropic, originalModel)

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 创建请求
	attemptCtx, attemptTrace := trackGeminiAttempt(ctx)
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodPost, upstreamURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create upstream request: %w", err)
	}

	// 设置请求头
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("x-api-key", apiKey) // Claude API 兼容

	// 透传 Claude 相关 headers
	if v := c.GetHeader("anthropic-version"); v != "" {
		req.Header.Set("anthropic-version", v)
	}
	if v := clientBeta; v != "" {
		req.Header.Set("anthropic-beta", v)
	}
	if c != nil && c.Request != nil {
		copyAnthropicSigSelfHeader(req.Header, c.Request.Header)
		copyEndUserIDHeader(req.Header, c.Request.Header)
	}

	// 代理 URL
	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}

	// 发送请求
	req = applySelfOperatedAccountOutboundGuard(req, account)
	resp, err := s.httpUpstream.Do(req, proxyURL, account.ID, account.Concurrency)
	releaseUpstreamRequestPayload(req, resp)
	if err != nil {
		if geminiClientGoneCtx(ctx, c) {
			clientErr := ctx.Err()
			if clientErr == nil && c != nil && c.Request != nil {
				clientErr = c.Request.Context().Err()
			}
			if geminiClientCancelDispatched(ctx, c, err, attemptTrace) {
				return geminiClientGoneForwardResultForProtocol(
					"antigravity_usage.client_gone_estimated", account, body, originalModel, originalModel, claudeReq.Stream, startTime, incompleteProtocolAnthropic,
				), clientErr
			}
			return nil, clientErr
		}
		logger.LegacyPrintf("service.antigravity_gateway", "%s upstream request failed: %v", prefix, err)
		return nil, fmt.Errorf("upstream request failed: %w", normalizeNonClientCancelError(err))
	}
	defer func() { _ = resp.Body.Close() }()

	// 处理错误响应
	if resp.StatusCode >= 400 {
		respBody := s.readUpstreamErrorBody(resp)
		safeguardHit := MarkClaudeSafeguardError(c, claudeAccountPlatform(account), resp.StatusCode, respBody, nil)
		if safeguardHit {
			if mark := GetOpsCyberPolicy(c); mark != nil {
				setOpsUpstreamError(c, resp.StatusCode, mark.Message, truncateString(string(respBody), 2048))
			}
		}

		// 429 错误时标记账号限流
		if !safeguardHit && resp.StatusCode == http.StatusTooManyRequests {
			s.handleUpstreamError(ctx, prefix, account, resp.StatusCode, resp.Header, respBody, originalModel, 0, "", false)
		}

		// 透传上游错误
		c.Header("Content-Type", resp.Header.Get("Content-Type"))
		c.Status(resp.StatusCode)
		_, _ = c.Writer.Write(respBody)

		return &ForwardResult{
			Model: originalModel,
		}, nil
	}

	// 处理成功响应（流式/非流式）
	var usage *ClaudeUsage
	var firstTokenMs *int
	var clientDisconnect bool
	var responseErr error
	balanceAborted := false
	goneOutputTokens := 0
	var estimatedInputTokens int
	var hasEstimatedInputTokens bool
	var requestedMaxOutputTokens int
	hasFinalOutput := false
	nonClientInterrupted := false
	incompleteStream := false

	if claudeReq.Stream {
		// 流式响应：透传
		ArmOpenAIStreamSSEKeepalive(c)
		c.Header("Content-Type", "text/event-stream")
		c.Header("Cache-Control", "no-cache")
		c.Header("Connection", "keep-alive")
		c.Header("X-Accel-Buffering", "no")
		c.Status(http.StatusOK)

		var popRelease func()
		ctx, popRelease = PushServiceRequestBodyRelease(ctx, c, func(_ *Account) {
			if len(body) > 0 {
				estimatedInputTokens = estimateRequestInputTokensForProtocol(body, incompleteProtocolAnthropic, originalModel)
				requestedMaxOutputTokens = extractRequestedMaxOutputTokensForProtocol(body, incompleteProtocolAnthropic)
				hasEstimatedInputTokens = true
			}
			body = nil
		})
		TriggerRequestBodyRelease(ctx, c, account)
		streamRes := s.streamUpstreamResponse(c, resp, startTime, account)
		popRelease()
		usage = streamRes.usage
		firstTokenMs = streamRes.firstTokenMs
		clientDisconnect = streamRes.clientDisconnect
		goneOutputTokens = streamRes.outputTokens
		hasFinalOutput = streamRes.hasFinalOutput
		nonClientInterrupted = streamRes.nonClientInterrupted
		balanceAborted = streamRes.balanceAborted
		responseErr = streamRes.balanceAbortErr
		if responseErr == nil {
			responseErr = streamRes.streamErr
		}
		incompleteStream = streamRes.streamErr != nil && !streamRes.sawTerminal
	} else {
		// 非流式响应：有界读取后透传，防止超大上游响应体导致 OOM
		respBody, err := ReadUpstreamResponseBody(resp.Body, s.upstreamConfig(), c, anthropicTooLargeError)
		if err != nil {
			if errors.Is(err, ErrUpstreamResponseBodyTooLarge) {
				return nil, err
			}
			if !geminiClientGoneCtx(ctx, c) {
				return nil, fmt.Errorf("read upstream response: %w", normalizeNonClientCancelError(err))
			}
			// The client left while the body was being read: the upstream is closed by the
			// deferred close above and the accepted request is billed from the estimate.
			clientDisconnect = true
			usage = &ClaudeUsage{}
		} else {
			// 提取 usage
			upstreamResponseModelObserverFromContext(c).ObserveAnthropic(respBody)
			usage = s.extractClaudeUsage(respBody)
			MarkClaudeRefusalPayload(c, claudeAccountPlatform(account), respBody, usage)

			c.Header("Content-Type", resp.Header.Get("Content-Type"))
			c.Status(http.StatusOK)
			_, _ = c.Writer.Write(respBody)
		}
	}
	if usage == nil {
		usage = &ClaudeUsage{}
	}
	if clientDisconnect || balanceAborted {
		// The client left or balance withholding aborted mid-stream: bill what the
		// upstream reported and estimate the rest (gemini_family_incomplete_usage.go).
		event := "antigravity_usage.client_gone_estimated"
		if balanceAborted {
			event = "antigravity_usage.balance_abort_estimated"
		}
		applyIncompleteGeminiUsageWithCapForProtocol(event, account, originalModel, usage, goneOutputTokens, body, estimatedInputTokens, hasEstimatedInputTokens, requestedMaxOutputTokens, hasFinalOutput, incompleteProtocolAnthropic)
	} else if nonClientInterrupted && goneOutputTokens > 0 {
		// Upstream context.Canceled interrupted text output while the client stayed
		// connected: bill only the delivered metered output under the same cap without
		// applying any input estimate. Zero-output interruptions stay unbilled.
		applyIncompleteGeminiOutputOnlyWithCapForProtocol("antigravity_usage.upstream_canceled_output_estimated", account, originalModel, usage, goneOutputTokens, body, requestedMaxOutputTokens, hasFinalOutput, incompleteProtocolAnthropic)
	}

	// 构建计费结果
	duration := time.Since(startTime)
	if responseErr != nil {
		logger.LegacyPrintf("service.antigravity_gateway", "%s status=error duration_ms=%d error=%v", prefix, duration.Milliseconds(), responseErr)
	} else {
		logger.LegacyPrintf("service.antigravity_gateway", "%s status=success duration_ms=%d", prefix, duration.Milliseconds())
	}

	return &ForwardResult{
		Model:                         originalModel,
		UpstreamModel:                 originalModel,
		ResponseMsgID:                 observedUpstreamResponseMessageID(c),
		UpstreamResponseModel:         observedUpstreamResponseModel(c),
		UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
		Stream:                        claudeReq.Stream,
		Duration:                      duration,
		FirstTokenMs:                  firstTokenMs,
		ClientDisconnect:              clientDisconnect,
		IncompleteStream:              incompleteStream,
		UpstreamHeaders:               resp.Header,
		Usage: ClaudeUsage{
			InputTokens:              usage.InputTokens,
			OutputTokens:             usage.OutputTokens,
			CacheReadInputTokens:     usage.CacheReadInputTokens,
			CacheCreationInputTokens: usage.CacheCreationInputTokens,
			CacheReadEstimated:       usage.CacheReadEstimated,
			Refusal:                  usage.Refusal,
		},
	}, responseErr
}

// streamUpstreamResponse 透传上游 SSE 流并提取 Claude usage
func (s *AntigravityGatewayService) streamUpstreamResponse(c *gin.Context, resp *http.Response, startTime time.Time, accounts ...*Account) *antigravityStreamResult {
	platform := PlatformAntigravity
	if len(accounts) > 0 && accounts[0] != nil && strings.TrimSpace(accounts[0].Platform) != "" {
		platform = strings.TrimSpace(accounts[0].Platform)
	}
	if upstreamResponseModelObserverFromContext(c) == nil {
		beginUpstreamResponseModelObservation(c)
	}
	usage := &ClaudeUsage{}
	var firstTokenMs *int

	scanner := bufio.NewScanner(resp.Body)
	maxLineSize := defaultMaxLineSize
	if s.settingService.cfg != nil && s.settingService.cfg.Gateway.MaxLineSize > 0 {
		maxLineSize = s.settingService.cfg.Gateway.MaxLineSize
	}
	attachSSEScannerBuffer(scanner, nil, maxLineSize)

	type scanEvent struct {
		line string
		err  error
	}
	events := make(chan scanEvent, 16)
	done := make(chan struct{})
	sendEvent := func(ev scanEvent) bool {
		select {
		case events <- ev:
			return true
		case <-done:
			return false
		}
	}
	var lastReadAt int64
	atomic.StoreInt64(&lastReadAt, time.Now().UnixNano())
	go func() {
		defer close(events)
		// Must run before close(events): LIFO; a send on a closed channel would panic.
		defer func() {
			if recovered := recover(); recovered != nil {
				logSSEReaderPanic("service.antigravity_gateway", "Antigravity upstream", recovered)
				_ = sendEvent(scanEvent{err: errAntigravitySSEPanic})
			}
		}()
		for scanner.Scan() {
			atomic.StoreInt64(&lastReadAt, time.Now().UnixNano())
			if !sendEvent(scanEvent{line: scanner.Text()}) {
				return
			}
		}
		if err := scanner.Err(); err != nil {
			_ = sendEvent(scanEvent{err: err})
		}
	}()
	defer close(done)

	streamInterval := time.Duration(0)
	if s.settingService.cfg != nil && s.settingService.cfg.Gateway.StreamDataIntervalTimeout > 0 {
		streamInterval = time.Duration(s.settingService.cfg.Gateway.StreamDataIntervalTimeout) * time.Second
	}
	var intervalTicker *time.Ticker
	if streamInterval > 0 {
		intervalTicker = time.NewTicker(streamInterval)
		defer intervalTicker.Stop()
	}
	var intervalCh <-chan time.Time
	if intervalTicker != nil {
		intervalCh = intervalTicker.C
	}

	// 下游 keepalive：防止代理/Cloudflare Tunnel 因连接空闲而断开
	keepaliveInterval := time.Duration(0)
	if s.settingService.cfg != nil && s.settingService.cfg.Gateway.StreamKeepaliveInterval > 0 {
		keepaliveInterval = time.Duration(s.settingService.cfg.Gateway.StreamKeepaliveInterval) * time.Second
	}
	var keepaliveTicker *time.Ticker
	if keepaliveInterval > 0 {
		keepaliveTicker = time.NewTicker(keepaliveInterval)
		defer keepaliveTicker.Stop()
	}
	var keepaliveCh <-chan time.Time
	if keepaliveTicker != nil {
		keepaliveCh = keepaliveTicker.C
	}
	lastDataAt := time.Now()

	flusher, _ := c.Writer.(http.Flusher)
	cw := newAntigravityClientWriter(c.Writer, flusher, "antigravity upstream")
	// The client leaving ends the stream at once; ForwardUpstream's deferred body close
	// hangs up on the upstream (no drain window) and the caller bills what was observed
	// plus the estimates.
	var meter geminiOutputMeter
	hasFinalOutput := false
	sawTerminal := false
	guardCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(context.Background(), c)

	for {
		if cw.Disconnected() || geminiClientGone(c) {
			return &antigravityStreamResult{usage: usage, firstTokenMs: firstTokenMs, clientDisconnect: true, outputTokens: meter.tokens(), hasFinalOutput: hasFinalOutput && usage.OutputTokens > 0}
		}
		select {
		case ev, ok := <-events:
			if !ok {
				finalReported := hasFinalOutput && usage.OutputTokens > 0
				return &antigravityStreamResult{
					usage:            usage,
					firstTokenMs:     firstTokenMs,
					clientDisconnect: cw.Disconnected() || (!finalReported && geminiClientGone(c)),
					outputTokens:     meter.tokens(),
					hasFinalOutput:   finalReported,
				}
			}
			if ev.err != nil {
				if errors.Is(ev.err, errAntigravitySSEPanic) {
					return &antigravityStreamResult{
						usage:                usage,
						firstTokenMs:         firstTokenMs,
						nonClientInterrupted: !sawTerminal,
						outputTokens:         meter.tokens(),
						hasFinalOutput:       hasFinalOutput && usage.OutputTokens > 0,
						sawTerminal:          sawTerminal,
						streamErr:            errAntigravitySSEPanic,
					}
				}
				if disconnect, handled := handleStreamReadError(ev.err, isGinClientStreamDisconnect(c, cw.Disconnected(), geminiClientGone(c)), "antigravity upstream"); handled {
					return &antigravityStreamResult{usage: usage, firstTokenMs: firstTokenMs, clientDisconnect: disconnect, outputTokens: meter.tokens(), hasFinalOutput: hasFinalOutput && usage.OutputTokens > 0}
				}
				logger.LegacyPrintf("service.antigravity_gateway", "Stream read error (antigravity upstream): %v", normalizeNonClientCancelError(ev.err))
				return &antigravityStreamResult{
					usage:                usage,
					firstTokenMs:         firstTokenMs,
					nonClientInterrupted: errors.Is(ev.err, context.Canceled),
					outputTokens:         meter.tokens(),
					hasFinalOutput:       hasFinalOutput && usage.OutputTokens > 0,
				}
			}

			lastDataAt = time.Now()

			line := ev.line
			if strings.HasPrefix(line, "event:") {
				if anthropicStreamEventIsTerminal(strings.TrimPrefix(line, "event:"), "") {
					sawTerminal = true
				}
			} else if data, ok := extractAnthropicSSEDataLine(line); ok {
				if anthropicStreamEventIsTerminal("", data) {
					sawTerminal = true
				}
				upstreamResponseModelObserverFromContext(c).ObserveAnthropic([]byte(strings.TrimSpace(data)))
				// 记录首 token 时间（忽略仅保活的 ping 事件）
				if firstTokenMs == nil && !anthropicStreamDataIsPing(data) {
					ms := int(time.Since(startTime).Milliseconds())
					firstTokenMs = &ms
				}
			}

			// 尝试从 message_delta 或 message_stop 事件提取 usage
			s.extractSSEUsage(line, usage)
			if data, ok := extractAnthropicSSEDataLine(line); ok {
				trimmedData := []byte(strings.TrimSpace(data))
				if strings.EqualFold(strings.TrimSpace(gjson.GetBytes(trimmedData, "type").String()), "error") {
					if MarkClaudeSafeguardError(c, platform, http.StatusOK, trimmedData, usage) {
						UpdateOpsCyberPolicyUsage(c, usage.InputTokens+usage.CacheCreationInputTokens+usage.CacheReadInputTokens, usage.OutputTokens)
					}
				} else if MarkClaudeRefusalPayload(c, platform, trimmedData, usage) {
					UpdateOpsCyberPolicyUsage(c, usage.InputTokens+usage.CacheCreationInputTokens+usage.CacheReadInputTokens, usage.OutputTokens)
				}
			}
			if anthropicSSELineHasFinalOutput(line) {
				hasFinalOutput = true
			}
			observedBytes := meter.observeAnthropicSSELine(line)

			// 透传行
			cw.Fprintf("%s\n", line)
			if observedBytes > 0 {
				if topUpErr := streamBalanceGuard.ObserveStreamingOutput(guardCtx, observedBytes); topUpErr != nil {
					if line != "" {
						cw.Fprintf("\n")
					}
					_ = resp.Body.Close()
					logger.LegacyPrintf("service.antigravity_gateway", "Stream output hold top-up failed, aborting upstream (antigravity upstream): error=%v", topUpErr)
					return &antigravityStreamResult{
						usage:            usage,
						firstTokenMs:     firstTokenMs,
						clientDisconnect: cw.Disconnected(),
						outputTokens:     meter.tokens(),
						hasFinalOutput:   hasFinalOutput && usage.OutputTokens > 0,
						balanceAborted:   true,
						balanceAbortErr:  wrapStreamOutputHoldTopUpFailure(topUpErr),
					}
				}
			}

		case <-intervalCh:
			lastRead := time.Unix(0, atomic.LoadInt64(&lastReadAt))
			if time.Since(lastRead) < streamInterval {
				continue
			}
			if cw.Disconnected() || geminiClientGone(c) {
				logger.LegacyPrintf("service.antigravity_gateway", "Upstream timeout after client disconnect (antigravity upstream), returning collected usage")
				return &antigravityStreamResult{usage: usage, firstTokenMs: firstTokenMs, clientDisconnect: true, outputTokens: meter.tokens(), hasFinalOutput: hasFinalOutput && usage.OutputTokens > 0}
			}
			logger.LegacyPrintf("service.antigravity_gateway", "Stream data interval timeout (antigravity upstream)")
			return &antigravityStreamResult{usage: usage, firstTokenMs: firstTokenMs, outputTokens: meter.tokens(), hasFinalOutput: hasFinalOutput && usage.OutputTokens > 0}

		case <-keepaliveCh:
			if cw.Disconnected() {
				continue
			}
			if time.Since(lastDataAt) < keepaliveInterval {
				continue
			}
			// SSE ping 事件：Anthropic 原生格式，客户端会正确处理，
			// 同时保持连接活跃防止 Cloudflare Tunnel 等代理断开
			if !cw.Fprintf("event: ping\ndata: {\"type\": \"ping\"}\n\n") {
				logger.LegacyPrintf("service.antigravity_gateway", "Client disconnected during keepalive ping (antigravity upstream), closing upstream")
				continue
			}
		}
	}
}

// extractSSEUsage 从 SSE data 行中提取 Claude usage（用于流式透传场景）
//
// Anthropic streaming 的 usage 字段分布在两类事件中：
//   - message_start：嵌套在 event.message.usage（input_tokens、cache_creation_input_tokens、
//     cache_read_input_tokens 等输入侧字段）
//   - message_delta：位于顶层 event.usage（流结束时的最终 output_tokens）
//
// 仅读取顶层 event.usage 会漏掉 message_start 的输入侧字段，导致流式透传请求落库的
// usage_logs 记录 input_tokens=0。
func (s *AntigravityGatewayService) extractSSEUsage(line string, usage *ClaudeUsage) {
	if !strings.HasPrefix(line, "data: ") {
		return
	}
	dataStr := strings.TrimPrefix(line, "data: ")
	if !strings.Contains(dataStr, "usage") && !strings.Contains(dataStr, `\u`) {
		return
	}
	var event map[string]any
	if json.Unmarshal([]byte(dataStr), &event) != nil {
		return
	}
	var u map[string]any
	if eventType, _ := event["type"].(string); eventType == "message_start" {
		if msg, ok := event["message"].(map[string]any); ok {
			u, _ = msg["usage"].(map[string]any)
		}
	} else {
		u, _ = event["usage"].(map[string]any)
	}
	if u == nil {
		return
	}
	if v, ok := u["input_tokens"].(float64); ok && int(v) > 0 {
		usage.InputTokens = int(v)
	}
	if v, ok := u["output_tokens"].(float64); ok && int(v) > 0 {
		usage.OutputTokens = int(v)
	}
	if v, ok := u["cache_read_input_tokens"].(float64); ok && int(v) > 0 {
		usage.CacheReadInputTokens = int(v)
	}
	if v, ok := u["cache_creation_input_tokens"].(float64); ok && int(v) > 0 {
		usage.CacheCreationInputTokens = int(v)
	}
	// 解析嵌套的 cache_creation 对象中的 5m/1h 明细
	if cc, ok := u["cache_creation"].(map[string]any); ok {
		if v, ok := cc["ephemeral_5m_input_tokens"].(float64); ok {
			usage.CacheCreation5mTokens = int(v)
		}
		if v, ok := cc["ephemeral_1h_input_tokens"].(float64); ok {
			usage.CacheCreation1hTokens = int(v)
		}
	}
}

// extractClaudeUsage 从非流式 Claude 响应提取 usage
func (s *AntigravityGatewayService) extractClaudeUsage(body []byte) *ClaudeUsage {
	usage := &ClaudeUsage{}
	var resp map[string]any
	if json.Unmarshal(body, &resp) != nil {
		return usage
	}
	if u, ok := resp["usage"].(map[string]any); ok {
		if v, ok := u["input_tokens"].(float64); ok {
			usage.InputTokens = int(v)
		}
		if v, ok := u["output_tokens"].(float64); ok {
			usage.OutputTokens = int(v)
		}
		if v, ok := u["cache_read_input_tokens"].(float64); ok {
			usage.CacheReadInputTokens = int(v)
		}
		if v, ok := u["cache_creation_input_tokens"].(float64); ok {
			usage.CacheCreationInputTokens = int(v)
		}
		// 解析嵌套的 cache_creation 对象中的 5m/1h 明细
		if cc, ok := u["cache_creation"].(map[string]any); ok {
			if v, ok := cc["ephemeral_5m_input_tokens"].(float64); ok {
				usage.CacheCreation5mTokens = int(v)
			}
			if v, ok := cc["ephemeral_1h_input_tokens"].(float64); ok {
				usage.CacheCreation1hTokens = int(v)
			}
		}
	}
	return usage
}
