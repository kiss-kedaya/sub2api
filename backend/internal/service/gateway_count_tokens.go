package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"

	"github.com/gin-gonic/gin"
)

const (
	defaultCountTokensExchangeTimeout  = 60 * time.Second
	maxCountTokensExchangeTimeout      = 5 * time.Minute
	defaultCountTokensRateLimitHold    = 30 * time.Second
	minCountTokensRateLimitHold        = 15 * time.Second
	maxCountTokensRateLimitHold        = 60 * time.Second
	maxCountTokensRateLimitGuardStates = 1024
	countTokensFastScanThresholdBytes  = 256 << 10
)

// countTokensRateLimitGuard tracks short per-account in-memory cooldowns
// strictly for /v1/messages/count_tokens fallback modes so high-frequency token
// counting probes do not hammer rate-limited upstreams on every request. It
// never modifies account schedulability, circuit breakers, or /v1/messages.
type countTokensRateLimitGuard struct {
	mu       sync.Mutex
	cooldown map[int64]time.Time
	count    atomic.Int32
	now      func() time.Time
}

func (g *countTokensRateLimitGuard) currentTime() time.Time {
	if g != nil && g.now != nil {
		return g.now()
	}
	return time.Now()
}

func (g *countTokensRateLimitGuard) isCoolingDown(accountID int64) bool {
	if g == nil || accountID <= 0 || g.count.Load() == 0 {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.cooldown) == 0 {
		return false
	}
	until, ok := g.cooldown[accountID]
	if !ok {
		return false
	}
	if !g.currentTime().Before(until) {
		delete(g.cooldown, accountID)
		g.count.Store(int32(len(g.cooldown)))
		return false
	}
	return true
}

func (g *countTokensRateLimitGuard) noteRateLimited(accountID int64, headers http.Header) time.Duration {
	if g == nil || accountID <= 0 {
		return 0
	}
	now := g.currentTime()
	dur := parseCountTokensRetryAfter(headers, now)
	until := now.Add(dur)

	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cooldown == nil {
		g.cooldown = make(map[int64]time.Time)
	}
	if prev, exists := g.cooldown[accountID]; exists {
		if until.After(prev) {
			g.cooldown[accountID] = until
			return dur
		}
		if prev.After(now) {
			return prev.Sub(now)
		}
		g.cooldown[accountID] = until
		return dur
	}
	if len(g.cooldown) >= maxCountTokensRateLimitGuardStates {
		for id, exp := range g.cooldown {
			if !now.Before(exp) {
				delete(g.cooldown, id)
			}
		}
		if len(g.cooldown) >= maxCountTokensRateLimitGuardStates {
			var evictID int64
			var earliest time.Time
			first := true
			for id, exp := range g.cooldown {
				if first || exp.Before(earliest) {
					evictID = id
					earliest = exp
					first = false
				}
			}
			if !first {
				delete(g.cooldown, evictID)
			}
		}
	}
	g.cooldown[accountID] = until
	g.count.Store(int32(len(g.cooldown)))
	return dur
}

func (g *countTokensRateLimitGuard) clear(accountID int64) {
	if g == nil || accountID <= 0 || g.count.Load() == 0 {
		return
	}
	g.mu.Lock()
	if len(g.cooldown) > 0 {
		delete(g.cooldown, accountID)
		g.count.Store(int32(len(g.cooldown)))
	}
	g.mu.Unlock()
}

// parseCountTokensRetryAfter parses only HTTP Retry-After headers (never body)
// and clamps to [15s, 60s], defaulting to 30s.
func parseCountTokensRetryAfter(headers http.Header, now time.Time) time.Duration {
	if headers == nil {
		return defaultCountTokensRateLimitHold
	}
	raw := strings.TrimSpace(headers.Get("Retry-After"))
	if raw == "" {
		return defaultCountTokensRateLimitHold
	}
	var dur time.Duration
	if secs, err := strconv.Atoi(raw); err == nil {
		if secs <= 0 {
			return defaultCountTokensRateLimitHold
		}
		if secs >= int(maxCountTokensRateLimitHold/time.Second) {
			return maxCountTokensRateLimitHold
		}
		dur = time.Duration(secs) * time.Second
	} else if errors.Is(err, strconv.ErrRange) {
		if strings.HasPrefix(raw, "-") {
			return defaultCountTokensRateLimitHold
		}
		return maxCountTokensRateLimitHold
	} else if retryAt, err := http.ParseTime(raw); err == nil {
		dur = retryAt.Sub(now)
		if dur <= 0 {
			return defaultCountTokensRateLimitHold
		}
	} else {
		return defaultCountTokensRateLimitHold
	}
	if dur < minCountTokensRateLimitHold {
		return minCountTokensRateLimitHold
	}
	if dur > maxCountTokensRateLimitHold {
		return maxCountTokensRateLimitHold
	}
	return dur
}

