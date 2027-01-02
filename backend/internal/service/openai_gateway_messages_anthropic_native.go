package service

// 国产供应商（kimi/zhipu/deepseek）原生 Anthropic 端点直通路径。
//
// 当账号 credentials["api_protocol"] = "anthropic" 时，入站 /v1/messages 请求
// 不再做 Anthropic→CC→Anthropic 双重转换，而是零转换直通供应商的官方
// Anthropic 兼容端点（如 https://open.bigmodel.cn/api/anthropic/v1/messages），
// 适配 Claude Code 等原生 Anthropic 客户端。转发骨架以
// gateway_anthropic_passthrough.go 的 APIKey 透传为模板（字节级 SSE 中继 +
// usage 解析），错误/failover 语义对齐 OpenAI 网关其他路径
// （failoverOpenAIUpstreamHTTPError / handleAnthropicErrorResponse）。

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
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/streamengine"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Match cc-switch's protocol selection: native endpoints win over conversion,
// but managed Codex OAuth credentials must keep their Responses wire protocol.
// Adaptive is not proof that a native Messages endpoint exists (e.g. Gemini).
func shouldForwardMessagesViaNativeAnthropic(account *Account) bool {
	if account == nil || account.UsesOpenAICodexProtocol() {
		return false
	}
	return account.IsAnthropicProtocol() ||
		(account.IsAdaptiveAPIProtocol() && strings.TrimSpace(account.GetAnthropicProtocolBaseURL()) != "")
}

// forwardAnthropicViaNativeAnthropicEndpoint 将 Anthropic Messages 请求零转换
// 直通到国产供应商的原生 Anthropic 端点。仅做模型名映射与少量 body 清洗
// （空文本块 / web-search 历史块），协议本身不转换。
func (s *OpenAIGatewayService) forwardAnthropicViaNativeAnthropicEndpoint(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	defaultMappedModel string,
) (*OpenAIForwardResult, error) {
	startTime := time.Now()

	originalModel := strings.TrimSpace(gjson.GetBytes(body, "model").String())
	if originalModel == "" {
		writeAnthropicError(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return nil, fmt.Errorf("missing model in request")
	}
	clientStream := gjson.GetBytes(body, "stream").Bool()

	billingModel := resolveOpenAIForwardModel(account, originalModel, defaultMappedModel)
	upstreamModel := normalizeOpenAIModelForUpstream(account, billingModel)
	if upstreamModel != originalModel {
		rewritten, err := sjson.SetBytes(body, "model", upstreamModel)
		if err != nil {
			return nil, fmt.Errorf("rewrite model: %w", err)
		}
		body = rewritten
	}
	if policyBody, changed, policyErr := ApplyAnthropicReasoningEffortPolicyFromContext(ctx, body); policyErr != nil {
		if IsReasoningEffortPolicyDenied(policyErr) {
			MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
			writeAnthropicError(c, http.StatusForbidden, "forbidden_error", policyErr.Error())
		}
		return nil, policyErr
	} else if changed {
		body = policyBody
	}
	if normalized, changed := NormalizeGLM53AnthropicThinking(body, upstreamModel); changed {
		body = normalized
	}
	if enforcedBody, enforced := enforceMiniMaxToolChoice(account, body, minimaxToolChoiceProtocolMessages); enforced {
		body = enforcedBody
	}
	// 供应商原生 Anthropic 端点也可能代理 Claude 5.x 模型：套用同一条
	// thinking 协议门（非 Claude 5.x 模型名直接 no-op，不解析 body）。
	// 改写开关默认关闭：关闭时 body 原样，thinking 一个字节都不动。
	body = s.settingService.RewriteAnthropicThinkingForModel(ctx, body, upstreamModel)
	// DeepSeek's Anthropic-compatible endpoint requires the assistant turn
	// that produced a tool call to replay its thinking block. Claude Code drops
	// it when rewriting history, so fill an empty slot with a neutral
	// placeholder before the request leaves this path.
	if rewritten, applied := ensureDeepSeekThinkingReplayPlaceholders(body, upstreamModel); applied {
		body = rewritten
	}

	// 记录客户端请求的推理强度：优先 Claude 协议的 output_config.effort；
	// 缺失且 thinking 已启用时，按国产 passback-required 模型兜底为 high
	// （对齐 Anthropic 网关 gateway_handler 的记录语义，避免该路径长期落 NULL）。
	requestedReasoningEffort := NormalizeClaudeOutputEffort(gjson.GetBytes(body, "output_config.effort").String())
	reasoningEffort := ApplyThinkingEnabledFallback(
		requestedReasoningEffort,
		body,
		billingModel,
	)

	// 与 Anthropic 平台 passthrough 相同的 pre-filter：剥离空文本块与上游
	// 无法接受的 web-search 历史块（GLM/Kimi/DeepSeek 对 server_tool_use 400）。
	if account.Platform != PlatformDeepseek {
		body = StripEmptyTextBlocks(body)
		body = FilterWebSearchHistoryBlocks(body, upstreamModel)
	}
	if inlinedBody, inlined, inlineErr := inlineKimiMediaURLsForRequest(ctx, c, account, upstreamModel, body, kimiMediaEndpointMessages, s.cfg); inlineErr != nil {
		writeKimiMediaValidationError(c, kimiMediaEndpointMessages, inlineErr)
		return nil, inlineErr
	} else if inlined {
		body = inlinedBody
	}

	logger.LegacyPrintf("service.gateway", "[CN Anthropic 直通] account=%d(%s) platform=%s model=%s upstream=%s stream=%v",
		account.ID, account.Name, account.Platform, originalModel, upstreamModel, clientStream)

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
	upstreamCtx, releaseUpstreamCtx := detachStreamUpstreamContext(ctx, clientStream)
	upstreamReq, rewrittenBody, err := s.buildNativeAnthropicUpstreamRequest(upstreamCtx, c, account, body, apiKey, targetURL)
	releaseUpstreamCtx()
	if err != nil {
		return nil, err
	}

	resp, err := s.doOpenAIUpstreamWithHeaderCancel(clientCtx, upstreamReq, proxyURL, account)
	if err != nil {
		if clientErr := openAIClientErr(clientCtx); clientErr != nil {
			if errors.Is(err, errOpenAIRequestNotSent) {
				return nil, clientErr
			}
			return newClientGoneOpenAIForwardResultForProtocol(
				c, account, body, originalModel, billingModel, upstreamModel, reasoningEffort, clientStream, startTime, incompleteProtocolAnthropic,
			), clientErr
		}
		return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, err, true)
	}
	if !clientStream || resp.StatusCode >= http.StatusBadRequest {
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
		if !isClaudeSafeguardForAccount(account, resp.StatusCode, respBody, originalModel, billingModel, upstreamModel) {
			if foErr := s.failoverOpenAIUpstreamHTTPError(ctx, c, account, resp, respBody, upstreamMsg, upstreamModel, billingModel); foErr != nil {
				return nil, foErr
			}
		}
		stashDeepSeekSafetyRequestMeta(c, deepSeekSafetyRequestMeta{
			RequestBody:      rewrittenBody,
			OriginalModel:    originalModel,
			BillingModel:     billingModel,
			UpstreamModel:    upstreamModel,
			UpstreamEndpoint: "/v1/messages",
			Stream:           clientStream,
			StartTime:        startTime,
			ReasoningEffort:  reasoningEffort,
		})
		// 非 failover 错误：经共享 compat handler 以 Anthropic 格式回写
		// （透传规则、ops 记录、cyber_policy 与 CC 回退路径一致）。
		return s.handleAnthropicErrorResponse(resp, c, account, originalModel, billingModel, upstreamModel)
	}

	// Keep the estimated input tokens of the body that went upstream: a request that
	// ends without a usage report is billed for the input it really sent (see applyCompatIncompleteUsage).
	stashCompatUpstreamRequestBodyForProtocol(c, account, rewrittenBody, incompleteProtocolAnthropic)
	if clientStream {
		ctx, releaseNativeMsg := PushServiceRequestBodyRelease(ctx, c, func(_ *Account) {
			body = nil
			rewrittenBody = nil
		})
		defer releaseNativeMsg()
		return s.handleNativeAnthropicStreamingResponse(ctx, resp, c, account, originalModel, billingModel, upstreamModel, reasoningEffort, startTime)
	}
	return s.handleNativeAnthropicBufferedResponse(ctx, resp, c, account, originalModel, billingModel, upstreamModel, reasoningEffort, startTime)
}

