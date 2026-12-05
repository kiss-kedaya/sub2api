package repository

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestAPIKeyCacheSubscriber_BlocksUntilContextCancellation(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer func() { _ = client.Close() }()
	cache := NewAPIKeyCache(client)
	ctx, cancel := context.WithCancel(context.Background())
	received := make(chan string, 1)
	returned := make(chan error, 1)
	go func() {
		returned <- cache.SubscribeAuthCacheInvalidation(ctx, func(value string) { received <- value })
	}()

	var value string
	require.Eventually(t, func() bool {
		require.NoError(t, client.Publish(context.Background(), authCacheInvalidateChannel, "hash").Err())
		select {
		case value = <-received:
			return true
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)
	require.Equal(t, "hash", value)
	select {
	case err := <-returned:
		t.Fatalf("subscriber returned while connection was active: %v", err)
	default:
	}
	cancel()
	select {
	case err := <-returned:
		require.True(t, errors.Is(err, context.Canceled))
	case <-time.After(time.Second):
		t.Fatal("subscriber did not stop after context cancellation")
	}
}

type failFirstDelHook struct {
	delCalls atomic.Int32
	failErr  error
}

func (h *failFirstDelHook) DialHook(next redis.DialHook) redis.DialHook {
	return next
}

func (h *failFirstDelHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if strings.EqualFold(cmd.Name(), "del") && h.delCalls.Add(1) == 1 {
			return h.failErr
		}
		return next(ctx, cmd)
	}
}

func (h *failFirstDelHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func TestAPIKeyCacheSubscriber_SurvivesTransientDeleteError(t *testing.T) {
	server := miniredis.RunT(t)
	subClient := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer func() { _ = subClient.Close() }()
	pubClient := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer func() { _ = pubClient.Close() }()

	hook := &failFirstDelHook{failErr: errors.New("transient del error")}
	subClient.AddHook(hook)

	cache := NewAPIKeyCache(subClient)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	received := make(chan string, 4)
	returned := make(chan error, 1)
	go func() {
		returned <- cache.SubscribeAuthCacheInvalidation(ctx, func(value string) {
			received <- value
		})
	}()

	require.Eventually(t, func() bool {
		count, err := pubClient.PubSubNumSub(ctx, authCacheInvalidateChannel).Result()
		return err == nil && count[authCacheInvalidateChannel] == 1
	}, time.Second, 5*time.Millisecond)

	// Speed up retry backoff for deterministic unit testing.
	origBackoffs := authCacheInvalidationRetryBackoffs
	origTimeout := authCacheInvalidationDeleteTimeout
	authCacheInvalidationRetryBackoffs = []time.Duration{15 * time.Millisecond, 30 * time.Millisecond}
	authCacheInvalidationDeleteTimeout = 500 * time.Millisecond
	t.Cleanup(func() {
		authCacheInvalidationRetryBackoffs = origBackoffs
		authCacheInvalidationDeleteTimeout = origTimeout
	})

	// Seed versioned L2 cache keys for two hashes.
	require.NoError(t, pubClient.Set(ctx, apiKeyAuthCacheKey("hash-1"), "v1", time.Minute).Err())
	require.NoError(t, pubClient.Set(ctx, apiKeyAuthCacheKey("hash-2"), "v2", time.Minute).Err())

	// First invalidation hits a transient DEL error: L1 handler must fire immediately
	// and bounded async retry must subsequently evict hash-1 from L2 without blocking.
	require.NoError(t, pubClient.Publish(ctx, authCacheInvalidateChannel, "hash-1").Err())
	select {
	case got := <-received:
		require.Equal(t, "hash-1", got)
	case <-time.After(time.Second):
		t.Fatal("first invalidation was not delivered")
	}

	// Second invalidation proves the subscription survived and still evicts L2.
	require.NoError(t, pubClient.Publish(ctx, authCacheInvalidateChannel, "hash-2").Err())
	require.Eventually(t, func() bool {
		return pubClient.Exists(ctx, apiKeyAuthCacheKey("hash-2")).Val() == 0 &&
			pubClient.Exists(ctx, apiKeyAuthCacheKey("hash-1")).Val() == 0
	}, time.Second, 10*time.Millisecond, "both subsequent invalidation and async retry must evict versioned L2 keys")
	require.GreaterOrEqual(t, hook.delCalls.Load(), int32(3))

	select {
	case err := <-returned:
		t.Fatalf("subscriber exited prematurely after transient DEL error: %v", err)
	default:
	}

	cancel()
	select {
	case err := <-returned:
		require.True(t, errors.Is(err, context.Canceled))
	case <-time.After(time.Second):
		t.Fatal("subscriber did not stop after context cancellation")
	}
}

type blockingDelHook struct {
	block chan struct{}
	calls atomic.Int32
}

func (h *blockingDelHook) DialHook(next redis.DialHook) redis.DialHook { return next }
func (h *blockingDelHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (h *blockingDelHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if strings.EqualFold(cmd.Name(), "del") && h.calls.Add(1) == 1 {
			select {
			case <-h.block:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return next(ctx, cmd)
	}
}

func TestAPIKeyCacheSubscriber_EvictsL1ImmediatelyBeforeSlowL2DeleteAndTimesOut(t *testing.T) {
	server := miniredis.RunT(t)
	subClient := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer func() { _ = subClient.Close() }()
	pubClient := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer func() { _ = pubClient.Close() }()

	origBackoffs := authCacheInvalidationRetryBackoffs
	origTimeout := authCacheInvalidationDeleteTimeout
	authCacheInvalidationDeleteTimeout = 40 * time.Millisecond
	authCacheInvalidationRetryBackoffs = []time.Duration{10 * time.Millisecond, 20 * time.Millisecond}
	t.Cleanup(func() {
		authCacheInvalidationRetryBackoffs = origBackoffs
		authCacheInvalidationDeleteTimeout = origTimeout
	})

	hook := &blockingDelHook{block: make(chan struct{})}
	subClient.AddHook(hook)
	cache := NewAPIKeyCache(subClient)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	received := make(chan string, 4)
	returned := make(chan error, 1)
	go func() {
		returned <- cache.SubscribeAuthCacheInvalidation(ctx, func(value string) {
			received <- value
		})
	}()

	require.Eventually(t, func() bool {
		count, err := pubClient.PubSubNumSub(ctx, authCacheInvalidateChannel).Result()
		return err == nil && count[authCacheInvalidateChannel] == 1
	}, time.Second, 5*time.Millisecond)

	require.NoError(t, pubClient.Set(ctx, apiKeyAuthCacheKey("slow-hash"), "v1", time.Minute).Err())
	require.NoError(t, pubClient.Publish(ctx, authCacheInvalidateChannel, "slow-hash").Err())

	// L1 handler must fire immediately while first DEL is still blocked.
	select {
	case got := <-received:
		require.Equal(t, "slow-hash", got)
	case <-time.After(500 * time.Millisecond):
		t.Fatal("L1 handler was blocked by slow Redis DEL")
	}

	// First DEL times out at 40ms, then async retry succeeds and deletes L2.
	require.Eventually(t, func() bool {
		return pubClient.Exists(ctx, apiKeyAuthCacheKey("slow-hash")).Val() == 0
	}, time.Second, 10*time.Millisecond)

	cancel()
	select {
	case err := <-returned:
		require.True(t, errors.Is(err, context.Canceled))
	case <-time.After(time.Second):
		t.Fatal("subscriber did not stop after context cancellation")
	}
}