// estimateAnthropicCountTokensFallback estimates input tokens locally. For large
// or base64-bearing payloads it relies solely on the single-pass zero-decode
// Anthropic scanner to avoid multi-megabyte JSON decode amplification; for small
// payloads it takes the max of the tiktoken estimator and the single-pass scanner
// so exotic blocks (document, thinking, web_search_tool_result) never collapse.
func estimateAnthropicCountTokensFallback(body []byte) int {
	est := estimateRequestInputTokensForProtocol(body, incompleteProtocolAnthropic)
	if len(body) <= countTokensFastScanThresholdBytes && !bytes.Contains(body, []byte(`"base64"`)) {
		if tiktokenEst, err := EstimateAnthropicCountTokens(body); err == nil && tiktokenEst > est {
			est = tiktokenEst
		}
	}
	if est < openAIInputTokensFallbackMinimum {
		return openAIInputTokensFallbackMinimum
	}
	return est
}

func (s *GatewayService) writeCountTokensRateLimitFallback(
	c *gin.Context,
	account *Account,
	rawBody []byte,
	mode string,
	reason string,
	cooldown time.Duration,
) {
	accountID := int64(0)
	if account != nil {
		accountID = account.ID
	}
	switch mode {
	case CountTokensRateLimitFallbackReturn404:
		logger.L().Debug("count_tokens: fallback 404 on upstream rate limit",
			zap.Int64("account_id", accountID),
			zap.String("mode", mode),
			zap.String("reason", reason),
			zap.Duration("cooldown", cooldown),
		)
		s.countTokensError(c, http.StatusNotFound, "not_found_error", "count_tokens endpoint is temporarily rate limited by upstream")
	case CountTokensRateLimitFallbackLocalEstimate, CountTokensRateLimitFallbackLocalOnly:
		estimated := estimateAnthropicCountTokensFallback(rawBody)
		logger.L().Debug("count_tokens: local estimate fallback",
			zap.Int64("account_id", accountID),
			zap.String("mode", mode),
			zap.String("reason", reason),
			zap.Duration("cooldown", cooldown),
			zap.Int("estimated_input_tokens", estimated),
		)
		c.JSON(http.StatusOK, gin.H{"input_tokens": estimated})
	}
}

// withCountTokensExchangeTimeout bounds the full upstream exchange (headers + body read)
// for non-streaming token-counting requests so a stalled upstream body cannot pin an
// API-key concurrency slot indefinitely, and marks the context to skip account
// circuit-breaker sampling so unbilled token-count probes cannot trip shared accounts.
func withCountTokensExchangeTimeout(ctx context.Context, cfg *config.Config) (context.Context, context.CancelFunc) {
	timeout := defaultCountTokensExchangeTimeout
	if cfg != nil && cfg.Gateway.ResponseHeaderTimeout > 0 {
		configured := time.Duration(cfg.Gateway.ResponseHeaderTimeout) * time.Second
		if configured < maxCountTokensExchangeTimeout {
			timeout = configured
		} else {
			timeout = maxCountTokensExchangeTimeout
		}
	}
	ctx = context.WithValue(ctx, ctxkey.SkipAccountCircuitBreaker, true)
	return context.WithTimeout(ctx, timeout)
}

