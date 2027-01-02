package service

// Anthropic APIKey 直通（passthrough）转发路径及其流式/非流式响应与 usage 解析。

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/streamengine"
	"github.com/Wei-Shaw/sub2api/internal/util/clientprivacy"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"github.com/gin-gonic/gin"
)

type anthropicPassthroughForwardInput struct {
	Body          []byte
	Parsed        *ParsedRequest
	RequestModel  string
	OriginalModel string
	RequestStream bool
	StartTime     time.Time
}

// Error diagnostics must not grow to the normal model-content response limit.
// Only terminal error events use this cap; ordinary output keeps its own limit.
const anthropicPassthroughMaxErrorEventBytes = 1 << 20

// Single-event SSE buffer cap for passthrough paths: events within this limit
// are buffered until the blank-line boundary and flushed in one Write call,
// preventing half-written or upstream-corrupted frames from leaking to clients
// when an upstream stream fails mid-event. Larger single events spill directly
// to the client while tracking inPartialEvent so error boundaries stay intact.
const anthropicSSEEventBufferCap = 64 * 1024

const anthropicSSEInterruptedErrorPayload = `{"type":"error","error":{"type":"upstream_error","message":"Upstream stream interrupted"}}`

// isCompleteAnthropicSSEDataPayload reports whether a data: line carries a
// syntactically complete payload (either "[DONE]" or valid JSON). Truncated
// lines such as `{"type":"content_block_delta","index":1,"de` return false so
// they remain buffered until the blank-line boundary and are dropped if the
// upstream disconnects mid-frame.
func isCompleteAnthropicSSEDataPayload(data string) bool {
	trimmed := strings.TrimSpace(data)
	if trimmed == "[DONE]" {
		return true
	}
	if len(trimmed) < 2 {
		return false
	}
	last := trimmed[len(trimmed)-1]
	if last != '}' && last != ']' {
		return false
	}
	return gjson.Valid(trimmed)
}

// detectGluedAnthropicSSEErrorHeader detects an upstream-corrupted SSE data
// line where a truncated JSON payload had an "event: error" header appended
// directly onto the same line without a newline separator, e.g.:
//
//	data: {"type":"content_block_delta","index":1,"deevent: error
//
// Valid JSON payloads always pass gjson.Valid, so legitimate model output
// containing "event: error" inside a JSON string is never matched.
func detectGluedAnthropicSSEErrorHeader(data string) (string, bool) {
	trimmed := strings.TrimSpace(data)
	if trimmed == "" || trimmed == "[DONE]" {
		return "", false
	}
	if !strings.HasSuffix(trimmed, "error") {
		return "", false
	}
	idx := strings.LastIndex(trimmed, "event:")
	if idx < 0 {
		return "", false
	}
	if strings.TrimSpace(trimmed[idx+len("event:"):]) != "error" {
		return "", false
	}
	if gjson.Valid(trimmed) {
		return "", false
	}
	return "event: error", true
}

