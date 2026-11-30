package service

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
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
		logger.LegacyPrintf("service.turnstile", "[Turnstile] Hostname validation failed: %v", err)
		return ErrTurnstileVerificationFailed
	}

	logger.LegacyPrintf("service.turnstile", "%s", "[Turnstile] Verification successful")
	return nil
}

// validateVerifiedHostname enforces strict Turnstile hostname isolation:
//   - On an active subsite request, the token hostname MUST match that tenant's domain.
//   - On a main-site request (no subsite tenant in context), active subsite domains
//     are NEVER accepted; when main-site hosts are configured (frontend_url, api_base_url,
//     or ReservedDomains), the hostname must match one of them. If no main-site host is
//     configured at all (fresh/test setups), non-subsite verified tokens remain allowed.
//
// Empty hostnames are allowed for backward compatibility with minimal unit-test mocks.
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

	// Main-site request: never accept a token solved on an active subsite domain.
	matched, hasConfiguredHost := s.matchMainSiteHost(ctx, normalized)
	if matched {
		return nil
	}
	if !hasConfiguredHost {
		if s.subsiteDomainChecker != nil && s.subsiteDomainChecker.IsActiveDomain(ctx, normalized) {
			return ErrTurnstileVerificationFailed
		}
		return nil
	}
	return ErrTurnstileVerificationFailed
}

func (s *TurnstileService) matchMainSiteHost(ctx context.Context, normalizedHost string) (matched bool, hasConfiguredHost bool) {
	if s == nil || s.settingService == nil {
		return false, false
	}
	var candidates []string
	if s.settingService.settingRepo != nil {
		candidates = append(candidates, s.settingService.GetFrontendURL(ctx))
	}
	if s.settingService.cfg != nil {
		candidates = append(candidates, s.settingService.cfg.Server.FrontendURL)
	}
	if s.settingService.settingRepo != nil {
		if apiBase, err := s.settingService.settingRepo.GetValue(ctx, SettingKeyAPIBaseURL); err == nil && strings.TrimSpace(apiBase) != "" {
			candidates = append(candidates, apiBase)
		}
	}
	for _, raw := range candidates {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" {
			continue
		}
		host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
		if host == "" {
			continue
		}
		hasConfiguredHost = true
		if host == normalizedHost {
			return true, true
		}
	}
	if s.settingService.cfg != nil {
		for _, reserved := range s.settingService.cfg.Subsite.ReservedDomains {
			host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(reserved), "."))
			if host == "" || strings.Contains(host, "*") || host == "localhost" || strings.HasSuffix(host, ".localhost") {
				continue
			}
			if bare, ok := StripHostPort(host); ok {
				host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(bare), "."))
			}
			if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
				continue
			}
			hasConfiguredHost = true
			if host == normalizedHost {
				return true, true
			}
		}
	}
	return false, hasConfiguredHost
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
