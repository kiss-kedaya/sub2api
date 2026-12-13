package captcha

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"golang.org/x/net/publicsuffix"
)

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
	settings             TurnstileSettings
	verifier             TurnstileVerifier
	subsiteDomainChecker SubsiteActiveDomainChecker
	hooks                TurnstileRuntimeHooks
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
func NewTurnstileService(settings TurnstileSettings, verifier TurnstileVerifier) *TurnstileService {
	return &TurnstileService{
		settings: settings,
		verifier: verifier,
	}
}

// SetRuntimeHooks attaches host runtime hooks to TurnstileService.
func (s *TurnstileService) SetRuntimeHooks(hooks TurnstileRuntimeHooks) {
	if s == nil {
		return
	}
	s.hooks = hooks
}

// HasVerifier reports whether a TurnstileVerifier implementation is configured.
func (s *TurnstileService) HasVerifier() bool {
	return s != nil && s.verifier != nil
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
	if s == nil || s.settings == nil || !s.settings.IsTurnstileEnabled(ctx) {
		logger.LegacyPrintf("service.turnstile", "%s", "[Turnstile] Disabled, skipping verification")
		return nil
	}

	// 获取 Secret Key
	secretKey := s.settings.GetTurnstileSecretKey(ctx)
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
		if _, isSubsite := s.resolveSubsiteTenant(ctx); isSubsite {
			logger.LegacyPrintf("service.turnstile", "[Turnstile] Hostname validation failed for subsite (verified_host=%q): %v", truncateTurnstileLogValue(result.Hostname), err)
		} else {
			logger.LegacyPrintf("service.turnstile", "[Turnstile] Hostname validation failed (verified_host=%q; for cross-root-domain deployments configure frontend_url / server.frontend_url or subsite.reserved_domains): %v", truncateTurnstileLogValue(result.Hostname), err)
		}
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

// validateVerifiedHostname enforces strict Turnstile hostname isolation while
// supporting both single-domain and split-domain (frontend vs. api_base_url)
// deployments without ever trusting client-supplied Host/Origin headers:
//   - On an active subsite request, the token hostname MUST strictly match that
//     tenant's domain (and empty hostnames are rejected).
//   - On a main-site request (no subsite tenant in context):
//     1. Active subsite domains are NEVER accepted.
//     2. Storage errors while loading main-site host settings fail closed so a
//     transient DB error cannot relax strict allowlist enforcement.
//     3. Explicitly configured main-site hosts (DB/config frontend_url,
//     Subsite.ReservedDomains, and explicit non-wildcard CORS.AllowedOrigins)
//     are strictly enforced, along with their apex <-> www. sibling for valid
//     registrable domains (e.g. example.com <-> www.example.com) and
//     api_base_url itself.
//     4. When no explicit main-site host is configured and only api_base_url is
//     set (e.g. https://api.example.com), api_base_url itself plus strictly
//     its registrable root apex and www. sibling (example.com and
//     www.example.com via publicsuffix.EffectiveTLDPlusOne) are allowed.
//     Other sibling subdomains (e.g. evil.example.com) and unrelated root
//     domains are strictly rejected (cross-root-domain deployments must set
//     frontend_url / server.frontend_url or subsite.reserved_domains).
//     5. If no main-site host and no api_base_url are configured at all
//     (fresh/test setups), non-subsite verified tokens remain allowed.
//
// Empty hostnames are allowed on main-site requests for backward compatibility
// with minimal unit-test mocks.
// ValidateVerifiedHostname exposes hostname isolation checks for host-level compatibility tests.
func (s *TurnstileService) ValidateVerifiedHostname(ctx context.Context, rawHostname string) error {
	return s.validateVerifiedHostname(ctx, rawHostname)
}

func (s *TurnstileService) validateVerifiedHostname(ctx context.Context, rawHostname string) error {
	if s.hasUnsafeChars(rawHostname) {
		return ErrTurnstileVerificationFailed
	}
	trimmed := strings.TrimSpace(rawHostname)
	if trimmed == "" {
		if tenant, ok := s.resolveSubsiteTenant(ctx); ok && tenant != nil {
			return ErrTurnstileVerificationFailed
		}
		return nil
	}
	bareHost, ok := s.stripHostPort(trimmed)
	if !ok {
		return ErrTurnstileVerificationFailed
	}
	normalized := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(bareHost), "."))
	if normalized == "" {
		return ErrTurnstileVerificationFailed
	}

	// When the request is scoped to a subsite tenant, bind the Turnstile token
	// strictly to that active tenant's verified domain (blocks cross-tenant reuse).
	if tenant, ok := s.resolveSubsiteTenant(ctx); ok && tenant != nil {
		if !tenant.Active {
			return ErrTurnstileVerificationFailed
		}
		tenantDomain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(tenant.Domain), "."))
		if tenantDomain != "" && normalized == tenantDomain {
			return nil
		}
		return ErrTurnstileVerificationFailed
	}

	// Main-site request: NEVER accept a token solved on an active subsite domain.
	if s.subsiteDomainChecker != nil && s.subsiteDomainChecker.IsActiveDomain(ctx, normalized) {
		return ErrTurnstileVerificationFailed
	}

	explicitHosts, apiBaseHost, err := s.collectMainSiteHosts(ctx)
	if err != nil {
		return ErrTurnstileVerificationFailed
	}
	for _, host := range explicitHosts {
		if turnstileHostMatches(host, normalized, true) {
			return nil
		}
	}
	if apiBaseHost != "" && turnstileHostMatches(apiBaseHost, normalized, true) {
		return nil
	}

	// When explicit main-site hosts (frontend_url / ReservedDomains / CORS origins)
	// are configured, enforce them strictly.
	if len(explicitHosts) > 0 {
		return ErrTurnstileVerificationFailed
	}

	// Only api_base_url is configured (no explicit frontend host): allow strictly
	// the registrable root apex and its www. sibling derived from api_base_url
	// (e.g. api.example.com -> example.com / www.example.com), never arbitrary
	// sibling subdomains (evil.example.com) or unrelated root domains.
	if apiBaseHost != "" {
		if apex, ok := s.registrableApexFromHost(apiBaseHost); ok && turnstileHostMatches(apex, normalized, true) {
			return nil
		}
		return ErrTurnstileVerificationFailed
	}

	// Completely unconfigured main site (fresh/test setups): non-subsite tokens allowed.
	return nil
}

