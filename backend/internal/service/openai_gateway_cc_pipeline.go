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
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// 本文件收敛三个 CC（Chat Completions）forwarder 之间重复的 HTTP 管线与 SSE
// 循环骨架（PR #3802 遗留项）：
//
//   - forwardAsRawChatCompletions          （原生 CC 直转）
//   - forwardResponsesViaRawChatCompletions（/v1/responses → CC 回退）
//   - forwardAnthropicViaRawChatCompletions（/v1/messages → CC 回退）
//
// 以及 messages / chat_completions 两条 Responses 主路径中逐字相同的错误处理块。
// 所有 helper 都是对既有内联代码的等价提取，不改变任何行为；各路径的差异
// （GLM effort 归一化、fast policy、Grok 分支、ClientDisconnect 语义等）仍留在
// 调用方，属于有意保留的行为差异，不在此强行统一。

// newUpstreamSSEScanner bounds line growth while allowing media SSE events.
func (s *OpenAIGatewayService) newUpstreamSSEScanner(r io.Reader) *bufio.Scanner {
	return s.newUpstreamSSEScannerWithBuffer(r, nil)
}

// newUpstreamSSEScannerPooled attaches a pooled 64 KiB initial buffer for
// synchronous SSE scan loops. Callers must invoke the returned release function
// only after scanning has completely stopped.
func (s *OpenAIGatewayService) newUpstreamSSEScannerPooled(r io.Reader) (*bufio.Scanner, func()) {
	scanBuf := getSSEScannerBuf64K()
	scanner := s.newUpstreamSSEScannerWithBuffer(r, scanBuf[:])
	return scanner, func() { putSSEScannerBuf64K(scanBuf) }
}

func (s *OpenAIGatewayService) newUpstreamSSEScannerWithBuffer(r io.Reader, scratch []byte) *bufio.Scanner {
	scanner := bufio.NewScanner(r)
	maxLineSize := defaultMaxLineSize
	if s.cfg != nil && s.cfg.Gateway.MaxLineSize > 0 {
		maxLineSize = s.cfg.Gateway.MaxLineSize
	}
	attachSSEScannerBuffer(scanner, scratch, maxLineSize)
	observeOpenAIStreamSilence(scanner, r, nil)
	return scanner
}

// newStreamHeaderWriter 返回幂等的 SSE 响应头写入闭包：首次调用时透传过滤后的
// 上游响应头并写入标准 SSE 头 + 200 状态码，后续调用为 no-op。延迟到首个事件
// 写出前才提交响应头，使上游早期失败仍可改走 failover 或非流式错误响应。
func (s *OpenAIGatewayService) newStreamHeaderWriter(c *gin.Context, upstream http.Header) func() {
	headersWritten := false
	return func() {
		if headersWritten {
			return
		}
		headersWritten = true
		if s.responseHeaderFilter != nil {
			responseheaders.WriteFilteredHeaders(c.Writer.Header(), upstream, s.responseHeaderFilter)
		}
		c.Writer.Header().Set("Content-Type", "text/event-stream")
		c.Writer.Header().Set("Cache-Control", "no-cache")
		c.Writer.Header().Set("Connection", "keep-alive")
		c.Writer.Header().Set("X-Accel-Buffering", "no")
		c.Writer.WriteHeader(http.StatusOK)
	}
}

// readOpenAIUpstreamError 读取上游错误体并把 resp.Body 回卷为可重读的副本
// （下游 handleXxxErrorResponse 需要再次读取），返回原始错误体与脱敏后的
// 上游错误消息。
func (s *OpenAIGatewayService) readOpenAIUpstreamError(resp *http.Response) ([]byte, string) {
	body, message, _ := s.readOpenAIUpstreamErrorWithError(resp)
	return body, message
}

func (s *OpenAIGatewayService) readOpenAIUpstreamErrorWithError(resp *http.Response) ([]byte, string, error) {
	respBody, readErr := s.readUpstreamErrorBodyWithError(resp)
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(respBody))

	upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(respBody))
	upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)
	return respBody, upstreamMsg, readErr
}