func (s *GatewayService) forwardAnthropicAPIKeyPassthroughWithInput(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	input anthropicPassthroughForwardInput,
) (*ForwardResult, error) {
	token, tokenType, err := s.GetAccessToken(ctx, account)
	if err != nil {
		return nil, err
	}
	if tokenType != "apikey" {
		return nil, fmt.Errorf("anthropic api key passthrough requires apikey token, got: %s", tokenType)
	}

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}

	logger.LegacyPrintf("service.gateway", "[Anthropic 自动透传] 命中 API Key 透传分支: account=%d name=%s model=%s stream=%v",
		account.ID, account.Name, input.RequestModel, input.RequestStream)

	if c != nil {
		c.Set("anthropic_passthrough", true)
	}
	// Inline remote media URLs when an Anthropic-platform relay forwards a Kimi model.
	if inlinedBody, inlined, inlineErr := inlineKimiMediaURLsForRequest(ctx, c, account, input.RequestModel, input.Body, kimiMediaEndpointMessages, s.cfg); inlineErr != nil {
		writeKimiMediaValidationError(c, kimiMediaEndpointMessages, inlineErr)
		return nil, inlineErr
	} else if inlined {
		input.Body = inlinedBody
	}
	// Strict passthrough: do not strip empty text blocks or web-search history blocks;
	// forward the client body verbatim (except explicit model mapping applied by caller).
	if input.Parsed != nil && !bytes.Equal(input.Body, input.Parsed.Body.Bytes()) {
		if err := input.Parsed.ReplaceBody(input.Body); err != nil {
			return nil, err
		}
	}

	var resp *http.Response
	retryStart := time.Now()
	sentBody := input.Body
	// 上游调用随客户端结束：客户端一走就关上游，不留排空窗口。
	upstream := newAnthropicUpstreamCall(ctx, c, input.RequestStream)
	defer upstream.close()
	for attempt := 1; attempt <= maxRetryAttempts; attempt++ {
		upstreamReq, wireBody, err := s.buildUpstreamRequestAnthropicAPIKeyPassthrough(upstream.attempt(), c, account, input.Body, token)
		if err != nil {
			return nil, err
		}
		sentBody = wireBody
		if input.Parsed != nil && !bytes.Equal(wireBody, input.Body) {
			// build 阶段可能应用密钥级缓存 TTL 或整流器改写，发送前同步到 ParsedRequest 当前视图。
			if err := input.Parsed.ReplaceBody(wireBody); err != nil {
				return nil, err
			}
			input.Body = input.Parsed.Body.Bytes()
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
			// 客户端已走：不 failover、不记账号故障。请求已完整发出的，输入按估算计费。
			if upstream.departedClient(err) {
				var gone *ForwardResult
				if upstream.dispatched() {
					gone = anthropicClientGoneResult(account, sentBody, input.OriginalModel, input.RequestModel, input.RequestStream, input.StartTime, nil)
				}
				return gone, newAnthropicClientGoneError(anthropicGoneRequest, err)
			}
			if upstream.drainEnded() {
				return nil, err
			}
			// A transport failure has no upstream HTTP status. Return a typed
			// failover error so the request handler can try the next account in
			// the same group instead of committing an immediate 502 here.
			return nil, s.handleAnthropicUpstreamTransportError(
				ctx,
				c,
				account,
				safeUpstreamURL(upstreamReq.URL.String()),
				true,
				err,
			)
		}

		// 透传分支禁止 400 请求体降级重试（该重试会改写请求体）
		if resp.StatusCode >= 400 && resp.StatusCode != 400 && s.shouldRetryUpstreamErrorForResponse(account, resp) {
			if resp.StatusCode == http.StatusNotFound {
				respBody, _ := s.readUpstreamErrorBody(resp)
				_ = resp.Body.Close()
				resp.Body = io.NopCloser(bytes.NewReader(respBody))
				if isUpstreamRouteNotFound(resp.StatusCode, respBody) {
					break
				}
			}
			if attempt < maxRetryAttempts {
				elapsed := time.Since(retryStart)
				if elapsed >= maxRetryElapsed {
					break
				}

				delay := retryBackoffDelay(attempt)
				remaining := maxRetryElapsed - elapsed
				if delay > remaining {
					delay = remaining
				}
				if delay <= 0 {
					break
				}

				respBody, _ := s.readUpstreamErrorBody(resp)
				_ = resp.Body.Close()
				appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
					ProxyID:            opsUpstreamProxyID(account),
					ProxyName:          opsUpstreamProxyName(account),
					Platform:           account.Platform,
					AccountID:          account.ID,
					AccountName:        account.Name,
					UpstreamStatusCode: resp.StatusCode,
					UpstreamRequestID:  resp.Header.Get("x-request-id"),
					UpstreamURL:        safeUpstreamURL(upstreamReq.URL.String()),
					Passthrough:        true,
					Kind:               "retry",
					Message:            extractUpstreamErrorMessage(respBody),
					Detail: func() string {
						if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
							return truncateString(string(respBody), s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes)
						}
						return ""
					}(),
				})
				logger.LegacyPrintf("service.gateway", "Anthropic passthrough account %d: upstream error %d, retry %d/%d after %v (elapsed=%v/%v)",
					account.ID, resp.StatusCode, attempt, maxRetryAttempts, delay, elapsed, maxRetryElapsed)
				if err := sleepWithContext(ctx, delay); err != nil {
					return nil, err
				}
				continue
			}
			break
		}

		break
	}
	if resp == nil || resp.Body == nil {
		return nil, errors.New("upstream request failed: empty response")
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		respBody, _ := s.readUpstreamErrorBody(resp)
		_ = resp.Body.Close()
		resp.Body = io.NopCloser(bytes.NewReader(respBody))

		if s.shouldRetryUpstreamErrorForResponse(account, resp) {
			if hit, _, _ := DetectClaudeSafeguardError(resp.StatusCode, respBody); !hit && s.shouldFailoverUpstreamResponse(resp.StatusCode, resp.Header, respBody) {
				logger.LegacyPrintf("service.gateway", "[Anthropic Passthrough] Upstream error (retry exhausted, failover): Account=%d(%s) Status=%d RequestID=%s Body=%s",
					account.ID, account.Name, resp.StatusCode, resp.Header.Get("x-request-id"), truncateString(string(respBody), 1000))

				s.handleRetryExhaustedSideEffects(ctx, resp, account)
				appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
					ProxyID:            opsUpstreamProxyID(account),
					ProxyName:          opsUpstreamProxyName(account),
					Platform:           account.Platform,
					AccountID:          account.ID,
					AccountName:        account.Name,
					UpstreamStatusCode: resp.StatusCode,
					UpstreamRequestID:  resp.Header.Get("x-request-id"),
					Passthrough:        true,
					Kind:               "retry_exhausted_failover",
					Message:            extractUpstreamErrorMessage(respBody),
					Detail: func() string {
						if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
							return truncateString(string(respBody), s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes)
						}
						return ""
					}(),
				})
				failoverErr := &UpstreamFailoverError{
					StatusCode:             resp.StatusCode,
					ResponseBody:           respBody,
					ResponseHeaders:        resp.Header.Clone(),
					RetryableOnSameAccount: PoolModeSameAccountRetry(account, resp.StatusCode, resp.Header, respBody),
					AnthropicPassthrough:   true,
				}
				if isUpstreamCorruptedGzipRequestBody400(resp.StatusCode, respBody) {
					failoverErr.ClientStatusCode = http.StatusBadGateway
					failoverErr.ClientMessage = UpstreamCorruptedGzipClientMessage
				}
				return nil, failoverErr
			}
			return s.handleRetryExhaustedError(ctx, resp, c, account)
		}

		if hit, _, _ := DetectClaudeSafeguardError(resp.StatusCode, respBody); !hit && s.shouldFailoverUpstreamResponse(resp.StatusCode, resp.Header, respBody) {
			logger.LegacyPrintf("service.gateway", "[Anthropic Passthrough] Upstream error (failover): Account=%d(%s) Status=%d RequestID=%s Body=%s",
				account.ID, account.Name, resp.StatusCode, resp.Header.Get("x-request-id"), truncateString(string(respBody), 1000))

			s.handleFailoverSideEffects(ctx, resp, account, input.RequestModel)
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
				ProxyID:            opsUpstreamProxyID(account),
				ProxyName:          opsUpstreamProxyName(account),
				Platform:           account.Platform,
				AccountID:          account.ID,
				AccountName:        account.Name,
				UpstreamStatusCode: resp.StatusCode,
				UpstreamRequestID:  resp.Header.Get("x-request-id"),
				Passthrough:        true,
				Kind:               "failover",
				Message:            extractUpstreamErrorMessage(respBody),
				Detail: func() string {
					if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
						return truncateString(string(respBody), s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes)
					}
					return ""
				}(),
			})
			failoverErr := &UpstreamFailoverError{
				StatusCode:             resp.StatusCode,
				ResponseBody:           respBody,
				ResponseHeaders:        resp.Header.Clone(),
				RetryableOnSameAccount: PoolModeSameAccountRetry(account, resp.StatusCode, resp.Header, respBody),
				AnthropicPassthrough:   true,
			}
			if isUpstreamCorruptedGzipRequestBody400(resp.StatusCode, respBody) {
				failoverErr.ClientStatusCode = http.StatusBadGateway
				failoverErr.ClientMessage = UpstreamCorruptedGzipClientMessage
			}
			return nil, failoverErr
		}
		return s.handleErrorResponse(ctx, resp, c, account, input.RequestModel)
	}

	var usage *ClaudeUsage
	var firstTokenMs *int
	var clientDisconnect bool
	var incompleteStream bool
	var nonBillableUpstreamError bool
	if input.RequestStream {
		// 上游已经确认 200 + SSE，现在才允许向下游写心跳（之前保持静默，
		// 保证上游 4xx/5xx 能按真实状态码返回）。
		ArmOpenAIStreamSSEKeepalive(c)
		modelMaxOutputTokens := resolveModelMaxOutputTokens(s.billingService, account, input.RequestModel, input.OriginalModel)
		incompleteOutputCap := resolveIncompleteOutputTokenCap(extractRequestedMaxOutputTokensForProtocol(sentBody, incompleteProtocolAnthropic), modelMaxOutputTokens)
		var estimatedInputTokens int
		var hasEstimatedInputTokens bool
		var popRelease func()
		ctx, popRelease = PushServiceRequestBodyRelease(ctx, c, func(_ *Account) {
			if !IsStreamInputUsageObserved(ctx, c) && len(sentBody) > 0 {
				estimatedInputTokens = estimateRequestInputTokensForProtocol(sentBody, incompleteProtocolAnthropic, input.RequestModel, input.OriginalModel)
				hasEstimatedInputTokens = true
			}
			sentBody = nil
			input.Body = nil
			input.Parsed.ReleaseBody()
		})
		streamResult, err := s.handleStreamingResponseAnthropicAPIKeyPassthrough(ctx, resp, c, account, input.StartTime, input.RequestModel, input.OriginalModel)
		popRelease()
		if err != nil {
			// 流中断时保留已观测到的 usage 与错误一起返回，避免上游已计量的请求
			// 完全漏记漏计费（issue #5148）。上游没有 usage 上报的部分按已产出内容
			// 和请求体估算，并按模型与请求 max_tokens 上限钳制防止上游异常狂吐天价计费。
			if !hasEstimatedInputTokens && len(sentBody) > 0 &&
				streamResult != nil && streamResult.usage != nil && streamResult.incompleteStream &&
				!anthropicEstimateSkippedForError(err) &&
				(streamResult.clientDisconnect || streamResult.progress.producedTokens() > 0) &&
				streamResult.usage.InputTokens == 0 && streamResult.usage.CacheReadInputTokens == 0 && streamResult.usage.CacheCreationInputTokens == 0 {
				estimatedInputTokens = estimateRequestInputTokensForProtocol(sentBody, incompleteProtocolAnthropic, input.RequestModel, input.OriginalModel)
				hasEstimatedInputTokens = true
			}
			applyIncompleteAnthropicStreamUsageWithCap(account, streamResult, sentBody, estimatedInputTokens, hasEstimatedInputTokens, incompleteOutputCap, input.OriginalModel, resp.Header.Get("x-request-id"), err)
			if partial := partialStreamUsageResultForAccount(c, resp, account, streamResult, input.OriginalModel, input.RequestModel, input.StartTime, err); partial != nil {
				return partial, err
			}
			return nil, err
		}
		usage = streamResult.usage
		firstTokenMs = streamResult.firstTokenMs
		clientDisconnect = streamResult.clientDisconnect
		incompleteStream = streamResult.incompleteStream
		nonBillableUpstreamError = streamResult.nonBillableUpstreamError
		if !nonBillableUpstreamError && usage != nil {
			deliveredOut := 0
			if streamResult.progress != nil {
				deliveredOut = streamResult.progress.producedTokens()
			}
			fillDeliveredAnthropicOutputAndZeroInputUsage(
				usage,
				deliveredOut,
				sentBody,
				estimatedInputTokens,
				hasEstimatedInputTokens,
				incompleteOutputCap,
				input.RequestModel,
				input.OriginalModel,
			)
		}
	} else {
		nonStreamResult, err := s.handleNonStreamingResponseAnthropicAPIKeyPassthrough(ctx, resp, c, account, input.RequestModel)
		if err != nil {
			// 上游已受理，客户端在最终 JSON 读完前离开：没有 usage 可读，输入按估算计费。
			if upstream.departedClient(err) {
				return anthropicClientGoneResult(account, sentBody, input.OriginalModel, input.RequestModel, false, input.StartTime, resp), newAnthropicClientGoneError(anthropicGoneRequest, err)
			}
			if upstream.drainEnded() {
				return nil, err
			}
			return nil, normalizeAnthropicNonStreamingReadError(c, resp, err)
		}
		usage = nonStreamResult.ClaudeUsage
		nonBillableUpstreamError = nonStreamResult.nonBillableUpstreamError
		if !nonBillableUpstreamError && usage != nil {
			modelMaxOutputTokens := resolveModelMaxOutputTokens(s.billingService, account, input.RequestModel, input.OriginalModel)
			outputCap := resolveIncompleteOutputTokenCap(extractRequestedMaxOutputTokensForProtocol(sentBody, incompleteProtocolAnthropic), modelMaxOutputTokens)
			fillDeliveredAnthropicOutputAndZeroInputUsage(
				usage,
				0,
				sentBody,
				0,
				false,
				outputCap,
				input.RequestModel,
				input.OriginalModel,
			)
		}
	}
	if usage == nil {
		usage = &ClaudeUsage{}
	}
	if input.RequestStream && !clientDisconnect {
		s.rateLimitService.observeModelTransientSuccess(ctx, c, account, input.RequestModel)
	}

	return &ForwardResult{
		RequestID:                     resp.Header.Get("x-request-id"),
		ResponseMsgID:                 observedUpstreamResponseMessageID(c),
		UpstreamHeaders:               resp.Header,
		Usage:                         *usage,
		Model:                         input.OriginalModel,
		UpstreamModel:                 input.RequestModel,
		UpstreamResponseModel:         observedUpstreamResponseModel(c),
		UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
		UpstreamResponseServiceTier:   observedUpstreamResponseServiceTier(c),
		Stream:                        input.RequestStream,
		Duration:                      time.Since(input.StartTime),
		FirstTokenMs:                  firstTokenMs,
		ClientDisconnect:              clientDisconnect,
		IncompleteStream:              incompleteStream,
		NonBillableUpstreamError:      nonBillableUpstreamError,
		SearchCount:                   anthropicNativeSearchCount(account, usage.WebSearchRequests),
	}, nil
}

