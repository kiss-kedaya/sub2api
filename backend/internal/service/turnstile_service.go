package service

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"golang.org/x/net/publicsuffix"
)

type turnstileRequestHostContextKey struct{}

// WithTurnstileRequestHost attaches the incoming HTTP request's validated Host
// hostname to ctx for main-site Turnstile hostname verification when no explicit
// main-site frontend hostname is configured. X-Forwarded-Host and Origin headers
// must never be passed here.
func WithTurnstileRequestHost(ctx context.Context, rawHost string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	normalized := normalizeTurnstileRequestHost(rawHost)
	if normalized == "" {
		return ctx
	}
	return context.WithValue(ctx, turnstileRequestHostContextKey{}, normalized)
}

// TurnstileRequestHostFromContext returns the normalized incoming HTTP request
// hostname attached via WithTurnstileRequestHost, if any.
func TurnstileRequestHostFromContext(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	host, ok := ctx.Value(turnstileRequestHostContextKey{}).(string)
	if !ok || host == "" {
		return "", false
	}
	return host, true
}

func normalizeTurnstileRequestHost(raw string) string {
	if hasUnsafeSubsiteChars(raw) {
		return ""
	}
	bare, ok := StripHostPort(raw)
	if !ok {
		return ""
	}
	normalized, err := NormalizeSubsiteDomain(bare)
	if err != nil {
		return ""
	}
	return normalized
}

var (
	ErrTurnstileVerificationFailed = infraerrors.BadRequest("TURNSTILE_VERIFICATION_FAILED", "turnstile verification failed")
	ErrTurnstileNotConfigured      = infraerrors.ServiceUnavailable("TURNSTILE_NOT_CONFIGURED", "turnstile not configured")
	ErrTurnstileInvalidSecretKey   = infraerrors.BadRequest("TURNSTILE_INVALID_SECRET_KEY", "invalid turnstile secret key")
)

// TurnstileVerifier 验证 Turnstile token 的接口
type TurnstileVerifier interface {
	VerifyToken(ctx context.Context, secretKey, token, remoteIP string) (*TurnstileVerifyResponse, error)
}

// SubsiteActiveDomainChecker checks whether a normalized domain belongs to an active subsite.
type SubsiteActiveDomainChecker interface {
	IsActiveDomain(ctx context.Context, domain string) bool
}

// TurnstileService Turnstile 验证服务
type TurnstileService struct {
	settingService       *SettingService
	verifier             TurnstileVerifier
	subsiteDomainChecker SubsiteActiveDomainChecker
}

// TurnstileVerifyResponse Cloudflare Turnstile 验证响应
type TurnstileVerifyResponse struct {
	Success     bool     `json:"success"`
	ChallengeTS string   `json:"challenge_ts"`
	Hostname    string   `json:"hostname"`
	ErrorCodes  []string `json:"error-codes"`
	Action      string   `json:"action"`
	CData       string   `json:"cdata"`
}

// NewTurnstileService 创建 Turnstile 服务实例
func NewTurnstileService(settingService *SettingService, verifier TurnstileVerifier) *TurnstileService {
	return &TurnstileService{
		settingService: settingService,
		verifier:       verifier,
	}
}

// SetSubsiteDomainChecker attaches the active-subsite domain checker for custom-domain Turnstile validation.
func (s *TurnstileService) SetSubsiteDomainChecker(checker SubsiteActiveDomainChecker) {
	if s == nil {
		return
	}
	s.subsiteDomainChecker = checker
}

// VerifyToken 验证 Turnstile token
func (s *TurnstileService) VerifyToken(ctx context.Context, token string, remoteIP string) error {
	// 检查是否启用 Turnstile
	if !s.settingService.IsTurnstileEnabled(ctx) {
		logger.LegacyPrintf("service.turnstile", "%s", "[Turnstile] Disabled, skipping verification")
		return nil
	}

	// 获取 Secret Key
	secretKey := s.settingService.GetTurnstileSecretKey(ctx)
	return s.VerifyTokenWithSecret(ctx, secretKey, token, remoteIP)
}

func (s *TurnstileService) VerifyTokenWithSecret(ctx context.Context, secretKey, token, remoteIP string) error {
	if secretKey == "" {
		logger.LegacyPrintf("service.turnstile", "%s", "[Turnstile] Secret key not configured")
		return ErrTurnstileNotConfigured
	}

	// 如果 token 为空，返回错误
	if token == "" {
		logger.LegacyPrintf("service.turnstile", "%s", "[Turnstile] Token is empty")
		return ErrTurnstileVerificationFailed
	}

	logger.LegacyPrintf("service.turnstile", "[Turnstile] Verifying token for IP: %s", remoteIP)
	if s == nil || s.verifier == nil {
		return ErrTurnstileNotConfigured
	}
	result, err := s.verifier.VerifyToken(ctx, secretKey, token, remoteIP)
	if err != nil {
		logger.LegacyPrintf("service.turnstile", "[Turnstile] Request failed: %v", err)
		return fmt.Errorf("send request: %w", err)
	}

	if !result.Success {
		logger.LegacyPrintf("service.turnstile", "[Turnstile] Verification failed, error codes: %v", result.ErrorCodes)
		return ErrTurnstileVerificationFailed
	}

	if err := s.validateVerifiedHostname(ctx, result.Hostname); err != nil {
		reqHost, _ := TurnstileRequestHostFromContext(ctx)
		logger.LegacyPrintf("service.turnstile", "[Turnstile] Hostname validation failed (verified_host=%q, request_host=%q): %v", truncateTurnstileLogValue(result.Hostname), truncateTurnstileLogValue(reqHost), err)
		return ErrTurnstileVerificationFailed
	}

	logger.LegacyPrintf("service.turnstile", "%s", "[Turnstile] Verification successful")
	return nil
}