// nativeAnthropicTargetURL 组装国产供应商原生 Anthropic messages 端点。
// 第三方端点保持朴素路径，不附加 ?beta=true。
func (s *OpenAIGatewayService) nativeAnthropicTargetURL(account *Account) (string, error) {
	baseURL := strings.TrimSpace(account.GetAnthropicProtocolBaseURL())
	if baseURL == "" {
		return "", fmt.Errorf("account %d has no anthropic protocol base url", account.ID)
	}
	validatedURL, err := s.validateUpstreamBaseURL(baseURL)
	if err != nil {
		return "", fmt.Errorf("invalid base_url: %w", err)
	}
	// 与 /v1/messages 的其它出站路径共用同一套幂等拼接：base 已带 /v1 时不再
	// 追加第二个版本段（第三方中转常见写法）。
	return buildAnthropicMessagesURL(validatedURL), nil
}

func (s *OpenAIGatewayService) buildNativeAnthropicUpstreamRequest(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	apiKey string,
	targetURL string,
) (*http.Request, []byte, error) {
	// 能力维度 body sanitize：与 Anthropic 平台 passthrough 相同，按 beta
	// header 决定是否保留 body 中的 beta 能力字段，避免客户端"body 带字段但
	// header 忘带 token"的 bug 让第三方上游 400。
	clientBeta := ""
	if c != nil && c.Request != nil {
		clientBeta = getHeaderRaw(c.Request.Header, "anthropic-beta")
	}
	if beta, ok := account.HeaderOverrideValue("anthropic-beta"); ok {
		clientBeta = beta
	}
	if sanitized, changed := sanitizeAnthropicBodyForBetaTokens(body, clientBeta); changed {
		body = sanitized
	}
	if sanitized, changed := sanitizeAnthropicFallbackFields(body, clientBeta); changed {
		body = sanitized
	}

	// Outbound max_tokens cap protection (zero-mutation fast path when absent or <= cap).
	body = applyOutboundMaxOutputTokensCap(ctx, c, s.settingService, s.billingService, account, body, incompleteProtocolAnthropic)

	// Ollama Cloud DeepSeek 出站 max_tokens clamp：判定与 nativeAnthropicTargetURL
	// 的 base 取值同源（GetAnthropicProtocolBaseURL，adaptive 时是 Anthropic 协议
	// 地址而非 CC/Responses 地址），详见 helper 注释。
	body = clampOllamaCloudAnthropicMessagesMaxTokens(account, account.GetAnthropicProtocolBaseURL(), body)
	if account != nil && account.Platform == PlatformKimi {
		body = normalizeKimiAnthropicCacheControl(body)
	}
	body = enforceCacheControlLimit(body)
	body = normalizeCacheControlTTLOrder(body)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}

	if c != nil && c.Request != nil {
		for key, values := range c.Request.Header {
			lowerKey := strings.ToLower(strings.TrimSpace(key))
			if !allowedHeaders[lowerKey] {
				continue
			}
			wireKey := resolveWireCasing(key)
			for _, v := range values {
				addHeaderRaw(req.Header, wireKey, v)
			}
		}
	}

	// 覆盖入站鉴权残留，注入上游认证（默认 x-api-key；可经 extra
	// anthropic_apikey_auth_scheme 切换 Authorization: Bearer；Ollama Cloud
	// 上游按实际 base_url 强制 Bearer，与 nativeAnthropicTargetURL 同源）。
	req.Header.Del("authorization")
	req.Header.Del("x-api-key")
	req.Header.Del("x-goog-api-key")
	req.Header.Del("cookie")
	setAnthropicAPIKeyAuthHeader(req.Header, account, apiKey, account.GetAnthropicProtocolBaseURL())

	if getHeaderRaw(req.Header, "content-type") == "" {
		setHeaderRaw(req.Header, "content-type", "application/json")
	}
	if getHeaderRaw(req.Header, "anthropic-version") == "" {
		setHeaderRaw(req.Header, "anthropic-version", "2023-06-01")
	}

	applyExtendedCacheTTLBetaHeader(req.Header, body)

	if c != nil && c.Request != nil {
		copyAnthropicSigSelfHeader(req.Header, c.Request.Header)
		copyEndUserIDHeader(req.Header, c.Request.Header)
	}
	applyAnthropicSub2APIOutboundSessionHeaders(c, nil, account, body, req.Header)

	// 账号级请求头覆写（最终生效，覆盖上面所有来源的同名头）
	account.ApplyHeaderOverrides(req.Context(), req.Header)

	return req, body, nil
}

