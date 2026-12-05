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

	// Seed versioned L2 cache keys for two hashes.
	require.NoError(t, pubClient.Set(ctx, apiKeyAuthCacheKey("hash-1"), "v1", time.Minute).Err())
	require.NoError(t, pubClient.Set(ctx, apiKeyAuthCacheKey("hash-2"), "v2", time.Minute).Err())

	// First invalidation hits a transient DEL error: L1 handler must still fire
	// and the subscription loop MUST stay alive.
	require.NoError(t, pubClient.Publish(ctx, authCacheInvalidateChannel, "hash-1").Err())
	select {
	case got := <-received:
		require.Equal(t, "hash-1", got)
	case <-time.After(time.Second):
		t.Fatal("first invalidation was not delivered")
	}

	// Second invalidation proves the subscription survived and still evicts L2.
	require.NoError(t, pubClient.Publish(ctx, authCacheInvalidateChannel, "hash-2").Err())
	select {
	case got := <-received:
		require.Equal(t, "hash-2", got)
	case <-time.After(time.Second):
		t.Fatal("second invalidation was not delivered after transient DEL error")
	}
	require.Zero(t, pubClient.Exists(ctx, apiKeyAuthCacheKey("hash-2")).Val(), "subsequent invalidation must still evict versioned L2 key")
	require.Equal(t, int32(2), hook.delCalls.Load())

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