// failoverOpenAIUpstreamHTTPError 对 >=400 的上游响应做 failover 判定：命中时
// 记录 ops 事件、执行账号级错误处置并返回 *UpstreamFailoverError；未命中返回
// nil，调用方继续走各自端点格式的非 failover 错误处理链。
func (s *OpenAIGatewayService) failoverOpenAIUpstreamHTTPError(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	resp *http.Response,
	respBody []byte,
	upstreamMsg string,
	upstreamModel string,
	extraBillingModels ...string,
) *UpstreamFailoverError {
	billingModel := upstreamModel
	if len(extraBillingModels) > 0 && strings.TrimSpace(extraBillingModels[0]) != "" {
		billingModel = strings.TrimSpace(extraBillingModels[0])
	}
	if hit, _, _ := detectOpenAICyberPolicy(respBody); hit {
		return nil
	}
	if isClaudeSafeguardForAccount(account, resp.StatusCode, respBody, billingModel, upstreamModel) {
		return nil
	}
	if isOpenAIUpstreamSafetyRefusal(resp.StatusCode, respBody) {
		return nil
	}
	if isDeepSeekSafetyInputBlocked400(account, billingModel, upstreamModel, resp.StatusCode, respBody) {
		return nil
	}
	if IsGlobalIPBlacklistResponse(respBody) {
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID:            opsUpstreamProxyID(account),
			ProxyName:          opsUpstreamProxyName(account),
			Platform:           account.Platform,
			AccountID:          account.ID,
			AccountName:        account.Name,
			UpstreamStatusCode: resp.StatusCode,
			UpstreamRequestID:  resp.Header.Get("x-request-id"),
			Kind:               "http_error",
			Message:            upstreamMsg,
		})
		return newGlobalIPBlacklistFailoverError(resp.StatusCode, resp.Header, respBody)
	}
	shouldFailover := s.shouldFailoverOpenAIUpstreamResponse(account, resp.StatusCode, upstreamMsg, respBody)
	tempUnscheduled := false
	if c != nil && account != nil && account.Platform != PlatformGrok && !shouldFailover && !IsResponseCommitted(c) && s.rateLimitService != nil {
		tempUnscheduled = s.rateLimitService.CheckErrorPolicy(ctx, account, resp.StatusCode, respBody, upstreamModel) == ErrorPolicyTempUnscheduled
		shouldFailover = tempUnscheduled
	}
	if account != nil && account.Platform == PlatformGrok {
		shouldFailover = s.shouldFailoverGrokUpstreamError(resp.StatusCode, respBody)
	}
	if account != nil && account.Platform == PlatformGrok {
		s.handleGrokAccountUpstreamError(ctx, account, resp.StatusCode, resp.Header, respBody)
	}
	if !shouldFailover {
		return nil
	}
	upstreamDetail := ""
	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
		if maxBytes <= 0 {
			maxBytes = 2048
		}
		upstreamDetail = truncateString(string(respBody), maxBytes)
	}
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
		Detail:             upstreamDetail,
	})
	shouldDisable := tempUnscheduled
	if account.Platform != PlatformGrok && !tempUnscheduled {
		shouldDisable = s.handleOpenAIAccountUpstreamError(ctx, account, resp.StatusCode, resp.Header, respBody, upstreamModel)
	}
	return s.newOpenAIAccountFailoverError(
		account,
		resp.StatusCode,
		resp.Header,
		respBody,
		upstreamMsg,
		shouldDisable,
		!shouldDisable && account.IsPoolMode() && (account.IsPoolModeRetryableStatus(resp.StatusCode) || isOpenAITransientProcessingError(resp.StatusCode, upstreamMsg, respBody)),
	)
}

// openAIChatCompletionsTargetURL 解析账号的（非 Grok）Chat Completions 上游端点。
func (s *OpenAIGatewayService) openAIChatCompletionsTargetURL(account *Account) (string, error) {
	baseURL := account.GetOpenAIBaseURL()
	if account.IsCloudflareOpenAI() && strings.TrimSpace(baseURL) == "" {
		return "", fmt.Errorf("invalid cloudflare account id")
	}
	if baseURL == "" {
		baseURL = "https://api.openai.com"
	}
	validatedURL, err := s.validateUpstreamBaseURL(baseURL)
	if err != nil {
		return "", fmt.Errorf("invalid base_url: %w", err)
	}
	return buildOpenAIChatCompletionsURL(validatedURL), nil
}