func (s *GatewayService) buildUpstreamRequestAnthropicAPIKeyPassthrough(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	token string,
) (*http.Request, []byte, error) {
	// 密钥级 cache TTL 覆盖（见 anthropic_cache_ttl_override.go）：正常 Forward 路径在
	// 透传分支之前就 return 了，这里必须自己补上，否则密钥上设的「强制 1h/5m」对
	// passthrough 账号完全无效。inherit 时 resolve 返回 apply=false，一字不改。
	updatedBody, applyTTL := s.applyAnthropicCacheTTLForRequest(ctx, c, account, body)
	if applyTTL {
		body = updatedBody
	}
	// Claude 5.x thinking 改写受「请求整流器」开关控制，默认关闭即原样透传。
	if s.settingService.IsAnthropicThinkingRewriteEnabled(ctx) {
		body = s.settingService.RewriteAnthropicThinkingForModel(ctx, body, gjson.GetBytes(body, "model").String())
	}
	targetURL := claudeAPIURL
	baseURL := account.GetBaseURL()
	if baseURL != "" {
		validatedURL, err := s.validateUpstreamBaseURL(baseURL)
		if err != nil {
			return nil, nil, err
		}
		targetURL = buildAnthropicMessagesURLWithBeta(validatedURL)
	}

	// Strict passthrough: do not strip beta-gated fields (context_management,
	// thinking.block_binding, fallbacks, fallback_credit_token, messages[].output_config),
	// deferred tool cache_control, or normalize cache_control TTL order. Forward the
	// client's body and anthropic-beta header verbatim so upstream validates them directly.

	// Outbound max_tokens cap protection (zero-mutation fast path when absent or <= cap).
	body = applyOutboundMaxOutputTokensCap(ctx, c, s.settingService, s.billingService, account, body, incompleteProtocolAnthropic)

	// Ollama Cloud DeepSeek 出站 max_tokens clamp：判定与上方 targetURL 的
	// base 取值同源（GetBaseURL），详见 helper 注释。
	body = clampOllamaCloudAnthropicMessagesMaxTokens(account, account.GetBaseURL(), body)

	req, err := http.NewRequestWithContext(WithHTTPUpstreamRequestGzipDisabled(ctx), http.MethodPost, targetURL, bytes.NewReader(body))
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

	// 覆盖入站鉴权残留，并注入上游认证
	req.Header.Del("authorization")
	req.Header.Del("x-api-key")
	req.Header.Del("x-goog-api-key")
	req.Header.Del("cookie")
	// Ollama Cloud Anthropic 兼容端点按实际 base_url 强制 Bearer（同上方
	// targetURL 的 base 取值），其余保持 extra/default 行为。
	setAnthropicAPIKeyAuthHeader(req.Header, account, token, account.GetBaseURL())

	if getHeaderRaw(req.Header, "content-type") == "" {
		setHeaderRaw(req.Header, "content-type", "application/json")
	}
	if getHeaderRaw(req.Header, "anthropic-version") == "" {
		setHeaderRaw(req.Header, "anthropic-version", "2023-06-01")
	}

	// 仅当网关自己因密钥级覆盖把 TTL 改写为 1h 时才补 extended-cache-ttl beta；
	// 其余情况完全原样转发客户端 anthropic-beta 头，不做隐式注入。
	if applyTTL {
		applyExtendedCacheTTLBetaHeader(req.Header, body)
	}

	if c != nil && c.Request != nil {
		copyAnthropicSigSelfHeader(req.Header, c.Request.Header)
		copyEndUserIDHeader(req.Header, c.Request.Header)
	}
	applyAnthropicSub2APIOutboundSessionHeaders(c, nil, account, body, req.Header)

	// 账号级请求头覆写（最终生效，覆盖上面所有来源的同名头）
	account.ApplyHeaderOverrides(req.Context(), req.Header)

	return req, body, nil
}

