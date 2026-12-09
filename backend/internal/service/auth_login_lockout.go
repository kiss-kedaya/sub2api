package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/redis/go-redis/v9"
)

const (
	loginLockoutKeyPrefix   = "auth:login:fail:"
	loginLockoutMaxFailures = 10
	loginLockoutTTLSeconds  = 900 // 15 minutes
	loginLockoutTimeout     = 2 * time.Second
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

var (
	// KEYS[1] = auth:login:fail:<sha256(lower(email))>
	// ARGV[1] = threshold (10), ARGV[2] = ttl seconds (900)
	// Returns {count, pttl_ms}
	loginLockoutCheckScript = redis.NewScript(`
local raw = redis.call('GET', KEYS[1])
if not raw then
  return {0, 0}
end
local count = tonumber(raw) or 0
local pttl = redis.call('PTTL', KEYS[1])
if count > 0 and pttl < 0 then
  local ttl = tonumber(ARGV[2]) or 900
  redis.call('EXPIRE', KEYS[1], ttl)
  pttl = ttl * 1000
end
return {count, pttl}
`)

	// KEYS[1] = auth:login:fail:<sha256(lower(email))>
	// ARGV[1] = threshold (10), ARGV[2] = ttl seconds (900)
	// Returns {count, pttl_ms}
	loginLockoutFailScript = redis.NewScript(`
local count = redis.call('INCR', KEYS[1])
local threshold = tonumber(ARGV[1]) or 10
local ttl = tonumber(ARGV[2]) or 900
if count == 1 or count >= threshold or redis.call('TTL', KEYS[1]) < 0 then
  redis.call('EXPIRE', KEYS[1], ttl)
end
local pttl = redis.call('PTTL', KEYS[1])
if pttl < 0 then
  pttl = ttl * 1000
end
return {count, pttl}
`)
)

// RedisLoginLockoutStore implements LoginLockoutStore on Redis with bounded TTL
// (EX 900, safe under noeviction) and fail-open behavior on Redis outages.
type RedisLoginLockoutStore struct {
	redis *redis.Client
}

// NewRedisLoginLockoutStore creates a Redis-backed per-email lockout store.
func NewRedisLoginLockoutStore(redisClient *redis.Client) *RedisLoginLockoutStore {
	if redisClient == nil {
		return nil
	}
	return &RedisLoginLockoutStore{redis: redisClient}
}

// LoginLockoutKey computes auth:login:fail:<sha256(lower(trim(email)))>.
func LoginLockoutKey(email string) string {
	normalized := strings.ToLower(strings.TrimSpace(email))
	sum := sha256.Sum256([]byte(normalized))
	return loginLockoutKeyPrefix + hex.EncodeToString(sum[:])
}

func (s *RedisLoginLockoutStore) IsLocked(ctx context.Context, email string) (bool, time.Duration) {
	if s == nil || s.redis == nil || strings.TrimSpace(email) == "" {
		return false, 0
	}
	opCtx, cancel := context.WithTimeout(ctx, loginLockoutTimeout)
	defer cancel()

	key := LoginLockoutKey(email)
	res, err := loginLockoutCheckScript.Run(opCtx, s.redis, []string{key}, loginLockoutMaxFailures, loginLockoutTTLSeconds).Int64Slice()
	if err != nil || len(res) < 2 {
		slog.Warn("auth login lockout check failed; failing open", "error", err)
		return false, 0
	}
	if res[0] >= loginLockoutMaxFailures && res[1] > 0 {
		return true, time.Duration(res[1]) * time.Millisecond
	}
	return false, 0
}

func (s *RedisLoginLockoutStore) RecordFailure(ctx context.Context, email string) (bool, time.Duration) {
	if s == nil || s.redis == nil || strings.TrimSpace(email) == "" {
		return false, 0
	}
	opCtx, cancel := context.WithTimeout(ctx, loginLockoutTimeout)
	defer cancel()

	key := LoginLockoutKey(email)
	res, err := loginLockoutFailScript.Run(opCtx, s.redis, []string{key}, loginLockoutMaxFailures, loginLockoutTTLSeconds).Int64Slice()
	if err != nil || len(res) < 2 {
		slog.Warn("auth login lockout increment failed; failing open", "error", err)
		return false, 0
	}
	if res[0] >= loginLockoutMaxFailures {
		retryAfter := time.Duration(res[1]) * time.Millisecond
		if retryAfter <= 0 {
			retryAfter = time.Duration(loginLockoutTTLSeconds) * time.Second
		}
		return true, retryAfter
	}
	return false, 0
}

func (s *RedisLoginLockoutStore) Clear(ctx context.Context, email string) error {
	if s == nil || s.redis == nil || strings.TrimSpace(email) == "" {
		return nil
	}
	opCtx, cancel := context.WithTimeout(ctx, loginLockoutTimeout)
	defer cancel()

	if err := s.redis.Del(opCtx, LoginLockoutKey(email)).Err(); err != nil {
		slog.Warn("auth login lockout clear failed", "error", err)
		return err
	}
	return nil
}

// SetLoginLockoutStore configures the per-email failed-login lockout store.
func (s *AuthService) SetLoginLockoutStore(store LoginLockoutStore) {
	if s == nil {
		return
	}
	s.loginLockout = store
}

// SetLoginLockoutRedis wires a Redis-backed per-email lockout store onto AuthService.
func (s *AuthService) SetLoginLockoutRedis(redisClient *redis.Client) {
	if s == nil {
		return
	}
	if redisClient == nil {
		s.loginLockout = nil
		return
	}
	s.loginLockout = NewRedisLoginLockoutStore(redisClient)
}

// CheckLoginLockout reports whether email is currently locked out.
func (s *AuthService) CheckLoginLockout(ctx context.Context, email string) (bool, time.Duration) {
	if s == nil || s.loginLockout == nil {
		return false, 0
	}
	return s.loginLockout.IsLocked(ctx, email)
}

// RecordFailedLogin records a failed login attempt for email (existing or not)
// and reports whether this attempt triggered or extended the lockout.
func (s *AuthService) RecordFailedLogin(ctx context.Context, email string) (bool, time.Duration) {
	if s == nil || s.loginLockout == nil {
		return false, 0
	}
	return s.loginLockout.RecordFailure(ctx, email)
}

// ClearLoginLockout clears the failed-login counter/lockout for email.
func (s *AuthService) ClearLoginLockout(ctx context.Context, email string) error {
	if s == nil || s.loginLockout == nil {
		return nil
	}
	return s.loginLockout.Clear(ctx, email)
}
