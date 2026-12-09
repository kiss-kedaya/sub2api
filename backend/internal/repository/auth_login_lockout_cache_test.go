//go:build unit

package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestAuthLoginLockoutCacheThresholdTTLUnlockAndFailOpen(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	store := NewAuthLoginLockoutCache(client)
	require.NotNil(t, store)
	email := "  Alice@Example.COM "

	expectedHash := sha256.Sum256([]byte("alice@example.com"))
	expectedKey := "auth:login:fail:" + hex.EncodeToString(expectedHash[:])
	require.Equal(t, expectedKey, service.LoginLockoutKey(email))

	// First 9 failures do not lock out, and every write keeps a bounded EX <= 900s TTL.
	for i := 1; i <= 9; i++ {
		locked, _ := store.RecordFailure(ctx, email)
		require.False(t, locked, "attempt %d must not lock yet", i)
		ttl := mr.TTL(expectedKey)
		require.Greater(t, ttl, time.Duration(0), "key must always carry bounded TTL for noeviction Redis")
		require.LessOrEqual(t, ttl, 15*time.Minute)
	}
	locked, _ := store.IsLocked(ctx, "alice@example.com")
	require.False(t, locked)

	// 10th failure triggers 15m lock.
	locked, retryAfter := store.RecordFailure(ctx, "alice@example.com")
	require.True(t, locked)
	require.Greater(t, retryAfter, 14*time.Minute)
	require.LessOrEqual(t, retryAfter, 15*time.Minute)

	locked, retryAfter = store.IsLocked(ctx, "ALICE@example.com")
	require.True(t, locked)
	require.Greater(t, retryAfter, time.Duration(0))

	// Clear unlocks immediately.
	require.NoError(t, store.Clear(ctx, "alice@example.com"))
	locked, _ = store.IsLocked(ctx, "alice@example.com")
	require.False(t, locked)

	// Redis outage fails open cleanly.
	mr.Close()
	locked, _ = store.IsLocked(ctx, "alice@example.com")
	require.False(t, locked)
	locked, _ = store.RecordFailure(ctx, "alice@example.com")
	require.False(t, locked)
}
