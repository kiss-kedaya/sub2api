//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestBillingCache_SubsiteBonusBalanceEpochRoundTrip(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	cache, ok := NewBillingCache(rdb).(*billingCache)
	require.True(t, ok)

	ctx := context.Background()

	// Cold miss returns found=false, epoch=0.
	_, found, err := cache.GetSubsiteBonusBalance(ctx, 7, 101)
	require.NoError(t, err)
	require.False(t, found)

	ep0, err := cache.GetSubsiteBonusBalanceEpoch(ctx, 7, 101)
	require.NoError(t, err)
	require.Equal(t, int64(0), ep0)

	// Conditional write succeeds with matching epoch and preserves 8-decimal precision.
	exact := decimal.RequireFromString("19.12345678")
	written, err := cache.SetSubsiteBonusBalanceIfEpoch(ctx, 7, 101, exact, ep0, 15*time.Second)
	require.NoError(t, err)
	require.True(t, written)

	got, found, err := cache.GetSubsiteBonusBalance(ctx, 7, 101)
	require.NoError(t, err)
	require.True(t, found)
	require.True(t, got.Equal(exact))

	// Atomic invalidation deletes balance key and bumps epoch.
	require.NoError(t, cache.InvalidateSubsiteBonusBalanceAtomic(ctx, 7, 101))
	_, found, err = cache.GetSubsiteBonusBalance(ctx, 7, 101)
	require.NoError(t, err)
	require.False(t, found)

	// Stale epoch write is rejected.
	written, err = cache.SetSubsiteBonusBalanceIfEpoch(ctx, 7, 101, decimal.RequireFromString("99"), ep0, 15*time.Second)
	require.NoError(t, err)
	require.False(t, written)

	// Fresh epoch write succeeds.
	ep1, err := cache.GetSubsiteBonusBalanceEpoch(ctx, 7, 101)
	require.NoError(t, err)
	require.Equal(t, int64(1), ep1)

	written, err = cache.SetSubsiteBonusBalanceIfEpoch(ctx, 7, 101, decimal.Zero, ep1, 15*time.Second)
	require.NoError(t, err)
	require.True(t, written)

	got, found, err = cache.GetSubsiteBonusBalance(ctx, 7, 101)
	require.NoError(t, err)
	require.True(t, found)
	require.True(t, got.IsZero())
}
