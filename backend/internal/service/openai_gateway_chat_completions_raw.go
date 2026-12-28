package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requesttiming"
	"github.com/Wei-Shaw/sub2api/internal/pkg/streamengine"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"go.uber.org/zap"
)

const (
	rawCCSSEEventBufferCap           = streamengine.SSEEventBufferCap
	deepSeekRawChatSearchPreparedKey = "_deepseek_raw_chat_search_prepared"
)

var rawCCSSEKeepaliveBytes = []byte(": keepalive\n\n")

func applyDeepSeekStreamIntervalOverride(account *Account, body io.Reader, streamInterval time.Duration) time.Duration {
	if streamInterval <= 0 {
		return 0
	}
	// When the upstream body is already guarded by openAIStreamSilenceBody
	// (e.g. DeepSeek >=20 MiB requests), let its semantic silence timer own the
	// deadline exclusively so intervalTicker/watchdog cannot race it and
	// misclassify wait-limit expiry as a retryable truncation failover.
	if findOpenAIStreamSilenceBody(body) != nil {
		return 0
	}
	if account != nil && account.Platform == PlatformDeepseek && deepSeekStreamSilenceLimit > streamInterval {
		return deepSeekStreamSilenceLimit
	}
	return streamInterval
}

func resolveOpenAIRawChatStreamIntervalTimeout(cfg *config.Config, account *Account, body io.Reader) time.Duration {
	if cfg == nil {
		return 0
	}
	streamInterval := streamengine.ResolveDataIntervalTimeout(cfg.Gateway.StreamDataIntervalTimeout, false)
	return applyDeepSeekStreamIntervalOverride(account, body, streamInterval)
}

func mergeRawCCLineOutcome(a, b rawCCLineOutcome) rawCCLineOutcome {
	out := rawCCLineOutcome{
		hasTextDelta:    a.hasTextDelta || b.hasTextDelta,
		expectsTerminal: a.expectsTerminal || b.expectsTerminal,
		sawCompleted:    a.sawCompleted || b.sawCompleted,
		sawFailed:       a.sawFailed || b.sawFailed,
	}
	if out.sawFailed {
		out.hasTextDelta = false
	}
	return out
}

// openaiCCRawAllowedHeaders 是 CC 直转路径专用的客户端 header 透传白名单。
//
// **关键**：不能复用 openaiAllowedHeaders——后者含 Codex 客户端专属 header
// （originator / session_id / x-codex-turn-state / x-codex-turn-metadata / conversation_id），
// 这些在 ChatGPT OAuth 上游是必需的，但透传给 DeepSeek/Kimi/GLM 等第三方
// OpenAI 兼容上游会造成：
//   - 完全忽略（多数友好厂商）——隐性污染上游统计
//   - 400 "unknown parameter"（严格上游）——可见错误
//
// 这里仅放行通用 HTTP header；content-type / authorization / accept 由上下文
// 显式设置，不依赖透传。
//
// 参见决策记录：
// pensieve/short-term/maxims/dont-reuse-shared-headers-whitelist-across-different-upstream-trust-domains
var openaiCCRawAllowedHeaders = map[string]bool{
	"accept-language": true,
	"user-agent":      true,
}

