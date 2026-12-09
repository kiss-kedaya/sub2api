package repository

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const loginLockoutRedisTimeout = 2 * time.Second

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

// authLoginLockoutCache implements service.LoginLockoutStore on Redis with a
// bounded TTL (EX 900, safe under noeviction) and fail-open behavior on errors.
type authLoginLockoutCache struct {
	redis *redis.Client
}

var _ service.LoginLockoutStore = (*authLoginLockoutCache)(nil)

// NewAuthLoginLockoutCache creates a Redis-backed per-email login lockout store.
func NewAuthLoginLockoutCache(redisClient *redis.Client) service.LoginLockoutStore {
	if redisClient == nil {
		return nil
	}
	return &authLoginLockoutCache{redis: redisClient}
}

func (c *authLoginLockoutCache) IsLocked(ctx context.Context, email string) (bool, time.Duration) {
	if c == nil || c.redis == nil || strings.TrimSpace(email) == "" {
		return false, 0
	}
	opCtx, cancel := context.WithTimeout(ctx, loginLockoutRedisTimeout)
	defer cancel()

	key := service.LoginLockoutKey(email)
	res, err := loginLockoutCheckScript.Run(opCtx, c.redis, []string{key}, service.LoginLockoutMaxFailures, service.LoginLockoutTTLSeconds).Int64Slice()
	if err != nil || len(res) < 2 {
		slog.Warn("auth login lockout check failed; failing open", "error", err)
		return false, 0
	}
	if res[0] >= service.LoginLockoutMaxFailures && res[1] > 0 {
		return true, time.Duration(res[1]) * time.Millisecond
	}
	return false, 0
}

func (c *authLoginLockoutCache) RecordFailure(ctx context.Context, email string) (bool, time.Duration) {
	if c == nil || c.redis == nil || strings.TrimSpace(email) == "" {
		return false, 0
	}
	opCtx, cancel := context.WithTimeout(ctx, loginLockoutRedisTimeout)
	defer cancel()

	key := service.LoginLockoutKey(email)
	res, err := loginLockoutFailScript.Run(opCtx, c.redis, []string{key}, service.LoginLockoutMaxFailures, service.LoginLockoutTTLSeconds).Int64Slice()
	if err != nil || len(res) < 2 {
		slog.Warn("auth login lockout increment failed; failing open", "error", err)
		return false, 0
	}
	if res[0] >= service.LoginLockoutMaxFailures {
		retryAfter := time.Duration(res[1]) * time.Millisecond
		if retryAfter <= 0 {
			retryAfter = time.Duration(service.LoginLockoutTTLSeconds) * time.Second
		}
		return true, retryAfter
	}
	return false, 0
}

func (c *authLoginLockoutCache) Clear(ctx context.Context, email string) error {
	if c == nil || c.redis == nil || strings.TrimSpace(email) == "" {
		return nil
	}
	opCtx, cancel := context.WithTimeout(ctx, loginLockoutRedisTimeout)
	defer cancel()

	if err := c.redis.Del(opCtx, service.LoginLockoutKey(email)).Err(); err != nil {
		slog.Warn("auth login lockout clear failed", "error", err)
		return err
	}
	return nil
}