func truncateTurnstileLogValue(v string) string {
	const maxLen = 255
	if len(v) <= maxLen {
		return v
	}
	return v[:maxLen]
}

// validateVerifiedHostname enforces Turnstile hostname isolation while supporting
// both single-domain and split-domain (frontend vs. api_base_url) deployments:
//   - On an active subsite request, the token hostname MUST strictly match that
//     tenant's domain (and empty hostnames are rejected).
//   - On a main-site request (no subsite tenant in context):
//     1. Active subsite domains are NEVER accepted (even if a request Host header
//     matches a subsite domain).
//     2. Explicitly configured main-site hosts (DB/config frontend_url,
//     Subsite.ReservedDomains, and explicit non-wildcard CORS.AllowedOrigins)
//     are always allowed, along with their apex <-> www. sibling for valid
//     registrable domains (e.g. example.com <-> www.example.com).
//     3. api_base_url (SettingKeyAPIBaseURL) is accepted as an additional allowed
//     host (e.g. single-domain deployments or logins via the API host), but
//     does NOT act as an exclusive frontend allowlist that locks out the
//     frontend domain when no explicit main-site host is configured.
//     4. When no explicit main-site host is configured, the validated incoming
//     HTTP request Host (attached via WithTurnstileRequestHost from
//     c.Request.Host, never X-Forwarded-Host or Origin) binds the token
//     hostname (including its apex <-> www. sibling), rejecting cross-site
//     replays from unrelated domains. When explicit main-site hosts ARE
//     configured, incoming Host headers are NOT used as an allowlist.
//     5. If no explicit host, no api_base_url, and no domain request Host are
//     present (fresh/non-HTTP setups), non-subsite verified tokens remain
//     allowed.
//
// Empty hostnames are allowed on main-site requests for backward compatibility
// with minimal unit-test mocks.
func (s *TurnstileService) validateVerifiedHostname(ctx context.Context, rawHostname string) error {
	if hasUnsafeSubsiteChars(rawHostname) {
		return ErrTurnstileVerificationFailed
	}
	trimmed := strings.TrimSpace(rawHostname)
	if trimmed == "" {
		if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil {
			return ErrTurnstileVerificationFailed
		}
		return nil
	}
	bareHost, ok := StripHostPort(trimmed)
	if !ok {
		return ErrTurnstileVerificationFailed
	}
	normalized := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(bareHost), "."))
	if normalized == "" {
		return ErrTurnstileVerificationFailed
	}

	// When the request is scoped to a subsite tenant, bind the Turnstile token
	// strictly to that active tenant's verified domain (blocks cross-tenant reuse).
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil {
		if !tenant.IsActive() {
			return ErrTurnstileVerificationFailed
		}
		tenantDomain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(tenant.Domain), "."))
		if tenantDomain != "" && normalized == tenantDomain {
			return nil
		}
		return ErrTurnstileVerificationFailed
	}

	// Main-site request: NEVER accept a token solved on an active subsite domain,
	// regardless of configured hosts or incoming request Host header.
	if s.subsiteDomainChecker != nil && s.subsiteDomainChecker.IsActiveDomain(ctx, normalized) {
		return ErrTurnstileVerificationFailed
	}

	explicitHosts, apiBaseHost := s.collectMainSiteHosts(ctx)
	for _, host := range explicitHosts {
		if turnstileHostMatches(host, normalized, true) {
			return nil
		}
	}
	if apiBaseHost != "" && turnstileHostMatches(apiBaseHost, normalized, true) {
		return nil
	}

	// When explicit main-site hosts (frontend_url / ReservedDomains / CORS origins)
	// are configured, enforce them strictly so spoofed Host headers cannot bypass
	// the allowlist.
	if len(explicitHosts) > 0 {
		return ErrTurnstileVerificationFailed
	}

	// No explicit main-site frontend host is configured (e.g. fresh install or
	// split-domain deployment where only api_base_url is set). Bind to the
	// reverse-proxy-protected incoming request Host if present.
	if reqHost, hasReqHost := TurnstileRequestHostFromContext(ctx); hasReqHost {
		if turnstileHostMatches(reqHost, normalized, true) {
			return nil
		}
		return ErrTurnstileVerificationFailed
	}

	// No valid domain request Host in context (e.g. non-HTTP service call or
	// loopback/IP Host header): fail closed when api_base_url is configured to
	// prevent Host: 127.0.0.1 downgrade attacks; allow unconfigured fresh setups.
	if apiBaseHost != "" {
		return ErrTurnstileVerificationFailed
	}
	return nil
}

