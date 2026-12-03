//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestBillingCachePrefetchBillingEligibility_SinglePipeline(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { require.NoError(t, rdb.Close()) })

	cache, ok := NewBillingCache(rdb).(*billingCache)
	require.True(t, ok)
	ctx := context.Background()

	require.NoError(t, cache.SetUserBalance(ctx, 42, 88.5))
	dailyLimit := 25.0
	now := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, cache.SetUserPlatformQuotaCache(ctx, 42, "openai", &service.UserPlatformQuotaCacheEntry{
		DailyUsageUSD:    3.25,
		SchemaVersion:    service.UserPlatformQuotaCacheSchemaV1,
		DailyLimitUSD:    &dailyLimit,
		DailyWindowStart: &now,
	}, time.Hour))
	require.NoError(t, cache.SetAPIKeyRateLimit(ctx, 77, &service.APIKeyRateLimitCacheData{
		Usage5h:  1.5,
		Usage1d:  4.0,
		Usage7d:  9.0,
		Window5h: now.Unix(),
		Window1d: now.Unix(),
		Window7d: now.Unix(),
	}))

	res := cache.PrefetchBillingEligibility(ctx, 42, "openai", 77)
	require.True(t, res.BalanceFetched)
	require.NoError(t, res.BalanceErr)
	require.InDelta(t, 88.5, res.Balance, 1e-9)

	require.True(t, res.QuotaFetched)
	require.NoError(t, res.QuotaErr)
	require.True(t, res.QuotaFound)
	require.NotNil(t, res.QuotaEntry)
	require.InDelta(t, 3.25, res.QuotaEntry.DailyUsageUSD, 1e-9)
	require.NotNil(t, res.QuotaEntry.DailyLimitUSD)
	require.InDelta(t, 25.0, *res.QuotaEntry.DailyLimitUSD, 1e-9)

	require.True(t, res.RateLimitFetched)
	require.NoError(t, res.RateLimitErr)
	require.NotNil(t, res.RateLimit)
	require.InDelta(t, 1.5, res.RateLimit.Usage5h, 1e-9)

	// Misses on quota & rate-limit must not poison balance hit.
	miss := cache.PrefetchBillingEligibility(ctx, 42, "anthropic", 999)
	require.True(t, miss.BalanceFetched)
	require.NoError(t, miss.BalanceErr)
	require.InDelta(t, 88.5, miss.Balance, 1e-9)
	require.True(t, miss.QuotaFetched)
	require.NoError(t, miss.QuotaErr)
	require.False(t, miss.QuotaFound)
	require.Nil(t, miss.QuotaEntry)
	require.True(t, miss.RateLimitFetched)
	require.ErrorIs(t, miss.RateLimitErr, redis.Nil)
}

