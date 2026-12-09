package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	loginLockoutKeyPrefix = "auth:login:fail:"
	// LoginLockoutMaxFailures is the consecutive failure threshold before a 15-minute lockout.
	LoginLockoutMaxFailures = 10
	// LoginLockoutTTLSeconds is the bounded TTL (15 minutes, EX 900) enforced on lockout keys.
	LoginLockoutTTLSeconds = 900
)

// ErrLoginLocked is returned with HTTP 429 when an email accumulates too many
// consecutive failed login attempts within the lockout window.
var ErrLoginLocked = infraerrors.TooManyRequests("LOGIN_LOCKED", "too many failed login attempts, please try again later")

// LoginLockoutStore tracks per-email consecutive login failures in Redis.
// Implementations MUST fail open on store errors and ALWAYS enforce a bounded TTL.
type LoginLockoutStore interface {
	IsLocked(ctx context.Context, email string) (locked bool, retryAfter time.Duration)
	RecordFailure(ctx context.Context, email string) (locked bool, retryAfter time.Duration)
	Clear(ctx context.Context, email string) error
}

// LoginLockoutUnlocker exposes admin unlock capability without coupling admin
// handlers directly to AuthService internals.
type LoginLockoutUnlocker interface {
	ClearLoginLockout(ctx context.Context, email string) error
}

// LoginLockoutKey computes auth:login:fail:<sha256(lower(trim(email)))>.
func LoginLockoutKey(email string) string {
	normalized := strings.ToLower(strings.TrimSpace(email))
	sum := sha256.Sum256([]byte(normalized))
	return loginLockoutKeyPrefix + hex.EncodeToString(sum[:])
}

// SetLoginLockoutStore configures the per-email failed-login lockout store.
func (s *AuthService) SetLoginLockoutStore(store LoginLockoutStore) {
	if s == nil {
		return
	}
	s.loginLockout = store
}

// CheckLoginLockout reports whether email is currently locked out.
func (s *AuthService) CheckLoginLockout(ctx context.Context, email string) (bool, time.Duration) {
	if s == nil || s.loginLockout == nil {
		return false, 0
	}
	return s.loginLockout.IsLocked(ctx, email)
}

// RecordFailedLogin increments the failure counter for email and reports whether
// the account is now locked out along with the remaining retry duration.
func (s *AuthService) RecordFailedLogin(ctx context.Context, email string) (bool, time.Duration) {
	if s == nil || s.loginLockout == nil {
		return false, 0
	}
	return s.loginLockout.RecordFailure(ctx, email)
}

// ClearLoginLockout resets the failed-login counter for email.
func (s *AuthService) ClearLoginLockout(ctx context.Context, email string) error {
	if s == nil || s.loginLockout == nil {
		return nil
	}
	return s.loginLockout.Clear(ctx, email)
}