// handleNativeAnthropicBufferedResponse 处理非流式原生 Anthropic 响应：
// 校验 JSON、解析 usage、透传响应头后原样回写（仅工具名反向还原）。
func (s *OpenAIGatewayService) handleNativeAnthropicBufferedResponse(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
	originalModel string,
	billingModel string,
	upstreamModel string,
	reasoningEffort *string,
	startTime time.Time,
) (*OpenAIForwardResult, error) {
	if s.rateLimitService != nil {
		s.rateLimitService.UpdateSessionWindow(ctx, account, resp.Header)
	}

	// The client leaving closes the upstream at once, which fails the read below. The
	// request was dispatched and accepted, so its input is still billed from an estimate.
	watch := newCompatClientWatch(c, resp.Body)
	defer watch.Stop()
	body, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, anthropicTooLargeError)
	if err != nil {
		if watch.Gone() && !errors.Is(err, ErrUpstreamResponseBodyTooLarge) {
			base := &OpenAIForwardResult{
				RequestID:            resp.Header.Get("x-request-id"),
				UpstreamHeaders:      resp.Header,
				Model:                originalModel,
				BillingModel:         billingModel,
				UpstreamModel:        upstreamModel,
				UpstreamEndpoint:     "/v1/messages",
				Stream:               false,
				ReasoningEffort:      reasoningEffort,
				Duration:             time.Since(startTime),
				ImageCountUnmeasured: true,
			}
			if result := compatBufferedGoneResult(c, account, "native_anthropic_buffered", base, OpenAIUsage{}, nil, err); result != nil {
				return result, nil
			}
		}
		return nil, err
	}
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	body = normalizeNativeAnthropicBufferedMessageID(body)
	observer.ObserveAnthropic(body)

	var raw json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, invalidNonStreamingJSONFailoverError(ctx, s.rateLimitService, resp, account, body, err, billingModel)
	}

	nonBillable := openAIExplicitUpstreamError(gjson.ParseBytes(body), "") || resp.StatusCode >= http.StatusBadRequest
	usage := parseClaudeUsageFromResponseBody(body)
	MarkNativeAnthropicRefusalOrSafety(c, claudeAccountPlatform(account), body, usage, originalModel, billingModel, upstreamModel)
	if !nonBillable && usage != nil {
		deliveredOut := 0
		if usage.OutputTokens == 0 && usage.ImageOutputTokens == 0 {
			deliveredOut = estimateAnthropicNonStreamOutputTokens(body)
		}
		openUsage := claudeUsageToOpenAIUsage(usage)
		fillCompatDeliveredOutputAndZeroInput(c, &openUsage, deliveredOut, account, upstreamModel, billingModel, originalModel)
		if openUsage.OutputTokens > usage.OutputTokens {
			usage.OutputTokens = openUsage.OutputTokens
		}
		if usage.InputTokens == 0 && usage.CacheReadInputTokens == 0 && usage.CacheCreationInputTokens == 0 && openUsage.InputTokens > 0 {
			split := splitAnthropicIncompleteInput(openUsage.InputTokens)
			usage.InputTokens = split.Fresh
			usage.CacheReadInputTokens = split.CacheRead
			usage.CacheReadEstimated = true
		}
	}
	explicitBucketsPresent := gjson.GetBytes(body, "usage.cache_creation").IsObject()
	applyMSHCacheWriteBucketsToClaudeUsage(usage, resp.Header, explicitBucketsPresent)
	if usage.CacheCreationInputTokens > 0 && !explicitBucketsPresent {
		body = InjectChatCompletionCacheCreation(body, resp.Header)
	}
	if upstreamFinancialFailureEnvelope(body) {
		defer GuardUpstreamFinancialError(c, 0, body)()
	}
	if IsForceCacheBilling(ctx) && usage.InputTokens > 0 {
		body, err = classifyAnthropicResponseInputAsCacheRead(body, usage)
		if err != nil {
			return nil, err
		}
	}

	writeAnthropicPassthroughResponseHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	if account != nil && account.Platform == PlatformKimi {
		if five, one, ok := parseCacheCreationBucketsFromJSONBytes(body); ok {
			writeSyntheticMSHCacheWriteHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter, five, one)
		}
	}
	contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if contentType == "" {
		contentType = "application/json"
	}
	body = reverseToolNamesIfPresent(c, body)
	if !nonBillable {
		body = sanitizeAnthropicMessagesUsageJSON(body)
	}
	c.Data(resp.StatusCode, contentType, body)
	// Invalid JSON failures on this path use billingModel, not upstreamModel.
	s.rateLimitService.observeModelTransientSuccess(ctx, c, account, billingModel, body)

	return &OpenAIForwardResult{
		RequestID:                resp.Header.Get("x-request-id"),
		ResponseMsgID:            observedUpstreamResponseMessageID(c),
		UpstreamHeaders:          resp.Header,
		Usage:                    claudeUsageToOpenAIUsage(usage),
		SearchCount:              anthropicNativeSearchCount(account, usage.WebSearchRequests),
		Model:                    originalModel,
		BillingModel:             billingModel,
		UpstreamModel:            upstreamModel,
		UpstreamEndpoint:         "/v1/messages",
		Stream:                   false,
		ReasoningEffort:          reasoningEffort,
		Duration:                 time.Since(startTime),
		NonBillableUpstreamError: nonBillable,
		ImageCountUnmeasured:     true,
	}, nil
}