// forwardAsRawChatCompletions 直转客户端的 Chat Completions 请求到上游
// `{base_url}/v1/chat/completions`，**不**做 CC↔Responses 协议转换。
//
// 适用场景：account.platform=openai && account.type=apikey && 上游已被探测确认
// 不支持 /v1/responses 端点（如 GLM/Qwen 等第三方 OpenAI 兼容上游）；CN 供应商
// 固定 chat_completions 协议也走此路径。
//
// 与 ForwardAsChatCompletions 的关键差异：
//
//   - 不调用 apicompat.ChatCompletionsToResponses，body 仅做模型 ID 改写
//   - 上游 URL 拼到 /v1/chat/completions 而非 /v1/responses
//   - 流式响应 SSE 直接透传给客户端（上游 chunk 已是 CC 格式）
//   - 非流式响应 JSON 直接透传，仅按需提取 usage
//   - 不应用 codex OAuth transform（APIKey 路径无 OAuth）
//   - 不注入 prompt_cache_key（OAuth 专属机制）
//
// 调用入口：openai_gateway_chat_completions.go::ForwardAsChatCompletions
// 在函数顶部按 openai_compat.ShouldUseResponsesAPI 分流。
func (s *OpenAIGatewayService) forwardAsRawChatCompletions(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	defaultMappedModel string,
) (*OpenAIForwardResult, error) {
	startTime := time.Now()

	// 1. Parse minimal fields needed for routing/billing
	originalModel := RequestBodyTop(c, body).Get("model").String()
	if originalModel == "" {
		writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return nil, fmt.Errorf("missing model in request")
	}
	clientStream := RequestBodyTop(c, body).Get("stream").Bool()

	// 2. Resolve model mapping (same as ForwardAsChatCompletions)
	billingModel := resolveOpenAIForwardModel(account, originalModel, defaultMappedModel)
	upstreamModel := normalizeOpenAIModelForUpstream(account, billingModel)
	if err := validateGPT61SolCompatRequest(body, upstreamModel); err != nil {
		writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, err
	}
	SetOpsUpstreamModel(c, upstreamModel)
	grokCacheIdentity := ""
	if account.Platform == PlatformGrok {
		// Resolve before image bridging or other body rewrites so the fallback is
		// anchored to the client's stable conversation prefix.
		grokCacheIdentity = resolveGrokCacheIdentity(c, body, "", upstreamModel)
	}
	if openai.RequiresResponsesForToolCalls(upstreamModel) && (len(RequestBodyTop(c, body).Get("tools").Array()) > 0 || len(RequestBodyTop(c, body).Get("functions").Array()) > 0) {
		// Managed gateways can retry on a Responses-capable account; a direct /
		// single-account caller keeps the committed 400.
		if s.accountRepo != nil {
			return nil, newOpenAIResponsesToolsUnsupportedFailoverError(upstreamModel)
		}
		err := fmt.Errorf("%s", openAIResponsesToolsUnsupportedMessage(upstreamModel))
		writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, err
	}
	if openai.IsGPT6SolOrLunaModelSpelling(upstreamModel) && (len(RequestBodyTop(c, body).Get("tools").Array()) > 0 || len(RequestBodyTop(c, body).Get("functions").Array()) > 0) && RequestBodyTop(c, body).Get("reasoning_effort").String() != "none" {
		err := fmt.Errorf("%s requires Responses for tool calls with reasoning; this account only supports Chat Completions. Use reasoning_effort=none or a Responses-capable account", upstreamModel)
		writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, err
	}
	reasoningEffort := extractOpenAIReasoningEffortFromBody(c, body, upstreamModel, billingModel, originalModel)
	// 国产模型默认 effort 补充：需要 mappedModel 判定，推迟到 billingModel 算出之后。
	reasoningEffort = ApplyThinkingEnabledFallback(reasoningEffort, body, billingModel)

	// 3. Rewrite model in body (no protocol conversion)
	upstreamBody := body
	if upstreamModel != originalModel {
		upstreamBody = ReplaceModelInBody(body, upstreamModel)
	}
	if normalizedBody, normalized := NormalizeGLMOpenAIReasoningEffort(upstreamBody, upstreamModel); normalized {
		upstreamBody = normalizedBody
	}
	if enforcedBody, enforced := enforceMiniMaxToolChoice(account, upstreamBody, minimaxToolChoiceProtocolChatCompletions); enforced {
		upstreamBody = enforcedBody
	}

	// 4. Apply OpenAI fast policy on the CC body
	if openai.GPT63ModelID(upstreamModel) != "" {
		normalized, _, err := normalizeGPT6ResponsesSampling(upstreamBody, upstreamModel)
		if err != nil {
			return nil, err
		}
		upstreamBody = normalized
	}
	updatedBody, policyErr := s.applyOpenAIFastPolicyToBody(ctx, account, upstreamModel, upstreamBody)
	if policyErr != nil {
		var blocked *OpenAIFastBlockedError
		if errors.As(policyErr, &blocked) {
			MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
			writeChatCompletionsError(c, http.StatusForbidden, "permission_error", blocked.Message)
		}
		return nil, policyErr
	}
	upstreamBody = updatedBody
	// DeepSeek 兼容中转与官方 CC 端点都只接受 type=function。客户端按
	// Responses 习惯写 {"type":"web_search"} 时，这里换成网关自己的 function
	// 工具；响应路径的 applyDeepSeekSearchResults 会执行这次搜索。
	deepSeekSearchPrepared := false
	if account.Platform == PlatformDeepseek && deepSeekToolInjectionEnabled(c) {
		if _, enabled := deepSeekSearchGroupEnabled(c, account); enabled {
			if prepared, changed := prepareDeepSeekChatSearchTools(upstreamBody); changed {
				upstreamBody = prepared
				deepSeekSearchPrepared = true
			}
		}
	}
	if c != nil {
		c.Set(deepSeekRawChatSearchPreparedKey, deepSeekSearchPrepared)
	}
	// Keep the final outbound tier separate from the observed response tier so
	// usage recording can apply the selected credential's response contract.
	serviceTier := extractOpenAIServiceTierFromBody(c, upstreamBody)
	if account.Platform == PlatformGrok {
		strippedBody, stripErr := stripRedundantGrokChatViewImageTool(upstreamBody)
		if stripErr != nil {
			return nil, fmt.Errorf("strip redundant Grok Chat view_image tool: %w", stripErr)
		}
		upstreamBody = strippedBody
	}

	// Grok Composer does not accept image_url parts directly, but Grok Build
	// can describe the images first. Bridge only this exact failure mode.
	token, tokenKind, err := s.getRequestCredential(ctx, c, account)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(token) == "" {
		return nil, fmt.Errorf("account %d missing %s credential", account.ID, tokenKind)
	}

	var bridgeUsage OpenAIUsage
	if account.Platform == PlatformGrok {
		bridgedBody, usage, bridged, bridgeErr := s.bridgeGrokComposerImageInputs(ctx, c, account, upstreamBody, token)
		if bridgeErr != nil {
			var failoverErr *UpstreamFailoverError
			if !errors.As(bridgeErr, &failoverErr) && c != nil && c.Writer != nil && !c.Writer.Written() {
				writeChatCompletionsError(c, http.StatusBadGateway, "upstream_error", bridgeErr.Error())
			}
			return nil, bridgeErr
		}
		if bridged {
			upstreamBody = bridgedBody
			addOpenAIUsage(&bridgeUsage, usage)
		}
	}

	if clientStream {
		var usageErr error
		upstreamBody, usageErr = ensureOpenAIChatStreamUsage(upstreamBody)
		if usageErr != nil {
			return nil, fmt.Errorf("enable stream usage: %w", usageErr)
		}
	}
	if account.Platform == PlatformGrok {
		upstreamBody, err = stripGrokChatPromptCacheKey(upstreamBody)
		if err != nil {
			return nil, fmt.Errorf("remove Responses-only Grok prompt cache key: %w", err)
		}
		upstreamBody, err = normalizeGrokChatReasoningEffort(upstreamBody, upstreamModel)
		if err != nil {
			return nil, fmt.Errorf("normalize Grok chat reasoning effort: %w", err)
		}
		upstreamBody, err = sanitizeGrokUnsupportedFields(upstreamBody)
		if err != nil {
			return nil, fmt.Errorf("sanitize Grok unsupported fields: %w", err)
		}
	}
	upstreamBody = applyOllamaCloudRawChatCompletionsRequest(account, upstreamBody)
	upstreamBody = clampOllamaCloudUpstreamMaxTokens(account, upstreamBody)

	logger.L().Debug("openai chat_completions raw: forwarding without protocol conversion",
		zap.Int64("account_id", account.ID),
		zap.String("original_model", originalModel),
		zap.String("billing_model", billingModel),
		zap.String("upstream_model", upstreamModel),
		zap.Bool("stream", clientStream),
	)

	// 5. Build and send upstream request via the shared CC pipeline
	targetURL, err := s.rawChatCompletionsURL(account)
	if err != nil {
		return nil, err
	}
	upstreamBody, err = normalizeStrictChatDeveloperRoles(account, targetURL, upstreamBody)
	if err != nil {
		writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, err
	}
	if inlinedBody, inlined, inlineErr := inlineKimiMediaURLsForRequest(ctx, c, account, upstreamModel, upstreamBody, kimiMediaEndpointChatCompletions, s.cfg); inlineErr != nil {
		writeKimiMediaValidationError(c, kimiMediaEndpointChatCompletions, inlineErr)
		return nil, inlineErr
	} else if inlined {
		upstreamBody = inlinedBody
	}
	SetActualOpenAIUpstreamEndpoint(c, grokChatRawEndpoint)
	customUA := account.GetOpenAIUserAgent()
	if customUA == "" && account.IsGrokOAuth() {
		customUA = defaultGrokUpstreamUserAgent()
	}
	clientCtx := openAIClientContext(ctx, c)
	bridgeOnlyClientGoneResult := func() *OpenAIForwardResult {
		if bridgeUsage.InputTokens == 0 && bridgeUsage.OutputTokens == 0 {
			return nil
		}
		re := extractCCReasoningEffortFromBody(body, upstreamModel, billingModel, originalModel)
		re = ApplyThinkingEnabledFallback(re, body, billingModel)
		return &OpenAIForwardResult{
			Usage:                bridgeUsage,
			Model:                originalModel,
			BillingModel:         billingModel,
			UpstreamModel:        upstreamModel,
			ReasoningEffort:      re,
			Stream:               clientStream,
			Duration:             time.Since(startTime),
			ClientDisconnect:     true,
			ImageCountUnmeasured: true,
		}
	}
	EvictStaleBodyTopSlots(c, upstreamBody)
	resp, err := s.sendCCUpstreamRequest(ctx, c, account, targetURL, upstreamBody, clientStream, token, customUA, grokCacheIdentity)
	if err != nil {
		if clientErr := openAIClientErr(clientCtx); clientErr != nil {
			if errors.Is(err, errOpenAIRequestNotSent) {
				return bridgeOnlyClientGoneResult(), clientErr
			}
			re := extractCCReasoningEffortFromBody(body, upstreamModel, billingModel, originalModel)
			re = ApplyThinkingEnabledFallback(re, body, billingModel)
			res := newClientGoneOpenAIForwardResultForProtocol(
				c, account, upstreamBody, originalModel, billingModel, upstreamModel, re, clientStream, startTime, incompleteProtocolOpenAIChat,
			)
			if res != nil {
				addOpenAIUsage(&res.Usage, bridgeUsage)
				return res, clientErr
			}
			return bridgeOnlyClientGoneResult(), clientErr
		}
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	// 7. Handle error response with failover
	if resp.StatusCode >= 400 {
		if clientErr := openAIClientErr(clientCtx); clientErr != nil {
			return bridgeOnlyClientGoneResult(), clientErr
		}
		respBody, upstreamMsg, readErr := s.readOpenAIUpstreamErrorWithError(resp)
		if errors.Is(readErr, errOpenAIUpstreamWaitLimit) {
			return s.openAIStreamSilenceHTTPError(c, resp, respBody, readErr, originalModel, billingModel, upstreamModel, clientStream, startTime)
		}
		if clientErr := openAIClientErr(clientCtx); clientErr != nil {
			return bridgeOnlyClientGoneResult(), clientErr
		}
		if (account.Platform != PlatformGrok || resp.StatusCode == http.StatusForbidden) && IsGlobalIPBlacklistResponse(respBody) {
			MarkGlobalIPBlacklistRejection(c)
			setOpsUpstreamError(c, resp.StatusCode, GlobalIPBlacklistSessionBlockedMessage(), "")
			return nil, newGlobalIPBlacklistFailoverError(resp.StatusCode, resp.Header, respBody)
		}
		if account.Platform == PlatformGrok {
			kind := "http_error"
			if s.shouldFailoverGrokUpstreamError(resp.StatusCode, respBody) {
				kind = "failover"
			}
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
				ProxyID:            opsUpstreamProxyID(account),
				ProxyName:          opsUpstreamProxyName(account),
				Platform:           account.Platform,
				AccountID:          account.ID,
				AccountName:        account.Name,
				UpstreamStatusCode: resp.StatusCode,
				UpstreamRequestID:  firstNonEmpty(resp.Header.Get("x-request-id"), resp.Header.Get("xai-request-id")),
				Kind:               kind,
				Message:            upstreamMsg,
			})
			s.handleGrokAccountUpstreamError(withGrokTeamRateLimitModel(ctx, upstreamModel), account, resp.StatusCode, resp.Header, respBody)
			if s.shouldFailoverGrokUpstreamError(resp.StatusCode, respBody) {
				retryable, retryDelay, retryDeadline, retryMax := grokSameAccountRetryMetadata(account, resp.StatusCode, respBody)
				return nil, &UpstreamFailoverError{
					StatusCode:               resp.StatusCode,
					ResponseBody:             respBody,
					ResponseHeaders:          resp.Header.Clone(),
					RetryableOnSameAccount:   retryable,
					RequestScopedTransient:   retryable && resp.StatusCode == http.StatusTooManyRequests,
					SameAccountRetryDelay:    retryDelay,
					SameAccountRetryDeadline: retryDeadline,
					SameAccountRetryMax:      retryMax,
				}
			}
			return s.handleChatCompletionsErrorResponse(resp, c, account, billingModel)
		}
		if foErr := s.failoverOpenAIUpstreamHTTPError(ctx, c, account, resp, respBody, upstreamMsg, upstreamModel, billingModel); foErr != nil {
			return nil, foErr
		}
		stashDeepSeekSafetyRequestMeta(c, deepSeekSafetyRequestMeta{
			RequestBody:      firstNonEmptyBytes(takeDeepSeekSafetySentBody(c), upstreamBody),
			OriginalModel:    originalModel,
			BillingModel:     billingModel,
			UpstreamModel:    upstreamModel,
			UpstreamEndpoint: "/v1/chat/completions",
			Stream:           clientStream,
			StartTime:        startTime,
			ReasoningEffort:  reasoningEffort,
			ServiceTier:      resolvedOpenAIUpstreamServiceTier(c, serviceTier),
		})
		return s.handleChatCompletionsErrorResponse(resp, c, account, billingModel)
	}

	if account.Platform == PlatformGrok {
		s.updateGrokUsageFromResponse(withGrokTeamRateLimitModel(ctx, upstreamModel), account, resp.Header, resp.StatusCode)
	}

	// 8. Forward response
	// Keep the body that went upstream: a request that ends without a usage report is
	// billed for the input it really sent (see applyCompatIncompleteUsage).
	stashCompatUpstreamRequestBodyForProtocol(c, account, upstreamBody, incompleteProtocolOpenAIChat)
	var result *OpenAIForwardResult
	var forwardErr error
	if clientStream {
		_, releaseRawCC := PushServiceRequestBodyRelease(ctx, c, func(_ *Account) {
			body = nil
			upstreamBody = nil
		})
		defer releaseRawCC()
		reqBodyLen := len(body)
		result, forwardErr = s.streamRawChatCompletions(c, resp, account, originalModel, billingModel, upstreamModel, reasoningEffort, serviceTier, startTime, reqBodyLen)
	} else {
		result, forwardErr = s.bufferRawChatCompletions(c, resp, account, originalModel, billingModel, upstreamModel, reasoningEffort, serviceTier, startTime)
	}
	if result != nil {
		addOpenAIUsage(&result.Usage, bridgeUsage)
		result.UpstreamEndpoint = grokChatRawEndpoint
	}
	return result, forwardErr
}

func (s *OpenAIGatewayService) rawChatCompletionsURL(account *Account) (string, error) {
	if account.Platform == PlatformGrok {
		targetURL, err := buildGrokChatCompletionsURL(account, s.cfg, s.settingService)
		if err != nil {
			return "", fmt.Errorf("invalid grok base_url: %w", err)
		}
		return targetURL, nil
	}

	return s.openAIChatCompletionsTargetURL(account)
}

