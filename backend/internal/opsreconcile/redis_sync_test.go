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

func TestRedisCacheSyncer_SyncRefundApply(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	ctx := context.Background()
	keyHash := strings.Repeat("a", 64)

	// Seed Redis keys that should be cleared/invalidated on positive refund.
	require.NoError(t, mr.Set(RedisBalanceKey(10), "100.00000000"))
	require.NoError(t, mr.Set(RedisBalanceKey(20), "50.00000000"))
	mr.HSet(RedisAPIKeyQuotaKey(501), "quota_used", "12.50000000")
	require.NoError(t, mr.Set(RedisAuthCacheKey(keyHash), `{"cached":true}`))
	require.NoError(t, mr.Set("unrelated:key", "keep-me"))

	// Subscribe to auth:cache:invalidate before syncing to capture published payloads.
	sub := rdb.Subscribe(ctx, redisAuthInvalidateChannel)
	t.Cleanup(func() { _ = sub.Close() })
	_, err := sub.Receive(ctx)
	require.NoError(t, err)

	syncer := NewRedisCacheSyncer(rdb)
	summary, err := syncer.SyncRefundApply(
		ctx,
		[]UserBalanceDelta{
			{UserID: 20, Delta: decimal.RequireFromString("5.25")},
			{UserID: 10, Delta: decimal.RequireFromString("1.50")},
			{UserID: 10, Delta: decimal.RequireFromString("0.50")}, // duplicate uid deduplicated
		},
		[]KeyQuotaDelta{
			{APIKeyID: 501, KeyHash: keyHash, Delta: decimal.RequireFromString("1.50")},
		},
	)
	require.NoError(t, err)
	require.True(t, summary.Enabled)
	require.Equal(t, 2, summary.BalanceKeysDeleted)
	require.Equal(t, 1, summary.QuotaKeysDeleted)
	require.Equal(t, 3, summary.AuthInvalidationsSent) // user:10:1, user:20:1, keyHash
	require.Equal(t, 1, summary.AuthCacheEntriesDeleted)

	// Targeted keys deleted; unrelated key untouched.
	require.False(t, mr.Exists(RedisBalanceKey(10)))
	require.False(t, mr.Exists(RedisBalanceKey(20)))
	require.False(t, mr.Exists(RedisAPIKeyQuotaKey(501)))
	require.False(t, mr.Exists(RedisAuthCacheKey(keyHash)))
	require.True(t, mr.Exists("unrelated:key"))

	// Verify exact pubsub invalidation payloads.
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
}

func TestRedisCacheSyncer_SyncRefundRollback_RelativeKeepTTL(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	ctx := context.Background()
	keyHash := strings.Repeat("b", 64)

	// User 10 has an active balance key with 180s TTL (simulating live merge-settlement cache).
	// User 20 does NOT have a balance key in Redis (must stay missing; never created).
	require.NoError(t, mr.Set(RedisBalanceKey(10), "42.50000000"))
	mr.SetTTL(RedisBalanceKey(10), 180*time.Second)

	// Key 501 has an active quota hash; key 502 is absent (must stay absent).
	mr.HSet(RedisAPIKeyQuotaKey(501), "quota_used", "8.25")
	mr.SetTTL(RedisAPIKeyQuotaKey(501), 900*time.Second)

	sub := rdb.Subscribe(ctx, redisAuthInvalidateChannel)
	t.Cleanup(func() { _ = sub.Close() })
	_, err := sub.Receive(ctx)
	require.NoError(t, err)

	syncer := NewRedisCacheSyncer(rdb)
	summary, err := syncer.SyncRefundRollback(
		ctx,
		[]UserBalanceDelta{
			{UserID: 10, Delta: decimal.RequireFromString("2.12500000")},
			{UserID: 20, Delta: decimal.RequireFromString("1.00000000")},
		},
		[]KeyQuotaDelta{
			{APIKeyID: 501, KeyHash: keyHash, Delta: decimal.RequireFromString("1.75000000")},
			{APIKeyID: 502, Delta: decimal.RequireFromString("0.50000000")},
		},
	)
	require.NoError(t, err)
	require.True(t, summary.Enabled)
	require.Equal(t, 1, summary.BalanceKeysAdjusted)
	require.Equal(t, 1, summary.BalanceKeysMissing)
	require.Equal(t, 0, summary.BalanceKeysDeleted, "rollback must NEVER delete billing:balance:{uid}")
	require.Equal(t, 1, summary.QuotaKeysAdjusted)
	require.Equal(t, 3, summary.AuthInvalidationsSent)

	// User 10 balance reduced relatively AND TTL preserved (KEEPTTL).
	gotBal, err := mr.Get(RedisBalanceKey(10))
	require.NoError(t, err)
	require.Equal(t, "40.37500000", gotBal)
	ttl := mr.TTL(RedisBalanceKey(10))
	require.Greater(t, ttl, 170*time.Second, "KEEPTTL must preserve remaining TTL")
	require.LessOrEqual(t, ttl, 180*time.Second)

	// User 20 remains absent.
	require.False(t, mr.Exists(RedisBalanceKey(20)))

	// Key 501 quota_used increased relatively without wiping concurrent charges or TTL.
	gotQuota := mr.HGet(RedisAPIKeyQuotaKey(501), "quota_used")
	parsedQuota, err := decimal.NewFromString(gotQuota)
	require.NoError(t, err)
	require.True(t, decimal.RequireFromString("10").Equal(parsedQuota), "expected 10, got %s", gotQuota)
	require.Greater(t, mr.TTL(RedisAPIKeyQuotaKey(501)), 890*time.Second)

	// Key 502 remains absent.
	require.False(t, mr.Exists(RedisAPIKeyQuotaKey(502)))

	// Verify pubsub messages arrived.
	received := make([]string, 0, 3)
	ch := sub.Channel()
	deadline := time.After(2 * time.Second)
	for len(received) < 3 {
		select {
		case msg := <-ch:
			received = append(received, msg.Payload)
		case <-deadline:
			t.Fatalf("timed out waiting for rollback pubsub messages, got %v", received)
		}
	}
	require.Equal(t, []string{
		FormatUserAuthInvalidationPayload(10, 1),
		FormatUserAuthInvalidationPayload(20, 1),
		keyHash,
	}, received)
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