// handleNativeAnthropicStreamingResponse 处理流式原生 Anthropic 响应：
// 字节级 SSE 中继（逐行透传、按事件边界 flush），同时解析 usage。
// 骨架与 handleStreamingResponseAnthropicAPIKeyPassthrough 一致。
func (s *OpenAIGatewayService) handleNativeAnthropicStreamingResponse(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
	originalModel string,
	billingModel string,
	upstreamModel string,
	reasoningEffort *string,
	startTime time.Time,
) (result *OpenAIForwardResult, err error) {
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	if s.rateLimitService != nil {
		s.rateLimitService.UpdateSessionWindow(ctx, account, resp.Header)
	}

	// 上游已确认 2xx + SSE，允许 handler 的 pre-header keepalive 写下游。
	ArmOpenAIStreamSSEKeepalive(c)

	w := c.Writer
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil, errors.New("streaming not supported")
	}

	// Delay response header emission and request-body release until the first
	// downstream SSE write so a pre-frame upstream cancellation can cleanly fail
	// over and replay the request body on another account.
	streamCacheFiveMinute, streamCacheOneHour, streamCacheBucketsOK := ParseMSHCacheWriteBuckets(resp.Header)
	var synthCacheFiveMinute, synthCacheOneHour int
	sawSynthCacheBuckets := false
	sawExplicitCacheCreationBuckets := false
	sawInitialStreamFrame := false
	awaitingKimiSynthHeaders := func() bool {
		return account != nil && account.Platform == PlatformKimi && !streamCacheBucketsOK && !sawInitialStreamFrame
	}
	clientOutputStarted := false
	directOutcome := newDirectStreamOutcome(ctx, c, resp)
	defer directOutcome.Finish()

	commitStreamOutput := func() {
		if clientOutputStarted {
			return
		}
		clientOutputStarted = true
		directOutcome.Enable()
		directOutcome.MarkOutputCommitted()
		writeAnthropicPassthroughResponseHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
		if account != nil && account.Platform == PlatformKimi && sawSynthCacheBuckets {
			writeSyntheticMSHCacheWriteHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter, synthCacheFiveMinute, synthCacheOneHour)
		}
		contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))
		if contentType == "" {
			contentType = "text/event-stream"
		}
		c.Header("Content-Type", contentType)
		if c.Writer.Header().Get("Cache-Control") == "" {
			c.Header("Cache-Control", "no-cache")
		}
		if c.Writer.Header().Get("Connection") == "" {
			c.Header("Connection", "keep-alive")
		}
		c.Header("X-Accel-Buffering", "no")
		if v := resp.Header.Get("x-request-id"); v != "" {
			c.Header("x-request-id", v)
		}
		TriggerRequestBodyRelease(ctx, c, account)
	}

	usage := &ClaudeUsage{}
	ttft := streamengine.NewTTFTTracker(startTime)
	clientDisconnected := false
	terminalDeliveredToClient := false
	clientClosedAfterTerminal := false
	sawTerminalEvent, sawError := false, false
	pendingTerminalHeader := false
	pendingTerminalHasData := false
	nonBillableUpstreamError := false
	defer func() {
		if err == nil && sawTerminalEvent && !sawError && result != nil && !result.ClientDisconnect {
			s.rateLimitService.observeModelTransientSuccess(ctx, c, account, billingModel)
		}
	}()
	pendingErrorHeader := ""
	var pendingErrorLines strings.Builder

	// The client leaving (its request ends, or a write to it fails) closes the upstream
	// at once. Lines the scanner already queued are still processed, so a final usage
	// report that had arrived keeps its real numbers; otherwise the output tallied so
	// far and the input sent are billed from an estimate.
	watch := newCompatClientWatch(c, resp.Body)
	defer watch.Stop()
	var tally compatAnthropicTally
	guardCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(ctx, c)
	clientCancelCh := watch.Done()
	var graceTimer *time.Timer
	var graceCh <-chan time.Time
	defer func() {
		if graceTimer != nil {
			graceTimer.Stop()
		}
	}()
	markGone := func() {
		clientDisconnected = true
		watch.Disconnect()
		if graceTimer == nil {
			graceTimer = time.NewTimer(compatClientGoneGrace)
			graceCh = graceTimer.C
		}
	}
	buildResult := func() *OpenAIForwardResult {
		applyMSHCacheWriteBucketsToClaudeUsage(usage, resp.Header, sawExplicitCacheCreationBuckets)
		nonBillable := nonBillableUpstreamError || (resp != nil && resp.StatusCode >= http.StatusBadRequest)
		if !nonBillable && usage != nil {
			deliveredOut := 0
			if usage.OutputTokens == 0 && usage.ImageOutputTokens == 0 {
				deliveredOut = tally.EstimateTokens()
			}
			openUsage := claudeUsageToOpenAIUsage(usage)
			fillCompatDeliveredOutputAndZeroInput(c, &openUsage, deliveredOut, account, upstreamModel, billingModel, originalModel)
			if openUsage.OutputTokens > usage.OutputTokens {
				usage.OutputTokens = openUsage.OutputTokens
			}
			if usage.InputTokens == 0 && usage.CacheReadInputTokens == 0 && usage.CacheCreationInputTokens == 0 && openUsage.InputTokens > 0 {
				split := splitAnthropicIncompleteInput(openUsage.InputTokens)
				usage.InputTokens = split.Fresh
				usage.CacheReadInputTokens = split.CacheRead
				usage.CacheReadEstimated = true
			}
		}
		result := s.nativeAnthropicStreamResult(c, resp, account, usage, ttft.MillisecondsPtr(), clientDisconnected || watch.Gone(), originalModel, billingModel, upstreamModel, reasoningEffort, startTime)
		result.NonBillableUpstreamError = nonBillable
		return result
	}
	// finishIncomplete ends a stream that has no terminal event. When the client is gone
	// the request is complete from the gateway's side: what the upstream produced and
	// what was sent is billed from an estimate and no error is returned, so the handler
	// neither fails over nor counts the account as faulty. With the client still
	// attached the cause is returned as before, and output already produced is still
	// billed. The output count in message_start is a placeholder (1) until message_delta
	// reports the real one, so it is replaced by a larger estimate.
	finishIncomplete := func(cause error) (*OpenAIForwardResult, error) {
		gone := clientDisconnected || watch.Gone()
		result := buildResult()
		if resp != nil && resp.StatusCode >= http.StatusBadRequest {
			result.NonBillableUpstreamError = true
			result.IncompleteStream = false
			if gone {
				return result, nil
			}
			return result, cause
		}
		result.IncompleteStream = !result.NonBillableUpstreamError
		replaceUpTo := 0
		if !tally.sawFinalOutput {
			replaceUpTo = result.Usage.OutputTokens
		}
		applyCompatIncompleteUsage(c, &result.Usage, compatIncompleteUsage{
			Path: "native_anthropic_stream", Account: account, Model: originalModel,
			RequestID: result.RequestID, ClientGone: gone, Cause: cause,
			OutputEstimate: tally.EstimateTokens(), ReplaceOutputUpTo: replaceUpTo,
		})
		if gone {
			return result, nil
		}
		return result, cause
	}

	scanner := bufio.NewScanner(newUpstreamErrorFrameReader(resp.Body, resolveUpstreamResponseReadLimit(s.cfg)))
	maxLineSize := defaultMaxLineSize
	if s.cfg != nil {
		maxLineSize = streamengine.ResolveMaxLineSize(s.cfg.Gateway.MaxLineSize, defaultMaxLineSize)
	}
	scanBuf := streamengine.GetScannerBuf64K()
	streamengine.AttachScannerBuffer(scanner, scanBuf[:], maxLineSize)

	pump := streamengine.StartLinePump(streamengine.LinePumpConfig{
		Source:     scanner,
		ScannerBuf: scanBuf,
		CopyLines:  true,
		PanicError: errOpenAISSEPanic,
		OnPanic: func(recovered any) {
			var acctID int64
			if account != nil {
				acctID = account.ID
			}
			logOpenAISSEReaderPanic("messages_anthropic_native", acctID, originalModel, recovered)
		},
	})
	defer pump.Stop()

	var cfgIntervalSec, cfgKeepaliveSec int
	if s.cfg != nil {
		cfgIntervalSec = s.cfg.Gateway.StreamDataIntervalTimeout
		cfgKeepaliveSec = s.cfg.Gateway.StreamKeepaliveInterval
	}
	streamInterval := streamengine.ResolveDataIntervalTimeout(cfgIntervalSec, false)
	watchdog := streamengine.NewIntervalTicker(streamInterval)
	defer watchdog.Stop()

	keepaliveInterval := streamengine.ResolveKeepaliveInterval(cfgKeepaliveSec)
	keepalive := streamengine.NewKeepaliveTimer(keepaliveInterval)
	defer keepalive.Stop()
	lastDataAt := time.Now()
	fb := streamengine.NewFrameBoundary(anthropicSSEEventBufferCap)

	discardOrClosePartialEvent := func() {
		pendingTerminalHeader = false
		pendingTerminalHasData = false
		if clientDisconnected || clientClosedAfterTerminal {
			fb.ResetEventBuf()
			fb.SetInPartialEvent(false)
			return
		}
		if _, err := fb.DiscardOrClose(w); err != nil {
			if terminalDeliveredToClient {
				clientClosedAfterTerminal = true
			} else {
				markGone()
			}
		}
	}
	flushSyntheticPendingError := func() {
		if pendingErrorHeader == "" {
			return
		}
		header := pendingErrorHeader
		extra := pendingErrorLines.String()
		pendingErrorHeader = ""
		pendingErrorLines.Reset()
		discardOrClosePartialEvent()
		if !clientDisconnected {
			commitStreamOutput()
			wire := header + "\n" + extra + "data: " + anthropicSSEInterruptedErrorPayload + "\n\n"
			if _, err := io.WriteString(w, wire); err != nil {
				markGone()
			} else {
				flusher.Flush()
				MarkResponseCommitted(c)
			}
		}
	}

	for {
		select {
		case ev, ok := <-pump.Events():
			if !ok {
				if pendingErrorHeader != "" {
					flushSyntheticPendingError()
					return finishIncomplete(fmt.Errorf("stream usage incomplete: upstream interrupted"))
				}
				if !sawTerminalEvent {
					discardOrClosePartialEvent()
					if !clientDisconnected {
						commitStreamOutput()
						flusher.Flush()
					}
					return finishIncomplete(fmt.Errorf("stream usage incomplete: missing terminal event"))
				}
				discardOrClosePartialEvent()
				if !clientDisconnected && !clientClosedAfterTerminal {
					flusher.Flush()
				}
				return buildResult(), nil
			}
			if ev.Err != nil {
				if pendingErrorHeader != "" {
					flushSyntheticPendingError()
					return finishIncomplete(fmt.Errorf("stream read error: %w", ev.Err))
				}
				if sawTerminalEvent {
					discardOrClosePartialEvent()
					if !clientDisconnected && !clientClosedAfterTerminal {
						flusher.Flush()
					}
					return buildResult(), nil
				}
				if errors.Is(ev.Err, errOpenAISSEPanic) {
					discardOrClosePartialEvent()
					return finishIncomplete(errOpenAISSEPanic)
				}
				discardOrClosePartialEvent()
				if isClientStreamDisconnect(ctx, c, clientDisconnected, watch.Gone()) {
					return finishIncomplete(fmt.Errorf("stream usage incomplete after disconnect: %w", ev.Err))
				}
				readErr := normalizeNonClientCancelError(ev.Err)
				if errors.Is(readErr, ErrUpstreamContextCanceled) && !clientOutputStarted && !w.Written() && TryDisarmOpenAIStreamSSEKeepalive(c) {
					directOutcome.Disable()
					return nil, s.newOpenAIStreamFailoverErrorWithModel(
						c,
						account,
						false,
						resp.Header.Get("x-request-id"),
						nil,
						"Upstream stream canceled before first frame",
						upstreamModel,
						resp.Header,
					)
				}
				if errors.Is(readErr, context.DeadlineExceeded) {
					return finishIncomplete(fmt.Errorf("stream usage incomplete: %w", readErr))
				}
				if errors.Is(readErr, bufio.ErrTooLong) {
					logger.LegacyPrintf("service.gateway", "[CN Anthropic 直通] SSE line too long: account=%d max_size=%d error=%v", account.ID, maxLineSize, readErr)
					res := buildResult()
					res.IncompleteStream = !nonBillableUpstreamError
					return res, readErr
				}
				return finishIncomplete(fmt.Errorf("stream read error: %w", readErr))
			}

			line := string(ev.Line)
			observedBytes := 0
			completeDataLine := false
			isData := false
			isUsageLifecycleFrame := false
			if eventType, ok := extractOpenAISSEEventLine(line); ok && eventType == "error" {
				discardOrClosePartialEvent()
				sawError = true
				nonBillableUpstreamError = true
				pendingErrorHeader = line
				pendingErrorLines.Reset()
				continue
			}
			if pendingErrorHeader != "" && line == "" {
				flushSyntheticPendingError()
				return finishIncomplete(fmt.Errorf("stream usage incomplete: upstream interrupted"))
			}
			if data, ok := extractAnthropicSSEDataLine(line); ok {
				isData = true
				if pendingErrorHeader == "" {
					if gluedHeader, glued := detectGluedAnthropicSSEErrorHeader(data); glued {
						discardOrClosePartialEvent()
						sawError = true
						nonBillableUpstreamError = true
						pendingErrorHeader = gluedHeader
						pendingErrorLines.Reset()
						continue
					}
				}
				trimmed := strings.TrimSpace(data)
				completeDataLine = isCompleteAnthropicSSEDataPayload(trimmed)
				root := gjson.Parse(trimmed)
				if root.Get("type").String() == "error" || pendingErrorHeader != "" {
					sawError = true
					nonBillableUpstreamError = openAIExplicitUpstreamError(root, "error")
				}
				if upstreamFinancialFailureEnvelope([]byte(data)) || pendingErrorHeader != "" && IsUpstreamFinancialError(0, []byte(data)) {
					pendingErrorHeader = ""
					pendingErrorLines.Reset()
					discardOrClosePartialEvent()
					setOpsUpstreamError(c, http.StatusBadGateway, extractUpstreamErrorMessage([]byte(data)), "")
					if !clientDisconnected {
						directOutcome.MarkFailed()
						WriteUpstreamFinancialError(c, 0, []byte(data))
					}
					return buildResult(), nil
				}
				if normalizedData, changed := normalizeNativeAnthropicMessageStartID(trimmed, root); changed {
					prefix := line[:len(line)-len(data)]
					data = normalizedData
					trimmed = normalizedData
					line = prefix + normalizedData
					root = gjson.Parse(trimmed)
				}
				frameType := root.Get("type").String()
				isUsageLifecycleFrame = frameType == "message_start" || frameType == "message_delta" || frameType == ""
				// Parse upstream usage BEFORE decorating the client line so an
				// explicit zero cache_creation_input_tokens in message_start
				// can never be inflated by header-derived cache_creation injection.
				parseSSEUsagePassthrough(data, usage)
				trimmedBytes := []byte(trimmed)
				if strings.EqualFold(strings.TrimSpace(frameType), "error") {
					if !MarkClaudeSafeguardErrorForAccount(c, account, http.StatusOK, trimmedBytes, usage, originalModel, billingModel, upstreamModel) {
						MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, trimmedBytes, resp.Header.Get("x-request-id"))
					}
				} else if MarkNativeAnthropicRefusalOrSafety(c, claudeAccountPlatform(account), trimmedBytes, usage, originalModel, billingModel, upstreamModel) {
					UpdateOpsCyberPolicyUsage(c, usage.InputTokens+usage.CacheCreationInputTokens+usage.CacheReadInputTokens, usage.OutputTokens)
				}
				switch frameType {
				case "message_start":
					if root.Get("message.usage.cache_creation").IsObject() {
						sawExplicitCacheCreationBuckets = true
					}
					if streamCacheBucketsOK && !sawExplicitCacheCreationBuckets && usage.CacheCreationInputTokens > 0 {
						if injectedData, injected := InjectAnthropicMessageStartCacheCreationIntoDataBytes([]byte(trimmed), streamCacheFiveMinute, streamCacheOneHour); injected {
							prefix := line[:len(line)-len(data)]
							data = string(injectedData)
							trimmed = data
							line = prefix + data
							root = gjson.Parse(trimmed)
						}
					}
					if !streamCacheBucketsOK && !sawSynthCacheBuckets {
						if five, one, ok := parseCacheCreationBucketsFromUsageGJSON(root.Get("message.usage")); ok {
							synthCacheFiveMinute, synthCacheOneHour, sawSynthCacheBuckets = five, one, true
						}
					}
					sawInitialStreamFrame = true
				case "message_delta":
					if topUsage := root.Get("usage"); topUsage.Exists() {
						if topUsage.Get("cache_creation").IsObject() {
							sawExplicitCacheCreationBuckets = true
						} else if v := topUsage.Get("cache_creation_input_tokens"); v.Exists() && v.Type != gjson.Null && v.Int() <= 0 {
							sawExplicitCacheCreationBuckets = false
						}
					}
					sawInitialStreamFrame = true
				default:
					if frameType != "ping" && trimmed != "" {
						sawInitialStreamFrame = true
					}
				}
				observer.ObserveAnthropic([]byte(trimmed))
				if pendingTerminalHeader {
					pendingTerminalHasData = true
				}
				directOutcome.ObserveEvent(frameType)
				if completeDataLine && (trimmed == "[DONE]" || frameType == "message_stop" || pendingTerminalHeader) {
					sawTerminalEvent = true
					directOutcome.MarkCompleted()
					// A sentinel ends reading but cannot overturn a provider error.
					if frameType == "message_stop" || pendingTerminalHeader {
						nonBillableUpstreamError = false
					}
					pendingTerminalHeader = false
					pendingTerminalHasData = false
				}
				observedBytes = tally.AddData(data)
				if observedBytes > 0 && frameType == "content_block_delta" && root.Get("delta.text").String() != "" {
					directOutcome.Enable()
					directOutcome.MarkTextDelta()
				}
				if !ttft.Recorded() && observedBytes > 0 && frameType == "content_block_delta" && anthropicSlowFrameStartsTTFT(trimmed) {
					ttft.Mark()
				}
			} else if pendingErrorHeader != "" {
				if pendingErrorLines.Len()+len(line)+1 <= anthropicSSEEventBufferCap {
					_, _ = pendingErrorLines.WriteString(line)
					_ = pendingErrorLines.WriteByte('\n')
				}
				continue
			} else if line == "" {
				if pendingTerminalHeader && !pendingTerminalHasData {
					sawTerminalEvent = true
					// Preserve the native terminal-header clearing rule.
					nonBillableUpstreamError = false
				}
				pendingTerminalHeader = false
				pendingTerminalHasData = false
			} else {
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "event:") {
					pendingTerminalHeader = anthropicStreamEventIsTerminal(strings.TrimSpace(strings.TrimPrefix(trimmed, "event:")), "")
					pendingTerminalHasData = false
				}
			}

			if !clientDisconnected && !clientClosedAfterTerminal {
				if line == "" {
					if awaitingKimiSynthHeaders() && fb.BufferLine("") {
						lastDataAt = time.Now()
						keepalive.ResetInterval()
						continue
					}
					sealingTerminal := sawTerminalEvent && !terminalDeliveredToClient && watch.BeginTerminalDelivery(clientDisconnected)
					commitStreamOutput()
					if writeErr := fb.WriteBlankLine(w); writeErr != nil {
						if terminalDeliveredToClient {
							clientClosedAfterTerminal = true
						} else {
							if sealingTerminal {
								watch.AbortTerminalDelivery()
							}
							markGone()
							logger.LegacyPrintf("service.gateway", "[CN Anthropic 直通] Client disconnected during streaming, upstream closed: account=%d", account.ID)
						}
					} else {
						if sealingTerminal {
							terminalDeliveredToClient = true
						}
						flusher.Flush()
						lastDataAt = time.Now()
						keepalive.ResetInterval()
					}
				} else {
					outLine := line
					if isData && isUsageLifecycleFrame && completeDataLine && pendingErrorHeader == "" {
						outLine = sanitizeAnthropicMessagesUsageSSELine(outLine)
					}
					out := reverseToolNamesIfPresent(c, fb.PrepareWriteBuf(outLine))
					if pendingErrorHeader != "" {
						extra := pendingErrorLines.String()
						combined := make([]byte, 0, len(pendingErrorHeader)+1+len(extra)+len(out)+1)
						combined = append(combined, pendingErrorHeader...)
						combined = append(combined, '\n')
						combined = append(combined, extra...)
						combined = append(combined, out...)
						combined = append(combined, '\n')
						out = combined
						pendingErrorHeader = ""
						pendingErrorLines.Reset()
					} else {
						out = append(out, '\n')
					}
					willBuffer := !fb.InPartialEvent() && (!completeDataLine || awaitingKimiSynthHeaders()) && fb.BufferedLen()+len(out)+1 <= anthropicSSEEventBufferCap
					sealingTerminal := !willBuffer && sawTerminalEvent && !terminalDeliveredToClient && watch.BeginTerminalDelivery(clientDisconnected)
					if !willBuffer {
						commitStreamOutput()
					}
					_, writeErr := fb.WriteOrBufferLineWithNewline(w, out, willBuffer)
					fb.RetainWriteBuf(out)
					if writeErr != nil {
						if terminalDeliveredToClient {
							clientClosedAfterTerminal = true
						} else {
							if sealingTerminal {
								watch.AbortTerminalDelivery()
							}
							markGone()
							logger.LegacyPrintf("service.gateway", "[CN Anthropic 直通] Client disconnected during streaming, upstream closed: account=%d", account.ID)
						}
					} else if sealingTerminal {
						terminalDeliveredToClient = true
					}
				}
			}
			if observedBytes > 0 {
				if topUpErr := streamBalanceGuard.ObserveStreamingOutput(guardCtx, observedBytes); topUpErr != nil {
					if !clientDisconnected {
						if fb.HasBuffered() {
							commitStreamOutput()
						}
						fb.FlushBufferedAndClose(w)
						flusher.Flush()
					}
					s.reportOpenAIStreamOutputHoldTopUpFailure(c, account, "OpenAI native anthropic messages", topUpErr)
					_ = resp.Body.Close()
					nonBillableUpstreamError = false
					abortErr := wrapStreamOutputHoldTopUpFailure(topUpErr)
					res, _ := finishIncomplete(abortErr)
					return res, abortErr
				}
			}

		case <-clientCancelCh:
			clientCancelCh = nil
			if terminalDeliveredToClient {
				clientClosedAfterTerminal = true
				if graceTimer == nil {
					graceTimer = time.NewTimer(compatPostTerminalEOFDrainGrace)
					graceCh = graceTimer.C
				}
				continue
			}
			markGone()

		case <-graceCh:
			if terminalDeliveredToClient {
				_ = resp.Body.Close()
				return buildResult(), nil
			}
			discardOrClosePartialEvent()
			return finishIncomplete(fmt.Errorf("stream usage incomplete after disconnect"))

		case <-watchdog.C():
			if !watchdog.Expired(pump.SinceLastRead()) {
				continue
			}
			discardOrClosePartialEvent()
			if terminalDeliveredToClient {
				_ = resp.Body.Close()
				return buildResult(), nil
			}
			if clientDisconnected || watch.Gone() {
				return finishIncomplete(fmt.Errorf("stream usage incomplete after timeout"))
			}
			logger.LegacyPrintf("service.gateway", "[CN Anthropic 直通] Stream data interval timeout: account=%d model=%s interval=%s", account.ID, upstreamModel, streamInterval)
			if s.rateLimitService != nil {
				s.rateLimitService.HandleStreamTimeout(ctx, account, upstreamModel)
			}
			return finishIncomplete(fmt.Errorf("stream data interval timeout"))

		case <-keepalive.C():
			if clientDisconnected || clientClosedAfterTerminal || terminalDeliveredToClient {
				keepalive.Disable()
				continue
			}
			if fb.InPartialEvent() || fb.HasBuffered() {
				keepalive.ResetInterval()
				continue
			}
			if !keepalive.Ready(lastDataAt) {
				continue
			}
			if awaitingKimiSynthHeaders() {
				keepalive.ResetInterval()
				continue
			}
			commitStreamOutput()
			if _, err := io.WriteString(w, streamengine.AnthropicPingFrame); err != nil {
				markGone()
				logger.LegacyPrintf("service.gateway", "[CN Anthropic 直通] Client disconnected during keepalive ping, upstream closed: account=%d", account.ID)
				continue
			}
			flusher.Flush()
			lastDataAt = time.Now()
			keepalive.ResetInterval()
		}
	}
}