// streamRawChatCompletions 透传上游 CC SSE 流到客户端，并提取 usage（包括
// 末尾 [DONE] 之前的 chunk 中的 usage 字段，按 OpenAI CC 协议）。
//
// usage 字段仅在客户端请求 stream_options.include_usage=true 时出现于上游响应中。
// 网关会对上游强制打开 include_usage 以保证计费完整，并原样向下游透传 usage，
// 让级联代理或下游计费系统也能拿到完整用量。
func (s *OpenAIGatewayService) streamRawChatCompletions(
	c *gin.Context,
	resp *http.Response,
	account *Account,
	originalModel string,
	billingModel string,
	upstreamModel string,
	reasoningEffort *string,
	serviceTier *string,
	startTime time.Time,
	requestBodyLen int,
) (*OpenAIForwardResult, error) {
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	requestID := resp.Header.Get("x-request-id")
	releaseCtx := context.TODO()
	if c != nil && c.Request != nil {
		releaseCtx = c.Request.Context()
	}
	writeStreamHeaders := s.newStreamHeaderWriter(c, resp.Header)
	streamInterval := resolveOpenAIRawChatStreamIntervalTimeout(s.cfg, account, resp.Body)
	keepaliveInterval := time.Duration(0)
	if s.cfg != nil {
		keepaliveInterval = streamengine.ResolveKeepaliveInterval(s.cfg.Gateway.StreamKeepaliveInterval)
	}
	scanner, releaseScannerBuf := s.newUpstreamSSEScannerPooled(resp.Body)
	// Read once: the chunk carrying usage arrives much later, and the headers are
	// the only source of the per-TTL split.
	streamCacheFiveMinute, streamCacheOneHour, streamCacheBucketsOK := ParseMSHCacheWriteBuckets(resp.Header)

	// Direct requesttiming / StreamOutcomeReporter wiring: delay enabling until
	// right before writeStreamHeaders() commits SSE headers so pre-output
	// failover and JSON error paths keep default OutcomeObserver behavior.
	timingCtx := releaseCtx
	if c != nil && c.Request != nil && requesttiming.From(c.Request.Context()) != nil {
		timingCtx = c.Request.Context()
	}
	timingCtx = requesttiming.ResponseContext(timingCtx, resp)
	outcomeReporter := streamOutcomeReporterFromContext(c)
	directOutcomeEnabled := false
	directHeadersWritten := false
	directTextReported := false
	directExpectsTerminal := false
	directSawCompleted := false
	directSawFailed := false
	directTerminalReported := false
	enableDirectOutcome := func() {
		if directOutcomeEnabled || outcomeReporter == nil {
			return
		}
		directOutcomeEnabled = outcomeReporter.EnableDirectStreamOutcome()
	}
	commitDirectOutcome := func(out rawCCLineOutcome) {
		if out.expectsTerminal {
			directExpectsTerminal = true
		}
		if out.sawCompleted {
			directSawCompleted = true
		}
		if out.sawFailed {
			directSawFailed = true
		}
		if out.hasTextDelta && !directTextReported && directOutcomeEnabled {
			outcomeReporter.MarkStreamTextDelta()
			directTextReported = true
		}
	}
	reportDirectTerminalOnce := func() {
		if directTerminalReported {
			return
		}
		terminalOutcome := ""
		switch {
		case directSawFailed:
			terminalOutcome = "failed"
		case directSawCompleted:
			terminalOutcome = "completed"
		case directExpectsTerminal:
			terminalOutcome = "incomplete"
		}
		if terminalOutcome == "" {
			return
		}
		directTerminalReported = true
		requesttiming.Output(timingCtx, false, false, terminalOutcome)
		if directOutcomeEnabled {
			outcomeReporter.ReportStreamTerminal(terminalOutcome)
		}
	}
	defer func() {
		if !directOutcomeEnabled {
			return
		}
		if directSawFailed || directSawCompleted || directExpectsTerminal {
			reportDirectTerminalOnce()
			return
		}
		if !directHeadersWritten {
			outcomeReporter.DisableDirectStreamOutcome()
		}
	}()

	var usage OpenAIUsage
	ttftTracker := streamengine.NewTTFTTracker(startTime)
	var firstContentChunkMs *int
	policyRefusal := false
	clientDisconnected := false
	doneDeliveredToClient := false
	clientClosedAfterDone := false
	clientOutputStarted := false
	nonBillableUpstreamError := false
	upstreamErrorPending := false
	upstreamErrorBuffered := false
	upstreamErrorDelivered := false
	fb := streamengine.NewFrameBoundary(rawCCSSEEventBufferCap)
	var eventBufOutcome rawCCLineOutcome
	eventBufHasData := false
	var eventOverflowErr error
	isGrokAccount := account != nil && strings.EqualFold(strings.TrimSpace(account.Platform), PlatformGrok)
	isOllamaCloud := isOllamaCloudRawChatCompletionsAccount(account)
	var eventDataBuf []byte
	eventDataLines := 0
	eventDataOverflowed := false
	pendingLines := make([]rawCCPendingLine, 0, 8)
	pendingLinesBytes := 0
	rawCCOutputReady := false
	rawCCTerminalReady := false
	refusalDetector := newOpenAIChatSilentRefusalDetector(requestBodyLen)
	var terminal openAIRawStreamTerminalState
	sawFinalOutput := false
	firstEventFlushed := false
	unflushedOutput := false
	var protocolRefusalErr error
	pendingSSEEventType := ""
	lastDownstreamWriteAt := time.Now()
	resetEventDataAccumulator := func() {
		if cap(eventDataBuf) <= rawCCSSEEventBufferCap {
			eventDataBuf = eventDataBuf[:0]
		} else {
			eventDataBuf = nil
		}
		eventDataLines = 0
		eventDataOverflowed = false
	}

	// The client leaving (its request ends, or a write to it fails) closes the upstream
	// at once: the next read fails and the loop ends. Lines the scanner already buffered
	// are still processed, so a usage chunk that had arrived keeps its real numbers;
	// otherwise the output tallied so far and the input sent are billed from an estimate.
	watch := newCompatClientWatch(c, resp.Body)
	defer watch.Stop()
	var tally compatChatTally
	guardCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(context.Background(), c)
	var balanceAbortErr error
	markGone := func() {
		clientDisconnected = true
		watch.Disconnect()
	}
	writeSingleLine := func(line string) error {
		return fb.WriteSingleLine(c.Writer, line)
	}
	flushPendingLinesIfNeeded := func() bool {
		if clientOutputStarted {
			return true
		}
		enableDirectOutcome()
		writeStreamHeaders()
		directHeadersWritten = true
		for _, pending := range pendingLines {
			if werr := writeSingleLine(pending.line); werr != nil {
				markGone()
				logger.L().Debug("openai chat_completions raw: client disconnected, upstream closed",
					zap.Error(werr),
					zap.String("request_id", requestID),
				)
				return false
			}
			commitDirectOutcome(pending.outcome)
		}
		pendingLines = pendingLines[:0]
		pendingLinesBytes = 0
		TriggerRequestBodyRelease(releaseCtx, c, account)
		clientOutputStarted = true
		upstreamErrorDelivered = upstreamErrorDelivered || upstreamErrorBuffered
		lastDownstreamWriteAt = time.Now()
		return true
	}
	discardOrClosePartialEvent := func() {
		eventBufOutcome = rawCCLineOutcome{}
		eventBufHasData = false
		resetEventDataAccumulator()
		if !clientDisconnected && !clientClosedAfterDone && clientOutputStarted {
			closed, werr := fb.DiscardOrClose(c.Writer)
			if werr != nil {
				if doneDeliveredToClient {
					clientClosedAfterDone = true
				} else {
					markGone()
				}
			} else if closed {
				c.Writer.Flush()
				unflushedOutput = false
				firstEventFlushed = true
				lastDownstreamWriteAt = time.Now()
			}
		} else {
			fb.ResetEventBuf()
			fb.SetInPartialEvent(false)
		}
	}
	emitGrokProtocolRefusal := func(payloadBytes []byte, currentLine string, hasCurrentLine bool) {
		s.parseSSEUsageBytesWithType(payloadBytes, pendingSSEEventType, &usage)
		if !clientDisconnected {
			if pendingSSEEventType != "" || fb.InPartialEvent() {
				if !flushPendingLinesIfNeeded() {
					resetEventDataAccumulator()
					return
				}
				// This line reader already relayed (or buffered) the event: header.
				// Emit any buffered lines together with the refusal data and terminator.
				setOpsUpstreamError(c, http.StatusForbidden, extractOpenAISSEErrorMessage(payloadBytes), truncateString(string(payloadBytes), 2048))
				MarkResponseCommitted(c)
				out := fb.PrepareWriteBuf("")
				out = append(out, fb.BufferedBytes()...)
				fb.ResetEventBuf()
				eventBufOutcome = rawCCLineOutcome{}
				eventBufHasData = false
				if hasCurrentLine {
					out = append(out, currentLine...)
					out = append(out, '\n', '\n')
				} else {
					out = append(out, '\n')
				}
				written, werr := c.Writer.Write(out)
				fb.RetainWriteBuf(out)
				fb.SetInPartialEvent(false)
				if werr != nil {
					markGone()
					logger.L().Debug("openai chat_completions raw: client disconnected during refusal write",
						zap.Error(werr),
						zap.String("request_id", requestID),
					)
				} else {
					if directOutcomeEnabled && written > 0 {
						directSawFailed = true
						directExpectsTerminal = true
					}
					c.Writer.Flush()
				}
			} else {
				pendingLines = pendingLines[:0]
				pendingLinesBytes = 0
				discardOrClosePartialEvent()
				_ = s.writeGrokModerationRefusalProtocolError(resp, c, account, payloadBytes)
				if directOutcomeEnabled {
					directSawFailed = true
					directExpectsTerminal = true
				}
			}
		}
		resetEventDataAccumulator()
	}

	writeLine := func(line string, outcome rawCCLineOutcome, bufferLine bool) {
		if clientDisconnected || clientClosedAfterDone {
			return
		}
		if !clientOutputStarted && ((!rawCCOutputReady && !rawCCTerminalReady) || !refusalDetector.ShouldReleaseClientOutput()) {
			if pendingLinesBytes+len(line)+1 > openAIFirstOutputStageMaxBytes {
				pendingLines = pendingLines[:0]
				pendingLinesBytes = 0
				eventOverflowErr = fmt.Errorf("upstream pre-output SSE buffer exceeded %d bytes", openAIFirstOutputStageMaxBytes)
				return
			}
			pendingLines = append(pendingLines, rawCCPendingLine{
				line:    strings.Clone(line),
				outcome: outcome,
			})
			pendingLinesBytes += len(line) + 1
			return
		}
		if line == "" {
			if !flushPendingLinesIfNeeded() {
				return
			}
			werr := fb.WriteBlankLine(c.Writer)
			if werr != nil {
				eventBufOutcome = rawCCLineOutcome{}
				eventBufHasData = false
				if doneDeliveredToClient {
					clientClosedAfterDone = true
					return
				}
				markGone()
				logger.L().Debug("openai chat_completions raw: client disconnected, upstream closed",
					zap.Error(werr),
					zap.String("request_id", requestID),
				)
				return
			}
			commitDirectOutcome(mergeRawCCLineOutcome(eventBufOutcome, outcome))
			eventBufOutcome = rawCCLineOutcome{}
			eventBufHasData = false
			unflushedOutput = true
			lastDownstreamWriteAt = time.Now()
			return
		}
		if bufferLine {
			if !fb.BufferLine(line) {
				discardOrClosePartialEvent()
				eventOverflowErr = fmt.Errorf("upstream SSE event buffer exceeded %d bytes", rawCCSSEEventBufferCap)
				return
			}
			eventBufOutcome = mergeRawCCLineOutcome(eventBufOutcome, outcome)
			return
		}
		eventBufHasData = false
		if !flushPendingLinesIfNeeded() {
			return
		}
		var werr error
		hadBuffered := fb.HasBuffered()
		pendingOutcome := eventBufOutcome
		eventBufOutcome = rawCCLineOutcome{}
		if hadBuffered {
			lineBuf := append(fb.PrepareWriteBuf(line), '\n')
			var bufferedCommitted bool
			_, bufferedCommitted, werr = fb.WriteOrBufferLineWithNewlineDetail(c.Writer, lineBuf, false)
			fb.RetainWriteBuf(lineBuf)
			if werr == nil {
				commitDirectOutcome(mergeRawCCLineOutcome(pendingOutcome, outcome))
			} else if bufferedCommitted {
				commitDirectOutcome(pendingOutcome)
			}
		} else {
			werr = writeSingleLine(line)
			if werr == nil {
				commitDirectOutcome(outcome)
			}
		}
		if werr != nil {
			if doneDeliveredToClient {
				clientClosedAfterDone = true
				return
			}
			markGone()
			logger.L().Debug("openai chat_completions raw: client disconnected, upstream closed",
				zap.Error(werr),
				zap.String("request_id", requestID),
			)
			return
		}
		fb.SetInPartialEvent(true)
		unflushedOutput = true
		lastDownstreamWriteAt = time.Now()
	}

	resultWithUsage := func() *OpenAIForwardResult {
		nonBillable := nonBillableUpstreamError || (resp != nil && resp.StatusCode >= http.StatusBadRequest)
		if policyRefusal {
			usage.Refusal = true
		}
		if !nonBillable {
			deliveredOut := 0
			if usage.OutputTokens == 0 && usage.ImageOutputTokens == 0 {
				deliveredOut = tally.EstimateTokens()
			}
			fillCompatDeliveredOutputAndZeroInput(c, &usage, deliveredOut, account, upstreamModel, originalModel)
		}
		dur := time.Since(startTime)
		ttft := ttftTracker.MillisecondsPtr()
		if ttft == nil && !nonBillable && (usage.OutputTokens > 0 || tally.EstimateTokens() > 0) {
			if firstContentChunkMs != nil {
				v := *firstContentChunkMs
				if maxMs := int(dur.Milliseconds()); v > maxMs {
					v = maxMs
				}
				ttft = &v
			} else {
				v := int(dur.Milliseconds())
				ttft = &v
			}
		}
		return &OpenAIForwardResult{
			RequestID:                     requestID,
			UpstreamHeaders:               resp.Header,
			Usage:                         usage,
			Model:                         originalModel,
			BillingModel:                  billingModel,
			UpstreamModel:                 upstreamModel,
			UpstreamResponseModel:         observedUpstreamResponseModel(c),
			UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
			UpstreamResponseServiceTier:   observedUpstreamResponseServiceTier(c),
			ReasoningEffort:               reasoningEffort,
			ServiceTier:                   resolvedOpenAIUpstreamServiceTier(c, serviceTier),
			Stream:                        true,
			Duration:                      dur,
			FirstTokenMs:                  ttft,
			ClientDisconnect:              !doneDeliveredToClient && (clientDisconnected || watch.Gone()),
			NonBillableUpstreamError:      nonBillable,
			PolicyRefusalBilled:           policyRefusal || usage.Refusal,
			ImageCountUnmeasured:          true,
		}
	}
	// finishIncomplete bills what the stream produced and the input that was sent when
	// no usage chunk arrived. Usage the upstream reported is never overwritten.
	finishIncomplete := func(cause error, clientGone bool) *OpenAIForwardResult {
		if resp != nil && resp.StatusCode >= http.StatusBadRequest {
			nonBillableUpstreamError = true
			res := resultWithUsage()
			res.IncompleteStream = false
			return res
		}
		replaceUpTo := 0
		if balanceAbortErr != nil && !sawFinalOutput {
			replaceUpTo = usage.OutputTokens
		}
		applyCompatIncompleteUsage(c, &usage, compatIncompleteUsage{
			Path: "raw_chat_stream", Account: account, Model: originalModel, RequestID: requestID,
			ClientGone: clientGone, Cause: cause, OutputEstimate: tally.EstimateTokens(),
			ReplaceOutputUpTo: replaceUpTo,
		})
		res := resultWithUsage()
		res.IncompleteStream = !res.NonBillableUpstreamError
		return res
	}

	processLine := func(lineView string, queueDrained bool) bool {
		observedBytes := 0
		var lineOutcome rawCCLineOutcome
		bufferLine := false
		isDoneLine := false
		fastHandled := false
		var fastFrame rawCCFastFrame
		if lineView == "" {
			if isGrokAccount && eventDataLines > 1 && !eventDataOverflowed && len(eventDataBuf) > 0 {
				if refusalErr := grokModerationRefusalProtocolError(account, eventDataBuf); refusalErr != nil {
					emitGrokProtocolRefusal(append([]byte(nil), eventDataBuf...), "", false)
					protocolRefusalErr = refusalErr
					return true
				}
			}
			resetEventDataAccumulator()
		}
		if eventType, ok := extractOpenAISSEEventLine(lineView); ok {
			if eventType == "error" && (fb.InPartialEvent() || pendingSSEEventType != "" || eventBufHasData) {
				discardOrClosePartialEvent()
			}
			pendingSSEEventType = strings.Clone(eventType)
			bufferLine = true
		} else if strings.HasPrefix(lineView, "id:") || strings.HasPrefix(lineView, "retry:") || strings.HasPrefix(lineView, ":") {
			bufferLine = true
		}
		if payload, ok := extractOpenAISSEDataLine(lineView); ok {
			if gluedHeader, glued := detectGluedAnthropicSSEErrorHeader(payload); glued {
				terminal.sawDataLine = true
				discardOrClosePartialEvent()
				pendingSSEEventType = "error"
				nonBillableUpstreamError = true
				upstreamErrorPending = true
				writeLine(gluedHeader, rawCCLineOutcome{}, true)
				return false
			}
			refusalDetector.ObserveSSELine(lineView)
			trimmedPayload := strings.TrimSpace(payload)
			if refusalErr := grokModerationRefusalProtocolErrorFromString(account, payload); refusalErr != nil {
				// Some relays carry a real 403 inside an HTTP 200 CC stream,
				// including Responses failure envelopes on the raw endpoint.
				// Stop before missing-usage/truncation handling can replace it.
				emitGrokProtocolRefusal(append([]byte(nil), payload...), lineView, true)
				protocolRefusalErr = refusalErr
				return true
			}
			if isGrokAccount && !eventDataOverflowed {
				extra := len(payload)
				if eventDataLines > 0 {
					extra++
				}
				if len(eventDataBuf)+extra > rawCCSSEEventBufferCap {
					eventDataOverflowed = true
					if cap(eventDataBuf) <= rawCCSSEEventBufferCap {
						eventDataBuf = eventDataBuf[:0]
					} else {
						eventDataBuf = nil
					}
				} else {
					if eventDataLines > 0 {
						eventDataBuf = append(eventDataBuf, '\n')
					}
					eventDataBuf = append(eventDataBuf, payload...)
					eventDataLines++
				}
			}
			completeDataLine := false
			if trimmedPayload == "[DONE]" {
				isDoneLine = true
				completeDataLine = true
				terminal.ObserveDataLine(trimmedPayload)
				if !refusalDetector.IsSilentRefusal() {
					rawCCTerminalReady = true
				}
				lineOutcome = rawCCLineOutcome{
					expectsTerminal: true,
					sawCompleted:    true,
				}
			} else if pendingSSEEventType == "" {
				fastFrame, fastHandled = scanRawCCFastFrame(trimmedPayload)
			}
			if fastHandled {
				completeDataLine = true
				terminal.sawDataLine = true
				if fastFrame.hasUsageObj {
					terminal.sawUsage = true
				}
				if fastFrame.hasFinishReasonNonNull {
					terminal.sawFinishReason = true
				}
				if terminal.Terminated() && !refusalDetector.IsSilentRefusal() {
					rawCCTerminalReady = true
				}
				if fastFrame.hasFinishReasonError {
					nonBillableUpstreamError = true
					upstreamErrorPending = true
				} else if nonBillableUpstreamError && fastFrame.hasFinishReasonNonError {
					nonBillableUpstreamError = false
				}
				if model := strings.TrimSpace(fastFrame.model); model != "" {
					observer.Observe(model, false)
					if fastFrame.serviceTier != "" {
						observer.ObserveServiceTier(normalizeObservedOpenAIServiceTier(fastFrame.serviceTier), false)
					}
				}
				if fastFrame.hasPolicyRefusal {
					policyRefusal = true
				}
				MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, []byte(payload), requestID)
				observedBytes = tally.AddPayload(payload)
				var lazyRoot gjson.Result
				parsedRoot := false
				getRoot := func() gjson.Result {
					if !parsedRoot {
						lazyRoot = gjson.Parse(payload)
						parsedRoot = true
					}
					return lazyRoot
				}
				if fastFrame.hasUsageObj {
					if u := extractCCStreamUsageFromRootWithBuckets(getRoot(), streamCacheFiveMinute, streamCacheOneHour, streamCacheBucketsOK); u != nil {
						usage = *u
						if terminal.sawFinishReason && u.OutputTokens > 0 {
							sawFinalOutput = true
						}
					}
				}
				if firstContentChunkMs == nil && fastFrame.choiceCount > 0 {
					elapsed := int(time.Since(startTime).Milliseconds())
					firstContentChunkMs = &elapsed
				}
				if !rawCCOutputReady || !ttftTracker.Recorded() {
					startsOutput, startsTTFT := classifyRawCCStreamRoot(getRoot(), trimmedPayload, pendingSSEEventType)
					if startsOutput {
						rawCCOutputReady = true
					}
					if startsTTFT {
						ttftTracker.Mark()
					}
				}
			} else if !isDoneLine {
				MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, []byte(payload), requestID)
				root := gjson.Parse(payload)
				terminal.ObserveRoot(root, trimmedPayload)
				if terminal.Terminated() && !refusalDetector.IsSilentRefusal() {
					rawCCTerminalReady = true
				}
				rootType := root.Get("type").String()
				validJSON := false
				validJSONChecked := false
				checkValidJSON := func() bool {
					if !validJSONChecked {
						validJSON = validJSONStringBytes(payload)
						validJSONChecked = true
					}
					return validJSON
				}
				if len(trimmedPayload) >= 2 {
					last := trimmedPayload[len(trimmedPayload)-1]
					if last == '}' || last == ']' {
						completeDataLine = checkValidJSON()
					}
				}
				if rootType != "" || jsonMayContainText(trimmedPayload, "status") || jsonMayContainText(trimmedPayload, "error") {
					lineOutcome = observeRawCCDirectOutcome(root, trimmedPayload, rootType, checkValidJSON())
				}
				if openAIExplicitUpstreamError(root, pendingSSEEventType) {
					nonBillableUpstreamError = true
					upstreamErrorPending = true
				} else if rootType == "response.completed" || rootType == "response.done" {
					nonBillableUpstreamError = false
				} else if nonBillableUpstreamError && jsonMayContainText(payload, "finish_reason") {
					choices := root.Get("choices")
					if !root.IsObject() {
						choices = gjson.Get(payload, "choices")
					}
					if choices.IsArray() {
						choices.ForEach(func(_, choice gjson.Result) bool {
							reason := choice.Get("finish_reason").String()
							if reason != "" && reason != "error" {
								nonBillableUpstreamError = false
								return false
							}
							return true
						})
					} else if choices.Exists() {
						reason := choices.Get("finish_reason").String()
						if reason != "" && reason != "error" {
							nonBillableUpstreamError = false
						}
					}
				}
				if jsonMayContainText(payload, "model") {
					observer.ObserveOpenAIFrame(openAISSEDataFrame{
						root:      root,
						eventType: strings.TrimSpace(rootType),
						validJSON: checkValidJSON(),
					})
				}
				if jsonMayContainText(payload, "finish_reason") || rootType == "response.incomplete" {
					if openAIChatRootHasPolicyRefusal(root) {
						policyRefusal = true
					}
				}
				observedBytes = tally.AddRoot(root, payload)
				if u := extractCCStreamUsageFromRootWithBuckets(root, streamCacheFiveMinute, streamCacheOneHour, streamCacheBucketsOK); u != nil {
					usage = *u
					if (terminal.sawFinishReason || rootType == "response.completed" || rootType == "response.done") && u.OutputTokens > 0 {
						sawFinalOutput = true
					}
				}
				if completeDataLine && firstContentChunkMs == nil && root.IsObject() {
					if choices := root.Get("choices"); choices.Exists() && choices.IsArray() && len(choices.Array()) > 0 {
						elapsed := int(time.Since(startTime).Milliseconds())
						firstContentChunkMs = &elapsed
					}
				}
				if completeDataLine && (!rawCCOutputReady || !ttftTracker.Recorded()) {
					startsOutput, startsTTFT := classifyRawCCStreamRoot(root, trimmedPayload, pendingSSEEventType)
					if startsOutput {
						rawCCOutputReady = true
					}
					if startsTTFT {
						ttftTracker.Mark()
					}
				}
			}
			bufferLine = !completeDataLine
			if bufferLine {
				eventBufHasData = true
			}
		} else {
			refusalDetector.ObserveSSELine(lineView)
			if !rawCCOutputReady && lineView != "" && !bufferLine {
				rawCCOutputReady = true
			}
		}
		outLine := lineView
		if isOllamaCloud && outLine != "" {
			outLine = normalizeOllamaCloudChatCompletionsSSELine(outLine)
		}
		if (!fastHandled || fastFrame.hasToolCalls || isOllamaCloud) && strings.Contains(outLine, "tool_calls") {
			outLine = stripEmptyChatToolCallIdentityFromSSELine(outLine)
		}
		// Preserve the client rewrite order; billing enriches its own usage copy.
		if streamCacheBucketsOK {
			outLine = InjectChatCompletionCacheCreationIntoSSELine(outLine, streamCacheFiveMinute, streamCacheOneHour)
		}
		if (!fastHandled || fastFrame.hasUsageObj || streamCacheBucketsOK || isOllamaCloud) && strings.Contains(outLine, `"usage"`) {
			outLine = sanitizeChatCompletionUsageSSELine(outLine)
		}

		wasEventInProgress := fb.InPartialEvent()
		willBufferPending := !clientOutputStarted && ((!rawCCOutputReady && !rawCCTerminalReady) || !refusalDetector.ShouldReleaseClientOutput())
		sealingDone := isDoneLine && !doneDeliveredToClient && !willBufferPending && !clientClosedAfterDone && watch.BeginTerminalDelivery(clientDisconnected)
		writeLine(outLine, lineOutcome, bufferLine)
		if sealingDone {
			if clientDisconnected || eventOverflowErr != nil {
				watch.AbortTerminalDelivery()
			} else if clientOutputStarted {
				doneDeliveredToClient = true
			}
		}
		if eventOverflowErr != nil {
			_ = resp.Body.Close()
			return true
		}
		if outLine == "" {
			pendingSSEEventType = ""
			if upstreamErrorPending {
				upstreamErrorBuffered = true
				upstreamErrorPending = false
				if !clientDisconnected && clientOutputStarted {
					upstreamErrorDelivered = true
				}
			}
			if !clientDisconnected && !clientClosedAfterDone && clientOutputStarted && (queueDrained || !firstEventFlushed || terminal.sawDone) {
				c.Writer.Flush()
				firstEventFlushed = true
				unflushedOutput = false
			}
			if account != nil && account.IsGrok() && terminal.sawDone {
				return true
			}
			return false
		}
		// Standard SSE frames end with a blank separator line ("") right after
		// data:, which flushes the complete event in one write. On a non-empty
		// line, flush for [DONE], blank-line-less consecutive data: lines, or any
		// unflushed completed/data output once the channel queue is drained so
		// events never stall inside the 4 KiB HTTP writer buffer.
		if !clientDisconnected && !clientClosedAfterDone && clientOutputStarted {
			if !fb.HasBuffered() && (terminal.sawDone || (wasEventInProgress && strings.HasPrefix(outLine, "data:") && (queueDrained || !firstEventFlushed))) {
				c.Writer.Flush()
				firstEventFlushed = true
				unflushedOutput = false
			} else if unflushedOutput && queueDrained {
				c.Writer.Flush()
				unflushedOutput = false
			}
		}
		if observedBytes > 0 {
			if topUpErr := streamBalanceGuard.ObserveStreamingOutput(guardCtx, observedBytes); topUpErr != nil {
				if !clientDisconnected && clientOutputStarted {
					if fb.HasBuffered() {
						fb.FlushBufferedAndClose(c.Writer)
						eventBufOutcome = rawCCLineOutcome{}
						c.Writer.Flush()
					} else if fb.InPartialEvent() {
						writeLine("", rawCCLineOutcome{}, false)
						c.Writer.Flush()
					}
				}
				s.reportOpenAIStreamOutputHoldTopUpFailure(c, account, "OpenAI raw chat_completions", topUpErr)
				_ = resp.Body.Close()
				nonBillableUpstreamError = false
				balanceAbortErr = wrapStreamOutputHoldTopUpFailure(topUpErr)
				return true
			}
		}
		return false
	}

	var scanErr error
	if streamInterval <= 0 && keepaliveInterval <= 0 {
		defer releaseScannerBuf()
		for scanner.Scan() {
			if processLine(jsonView(scanner.Bytes()), true) {
				break
			}
		}
		scanErr = scanner.Err()
	} else {
		pump := streamengine.StartLinePump(streamengine.LinePumpConfig{
			Source:        scanner,
			Closer:        resp.Body,
			ReleaseOnExit: releaseScannerBuf,
			CanonicalLine: streamengine.CanonicalOpenAIEventLineBytes,
			PanicError:    errOpenAISSEPanic,
			OnPanic: func(recovered any) {
				var acctID int64
				if account != nil {
					acctID = account.ID
				}
				logOpenAISSEReaderPanic("chat_completions_raw", acctID, originalModel, recovered)
			},
		})
		defer pump.Stop()

		watchdog := streamengine.NewIntervalTicker(streamInterval)
		defer watchdog.Stop()

		keepalive := streamengine.NewKeepaliveTimer(keepaliveInterval)
		defer keepalive.Stop()

		clientCancelCh := watch.Done()
		var graceTimer *time.Timer
		var graceCh <-chan time.Time
		defer func() {
			if graceTimer != nil {
				graceTimer.Stop()
			}
		}()

	scanLoop:
		for {
			select {
			case ev, ok := <-pump.Events():
				if !ok {
					break scanLoop
				}
				if ev.Err != nil {
					scanErr = ev.Err
					break scanLoop
				}
				stop := processLine(jsonView(ev.Line), pump.QueueDrained())
				pump.Release(ev)
				if stop {
					_ = resp.Body.Close()
					break scanLoop
				}

			case <-clientCancelCh:
				clientCancelCh = nil
				if doneDeliveredToClient {
					clientClosedAfterDone = true
					if graceTimer == nil {
						graceTimer = time.NewTimer(compatPostTerminalEOFDrainGrace)
						graceCh = graceTimer.C
					}
					continue
				}
				markGone()
				if graceTimer == nil {
					graceTimer = time.NewTimer(compatClientGoneGrace)
					graceCh = graceTimer.C
				}

			case <-graceCh:
			drainGrace:
				for {
					select {
					case ev, ok := <-pump.Events():
						if !ok || ev.Err != nil {
							break drainGrace
						}
						stop := processLine(jsonView(ev.Line), pump.QueueDrained())
						pump.Release(ev)
						if stop {
							_ = resp.Body.Close()
							break scanLoop
						}
					default:
						break drainGrace
					}
				}
				if !doneDeliveredToClient {
					scanErr = context.Canceled
				}
				break scanLoop

			case <-watchdog.C():
				if !pump.QueueDrained() {
					continue
				}
				if !watchdog.Expired(pump.SinceLastRead()) {
					continue
				}
				_ = resp.Body.Close()
				if terminal.Terminated() {
					if !clientDisconnected && !clientOutputStarted && len(pendingLines) > 0 {
						if refusalDetector.IsSilentRefusal() {
							return nil, newOpenAISilentRefusalFailoverError(c, account, requestID)
						}
						sealingDone := terminal.sawDone && !doneDeliveredToClient && watch.BeginTerminalDelivery(clientDisconnected)
						if flushPendingLinesIfNeeded() {
							if sealingDone {
								doneDeliveredToClient = true
							}
							c.Writer.Flush()
							unflushedOutput = false
						} else if sealingDone {
							watch.AbortTerminalDelivery()
						}
					}
					if fb.InPartialEvent() && !clientDisconnected && !clientClosedAfterDone && clientOutputStarted {
						if werr := writeSingleLine(""); werr != nil {
							if doneDeliveredToClient {
								clientClosedAfterDone = true
							} else {
								markGone()
							}
						}
					}
					if !clientDisconnected && !clientClosedAfterDone && clientOutputStarted {
						c.Writer.Flush()
						unflushedOutput = false
					}
					return resultWithUsage(), nil
				}
				if clientDisconnected || watch.Gone() {
					return finishIncomplete(fmt.Errorf("stream usage incomplete after timeout"), true), nil
				}
				accountID := int64(0)
				if account != nil {
					accountID = account.ID
				}
				logger.L().Warn("openai chat_completions raw: stream data interval timeout",
					zap.String("request_id", requestID),
					zap.Int64("account_id", accountID),
					zap.String("model", originalModel),
					zap.Duration("interval", streamInterval),
				)
				if s.rateLimitService != nil {
					s.rateLimitService.HandleStreamTimeout(releaseCtx, account, originalModel)
				}
				timeoutErr := fmt.Errorf("stream data interval timeout")
				discardOrClosePartialEvent()
				if !clientOutputStarted {
					failoverErr := markOpenAIStreamEndedWithoutTerminal(
						newOpenAIRawStreamTruncatedFailoverError(c, account, requestID, timeoutErr, &tally),
					)
					return finishIncomplete(failoverErr, false), failoverErr
				}
				recordOpenAIRawStreamTruncation(c, account, requestID, timeoutErr, "http_error")
				return finishIncomplete(timeoutErr, false), newOpenAIUpstreamStreamReadError(timeoutErr)

			case <-keepalive.C():
				if clientDisconnected || clientClosedAfterDone || doneDeliveredToClient {
					keepalive.Disable()
					continue
				}
				if !clientOutputStarted || fb.InPartialEvent() || fb.HasBuffered() {
					keepalive.ResetInterval()
					continue
				}
				if !keepalive.Ready(lastDownstreamWriteAt) {
					continue
				}
				if _, werr := c.Writer.Write(rawCCSSEKeepaliveBytes); werr != nil {
					markGone()
					keepalive.Disable()
					logger.L().Debug("openai chat_completions raw: client disconnected during keepalive",
						zap.Error(werr),
						zap.String("request_id", requestID),
					)
					continue
				}
				c.Writer.Flush()
				unflushedOutput = false
				lastDownstreamWriteAt = time.Now()
				keepalive.ResetInterval()
			}
		}
	}
	if unflushedOutput && !clientDisconnected && !clientClosedAfterDone && clientOutputStarted {
		c.Writer.Flush()
		unflushedOutput = false
	}

	if protocolRefusalErr != nil {
		return resultWithUsage(), protocolRefusalErr
	}
	if balanceAbortErr != nil {
		if !clientOutputStarted && c != nil && c.Writer != nil && !c.Writer.Written() {
			status, errType, message := balanceHoldAbortClientError(balanceAbortErr)
			writeChatCompletionsError(c, status, errType, message)
		}
		return finishIncomplete(balanceAbortErr, clientDisconnected || watch.Gone()), balanceAbortErr
	}
	if eventOverflowErr != nil {
		if clientDisconnected || watch.Gone() {
			return finishIncomplete(eventOverflowErr, true), nil
		}
		logger.L().Warn("openai chat_completions raw: buffered SSE event exceeded cap",
			zap.Error(eventOverflowErr),
			zap.String("request_id", requestID),
			zap.Int64("account_id", account.ID),
			zap.String("upstream_model", upstreamModel),
			zap.Bool("client_output_started", clientOutputStarted),
		)
		if !clientOutputStarted {
			failoverErr := markOpenAIStreamEndedWithoutTerminal(
				newOpenAIRawStreamTruncatedFailoverError(c, account, requestID, eventOverflowErr, &tally),
			)
			return finishIncomplete(failoverErr, false), failoverErr
		}
		recordOpenAIRawStreamTruncation(c, account, requestID, eventOverflowErr, "http_error")
		return finishIncomplete(eventOverflowErr, false), newOpenAIUpstreamStreamReadError(eventOverflowErr)
	}

	clientGone := !doneDeliveredToClient && (clientDisconnected || watch.Gone())
	if errors.Is(scanErr, errOpenAIUpstreamWaitLimit) && !clientGone {
		// Finish the event already handed to the client (and drop any incomplete
		// buffered lines). A forwarded provider error is now complete and does not
		// need a second timeout event.
		hadOpenEvent := fb.InPartialEvent()
		discardOrClosePartialEvent()
		if hadOpenEvent && !clientDisconnected {
			upstreamErrorDelivered = upstreamErrorDelivered || upstreamErrorPending
		}
	}
	if errors.Is(scanErr, errOpenAIUpstreamWaitLimit) && !clientGone && !terminal.sawDone && !terminal.sawFinishReason {
		nonBillableUpstreamError = true
		if clientDisconnected {
			return resultWithUsage(), openAIStreamSilenceError(scanErr)
		}
		if !upstreamErrorDelivered {
			writeOpenAIStreamSilenceError(c, true)
			if directOutcomeEnabled && c != nil && c.Request != nil && c.Request.Context().Err() == nil {
				directSawFailed = true
				directExpectsTerminal = true
			}
		} else {
			MarkResponseCommitted(c)
		}
		return resultWithUsage(), openAIStreamSilenceError(scanErr)
	}
	if scanErr != nil && !doneDeliveredToClient && !clientGone && !isGinClientContextErrorMatch(c, scanErr) && !errors.Is(scanErr, context.DeadlineExceeded) {
		logger.L().Warn("openai chat_completions raw: stream read error",
			zap.Error(scanErr),
			zap.String("request_id", requestID),
		)
	}
	// A client that left (or whose request was canceled) is not an upstream failure: the
	// upstream is closed and the stream is billed with what it produced. A transport
	// timeout or upstream cancel that did not cancel the request context is an upstream
	// failure and must not be silently treated as a client abort.
	clientAborted := !doneDeliveredToClient && (isGinClientStreamDisconnect(c, clientDisconnected, watch.Gone()) ||
		isGinClientContextErrorMatch(c, scanErr))
	if clientAborted {
		return finishIncomplete(scanErr, true), nil
	}
	scanErr = normalizeNonClientCancelError(scanErr)
	if errors.Is(scanErr, errOpenAISSEPanic) {
		discardOrClosePartialEvent()
		if terminal.Terminated() {
			if !clientDisconnected && !clientClosedAfterDone && clientOutputStarted {
				c.Writer.Flush()
			}
			return resultWithUsage(), nil
		}
		return finishIncomplete(errOpenAISSEPanic, false), errOpenAISSEPanic
	}
	if terminal.IsTruncated(clientOutputStarted) {
		cause := scanErr
		if cause == nil {
			cause = ErrOpenAIUpstreamStreamTruncated
		}
		logger.L().Warn("openai chat_completions raw: upstream stream truncated before terminal chunk",
			zap.Error(cause),
			zap.String("request_id", requestID),
			zap.Int64("account_id", account.ID),
			zap.String("upstream_model", upstreamModel),
			zap.Bool("saw_sse_data", terminal.sawDataLine),
			zap.Bool("client_output_started", clientOutputStarted),
		)
		discardOrClosePartialEvent()
		s.observeOpenAIUpstreamStreamReadError(openAIRequestContext(c), account, cause, clientDisconnected)
		if !clientOutputStarted {
			// Replayable, but the upstream accepted the request and may already have
			// billed it: keep the input estimate so the handler can settle it when no
			// retry succeeds (issue #456). Non-client upstream cancel with zero buffered
			// output leaves StreamEndedWithoutTerminal false inside
			// newOpenAIRawStreamTruncatedFailoverError so it stays unbilled if failover
			// exhausts, while buffered refusal/output remains billable.
			failoverErr := newOpenAIRawStreamTruncatedFailoverError(c, account, requestID, cause, &tally)
			return finishIncomplete(failoverErr, false), failoverErr
		}
		recordOpenAIRawStreamTruncation(c, account, requestID, cause, "http_error")
		return finishIncomplete(cause, false), newOpenAIUpstreamStreamReadError(cause)
	}

	if scanErr == nil && !clientDisconnected && !clientOutputStarted {
		if refusalDetector.IsSilentRefusal() {
			return nil, newOpenAISilentRefusalFailoverError(c, account, requestID)
		}
		if len(pendingLines) > 0 {
			sealingDone := terminal.sawDone && !doneDeliveredToClient && watch.BeginTerminalDelivery(clientDisconnected)
			enableDirectOutcome()
			writeStreamHeaders()
			directHeadersWritten = true
			for _, pending := range pendingLines {
				if werr := writeSingleLine(pending.line); werr != nil {
					clientDisconnected = true
					if sealingDone {
						watch.AbortTerminalDelivery()
					}
					logger.L().Debug("openai chat_completions raw: client disconnected during final flush",
						zap.Error(werr),
						zap.String("request_id", requestID),
					)
					break
				}
				commitDirectOutcome(pending.outcome)
			}
			if !clientDisconnected {
				if sealingDone {
					doneDeliveredToClient = true
				}
				c.Writer.Flush()
				clientOutputStarted = true
			}
		}
	}

	return resultWithUsage(), nil
}