func (s *TurnstileService) collectMainSiteHosts(ctx context.Context) (explicitHosts []string, apiBaseHost string, err error) {
	if s == nil || s.settings == nil {
		return nil, "", nil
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

	frontendURL, apiBase, cfg, readErr := s.settings.LoadMainSiteHostSettings(ctx)
	if readErr != nil {
		return nil, "", readErr
	}
	if frontendURL != "" {
		addExplicit(s.extractTurnstileURLHost(frontendURL))
	}
	if apiBase != "" {
		apiBaseHost = s.extractTurnstileURLHost(apiBase)
	}
	if cfg != nil {
		addExplicit(s.extractTurnstileURLHost(cfg.Server.FrontendURL))
		for _, reserved := range cfg.Subsite.ReservedDomains {
			addExplicit(s.extractTurnstileReservedHost(reserved))
		}
		for _, origin := range cfg.CORS.AllowedOrigins {
			addExplicit(s.extractTurnstileCORSOriginHost(origin))
		}
	}
	return explicitHosts, apiBaseHost, nil
}

func (s *TurnstileService) extractTurnstileURLHost(raw string) string {
	if s.hasUnsafeChars(raw) {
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
	if host == "" || s.hasUnsafeChars(host) {
		return ""
	}
	return host
}

func (s *TurnstileService) extractTurnstileReservedHost(raw string) string {
	if s.hasUnsafeChars(raw) {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
	if host == "" || strings.Contains(host, "*") || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ""
	}
	bare, ok := s.stripHostPort(host)
	if !ok {
		return ""
	}
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(bare), "."))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ""
	}
	return host
}

func (s *TurnstileService) extractTurnstileCORSOriginHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "*" {
		return ""
	}
	host := s.extractTurnstileURLHost(raw)
	if host == "" || strings.Contains(host, "*") || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ""
	}
	if _, err := s.normalizePublicDomain(host); err != nil {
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

// registrableApexFromHost returns the registrable root domain (eTLD+1) for any
// valid public domain host (e.g. "api.example.com" -> "example.com",
// "api.example.co.uk" -> "example.co.uk"). IP literals, localhost/internal
// domains, and bare public suffixes return ("", false).
func (s *TurnstileService) registrableApexFromHost(host string) (string, bool) {
	normalized, err := s.normalizePublicDomain(host)
	if err != nil {
		return "", false
	}
	eTLDPlusOne, err := publicsuffix.EffectiveTLDPlusOne(normalized)
	if err != nil || eTLDPlusOne == "" {
		return "", false
	}
	return eTLDPlusOne, true
}

// IsEnabled 检查 Turnstile 是否启用
func (s *TurnstileService) IsEnabled(ctx context.Context) bool {
	if s == nil || s.settings == nil {
		return false
	}
	return s.settings.IsTurnstileEnabled(ctx)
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
