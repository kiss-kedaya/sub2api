//go:build unit

package repository

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type redisRTTCountingHook struct {
	roundTrips atomic.Int64
}

func (h *redisRTTCountingHook) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return next(ctx, network, addr)
	}
}

func (h *redisRTTCountingHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		h.roundTrips.Add(1)
		return next(ctx, cmd)
	}
}

func (h *redisRTTCountingHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		h.roundTrips.Add(1)
		return next(ctx, cmds)
	}
}

func newRTTCountingRedis(t *testing.T) (*redis.Client, *miniredis.Miniredis, *redisRTTCountingHook) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	hook := &redisRTTCountingHook{}
	rdb.AddHook(hook)
	t.Cleanup(func() { _ = rdb.Close() })
	return rdb, mr, hook
}

func TestSchedulerCacheGetSnapshotSingleRTT(t *testing.T) {
	ctx := context.Background()
	rdb, _, hook := newRTTCountingRedis(t)
	cache, ok := newSchedulerCacheWithChunkSizes(rdb, defaultSchedulerSnapshotMGetChunkSize, defaultSchedulerSnapshotWriteChunkSize).(*schedulerCache)
	require.True(t, ok)

	populated := service.SchedulerBucket{GroupID: 41, Platform: service.PlatformOpenAI, Mode: service.SchedulerModeSingle}
	token, err := cache.CaptureBucketWriteToken(ctx, populated)
	require.NoError(t, err)
	require.NoError(t, cache.SetSnapshot(ctx, populated, token, []service.Account{
		{ID: 1001, Name: "a1", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true},
		{ID: 1002, Name: "a2", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true},
	}))
	usedAt := time.Date(2026, 12, 2, 4, 0, 0, 0, time.UTC)
	require.NoError(t, cache.UpdateLastUsed(ctx, map[int64]time.Time{1001: usedAt}))

	emptyBucket := service.SchedulerBucket{GroupID: 41, Platform: service.PlatformAnthropic, Mode: service.SchedulerModeSingle}
	emptyToken, err := cache.CaptureBucketWriteToken(ctx, emptyBucket)
	require.NoError(t, err)
	require.NoError(t, cache.SetSnapshot(ctx, emptyBucket, emptyToken, nil))

	unreadyBucket := service.SchedulerBucket{GroupID: 41, Platform: service.PlatformGrok, Mode: service.SchedulerModeSingle}

	// Pre-load script once so steady-state assertions measure actual warm RTTs.
	require.NoError(t, getSnapshotInlineScript.Load(ctx, rdb).Err())

	hook.roundTrips.Store(0)
	accounts, hit, err := cache.GetSnapshot(ctx, populated)
	require.NoError(t, err)
	require.True(t, hit)
	require.Equal(t, int64(1), hook.roundTrips.Load(), "populated snapshot must read in 1 Redis RTT")
	require.Len(t, accounts, 2)
	require.Equal(t, int64(1001), accounts[0].ID)
	require.NotNil(t, accounts[0].LastUsedAt)
	require.Equal(t, usedAt.UnixMilli(), accounts[0].LastUsedAt.UnixMilli())
	require.Equal(t, int64(1002), accounts[1].ID)
	require.Nil(t, accounts[1].LastUsedAt)

	hook.roundTrips.Store(0)
	accounts, hit, err = cache.GetSnapshot(ctx, emptyBucket)
	require.NoError(t, err)
	require.False(t, hit, "ready empty snapshot must preserve miss semantics")
	require.Nil(t, accounts)
	require.Equal(t, int64(1), hook.roundTrips.Load(), "empty snapshot must check in 1 Redis RTT")

	hook.roundTrips.Store(0)
	accounts, hit, err = cache.GetSnapshot(ctx, unreadyBucket)
	require.NoError(t, err)
	require.False(t, hit)
	require.Nil(t, accounts)
	require.Equal(t, int64(1), hook.roundTrips.Load(), "unready snapshot must check in 1 Redis RTT")

	// Deleting metadata for one member must abort safely in 1 RTT and return miss.
	require.NoError(t, rdb.Del(ctx, schedulerAccountMetaKey("1002")).Err())
	hook.roundTrips.Store(0)
	accounts, hit, err = cache.GetSnapshot(ctx, populated)
	require.NoError(t, err)
	require.False(t, hit)
	require.Nil(t, accounts)
	require.Equal(t, int64(1), hook.roundTrips.Load(), "missing metadata must fail closed in 1 Redis RTT")
}