// ensureOpenAIChatStreamUsage 确保 raw Chat Completions 流式请求会让上游返回 usage。
// usage 也会继续向下游透传，支持级联代理和下游计费系统。
//
// 常见形状（根是对象；stream_options 缺失或是对象）原地定位后只写一次、只分配一次，
// 客户端本来就带 include_usage=true 时直接返回原切片；其余形状（stream_options 是数组/标量、
// 根不是对象……）仍交给 sjson，沿用它原有的改写与报错。
func ensureOpenAIChatStreamUsage(body []byte) ([]byte, error) {
	if out, ok := ensureOpenAIChatStreamUsageInPlace(body); ok {
		return out, nil
	}
	updated, err := sjson.SetBytes(body, "stream_options.include_usage", true)
	if err != nil {
		return body, err
	}
	return updated, nil
}

func ensureOpenAIChatStreamUsageInPlace(body []byte) ([]byte, bool) {
	streamOptions := gjson.Get(openAIWSPayloadStringView(body), "stream_options")
	switch {
	case streamOptions.IsObject():
		usage := streamOptions.Get("include_usage")
		if usage.Type == gjson.True {
			return body, true
		}
		patch := newJSONSpanPatcher(body)
		if usage.Exists() {
			patch.replace(usage, "true")
		} else {
			patch.appendMember(streamOptions, `"include_usage":true`)
		}
		return patch.apply()
	case !streamOptions.Exists():
		// 与 sjson 的写法一致：只取第一个 '{' 到最后一个 '}'，首尾空白和 '}' 之后的内容不保留。
		start := 0
		for start < len(body) && body[start] <= ' ' {
			start++
		}
		end := bytes.LastIndexByte(body, '}')
		if start >= len(body) || body[start] != '{' || end <= start {
			return nil, false
		}
		object := body[start : end+1]
		patch := newJSONSpanPatcher(object)
		patch.appendMemberIn(0, len(object), `"stream_options":{"include_usage":true}`)
		return patch.apply()
	}
	return nil, false
}