// ForwardCountTokens 转发 count_tokens 请求到上游 API
// 特点：不记录使用量、仅支持非流式响应
func (s *GatewayService) ForwardCountTokens(ctx context.Context, c *gin.Context, account *Account, parsed *ParsedRequest) error {
	if parsed == nil {
		s.countTokensError(c, http.StatusBadRequest, "invalid_request_error", "Request body is empty")
		return fmt.Errorf("parse request: empty request")
	}
	if account == nil {
		s.countTokensError(c, http.StatusServiceUnavailable, "api_error", "No available accounts")
		return fmt.Errorf("count_tokens: missing account")
	}
	// Antigravity / Gemini 账户不支持 Anthropic count_tokens，返回 404 让客户端 fallback 到本地估算。
	// 返回 nil 避免 handler 层记录为错误，也不设置 ops 上游错误上下文。
	if account.Platform == PlatformAntigravity || account.Platform == PlatformGemini {
		s.countTokensError(c, http.StatusNotFound, "not_found_error", "count_tokens endpoint is not supported for this platform")
		return nil
	}

	rawClientBody := parsed.Body.Bytes()
	fallbackMode := account.GetCountTokensRateLimitFallbackMode()
	if fallbackMode == CountTokensRateLimitFallbackLocalOnly {
		s.writeCountTokensRateLimitFallback(c, account, rawClientBody, fallbackMode, "local_only", 0)
		return nil
	}
	if (fallbackMode == CountTokensRateLimitFallbackLocalEstimate || fallbackMode == CountTokensRateLimitFallbackReturn404) &&
		s.countTokensRateLimit.isCoolingDown(account.ID) {
		s.writeCountTokensRateLimitFallback(c, account, rawClientBody, fallbackMode, "cooldown", 0)
		return nil
	}

	if account != nil && account.IsAnthropicAPIKeyPassthroughEnabled() {
		passthroughBody := rawClientBody
		if reqModel := parsed.Model; reqModel != "" {
			if mappedModel := account.GetMappedModel(reqModel); mappedModel != reqModel {
				passthroughBody = s.replaceModelInBody(passthroughBody, mappedModel)
				logger.LegacyPrintf("service.gateway", "CountTokens passthrough model mapping: %s -> %s (account: %s)", reqModel, mappedModel, account.Name)
			}
		}
		return s.forwardCountTokensAnthropicAPIKeyPassthrough(ctx, c, account, passthroughBody, rawClientBody, fallbackMode)
	}

	// Bedrock 不支持 count_tokens 端点
	if account.IsBedrock() {
		s.countTokensError(c, http.StatusNotFound, "not_found_error", "count_tokens endpoint is not supported for Bedrock")
		return nil
	}

	// Anthropic Vertex service_account 账号的 /v1/messages 有专属 Vertex builder，但
	// count_tokens 没有：继续执行会把 Google access token 当 x-api-key 发往
	// api.anthropic.com，401 后 HandleUpstreamError 还会永久禁用账号。
	// 返回标准 404 not_found_error 让客户端回落本地估算；限定 PlatformAnthropic 避免影响 Gemini SA。
	if account.Platform == PlatformAnthropic && account.IsVertexServiceAccount() {
		s.countTokensError(c, http.StatusNotFound, "not_found_error", "count_tokens endpoint is not supported for this platform")
		return nil
	}

	body := parsed.Body.Bytes()
	replaceBody := func(next []byte) error {
		if err := parsed.ReplaceBody(next); err != nil {
			return fmt.Errorf("rewrite count_tokens body: %w", err)
		}
		body = parsed.Body.Bytes()
		return nil
	}
	reqModel := parsed.Model

	// Pre-filter: strip empty text blocks to prevent upstream 400.
	if err := replaceBody(StripEmptyTextBlocks(body)); err != nil {
		return err
	}

	isClaudeCodeCT := IsClaudeCodeClient(ctx) || isClaudeCodeClient(c.GetHeader("User-Agent"), parsed.MetadataUserID)
	shouldMimicClaudeCode := account.IsOAuth() && !isClaudeCodeCT

	if shouldMimicClaudeCode {
		var normalizedBody []byte
		normalizedBody, reqModel = normalizeClaudeOAuthRequestBody(body, reqModel, claudeOAuthNormalizeOptions{})
		if err := replaceBody(normalizedBody); err != nil {
			return err
		}

		if err := replaceBody(s.rewriteMessageCacheControlIfEnabled(ctx, body)); err != nil {
			return err
		}
		if rw := buildToolNameRewriteFromBody(body); rw != nil {
			if err := replaceBody(applyToolNameRewriteToBody(body, rw)); err != nil {
				return err
			}
		} else {
			if err := replaceBody(applyToolsLastCacheBreakpoint(body)); err != nil {
				return err
			}
		}

		// 4 块上限的兜底：其余四条出口都在自己的转发路径上调过一次，只有这里没有。
		// 不再剥离客户端 system 断点之后，「客户端 system + 客户端 messages +
		// 上面刚注入的 tools[-1]」可以直接顶到 5 块，而上游对超限是 400。
		if err := replaceBody(enforceCacheControlLimit(body)); err != nil {
			return err
		}
	}

	// 应用模型映射：
	// - APIKey 账号：使用账号级别的显式映射（如果配置），否则透传原始模型名
	// - OAuth/SetupToken 账号：使用 Anthropic 标准映射（短ID → 长ID）
	if reqModel != "" {
		mappedModel := reqModel
		mappingSource := ""
		if account.Type == AccountTypeAPIKey {
			mappedModel = account.GetMappedModel(reqModel)
			if mappedModel != reqModel {
				mappingSource = "account"
			}
		}
		if mappingSource == "" && account.Platform == PlatformAnthropic && account.Type != AccountTypeAPIKey {
			normalized := claude.NormalizeModelID(reqModel)
			if normalized != reqModel {
				mappedModel = normalized
				mappingSource = "prefix"
			}
		}
		if mappedModel != reqModel {
			originalReqModel := reqModel
			if err := replaceBody(s.replaceModelInBody(body, mappedModel)); err != nil {
				return err
			}
			reqModel = mappedModel
			parsed.Model = mappedModel
			logger.LegacyPrintf("service.gateway", "CountTokens model mapping applied: %s -> %s (account: %s, source=%s)", originalReqModel, mappedModel, account.Name, mappingSource)
		}
	}

	// 获取凭证
	token, tokenType, err := s.GetAccessToken(ctx, account)
	if err != nil {
		s.countTokensError(c, http.StatusBadGateway, "upstream_error", "Failed to get access token")
		return err
	}

	// 构建上游请求（为整次非流式 count_tokens 交互绑定总超时，覆盖响应体读取）
	exchangeCtx, cancelExchange := withCountTokensExchangeTimeout(ctx, s.cfg)
	defer cancelExchange()

	// 获取代理URL（自定义 base URL 模式下，proxy 通过 buildCustomRelayURL 作为查询参数传递）
	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		if !account.IsCustomBaseURLEnabled() || account.GetCustomBaseURL() == "" {
			proxyURL = account.Proxy.URL()
		}
	}
	tlsProfile := s.tlsFPProfileService.ResolveTLSProfile(account)

	// 构建并发送上游请求（并发 token 轮换导致 401 时重试一次）
	var acceptedWireBody []byte
	var resp *http.Response
	for retriedRotatedToken := false; ; {
		upstreamReq, wireBody, err := s.buildCountTokensRequest(exchangeCtx, c, account, body, token, tokenType, reqModel, shouldMimicClaudeCode)
		if err != nil {
			s.countTokensError(c, http.StatusInternalServerError, "api_error", "Failed to build request")
			return err
		}
		// 先记录首发 wire body；如果后面进入 400 retry，retry 会基于未签名的逻辑 body 重新构建。
		acceptedWireBody = wireBody

		upstreamReq = applySelfOperatedAccountOutboundGuard(upstreamReq, account)
		resp, err = s.httpUpstream.DoWithTLS(upstreamReq, proxyURL, account.ID, account.Concurrency, tlsProfile)
		if err != nil {
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			setOpsUpstreamError(c, 0, sanitizeUpstreamErrorMessage(err.Error()), "")
			s.countTokensError(c, http.StatusBadGateway, "upstream_error", "Request failed")
			return fmt.Errorf("upstream request failed: %w", err)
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

	// 读取响应体
	countTokensTooLarge := func(c *gin.Context) {
		s.countTokensError(c, http.StatusBadGateway, "upstream_error", "Upstream response too large")
	}
	respBody, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, countTokensTooLarge)
	_ = resp.Body.Close()
	if err != nil {
		if !errors.Is(err, ErrUpstreamResponseBodyTooLarge) {
			s.countTokensError(c, http.StatusBadGateway, "upstream_error", "Failed to read response")
		}
		return err
	}

	// 检测 thinking block 签名错误（400）并重试一次（过滤 thinking blocks）
	if resp.StatusCode == 400 && s.shouldRectifySignatureError(ctx, account, respBody, reqModel) {
		logger.LegacyPrintf("service.gateway", "Account %d: detected thinking block signature error on count_tokens, retrying with filtered thinking blocks", account.ID)

		filteredBody := FilterThinkingBlocksForRetry(body, reqModel)
		retryReq, retryWireBody, buildErr := s.buildCountTokensRequest(exchangeCtx, c, account, filteredBody, token, tokenType, reqModel, shouldMimicClaudeCode)
		if buildErr == nil {
			retryReq = applySelfOperatedAccountOutboundGuard(retryReq, account)
			retryResp, retryErr := s.httpUpstream.DoWithTLS(retryReq, proxyURL, account.ID, account.Concurrency, tlsProfile)
			if retryErr == nil {
				if retryResp.StatusCode < 400 {
					// count_tokens 签名重试成功后记录最终 wire body，错误响应仍保留原 body 便于后续处理。
					acceptedWireBody = retryWireBody
				}
				resp = retryResp
				respBody, err = ReadUpstreamResponseBody(resp.Body, s.cfg, c, countTokensTooLarge)
				_ = resp.Body.Close()
				if err != nil {
					if !errors.Is(err, ErrUpstreamResponseBodyTooLarge) {
						s.countTokensError(c, http.StatusBadGateway, "upstream_error", "Failed to read response")
					}
					return err
				}
			} else if retryResp != nil && retryResp.Body != nil {
				_ = retryResp.Body.Close()
			}
		}
	}

	if resp.StatusCode < 400 && !bytes.Equal(acceptedWireBody, body) {
		// count_tokens 成功后再同步最终 wire body，避免 retry 从已签名 body 派生。
		if err := replaceBody(acceptedWireBody); err != nil {
			return err
		}
	}

	// 处理错误响应
	if resp.StatusCode >= 400 {
		if resp.StatusCode == http.StatusTooManyRequests &&
			(fallbackMode == CountTokensRateLimitFallbackLocalEstimate || fallbackMode == CountTokensRateLimitFallbackReturn404) &&
			!IsUpstreamFinancialError(resp.StatusCode, respBody) {
			cooldown := s.countTokensRateLimit.noteRateLimited(account.ID, resp.Header)
			s.writeCountTokensRateLimitFallback(c, account, rawClientBody, fallbackMode, "upstream_429", cooldown)
			return nil
		}
		upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(respBody))
		upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)

		// 中转站不支持 count_tokens 端点时（404），返回 404 让客户端 fallback 到本地估算，
		// 避免把正常的不支持端点记作 ops 上游错误或误伤账号调度状态。
		if isCountTokensUnsupported404(resp.StatusCode, respBody) {
			logger.LegacyPrintf("service.gateway",
				"[count_tokens] Upstream does not support count_tokens (404), returning 404: account=%d name=%s msg=%s",
				account.ID, account.Name, truncateString(upstreamMsg, 512))
			s.countTokensError(c, http.StatusNotFound, "not_found_error", "count_tokens endpoint is not supported by upstream")
			return nil
		}

		// Do NOT call rateLimitService.HandleUpstreamError here: unbilled
		// count_tokens probes must never cool down or disable shared pool
		// accounts and disrupt paid generation traffic.
		upstreamDetail := ""
		if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
			maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
			if maxBytes <= 0 {
				maxBytes = 2048
			}
			upstreamDetail = truncateString(string(respBody), maxBytes)
		}
		setOpsUpstreamError(c, resp.StatusCode, upstreamMsg, upstreamDetail)

		// 记录上游错误摘要便于排障（不回显请求内容）
		if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
			logger.LegacyPrintf("service.gateway",
				"count_tokens upstream error %d (account=%d platform=%s type=%s): %s",
				resp.StatusCode,
				account.ID,
				account.Platform,
				account.Type,
				truncateForLog(respBody, s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes),
			)
		}

		// 返回错误响应（对请求级 400 保留经隐私清洗的上游 JSON 详情）
		errMsg := "Upstream request failed"
		switch resp.StatusCode {
		case 429:
			errMsg = "Rate limit exceeded"
		case 529:
			errMsg = "Service overloaded"
		}
		s.countTokensUpstreamError(c, account, resp.StatusCode, respBody, errMsg)
		if upstreamMsg == "" {
			return fmt.Errorf("upstream error: %d", resp.StatusCode)
		}
		return fmt.Errorf("upstream error: %d message=%s", resp.StatusCode, upstreamMsg)
	}

	// 透传成功响应
	if fallbackMode == CountTokensRateLimitFallbackLocalEstimate || fallbackMode == CountTokensRateLimitFallbackReturn404 {
		s.countTokensRateLimit.clear(account.ID)
	}
	c.Data(resp.StatusCode, "application/json", respBody)
	return nil
}

