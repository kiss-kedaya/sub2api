package service

import (
	"context"
	"errors"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service/captcha"
)

// Vertical subpackage compatibility aliases: all captcha verification domain logic
// lives in internal/service/captcha while preserving 100% source compatibility for
// existing callers in handler, repository, wire, and sibling services.
const (
	AliyunCaptchaRegionCN    = captcha.AliyunCaptchaRegionCN
	AliyunCaptchaRegionSGP   = captcha.AliyunCaptchaRegionSGP
	TencentCaptchaRegionCN   = captcha.TencentCaptchaRegionCN
	TencentCaptchaRegionINTL = captcha.TencentCaptchaRegionINTL
)

var (
	ErrTurnstileVerificationFailed      = captcha.ErrTurnstileVerificationFailed
	ErrTurnstileNotConfigured           = captcha.ErrTurnstileNotConfigured
	ErrTurnstileInvalidSecretKey        = captcha.ErrTurnstileInvalidSecretKey
	ErrAliyunCaptchaVerificationFailed  = captcha.ErrAliyunCaptchaVerificationFailed
	ErrAliyunCaptchaNotConfigured       = captcha.ErrAliyunCaptchaNotConfigured
	ErrCaptchaInvalidCredentials        = captcha.ErrCaptchaInvalidCredentials
	ErrTencentCaptchaVerificationFailed = captcha.ErrTencentCaptchaVerificationFailed
	ErrTencentCaptchaNotConfigured      = captcha.ErrTencentCaptchaNotConfigured
)

type (
	TurnstileVerifier            = captcha.TurnstileVerifier
	SubsiteActiveDomainChecker   = captcha.SubsiteActiveDomainChecker
	TurnstileVerifyResponse      = captcha.TurnstileVerifyResponse
	AliyunCaptchaCredentials     = captcha.AliyunCaptchaCredentials
	AliyunCaptchaVerifyResult    = captcha.AliyunCaptchaVerifyResult
	AliyunCaptchaAPIError        = captcha.AliyunCaptchaAPIError
	AliyunCaptchaVerifier        = captcha.AliyunCaptchaVerifier
	TencentCaptchaProof          = captcha.TencentCaptchaProof
	TencentCaptchaCredentials    = captcha.TencentCaptchaCredentials
	TencentCaptchaVerifyResponse = captcha.TencentCaptchaVerifyResponse
	TencentCaptchaVerifier       = captcha.TencentCaptchaVerifier
)

func normalizeAliyunCaptchaRegion(value string) string {
	return captcha.NormalizeAliyunCaptchaRegion(value)
}

func normalizeTencentCaptchaRegion(value string) string {
	return captcha.NormalizeTencentCaptchaRegion(value)
}

func parseTencentCaptchaCredentials(config TencentCaptchaConfig) (TencentCaptchaCredentials, bool) {
	return captcha.ParseTencentCaptchaCredentials(toCaptchaTencentConfig(config))
}

type turnstileSettingsAdapter struct {
	settingService *SettingService
}

func (a *turnstileSettingsAdapter) IsTurnstileEnabled(ctx context.Context) bool {
	if a == nil || a.settingService == nil {
		return false
	}
	return a.settingService.IsTurnstileEnabled(ctx)
}

func (a *turnstileSettingsAdapter) GetTurnstileSecretKey(ctx context.Context) string {
	if a == nil || a.settingService == nil {
		return ""
	}
	return a.settingService.GetTurnstileSecretKey(ctx)
}

func (a *turnstileSettingsAdapter) LoadMainSiteHostSettings(ctx context.Context) (frontendURL, apiBaseURL string, cfg *config.Config, err error) {
	if a == nil || a.settingService == nil {
		return "", "", nil, nil
	}
	if a.settingService.settingRepo != nil {
		rawFrontend, readErr := a.settingService.settingRepo.GetValue(ctx, SettingKeyFrontendURL)
		if readErr != nil {
			if !errors.Is(readErr, ErrSettingNotFound) {
				return "", "", nil, readErr
			}
		} else {
			frontendURL = rawFrontend
		}
		rawAPIBase, readErr := a.settingService.settingRepo.GetValue(ctx, SettingKeyAPIBaseURL)
		if readErr != nil {
			if !errors.Is(readErr, ErrSettingNotFound) {
				return "", "", nil, readErr
			}
		} else {
			apiBaseURL = rawAPIBase
		}
	}
	return frontendURL, apiBaseURL, a.settingService.cfg, nil
}