// resolveCCFallbackTarget 解析两条 CC 回退路径共用的账号凭证与上游端点
// （回退路径仅面向 APIKey 账号，凭证恒为 openai api_key）。
func (s *OpenAIGatewayService) resolveCCFallbackTarget(account *Account) (apiKey string, targetURL string, err error) {
	apiKey = strings.TrimSpace(account.GetOpenAIProtocolAPIKey())
	if apiKey == "" {
		return "", "", fmt.Errorf("account %d missing api_key", account.ID)
	}
	targetURL, err = s.openAIChatCompletionsTargetURL(account)
	if err != nil {
		return "", "", err
	}
	return apiKey, targetURL, nil
}

// sendCCUpstreamRequest 构建并发送 CC 上游请求：分离的上游 context、OpenAI HTTP
// profile、标准头（含流式 Accept 切换）、客户端 header 白名单透传、自定义 UA 与
// 账号级 header 覆写，最后经代理发出。传输层失败（DNS/TCP/TLS，无 HTTP 响应）
// 统一由 handleOpenAIUpstreamTransportError 归一为 failover。
//
// userAgent 为空时保留默认 UA；Grok 的默认 UA 兜底由调用方解析后传入。
func (s *OpenAIGatewayService) sendCCUpstreamRequest(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	targetURL string,
	body []byte,
	stream bool,
	bearerToken string,
	userAgent string,
	grokCacheIdentity string,
) (*http.Response, error) {
	// Account-aware DeepSeek duplicate tool_call_id cleanup runs after account
	// selection and model mapping so neutral aliases mapped to non-DeepSeek
	// models (e.g. Kimi, even under chained mappings) or native DeepSeek accounts
	// never lose repeated multi-turn tool history.
	body = RewriteDeepSeekCallIDsForForwardedAccount(account, body)
	// DeepSeek thinking mode requires reasoning_content on every assistant
	// message that produced reasoning. Cache-backed replay can miss (eviction,
	// other key, item never recorded); fill only the still-empty slots.
	if account.Platform == PlatformDeepseek {
		body = normalizeAndDropOrphanDeepSeekChatMessages(body)
	}
	body = ensureDeepSeekChatReasoningPlaceholders(account, body)
	// AI Studio rejects replayed tool calls without a Gemini thought signature.
	body = ensureGeminiChatThoughtSignatures(account, body)
	body = normalizeDeepSeekChatMaxTokens(account, body)
	body = clampOllamaCloudUpstreamMaxTokens(account, body)
	body = applyOutboundMaxOutputTokensCap(ctx, c, s.settingService, s.billingService, account, body, incompleteProtocolOpenAIChat)
	upstreamCtx, releaseUpstreamCtx := detachUpstreamContext(ctx)
	upstreamReq, err := http.NewRequestWithContext(upstreamCtx, http.MethodPost, targetURL, bytes.NewReader(body))
	releaseUpstreamCtx()
	if err != nil {
		return nil, fmt.Errorf("build upstream request: %w", err)
	}
	// 记录本次实际选择的协议端点，供错误日志和用量日志在没有
	// OpenAIForwardResult（例如 503/传输失败）时使用。每次发送都覆盖，
	// 避免 Gin context 在账号 failover 尝试之间残留旧端点。
	SetActualOpenAIUpstreamEndpoint(c, "/v1/chat/completions")
	upstreamReq = upstreamReq.WithContext(WithHTTPUpstreamProfile(upstreamReq.Context(), HTTPUpstreamProfileOpenAI))
	upstreamReq.Header.Set("Content-Type", "application/json")
	upstreamReq.Header.Set("Authorization", "Bearer "+bearerToken)
	if stream {
		upstreamReq.Header.Set("Accept", "text/event-stream")
	} else {
		upstreamReq.Header.Set("Accept", "application/json")
	}

	// 透传白名单中的客户端 header。详见 openaiCCRawAllowedHeaders 的设计说明。
	for key, values := range c.Request.Header {
		lowerKey := strings.ToLower(key)
		if openaiCCRawAllowedHeaders[lowerKey] {
			for _, v := range values {
				upstreamReq.Header.Add(key, v)
			}
		}
	}
	if isSub2APIUpstreamAccount(account) {
		applyOpenAIAPIKeyOutboundSessionHeaders(c, account, body, "", "", upstreamReq.Header)
	}
	if userAgent != "" {
		upstreamReq.Header.Set("user-agent", userAgent)
	}

	if account.Platform == PlatformGrok {
		if account.IsGrokOAuth() {
			applyGrokCLIHeaders(upstreamReq.Header)
		}
		applyGrokCacheHeaders(upstreamReq.Header, grokCacheIdentity)
	}
	// 账号级请求头覆写：放在所有内置默认头（含 Grok CLI 身份头）之后应用，
	// 使配置值获得除共享传输层强制头之外的最高优先级。
	account.ApplyHeaderOverrides(upstreamReq.Context(), upstreamReq.Header)
	applyOpenCodeSessionHeader(c, account, targetURL, upstreamReq.Header)

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	clientCtx := openAIClientContext(ctx, c)
	resp, err := s.doOpenAIUpstreamWithHeaderCancel(clientCtx, upstreamReq, proxyURL, account)
	if err != nil {
		clearDeepSeekSafetySentBody(c)
		if clientCtx != nil && clientCtx.Err() != nil {
			return nil, err
		}
		return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, err, false)
	}
	if resp.StatusCode == http.StatusBadRequest {
		setDeepSeekSafetySentBody(c, body)
	} else {
		clearDeepSeekSafetySentBody(c)
	}
	if !stream || resp.StatusCode >= http.StatusBadRequest {
		resp.Body = s.openAIBufferedBodyWithCancel(clientCtx, resp.Body)
	}
	return resp, nil
}

