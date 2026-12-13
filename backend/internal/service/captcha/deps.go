package captcha

import (
	"context"
	"net"
	"net/netip"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"golang.org/x/net/idna"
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
	return defaultHasUnsafeChars(value)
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

func defaultHasUnsafeChars(value string) bool {
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c < 0x20 || c == 0x7f || c == '\\' {
			return true
		}
	}
	return false
}

func defaultStripHostPort(rawHost string) (string, bool) {
	if defaultHasUnsafeChars(rawHost) {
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
	if defaultHasUnsafeChars(raw) {
		return "", ErrTurnstileVerificationFailed
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ErrTurnstileVerificationFailed
	}
	if strings.ContainsAny(trimmed, " \t:/?#@*\\[]%") {
		return "", ErrTurnstileVerificationFailed
	}
	trimmed = strings.TrimSuffix(trimmed, ".")
	if trimmed == "" || strings.HasPrefix(trimmed, ".") || strings.HasSuffix(trimmed, ".") || strings.Contains(trimmed, "..") {
		return "", ErrTurnstileVerificationFailed
	}
	ascii, err := idna.Lookup.ToASCII(trimmed)
	if err != nil {
		return "", ErrTurnstileVerificationFailed
	}
	ascii = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(ascii), "."))
	if ascii == "" || len(ascii) > 253 {
		return "", ErrTurnstileVerificationFailed
	}
	if _, err := netip.ParseAddr(ascii); err == nil {
		return "", ErrTurnstileVerificationFailed
	}
	if net.ParseIP(ascii) != nil || looksLikeNonCanonicalIPv4(ascii) {
		return "", ErrTurnstileVerificationFailed
	}
	if ascii == "localhost" ||
		strings.HasSuffix(ascii, ".localhost") ||
		strings.HasSuffix(ascii, ".local") ||
		strings.HasSuffix(ascii, ".internal") ||
		strings.HasSuffix(ascii, ".invalid") ||
		strings.HasSuffix(ascii, ".arpa") {
		return "", ErrTurnstileVerificationFailed
	}
	labels := strings.Split(ascii, ".")
	if len(labels) < 2 {
		return "", ErrTurnstileVerificationFailed
	}
	tld := labels[len(labels)-1]
	if len(tld) < 2 || isAllASCIIHexOrDigits(tld, true) {
		return "", ErrTurnstileVerificationFailed
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return "", ErrTurnstileVerificationFailed
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return "", ErrTurnstileVerificationFailed
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return "", ErrTurnstileVerificationFailed
			}
		}
	}
	return ascii, nil
}

func looksLikeNonCanonicalIPv4(host string) bool {
	parts := strings.Split(host, ".")
	if len(parts) == 0 || len(parts) > 4 {
		return false
	}
	for _, p := range parts {
		if p == "" {
			return false
		}
		if strings.HasPrefix(p, "0x") || strings.HasPrefix(p, "0X") {
			if len(p) <= 2 || !isAllASCIIHexOrDigits(p[2:], false) {
				return false
			}
			continue
		}
		if !isAllASCIIHexOrDigits(p, true) {
			return false
		}
	}
	return true
}

func isAllASCIIHexOrDigits(s string, digitsOnly bool) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			continue
		}
		if !digitsOnly && ((c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			continue
		}
		return false
	}
	return true
}
