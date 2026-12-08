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
//   - 只丢弃最多 4 KB 响应体，不落库、不修改账号状态，响应仅返回头名与截断清洗后的示例值。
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
	req = s.guardModelSyncRequestForAccount(req, account)

	resp, err := s.doUpstreamModelsRequest(req, upstreamModelsProxyURL(account), account)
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

func (s *AccountTestService) buildUpstreamRequestIDProbeRequest(ctx context.Context, account *Account) (*http.Request, error) {
	if account.IsCloudflareOpenAI() {
		return s.buildCloudflareRequestIDProbeRequest(ctx, account)
	}
	// 凭据完整时优先复用现有各平台模型列表构造器（保留 OAuth / 鉴权方案 / 账号自定义请求头）。
	if req, err := s.buildUpstreamModelsRequest(ctx, account); err == nil {
		return req, nil
	} else {
		var syncErr *UpstreamModelSyncError
		// 明确的地址/URL 校验失败直接暴露，不吞掉错误。
		if isUpstreamProbeURLValidationError(err) {
			return nil, err
		}
		if errorsAsUpstreamModelSyncError(err, &syncErr) && syncErr.Kind == UpstreamModelSyncErrorUpstream {
			// OAuth 换取 access_token 失败等场景仍可尝试用平台默认端点探测（不附带无效凭据），
			// 若仍失败则返回更直观的配置错误。
		}
	}
	return s.buildFallbackUpstreamRequestIDProbeRequest(ctx, account)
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
		baseURL = strings.TrimSpace(account.GetGeminiBaseURL(geminicli.AIStudioBaseURL))
		if baseURL == "" {
			baseURL = geminicli.AIStudioBaseURL
		}
		normalizedBase, err := s.validateUpstreamBaseURLForAccount(account, baseURL)
		if err != nil {
			return nil, newUpstreamModelSyncConfigError("Invalid Gemini base URL", err)
		}
		probeURL = buildGeminiModelsURL(normalizedBase)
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