// nativeAnthropicStreamResult 组装流式直通结果；流中断时同样返回已观测到的
// usage 与错误一起带出，避免上游已计量的请求漏记漏计费（对齐 issue #5148 语义）。
func (s *OpenAIGatewayService) nativeAnthropicStreamResult(
	c *gin.Context,
	resp *http.Response,
	account *Account,
	usage *ClaudeUsage,
	firstTokenMs *int,
	clientDisconnect bool,
	originalModel string,
	billingModel string,
	upstreamModel string,
	reasoningEffort *string,
	startTime time.Time,
) *OpenAIForwardResult {
	if usage == nil {
		usage = &ClaudeUsage{}
	}
	return &OpenAIForwardResult{
		RequestID:            resp.Header.Get("x-request-id"),
		ResponseMsgID:        observedUpstreamResponseMessageID(c),
		UpstreamHeaders:      resp.Header,
		Usage:                claudeUsageToOpenAIUsage(usage),
		SearchCount:          anthropicNativeSearchCount(account, usage.WebSearchRequests),
		Model:                originalModel,
		BillingModel:         billingModel,
		UpstreamModel:        upstreamModel,
		UpstreamEndpoint:     "/v1/messages",
		Stream:               true,
		ReasoningEffort:      reasoningEffort,
		Duration:             time.Since(startTime),
		FirstTokenMs:         firstTokenMs,
		ClientDisconnect:     clientDisconnect,
		ImageCountUnmeasured: true,
	}
}

