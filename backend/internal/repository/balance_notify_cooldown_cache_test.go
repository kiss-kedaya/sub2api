package repository

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestRedisBalanceNotifyCooldownCache_AcquireAndPTTL(t *testing.T) {
	require.Nil(t, NewBalanceNotifyCooldownCache(nil))

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	cache := NewBalanceNotifyCooldownCache(rdb)
	checker, ok := cache.(interface {
		HasCooldown(ctx context.Context, key string) (bool, error)
	})
	require.True(t, ok)
	ctx := context.Background()

	active, err := checker.HasCooldown(ctx, "balance_notify:low_push_cd:10814")
	require.NoError(t, err)
	require.False(t, active)

	acquired, retryAfter, err := cache.AcquireCooldown(ctx, "balance_notify:low_push_cd:10814", time.Minute)
	require.NoError(t, err)
	require.True(t, acquired)
	require.Equal(t, time.Minute, retryAfter)

	active, err = checker.HasCooldown(ctx, "balance_notify:low_push_cd:10814")
	require.NoError(t, err)
	require.True(t, active)

	// 20s later: still held by another replica, returns ~40s remaining PTTL.
	mr.FastForward(20 * time.Second)
	acquired, retryAfter, err = cache.AcquireCooldown(ctx, "balance_notify:low_push_cd:10814", time.Minute)
	require.NoError(t, err)
	require.False(t, acquired)
	require.Greater(t, retryAfter, 35*time.Second)
	require.LessOrEqual(t, retryAfter, 40*time.Second)

	// Past expiry: HasCooldown is false and next acquisition succeeds cleanly.
	mr.FastForward(41 * time.Second)
	active, err = checker.HasCooldown(ctx, "balance_notify:low_push_cd:10814")
	require.NoError(t, err)
	require.False(t, active)
	acquired, retryAfter, err = cache.AcquireCooldown(ctx, "balance_notify:low_push_cd:10814", time.Minute)
	require.NoError(t, err)
	require.True(t, acquired)
	require.Equal(t, time.Minute, retryAfter)

	// ReleaseCooldown immediately deletes the key so failed/skipped sends can retry.
	releaser, ok := cache.(interface {
		ReleaseCooldown(ctx context.Context, key string) error
	})
	require.True(t, ok)
	require.NoError(t, releaser.ReleaseCooldown(ctx, "balance_notify:low_push_cd:10814"))
	active, err = checker.HasCooldown(ctx, "balance_notify:low_push_cd:10814")
	require.NoError(t, err)
	require.False(t, active)
}