// ccStreamScanState 是 scanCCStream 返回的读取状态快照。
type ccStreamScanState struct {
	// Usage 为 include_usage chunk 中最近一次出现的用量（上游可能重复发送，
	// 总是保留最新值）；终态事件中的用量由调用方在 finalize 阶段自行覆盖。
	Usage OpenAIUsage
	// FirstTokenMs 为首个实际输出 chunk（排除 usage-only chunk）的到达时延。
	FirstTokenMs *int
	// SawDone 表示上游发出了 [DONE] 哨兵。
	SawDone bool
	// SawFinalOutput is true once a chunk at or after a non-empty finish_reason
	// reported a positive OutputTokens count (authoritative final usage).
	SawFinalOutput bool
	// NonBillableUpstreamError distinguishes provider errors from broken reads.
	NonBillableUpstreamError bool
	// UpstreamError retains the last provider rejection until a successful terminal.
	UpstreamError []byte
	// Err 为 scanner 读错误或读间隔超时 errAnthropicNativeStreamIdle（客户端
	// context 取消不属于此类，会原样带出）。
	// 非 nil 时调用方必须跳过 finalize 并返回 usage-incomplete 错误，避免
	// 把上游截断伪装成正常收尾。
	Err error
}

// scanCCStream 驱动两条 CC 回退路径共享的 SSE 读循环：提取 data 行、在 [DONE]
// 哨兵处停止、保留最新 usage、记录首 token 时延，并把每个解析成功的 chunk 交给
// emit 回调做各自的协议转换与写出。读错误按既有约定过滤 context 取消类噪声后
// 记入 Warn 日志。
func (s *OpenAIGatewayService) scanCCStream(
	c *gin.Context,
	resp *http.Response,
	logPrefix string,
	requestID string,
	startTime time.Time,
	emit func(*apicompat.ChatCompletionsChunk),
) ccStreamScanState {
	return s.scanCCStreamWithAccount(c, resp, nil, "", logPrefix, requestID, startTime, emit)
}