func (s *TurnstileService) collectMainSiteHosts(ctx context.Context) (explicitHosts []string, apiBaseHost string) {
	if s == nil || s.settingService == nil {
		return nil, ""
	}
	addExplicit := func(host string) {
		if host == "" {
			return
		}
		for _, existing := range explicitHosts {
			if existing == host {
				return
			}
		}
		explicitHosts = append(explicitHosts, host)
	}

	if s.settingService.settingRepo != nil {
		if frontendURL, err := s.settingService.settingRepo.GetValue(ctx, SettingKeyFrontendURL); err == nil {
			addExplicit(extractTurnstileURLHost(frontendURL))
		}
		if apiBase, err := s.settingService.settingRepo.GetValue(ctx, SettingKeyAPIBaseURL); err == nil {
			apiBaseHost = extractTurnstileURLHost(apiBase)
		}
	}
	if s.settingService.cfg != nil {
		addExplicit(extractTurnstileURLHost(s.settingService.cfg.Server.FrontendURL))
		for _, reserved := range s.settingService.cfg.Subsite.ReservedDomains {
			addExplicit(extractTurnstileReservedHost(reserved))
		}
		for _, origin := range s.settingService.cfg.CORS.AllowedOrigins {
			addExplicit(extractTurnstileCORSOriginHost(origin))
		}
	}
	return explicitHosts, apiBaseHost
}

func extractTurnstileURLHost(raw string) string {
	if hasUnsafeSubsiteChars(raw) {
		return ""
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Opaque != "" || u.User != nil {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if host == "" || hasUnsafeSubsiteChars(host) {
		return ""
	}
	return host
}

func extractTurnstileReservedHost(raw string) string {
	if hasUnsafeSubsiteChars(raw) {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
	if host == "" || strings.Contains(host, "*") || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ""
	}
	bare, ok := StripHostPort(host)
	if !ok {
		return ""
	}
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(bare), "."))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ""
	}
	return host
}

func extractTurnstileCORSOriginHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "*" {
		return ""
	}
	host := extractTurnstileURLHost(raw)
	if host == "" || strings.Contains(host, "*") || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ""
	}
	if _, err := NormalizeSubsiteDomain(host); err != nil {
		return ""
	}
	return host
}

// turnstileHostMatches reports whether verifiedHost matches allowedHost directly,
// or as its apex <-> www. sibling when allowWWWAlias is true and the apex is a
// valid registrable domain (eTLD+1), e.g. example.com <-> www.example.com.
func turnstileHostMatches(allowedHost, verifiedHost string, allowWWWAlias bool) bool {
	if allowedHost == "" || verifiedHost == "" {
		return false
	}
	if allowedHost == verifiedHost {
		return true
	}
	if !allowWWWAlias {
		return false
	}
	allowedApex, ok := registrableApexDomain(allowedHost)
	if !ok {
		return false
	}
	verifiedApex, ok := registrableApexDomain(verifiedHost)
	if !ok {
		return false
	}
	return allowedApex == verifiedApex
}

// registrableApexDomain returns the registrable apex domain (eTLD+1) when host
// is either the apex itself ("example.com") or its direct "www." sibling
// ("www.example.com"). Other subdomains ("api.example.com", "evil.example.com")
// and bare public suffixes ("co.uk", "www.co.uk") return ("", false).
func registrableApexDomain(host string) (string, bool) {
	if host == "" {
		return "", false
	}
	eTLDPlusOne, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil || eTLDPlusOne == "" {
		return "", false
	}
	if host == eTLDPlusOne || host == "www."+eTLDPlusOne {
		return eTLDPlusOne, true
	}
	return "", false
}

// IsEnabled 检查 Turnstile 是否启用
func (s *TurnstileService) IsEnabled(ctx context.Context) bool {
	return s.settingService.IsTurnstileEnabled(ctx)
}

// ValidateSecretKey 验证 Turnstile Secret Key 是否有效
func (s *TurnstileService) ValidateSecretKey(ctx context.Context, secretKey string) error {
	if s == nil || s.verifier == nil {
		return ErrTurnstileNotConfigured
	}
	// 发送一个测试token的验证请求来检查secret_key是否有效
	result, err := s.verifier.VerifyToken(ctx, secretKey, "test-validation", "")
	if err != nil {
		return fmt.Errorf("validate secret key: %w", err)
	}

	// 检查是否有 invalid-input-secret 错误
	for _, code := range result.ErrorCodes {
		if code == "invalid-input-secret" {
			return ErrTurnstileInvalidSecretKey
		}
	}

	// 其他错误（如 invalid-input-response）说明 secret key 是有效的
	return nil
}