type tencentCaptchaSettingsAdapter struct {
	settingService *SettingService
}

func (a *tencentCaptchaSettingsAdapter) GetCaptchaProviderConfig(ctx context.Context) (captcha.CaptchaProviderConfig, error) {
	if a == nil || a.settingService == nil {
		return captcha.CaptchaProviderConfig{}, nil
	}
	cfg, err := a.settingService.GetCaptchaProviderConfig(ctx)
	if err != nil {
		return captcha.CaptchaProviderConfig{}, err
	}
	return captcha.CaptchaProviderConfig{
		TurnstileEnabled:   cfg.TurnstileEnabled,
		TurnstileSecretKey: cfg.TurnstileSecretKey,
		Tencent:            toCaptchaTencentConfig(cfg.Tencent),
		Aliyun:             toCaptchaAliyunConfig(cfg.Aliyun),
	}, nil
}

func toCaptchaTencentConfig(c TencentCaptchaConfig) captcha.TencentCaptchaConfig {
	return captcha.TencentCaptchaConfig{
		Enabled:        c.Enabled,
		AppID:          c.AppID,
		AppSecretKey:   c.AppSecretKey,
		CloudSecretID:  c.CloudSecretID,
		CloudSecretKey: c.CloudSecretKey,
		Region:         c.Region,
	}
}

func toCaptchaAliyunConfig(c AliyunCaptchaConfig) captcha.AliyunCaptchaConfig {
	return captcha.AliyunCaptchaConfig{
		Enabled:         c.Enabled,
		AccessKeyID:     c.AccessKeyID,
		AccessKeySecret: c.AccessKeySecret,
		SceneID:         c.SceneID,
		Region:          c.Region,
	}
}

// TurnstileService wraps captcha.TurnstileService while keeping package-level
// source compatibility for existing callers and tests.
type TurnstileService struct {
	*captcha.TurnstileService
	verifier TurnstileVerifier
}

// NewTurnstileService 创建 Turnstile 服务实例
func NewTurnstileService(settingService *SettingService, verifier TurnstileVerifier) *TurnstileService {
	var settings captcha.TurnstileSettings
	if settingService != nil {
		settings = &turnstileSettingsAdapter{settingService: settingService}
	}
	inner := captcha.NewTurnstileService(settings, verifier)
	inner.SetRuntimeHooks(captcha.TurnstileRuntimeHooks{
		ResolveTenant: func(ctx context.Context) (*captcha.SubsiteTenantInfo, bool) {
			tenant, ok := SubsiteTenantFromContext(ctx)
			if !ok || tenant == nil {
				return nil, false
			}
			return &captcha.SubsiteTenantInfo{
				Domain: tenant.Domain,
				Active: tenant.IsActive(),
			}, true
		},
		HasUnsafeChars:        hasUnsafeSubsiteChars,
		StripHostPort:         StripHostPort,
		NormalizePublicDomain: NormalizeSubsiteDomain,
	})
	return &TurnstileService{
		TurnstileService: inner,
		verifier:         verifier,
	}
}

// SetSubsiteDomainChecker delegates to the underlying captcha.TurnstileService.
func (s *TurnstileService) SetSubsiteDomainChecker(checker SubsiteActiveDomainChecker) {
	if s == nil || s.TurnstileService == nil {
		return
	}
	s.TurnstileService.SetSubsiteDomainChecker(checker)
}

// VerifyToken delegates to the underlying captcha.TurnstileService.
func (s *TurnstileService) VerifyToken(ctx context.Context, token string, remoteIP string) error {
	if s == nil || s.TurnstileService == nil {
		return nil
	}
	return s.TurnstileService.VerifyToken(ctx, token, remoteIP)
}

// VerifyTokenWithSecret delegates to the underlying captcha.TurnstileService.
func (s *TurnstileService) VerifyTokenWithSecret(ctx context.Context, secretKey, token, remoteIP string) error {
	if s == nil || s.TurnstileService == nil {
		return ErrTurnstileNotConfigured
	}
	return s.TurnstileService.VerifyTokenWithSecret(ctx, secretKey, token, remoteIP)
}