func (s *OpenAIGatewayService) scanCCStreamWithAccount(
	c *gin.Context,
	resp *http.Response,
	account *Account,
	upstreamModel string,
	logPrefix string,
	requestID string,
	startTime time.Time,
	emit func(*apicompat.ChatCompletionsChunk),
) ccStreamScanState {
	var st ccStreamScanState
	pendingEventType := ""
	sawSuccessfulFinish := false
	guardCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(context.Background(), c)

	// 读间隔上限：上游返回 200 后挂住 SSE（不发数据也不断连）时结束读取，
	// 复用 resolveOpenAIRawChatStreamIntervalTimeout 以避开 DeepSeek 语义静默计时器。
	// 启用行泵 goroutine 时使用非池化 scanner，避免提前退出后把缓冲区还回池引发竞态。
	streamInterval := resolveOpenAIRawChatStreamIntervalTimeout(s.cfg, account, resp.Body)
	var scanner *bufio.Scanner
	if streamInterval <= 0 {
		var releaseScannerBuf func()
		scanner, releaseScannerBuf = s.newUpstreamSSEScannerPooled(resp.Body)
		defer releaseScannerBuf()
	} else {
		scanner = s.newUpstreamSSEScanner(resp.Body)
	}
	streamCacheFiveMinute, streamCacheOneHour, streamCacheBucketsOK := ParseMSHCacheWriteBuckets(resp.Header)

	// handleLine 处理一行上游 SSE；返回 (stop, aborted)：
	// stop=true 表示读到 [DONE] 哨兵或触发余额预授权中止，停止读取；
	// aborted=true 表示因余额预授权中止需立即返回当前 st。
	handleLine := func(line string) (stop bool, aborted bool) {
		if eventType, ok := extractOpenAISSEEventLine(line); ok {
			pendingEventType = eventType
		}
		if strings.TrimSpace(line) == "" {
			pendingEventType = ""
		}
		payload, ok := extractOpenAISSEDataLine(line)
		if !ok {
			return false, false
		}
		payload = strings.TrimSpace(payload)
		if payload == "" {
			return false, false
		}
		if payload == "[DONE]" {
			st.SawDone = true
			return true, false
		}
		// 观察上游 CC chunk 回显的 model / service_tier（计费以回显为准）。
		// CC chunk 无 type 字段，按 untyped payload 观察（上游约束：只有终止
		// 事件与无类型 body 报告实际处理档位）。
		if observer := upstreamResponseModelObserverFromContext(c); observer != nil {
			observer.ObserveOpenAI([]byte(payload), "")
		}
		MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, []byte(payload), requestID)

		root := gjson.Parse(payload)
		chunkHasFinish := false
		root.Get("choices").ForEach(func(_, ch gjson.Result) bool {
			if fr := ch.Get("finish_reason").String(); fr != "" && fr != "error" {
				chunkHasFinish = true
				return false
			}
			return true
		})
		if u := extractCCStreamUsageFromRootWithBuckets(root, streamCacheFiveMinute, streamCacheOneHour, streamCacheBucketsOK); u != nil {
			st.Usage = *u
			if (sawSuccessfulFinish || chunkHasFinish) && u.OutputTokens > 0 {
				st.SawFinalOutput = true
			}
		}
		if openAIExplicitUpstreamError(root, pendingEventType) {
			st.NonBillableUpstreamError = true
			st.UpstreamError = append(st.UpstreamError[:0], payload...)
			return false, false
		}

		var chunk apicompat.ChatCompletionsChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			logger.L().Warn(logPrefix+": failed to parse chat stream chunk",
				zap.Error(err),
				zap.String("request_id", requestID),
			)
			return false, false
		}
		for _, choice := range chunk.Choices {
			if choice.FinishReason != nil && *choice.FinishReason != "" && *choice.FinishReason != "error" {
				st.NonBillableUpstreamError = false
				st.UpstreamError = nil
				sawSuccessfulFinish = true
				break
			}
		}
		if st.NonBillableUpstreamError {
			// Converters otherwise turn even an error finish into a success terminal.
			for i := range chunk.Choices {
				chunk.Choices[i].FinishReason = nil
			}
		}
		if st.FirstTokenMs == nil && !isOpenAIChatUsageOnlyStreamChunk(payload) && chatChunkStartsResponsesOutput(&chunk) {
			ms := int(time.Since(startTime).Milliseconds())
			st.FirstTokenMs = &ms
		}
		emit(&chunk)
		if n := chatChunkOutputBytes(&chunk); n > 0 {
			if topUpErr := streamBalanceGuard.ObserveStreamingOutput(guardCtx, n); topUpErr != nil {
				_ = resp.Body.Close()
				s.reportOpenAIStreamOutputHoldTopUpFailure(c, nil, logPrefix, topUpErr)
				st.NonBillableUpstreamError = false
				st.UpstreamError = nil
				st.Err = wrapStreamOutputHoldTopUpFailure(topUpErr)
				return true, true
			}
		}
		return false, false
	}

	if streamInterval <= 0 {
		for scanner.Scan() {
			stop, aborted := handleLine(scanner.Text())
			if aborted {
				return st
			}
			if stop {
				break
			}
		}
		st.Err = scanner.Err()
	} else {
		pump := newAnthropicNativeLinePump(scanner, streamInterval)
		defer pump.stop()
		for {
			line, rerr := pump.next()
			if rerr != nil {
				if !errors.Is(rerr, io.EOF) {
					st.Err = rerr
				}
				break
			}
			stop, aborted := handleLine(line)
			if aborted {
				return st
			}
			if stop {
				break
			}
		}
	}

	if errors.Is(st.Err, errAnthropicNativeStreamIdle) {
		// 关闭上游连接，解除泵 goroutine 阻塞的读并归还连接池位。
		_ = resp.Body.Close()
		logger.L().Warn(logPrefix+": data interval timeout",
			zap.String("request_id", requestID),
			zap.String("model", upstreamModel),
			zap.Duration("interval", streamInterval),
		)
		if s.rateLimitService != nil && account != nil && c != nil && c.Request != nil {
			s.rateLimitService.HandleStreamTimeout(c.Request.Context(), account, upstreamModel)
		}
	} else if err := st.Err; err != nil {
		if errors.Is(err, errOpenAIUpstreamWaitLimit) && sawSuccessfulFinish && !st.NonBillableUpstreamError {
			st.Err = nil
			return st
		}
		if !isGinClientContextErrorMatch(c, err) && !errors.Is(err, context.DeadlineExceeded) {
			logger.L().Warn(logPrefix+": stream read error",
				zap.Error(err),
				zap.String("request_id", requestID),
			)
		}
		if errors.Is(err, errOpenAIUpstreamWaitLimit) {
			st.NonBillableUpstreamError, st.Err = true, openAIStreamSilenceError(err)
			writeOpenAIStreamSilenceError(c, true)
		}
	}
	return st
}

