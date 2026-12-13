package captcha

import (
	"context"
	"net"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
)

// Domain-local errors matching the shared ApplicationError wire codes so
// errors.Is checks match seamlessly across package boundaries.
var (
	ErrSettingNotFound    = infraerrors.NotFound("SETTING_NOT_FOUND", "setting not found")
	ErrServiceUnavailable = infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "service temporarily unavailable")
)

// TencentCaptchaConfig contains the credentials required by Tencent Cloud's
// ticket verification API. It must never be returned by a public handler.
type TencentCaptchaConfig struct {
	Enabled        bool
	AppID          string
	AppSecretKey   string
	CloudSecretID  string
	CloudSecretKey string
	Region         string
}

// AliyunCaptchaConfig contains the credentials required by Aliyun Captcha 2.0's
// server-side verification API. It must never be returned by a public handler.
type AliyunCaptchaConfig struct {
	Enabled         bool
	AccessKeyID     string
	AccessKeySecret string
	SceneID         string
	Region          string
}

// CaptchaProviderConfig aggregates active captcha provider settings for server-side verification.
type CaptchaProviderConfig struct {
	TurnstileEnabled   bool
	TurnstileSecretKey string
	Tencent            TencentCaptchaConfig
	Aliyun             AliyunCaptchaConfig
}

// TurnstileSettings is the narrow settings port required by TurnstileService.
type TurnstileSettings interface {
	IsTurnstileEnabled(ctx context.Context) bool
	GetTurnstileSecretKey(ctx context.Context) string
	LoadMainSiteHostSettings(ctx context.Context) (frontendURL, apiBaseURL string, cfg *config.Config, err error)
}

// TencentCaptchaSettings is the narrow settings port required by TencentCaptchaService.
type TencentCaptchaSettings interface {
	GetCaptchaProviderConfig(ctx context.Context) (CaptchaProviderConfig, error)
}

// SubsiteTenantInfo captures the minimal tenant state required for Turnstile hostname isolation.
type SubsiteTenantInfo struct {
	Domain string
	Active bool
}

// TurnstileRuntimeHooks injects host-level subsite tenant resolution and domain parsing
// so package captcha remains decoupled from package service.
type TurnstileRuntimeHooks struct {
	ResolveTenant         func(ctx context.Context) (*SubsiteTenantInfo, bool)
	HasUnsafeChars        func(value string) bool
	StripHostPort         func(rawHost string) (string, bool)
	NormalizePublicDomain func(raw string) (string, error)
}

func (s *TurnstileService) resolveSubsiteTenant(ctx context.Context) (*SubsiteTenantInfo, bool) {
	if s != nil && s.hooks.ResolveTenant != nil {
		return s.hooks.ResolveTenant(ctx)
	}
	return nil, false
}

func (s *TurnstileService) hasUnsafeChars(value string) bool {
	if s != nil && s.hooks.HasUnsafeChars != nil {
		return s.hooks.HasUnsafeChars(value)
	}
	return urlvalidator.HasControlOrBackslash(value)
}

func (s *TurnstileService) stripHostPort(rawHost string) (string, bool) {
	if s != nil && s.hooks.StripHostPort != nil {
		return s.hooks.StripHostPort(rawHost)
	}
	return defaultStripHostPort(rawHost)
}

func (s *TurnstileService) normalizePublicDomain(raw string) (string, error) {
	if s != nil && s.hooks.NormalizePublicDomain != nil {
		return s.hooks.NormalizePublicDomain(raw)
	}
	return defaultNormalizePublicDomain(raw)
}

func defaultStripHostPort(rawHost string) (string, bool) {
	if urlvalidator.HasControlOrBackslash(rawHost) {
		return "", false
	}
	rawHost = strings.TrimSpace(rawHost)
	if rawHost == "" || len(rawHost) > 300 {
		return "", false
	}
	if strings.ContainsAny(rawHost, " \t/@?#") {
		return "", false
	}
	if strings.HasPrefix(rawHost, "[") {
		return "", false
	}
	if strings.Contains(rawHost, ":") {
		host, portStr, err := net.SplitHostPort(rawHost)
		if err != nil || host == "" {
			return "", false
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port <= 0 || port > 65535 {
			return "", false
		}
		return host, true
	}
	return rawHost, true
}

func defaultNormalizePublicDomain(raw string) (string, error) {
	domain, err := urlvalidator.NormalizePublicDomain(raw)
	if err != nil {
		return "", ErrTurnstileVerificationFailed
	}
	return domain, nil
}