// compatAnthropicTally accumulates what a native Anthropic stream has produced (text,
// thinking, redacted_thinking, compaction, tool names and tool input JSON) in O(1)
// memory without retaining the streamed text. A stream that ends before message_delta
// reports a positive final output count is billed from an estimate over this content.
type compatAnthropicTally struct {
	text                   apicompat.TrimmedTextTokenMeter
	thinking               apicompat.TrimmedTextTokenMeter
	tools                  apicompat.TrimmedTextTokenMeter
	redactedThinkingTokens int
	// sawFinalOutput is set once message_delta carried a positive output token count,
	// the real one; message_start only carries a placeholder.
	sawFinalOutput bool
}

// AddData reads one SSE data payload in a single zero-allocation pass and returns
// the billable output bytes added.
func (t *compatAnthropicTally) AddData(data string) int {
	if t == nil || data == "" || data == "[DONE]" {
		return 0
	}
	obs := apicompat.ObserveAnthropicSSEPayload(unsafe.Slice(unsafe.StringData(data), len(data)))
	if obs.SawFinalOutput {
		t.sawFinalOutput = true
	}
	switch obs.Kind {
	case apicompat.AnthropicOutputText:
		return t.text.AddAnthropicObservation(obs)
	case apicompat.AnthropicOutputThinking:
		return t.thinking.AddAnthropicObservation(obs)
	case apicompat.AnthropicOutputTool:
		return t.tools.AddAnthropicObservation(obs)
	case apicompat.AnthropicOutputEncrypted:
		if toks := obs.EncryptedTokens(); toks > 0 {
			t.redactedThinkingTokens += toks
			return toks * 4
		}
	}
	return 0
}