// openAIParsedErrorPresent reuses fields decoded by the existing compat parser.
func openAIParsedErrorPresent(value any) bool {
	switch value := value.(type) {
	case string:
		return strings.TrimSpace(value) != ""
	case map[string]any:
		return len(value) > 0
	default:
		return false
	}
}

// writeCompatUpstreamStreamError emits one failure, never a synthetic success.
func writeCompatUpstreamStreamError(c *gin.Context, protocol, model string, source []byte) error {
	rawMessage := extractOpenAISSEErrorMessageRaw(source)
	message := sanitizeClientUpstreamErrorMessageForContext(c, rawMessage)
	if IsUpstreamFinancialError(0, source) || upstreamFinancialMessage(rawMessage) {
		source = nil
		message = UpstreamUnavailableMessage
	}
	if message == "" {
		message = "Upstream response failed"
	}
	wire := buildOpenAIResponseFailedSSEForContext(c, "", model, source, message)
	switch protocol {
	case "messages":
		wire = buildAnthropicStreamErrorSSE("api_error", message)
	case "chat":
		wire = buildChatStreamErrorSSE("upstream_error", message)
	}
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	if _, err := fmt.Fprint(c.Writer, wire); err == nil {
		c.Writer.Flush()
	}
	MarkResponseCommitted(c)
	return fmt.Errorf("upstream response failed: %s", sanitizeUpstreamErrorMessage(rawMessage))
}

func (s *OpenAIGatewayService) writeCompatPendingBareError(
	c *gin.Context,
	account *Account,
	protocol string,
	model string,
	clientOutputStarted bool,
	source []byte,
) error {
	rawMessage := extractOpenAISSEErrorMessageRaw(source)
	if isOpenAIStreamDeterministicClientError(source, rawMessage) {
		clientMsg := s.sanitizeOpenAICompatClientErrorMessage(c, account, rawMessage)
		MarkOpsRequestScopedError(c, openAIUpstreamClientErrorFallbackType)
		setOpsUpstreamError(c, http.StatusBadRequest, clientMsg, "")
		MarkResponseCommitted(c)
		if !clientOutputStarted && c != nil && c.Writer != nil && !c.Writer.Written() {
			switch protocol {
			case "messages":
				writeAnthropicError(c, http.StatusBadRequest, openAIUpstreamClientErrorFallbackType, clientMsg)
			case "chat":
				writeChatCompletionsError(c, http.StatusBadRequest, openAIUpstreamClientErrorFallbackType, clientMsg)
			}
			return fmt.Errorf("upstream response failed: %s", clientMsg)
		}
		if c != nil && c.Writer != nil {
			wire := buildOpenAIResponseFailedSSEForContext(c, "", model, source, clientMsg)
			switch protocol {
			case "messages":
				wire = buildAnthropicStreamErrorSSE(openAIUpstreamClientErrorFallbackType, clientMsg)
			case "chat":
				wire = buildChatStreamErrorSSE(openAIUpstreamClientErrorFallbackType, clientMsg)
			}
			c.Writer.Header().Set("Content-Type", "text/event-stream")
			if _, err := fmt.Fprint(c.Writer, wire); err == nil {
				c.Writer.Flush()
			}
		}
		return fmt.Errorf("upstream response failed: %s", clientMsg)
	}
	return writeCompatUpstreamStreamError(c, protocol, model, source)
}

