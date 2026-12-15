package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/geminicli"
)

const (
	upstreamRequestIDProbeTimeout      = 10 * time.Second
	upstreamRequestIDProbeMaxDrainSize = 4096
)

// DetectUpstreamRequestIDHeader 向账号对应的直接上游发起一次只读探测请求，
// 并从响应头中不区分大小写地识别最合适的上游请求标识头名（及全部候选）。
//
// 安全边界与模型目录同步完全一致：
//   - 出站 URL 必须通过 validateUpstreamBaseURLForAccount；
//   - 统一挂载 WithHTTPUpstreamPublicHostsOnly + WithHTTPUpstreamRedirectsDisabled
//     （及分站自营账号的 applySelfOperatedAccountOutboundGuard），阻断私网/回环/3xx 重定向；
//   - 只丢弃最多 4 KB 响应体，不落库、不修改账号状态，响应仅返回候选头名与来源（不回传头值）。
func (s *AccountTestService) DetectUpstreamRequestIDHeader(ctx context.Context, account *Account) (*UpstreamRequestIDHeaderDetectResult, error) {
	if s == nil {
		return nil, newUpstreamModelSyncConfigError("Account test service is not configured", nil)
	}
	if account == nil {
		return nil, newUpstreamModelSyncConfigError("Account is required", nil)
	}
	if s.httpUpstream == nil {
		return nil, newUpstreamModelSyncConfigError("Upstream HTTP client is not configured", nil)
	}

	probeCtx, cancel := context.WithTimeout(ctx, upstreamRequestIDProbeTimeout)
	defer cancel()

	req, err := s.buildUpstreamRequestIDProbeRequest(probeCtx, account)
	if err != nil {
		return nil, err
	}
	if err := ensureUpstreamProbeCredentialHTTPS(req, account); err != nil {
		return nil, err
	}
	req = s.guardModelSyncRequestForAccount(req, account)

	proxyURL, err := ResolveAccountProxyURL(probeCtx, account, nil)
	if err != nil {
		return nil, newUpstreamModelSyncUpstreamError("Failed to resolve account proxy", err)
	}
	resp, err := s.doUpstreamModelsRequest(req, proxyURL, account)
	if err != nil {
		return nil, newUpstreamModelSyncUpstreamError("Failed to probe upstream response headers", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, upstreamRequestIDProbeMaxDrainSize))
		_ = resp.Body.Close()
	}()

	detected, candidates := DetectUpstreamRequestIDHeaderFromHeaders(resp.Header)
	return &UpstreamRequestIDHeaderDetectResult{
		DetectedHeader: detected,
		Candidates:     candidates,
		StatusCode:     resp.StatusCode,
		Found:          detected != "",
	}, nil
}

func ensureUpstreamProbeCredentialHTTPS(req *http.Request, account *Account) error {
	if req == nil || req.URL == nil {
		return newUpstreamModelSyncConfigError("Invalid upstream probe URL", nil)
	}
	hasCustomOverrides := account != nil && len(account.GetHeaderOverrides()) > 0
	if !strings.EqualFold(req.URL.Scheme, "https") && (hasCustomOverrides || probeRequestHasCredentials(req.Header)) {
		return newUpstreamModelSyncConfigError("Upstream probe URL must use HTTPS when sending credentials", nil)
	}
	return nil
}

func probeRequestHasCredentials(h http.Header) bool {
	for k, vals := range h {
		if firstNonEmptyHeaderValue(vals) == "" {
			continue
		}
		lower := strings.ToLower(strings.TrimSpace(k))
		if lower == "authorization" ||
			lower == "proxy-authorization" ||
			lower == "cookie" ||
			lower == "x-api-key" ||
			lower == "x-goog-api-key" ||
			lower == "api-key" ||
			strings.Contains(lower, "auth") ||
			strings.Contains(lower, "token") ||
			strings.Contains(lower, "secret") ||
			strings.Contains(lower, "key") {
			return true
		}
	}
	return false
}