// EstimateTokens estimates the output tokens of everything tallied; 0 when nothing was
// produced.
func (t *compatAnthropicTally) EstimateTokens() int {
	if t == nil {
		return 0
	}
	return t.text.Tokens() + t.thinking.Tokens() + t.tools.Tokens() + t.redactedThinkingTokens
}

// claudeUsageToOpenAIUsage 把 Anthropic 格式 usage 映射到 OpenAI 网关统一的
// 用量结构。Anthropic 的 input_tokens 不含缓存读写，而 OpenAI 网关内部
// 约定 InputTokens 是包含缓存明细的总输入；这里必须先合并，RecordUsage
// 才能准确拆回互斥的计费桶。
func claudeUsageToOpenAIUsage(u *ClaudeUsage) OpenAIUsage {
	if u == nil {
		return OpenAIUsage{}
	}
	return OpenAIUsage{
		InputTokens:              u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens,
		OutputTokens:             u.OutputTokens,
		CacheCreationInputTokens: u.CacheCreationInputTokens,
		CacheCreation5mTokens:    u.CacheCreation5mTokens,
		CacheCreation1hTokens:    u.CacheCreation1hTokens,
		CacheReadInputTokens:     u.CacheReadInputTokens,
		Refusal:                  u.Refusal,
	}
}