// logCCStreamMissingDoneSentinel 记录"上游未发 [DONE] 哨兵即结束"的 debug 日志。
func logCCStreamMissingDoneSentinel(logPrefix, requestID string) {
	logger.L().Debug(logPrefix+": upstream stream ended without done sentinel",
		zap.String("request_id", requestID),
	)
}

// readCCUpstreamJSONResponse retains usage on provider rejection so callers can
// settle it without inventing a successful response. Local read/parse failures
// still return nil; provider errors return the parsed result alongside the error.
func (s *OpenAIGatewayService) readCCUpstreamJSONResponse(
	c *gin.Context,
	resp *http.Response,
	writeError compatErrorWriter,
) (*apicompat.ChatCompletionsResponse, OpenAIUsage, bool, error) {
	respBody, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, openAITooLargeError)
	if err != nil {
		if errors.Is(err, errOpenAIUpstreamWaitLimit) {
			writeOpenAIStreamSilenceError(c, false)
			return nil, s.openAIStreamSilenceUsage(respBody), false, openAIStreamSilenceError(err)
		}
		if !errors.Is(err, ErrUpstreamResponseBodyTooLarge) {
			writeError(c, http.StatusBadGateway, "api_error", "Failed to read upstream response")
		}
		return nil, OpenAIUsage{}, false, fmt.Errorf("read upstream body: %w", err)
	}

	var ccResp apicompat.ChatCompletionsResponse
	if err := json.Unmarshal(respBody, &ccResp); err != nil {
		writeError(c, http.StatusBadGateway, "api_error", "Failed to parse upstream response")
		return nil, OpenAIUsage{}, false, fmt.Errorf("parse chat completions response: %w", err)
	}
	// 观察上游 CC JSON 回显的 model / service_tier（计费以回显为准）。
	// CC JSON 无 type 字段，按 untyped payload 观察（上游约束）。
	if observer := upstreamResponseModelObserverFromContext(c); observer != nil {
		observer.ObserveOpenAI(respBody, "")
	}
	MarkOpenAIUpstreamSafetyEvent(c, resp.StatusCode, respBody, resp.Header.Get("x-request-id"))

	usage := OpenAIUsage{}
	if parsed, ok := extractOpenAIChatUsageFromJSONBytes(InjectChatCompletionCacheCreation(respBody, resp.Header)); ok {
		usage = parsed
	}
	// Inspect the original envelope before conversion drops explicit failure markers.
	root := gjson.ParseBytes(respBody)
	if openAIBufferedUpstreamError(root, "") || len(ccResp.Choices) == 0 &&
		(strings.EqualFold(root.Get("error.code").String(), "cyber_policy") ||
			strings.EqualFold(root.Get("response.error.code").String(), "cyber_policy")) {
		message := extractOpenAISSEErrorMessageRaw(respBody)
		status, errType, _, clientMessage := WrapUpstreamErrorForClientWithContext(c, openAIStreamFailureStatus(respBody, message), respBody)
		writeError(c, status, errType, clientMessage)
		// The response is complete. Mark it committed and return the error in the
		// form the handlers recognise as already communicated, or their fallback
		// appends a second error after this JSON body.
		MarkResponseCommitted(c)
		return &ccResp, usage, openAIExplicitUpstreamError(root, ""), fmt.Errorf("upstream response failed: %s", sanitizeUpstreamErrorMessage(message))
	}
	return &ccResp, usage, false, nil
}

// writeOpenAIResponsesFallbackError 以 /v1/responses 回退路径的既有错误格式回写
// （裸 error 对象；不调用 MarkResponseCommitted，与原内联写法保持一致）。
func writeOpenAIResponsesFallbackError(c *gin.Context, statusCode int, errType, message string) {
	c.JSON(statusCode, gin.H{
		"error": gin.H{
			"type":    errType,
			"message": ClientUpstreamErrorMessageForContext(c, message),
		},
	})
}
