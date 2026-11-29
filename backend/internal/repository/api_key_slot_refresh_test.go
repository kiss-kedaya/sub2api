// Adapted from ranxi2001/sub2api @ 9620d315, LGPL-3.0-or-later.
package repository

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestAPIKeySlotRefreshKeepsLiveMemberWithoutRecreation(t *testing.T) {
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &concurrencyCache{rdb: rdb, slotTTLSeconds: 6}
	require.Equal(t, 2*time.Second, cache.APIKeySlotRefreshInterval())
	ctx := context.Background()
	now := time.Unix(1700000000, 0)
	server.SetTime(now)
	require.NoError(t, cache.TrackAPIKeySlot(ctx, 8, "live"))
	require.NoError(t, cache.TrackAPIKeySlot(ctx, 8, "crashed"))
	for i := 0; i < 6; i++ {
		now = now.Add(2 * time.Second)
		server.FastForward(2 * time.Second)
		server.SetTime(now)
		ok, err := cache.RefreshAPIKeySlot(ctx, 8, "live")
		require.NoError(t, err)
		require.True(t, ok)
	}
	counts, err := cache.GetAPIKeyConcurrencyBatch(ctx, []int64{8})
	require.NoError(t, err)
	require.Equal(t, 1, counts[8], "live score survives original TTL, crashed member expires")
	require.NoError(t, cache.ReleaseAPIKeySlot(ctx, 8, "live"))
	ok, err := cache.RefreshAPIKeySlot(ctx, 8, "live")
	require.NoError(t, err)
	require.False(t, ok)
	require.False(t, server.Exists(apiKeySlotKey(8)))
	// A missing member inside a still-existing key is not recreated either.
	require.NoError(t, cache.TrackAPIKeySlot(ctx, 8, "other"))
	ok, err = cache.RefreshAPIKeySlot(ctx, 8, "live")
	require.NoError(t, err)
	require.False(t, ok)
	require.NoError(t, rdb.Del(ctx, apiKeySlotKey(8)).Err())
	ok, err = cache.RefreshAPIKeySlot(ctx, 8, "other")
	require.NoError(t, err)
	require.False(t, ok)
	require.False(t, server.Exists(apiKeySlotKey(8)))
}

func TestAPIKeySlotRefreshBatchPipelineChunkingAndNoScriptFallback(t *testing.T) {
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr(), ContextTimeoutEnabled: true})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &concurrencyCache{rdb: rdb, slotTTLSeconds: 6}
	ctx := context.Background()

	now := time.Unix(1700000000, 0)
	server.SetTime(now)

	// Prepare 215 targets (> apiKeySlotRefreshBatchChunkSize=200) with a mix of
	// live members, externally deleted members, and missing keys.
	const total = 215
	targets := make([]service.APIKeySlotRefreshTarget, total)
	for i := 0; i < total; i++ {
		apiKeyID := int64(100 + (i % 40))
		reqID := fmt.Sprintf("req-%d", i)
		targets[i] = service.APIKeySlotRefreshTarget{APIKeyID: apiKeyID, RequestID: reqID}
		if i%10 != 0 {
			require.NoError(t, cache.TrackAPIKeySlot(ctx, apiKeyID, reqID))
		}
	}

	// Exercise cold script cache (NOSCRIPT -> Eval), warm EvalSha, then ScriptFlush recovery.
	for attempt := 0; attempt < 3; attempt++ {
		if attempt == 2 {
			require.NoError(t, rdb.ScriptFlush(ctx).Err())
		}
		now = now.Add(2 * time.Second)
		server.FastForward(2 * time.Second)
		server.SetTime(now)

		results, err := cache.RefreshAPIKeySlotsBatch(ctx, targets)
		require.NoError(t, err)
		require.Len(t, results, total)
		for i, res := range results {
			require.NoError(t, res.Err, "target %d", i)
			wantExists := i%10 != 0
			require.Equal(t, wantExists, res.Exists, "target %d", i)
		}
	}

	// Verify externally missing members were never recreated.
	for i := 0; i < total; i += 10 {
		score, err := rdb.ZScore(ctx, apiKeySlotKey(targets[i].APIKeyID), targets[i].RequestID).Result()
		require.ErrorIs(t, err, redis.Nil)
		require.Zero(t, score)
	}

	// One corrupted key (WRONGTYPE) must isolate its error without breaking healthy peers.
	require.NoError(t, rdb.Set(ctx, apiKeySlotKey(999), "wrong-type", 0).Err())
	require.NoError(t, cache.TrackAPIKeySlot(ctx, 998, "healthy"))
	mixedResults, err := cache.RefreshAPIKeySlotsBatch(ctx, []service.APIKeySlotRefreshTarget{
		{APIKeyID: 999, RequestID: "corrupt"},
		{APIKeyID: 998, RequestID: "healthy"},
		{APIKeyID: 997, RequestID: "missing"},
	})
	require.NoError(t, err)
	require.Len(t, mixedResults, 3)
	require.Error(t, mixedResults[0].Err)
	require.False(t, mixedResults[0].Exists)
	require.NoError(t, mixedResults[1].Err)
	require.True(t, mixedResults[1].Exists)
	require.NoError(t, mixedResults[2].Err)
	require.False(t, mixedResults[2].Exists)

	// Canceled context must fail with context.Canceled and mark results with errors (never fake !Exists).
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	canceledResults, err := cache.RefreshAPIKeySlotsBatch(canceledCtx, targets[:3])
	require.ErrorIs(t, err, context.Canceled)
	require.Len(t, canceledResults, 3)
	for _, res := range canceledResults {
		require.ErrorIs(t, res.Err, context.Canceled)
	}

	// Nil receiver or nil redis client must return an error on every target without panicking.
	var nilCache *concurrencyCache
	nilRes, err := nilCache.RefreshAPIKeySlotsBatch(ctx, targets[:2])
	require.Error(t, err)
	require.Len(t, nilRes, 2)
	for _, res := range nilRes {
		require.Error(t, res.Err)
		require.False(t, res.Exists)
	}
	emptyCache := &concurrencyCache{}
	emptyRes, err := emptyCache.RefreshAPIKeySlotsBatch(ctx, targets[:2])
	require.Error(t, err)
	require.Len(t, emptyRes, 2)
	for _, res := range emptyRes {
		require.Error(t, res.Err)
		require.False(t, res.Exists)
	}
}