func TestSchedulerCacheGetSnapshotLargeOverflowUsesTwoRTTs(t *testing.T) {
	ctx := context.Background()
	rdb, _, hook := newRTTCountingRedis(t)
	cache, ok := newSchedulerCacheWithChunkSizes(rdb, defaultSchedulerSnapshotMGetChunkSize, defaultSchedulerSnapshotWriteChunkSize).(*schedulerCache)
	require.True(t, ok)

	total := defaultSchedulerSnapshotInlineLuaLimit + 10
	seed := make([]service.Account, total)
	for i := range total {
		seed[i] = service.Account{
			ID:          int64(2000 + i),
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
		}
	}
	bucket := service.SchedulerBucket{GroupID: 42, Platform: service.PlatformOpenAI, Mode: service.SchedulerModeSingle}
	token, err := cache.CaptureBucketWriteToken(ctx, bucket)
	require.NoError(t, err)
	require.NoError(t, cache.SetSnapshot(ctx, bucket, token, seed))
	usedAt := time.Date(2026, 12, 2, 5, 0, 0, 0, time.UTC)
	require.NoError(t, cache.UpdateLastUsed(ctx, map[int64]time.Time{int64(2000 + total - 1): usedAt}))

	require.NoError(t, getSnapshotInlineScript.Load(ctx, rdb).Err())
	hook.roundTrips.Store(0)

	accounts, hit, err := cache.GetSnapshot(ctx, bucket)
	require.NoError(t, err)
	require.True(t, hit)
	require.Len(t, accounts, total)
	require.Equal(t, int64(2), hook.roundTrips.Load(), "overflow snapshot must use 1 Lua + 1 pipelined MGET RTT")
	require.Equal(t, int64(2000), accounts[0].ID)
	require.Equal(t, int64(2000+total-1), accounts[total-1].ID)
	require.NotNil(t, accounts[total-1].LastUsedAt)
	require.Equal(t, usedAt.UnixMilli(), accounts[total-1].LastUsedAt.UnixMilli())
}

func TestSchedulerCacheGetSnapshotsBatchSingleRTTAcrossPlatforms(t *testing.T) {
	ctx := context.Background()
	rdb, _, hook := newRTTCountingRedis(t)
	cache, ok := newSchedulerCacheWithChunkSizes(rdb, defaultSchedulerSnapshotMGetChunkSize, defaultSchedulerSnapshotWriteChunkSize).(*schedulerCache)
	require.True(t, ok)

	platforms := service.GroupCatalogPlatforms()
	require.GreaterOrEqual(t, len(platforms), 10)

	buckets := make([]service.SchedulerBucket, len(platforms))
	for i, platform := range platforms {
		buckets[i] = service.SchedulerBucket{GroupID: 99, Platform: platform, Mode: service.SchedulerModeSingle}
	}
	// Populate only one platform; leave the remaining 11 empty/unready (the exact prod shape).
	target := buckets[2]
	token, err := cache.CaptureBucketWriteToken(ctx, target)
	require.NoError(t, err)
	require.NoError(t, cache.SetSnapshot(ctx, target, token, []service.Account{
		{ID: 3001, Name: "live", Platform: target.Platform, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true},
	}))

	// Cold call handles NOSCRIPT reload transparently.
	snapshots, hits, err := cache.GetSnapshotsBatch(ctx, buckets)
	require.NoError(t, err)
	require.True(t, hits[target])
	require.Len(t, snapshots[target], 1)
	require.Equal(t, int64(3001), snapshots[target][0].ID)
	for _, b := range buckets {
		if b != target {
			require.False(t, hits[b])
		}
	}

	// Warm call must resolve all 12 platform buckets in a single pipelined RTT.
	hook.roundTrips.Store(0)
	snapshots, hits, err = cache.GetSnapshotsBatch(ctx, buckets)
	require.NoError(t, err)
	require.Equal(t, int64(1), hook.roundTrips.Load(), "12-platform batch read must take 1 Redis RTT")
	require.True(t, hits[target])
	require.Len(t, snapshots[target], 1)
}

