package service

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
)

const (
	DefaultRegistrationIPLimitCount       = 3
	MinRegistrationIPLimitCount           = 1
	MaxRegistrationIPLimitCount           = 1000
	DefaultRegistrationIPLimitWindowHours = 24
	MinRegistrationIPLimitWindowHours     = 0
	MaxRegistrationIPLimitWindowHours     = 8760
)

var ErrRegistrationIPLimitExceeded = infraerrors.TooManyRequests(
	"REGISTRATION_IP_LIMIT_EXCEEDED",
	"registration limit reached for this IP address",
)

type registrationClientIPContextKey struct{}

// WithRegistrationClientIP attaches the trusted client IP for self-registration
// rate/cap enforcement. Admin/subsite-owner manual user creation does not set this.
func WithRegistrationClientIP(ctx context.Context, rawIP string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, registrationClientIPContextKey{}, strings.TrimSpace(rawIP))
}

// RegistrationClientIPFromContext returns the trusted client IP attached by HTTP
// self-registration handlers, or empty string if absent.
func RegistrationClientIPFromContext(ctx context.Context) string {
	rawIP, _ := registrationClientIPFromContextWithPresence(ctx)
	return rawIP
}

func registrationClientIPFromContextWithPresence(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	v, ok := ctx.Value(registrationClientIPContextKey{}).(string)
	if !ok {
		return "", false
	}
	return strings.TrimSpace(v), true
}

func parseRegistrationClientAddr(rawIP string) (netip.Addr, bool) {
	trimmed := strings.TrimSpace(rawIP)
	if trimmed == "" {
		return netip.Addr{}, false
	}
	if host, _, err := net.SplitHostPort(trimmed); err == nil {
		trimmed = strings.TrimSpace(host)
	}
	trimmed = strings.TrimPrefix(trimmed, "[")
	trimmed = strings.TrimSuffix(trimmed, "]")
	addr, err := netip.ParseAddr(trimmed)
	if err != nil {
		return netip.Addr{}, false
	}
	addr = addr.WithZone("").Unmap()
	if !addr.IsValid() {
		return netip.Addr{}, false
	}
	return addr, true
}

// NormalizeRegistrationIPKey normalizes a client IP for per-IP registration counting:
// IPv4 addresses keep their exact canonical representation; IPv6 addresses are masked
// to their /64 prefix (consistent with iprisk). Returns "" for empty/invalid inputs.
func NormalizeRegistrationIPKey(rawIP string) string {
	addr, ok := parseRegistrationClientAddr(rawIP)
	if !ok {
		return ""
	}
	if addr.Is6() {
		return netip.PrefixFrom(addr, 64).Masked().String()
	}
	return addr.String()
}

// NormalizeRegistrationRawIP returns the canonical unmapped IP string without port or zone.
func NormalizeRegistrationRawIP(rawIP string) string {
	addr, ok := parseRegistrationClientAddr(rawIP)
	if !ok {
		return ""
	}
	return addr.String()
}

// RegistrationIPLimitPolicy describes the active per-IP self-registration cap.
type RegistrationIPLimitPolicy struct {
	Enabled     bool
	MaxCount    int
	WindowHours int // 0 = all-time permanent cap, >0 = rolling window in hours
}

// RegistrationIPGuard carries the resolved client IP key and active cap into the
// repository's atomic user-creation transaction.
type RegistrationIPGuard struct {
	IPKey       string
	RawIP       string
	MaxCount    int
	WindowHours int
}

// RegistrationGuardOptions specifies atomic registration guards executed inside
// userRepository's transaction under advisory locks.
type RegistrationGuardOptions struct {
	GuardEmailAlias bool
	DomainLimit     string
	IPLimit         *RegistrationIPGuard
}

// RegistrationIPRepository provides atomic per-IP registration counting,
// guarded user creation, and rollback cleanup for aborted OAuth registrations.
type RegistrationIPRepository interface {
	CountRegistrationsByIP(ctx context.Context, ipKey string, since *time.Time) (int, error)
	CreateWithRegistrationGuards(ctx context.Context, user *User, opts RegistrationGuardOptions) error
	DeleteRegistrationIPByUserID(ctx context.Context, userID int64) error
}

func parseRegistrationIPLimitCount(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultRegistrationIPLimitCount
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < MinRegistrationIPLimitCount || v > MaxRegistrationIPLimitCount {
		return DefaultRegistrationIPLimitCount
	}
	return v
}

