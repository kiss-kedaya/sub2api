package repository

import (
	"context"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

var balanceLowCooldownAcquireScript = redis.NewScript(`
if redis.call("SET", KEYS[1], "1", "PX", ARGV[1], "NX") then
	return {1, tonumber(ARGV[1])}
end
local pttl = redis.call("PTTL", KEYS[1])
if pttl < 0 then
	return {0, tonumber(ARGV[1])}
end
return {0, pttl}
`)

type redisBalanceNotifyCooldownCache struct {
	rdb *redis.Client
}

// NewBalanceNotifyCooldownCache creates a Redis-backed cluster cooldown store
// for BalanceNotifyService. Returns nil when rdb is nil.
func NewBalanceNotifyCooldownCache(rdb *redis.Client) service.BalanceNotifyCooldownCache {
	if rdb == nil {
		return nil
	}
	return &redisBalanceNotifyCooldownCache{rdb: rdb}
}

func (c *redisBalanceNotifyCooldownCache) AcquireCooldown(ctx context.Context, key string, ttl time.Duration) (bool, time.Duration, error) {
	if c == nil || c.rdb == nil {
		return true, ttl, nil
	}
	ttlMs := ttl.Milliseconds()
	if ttlMs <= 0 {
		ttlMs = 1000
	}
	res, err := balanceLowCooldownAcquireScript.Run(ctx, c.rdb, []string{key}, ttlMs).Int64Slice()
	if err != nil {
		return false, 0, err
	}
	if len(res) < 2 {
		return true, ttl, nil
	}
	return res[0] == 1, time.Duration(res[1]) * time.Millisecond, nil
}

// HasCooldown reports whether a cluster cooldown key currently exists in Redis
// without creating or extending it.
func (c *redisBalanceNotifyCooldownCache) HasCooldown(ctx context.Context, key string) (bool, error) {
	if c == nil || c.rdb == nil {
		return false, nil
	}
	n, err := c.rdb.Exists(ctx, key).Result()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ReleaseCooldown deletes a short-lived reservation/lease key in Redis so failed
// or skipped deliveries do not hold the reservation until TTL expiry.
func (c *redisBalanceNotifyCooldownCache) ReleaseCooldown(ctx context.Context, key string) error {
	if c == nil || c.rdb == nil || key == "" {
		return nil
	}
	return c.rdb.Del(ctx, key).Err()
}

// CooldownRemaining returns the remaining TTL for key (0 when absent or expired).
func (c *redisBalanceNotifyCooldownCache) CooldownRemaining(ctx context.Context, key string) (time.Duration, error) {
	if c == nil || c.rdb == nil || key == "" {
		return 0, nil
	}
	pttl, err := c.rdb.PTTL(ctx, key).Result()
	if err != nil {
		return 0, err
	}
	if pttl <= 0 {
		return 0, nil
	}
	return pttl, nil
}

// SetShortCooldown overwrites key with a short retry backoff TTL (e.g. 60s after
// total transient SMTP failure) so replicas neither swallow the whole 30m window
// nor hammer SMTP immediately.
func (c *redisBalanceNotifyCooldownCache) SetShortCooldown(ctx context.Context, key string, ttl time.Duration) error {
	if c == nil || c.rdb == nil || key == "" {
		return nil
	}
	if ttl <= 0 {
		return c.rdb.Del(ctx, key).Err()
	}
	return c.rdb.Set(ctx, key, "1", ttl).Err()
}