func (s *AccountTestService) buildUpstreamRequestIDProbeRequest(ctx context.Context, account *Account) (*http.Request, error) {
	if account.IsCloudflareOpenAI() {
		return s.buildCloudflareRequestIDProbeRequest(ctx, account)
	}
	if account.IsAnthropic() && account.IsBedrock() {
		return nil, newUpstreamModelSyncUnsupportedError("Auto-detect is not supported for Bedrock accounts; use x-amzn-requestid", nil)
	}
	// Grok OAuth 与 Anthropic OAuth 走严格只读路径：只读缓存/已存 access_token，
	// 绝不调用会刷新并落库轮换 token 的 GetAccessToken / GetAccessTokenForManualTest。
	if account.IsGrok() && account.IsGrokOAuth() {
		return s.buildGrokOAuthRequestIDProbeRequest(ctx, account)
	}
	if account.IsAnthropic() && account.IsOAuth() {
		return s.buildAnthropicOAuthRequestIDProbeRequest(ctx, account)
	}
	// Gemini 原生（非 OpenAI 兼容协议）账号走严格只读探测路径：
	// - Code Assist（含 project_id 的 OAuth）不误打 AI Studio，直接返回不支持提示；
	// - AI Studio OAuth 仅读取缓存/已有 access_token，不调用可能触发项目自动发现并落库写回配置的 GetAccessToken。
	if account.IsGemini() && !account.IsGeminiOpenAIProtocol() {
		return s.buildGeminiRequestIDProbeRequest(ctx, account)
	}
	// 国产供应商或 Gemini 兼容账号配置了 api_protocol=anthropic 时，必须探测其配置的 Anthropic 协议端点
	//（如自定义中转 base_url），避免复用模型同步里 GetOpenAIFormatBaseURL 回落到厂商官方 OpenAI 地址。
	if (account.IsCNProvider() || account.IsGeminiOpenAIProtocol()) && account.IsAnthropicProtocol() {
		return s.buildAnthropicProtocolRequestIDProbeRequest(ctx, account)
	}
	// 凭据完整时优先复用现有各平台模型列表构造器（保留 OAuth / 鉴权方案 / 账号自定义请求头）。
	if req, err := s.buildUpstreamModelsRequest(ctx, account); err == nil {
		return req, nil
	} else if isUpstreamProbeURLValidationError(err) {
		// 明确的地址/URL 校验失败直接暴露，不吞掉错误。
		return nil, err
	}
	return s.buildFallbackUpstreamRequestIDProbeRequest(ctx, account)
}

func (s *AccountTestService) readOnlyGrokOAuthAccessToken(ctx context.Context, account *Account) string {
	if account == nil {
		return ""
	}
	if s.grokTokenProvider != nil && s.grokTokenProvider.tokenCache != nil {
		if token, err := s.grokTokenProvider.tokenCache.GetAccessToken(ctx, GrokTokenCacheKey(account)); err == nil && strings.TrimSpace(token) != "" {
			return strings.TrimSpace(token)
		}
	}
	return strings.TrimSpace(account.GetCredential("access_token"))
}

func (s *AccountTestService) buildGrokOAuthRequestIDProbeRequest(ctx context.Context, account *Account) (*http.Request, error) {
	validator, err := grokBaseURLValidator(account, s.cfg)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid Grok base URL", err)
	}
	baseURL := account.GetGrokBaseURL()
	if s.settingService != nil {
		baseURL = s.settingService.ResolveGrokBaseURL(ctx, account)
	}
	validatedBaseURL, err := validator(baseURL)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid Grok base URL", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, buildOpenAIModelsURL(validatedBaseURL), nil)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid Grok probe URL", err)
	}
	req.Header.Set("Accept", "application/json")
	if token := s.readOnlyGrokOAuthAccessToken(ctx, account); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	applyGrokCLIHeaders(req.Header)
	if isGrokCLIProxyTarget(req.URL.String()) {
		if userID := strings.TrimSpace(account.GetCredential("sub")); userID != "" {
			req.Header.Set("X-UserID", userID)
		}
		if email := strings.TrimSpace(account.GetCredential("email")); email != "" {
			req.Header.Set("X-Email", email)
		}
	}
	account.ApplyHeaderOverrides(withoutHeaderOverrideRequestScope(req.Context()), req.Header)
	return req, nil
}

func (s *AccountTestService) buildAnthropicOAuthRequestIDProbeRequest(ctx context.Context, account *Account) (*http.Request, error) {
	normalizedBaseURL, err := s.validateUpstreamBaseURLForAccount(account, "https://api.anthropic.com")
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid Anthropic base URL", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, buildV1ModelsURL(normalizedBaseURL), nil)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid Anthropic probe URL", err)
	}
	for key, value := range claude.DefaultHeaders {
		req.Header.Set(key, value)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("anthropic-beta", claude.DefaultBetaHeader)
	if token := strings.TrimSpace(account.GetCredential("access_token")); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	account.ApplyHeaderOverrides(withoutHeaderOverrideRequestScope(req.Context()), req.Header)
	return req, nil
}

func (s *AccountTestService) readOnlyGeminiOAuthAccessToken(ctx context.Context, account *Account) string {
	if account == nil {
		return ""
	}
	if s.geminiTokenProvider != nil && s.geminiTokenProvider.tokenCache != nil {
		if token, err := s.geminiTokenProvider.tokenCache.GetAccessToken(ctx, GeminiTokenCacheKey(account)); err == nil && strings.TrimSpace(token) != "" {
			return strings.TrimSpace(token)
		}
	}
	return strings.TrimSpace(account.GetCredential("access_token"))
}