func isOpenAIChatUsageOnlyStreamChunk(payload string) bool {
	if strings.TrimSpace(payload) == "" {
		return false
	}
	if !jsonMayContainText(payload, "usage") {
		return false
	}
	return isOpenAIChatUsageOnlyStreamRoot(gjson.Parse(payload), payload)
}

func isOpenAIChatUsageOnlyStreamRoot(root gjson.Result, payload string) bool {
	if !jsonMayContainText(payload, "usage") {
		return false
	}
	lookup := func(path string) gjson.Result {
		if root.IsObject() {
			return root.Get(path)
		}
		return gjson.Get(payload, path)
	}
	if !lookup("usage").Exists() {
		return false
	}
	choices := lookup("choices")
	if !choices.Exists() || !choices.IsArray() {
		return false
	}
	empty := true
	choices.ForEach(func(_, _ gjson.Result) bool {
		empty = false
		return false
	})
	return empty
}

func openAIJSONValueHasNonWhitespace(v gjson.Result) bool {
	if !v.Exists() || v.Type == gjson.Null {
		return false
	}
	switch v.Type {
	case gjson.String:
		return strings.TrimSpace(v.Str) != ""
	case gjson.JSON:
		if v.IsArray() {
			hasContent := false
			v.ForEach(func(_, elem gjson.Result) bool {
				if elem.Type == gjson.String {
					if strings.TrimSpace(elem.Str) != "" {
						hasContent = true
						return false
					}
					return true
				}
				if elem.IsObject() {
					if t := elem.Get("text"); t.Exists() {
						if openAIJSONValueHasNonWhitespace(t) {
							hasContent = true
							return false
						}
						return true
					}
					hasContent = true
					return false
				}
				if elem.Type != gjson.Null {
					hasContent = true
					return false
				}
				return true
			})
			return hasContent
		}
		if v.IsObject() {
			hasField := false
			v.ForEach(func(_, _ gjson.Result) bool {
				hasField = true
				return false
			})
			return hasField
		}
		return strings.TrimSpace(v.Raw) != ""
	default:
		return strings.TrimSpace(v.String()) != ""
	}
}