func (s *GatewayService) handleStreamingResponseAnthropicAPIKeyPassthrough(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
	startTime time.Time,
	model string,
	originalModels ...string,
) (result *streamingResult, err error) {
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	if s.rateLimitService != nil {
		s.rateLimitService.UpdateSessionWindow(ctx, account, resp.Header)
	}

	writeAnthropicPassthroughResponseHeadersForContext(c, c.Writer.Header(), resp.Header, s.responseHeaderFilter)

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
	if v := resp.Header.Get("x-request-id"); v != "" && clientprivacy.Text(v) == v {
		c.Header("x-request-id", v)
	}

	w := c.Writer
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil, errors.New("streaming not supported")
	}
	directOutcome := newDirectStreamOutcome(ctx, c, resp)
	directOutcome.Enable()
	defer directOutcome.Finish()
	clientOutputCommitted := false

	usage := &ClaudeUsage{}
	ttft := streamengine.NewTTFTTracker(startTime)
	clientDisconnected := false
	sawTerminalEvent := false
	pendingTerminalHeader := false
	pendingTerminalHasData := false
	progress := &anthropicStreamProgress{}
	modelCandidates := append([]string{model}, originalModels...)
	runawayOutputLimit := resolveRunawayStreamOutputLimit(resolveModelMaxOutputTokens(s.billingService, account, modelCandidates...))
	guardCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(ctx, c)
	clientWatch := newAnthropicClientWatch(ctx, c, resp.Body)
	defer clientWatch.stop()
	defer func() {
		if result != nil {
			result.progress = progress
			if resp != nil && resp.StatusCode >= http.StatusBadRequest {
				result.nonBillableUpstreamError = true
				result.incompleteStream = false
				return
			}
			result.incompleteStream = err != nil && !sawTerminalEvent && !result.nonBillableUpstreamError
		}
	}()
	// 客户端已走：立刻关上游。已读入队列的帧仍会处理，已到达的终帧保留真实 usage。
	markClientGone := func(reason string) {
		if clientDisconnected {
			return
		}
		clientDisconnected = true
		clientWatch.markGone()
		logger.LegacyPrintf("service.gateway", "[Anthropic passthrough] Client disconnected during streaming (%s), upstream connection closed: account=%d", reason, account.ID)
	}
	pendingErrorHeader := ""
	var pendingErrorLines strings.Builder
	var pendingErrorData strings.Builder
	pendingErrorDataLines := 0
	pendingErrorBytes := 0
	unflushedOutput := false
	flushUnflushed := func() {
		if unflushedOutput && !clientDisconnected {
			flusher.Flush()
			unflushedOutput = false
		}
	}
	errorEventTooLarge := func() (*streamingResult, error) {
		flushUnflushed()
		directOutcome.MarkFailed()
		const message = "upstream error event exceeds size limit"
		setOpsUpstreamError(c, http.StatusBadGateway, message, "")
		MarkOpsStreamFailure(c, "upstream_error", "", message, http.StatusBadGateway)
		return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr(), clientDisconnect: clientDisconnected}, &AnthropicPassthroughStreamError{
			StatusCode: http.StatusBadGateway,
			ErrorType:  "upstream_error",
			Message:    message,
		}
	}
	finishStreamError := func(payload, wire string) (*streamingResult, error) {
		if len(wire) > anthropicPassthroughMaxErrorEventBytes {
			return errorEventTooLarge()
		}
		directOutcome.MarkFailed()
		MarkClaudeSafeguardError(c, claudeAccountPlatform(account), http.StatusOK, []byte(payload), usage)
		status, errorType, message := anthropicStreamErrorSemantics(payload)
		setOpsUpstreamError(c, status, message, "")
		MarkOpsStreamFailure(c, errorType, "", message, status)
		streamErr := &AnthropicPassthroughStreamError{
			StatusCode: status,
			ErrorType:  errorType,
			Message:    message,
			RawData:    payload,
		}
		if !clientDisconnected {
			// Classify the original payload above, then redact only the client
			// copy when enabled for this group. Keep the SSE envelope and never append a second error.
			if ContextShouldRedactUpstreamErrors(c) || clientprivacy.HasVendorPromo(wire) {
				wire = clientprivacy.ErrorSSE(wire)
			}
			n, err := io.WriteString(w, wire)
			if err != nil || n != len(wire) {
				clientDisconnected = true
			} else {
				flusher.Flush()
				unflushedOutput = false
				streamErr.ResponseWritten = true
			}
		}
		return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr(), clientDisconnect: clientDisconnected}, streamErr
	}
	finishPendingError := func() (*streamingResult, error) {
		wire := pendingErrorHeader + "\n"
		payload := pendingErrorData.String()
		if pendingErrorLines.Len() > 0 {
			wire += pendingErrorLines.String()
		}
		if pendingErrorDataLines == 0 {
			payload = anthropicSSEInterruptedErrorPayload
			wire += "data: " + payload + "\n"
		}
		return finishStreamError(payload, wire+"\n")
	}

	scanner := bufio.NewScanner(newUpstreamErrorFrameReaderWithErrorLimit(resp.Body, resolveUpstreamResponseReadLimit(s.cfg), anthropicPassthroughMaxErrorEventBytes))
	maxLineSize := defaultMaxLineSize
	if s.cfg != nil {
		maxLineSize = streamengine.ResolveMaxLineSize(s.cfg.Gateway.MaxLineSize, defaultMaxLineSize)
	}
	scanBuf := streamengine.GetScannerBuf64K()
	streamengine.AttachScannerBuffer(scanner, scanBuf[:], maxLineSize)

	pump := streamengine.StartLinePump(streamengine.LinePumpConfig{
		Source:        scanner,
		Closer:        resp.Body,
		ScannerBuf:    scanBuf,
		CanonicalLine: streamengine.CanonicalAnthropicEventLineBytes,
		PanicError:    errGatewaySSEPanic,
		OnPanic: func(recovered any) {
			logSSEReaderPanic("service.gateway", "Anthropic passthrough", recovered)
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
	toolRewrite := toolNameRewriteFromContext(c)
	firstEventFlushed := false
	fb := streamengine.NewFrameBoundary(anthropicSSEEventBufferCap)
	var sseUnescapeBuf []byte
	const passthroughUnescapeScratchRetainCap = 64 << 10

	// discardOrClosePartialEvent drops any buffered, not-yet-written lines of an
	// incomplete SSE event; if an oversized event (>64 KiB) already spilled lines
	// directly to w, emit the closing blank line so any subsequent error frame
	// starts on a clean SSE event boundary.
	discardOrClosePartialEvent := func() {
		pendingTerminalHeader = false
		pendingTerminalHasData = false
		if clientDisconnected {
			fb.ResetEventBuf()
			fb.SetInPartialEvent(false)
			return
		}
		if closed, err := fb.DiscardOrClose(w); err != nil {
			markClientGone("client write failed")
		} else if closed {
			unflushedOutput = true
		}
	}

	goneResult := func(cause error) (*streamingResult, error) {
		return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr(), clientDisconnect: true}, newAnthropicClientGoneError(anthropicGoneStream, cause)
	}

	for {
		if !clientDisconnected && clientWatch.isGoneFast() {
			markClientGone("request context ended")
		}
		select {
		case ev, ok := <-pump.Events():
			if !ok {
				if pendingErrorHeader != "" {
					discardOrClosePartialEvent()
					return finishPendingError()
				}
				if !sawTerminalEvent {
					discardOrClosePartialEvent()
					if !clientDisconnected {
						flusher.Flush()
						unflushedOutput = false
					}
					if isClientStreamDisconnect(ctx, c, clientDisconnected, clientWatch.isGone()) {
						markClientGone("request context ended")
						return goneResult(errors.New("missing terminal event"))
					}
					return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr(), clientDisconnect: clientDisconnected}, fmt.Errorf("stream usage incomplete: missing terminal event")
				}
				discardOrClosePartialEvent()
				if !clientDisconnected {
					// 兜底补刷，确保最后一个未以空行结尾的终态事件也能及时送达客户端。
					flusher.Flush()
					unflushedOutput = false
				}
				return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr(), clientDisconnect: clientDisconnected}, nil
			}
			if ev.Err != nil {
				if errors.Is(ev.Err, errUpstreamErrorFrameTooLarge) {
					discardOrClosePartialEvent()
					return errorEventTooLarge()
				}
				if pendingErrorHeader != "" {
					// An upstream error event remains a failure even if the socket
					// then ends with unexpected EOF instead of a final blank line.
					discardOrClosePartialEvent()
					return finishPendingError()
				}
				if sawTerminalEvent {
					discardOrClosePartialEvent()
					if !clientDisconnected {
						flusher.Flush()
						unflushedOutput = false
					}
					return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr(), clientDisconnect: clientDisconnected}, nil
				}
				discardOrClosePartialEvent()
				flushUnflushed()
				if errors.Is(ev.Err, errGatewaySSEPanic) {
					return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr()}, errGatewaySSEPanic
				}
				// 客户端已走（写失败或请求 context 结束）：上游是被我们自己关掉的，
				// 读错误只是关闭的结果，不是上游故障。
				if isClientStreamDisconnect(ctx, c, clientDisconnected, clientWatch.isGone()) {
					markClientGone("request context ended")
					return goneResult(ev.Err)
				}
				// 客户端未断开却收到 context.Canceled / context.DeadlineExceeded：属于上游或内部传输中断
				// 而非客户端断开；剥离 context.Canceled 链并走下方 stream read error 路径
				// （clientDisconnect=false，零产出不估算扣费）。
				readErr := normalizeNonClientCancelError(ev.Err)
				if errors.Is(readErr, bufio.ErrTooLong) {
					logger.LegacyPrintf("service.gateway", "[Anthropic passthrough] SSE line too long: account=%d max_size=%d error=%v", account.ID, maxLineSize, readErr)
					return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr()}, readErr
				}
				return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr()}, fmt.Errorf("stream read error: %w", readErr)
			}

			line := jsonView(ev.Line)
			releaseRing := func() {
				pump.Release(ev)
			}
			data, isData := extractAnthropicSSEDataLine(line)
			if !isData && len(line) > 0 {
				if eventName, ok := strings.CutPrefix(strings.TrimSpace(line), "event:"); ok && strings.TrimSpace(eventName) == "error" {
					if pendingErrorHeader == "" {
						discardOrClosePartialEvent()
						pendingErrorHeader = strings.Clone(line)
						pendingErrorBytes = len(line) + 2 // header newline plus final event boundary
						releaseRing()
						continue
					}
				}
			}
			if pendingErrorHeader != "" {
				if isData && (upstreamFinancialFailureEnvelopeText(data) || IsUpstreamFinancialError(0, []byte(data))) {
					dataCopy := []byte(data)
					releaseRing()
					discardOrClosePartialEvent()
					setOpsUpstreamError(c, http.StatusBadGateway, extractUpstreamErrorMessage(dataCopy), "")
					if !clientDisconnected {
						directOutcome.MarkFailed()
						WriteUpstreamFinancialError(c, 0, dataCopy)
					}
					return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr(), clientDisconnect: clientDisconnected, nonBillableUpstreamError: true}, nil
				}
				if line == "" {
					releaseRing()
					return finishPendingError()
				}
				if len(line)+1 > anthropicPassthroughMaxErrorEventBytes-pendingErrorBytes {
					releaseRing()
					return errorEventTooLarge()
				}
				pendingErrorBytes += len(line) + 1
				_, _ = pendingErrorLines.WriteString(line)
				_ = pendingErrorLines.WriteByte('\n')
				if isData {
					if pendingErrorDataLines > 0 {
						_ = pendingErrorData.WriteByte('\n')
					}
					_, _ = pendingErrorData.WriteString(data)
					pendingErrorDataLines++
				}
				releaseRing()
				continue
			}

			observedBytes := 0
			completeDataLine := false
			fastHandled := false
			if isData {
				if gluedHeader, glued := detectGluedAnthropicSSEErrorHeader(data); glued {
					discardOrClosePartialEvent()
					pendingErrorHeader = strings.Clone(gluedHeader)
					pendingErrorBytes = len(gluedHeader) + 2
					releaseRing()
					continue
				}
				trimmed := strings.TrimSpace(data)
				trimmedBytes := unsafe.Slice(unsafe.StringData(trimmed), len(trimmed))
				// Fast path for high-frequency Anthropic SSE frames (content_block_delta,
				// content_block_start, content_block_stop, ping, message_stop) without
				// error/model/usage/status keys: skips redundant []byte copies and gjson rescans.
				if fast, handled := scanAnthropicFastSSEFrame(trimmed, trimmedBytes); handled && validJSON(trimmedBytes) {
					fastHandled = true
					completeDataLine = true
					if pendingTerminalHeader {
						pendingTerminalHasData = true
					}
					if pendingTerminalHeader || fast.eventType == "message_stop" {
						sawTerminalEvent = true
						pendingTerminalHeader = false
						pendingTerminalHasData = false
						directOutcome.MarkCompleted()
					}
					switch fast.eventType {
					case "content_block_delta":
						observedBytes, sseUnescapeBuf = observeAnthropicFastDeltaProgress(progress, fast.deltaType, fast.deltaPayloadRaw, sseUnescapeBuf)
						if cap(sseUnescapeBuf) > passthroughUnescapeScratchRetainCap {
							sseUnescapeBuf = nil
						}
						if observedBytes > 0 && fast.deltaType == "text_delta" {
							directOutcome.MarkTextDelta()
						}
						if !ttft.Recorded() && observedBytes > 0 && anthropicFastDeltaStartsTTFT(fast.deltaType, fast.deltaPayloadRaw) {
							ttft.Mark()
						}
					case "content_block_start":
						observedBytes, sseUnescapeBuf = observeAnthropicFastStartProgress(progress, fast.blockType, fast.blockPayloadRaw, sseUnescapeBuf)
						if cap(sseUnescapeBuf) > passthroughUnescapeScratchRetainCap {
							sseUnescapeBuf = nil
						}
					}
				} else {
					if upstreamFinancialFailureEnvelopeText(data) {
						dataCopy := []byte(data)
						releaseRing()
						discardOrClosePartialEvent()
						setOpsUpstreamError(c, http.StatusBadGateway, extractUpstreamErrorMessage(dataCopy), "")
						if !clientDisconnected {
							WriteUpstreamFinancialError(c, 0, dataCopy)
						}
						return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr(), clientDisconnect: clientDisconnected, nonBillableUpstreamError: true}, nil
					}
					if strings.HasPrefix(trimmed, "{") && gjson.Get(trimmed, "type").String() == "error" {
						payloadCopy := strings.Clone(trimmed)
						wireCopy := line + "\n\n"
						releaseRing()
						discardOrClosePartialEvent()
						return finishStreamError(payloadCopy, wireCopy)
					}
					completeDataLine = isCompleteAnthropicSSEDataPayload(trimmed)
					observer.ObserveAnthropic(trimmedBytes)
					if pendingTerminalHeader {
						pendingTerminalHasData = true
					}
					if completeDataLine && (pendingTerminalHeader ||
						((trimmed == "[DONE]" || strings.Contains(trimmed, "message_stop") || strings.Contains(trimmed, `\u`)) &&
							anthropicStreamEventIsTerminal("", trimmed))) {
						sawTerminalEvent = true
						pendingTerminalHeader = false
						pendingTerminalHasData = false
						directOutcome.MarkCompleted()
					} else if strings.Contains(trimmed, "message_start") || strings.Contains(trimmed, "message_delta") {
						directOutcome.MarkExpectsTerminal()
					}
					parseSSEUsagePassthrough(data, usage)
					if MarkClaudeRefusalPayload(c, claudeAccountPlatform(account), trimmedBytes, usage) {
						UpdateOpsCyberPolicyUsage(c, usage.InputTokens+usage.CacheCreationInputTokens+usage.CacheReadInputTokens, usage.OutputTokens)
					}
					// Only mark input usage observed once positive InputTokens is seen:
					// parseSSEUsagePassthrough guards positive InputTokens from being
					// overwritten to 0 by a placeholder message_delta (unless positive
					// cache usage is also restated), whereas cache_read/cache_creation
					// alone can still be zeroed out by a later message_delta.
					if usage.InputTokens > 0 {
						MarkStreamInputUsageObserved(ctx, c)
					}
					observedBytes = progress.observeData(trimmed)
					if observedBytes > 0 && strings.Contains(trimmed, `"text_delta"`) {
						directOutcome.MarkTextDelta()
					}
					if !ttft.Recorded() && observedBytes > 0 && anthropicSlowFrameStartsTTFT(trimmed) {
						ttft.Mark()
					}
				}
				if runawayOutputLimit > 0 && !sawTerminalEvent && progress.bpeApproxTokens() > runawayOutputLimit {
					releaseRing()
					discardOrClosePartialEvent()
					_ = resp.Body.Close()
					accountID := int64(0)
					if account != nil {
						accountID = account.ID
					}
					logger.LegacyPrintf("service.gateway", "[Anthropic passthrough] Aborting runaway upstream stream: account=%d model=%s bpe_approx_tokens=%d limit=%d", accountID, model, progress.bpeApproxTokens(), runawayOutputLimit)
					// Mark runaway reason before finishStreamError because MarkOpsStreamFailure is first-wins.
					setOpsUpstreamError(c, http.StatusBadGateway, anthropicRunawayStreamErrorMessage, "")
					MarkOpsStreamFailure(c, "upstream_stream_runaway", "", anthropicRunawayStreamErrorMessage, http.StatusBadGateway)
					res, streamErr := finishStreamError(anthropicRunawayStreamErrorPayload, "event: error\ndata: "+anthropicRunawayStreamErrorPayload+"\n\n")
					if res != nil {
						res.nonBillableUpstreamError = true
					}
					if clientDisconnected {
						MarkResponseCommitted(c)
						var ptErr *AnthropicPassthroughStreamError
						if errors.As(streamErr, &ptErr) {
							ptErr.ResponseWritten = true
						}
					}
					return res, streamErr
				}
			} else if line == "" {
				if pendingTerminalHeader && !pendingTerminalHasData {
					sawTerminalEvent = true
					directOutcome.MarkCompleted()
				}
				pendingTerminalHeader = false
				pendingTerminalHasData = false
			} else {
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "event:") {
					evName := strings.TrimSpace(strings.TrimPrefix(trimmed, "event:"))
					if evName == "message_start" || evName == "message_delta" {
						directOutcome.MarkExpectsTerminal()
					}
					pendingTerminalHeader = anthropicStreamEventIsTerminal(evName, "")
					pendingTerminalHasData = false
				} else if payload, ok := anthropicStreamErrorPayload(trimmed); ok {
					payloadCopy := strings.Clone(payload)
					wireCopy := line + "\n\n"
					releaseRing()
					discardOrClosePartialEvent()
					return finishStreamError(payloadCopy, wireCopy)
				}
			}

			if !clientDisconnected {
				// 写失败：立即关闭上游，不再排空。本行的 usage 已合并，已读入队列的帧继续处理。
				// event: 头行与残缺/非完整 JSON 的 data: 行先暂存在 eventBuf（<=64 KiB），
				// 收到完整合法 JSON 的 data: 行时连同前置 event: 头一次写出（立即感知客户端
				// 写断开，同时保持 #725 完整 SSE 行快路径）；若中途断流或命中粘连 error，
				// 未写出的半帧直接丢弃，已写出的完整事件由 discardOrClosePartialEvent 补 "\n" 闭合。
				if line == "" {
					if writeErr := fb.WriteBlankLine(w); writeErr != nil {
						markClientGone("client write failed")
					} else {
						if !clientOutputCommitted {
							clientOutputCommitted = true
							TriggerRequestBodyRelease(ctx, c, account)
						}
						if pump.QueueDrained() || !firstEventFlushed || sawTerminalEvent {
							flusher.Flush()
							firstEventFlushed = true
							unflushedOutput = false
						} else {
							unflushedOutput = true
						}
						lastDataAt = time.Now()
					}
				} else {
					outLine := line
					if isData && !fastHandled && completeDataLine {
						outLine = sanitizeAnthropicMessagesUsageSSELine(outLine)
					}
					out := restoreToolNamesInBytes(fb.PrepareWriteBuf(outLine), toolRewrite)
					out = append(out, '\n')
					wrote, writeErr := fb.WriteOrBufferLineWithNewline(w, out, !completeDataLine)
					fb.RetainWriteBuf(out)
					if writeErr != nil {
						markClientGone("client write failed")
					} else {
						if wrote {
							directOutcome.MarkOutputCommitted()
							if !clientOutputCommitted {
								clientOutputCommitted = true
								TriggerRequestBodyRelease(ctx, c, account)
							}
							unflushedOutput = true
						}
						if unflushedOutput && !clientDisconnected && pump.QueueDrained() {
							flusher.Flush()
							unflushedOutput = false
						}
						if observedBytes > 0 {
							if topUpErr := streamBalanceGuard.ObserveStreamingOutput(guardCtx, observedBytes); topUpErr != nil {
								releaseRing()
								fb.FlushBufferedAndClose(w)
								flusher.Flush()
								unflushedOutput = false
								_ = resp.Body.Close()
								logger.LegacyPrintf("service.gateway", "[Anthropic passthrough] Stream output hold top-up failed, aborting upstream: account=%d error=%v", account.ID, topUpErr)
								return &streamingResult{
									usage:            usage,
									firstTokenMs:     ttft.MillisecondsPtr(),
									clientDisconnect: clientDisconnected,
									incompleteStream: !sawTerminalEvent,
									progress:         progress,
								}, wrapStreamOutputHoldTopUpFailure(topUpErr)
							}
						}
					}
				}
			}
			releaseRing()

		case <-watchdog.C():
			if !watchdog.Expired(pump.SinceLastRead()) {
				continue
			}
			discardOrClosePartialEvent()
			flushUnflushed()
			if clientDisconnected {
				return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr(), clientDisconnect: true}, fmt.Errorf("stream usage incomplete after timeout")
			}
			logger.LegacyPrintf("service.gateway", "[Anthropic passthrough] Stream data interval timeout: account=%d model=%s interval=%s", account.ID, model, streamInterval)
			if s.rateLimitService != nil {
				s.rateLimitService.HandleStreamTimeout(ctx, account, model)
			}
			return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr()}, fmt.Errorf("stream data interval timeout")

		case <-keepalive.C():
			if clientDisconnected {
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
			if _, err := io.WriteString(w, streamengine.AnthropicPingFrame); err != nil {
				markClientGone("keepalive write failed")
				keepalive.Disable()
				continue
			}
			if !clientOutputCommitted {
				clientOutputCommitted = true
				TriggerRequestBodyRelease(ctx, c, account)
			}
			flusher.Flush()
			unflushedOutput = false
			lastDataAt = time.Now()
			keepalive.ResetInterval()
		}
	}
}