func (s *AccountTestService) buildGeminiRequestIDProbeRequest(ctx context.Context, account *Account) (*http.Request, error) {
	switch account.Type {
	case AccountTypeOAuth:
		if strings.TrimSpace(account.GetCredential("project_id")) != "" {
			return nil, newUpstreamModelSyncUnsupportedError(
				"Auto-detect is not supported for Gemini Code Assist accounts; use x-goog-request-id", nil,
			)
		}
	case AccountTypeAPIKey:
		// AI Studio API Key，继续构造只读探测请求。
	default:
		return nil, newUpstreamModelSyncUnsupportedError(
			fmt.Sprintf("Auto-detect is not supported for Gemini account type %s; use x-goog-request-id", account.Type), nil,
		)
	}

	baseURL := strings.TrimSpace(account.GetGeminiBaseURL(geminicli.AIStudioBaseURL))
	if baseURL == "" {
		baseURL = geminicli.AIStudioBaseURL
	}
	normalizedBase, err := s.validateUpstreamBaseURLForAccount(account, baseURL)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid Gemini base URL", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, buildGeminiModelsURL(normalizedBase), nil)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid Gemini probe URL", err)
	}
	req.Header.Set("Accept", "application/json")
	if account.Type == AccountTypeOAuth {
		if token := s.readOnlyGeminiOAuthAccessToken(ctx, account); token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	} else if apiKey := strings.TrimSpace(account.GetCredential("api_key")); apiKey != "" {
		req.Header.Set("x-goog-api-key", apiKey)
	}
	account.ApplyHeaderOverrides(withoutHeaderOverrideRequestScope(req.Context()), req.Header)
	return req, nil
}

func (s *AccountTestService) buildAnthropicProtocolRequestIDProbeRequest(ctx context.Context, account *Account) (*http.Request, error) {
	baseURL := strings.TrimSpace(account.GetAnthropicProtocolBaseURL())
	if baseURL == "" {
		baseURL = strings.TrimSpace(account.GetCredential("base_url"))
	}
	if baseURL == "" {
		return nil, newUpstreamModelSyncConfigError("Upstream base URL is required to auto-detect request ID header", nil)
	}
	normalizedBase, err := s.validateUpstreamBaseURLForAccount(account, baseURL)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid upstream base URL", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, buildV1ModelsURL(normalizedBase), nil)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid upstream probe URL", err)
	}
	for k, v := range claude.DefaultHeaders {
		req.Header.Set(k, v)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("anthropic-beta", claude.APIKeyBetaHeader)
	apiKey := strings.TrimSpace(account.GetOpenAIProtocolAPIKey())
	if apiKey == "" {
		apiKey = strings.TrimSpace(account.GetCredential("api_key"))
	}
	if apiKey != "" {
		setAnthropicAPIKeyAuthHeader(req.Header, account, apiKey, normalizedBase)
	}
	account.ApplyHeaderOverrides(withoutHeaderOverrideRequestScope(req.Context()), req.Header)
	return req, nil
}

func isUpstreamProbeURLValidationError(err error) bool {
	var syncErr *UpstreamModelSyncError
	if !errorsAsUpstreamModelSyncError(err, &syncErr) || syncErr == nil {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(syncErr.Message))
	return strings.Contains(msg, "invalid ") && strings.Contains(msg, "url") ||
		strings.Contains(msg, "must use https")
}

func errorsAsUpstreamModelSyncError(err error, target **UpstreamModelSyncError) bool {
	if err == nil || target == nil {
		return false
	}
	if direct, ok := err.(*UpstreamModelSyncError); ok {
		*target = direct
		return true
	}
	type unwrapper interface{ Unwrap() error }
	for cur := err; cur != nil; {
		if syncErr, ok := cur.(*UpstreamModelSyncError); ok {
			*target = syncErr
			return true
		}
		u, ok := cur.(unwrapper)
		if !ok {
			break
		}
		cur = u.Unwrap()
	}
	return false
}

func (s *AccountTestService) buildCloudflareRequestIDProbeRequest(ctx context.Context, account *Account) (*http.Request, error) {
	accountID, err := account.CloudflareAccountID()
	if err != nil {
		return nil, newUpstreamModelSyncConfigError(err.Error(), err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cloudflareModelsSearchURL(accountID, 1, 1), nil)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid Cloudflare probe URL", err)
	}
	req.Header.Set("Accept", "application/json")
	if apiKey := strings.TrimSpace(account.GetCredential("api_key")); apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	account.ApplyHeaderOverrides(withoutHeaderOverrideRequestScope(req.Context()), req.Header)
	return req, nil
}