func normalizeNativeAnthropicBufferedMessageID(body []byte) []byte {
	if !gjson.ValidBytes(body) {
		return body
	}
	if strings.EqualFold(strings.TrimSpace(gjson.GetBytes(body, "type").String()), "error") {
		return body
	}
	idRes := gjson.GetBytes(body, "id")
	if idRes.Type != gjson.String {
		return body
	}
	rawID := strings.TrimSpace(idRes.String())
	if rawID == "" {
		return body
	}
	normalizedID := apicompat.NormalizeAnthropicMessageID(rawID)
	if normalizedID == "" || normalizedID == idRes.String() {
		return body
	}
	updated, err := sjson.SetBytes(body, "id", normalizedID)
	if err != nil {
		return body
	}
	return updated
}

func normalizeNativeAnthropicMessageStartID(trimmed string, root gjson.Result) (string, bool) {
	if !gjson.Valid(trimmed) {
		return "", false
	}
	if root.Get("type").String() != "message_start" {
		return "", false
	}
	idRes := root.Get("message.id")
	if idRes.Type != gjson.String {
		return "", false
	}
	rawID := strings.TrimSpace(idRes.String())
	if rawID == "" {
		return "", false
	}
	normalizedID := apicompat.NormalizeAnthropicMessageID(rawID)
	if normalizedID == "" || normalizedID == idRes.String() {
		return "", false
	}
	updated, err := sjson.Set(trimmed, "message.id", normalizedID)
	if err != nil {
		return "", false
	}
	return updated, true
}
