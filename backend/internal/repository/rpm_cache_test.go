package repository

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestRPMCache_CurrentMinuteSuffixIsSharedAcrossConcurrentCalls(t *testing.T) {
	mini := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	cache := &RPMCacheImpl{rdb: client}
	const callers = 32
	suffixes := make([]string, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			suffix, err := cache.currentMinuteSuffix(context.Background())
			require.NoError(t, err)
			suffixes[index] = suffix
		}(i)
	}
	wg.Wait()

	for _, suffix := range suffixes {
		require.NotEmpty(t, suffix)
		require.Equal(t, suffixes[0], suffix)
	}
}

func TestRPMCache_SingleflightDetachesCallerCancellation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	cache := &RPMCacheImpl{
		timeFn: func(ctx context.Context) (time.Time, error) {
			calls.Add(1)
			close(started)
			select {
			case <-release:
				return time.Unix(12000, 0), nil
			case <-ctx.Done():
				return time.Time{}, ctx.Err()
			}
		},
	}

	ctx1, cancel1 := context.WithCancel(context.Background())
	errCh1 := make(chan error, 1)
	go func() {
		_, err := cache.currentMinuteSuffix(ctx1)
		errCh1 <- err
	}()

	<-started

	resCh2 := make(chan string, 1)
	errCh2 := make(chan error, 1)
	go func() {
		s, err := cache.currentMinuteSuffix(context.Background())
		resCh2 <- s
		errCh2 <- err
	}()

	// Cancel caller 1 while refresh is in flight; caller 1 aborts, caller 2 still gets fresh time.
	cancel1()
	require.ErrorIs(t, <-errCh1, context.Canceled)

	close(release)
	require.NoError(t, <-errCh2)
	require.Equal(t, "200", <-resCh2)
	require.Equal(t, int32(1), calls.Load())
}

func TestRPMCache_MonotonicInt64MinuteComparison(t *testing.T) {
	// Crossing 99 -> 100 breaks lexicographical string comparison ("100" < "99"),
	// so int64 minute comparison must advance to 100 and ignore rollback to 99.
	var seq atomic.Int32
	minutes := []int64{99, 100, 99}
	cache := &RPMCacheImpl{
		timeFn: func(ctx context.Context) (time.Time, error) {
			idx := int(seq.Add(1)) - 1
			if idx >= len(minutes) {
				idx = len(minutes) - 1
			}
			return time.Unix(minutes[idx]*60, 0), nil
		},
	}

	s1, err := cache.currentMinuteSuffix(context.Background())
	require.NoError(t, err)
	require.Equal(t, "99", s1)

	// Force cache expiry so next call invokes timeFn.
	cache.minuteCache.Store(&rpmMinuteCache{minute: 99, suffix: "99", expiresAt: 0})
	s2, err := cache.currentMinuteSuffix(context.Background())
	require.NoError(t, err)
	require.Equal(t, "100", s2)

	// Force cache expiry again; backward clock skew (99 < 100) must stay at 100.
	cache.minuteCache.Store(&rpmMinuteCache{minute: 100, suffix: "100", expiresAt: 0})
	s3, err := cache.currentMinuteSuffix(context.Background())
	require.NoError(t, err)
	require.Equal(t, "100", s3)
}

func TestRPMCache_IncrementAndBatchMGetAndPipelineFallback(t *testing.T) {
	mini := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	cache := &RPMCacheImpl{rdb: client}
	first, err := cache.IncrementRPM(context.Background(), 42)
	require.NoError(t, err)
	second, err := cache.IncrementRPM(context.Background(), 42)
	require.NoError(t, err)
	require.Equal(t, 1, first)
	require.Equal(t, 2, second)

	_, err = cache.IncrementRPM(context.Background(), 7)
	require.NoError(t, err)

	// MGET fast path
	gotMGet, err := cache.GetRPMBatch(context.Background(), []int64{42, 7, 999, 42})
	require.NoError(t, err)
	require.Equal(t, map[int64]int{42: 2, 7: 1, 999: 0}, gotMGet)
	require.False(t, cache.disableMGet.Load())

	// Cluster fallback path (Pipeline)
	cache.disableMGet.Store(true)
	gotPipe, err := cache.GetRPMBatch(context.Background(), []int64{42, 7, 999, 42})
	require.NoError(t, err)
	require.Equal(t, gotMGet, gotPipe)
}