func extractAnthropicSSEDataLine(line string) (string, bool) {
	return streamengine.ExtractSSEDataLine(line)
}

// anthropicStreamErrorPayload 判断一行上游流内容是否是错误事件（标准 SSE data 行
// 或部分中转直接下发的裸 JSON 行），并返回其错误 payload。
func anthropicStreamErrorPayload(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if data, ok := extractAnthropicSSEDataLine(trimmed); ok {
		trimmed = strings.TrimSpace(data)
	}
	if !strings.HasPrefix(trimmed, "{") || gjson.Get(trimmed, "type").String() != "error" {
		return "", false
	}
	return trimmed, true
}

// anthropicStreamErrorSemantics 优先保留流内显式错误状态，再按错误类型映射。
// 未知 relay 错误按 502 记录，不能因为流已经开始而伪造为权限错误 403。
func anthropicStreamErrorSemantics(payload string) (status int, errType, message string) {
	errType = strings.TrimSpace(gjson.Get(payload, "error.type").String())
	if errType == "" {
		errType = "upstream_error"
	}
	message = strings.TrimSpace(gjson.Get(payload, "error.message").String())
	if message == "" {
		message = strings.TrimSpace(gjson.Get(payload, "message").String())
	}
	for _, path := range []string{"error.status_code", "status_code", "error.status", "status"} {
		value := gjson.Get(payload, path)
		if value.Type != gjson.Number && value.Type != gjson.String {
			continue
		}
		if explicit, err := strconv.Atoi(strings.TrimSpace(value.String())); err == nil && explicit >= 400 && explicit <= 599 {
			return explicit, errType, message
		}
	}
	switch errType {
	case "overloaded_error":
		status = 529
	case "rate_limit_error":
		status = http.StatusTooManyRequests
	case "invalid_request_error":
		// 官方语义：请求本身非法（如 prompt 过长），原样按 400 透传，
		// 不能折成 502 网关错误，否则下游无法区分「我的请求有问题」。
		status = http.StatusBadRequest
	case "not_found_error":
		status = http.StatusNotFound
	case "authentication_error":
		status = http.StatusUnauthorized
	case "permission_error":
		status = http.StatusForbidden
	case "api_error", "server_error":
		status = http.StatusInternalServerError
	default:
		status = http.StatusBadGateway
	}
	return status, errType, message
}