func (s *GatewayService) forwardCountTokensAnthropicAPIKeyPassthrough(ctx context.Context, c *gin.Context, account *Account, body, rawClientBody []byte, fallbackMode string) error {
	token, tokenType, err := s.GetAccessToken(ctx, account)
	if err != nil {
		s.countTokensError(c, http.StatusBadGateway, "upstream_error", "Failed to get access token")
		return err
	}
	if tokenType != "apikey" {
		s.countTokensError(c, http.StatusBadGateway, "upstream_error", "Invalid account token type")
		return fmt.Errorf("anthropic api key passthrough requires apikey token, got: %s", tokenType)
	}

	exchangeCtx, cancelExchange := withCountTokensExchangeTimeout(ctx, s.cfg)
	defer cancelExchange()
	upstreamReq, err := s.buildCountTokensRequestAnthropicAPIKeyPassthrough(exchangeCtx, c, account, body, token)
	if err != nil {
		s.countTokensError(c, http.StatusInternalServerError, "api_error", "Failed to build request")
		return err
	}

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}

	upstreamReq = applySelfOperatedAccountOutboundGuard(upstreamReq, account)
	upstreamReq = upstreamReq.WithContext(WithHTTPUpstreamRequestGzipDisabled(upstreamReq.Context()))
	resp, err := s.httpUpstream.DoWithTLS(upstreamReq, proxyURL, account.ID, account.Concurrency, s.tlsFPProfileService.ResolveTLSProfile(account))
	if err != nil {
		setOpsUpstreamError(c, 0, sanitizeUpstreamErrorMessage(err.Error()), "")
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID:            opsUpstreamProxyID(account),
			ProxyName:          opsUpstreamProxyName(account),
			Platform:           account.Platform,
			AccountID:          account.ID,
			AccountName:        account.Name,
			UpstreamStatusCode: 0,
			UpstreamURL:        safeUpstreamURL(upstreamReq.URL.String()),
			Passthrough:        true,
			Kind:               "request_error",
			Message:            sanitizeUpstreamErrorMessage(err.Error()),
		})
		s.countTokensError(c, http.StatusBadGateway, "upstream_error", "Request failed")
		return fmt.Errorf("upstream request failed: %w", err)
	}

	countTokensTooLarge := func(c *gin.Context) {
		s.countTokensError(c, http.StatusBadGateway, "upstream_error", "Upstream response too large")
	}
	respBody, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, countTokensTooLarge)
	_ = resp.Body.Close()
	if err != nil {
		if !errors.Is(err, ErrUpstreamResponseBodyTooLarge) {
			s.countTokensError(c, http.StatusBadGateway, "upstream_error", "Failed to read response")
		}
		return err
	}

	if resp.StatusCode >= 400 {
		if resp.StatusCode == http.StatusTooManyRequests &&
			(fallbackMode == CountTokensRateLimitFallbackLocalEstimate || fallbackMode == CountTokensRateLimitFallbackReturn404) &&
			!IsUpstreamFinancialError(resp.StatusCode, respBody) {
			cooldown := s.countTokensRateLimit.noteRateLimited(account.ID, resp.Header)
			s.writeCountTokensRateLimitFallback(c, account, rawClientBody, fallbackMode, "upstream_429", cooldown)
			return nil
		}
		defer GuardUpstreamFinancialError(c, resp.StatusCode, respBody)()
		upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(respBody))
		upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)

		// 中转站不支持 count_tokens 端点时（404），先返回 404 让客户端 fallback 到本地估算，
		// 不调用 HandleUpstreamError 以避免触发 404 临时不可调度规则误伤账号。
		// 仅在错误消息明确指向 count_tokens endpoint 不存在时生效，避免误吞其他 404（如错误 base_url）。
		// 返回 nil 避免 handler 层记录为错误，也不设置 ops 上游错误上下文。
		if isCountTokensUnsupported404(resp.StatusCode, respBody) {
			logger.LegacyPrintf("service.gateway",
				"[count_tokens] Upstream does not support count_tokens (404), returning 404: account=%d name=%s msg=%s",
				account.ID, account.Name, truncateString(upstreamMsg, 512))
			s.countTokensError(c, http.StatusNotFound, "not_found_error", "count_tokens endpoint is not supported by upstream")
			return nil
		}

		// Do NOT call rateLimitService.HandleUpstreamError here: unbilled
		// count_tokens probes must never poison shared account cooldown or
		// error state for paid requests.

		upstreamDetail := ""
		if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
			maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
			if maxBytes <= 0 {
				maxBytes = 2048
			}
			upstreamDetail = truncateString(string(respBody), maxBytes)
		}
		setOpsUpstreamError(c, resp.StatusCode, upstreamMsg, upstreamDetail)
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
			Kind:               "http_error",
			Message:            upstreamMsg,
			Detail:             upstreamDetail,
		})

		if resp.StatusCode == http.StatusBadRequest {
			if ruleStatus, errType, ruleMsg, matched := applyErrorPassthroughRule(c, account.Platform, resp.StatusCode, respBody, resp.StatusCode, "upstream_error", "Upstream request failed"); matched {
				s.countTokensError(c, ruleStatus, errType, ruleMsg)
				if upstreamMsg == "" {
					return fmt.Errorf("upstream error: %d", resp.StatusCode)
				}
				return fmt.Errorf("upstream error: %d message=%s", resp.StatusCode, upstreamMsg)
			}
		}

		if canPassthroughRawAnthropicError(c, account, resp.StatusCode, respBody) &&
			(resp.StatusCode != http.StatusBadRequest || (!isCountTokensAccountLevel400(account, respBody) && !s.shouldRetryUpstreamError(account, resp.StatusCode))) {
			copySafeRetryAfterHeader(c, resp.Header)
			s.WriteAnthropicPassthroughErrorHeaders(c, c.Writer.Header(), resp.Header)
			contentType := ResolvePassthroughJSONContentType(resp.Header)
			c.Data(resp.StatusCode, contentType, sanitizeClientUpstreamErrorBodyForContext(c, resp.StatusCode, respBody))
			if upstreamMsg == "" {
				return fmt.Errorf("upstream error: %d", resp.StatusCode)
			}
			return fmt.Errorf("upstream error: %d message=%s", resp.StatusCode, upstreamMsg)
		}

		errMsg := "Upstream request failed"
		switch resp.StatusCode {
		case 429:
			errMsg = "Rate limit exceeded"
		case 529:
			errMsg = "Service overloaded"
		}
		s.countTokensUpstreamError(c, account, resp.StatusCode, respBody, errMsg)
		if upstreamMsg == "" {
			return fmt.Errorf("upstream error: %d", resp.StatusCode)
		}
		return fmt.Errorf("upstream error: %d message=%s", resp.StatusCode, upstreamMsg)
	}

	if fallbackMode == CountTokensRateLimitFallbackLocalEstimate || fallbackMode == CountTokensRateLimitFallbackReturn404 {
		s.countTokensRateLimit.clear(account.ID)
	}
	writeAnthropicPassthroughResponseHeadersForContext(c, c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if contentType == "" {
		contentType = "application/json"
	}
	c.Data(resp.StatusCode, contentType, respBody)
	return nil
}