func TestGatewayCacheBatchSessionAccountIDsSingleRTT(t *testing.T) {
	ctx := context.Background()
	rdb, _, hook := newRTTCountingRedis(t)
	cache, ok := NewGatewayCache(rdb).(*gatewayCache)
	require.True(t, ok)

	entries := map[string]int64{
		"resp:acct:resp_1": 77,
		"resp:user:resp_1": 88,
		"resp:key:resp_1":  99,
	}
	// Cold call loads script on NOSCRIPT and writes all 3 entries.
	require.NoError(t, cache.SetSessionAccountIDs(ctx, 12, entries, time.Minute))

	// Warm batch write must cost exactly 1 RTT.
	hook.roundTrips.Store(0)
	require.NoError(t, cache.SetSessionAccountIDs(ctx, 12, entries, time.Minute))
	require.Equal(t, int64(1), hook.roundTrips.Load(), "batch sticky write must use 1 pipelined RTT")

	// Batch read of multiple keys must cost exactly 1 MGET RTT and omit missing keys.
	hook.roundTrips.Store(0)
	got, err := cache.GetSessionAccountIDs(ctx, 12, []string{"resp:user:resp_1", "resp:key:resp_1", "resp:missing"})
	require.NoError(t, err)
	require.Equal(t, int64(1), hook.roundTrips.Load(), "batch sticky read must use 1 MGET RTT")
	require.Equal(t, int64(88), got["resp:user:resp_1"])
	require.Equal(t, int64(99), got["resp:key:resp_1"])
	_, missingPresent := got["resp:missing"]
	require.False(t, missingPresent)

	// Respect failed-account tombstone set by InvalidateFailedSession.
	require.NoError(t, cache.InvalidateFailedSession(ctx, 12, 0, "resp:acct:resp_1", 77))
	require.NoError(t, cache.SetSessionAccountIDs(ctx, 12, map[string]int64{"resp:acct:resp_1": 77}, time.Minute))
	_, err = cache.GetSessionAccountID(ctx, 12, "resp:acct:resp_1")
	require.ErrorIs(t, err, service.ErrStickySessionNotFound)
}

type unitKeyPrefixHook struct {
	prefix string
}

func (h unitKeyPrefixHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h unitKeyPrefixHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		h.prefixCmd(cmd)
		return next(ctx, cmd)
	}
}

func (h unitKeyPrefixHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		for _, cmd := range cmds {
			h.prefixCmd(cmd)
		}
		return next(ctx, cmds)
	}
}

func (h unitKeyPrefixHook) prefixCmd(cmd redis.Cmder) {
	args := cmd.Args()
	if len(args) < 2 {
		return
	}
	prefixOne := func(i int) {
		if i < 0 || i >= len(args) {
			return
		}
		if s, ok := args[i].(string); ok && s != "" && !strings.HasPrefix(s, h.prefix) {
			args[i] = h.prefix + s
		}
	}
	switch strings.ToLower(cmd.Name()) {
	case "get", "set", "exists", "zadd", "zrange", "expire":
		prefixOne(1)
	case "mget", "del", "unlink":
		for i := 1; i < len(args); i++ {
			prefixOne(i)
		}
	case "eval", "evalsha":
		if len(args) < 3 {
			return
		}
		numKeys, err := strconv.Atoi(fmt.Sprint(args[2]))
		if err != nil || numKeys <= 0 {
			return
		}
		for i := 0; i < numKeys && 3+i < len(args); i++ {
			prefixOne(3 + i)
		}
	}
}