// parseSSEUsagePassthrough 从 Anthropic SSE data 行提取 usage（包级函数：
// Anthropic 平台 passthrough 与国产供应商原生 Anthropic 直通共用）。
func parseSSEUsagePassthrough(data string, usage *ClaudeUsage) {
	if usage == nil || data == "" || data == "[DONE]" {
		return
	}
	// Fast path: non-terminal deltas (e.g. content_block_delta) without usage or
	// stop_reason cannot mutate ClaudeUsage; avoid 8x gjson.Get per frame.
	if !strings.Contains(data, `"usage"`) && !strings.Contains(data, `"stop_reason"`) && !strings.Contains(data, `\u`) {
		return
	}

	parsed := gjson.Parse(data)
	eventType := parsed.Get("type").String()
	var msgUsage, topUsage gjson.Result
	switch eventType {
	case "message_start":
		msgUsage = parsed.Get("message.usage")
		if msgUsage.Exists() {
			usage.InputTokens = clampNonNegativeInt(int(msgUsage.Get("input_tokens").Int()))
			usage.OutputTokens = clampNonNegativeInt(int(msgUsage.Get("output_tokens").Int()))
			usage.CacheCreationInputTokens = clampNonNegativeInt(int(msgUsage.Get("cache_creation_input_tokens").Int()))
			usage.CacheReadInputTokens = clampNonNegativeInt(int(msgUsage.Get("cache_read_input_tokens").Int()))

			// 保持与通用解析一致：message_start 允许覆盖 5m/1h 明细（包括 0）。
			cc5m := msgUsage.Get("cache_creation.ephemeral_5m_input_tokens")
			cc1h := msgUsage.Get("cache_creation.ephemeral_1h_input_tokens")
			if cc5m.Exists() || cc1h.Exists() {
				usage.CacheCreation5mTokens = clampNonNegativeInt(int(cc5m.Int()))
				usage.CacheCreation1hTokens = clampNonNegativeInt(int(cc1h.Int()))
			}
			mergeAnthropicWebSearchRequests(usage, msgUsage)
		}
		topUsage = parsed.Get("usage")
	case "message_delta":
		// 违规拒答的 message_delta 可以不带 usage，所以 stop_reason 要在 usage 判断之前读。
		usage.noteStopReason(parsed.Get("delta.stop_reason").String())
		topUsage = parsed.Get("usage")
		if topUsage.Exists() {
			// An explicit input_tokens=0 is only authoritative when the same
			// event restates the cache split (Kiro-style final usage, upstream
			// issue #8407). A bare placeholder zero - what re-serializing
			// relays emit - must keep the message_start input, otherwise the
			// whole uncached-input bucket disappears from billing.
			hasPositiveInputUsage := anthropicDeltaCarriesPositiveInputUsage(topUsage)
			if v := topUsage.Get("input_tokens"); v.Exists() && v.Type != gjson.Null {
				raw := int(v.Int())
				val := clampNonNegativeInt(raw)
				if val != 0 || (raw == 0 && anthropicDeltaCarriesPositiveCacheUsage(topUsage)) {
					usage.InputTokens = val
				}
			}
			if v := topUsage.Get("output_tokens"); v.Exists() && v.Type != gjson.Null {
				usage.OutputTokens = clampNonNegativeInt(int(v.Int()))
			}
			if v := topUsage.Get("cache_creation_input_tokens"); v.Exists() && v.Type != gjson.Null {
				raw := int(v.Int())
				val := clampNonNegativeInt(raw)
				if val != 0 || (raw == 0 && hasPositiveInputUsage) {
					usage.CacheCreationInputTokens = val
					if val == 0 && !topUsage.Get("cache_creation").IsObject() {
						usage.CacheCreation5mTokens = 0
						usage.CacheCreation1hTokens = 0
					}
				}
			}
			if v := topUsage.Get("cache_read_input_tokens"); v.Exists() && v.Type != gjson.Null {
				raw := int(v.Int())
				val := clampNonNegativeInt(raw)
				if val != 0 || (raw == 0 && hasPositiveInputUsage) {
					usage.CacheReadInputTokens = val
				}
			}

			cc5m := topUsage.Get("cache_creation.ephemeral_5m_input_tokens")
			cc1h := topUsage.Get("cache_creation.ephemeral_1h_input_tokens")
			placeholderZeroTTL := !hasPositiveInputUsage &&
				(topUsage.Get("input_tokens").Exists() || topUsage.Get("cache_creation_input_tokens").Exists() || topUsage.Get("cache_read_input_tokens").Exists())
			if cc5m.Exists() && cc5m.Type != gjson.Null {
				raw := int(cc5m.Int())
				val := clampNonNegativeInt(raw)
				if val != 0 || (raw == 0 && !placeholderZeroTTL) {
					usage.CacheCreation5mTokens = val
				}
			}
			if cc1h.Exists() && cc1h.Type != gjson.Null {
				raw := int(cc1h.Int())
				val := clampNonNegativeInt(raw)
				if val != 0 || (raw == 0 && !placeholderZeroTTL) {
					usage.CacheCreation1hTokens = val
				}
			}
			mergeAnthropicWebSearchRequests(usage, topUsage)
		}
		if strings.Contains(data, `"message"`) || strings.Contains(data, `\u`) {
			msgUsage = parsed.Get("message.usage")
		}
	default:
		// Non-terminal/other frames (e.g. content_block_delta whose text happens
		// to contain "usage" or "\u"): verify once and bail out if no usage node exists.
		topUsage = parsed.Get("usage")
		if strings.Contains(data, `"message"`) || strings.Contains(data, `\u`) {
			msgUsage = parsed.Get("message.usage")
		}
		if !topUsage.Exists() && !msgUsage.Exists() {
			return
		}
	}

	if usage.CacheReadInputTokens == 0 {
		if msgUsage.Exists() {
			if cached := msgUsage.Get("cached_tokens").Int(); cached > 0 {
				usage.CacheReadInputTokens = int(cached)
			}
		}
		if usage.CacheReadInputTokens == 0 && topUsage.Exists() {
			if cached := topUsage.Get("cached_tokens").Int(); cached > 0 {
				usage.CacheReadInputTokens = int(cached)
			}
		}
	}
	if usage.CacheCreationInputTokens == 0 {
		var cc5m, cc1h int
		if msgUsage.Exists() {
			cc5m = clampNonNegativeInt(int(msgUsage.Get("cache_creation.ephemeral_5m_input_tokens").Int()))
			cc1h = clampNonNegativeInt(int(msgUsage.Get("cache_creation.ephemeral_1h_input_tokens").Int()))
		}
		if cc5m == 0 && cc1h == 0 && topUsage.Exists() {
			cc5m = clampNonNegativeInt(int(topUsage.Get("cache_creation.ephemeral_5m_input_tokens").Int()))
			cc1h = clampNonNegativeInt(int(topUsage.Get("cache_creation.ephemeral_1h_input_tokens").Int()))
		}
		total := cc5m + cc1h
		if total > 0 {
			usage.CacheCreationInputTokens = total
		}
	}

	// Kimi's Anthropic-compatible stream uses input_tokens with two meanings:
	// message_start reports total prompt input, while message_delta reports only
	// uncached input. prompt_tokens remains the total in both events. Normalize
	// to ClaudeUsage's mutually-exclusive buckets so downstream billing does not
	// subtract cache tokens from an already-uncached value.
	usageNode := topUsage
	if eventType == "message_start" {
		usageNode = msgUsage
	}
	mergeAnthropicUsageIterations(usageNode, usage)
	mergeAnthropicWebSearchRequests(usage, usageNode)
	normalizeAnthropicCompatiblePromptUsage(usageNode, usage)
	clampNonNegativeClaudeUsage(usage)
}