func TestGatewayCacheCrossRegionBatchOps(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { require.NoError(t, rdb.Close()) })

	cache, ok := NewGatewayCache(rdb).(*gatewayCache)
	require.True(t, ok)
	ctx := context.Background()

	// Independent TTL batch write (sub-millisecond entries must be skipped cleanly).
	require.NoError(t, cache.SetSessionAccountIDsWithTTLs(ctx, 10, []service.GatewaySessionTTLBinding{
		{SessionHash: "openai:primary", AccountID: 101, TTL: time.Hour},
		{SessionHash: "openai:legacy", AccountID: 101, TTL: 10 * time.Minute},
		{SessionHash: "openai:subms", AccountID: 101, TTL: 500 * time.Microsecond},
	}))
	_, err := cache.GetSessionAccountID(ctx, 10, "openai:subms")
	require.ErrorIs(t, err, service.ErrStickySessionNotFound)

	// Record failed accounts across two candidate groups.
	require.NoError(t, cache.InvalidateFailedSession(ctx, 10, 500, "other:sess", 201))
	require.NoError(t, cache.InvalidateFailedSession(ctx, 20, 500, "other:sess", 202))

	// Single-pipeline prefetch of sessions + failed accounts across both groups.
	sessions, failed, err := cache.PrefetchSessionAndFailedAccounts(
		ctx, 10, []string{"openai:primary", "openai:missing"}, []int64{10, 20}, 500,
	)
	require.NoError(t, err)
	require.Equal(t, int64(101), sessions["openai:primary"])
	require.Equal(t, int64(0), sessions["openai:missing"])
	require.Equal(t, []int64{201}, failed[10])
	require.Equal(t, []int64{202}, failed[20])

	// Batch failed-user-accounts lookup.
	failedBatch, err := cache.FailedUserAccountsBatch(ctx, []int64{10, 20}, 500)
	require.NoError(t, err)
	require.Equal(t, []int64{201}, failedBatch[10])
	require.Equal(t, []int64{202}, failedBatch[20])

	// Batch TTL refresh.
	require.NoError(t, cache.RefreshSessionTTLs(ctx, 10, []service.GatewaySessionTTLRefresh{
		{SessionHash: "openai:primary", TTL: 30 * time.Minute},
		{SessionHash: "openai:legacy", TTL: 5 * time.Minute},
	}))
	require.LessOrEqual(t, mr.TTL(buildSessionKey(10, "openai:legacy")), 5*time.Minute)

	// Batch invalidation across primary + legacy keys blocks re-binding failed account.
	require.NoError(t, cache.InvalidateFailedSessionsBatch(ctx, 10, 500, []string{"openai:primary", "openai:legacy"}, 101))
	_, err = cache.GetSessionAccountID(ctx, 10, "openai:primary")
	require.ErrorIs(t, err, service.ErrStickySessionNotFound)
	_, err = cache.GetSessionAccountID(ctx, 10, "openai:legacy")
	require.ErrorIs(t, err, service.ErrStickySessionNotFound)

	// Re-binding the just-failed account must be rejected by setHealthySessionScript.
	require.NoError(t, cache.SetSessionAccountIDsWithTTLs(ctx, 10, []service.GatewaySessionTTLBinding{
		{SessionHash: "openai:primary", AccountID: 101, TTL: time.Hour},
	}))
	_, err = cache.GetSessionAccountID(ctx, 10, "openai:primary")
	require.ErrorIs(t, err, service.ErrStickySessionNotFound)

	// Batch delete removes multiple keys in one DEL.
	require.NoError(t, cache.SetSessionAccountIDsWithTTLs(ctx, 10, []service.GatewaySessionTTLBinding{
		{SessionHash: "openai:k1", AccountID: 301, TTL: time.Hour},
		{SessionHash: "openai:k2", AccountID: 302, TTL: time.Hour},
	}))
	require.NoError(t, cache.DeleteSessionAccountIDs(ctx, 10, []string{"openai:k1", "openai:k2"}))
	_, err = cache.GetSessionAccountID(ctx, 10, "openai:k1")
	require.ErrorIs(t, err, service.ErrStickySessionNotFound)
	_, err = cache.GetSessionAccountID(ctx, 10, "openai:k2")
	require.ErrorIs(t, err, service.ErrStickySessionNotFound)
}

