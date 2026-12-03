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

	// Independent TTL batch write.
	require.NoError(t, cache.SetSessionAccountIDsWithTTLs(ctx, 10, []service.GatewaySessionTTLBinding{
		{SessionHash: "openai:primary", AccountID: 101, TTL: time.Hour},
		{SessionHash: "openai:legacy", AccountID: 101, TTL: 10 * time.Minute},
	}))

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