// anthropicDeltaCarriesPositiveCacheUsage reports whether a message_delta usage
// object restates the cached portion of the prompt in the same event. Providers
// that report the final usage split there (Kiro-style, and OpenAI-style aliases
// from CN providers) are the only ones whose explicit input_tokens=0 describes
// a real final value; a relay that merely re-serializes usage with a zero-value
// input_tokens but no cache counters is not authoritative (see the
// message_delta branch in parseSSEUsagePassthrough).
func anthropicDeltaCarriesPositiveInputUsage(deltaUsage gjson.Result) bool {
	if v := deltaUsage.Get("input_tokens"); v.Exists() && v.Type != gjson.Null && v.Int() > 0 {
		return true
	}
	return anthropicDeltaCarriesPositiveCacheUsage(deltaUsage)
}

func anthropicDeltaCarriesPositiveCacheUsage(deltaUsage gjson.Result) bool {
	for _, path := range []string{
		"cache_read_input_tokens",
		"cache_creation_input_tokens",
		"cache_creation.ephemeral_5m_input_tokens",
		"cache_creation.ephemeral_1h_input_tokens",
		"cached_tokens",
		"prompt_tokens_details.cached_tokens",
		"prompt_cache_hit_tokens",
	} {
		if v := deltaUsage.Get(path); v.Exists() && v.Type != gjson.Null && v.Int() > 0 {
			return true
		}
	}
	return false
}

// normalizeAnthropicCompatiblePromptUsage converts provider-native OpenAI-style
// prompt/cache fields into Claude's mutually-exclusive usage buckets. Native
// Anthropic responses do not expose these aliases and are left alone.
func normalizeAnthropicCompatiblePromptUsage(usageNode gjson.Result, usage *ClaudeUsage) bool {
	if usage == nil || !usageNode.Exists() {
		return false
	}
	promptTokens := usageNode.Get("prompt_tokens")
	promptCacheHitTokens := usageNode.Get("prompt_cache_hit_tokens")
	promptCacheMissTokens := usageNode.Get("prompt_cache_miss_tokens")
	if (!promptTokens.Exists() || promptTokens.Int() <= 0) &&
		!promptCacheHitTokens.Exists() && !promptCacheMissTokens.Exists() {
		return false
	}

	cacheReadTokens := clampNonNegativeInt(usage.CacheReadInputTokens)
	if v := usageNode.Get("cache_read_input_tokens"); v.Exists() {
		cacheReadTokens = clampNonNegativeInt(int(v.Int()))
	}
	if cacheReadTokens == 0 {
		if v := usageNode.Get("cached_tokens"); v.Exists() {
			cacheReadTokens = clampNonNegativeInt(int(v.Int()))
		}
	}
	if cacheReadTokens == 0 {
		if v := usageNode.Get("prompt_tokens_details.cached_tokens"); v.Exists() {
			cacheReadTokens = clampNonNegativeInt(int(v.Int()))
		}
	}
	if cacheReadTokens == 0 && promptCacheHitTokens.Exists() {
		cacheReadTokens = clampNonNegativeInt(int(promptCacheHitTokens.Int()))
	}

	cacheCreationTokens := clampNonNegativeInt(usage.CacheCreationInputTokens)
	if v := usageNode.Get("cache_creation_input_tokens"); v.Exists() {
		cacheCreationTokens = clampNonNegativeInt(int(v.Int()))
	}
	if cacheCreationTokens == 0 {
		cc5m := clampNonNegativeInt(int(usageNode.Get("cache_creation.ephemeral_5m_input_tokens").Int()))
		cc1h := clampNonNegativeInt(int(usageNode.Get("cache_creation.ephemeral_1h_input_tokens").Int()))
		if cc5m > 0 || cc1h > 0 {
			cacheCreationTokens = cc5m + cc1h
		}
	}

	if promptCacheMissTokens.Exists() {
		usage.InputTokens = max(int(promptCacheMissTokens.Int()), 0)
	} else {
		usage.InputTokens = max(int(promptTokens.Int())-cacheReadTokens-cacheCreationTokens, 0)
	}
	usage.CacheReadInputTokens = cacheReadTokens
	usage.CacheCreationInputTokens = cacheCreationTokens
	return true
}

func clampNonNegativeClaudeUsage(u *ClaudeUsage) {
	if u == nil {
		return
	}
	u.InputTokens = clampNonNegativeInt(u.InputTokens)
	u.OutputTokens = clampNonNegativeInt(u.OutputTokens)
	u.CacheCreationInputTokens = clampNonNegativeInt(u.CacheCreationInputTokens)
	u.CacheReadInputTokens = clampNonNegativeInt(u.CacheReadInputTokens)
	u.CacheCreation5mTokens = clampNonNegativeInt(u.CacheCreation5mTokens)
	u.CacheCreation1hTokens = clampNonNegativeInt(u.CacheCreation1hTokens)
	u.ImageOutputTokens = clampNonNegativeInt(u.ImageOutputTokens)
	u.WebSearchRequests = clampNonNegativeInt(u.WebSearchRequests)
}

// anthropicServerToolWebSearchRequests 从一段 usage 节点里读取
// server_tool_use.web_search_requests。
//
// 该字段是 Anthropic 内置检索工具（web_search）的累计调用次数，是 usage 里唯一
// 能支撑按次计费的来源。返回 (次数, 是否出现)，出现但为负数时按 0 处理，避免
// 上游脏数据把计费打成负数。
func anthropicServerToolWebSearchRequests(usageNode gjson.Result) (int, bool) {
	if !usageNode.Exists() || !usageNode.IsObject() {
		return 0, false
	}
	node := usageNode.Get("server_tool_use.web_search_requests")
	if !node.Exists() || node.Type == gjson.Null {
		return 0, false
	}
	n := int(node.Int())
	if n < 0 {
		n = 0
	}
	return n, true
}

// mergeAnthropicWebSearchRequests 把一段 usage 节点里的
// server_tool_use.web_search_requests 合并进 ClaudeUsage。
//
// 流式场景下 message_start 与 message_delta 都可能带这个字段，且它表示累计次数，
// 因此取观测到的最大值：先到的较小值不会覆盖后到的完整值，重复上报也不会被
// 重复累加成 N 倍（直接 '+' 会把 message_start + message_delta 算成两倍）。
func mergeAnthropicWebSearchRequests(usage *ClaudeUsage, usageNode gjson.Result) {
	if usage == nil {
		return
	}
	n, ok := anthropicServerToolWebSearchRequests(usageNode)
	if !ok {
		return
	}
	if n > usage.WebSearchRequests {
		usage.WebSearchRequests = n
	}
}

