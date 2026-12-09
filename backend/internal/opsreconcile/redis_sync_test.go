package opsreconcile

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestRedisCacheSyncer_SyncRefundApply_IdempotentKeepTTLAndQuotaDel(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	ctx := context.Background()
	keyHash := strings.Repeat("a", 64)

	// User 10 has a live cached balance with 180s TTL (merge-settlement mode).
	// User 20 is absent from Redis (must stay absent, not created).
	require.NoError(t, mr.Set(RedisBalanceKey(10), "100.00000000"))
	mr.SetTTL(RedisBalanceKey(10), 180*time.Second)

	// Key 501 has quota hash + inflight keys; DEL must remove only apikey:quota:{501}.
	mr.HSet(RedisAPIKeyQuotaKey(501), "quota_used", "12.50000000")
	mr.HSet("apikey:quota_inflight_amt:{501}", "req-live", "0.25")
	require.NoError(t, mr.Set(RedisAuthCacheKey(keyHash), `{"cached":true}`))
	require.NoError(t, mr.Set("unrelated:key", "keep-me"))

	sub := rdb.Subscribe(ctx, redisAuthInvalidateChannel)
	t.Cleanup(func() { _ = sub.Close() })
	_, err := sub.Receive(ctx)
	require.NoError(t, err)

	syncer := NewRedisCacheSyncer(rdb)
	scope := BuildRefundRedisEventScope("run_01", "apply", []int64{1})
	users := []UserBalanceDelta{
		{UserID: 20, Delta: decimal.RequireFromString("5.25")},
		{UserID: 10, Delta: decimal.RequireFromString("1.50")},
		{UserID: 10, Delta: decimal.RequireFromString("0.50")}, // summed to +2.00 for uid 10
	}
	keys := []KeyQuotaDelta{
		{APIKeyID: 501, KeyHash: keyHash, Delta: decimal.RequireFromString("2.00")},
	}

	summary, err := syncer.SyncRefundApply(ctx, scope, users, keys)
	require.NoError(t, err)
	require.True(t, summary.Enabled)
	require.Equal(t, 1, summary.BalanceKeysAdjusted)
	require.Equal(t, 1, summary.BalanceKeysMissing)
	require.Equal(t, 0, summary.BalanceKeysAlreadyDone)
	require.Equal(t, 1, summary.QuotaKeysDeleted)
	require.Equal(t, 3, summary.AuthInvalidationsSent)
	require.Equal(t, 1, summary.AuthCacheEntriesDeleted)

	// User 10 balance incremented relatively (+2.00) AND TTL preserved (KEEPTTL)!
	gotBal, err := mr.Get(RedisBalanceKey(10))
	require.NoError(t, err)
	require.Equal(t, "102.00000000", gotBal)
	require.Greater(t, mr.TTL(RedisBalanceKey(10)), 170*time.Second)

	// User 20 stayed absent; marker was written so a retry cannot double-credit if seeded later.
	require.False(t, mr.Exists(RedisBalanceKey(20)))
	require.True(t, mr.Exists(RedisBalanceEventMarkerKey(scope, 20)))

	// Quota mirror deleted while inflight reservation key and unrelated key remain untouched.
	require.False(t, mr.Exists(RedisAPIKeyQuotaKey(501)))
	require.True(t, mr.Exists("apikey:quota_inflight_amt:{501}"))
	require.False(t, mr.Exists(RedisAuthCacheKey(keyHash)))
	require.True(t, mr.Exists("unrelated:key"))

	// Verify pubsub messages.
	received := make([]string, 0, 3)
	ch := sub.Channel()
	deadline := time.After(2 * time.Second)
	for len(received) < 3 {
		select {
		case msg := <-ch:
			received = append(received, msg.Payload)
		case <-deadline:
			t.Fatalf("timed out waiting for pubsub messages, got %v", received)
		}
	}
	require.Equal(t, []string{
		FormatUserAuthInvalidationPayload(10, 1),
		FormatUserAuthInvalidationPayload(20, 1),
		keyHash,
	}, received)

	// Retry with same scope (simulating --sync-redis-only after mid-way failure):
	// EVEN if user 20 was reseeded from PG in the meantime, neither user 10 nor user 20
	// gets double-credited!
	require.NoError(t, mr.Set(RedisBalanceKey(20), "55.25000000"))
	retrySummary, err := syncer.SyncRefundApply(ctx, scope, users, keys)
	require.NoError(t, err)
	require.Equal(t, 0, retrySummary.BalanceKeysAdjusted)
	require.Equal(t, 2, retrySummary.BalanceKeysAlreadyDone)

	gotBal10, _ := mr.Get(RedisBalanceKey(10))
	gotBal20, _ := mr.Get(RedisBalanceKey(20))
	require.Equal(t, "102.00000000", gotBal10, "retry must not double-credit uid 10")
	require.Equal(t, "55.25000000", gotBal20, "retry must not double-credit freshly seeded uid 20")
}