func parseRegistrationIPLimitWindowHours(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultRegistrationIPLimitWindowHours
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < MinRegistrationIPLimitWindowHours || v > MaxRegistrationIPLimitWindowHours {
		return DefaultRegistrationIPLimitWindowHours
	}
	return v
}

// IsRegistrationIPLimitEnabled reports whether same-IP registration limiting is active.
func (s *SettingService) IsRegistrationIPLimitEnabled(ctx context.Context) bool {
	if s == nil || s.settingRepo == nil {
		return false
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyRegistrationIPLimitEnabled)
	if err != nil {
		return false
	}
	return value == "true"
}

// GetRegistrationIPLimitPolicy loads the active same-IP registration limit settings.
// Fails closed on storage errors other than ErrSettingNotFound so transient DB errors
// cannot silently bypass an enabled limit.
func (s *SettingService) GetRegistrationIPLimitPolicy(ctx context.Context) (RegistrationIPLimitPolicy, error) {
	policy := RegistrationIPLimitPolicy{
		Enabled:     false,
		MaxCount:    DefaultRegistrationIPLimitCount,
		WindowHours: DefaultRegistrationIPLimitWindowHours,
	}
	if s == nil || s.settingRepo == nil {
		return policy, nil
	}
	enabledRaw, err := s.settingRepo.GetValue(ctx, SettingKeyRegistrationIPLimitEnabled)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return policy, nil
		}
		return policy, err
	}
	if enabledRaw != "true" {
		return policy, nil
	}
	policy.Enabled = true

	countRaw, err := s.settingRepo.GetValue(ctx, SettingKeyRegistrationIPLimitCount)
	if err != nil && !errors.Is(err, ErrSettingNotFound) {
		return policy, err
	}
	if err == nil {
		policy.MaxCount = parseRegistrationIPLimitCount(countRaw)
	}

	windowRaw, err := s.settingRepo.GetValue(ctx, SettingKeyRegistrationIPLimitWindowHours)
	if err != nil && !errors.Is(err, ErrSettingNotFound) {
		return policy, err
	}
	if err == nil {
		policy.WindowHours = parseRegistrationIPLimitWindowHours(windowRaw)
	}

	return policy, nil
}

func (s *AuthService) resolveRegistrationIPGuard(ctx context.Context) (*RegistrationIPGuard, error) {
	if s == nil || s.settingService == nil {
		return nil, nil
	}
	rawIP, hasKey := registrationClientIPFromContextWithPresence(ctx)
	if !hasKey {
		// Internal/admin/unit-test callers that never attached an HTTP client IP key skip cleanly.
		return nil, nil
	}
	policy, err := s.settingService.GetRegistrationIPLimitPolicy(ctx)
	if err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to read registration IP limit policy: %v", err)
		return nil, ErrServiceUnavailable
	}
	if !policy.Enabled {
		return nil, nil
	}
	ipKey := NormalizeRegistrationIPKey(rawIP)
	if ipKey == "" {
		// Fail closed: an HTTP registration handler attached the key while IP limiting is enabled,
		// so an empty/unparseable trusted IP must not silently bypass the per-IP cap.
		logger.LegacyPrintf("service.auth", "[Auth] Registration IP limit enabled but trusted client IP is empty or invalid; failing closed")
		return nil, ErrServiceUnavailable
	}
	return &RegistrationIPGuard{
		IPKey:       ipKey,
		RawIP:       NormalizeRegistrationRawIP(rawIP),
		MaxCount:    policy.MaxCount,
		WindowHours: policy.WindowHours,
	}, nil
}

func (s *AuthService) validateRegistrationIPLimit(ctx context.Context) error {
	guard, err := s.resolveRegistrationIPGuard(ctx)
	if err != nil || guard == nil {
		return err
	}
	ipRepo, ok := s.userRepo.(RegistrationIPRepository)
	if !ok {
		if s.entClient != nil {
			return ErrServiceUnavailable
		}
		return nil
	}
	var since *time.Time
	if guard.WindowHours > 0 {
		cutoff := time.Now().UTC().Add(-time.Duration(guard.WindowHours) * time.Hour)
		since = &cutoff
	}
	count, err := ipRepo.CountRegistrationsByIP(ctx, guard.IPKey, since)
	if err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to count registrations for IP key %s: %v", guard.IPKey, err)
		return ErrServiceUnavailable
	}
	if count >= guard.MaxCount {
		return ErrRegistrationIPLimitExceeded
	}
	return nil
}