// IsEnabled delegates to the underlying captcha.TurnstileService.
func (s *TurnstileService) IsEnabled(ctx context.Context) bool {
	if s == nil || s.TurnstileService == nil {
		return false
	}
	return s.TurnstileService.IsEnabled(ctx)
}

// ValidateSecretKey delegates to the underlying captcha.TurnstileService.
func (s *TurnstileService) ValidateSecretKey(ctx context.Context, secretKey string) error {
	if s == nil || s.TurnstileService == nil {
		return ErrTurnstileNotConfigured
	}
	return s.TurnstileService.ValidateSecretKey(ctx, secretKey)
}

func (s *TurnstileService) validateVerifiedHostname(ctx context.Context, rawHostname string) error {
	if s == nil || s.TurnstileService == nil {
		return ErrTurnstileVerificationFailed
	}
	return s.ValidateVerifiedHostname(ctx, rawHostname)
}

// AliyunCaptchaService wraps captcha.AliyunCaptchaService while keeping
// package-level source compatibility for existing callers and tests.
type AliyunCaptchaService struct {
	*captcha.AliyunCaptchaService
	verifier AliyunCaptchaVerifier
}

// NewAliyunCaptchaService constructs an AliyunCaptchaService backed by internal/service/captcha.
func NewAliyunCaptchaService(_ *SettingService, verifier AliyunCaptchaVerifier) *AliyunCaptchaService {
	return &AliyunCaptchaService{
		AliyunCaptchaService: captcha.NewAliyunCaptchaService(verifier),
		verifier:             verifier,
	}
}

// VerifyParamWithConfig delegates to captcha.AliyunCaptchaService.VerifyParamWithConfig.
func (s *AliyunCaptchaService) VerifyParamWithConfig(ctx context.Context, config AliyunCaptchaConfig, captchaVerifyParam string) error {
	if s == nil || s.AliyunCaptchaService == nil {
		return ErrAliyunCaptchaNotConfigured
	}
	return s.AliyunCaptchaService.VerifyParamWithConfig(ctx, toCaptchaAliyunConfig(config), captchaVerifyParam)
}

// ValidateCredentials delegates to captcha.AliyunCaptchaService.ValidateCredentials.
func (s *AliyunCaptchaService) ValidateCredentials(ctx context.Context, accessKeyID, accessKeySecret, sceneID, region string) error {
	if s == nil || s.AliyunCaptchaService == nil {
		return ErrAliyunCaptchaNotConfigured
	}
	return s.AliyunCaptchaService.ValidateCredentials(ctx, accessKeyID, accessKeySecret, sceneID, region)
}

// TencentCaptchaService wraps captcha.TencentCaptchaService while keeping
// package-level source compatibility for existing callers and tests.
type TencentCaptchaService struct {
	*captcha.TencentCaptchaService
}

// NewTencentCaptchaService constructs a TencentCaptchaService backed by internal/service/captcha.
func NewTencentCaptchaService(settingService *SettingService, verifier TencentCaptchaVerifier) *TencentCaptchaService {
	var settings captcha.TencentCaptchaSettings
	if settingService != nil {
		settings = &tencentCaptchaSettingsAdapter{settingService: settingService}
	}
	return &TencentCaptchaService{
		TencentCaptchaService: captcha.NewTencentCaptchaService(settings, verifier),
	}
}

// VerifyTicket delegates to captcha.TencentCaptchaService.VerifyTicket.
func (s *TencentCaptchaService) VerifyTicket(ctx context.Context, ticket, randstr, remoteIP string) error {
	if s == nil || s.TencentCaptchaService == nil {
		return ErrTencentCaptchaNotConfigured
	}
	return s.TencentCaptchaService.VerifyTicket(ctx, ticket, randstr, remoteIP)
}

// VerifyTicketWithConfig delegates to captcha.TencentCaptchaService.VerifyTicketWithConfig.
func (s *TencentCaptchaService) VerifyTicketWithConfig(ctx context.Context, config TencentCaptchaConfig, ticket, randstr, remoteIP string) error {
	if s == nil || s.TencentCaptchaService == nil {
		return ErrTencentCaptchaNotConfigured
	}
	return s.TencentCaptchaService.VerifyTicketWithConfig(ctx, toCaptchaTencentConfig(config), ticket, randstr, remoteIP)
}