func rawCCDeltaHasOutput(delta gjson.Result) bool {
	if !delta.Exists() || !delta.IsObject() {
		return false
	}
	if openAIJSONValueHasNonWhitespace(delta.Get("content")) ||
		openAIJSONValueHasNonWhitespace(delta.Get("reasoning_content")) ||
		openAIJSONValueHasNonWhitespace(delta.Get("reasoning")) ||
		openAIJSONValueHasNonWhitespace(delta.Get("reasoning_summary")) ||
		openAIJSONValueHasNonWhitespace(delta.Get("reasoning_details")) ||
		openAIJSONValueHasNonWhitespace(delta.Get("thinking")) ||
		openAIJSONValueHasNonWhitespace(delta.Get("refusal")) {
		return true
	}
	if audio := delta.Get("audio"); audio.Exists() && audio.Type != gjson.Null {
		if audio.IsObject() {
			if data := audio.Get("data"); data.Exists() && data.Type == gjson.String && !isOpenAIAudioDeltaSilentOrEmpty(data.Str) {
				return true
			}
			if openAIJSONValueHasNonWhitespace(audio.Get("transcript")) {
				return true
			}
		} else if audio.Type == gjson.String && !isOpenAIAudioDeltaSilentOrEmpty(audio.Str) {
			return true
		}
	}
	if tc := delta.Get("tool_calls"); tc.Exists() && tc.IsArray() {
		hasCall := false
		tc.ForEach(func(_, _ gjson.Result) bool {
			hasCall = true
			return false
		})
		if hasCall {
			return true
		}
	}
	if fc := delta.Get("function_call"); fc.Exists() && fc.Type != gjson.Null {
		if openAIJSONValueHasNonWhitespace(fc) {
			return true
		}
	}
	if chatMessageHasImageOutput(delta) {
		return true
	}
	return false
}

