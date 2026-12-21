//go:build unit

package repository

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestBalanceBurnRateCache_RecordPruneAndRead(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	cache := NewBalanceBurnRateCache(rdb)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 21, 12, 0, 15, 0, time.UTC)

	// Seed an old bucket >65m ago to confirm lazy cleanup.
	oldMin := t0.Unix()/60 - 70
	key := balanceBurnKeyPrefix + "42"
	require.NoError(t, rdb.HSet(ctx, key, balanceBurnBucketFieldPref+strconv.FormatInt(oldMin, 10), "500000").Err())

	require.NoError(t, cache.RecordSpends(ctx, map[int64]int64{42: 1_250_000}, t0))
	require.NoError(t, cache.RecordSpends(ctx, map[int64]int64{42: 750_000}, t0.Add(20*time.Second)))

	buckets, lastSpend, err := cache.GetSpendBuckets(ctx, 42)
	require.NoError(t, err)
	require.Equal(t, int64(2_000_000), buckets[t0.Unix()/60])
	_, stillHasOld := buckets[oldMin]
	require.False(t, stillHasOld, "bucket older than 65m must be pruned lazily")
	require.Equal(t, t0.Add(20*time.Second).Unix(), lastSpend.Unix())

	ttl := mr.TTL(key)
	require.Greater(t, ttl, time.Hour)
	require.LessOrEqual(t, ttl, time.Duration(balanceBurnKeyTTLSeconds)*time.Second)
}

func TestBalanceBurnRateCache_AtomicRunwayCAS(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	cache := NewBalanceBurnRateCache(rdb)
	ctx := context.Background()
	now := time.Date(2026, 12, 21, 12, 10, 0, 0, time.UTC)

	// Replica A claims 30m tier.
	wonA, err := cache.CompareAndSetRunwayState(ctx, 7, 0, service.RunwayTierState{
		LastTier:       30,
		LastBalance:    12.5,
		HasLastBalance: true,
		LastSentAt:     now,
		TierSentAt:     map[int]time.Time{30: now},
	}, true)
	require.NoError(t, err)
	require.True(t, wonA)

	// Replica B tries to claim 30m or looser 60m -> must lose CAS.
	wonB, err := cache.CompareAndSetRunwayState(ctx, 7, 0, service.RunwayTierState{LastTier: 30}, true)
	require.NoError(t, err)
	require.False(t, wonB)
	wonLoose, err := cache.CompareAndSetRunwayState(ctx, 7, 0, service.RunwayTierState{LastTier: 60}, true)
	require.NoError(t, err)
	require.False(t, wonLoose)

	// Replica B claiming tighter 10m succeeds.
	wonTighter, err := cache.CompareAndSetRunwayState(ctx, 7, 30, service.RunwayTierState{
		LastTier:       10,
		LastBalance:    4.2,
		HasLastBalance: true,
		LastSentAt:     now.Add(time.Minute),
		TierSentAt:     map[int]time.Time{30: now, 10: now.Add(time.Minute)},
	}, true)
	require.NoError(t, err)
	require.True(t, wonTighter)

	// Stale non-claim CAS expecting 30 must not clobber 10.
	updated, err := cache.CompareAndSetRunwayState(ctx, 7, 30, service.RunwayTierState{LastTier: 0}, false)
	require.NoError(t, err)
	require.False(t, updated)

	st, err := cache.GetRunwayState(ctx, 7)
	require.NoError(t, err)
	require.Equal(t, 10, st.LastTier)
	require.InDelta(t, 4.2, st.LastBalance, 0.0001)
	require.Equal(t, now.Unix(), st.TierSentAt[30].Unix())
	require.Equal(t, now.Add(time.Minute).Unix(), st.TierSentAt[10].Unix())
}

func TestBalanceNotifyCooldownCache_RemainingAndShortBackoff(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	c, ok := NewBalanceNotifyCooldownCache(rdb).(*redisBalanceNotifyCooldownCache)
	require.True(t, ok)
	ctx := context.Background()

	rem, err := c.CooldownRemaining(ctx, "balance_notify:low_email_cd:9")
	require.NoError(t, err)
	require.Zero(t, rem)

	acquired, _, err := c.AcquireCooldown(ctx, "balance_notify:low_email_cd:9", 30*time.Minute)
	require.NoError(t, err)
	require.True(t, acquired)

	rem, err = c.CooldownRemaining(ctx, "balance_notify:low_email_cd:9")
	require.NoError(t, err)
	require.Greater(t, rem, 29*time.Minute)

	require.NoError(t, c.SetShortCooldown(ctx, "balance_notify:low_email_cd:9", 60*time.Second))
	rem, err = c.CooldownRemaining(ctx, "balance_notify:low_email_cd:9")
	require.NoError(t, err)
	require.LessOrEqual(t, rem, 60*time.Second)
	require.Greater(t, rem, 50*time.Second)
}