func TestRedisCacheSyncer_SyncRefundRollback_IdempotentKeepTTLAndQuotaInvalidation(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	ctx := context.Background()
	keyHash := strings.Repeat("b", 64)

	require.NoError(t, mr.Set(RedisBalanceKey(10), "42.50000000"))
	mr.SetTTL(RedisBalanceKey(10), 180*time.Second)

	// Key 501 has an active quota hash (could already be reseeded from PG);
	// rollback must DEL apikey:quota:{501} rather than HINCRBYFLOAT double-adding!
	mr.HSet(RedisAPIKeyQuotaKey(501), "quota_used", "10.00000000")
	mr.HSet("apikey:quota_inflight_amt:{501}", "req-1", "0.50")

	syncer := NewRedisCacheSyncer(rdb)
	scope := BuildRefundRedisEventScope("run_01", "rollback", []int64{1})
	users := []UserBalanceDelta{
		{UserID: 10, Delta: decimal.RequireFromString("2.12500000")},
		{UserID: 20, Delta: decimal.RequireFromString("1.00000000")},
	}
	keys := []KeyQuotaDelta{
		{APIKeyID: 501, KeyHash: keyHash, Delta: decimal.RequireFromString("1.75000000")},
	}

	summary, err := syncer.SyncRefundRollback(ctx, scope, users, keys)
	require.NoError(t, err)
	require.Equal(t, 1, summary.BalanceKeysAdjusted)
	require.Equal(t, 1, summary.BalanceKeysMissing)
	require.Equal(t, 1, summary.QuotaKeysDeleted)
	require.Equal(t, 3, summary.AuthInvalidationsSent)

	// User 10 balance deducted relatively AND TTL preserved (KEEPTTL).
	gotBal, err := mr.Get(RedisBalanceKey(10))
	require.NoError(t, err)
	require.Equal(t, "40.37500000", gotBal)
	require.Greater(t, mr.TTL(RedisBalanceKey(10)), 170*time.Second)
	require.False(t, mr.Exists(RedisBalanceKey(20)))

	// Quota mirror invalidated cleanly while inflight reservation survives.
	require.False(t, mr.Exists(RedisAPIKeyQuotaKey(501)))
	require.True(t, mr.Exists("apikey:quota_inflight_amt:{501}"))

	// Idempotent retry on rollback: NEVER double-deducts!
	retrySummary, err := syncer.SyncRefundRollback(ctx, scope, users, keys)
	require.NoError(t, err)
	require.Equal(t, 0, retrySummary.BalanceKeysAdjusted)
	require.Equal(t, 2, retrySummary.BalanceKeysAlreadyDone)
	gotBalAfterRetry, _ := mr.Get(RedisBalanceKey(10))
	require.Equal(t, "40.37500000", gotBalAfterRetry, "rollback retry must NEVER double-deduct")
}

func TestRedisCacheSyncer_SyncAuthKeyHashes(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	ctx := context.Background()
	h1 := strings.Repeat("c", 64)
	h2 := strings.Repeat("d", 64)
	require.NoError(t, mr.Set(RedisAuthCacheKey(h1), `{"ok":1}`))

	syncer := NewRedisCacheSyncer(rdb)
	summary, err := syncer.SyncAuthKeyHashes(ctx, []string{h2, h1, h1, "invalid-short"})
	require.NoError(t, err)
	require.True(t, summary.Enabled)
	require.Equal(t, 1, summary.AuthCacheEntriesDeleted)
	require.Equal(t, 2, summary.AuthInvalidationsSent)
	require.False(t, mr.Exists(RedisAuthCacheKey(h1)))
}