// classifyRawCCStreamRoot classifies one SSE data JSON chunk on the raw Chat
// Completions path so keepalive frames, empty role chunks, whitespace-only
// deltas, silent audio chunks, and usage-only chunks never prematurely lock
// clientOutputStarted or record a fake firstTokenMs.
func classifyRawCCStreamRoot(root gjson.Result, trimmedPayload, eventType string) (startsOutput bool, startsTTFT bool) {
	if trimmedPayload == "" || trimmedPayload == "[DONE]" {
		return false, false
	}
	rootType := ""
	if root.IsObject() {
		rootType = strings.TrimSpace(root.Get("type").String())
	}
	effectiveType := rootType
	if effectiveType == "" {
		effectiveType = strings.TrimSpace(eventType)
	}
	if openAIStreamEventIsPreamble(effectiveType) {
		return false, false
	}
	if effectiveType == "response.failed" || openAIExplicitUpstreamError(root, eventType) {
		payloadBytes := unsafe.Slice(unsafe.StringData(trimmedPayload), len(trimmedPayload))
		return !openAIStreamFailedEventShouldFailover(payloadBytes, extractOpenAISSEErrorMessage(payloadBytes)), false
	}
	if isOpenAIChatUsageOnlyStreamRoot(root, trimmedPayload) {
		return false, false
	}
	if strings.HasPrefix(effectiveType, "response.") {
		frame := parseOpenAISSEDataFrame([]byte(trimmedPayload), effectiveType)
		return openAIStreamFrameStartsClientOutput(frame), openAIStreamFrameStartsVisibleOutput(frame)
	}
	if root.IsObject() {
		if choices := root.Get("choices"); choices.Exists() && choices.IsArray() {
			hasOutput := false
			choices.ForEach(func(_, choice gjson.Result) bool {
				if rawCCDeltaHasOutput(choice.Get("delta")) ||
					rawCCDeltaHasOutput(choice.Get("message")) ||
					openAIJSONValueHasNonWhitespace(choice.Get("text")) {
					hasOutput = true
					return false
				}
				return true
			})
			return hasOutput, hasOutput
		}
		if root.Get("object").String() == "chat.completion.chunk" || root.Get("usage").Exists() {
			return false, false
		}
	}
	return true, true
}

type rawCCLineOutcome struct {
	hasTextDelta    bool
	expectsTerminal bool
	sawCompleted    bool
	sawFailed       bool
}

type rawCCPendingLine struct {
	line    string
	outcome rawCCLineOutcome
}

type rawCCFastFrame struct {
	model                   string
	serviceTier             string
	choiceCount             int
	hasUsageObj             bool
	hasFinishReasonNonNull  bool
	hasFinishReasonError    bool
	hasFinishReasonNonError bool
	hasPolicyRefusal        bool
	hasToolCalls            bool
}

// scanRawCCFastFrame inspects and validates a standard Chat Completions SSE
// chunk JSON object in one zero-allocation pass. Any non-standard envelope
// (type/error/status/response keys, escaped/duplicate keys, or malformed JSON)
// returns handled=false so the caller falls back to full gjson handling.
func scanRawCCFastFrame(trimmedPayload string) (rawCCFastFrame, bool) {
	var out rawCCFastFrame
	n := len(trimmedPayload)
	if n < 2 || trimmedPayload[0] != '{' || trimmedPayload[n-1] != '}' {
		return out, false
	}
	b := unsafe.Slice(unsafe.StringData(trimmedPayload), n)
	var seenModel, seenTier, seenUsage, seenChoices bool
	i := skipJSONWhitespace(b, 1)
	if i < n-1 {
		for {
			if i >= n-1 || b[i] != '"' {
				return out, false
			}
			keyStart := i
			keyEnd, ok := validJSONString(b, i+1)
			if !ok || keyEnd >= n {
				return out, false
			}
			key := trimmedPayload[keyStart+1 : keyEnd-1]
			if strings.IndexByte(key, '\\') >= 0 {
				return out, false
			}
			i = skipJSONWhitespace(b, keyEnd)
			if i >= n-1 || b[i] != ':' {
				return out, false
			}
			valStart := skipJSONWhitespace(b, i+1)
			if valStart >= n-1 {
				return out, false
			}
			var valEnd int
			switch key {
			case "type", "error", "status", "response":
				return out, false
			case "model":
				if seenModel {
					return out, false
				}
				seenModel = true
				valEnd, ok = validJSONValue(b, valStart)
				if !ok || valEnd >= n {
					return out, false
				}
				if b[valStart] == '"' {
					m, plain := jsonPlainString(trimmedPayload[valStart:valEnd])
					if !plain {
						return out, false
					}
					out.model = m
				}
			case "service_tier":
				if seenTier {
					return out, false
				}
				seenTier = true
				valEnd, ok = validJSONValue(b, valStart)
				if !ok || valEnd >= n {
					return out, false
				}
				if b[valStart] == '"' {
					t, plain := jsonPlainString(trimmedPayload[valStart:valEnd])
					if !plain {
						return out, false
					}
					out.serviceTier = t
				}
			case "usage":
				if seenUsage {
					return out, false
				}
				seenUsage = true
				valEnd, ok = validJSONValue(b, valStart)
				if !ok || valEnd >= n {
					return out, false
				}
				if b[valStart] == '{' {
					out.hasUsageObj = true
				}
			case "choices":
				if seenChoices {
					return out, false
				}
				seenChoices = true
				if b[valStart] != '[' {
					return out, false
				}
				valEnd, ok = scanRawCCFastChoices(b, trimmedPayload, valStart, &out)
				if !ok || valEnd >= n {
					return out, false
				}
			default:
				valEnd, ok = validJSONValue(b, valStart)
				if !ok || valEnd >= n {
					return out, false
				}
			}
			i = skipJSONWhitespace(b, valEnd)
			if i == n-1 {
				break
			}
			if i >= n-1 || b[i] != ',' {
				return out, false
			}
			i = skipJSONWhitespace(b, i+1)
		}
	}
	return out, true
}

func scanRawCCFastChoices(b []byte, s string, arrStart int, out *rawCCFastFrame) (int, bool) {
	n := len(b)
	i := skipJSONWhitespace(b, arrStart+1)
	if i >= n {
		return i, false
	}
	if b[i] == ']' {
		return i + 1, true
	}
	for {
		if i >= n || b[i] != '{' {
			return i, false
		}
		out.choiceCount++
		var seenFR, seenDelta, seenMsg bool
		j := skipJSONWhitespace(b, i+1)
		if j >= n {
			return j, false
		}
		if b[j] == '}' {
			j++
		} else {
			for {
				if j >= n || b[j] != '"' {
					return j, false
				}
				kStart := j
				kEnd, ok := validJSONString(b, j+1)
				if !ok || kEnd >= n {
					return j, false
				}
				ckey := s[kStart+1 : kEnd-1]
				if strings.IndexByte(ckey, '\\') >= 0 {
					return j, false
				}
				j = skipJSONWhitespace(b, kEnd)
				if j >= n || b[j] != ':' {
					return j, false
				}
				vStart := skipJSONWhitespace(b, j+1)
				if vStart >= n {
					return j, false
				}
				var vEnd int
				switch ckey {
				case "finish_reason":
					if seenFR {
						return j, false
					}
					seenFR = true
					vEnd, ok = validJSONValue(b, vStart)
					if !ok || vEnd >= n {
						return j, false
					}
					if b[vStart] == '"' {
						fr, plain := jsonPlainString(s[vStart:vEnd])
						if !plain {
							return j, false
						}
						if strings.TrimSpace(fr) != "" {
							out.hasFinishReasonNonNull = true
						}
						if fr == "error" {
							out.hasFinishReasonError = true
						} else if fr != "" {
							out.hasFinishReasonNonError = true
						}
						if isOpenAIPolicyRefusalFinishReason(fr) {
							out.hasPolicyRefusal = true
						}
					} else if b[vStart] != 'n' {
						// Non-string, non-null finish_reason falls back to gjson.
						return j, false
					}
				case "delta", "message":
					if ckey == "delta" {
						if seenDelta {
							return j, false
						}
						seenDelta = true
					} else {
						if seenMsg {
							return j, false
						}
						seenMsg = true
					}
					vEnd, ok = validJSONValue(b, vStart)
					if !ok || vEnd >= n {
						return j, false
					}
					if !out.hasToolCalls && strings.Contains(s[vStart:vEnd], "tool_calls") {
						out.hasToolCalls = true
					}
				default:
					vEnd, ok = validJSONValue(b, vStart)
					if !ok || vEnd >= n {
						return j, false
					}
				}
				j = skipJSONWhitespace(b, vEnd)
				if j >= n {
					return j, false
				}
				if b[j] == '}' {
					j++
					break
				}
				if b[j] != ',' {
					return j, false
				}
				j = skipJSONWhitespace(b, j+1)
			}
		}
		i = skipJSONWhitespace(b, j)
		if i >= n {
			return i, false
		}
		if b[i] == ']' {
			return i + 1, true
		}
		if b[i] != ',' {
			return i, false
		}
		i = skipJSONWhitespace(b, i+1)
	}
}