func TestBillingCacheUserPlatformQuotaConditionalOps(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { require.NoError(t, rdb.Close()) })

	cache, ok := NewBillingCache(rdb).(*billingCache)
	require.True(t, ok)
	ctx := context.Background()

	oldDay := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	newDay := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	weekStart := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	dailyLimit := 10.0

	// 1. IfAbsent writes when missing, and does NOT clobber existing V1 key + accrued usage.
	written, err := cache.SetUserPlatformQuotaCacheIfAbsent(ctx, 50, "openai", &service.UserPlatformQuotaCacheEntry{
		DailyUsageUSD:     2.0,
		WeeklyUsageUSD:    5.0,
		SchemaVersion:     service.UserPlatformQuotaCacheSchemaV1,
		DailyLimitUSD:     &dailyLimit,
		DailyWindowStart:  &oldDay,
		WeeklyWindowStart: &weekStart,
	}, time.Hour, false)
	require.NoError(t, err)
	require.True(t, written)

	require.NoError(t, cache.IncrUserPlatformQuotaUsageCache(ctx, 50, "openai", 1.5, time.Hour, false))

	// A stale sentinel or concurrent backfill must NOT overwrite the existing V1 entry.
	written, err = cache.SetUserPlatformQuotaCacheIfAbsent(ctx, 50, "openai", &service.UserPlatformQuotaCacheEntry{
		SchemaVersion:    service.UserPlatformQuotaCacheSchemaV1,
		DailyWindowStart: &newDay,
	}, time.Minute, true)
	require.NoError(t, err)
	require.False(t, written)

	got, found, err := cache.GetUserPlatformQuotaCache(ctx, 50, "openai")
	require.NoError(t, err)
	require.True(t, found)
	require.InDelta(t, 3.5, got.DailyUsageUSD, 1e-9)
	require.InDelta(t, 6.5, got.WeeklyUsageUSD, 1e-9)
	require.NotNil(t, got.DailyLimitUSD)
	require.InDelta(t, 10.0, *got.DailyLimitUSD, 1e-9)

	// 2. Conditional expired-window refresh resets ONLY expired daily window, preserving weekly_usage & limits.
	refreshed, err := cache.RefreshExpiredUserPlatformQuotaCache(ctx, 50, "openai", service.UserPlatformQuotaWindowRefresh{
		ResetDaily:         true,
		ExpectedDailyStart: &oldDay,
		NewDailyStart:      &newDay,
	}, time.Hour)
	require.NoError(t, err)
	require.True(t, refreshed)

	got, found, err = cache.GetUserPlatformQuotaCache(ctx, 50, "openai")
	require.NoError(t, err)
	require.True(t, found)
	require.InDelta(t, 0.0, got.DailyUsageUSD, 1e-9)
	require.InDelta(t, 6.5, got.WeeklyUsageUSD, 1e-9)
	require.NotNil(t, got.DailyWindowStart)
	require.Equal(t, newDay.Unix(), got.DailyWindowStart.Unix())

	// Concurrent request incrementing new daily window must NOT be clobbered by a stale second refresh.
	require.NoError(t, cache.IncrUserPlatformQuotaUsageCache(ctx, 50, "openai", 2.25, time.Hour, false))
	refreshed, err = cache.RefreshExpiredUserPlatformQuotaCache(ctx, 50, "openai", service.UserPlatformQuotaWindowRefresh{
		ResetDaily:         true,
		ExpectedDailyStart: &oldDay,
		NewDailyStart:      &newDay,
	}, time.Hour)
	require.NoError(t, err)
	require.False(t, refreshed)

	got, found, err = cache.GetUserPlatformQuotaCache(ctx, 50, "openai")
	require.NoError(t, err)
	require.True(t, found)
	require.InDelta(t, 2.25, got.DailyUsageUSD, 1e-9)

	// 3. Deleted key must NOT be resurrected by RefreshExpiredUserPlatformQuotaCache
	// nor by a queued asynchronous sentinel write (blocked by admin invalidation fence),
	// whereas a fresh synchronous real-limit backfill MUST succeed and clear the fence.
	require.NoError(t, cache.DeleteUserPlatformQuotaCache(ctx, 50, "openai"))
	refreshed, err = cache.RefreshExpiredUserPlatformQuotaCache(ctx, 50, "openai", service.UserPlatformQuotaWindowRefresh{
		ResetDaily:         true,
		ExpectedDailyStart: &newDay,
		NewDailyStart:      &newDay,
	}, time.Hour)
	require.NoError(t, err)
	require.False(t, refreshed)

	written, err = cache.SetUserPlatformQuotaCacheIfAbsent(ctx, 50, "openai", &service.UserPlatformQuotaCacheEntry{
		SchemaVersion:    service.UserPlatformQuotaCacheSchemaV1,
		DailyWindowStart: &newDay,
	}, time.Hour, true)
	require.NoError(t, err)
	require.False(t, written, "stale async sentinel must be rejected while admin invalidation marker is active")
	_, found, err = cache.GetUserPlatformQuotaCache(ctx, 50, "openai")
	require.NoError(t, err)
	require.False(t, found)

	written, err = cache.SetUserPlatformQuotaCacheIfAbsent(ctx, 50, "openai", &service.UserPlatformQuotaCacheEntry{
		SchemaVersion:    service.UserPlatformQuotaCacheSchemaV1,
		DailyLimitUSD:    &dailyLimit,
		DailyWindowStart: &newDay,
	}, time.Hour, false)
	require.NoError(t, err)
	require.True(t, written, "fresh real-limit backfill must succeed even during invalidation window")

	// 4. Old schema (version 0) IS upgraded atomically by SetUserPlatformQuotaCacheIfAbsent.
	require.NoError(t, cache.SetUserPlatformQuotaCache(ctx, 51, "openai", &service.UserPlatformQuotaCacheEntry{
		DailyUsageUSD: 4.0,
		SchemaVersion: 0,
	}, time.Hour))
	written, err = cache.SetUserPlatformQuotaCacheIfAbsent(ctx, 51, "openai", &service.UserPlatformQuotaCacheEntry{
		DailyUsageUSD:    4.0,
		SchemaVersion:    service.UserPlatformQuotaCacheSchemaV1,
		DailyLimitUSD:    &dailyLimit,
		DailyWindowStart: &newDay,
	}, time.Hour, false)
	require.NoError(t, err)
	require.True(t, written)
	got51, found, err := cache.GetUserPlatformQuotaCache(ctx, 51, "openai")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, int64(service.UserPlatformQuotaCacheSchemaV1), got51.SchemaVersion)
}