func (s *AccountTestService) buildFallbackUpstreamRequestIDProbeRequest(ctx context.Context, account *Account) (*http.Request, error) {
	var (
		baseURL  string
		probeURL string
		apiKey   = strings.TrimSpace(account.GetCredential("api_key"))
	)

	switch {
	case account.Platform == PlatformAntigravity:
		baseURL = strings.TrimSpace(account.GetCredential("base_url"))
		if baseURL == "" {
			return nil, newUpstreamModelSyncConfigError("Upstream base URL is required to auto-detect request ID header", nil)
		}
		normalizedBase, err := s.validateUpstreamBaseURLForAccount(account, baseURL)
		if err != nil {
			return nil, newUpstreamModelSyncConfigError("Invalid upstream base URL", err)
		}
		probeURL = buildV1ModelsURL(normalizedBase)
	case account.IsGrok():
		baseURL = strings.TrimSpace(account.GetCredential("base_url"))
		if baseURL == "" {
			baseURL = "https://api.x.ai"
		}
		normalizedBase, err := s.validateUpstreamBaseURLForAccount(account, baseURL)
		if err != nil {
			return nil, newUpstreamModelSyncConfigError("Invalid Grok base URL", err)
		}
		allowInsecureHTTP := s.cfg != nil && s.cfg.Security.URLAllowlist.AllowPrivateHosts
		if parsedURL, parseErr := url.Parse(normalizedBase); parseErr != nil || (!allowInsecureHTTP && !strings.EqualFold(parsedURL.Scheme, "https")) {
			return nil, newUpstreamModelSyncConfigError("Grok base URL must use HTTPS", nil)
		}
		probeURL = buildOpenAIModelsURL(normalizedBase)
	case account.IsGemini() && !account.IsGeminiOpenAIProtocol():
		return s.buildGeminiRequestIDProbeRequest(ctx, account)
	case account.IsAnthropic():
		if account.IsBedrock() {
			return nil, newUpstreamModelSyncUnsupportedError("Auto-detect is not supported for Bedrock accounts; use x-amzn-requestid", nil)
		}
		baseURL = strings.TrimSpace(account.GetBaseURL())
		if baseURL == "" {
			baseURL = "https://api.anthropic.com"
		}
		normalizedBase, err := s.validateUpstreamBaseURLForAccount(account, baseURL)
		if err != nil {
			return nil, newUpstreamModelSyncConfigError("Invalid Anthropic base URL", err)
		}
		probeURL = buildV1ModelsURL(normalizedBase)
	case account.IsOpenAI() || account.IsCNProvider() || account.IsGeminiOpenAIProtocol():
		if (account.IsCNProvider() || account.IsGeminiOpenAIProtocol()) && account.IsAnthropicProtocol() {
			return s.buildAnthropicProtocolRequestIDProbeRequest(ctx, account)
		}
		if apiKey == "" {
			apiKey = strings.TrimSpace(account.GetOpenAIProtocolAPIKey())
		}
		baseURL = strings.TrimSpace(account.GetOpenAIFormatBaseURL())
		if baseURL == "" {
			baseURL = strings.TrimSpace(account.GetCredential("base_url"))
		}
		if baseURL == "" && account.IsOpenAI() {
			baseURL = "https://api.openai.com"
		}
		if baseURL == "" {
			return nil, newUpstreamModelSyncConfigError("Upstream base URL is required to auto-detect request ID header", nil)
		}
		normalizedBase, err := s.validateUpstreamBaseURLForAccount(account, baseURL)
		if err != nil {
			return nil, newUpstreamModelSyncConfigError("Invalid upstream base URL", err)
		}
		probeURL = buildOpenAIModelsURL(normalizedBase)
	default:
		baseURL = strings.TrimSpace(account.GetCredential("base_url"))
		if baseURL == "" {
			return nil, newUpstreamModelSyncUnsupportedError(
				fmt.Sprintf("Unsupported platform for upstream request ID detection: %s", account.Platform), nil,
			)
		}
		normalizedBase, err := s.validateUpstreamBaseURLForAccount(account, baseURL)
		if err != nil {
			return nil, newUpstreamModelSyncConfigError("Invalid upstream base URL", err)
		}
		probeURL = buildOpenAIModelsURL(normalizedBase)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, nil)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid upstream probe URL", err)
	}
	req.Header.Set("Accept", "application/json")
	if account.IsAnthropic() {
		for k, v := range claude.DefaultHeaders {
			req.Header.Set(k, v)
		}
		req.Header.Set("anthropic-version", "2023-06-01")
		req.Header.Set("anthropic-beta", claude.APIKeyBetaHeader)
		if apiKey != "" {
			setAnthropicAPIKeyAuthHeader(req.Header, account, apiKey, baseURL)
		}
	} else if account.IsGemini() && !account.IsGeminiOpenAIProtocol() {
		if apiKey != "" {
			req.Header.Set("x-goog-api-key", apiKey)
		}
	} else if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	account.ApplyHeaderOverrides(withoutHeaderOverrideRequestScope(req.Context()), req.Header)
	return req, nil
}