// observeRawCCDirectOutcome mirrors requestcapture.OutcomeObserver's SSE JSON
// rules so streamRawChatCompletions can bypass per-byte OutcomeObserver parsing
// without changing terminal or text-delta telemetry.
func observeRawCCDirectOutcome(root gjson.Result, trimmedPayload, rootType string, validJSON bool) rawCCLineOutcome {
	if trimmedPayload == "[DONE]" {
		return rawCCLineOutcome{
			expectsTerminal: true,
			sawCompleted:    true,
		}
	}
	if !validJSON || !root.IsObject() {
		return rawCCLineOutcome{}
	}
	var out rawCCLineOutcome
	switch rootType {
	case "response.output_text.delta":
		out.expectsTerminal = true
		if d := root.Get("delta"); d.Type == gjson.String && d.Str != "" {
			out.hasTextDelta = true
		}
	case "response.completed", "response.done", "message_stop":
		out.expectsTerminal = true
		out.sawCompleted = true
	case "response.failed", "response.incomplete", "response.cancelled", "response.canceled", "error":
		out.expectsTerminal = true
		out.sawFailed = true
	case "message_start", "message_delta":
		out.expectsTerminal = true
	default:
		if strings.HasPrefix(rootType, "response.") {
			out.expectsTerminal = true
		}
	}
	if jsonMayContainText(trimmedPayload, "status") || jsonMayContainText(trimmedPayload, "error") {
		if openAIStreamFrameStatusOrErrorFailed(root) {
			out.sawFailed = true
		} else if !out.sawCompleted && jsonMayContainText(trimmedPayload, "status") {
			if (root.Get("status").Type == gjson.String && root.Get("status").Str == "completed") ||
				(root.Get("response.status").Type == gjson.String && root.Get("response.status").Str == "completed") {
				out.sawCompleted = true
			}
		}
	}
	if out.sawFailed {
		out.hasTextDelta = false
	}
	return out
}

// extractCCStreamUsageFromRoot 从单个 CC 流式 chunk（已解析）中提取 usage 字段。
// CC 协议中 usage 仅出现在末尾 chunk（且仅当 include_usage 生效时），
// 但上游可能在多个 chunk 中重复——总是用最新值。
func extractCCStreamUsageFromRoot(root gjson.Result, headers http.Header) *OpenAIUsage {
	if !jsonMayContainText(root.Raw, "usage") {
		return nil
	}
	fiveMinute, oneHour, bucketsOK := ParseMSHCacheWriteBuckets(headers)
	return extractCCStreamUsageFromRootWithBuckets(root, fiveMinute, oneHour, bucketsOK)
}

func extractCCStreamUsageFromRootWithBuckets(root gjson.Result, fiveMinute, oneHour int, bucketsOK bool) *OpenAIUsage {
	if !jsonMayContainText(root.Raw, "usage") {
		return nil
	}
	usageResult := root.Get("usage")
	if !usageResult.Exists() || !usageResult.IsObject() {
		return nil
	}
	u, ok := openAIUsageFromChatGJSON(usageResult)
	if !ok {
		return nil
	}
	if bucketsOK && !usageResult.Get("cache_creation").IsObject() {
		u.CacheCreation5mTokens = fiveMinute
		u.CacheCreation1hTokens = oneHour
	}
	return &u
}

// compatChatTally wraps the shared zero-allocation apicompat.ChatCompletionsOutputMeter
// to tally visible text, refusal, reasoning, and tool calls in O(1) memory without
// retaining streamed content or running per-chunk gjson rescans.
type compatChatTally struct {
	meter apicompat.ChatCompletionsOutputMeter
}

// AddPayload reads one raw stream chunk (the JSON after "data:") and returns
// the number of billable output bytes accumulated from that payload.
func (t *compatChatTally) AddPayload(payload string) int {
	if t == nil || payload == "" {
		return 0
	}
	return t.meter.ObservePayloadBytes(unsafe.Slice(unsafe.StringData(payload), len(payload)))
}

// AddRoot tallies visible/reasoning/tool output from the raw payload in a single
// zero-allocation pass (root is kept for caller signature compatibility).
func (t *compatChatTally) AddRoot(_ gjson.Result, payload string) int {
	return t.AddPayload(payload)
}

// AddChunk reads one parsed stream chunk.
func (t *compatChatTally) AddChunk(chunk *apicompat.ChatCompletionsChunk) {
	if t == nil {
		return
	}
	t.meter.ObserveChunk(chunk)
}

// EstimateTokens estimates the output tokens of everything tallied; 0 when nothing was
// produced.
func (t *compatChatTally) EstimateTokens() int {
	if t == nil {
		return 0
	}
	return t.meter.Tokens()
}

// bufferRawChatCompletions 透传上游 CC 非流式 JSON 响应。
func (s *OpenAIGatewayService) bufferRawChatCompletions(
	c *gin.Context,
	resp *http.Response,
	account *Account,
	originalModel string,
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
	respBody, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, openAITooLargeError)
	if err != nil {
		if errors.Is(err, errOpenAIUpstreamWaitLimit) && !watch.Gone() {
			writeOpenAIStreamSilenceError(c, false)
			return openAIStreamSilenceResult(resp, s.openAIStreamSilenceUsage(respBody), originalModel, billingModel, upstreamModel, false, startTime), openAIStreamSilenceError(err)
		}
		if watch.Gone() && !errors.Is(err, ErrUpstreamResponseBodyTooLarge) {
			base := &OpenAIForwardResult{
				RequestID:                     requestID,
				UpstreamHeaders:               resp.Header,
				Model:                         originalModel,
				BillingModel:                  billingModel,
				UpstreamModel:                 upstreamModel,
				UpstreamResponseModel:         observedUpstreamResponseModel(c),
				UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
				UpstreamResponseServiceTier:   observedUpstreamResponseServiceTier(c),
				ReasoningEffort:               reasoningEffort,
				ServiceTier:                   resolvedOpenAIUpstreamServiceTier(c, serviceTier),
				Stream:                        false,
				Duration:                      time.Since(startTime),
				ImageCountUnmeasured:          true,
			}
			if result := compatBufferedGoneResult(c, account, "raw_chat_buffered", base, OpenAIUsage{}, nil, err); result != nil {
				return result, nil
			}
		}
		if !errors.Is(err, ErrUpstreamResponseBodyTooLarge) && !watch.Gone() {
			writeChatCompletionsError(c, http.StatusBadGateway, "api_error", "Failed to read upstream response")
		}
		return nil, fmt.Errorf("read upstream body: %w", err)
	}
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	observer.ObserveOpenAI(respBody, strings.TrimSpace(gjson.GetBytes(respBody, "type").String()))
	MarkOpenAIUpstreamSafetyEvent(c, resp.StatusCode, respBody, requestID)
	if account != nil && account.IsGrok() {
		trimmedBody := bytes.TrimSpace(respBody)
		if len(trimmedBody) > 0 && trimmedBody[0] != '{' && trimmedBody[0] != '[' {
			if _, payload, ok := extractOpenAISSETerminalEvent(string(respBody)); ok {
				if refusalErr := s.writeGrokModerationRefusalProtocolError(resp, c, account, payload); refusalErr != nil {
					return nil, refusalErr
				}
			}
		}
		if refusalErr := s.writeGrokModerationRefusalProtocolError(resp, c, account, respBody); refusalErr != nil {
			return nil, refusalErr
		}
	}

	// Enrich only the internal parsing copy; keep client rewrites in their original order.
	var usage OpenAIUsage
	if parsedUsage, ok := extractOpenAIChatUsageFromJSONBytes(InjectChatCompletionCacheCreation(respBody, resp.Header)); ok {
		usage = parsedUsage
	}
	responseModel := gjson.GetBytes(respBody, "model").String()
	if requiresBillableGrokChatUsage(account, billingModel, upstreamModel, responseModel) && !hasBillableGrokChatUsage(usage) {
		upstreamRequestID := firstNonEmpty(requestID, resp.Header.Get("xai-request-id"))
		return nil, newGrokMissingUsageFailoverError(c, account, upstreamRequestID)
	}
	respBody = applyOllamaCloudRawChatCompletionsResponse(account, respBody)
	respBody = InjectChatCompletionCacheCreation(respBody, resp.Header)
	respBody = sanitizeChatCompletionUsageJSON(respBody)

	nonBillable := openAIBufferedUpstreamError(gjson.ParseBytes(respBody), "") || resp.StatusCode >= http.StatusBadRequest
	policyRefusal := !nonBillable && openAIChatBodyHasPolicyRefusal(respBody)
	if policyRefusal {
		usage.Refusal = true
	}
	if !nonBillable {
		deliveredOut := 0
		if usage.OutputTokens == 0 && usage.ImageOutputTokens == 0 {
			deliveredOut = estimateOpenAIChatNonStreamOutputTokens(respBody)
		}
		fillCompatDeliveredOutputAndZeroInput(c, &usage, deliveredOut, account, upstreamModel, originalModel)
	}
	executedSearchCalls := 0
	if !nonBillable && account != nil && account.Platform == PlatformDeepseek {
		searchPrepared := c != nil && c.GetBool(deepSeekRawChatSearchPreparedKey)
		if searchPrepared || s.deepSeekResponseCompatEnabled() {
			if group, enabled := deepSeekSearchGroupEnabled(c, account); enabled {
				executed, calls, ok := s.applyDeepSeekSearchResults(c, account, group, respBody)
				if ok {
					respBody = executed
				}
				executedSearchCalls += calls
			}
		}
	}
	result := &OpenAIForwardResult{
		RequestID:                     requestID,
		UpstreamHeaders:               resp.Header,
		Usage:                         usage,
		SearchCount:                   executedSearchCalls,
		FixedToolBilling:              executedSearchCalls > 0,
		NonBillableUpstreamError:      nonBillable,
		PolicyRefusalBilled:           policyRefusal || usage.Refusal,
		Model:                         originalModel,
		BillingModel:                  billingModel,
		UpstreamModel:                 upstreamModel,
		UpstreamResponseModel:         observedUpstreamResponseModel(c),
		UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
		UpstreamResponseServiceTier:   observedUpstreamResponseServiceTier(c),
		ReasoningEffort:               reasoningEffort,
		ServiceTier:                   resolvedOpenAIUpstreamServiceTier(c, serviceTier),
		Stream:                        false,
		Duration:                      time.Since(startTime),
		ImageCountUnmeasured:          true,
	}
	if result.NonBillableUpstreamError {
		message := extractOpenAISSEErrorMessage(respBody)
		status, errType, _, clientMessage := WrapUpstreamErrorForClient(openAIStreamFailureStatus(respBody, message), respBody)
		writeChatCompletionsError(c, status, errType, clientMessage)
		MarkResponseCommitted(c)
		return result, fmt.Errorf("upstream response failed: %s", sanitizeUpstreamErrorMessage(message))
	}
	if s.responseHeaderFilter != nil {
		responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		c.Writer.Header().Set("Content-Type", ct)
	} else {
		c.Writer.Header().Set("Content-Type", "application/json")
	}
	c.Writer.WriteHeader(http.StatusOK)
	_, _ = c.Writer.Write(respBody)
	return result, nil
}

// buildOpenAIChatCompletionsURL 拼接上游 Chat Completions 端点 URL。
//
//   - base 已是 /chat/completions：原样返回
//   - base 以 /v1 结尾：追加 /chat/completions
//   - base 以其他版本段结尾（如 /v4）：追加 /chat/completions
//   - 其他情况：追加 /v1/chat/completions
//
// 与 buildOpenAIResponsesURL 是姐妹函数。
func buildOpenAIChatCompletionsURL(base string) string {
	return buildOpenAIEndpointURL(base, "/v1/chat/completions")
}