func TestSchedulerCacheGetSnapshotAndBatchWorkWithKeyPrefixHook(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	rdb.AddHook(unitKeyPrefixHook{prefix: "ns:test:"})

	cache, ok := newSchedulerCacheWithChunkSizes(rdb, defaultSchedulerSnapshotMGetChunkSize, defaultSchedulerSnapshotWriteChunkSize).(*schedulerCache)
	require.True(t, ok)

	bucket := service.SchedulerBucket{GroupID: 7, Platform: service.PlatformGemini, Mode: service.SchedulerModeSingle}
	token, err := cache.CaptureBucketWriteToken(ctx, bucket)
	require.NoError(t, err)
	require.NoError(t, cache.SetSnapshot(ctx, bucket, token, []service.Account{
		{ID: 701, Name: "prefixed", Platform: service.PlatformGemini, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true},
	}))
	usedAt := time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC)
	require.NoError(t, cache.UpdateLastUsed(ctx, map[int64]time.Time{701: usedAt}))

	accounts, hit, err := cache.GetSnapshot(ctx, bucket)
	require.NoError(t, err)
	require.True(t, hit)
	require.Len(t, accounts, 1)
	require.Equal(t, int64(701), accounts[0].ID)
	require.NotNil(t, accounts[0].LastUsedAt)
	require.Equal(t, usedAt.UnixMilli(), accounts[0].LastUsedAt.UnixMilli())

	other := service.SchedulerBucket{GroupID: 7, Platform: service.PlatformOpenAI, Mode: service.SchedulerModeSingle}
	snaps, hits, err := cache.GetSnapshotsBatch(ctx, []service.SchedulerBucket{bucket, other})
	require.NoError(t, err)
	require.True(t, hits[bucket])
	require.False(t, hits[other])
	require.Len(t, snaps[bucket], 1)
	require.Equal(t, int64(701), snaps[bucket][0].ID)
}

type blockFirstEvalAfterReturnHook struct {
	evals   atomic.Int32
	entered chan struct{}
	release chan struct{}
}

func (h *blockFirstEvalAfterReturnHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h *blockFirstEvalAfterReturnHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		name := strings.ToLower(cmd.Name())
		if (name == "evalsha" || name == "eval") && h.evals.Add(1) == 1 {
			// Execute Redis read on v1 FIRST, then stall before returning so a
			// remote peer activates v2 and a follower joins this stale v1 flight.
			err := next(ctx, cmd)
			close(h.entered)
			<-h.release
			return err
		}
		return next(ctx, cmd)
	}
}

func (h *blockFirstEvalAfterReturnHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func TestSchedulerCacheFollowerRejectsStaleActiveVersion(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	readerRDB := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	writerRDB := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() {
		_ = readerRDB.Close()
		_ = writerRDB.Close()
	})

	readerCache := NewSchedulerCache(readerRDB)
	writerCache := NewSchedulerCache(writerRDB)
	bucket := service.SchedulerBucket{GroupID: 88, Platform: service.PlatformOpenAI, Mode: service.SchedulerModeSingle}

	token, err := writerCache.CaptureBucketWriteToken(ctx, bucket)
	require.NoError(t, err)
	require.NoError(t, writerCache.SetSnapshot(ctx, bucket, token, []service.Account{
		{ID: 1, Name: "v1", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true},
	}))
	require.NoError(t, getSnapshotInlineScript.Load(ctx, readerRDB).Err())

	hook := &blockFirstEvalAfterReturnHook{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	readerRDB.AddHook(hook)

	leaderDone := make(chan []*service.Account, 1)
	go func() {
		accs, hit, getErr := readerCache.GetSnapshot(ctx, bucket)
		require.NoError(t, getErr)
		require.True(t, hit)
		leaderDone <- accs
	}()

	<-hook.entered
	// Remote peer activates v2 after the leader already read v1.
	require.NoError(t, writerCache.SetSnapshot(ctx, bucket, token, []service.Account{
		{ID: 2, Name: "v2", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true},
	}))

	followerDone := make(chan []*service.Account, 1)
	go func() {
		accs, hit, getErr := readerCache.GetSnapshot(ctx, bucket)
		require.NoError(t, getErr)
		require.True(t, hit)
		followerDone <- accs
	}()

	// Give follower time to join the leader's in-flight singleflight call.
	time.Sleep(25 * time.Millisecond)
	close(hook.release)

	leaderRes := <-leaderDone
	followerRes := <-followerDone
	require.Len(t, leaderRes, 1)
	require.Equal(t, int64(1), leaderRes[0].ID)
	require.Len(t, followerRes, 1)
	require.Equal(t, int64(2), followerRes[0].ID, "follower that started after v2 activation must not accept v1 result")
}