func (s *GatewayService) buildCountTokensRequestAnthropicAPIKeyPassthrough(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	token string,
) (*http.Request, error) {
	targetURL := claudeAPICountTokensURL
	baseURL := account.GetBaseURL()
	if baseURL != "" {
		validatedURL, err := s.validateUpstreamBaseURL(baseURL)
		if err != nil {
			return nil, err
		}
		targetURL = buildAnthropicCountTokensURL(validatedURL)
	}
	body = sanitizeCountTokensRequestBody(body)

	// Claude 5.x thinking 改写受「请求整流器」开关控制，默认关闭即原样透传。
	if s.settingService.IsAnthropicThinkingRewriteEnabled(ctx) {
		body = s.settingService.RewriteAnthropicThinkingForModel(ctx, body, gjson.GetBytes(body, "model").String())
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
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

	req.Header.Del("authorization")
	req.Header.Del("x-api-key")
	req.Header.Del("x-goog-api-key")
	req.Header.Del("cookie")
	// Ollama Cloud Anthropic 兼容端点按实际 base_url 强制 Bearer（同上方
	// targetURL 的 base 取值），其余保持 extra/default 行为。
	setAnthropicAPIKeyAuthHeader(req.Header, account, token, account.GetBaseURL())

	if req.Header.Get("content-type") == "" {
		req.Header.Set("content-type", "application/json")
	}
	if req.Header.Get("anthropic-version") == "" {
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	if c != nil && c.Request != nil {
		copyAnthropicSigSelfHeader(req.Header, c.Request.Header)
		copyEndUserIDHeader(req.Header, c.Request.Header)
	}

	// 账号级请求头覆写（最终生效，覆盖上面所有来源的同名头）
	account.ApplyHeaderOverrides(req.Context(), req.Header)

	return req, nil
}

// buildCountTokensRequest 构建 count_tokens 上游请求
func (s *GatewayService) buildCountTokensRequest(ctx context.Context, c *gin.Context, account *Account, body []byte, token, tokenType, modelID string, mimicClaudeCode bool) (*http.Request, []byte, error) {
	body = stripDeferredToolCacheControlCtx(c, body)
	// 确定目标 URL
	targetURL := claudeAPICountTokensURL
	if account.Type == AccountTypeAPIKey {
		baseURL := account.GetBaseURL()
		if baseURL != "" {
			validatedURL, err := s.validateUpstreamBaseURL(baseURL)
			if err != nil {
				return nil, nil, err
			}
			targetURL = buildAnthropicCountTokensURL(validatedURL)
		}
	} else if account.IsCustomBaseURLEnabled() {
		customURL := account.GetCustomBaseURL()
		if customURL == "" {
			return nil, nil, fmt.Errorf("custom_base_url is enabled but not configured for account %d", account.ID)
		}
		validatedURL, err := s.validateUpstreamBaseURL(customURL)
		if err != nil {
			return nil, nil, err
		}
		targetURL = s.buildCustomRelayURL(validatedURL, "/v1/messages/count_tokens", account)
	}

	clientHeaders := http.Header{}
	if c != nil && c.Request != nil {
		clientHeaders = c.Request.Header
	}

	// OAuth 账号：应用统一指纹和重写 userID（受设置开关控制）
	// 如果启用了会话ID伪装，会在重写后替换 session 部分为固定值
	ctEnableFP, ctEnableMPT := true, false
	if s.settingService != nil {
		ctEnableFP, ctEnableMPT, _ = s.settingService.GetGatewayForwardingSettings(ctx)
	}
	var ctFingerprint *Fingerprint
	if account.IsOAuth() && s.identityService != nil {
		fp, err := s.identityService.GetOrCreateFingerprint(ctx, account.ID, clientHeaders)
		if err == nil {
			ctFingerprint = fp
			if !ctEnableMPT {
				accountUUID := account.GetExtraString("account_uuid")
				if accountUUID != "" && fp.ClientID != "" {
					if newBody, err := s.identityService.RewriteUserIDWithMasking(ctx, body, account, accountUUID, fp.ClientID, fp.UserAgent); err == nil && len(newBody) > 0 {
						body = newBody
					}
				}
			}
		}
	}

	// Disabled fingerprint unification does not disable forced mimicry headers.
	var billingFingerprint *Fingerprint
	if ctEnableFP {
		billingFingerprint = ctFingerprint
	}
	if billingUA := effectiveBillingUserAgent(tokenType, mimicClaudeCode, billingFingerprint); billingUA != "" {
		body = syncBillingHeaderVersion(body, billingUA)
	}

	// === 计算最终 anthropic-beta header（先于 body sanitize 与 CCH 签名）===
	// 顺序约束同 buildUpstreamRequest。
	ctEffectiveDropSet := mergeDropSets(s.getBetaPolicyFilterSet(ctx, c, account, modelID))
	finalBetaHeader, finalBetaShouldSet := s.computeFinalCountTokensAnthropicBeta(
		tokenType, mimicClaudeCode, modelID, clientHeaders, body, ctEffectiveDropSet,
	)
	if beta := ensureThinkingDisplayUpdatesBeta(finalBetaHeader, body, ctEffectiveDropSet); beta != finalBetaHeader {
		finalBetaHeader, finalBetaShouldSet = beta, true
	}

	// 账号覆写了 anthropic-beta 时，覆写值即最终上游值：净化以覆写值为准
	if beta, ok := account.HeaderOverrideValue("anthropic-beta"); ok {
		finalBetaHeader, finalBetaShouldSet = beta, true
	}

	// 能力维度 body sanitize：与最终 anthropic-beta header 对称
	if sanitized, changed := sanitizeAnthropicBodyForBetaTokens(body, finalBetaHeader); changed {
		body = sanitized
	}
	if sanitized, changed := sanitizeAnthropicFallbackFields(body, finalBetaHeader); changed {
		body = sanitized
	}

	// 同 buildCountTokensRequestAnthropicAPIKeyPassthrough：Claude 5.x 的
	// thinking 协议修正必须在构造请求前完成；默认关闭时完全跳过，body 原样。
	body = s.settingService.RewriteAnthropicThinkingForModel(ctx, body, modelID)

	body = sanitizeCountTokensRequestBody(body)

	req, err := http.NewRequestWithContext(ctx, "POST", targetURL, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}

	// 设置认证头（保持原始大小写）
	if tokenType == "oauth" {
		setHeaderRaw(req.Header, "authorization", "Bearer "+token)
	} else {
		// Ollama Cloud Anthropic 兼容端点按实际 base_url 强制 Bearer（同上方
		// targetURL 的 base 取值），其余保持 extra/default 行为。
		setAnthropicAPIKeyAuthHeader(req.Header, account, token, account.GetBaseURL())
	}

	// 白名单透传 headers（恢复真实 wire casing）
	for key, values := range clientHeaders {
		lowerKey := strings.ToLower(key)
		if allowedHeaders[lowerKey] {
			wireKey := resolveWireCasing(key)
			for _, v := range values {
				addHeaderRaw(req.Header, wireKey, v)
			}
		}
	}

	// OAuth 账号：应用指纹到请求头（受设置开关控制）
	if ctEnableFP && ctFingerprint != nil {
		s.identityService.ApplyFingerprint(req, ctFingerprint)
	}

	// 确保必要的 headers 存在（保持原始大小写）
	if getHeaderRaw(req.Header, "content-type") == "" {
		setHeaderRaw(req.Header, "content-type", "application/json")
	}
	if getHeaderRaw(req.Header, "anthropic-version") == "" {
		setHeaderRaw(req.Header, "anthropic-version", "2023-06-01")
	}
	if tokenType == "oauth" {
		applyClaudeOAuthHeaderDefaults(req)
	}

	// OAuth + mimic Claude Code：强制注入 CLI 指纹 header
	if tokenType == "oauth" && mimicClaudeCode {
		applyClaudeCodeMimicHeaders(req, false)
	}

	// 写入最终 anthropic-beta header（Del 一次避免白名单透传值残留）
	deleteHeaderAllForms(req.Header, "anthropic-beta")
	if finalBetaShouldSet {
		setHeaderRaw(req.Header, "anthropic-beta", finalBetaHeader)
	}

	// 同步 X-Claude-Code-Session-Id 头：取 body 中已处理的 metadata.user_id 的 session_id 覆盖
	if sessionHeader := getHeaderRaw(req.Header, "X-Claude-Code-Session-Id"); sessionHeader != "" {
		if uid := gjson.GetBytes(body, "metadata.user_id").String(); uid != "" {
			if parsed := ParseMetadataUserID(uid); parsed != nil {
				setHeaderRaw(req.Header, "X-Claude-Code-Session-Id", parsed.SessionID)
			}
		}
	}

	copyAnthropicSigSelfHeader(req.Header, clientHeaders)
	copyEndUserIDHeader(req.Header, clientHeaders)

	// 账号级请求头覆写（仅 anthropic/openai api_key 账号启用时生效；OAuth 路径 no-op）
	account.ApplyHeaderOverrides(req.Context(), req.Header)

	if c != nil && tokenType == "oauth" {
		c.Set(claudeMimicDebugInfoKey, claudeMimicDebugSnapshot{
			req:             req,
			body:            body,
			account:         account,
			tokenType:       tokenType,
			mimicClaudeCode: mimicClaudeCode,
		})
	}
	if s.debugClaudeMimicEnabled() {
		logClaudeMimicDebug(req, body, account, tokenType, mimicClaudeCode)
	}

	return req, body, nil
}

func sanitizeCountTokensRequestBody(body []byte) []byte {
	out := body
	for _, path := range []string{
		"temperature",
		"top_p",
		"top_k",
		"stream",
		"stop_sequences",
		"stop",
		// Anthropic's /v1/messages/count_tokens accepts request-input fields only.
		// max_tokens is a generation parameter; OAuth mimicry may inject it to
		// resemble Claude Code messages requests, so it must never reach this endpoint.
		"max_tokens",
	} {
		if gjson.GetBytes(out, path).Exists() {
			if next, ok := deleteJSONPathBytes(out, path); ok {
				out = next
			}
		}
	}
	return out
}

// isCountTokensAccountLevel400 identifies account/financial/capacity 400 errors
// whose raw upstream payload must never be forwarded to clients, without mutating
// account health state on unbilled count_tokens probes.
func isCountTokensAccountLevel400(account *Account, body []byte) bool {
	if IsUpstreamFinancialError(http.StatusBadRequest, body) || IsUpstreamRequestBodyBudgetExhausted(body) {
		return true
	}
	msg := strings.ToLower(strings.TrimSpace(sanitizeUpstreamErrorMessage(extractUpstreamErrorMessage(body))))
	if msg == "" {
		return false
	}
	if strings.Contains(msg, "organization has been disabled") ||
		strings.Contains(msg, "identity verification is required") {
		return true
	}
	if account != nil && account.Platform == PlatformAnthropic && strings.Contains(msg, "credit balance") {
		return true
	}
	return false
}

func (s *GatewayService) countTokensUpstreamError(c *gin.Context, account *Account, status int, body []byte, errMsg string) {
	if status == http.StatusBadRequest {
		if ruleStatus, errType, ruleMsg, matched := applyErrorPassthroughRule(c, account.Platform, status, body, status, "upstream_error", errMsg); matched {
			s.countTokensError(c, ruleStatus, errType, ruleMsg)
			return
		}
		if !isCountTokensAccountLevel400(account, body) &&
			!s.shouldRetryUpstreamError(account, status) &&
			isPassthroughJSONErrorBody(body) &&
			gjson.GetBytes(body, "error.message").String() != "" {
			c.Data(status, "application/json", sanitizeClientUpstreamErrorBodyForContext(c, status, body))
			return
		}
	}
	s.countTokensError(c, status, "upstream_error", errMsg)
}

// countTokensError 返回 count_tokens 错误响应
func (s *GatewayService) countTokensError(c *gin.Context, status int, errType, message string) {
	c.JSON(status, gin.H{
		"type": "error",
		"error": gin.H{
			"type":    errType,
			"message": message,
		},
	})
}