func parseClaudeUsageFromResponseBody(body []byte) *ClaudeUsage {
	usage := &ClaudeUsage{}
	if len(body) == 0 {
		return usage
	}

	parsed := gjson.ParseBytes(body)
	// 违规拒答：只看顶层结构化 stop_reason，不看正文；放在 usage 判断前，缺 usage 也能识别。
	usage.noteStopReason(parsed.Get("stop_reason").String())
	usageNode := parsed.Get("usage")
	if !usageNode.Exists() {
		return usage
	}

	usage.InputTokens = clampNonNegativeInt(int(usageNode.Get("input_tokens").Int()))
	usage.OutputTokens = clampNonNegativeInt(int(usageNode.Get("output_tokens").Int()))
	usage.CacheCreationInputTokens = clampNonNegativeInt(int(usageNode.Get("cache_creation_input_tokens").Int()))
	usage.CacheReadInputTokens = clampNonNegativeInt(int(usageNode.Get("cache_read_input_tokens").Int()))

	cc5m := clampNonNegativeInt(int(usageNode.Get("cache_creation.ephemeral_5m_input_tokens").Int()))
	cc1h := clampNonNegativeInt(int(usageNode.Get("cache_creation.ephemeral_1h_input_tokens").Int()))
	if cc5m > 0 || cc1h > 0 {
		usage.CacheCreation5mTokens = cc5m
		usage.CacheCreation1hTokens = cc1h
	}
	if usage.CacheCreationInputTokens == 0 && (cc5m > 0 || cc1h > 0) {
		usage.CacheCreationInputTokens = cc5m + cc1h
	}
	if usage.CacheReadInputTokens == 0 {
		if cached := usageNode.Get("cached_tokens").Int(); cached > 0 {
			usage.CacheReadInputTokens = int(cached)
		}
	}
	if n, ok := anthropicServerToolWebSearchRequests(usageNode); ok {
		usage.WebSearchRequests = n
	}
	mergeAnthropicUsageIterations(usageNode, usage)
	normalizeAnthropicCompatiblePromptUsage(usageNode, usage)
	clampNonNegativeClaudeUsage(usage)
	return usage
}

// invalidNonStreamingJSONFailoverError 把"上游 2xx 返回非 JSON body"归一为
// failover 错误（包级函数：Anthropic 平台 passthrough 与国产供应商原生
// Anthropic 直通共用）。
func invalidNonStreamingJSONFailoverError(
	ctx context.Context,
	rateLimitService *RateLimitService,
	resp *http.Response,
	account *Account,
	body []byte,
	parseErr error,
	requestedModel ...string,
) error {
	const statusCode = http.StatusBadGateway

	accountID := int64(0)
	accountName := ""
	retryableOnSameAccount := false
	if account != nil {
		accountID = account.ID
		accountName = account.Name
		retryableOnSameAccount = account.IsPoolMode() && account.IsPoolModeRetryableStatus(statusCode)
	}

	logger.LegacyPrintf(
		"service.gateway",
		"Account %d(%s): upstream returned non-JSON 2xx response, attempting failover: status=%d request_id=%s error=%v",
		accountID,
		accountName,
		resp.StatusCode,
		resp.Header.Get("x-request-id"),
		parseErr,
	)

	if rateLimitService != nil && account != nil {
		if len(requestedModel) > 0 {
			rateLimitService.HandleUpstreamError(ctx, account, statusCode, resp.Header, body, requestedModel[0])
		} else {
			rateLimitService.HandleUpstreamError(ctx, account, statusCode, resp.Header, body)
		}
	}

	return &UpstreamFailoverError{
		StatusCode:             statusCode,
		ResponseBody:           body,
		ResponseHeaders:        resp.Header,
		RetryableOnSameAccount: retryableOnSameAccount,
	}
}

func (s *GatewayService) handleNonStreamingResponseAnthropicAPIKeyPassthrough(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
	requestedModel ...string,
) (*anthropicNonStreamingResult, error) {
	if s.rateLimitService != nil {
		s.rateLimitService.UpdateSessionWindow(ctx, account, resp.Header)
	}

	body, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, anthropicTooLargeError)
	if err != nil {
		return nil, err
	}
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	observer.ObserveAnthropic(body)

	if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
		var raw json.RawMessage
		if err := json.Unmarshal(body, &raw); err != nil {
			return nil, invalidNonStreamingJSONFailoverError(ctx, s.rateLimitService, resp, account, body, err)
		}
	}

	nonBillable := anthropicNonStreamingUpstreamError(body) || resp.StatusCode >= http.StatusBadRequest
	usage := parseClaudeUsageFromResponseBody(body)
	MarkClaudeRefusalPayload(c, claudeAccountPlatform(account), body, usage)
	if !nonBillable && usage != nil && usage.OutputTokens == 0 && usage.ImageOutputTokens == 0 {
		if deliveredOut := estimateAnthropicNonStreamOutputTokens(body); deliveredOut > 0 {
			modelMax := resolveModelMaxOutputTokens(s.billingService, account, requestedModel...)
			clamped, _ := clampIncompleteOutputTokens(deliveredOut, resolveIncompleteOutputTokenCap(0, modelMax))
			if clamped > 0 {
				usage.OutputTokens = clamped
			}
		}
	}
	if IsForceCacheBilling(ctx) && usage.InputTokens > 0 {
		body, err = classifyAnthropicResponseInputAsCacheRead(body, usage)
		if err != nil {
			return nil, err
		}
	}

	writeAnthropicPassthroughResponseHeadersForContext(c, c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if contentType == "" {
		contentType = "application/json"
	}
	body = reverseToolNamesIfPresent(c, body)
	if !nonBillable {
		body = sanitizeAnthropicMessagesUsageJSON(body)
	}
	if upstreamFinancialFailureEnvelope(body) {
		defer GuardUpstreamFinancialError(c, 0, body)()
	}
	c.Data(resp.StatusCode, contentType, sanitizeClientUpstreamErrorBodyForContext(c, resp.StatusCode, body))
	if len(requestedModel) > 0 {
		s.rateLimitService.observeModelTransientSuccess(ctx, c, account, requestedModel[0], body)
	}
	return &anthropicNonStreamingResult{ClaudeUsage: usage, nonBillableUpstreamError: nonBillable}, nil
}

func classifyAnthropicResponseInputAsCacheRead(body []byte, usage *ClaudeUsage) ([]byte, error) {
	classified, err := sjson.SetBytes(body, "usage.input_tokens", 0)
	if err != nil {
		return nil, fmt.Errorf("classify forced cache billing input tokens: %w", err)
	}
	classified, err = sjson.SetBytes(classified, "usage.cache_read_input_tokens", usage.CacheReadInputTokens+usage.InputTokens)
	if err != nil {
		return nil, fmt.Errorf("classify forced cache billing cache read tokens: %w", err)
	}
	return classified, nil
}

func writeAnthropicPassthroughResponseHeaders(dst http.Header, src http.Header, filter *responseheaders.CompiledHeaderFilter) {
	if dst == nil || src == nil {
		return
	}
	responseheaders.WriteFilteredHeaders(dst, src, filter)
}

func writeAnthropicPassthroughResponseHeadersForContext(c *gin.Context, dst http.Header, src http.Header, filter *responseheaders.CompiledHeaderFilter) {
	if dst == nil || src == nil {
		return
	}
	writeAnthropicPassthroughResponseHeaders(dst, src, filter)
	copyAnthropicOrganizationIDHeader(c, dst, src, filter)
}

// WriteAnthropicPassthroughErrorHeaders copies safe Anthropic upstream response
// headers (such as request-id, x-request-id, anthropic-ratelimit-*, and—when
// group redaction is disabled—anthropic-organization-id) onto error responses,
// leaving Content-Type, Content-Encoding, Cache-Control, and validated Retry-After
// under the error writer's own control.
func (s *GatewayService) WriteAnthropicPassthroughErrorHeaders(c *gin.Context, dst http.Header, src http.Header) {
	var filter *responseheaders.CompiledHeaderFilter
	if s != nil {
		filter = s.responseHeaderFilter
	}
	writeAnthropicPassthroughErrorHeaders(c, dst, src, filter)
}

func writeAnthropicPassthroughErrorHeaders(c *gin.Context, dst http.Header, src http.Header, filter *responseheaders.CompiledHeaderFilter) {
	if dst == nil || src == nil {
		return
	}
	filtered := responseheaders.FilterHeaders(src, filter)
	filtered.Del("Content-Type")
	filtered.Del("Content-Encoding")
	filtered.Del("Cache-Control")
	filtered.Del("Retry-After")
	responseheaders.WritePreparedHeaders(dst, filtered)
	copyAnthropicOrganizationIDHeader(c, dst, src, filter)
}

func copyAnthropicOrganizationIDHeader(c *gin.Context, dst http.Header, src http.Header, filter *responseheaders.CompiledHeaderFilter) {
	if c == nil || dst == nil || src == nil || ContextShouldRedactUpstreamErrors(c) {
		return
	}
	if filter != nil && filter.IsForceRemoved("anthropic-organization-id") {
		return
	}
	if v := strings.TrimSpace(src.Get("anthropic-organization-id")); v != "" && !strings.ContainsAny(v, "\r\n") && clientprivacy.Text(v) == v {
		dst.Set("anthropic-organization-id", v)
	}
}
