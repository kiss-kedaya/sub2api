//go:build unit

package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9" //nolint:depguard // Exercise ChannelMonitorV2Aggregator sticky leader lease against miniredis.
	"github.com/stretchr/testify/require"
)

func TestChannelMonitorV2MaxChunkForDepth(t *testing.T) {
	now := time.Date(2026, 8, 8, 12, 0, 0, 0, time.UTC)

	// Within last day → tightest ceiling (2h).
	require.Equal(t, channelMonitorV2MaxChunkNear1d, channelMonitorV2MaxChunkForDepth(now, now.Add(-2*time.Hour)))
	// Between 1d and 7d → 4h.
	require.Equal(t, channelMonitorV2MaxChunkNear7d, channelMonitorV2MaxChunkForDepth(now, now.Add(-2*24*time.Hour)))
	// Older than 7d → 6h (never 24h default).
	require.Equal(t, channelMonitorV2MaxChunkFar, channelMonitorV2MaxChunkForDepth(now, now.Add(-10*24*time.Hour)))
	require.Less(t, channelMonitorV2MaxChunkFar, 24*time.Hour)
	require.Equal(t, time.Hour, channelMonitorV2BackfillChunkInit)
	require.Equal(t, 15*time.Minute, channelMonitorV2MinBackfillChunk)
}

func TestChannelMonitorV2AggregatorRunBudgetOutlivesStatementTimeout(t *testing.T) {
	require.Equal(t, 2*time.Minute, channelMonitorV2RecentOverlap)
	require.Equal(t, 3*time.Minute, channelMonitorV2RunTimeout)
	require.Greater(t, channelMonitorV2LockTTL, channelMonitorV2RunTimeout)
}

func TestChannelMonitorV2AllowBackfill(t *testing.T) {
	now := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	require.False(t, channelMonitorV2AllowBackfill(time.Second, time.Time{}, now))
	require.False(t, channelMonitorV2AllowBackfill(9*time.Second, now.Add(-time.Hour), now))
	require.False(t, channelMonitorV2AllowBackfill(time.Second, now.Add(-5*time.Minute), now))
	require.True(t, channelMonitorV2AllowBackfill(time.Second, now.Add(-20*time.Minute), now))
}

func TestChannelMonitorV2AggregatorSetLeaderLock(t *testing.T) {
	s := NewChannelMonitorV2Aggregator(nil, nil, nil)
	cache := &fakeLeaderLockCache{}
	s.SetLeaderLock(cache, nil)
	require.Equal(t, cache, s.lockCache)
}

func TestChannelMonitorV2AggregatorAdaptiveChunk(t *testing.T) {
	s := NewChannelMonitorV2Aggregator(nil, nil, nil)
	now := time.Date(2026, 8, 8, 12, 0, 0, 0, time.UTC)
	cursor := now.Add(-3 * time.Hour)

	// Failure shrinks chunk and sets backoff floor.
	s.backfillChunk = 2 * time.Hour
	s.recordBackfillFailure(now, cursor)
	require.Equal(t, time.Hour, s.backfillChunk)
	require.Equal(t, time.Minute, s.nextWaitFloor)
	require.Equal(t, 1, s.backfillFailures)

	// Repeated failure halves again and raises floor.
	s.recordBackfillFailure(now, cursor)
	require.Equal(t, 30*time.Minute, s.backfillChunk)
	require.Equal(t, 2*time.Minute, s.nextWaitFloor)

	// Fast success grows within depth ceiling and clears backoff.
	s.recordBackfillSuccess(cursor.Add(-30*time.Minute), 5*time.Second, now)
	require.Equal(t, 0, s.backfillFailures)
	require.Equal(t, time.Duration(0), s.nextWaitFloor)
	require.Greater(t, s.backfillChunk, 30*time.Minute)
	require.LessOrEqual(t, s.backfillChunk, channelMonitorV2MaxChunkForDepth(now, cursor.Add(-30*time.Minute)))
}

func TestChannelMonitorV2AggregatorShouldAggregateWhenMainSiteConfigDisabled(t *testing.T) {
	disabledMainRepo := &stubMonitorV2ConfigRepo{
		cfg: &ChannelMonitorV2Config{
			Enabled:                false,
			RefreshIntervalSeconds: 45,
		},
	}

	// Runtime v2 enabled + persisted main-site cfg.Enabled=false: aggregation must stay active
	// so subsite self-operated monitor views keep receiving fresh buckets.
	aggEnabled := NewChannelMonitorV2Aggregator(
		disabledMainRepo,
		nil,
		channelMonitorRuntimeStub{rt: ChannelMonitorRuntime{Enabled: true, Mode: ChannelMonitorModeV2}},
	)
	allowed, interval := aggEnabled.shouldAggregate(context.Background())
	require.True(t, allowed)
	require.Equal(t, 45*time.Second, interval)

	// Runtime monitoring disabled or mode != v2: aggregation stays off.
	aggDisabled := NewChannelMonitorV2Aggregator(
		disabledMainRepo,
		nil,
		channelMonitorRuntimeStub{rt: ChannelMonitorRuntime{Enabled: false, Mode: ChannelMonitorModeV2}},
	)
	allowed, _ = aggDisabled.shouldAggregate(context.Background())
	require.False(t, allowed)

	aggV1 := NewChannelMonitorV2Aggregator(
		disabledMainRepo,
		nil,
		channelMonitorRuntimeStub{rt: ChannelMonitorRuntime{Enabled: true, Mode: ChannelMonitorModeV1}},
	)
	allowed, _ = aggV1.shouldAggregate(context.Background())
	require.False(t, allowed)
}

var testMiniredisAcquireOrRenewScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  redis.call("PEXPIRE", KEYS[1], ARGV[2])
  return 1
end
if redis.call("SET", KEYS[1], ARGV[1], "NX", "PX", ARGV[2]) then
  return 1
end
return 0
`)

var testMiniredisReleaseScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("DEL", KEYS[1])
end
return 0
`)

type miniredisStickyLeaderLockCache struct {
	rdb *redis.Client
}

func (c *miniredisStickyLeaderLockCache) TryAcquireLeaderLock(ctx context.Context, key, owner string, ttl time.Duration) (bool, error) {
	return c.rdb.SetNX(ctx, "leader:lock:"+key, owner, ttl).Result()
}

func (c *miniredisStickyLeaderLockCache) TryAcquireOrRenewLeaderLock(ctx context.Context, key, owner string, ttl time.Duration) (bool, error) {
	acquired, err := testMiniredisAcquireOrRenewScript.Run(ctx, c.rdb, []string{"leader:lock:" + key}, owner, ttl.Milliseconds()).Int64()
	if err != nil {
		return false, err
	}
	return acquired == 1, nil
}

func (c *miniredisStickyLeaderLockCache) ReleaseLeaderLock(ctx context.Context, key, owner string) error {
	return testMiniredisReleaseScript.Run(ctx, c.rdb, []string{"leader:lock:" + key}, owner).Err()
}

func TestChannelMonitorV2Aggregator_LeaseTTLAtLeastThreeIntervals(t *testing.T) {
	require.GreaterOrEqual(t, channelMonitorV2LeaseTTL(time.Minute), 3*time.Minute)
	require.GreaterOrEqual(t, channelMonitorV2LeaseTTL(time.Minute), channelMonitorV2RunTimeout+time.Minute)
	require.Equal(t, 6*time.Minute, channelMonitorV2LeaseTTL(2*time.Minute))
}

func TestChannelMonitorV2Aggregator_StickyLeaderLease_FourReplicasAndFailover(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	cache := &miniredisStickyLeaderLockCache{rdb: rdb}

	now := time.Now().UTC().Truncate(time.Minute)
	const replicas = 4
	var (
		mu          sync.Mutex
		runsByOwner = make(map[string]int)
		totalRuns   int
	)

	aggs := make([]*ChannelMonitorV2Aggregator, replicas)
	for i := range aggs {
		idx := i
		repo := &cmv2PruneRepo{wm: cmv2SteadyStateWatermark(now)}
		agg := NewChannelMonitorV2Aggregator(repo, nil, nil)
		agg.SetLeaderLock(cache, nil)
		// Track which replica executed live aggregation by inspecting per-replica repo count after run.
		_ = idx
		aggs[i] = agg
	}
	// LIFO cleanup: stop & drain all aggregators before closing rdb/miniredis.
	t.Cleanup(func() { _ = rdb.Close() })
	t.Cleanup(func() {
		for _, agg := range aggs {
			agg.Stop()
		}
	})

	recordCounts := func() {
		mu.Lock()
		defer mu.Unlock()
		totalRuns = 0
		for _, agg := range aggs {
			repo, ok := agg.repo.(*cmv2PruneRepo)
			require.True(t, ok)
			repo.mu.Lock()
			c := repo.live
			repo.mu.Unlock()
			if c > 0 {
				runsByOwner[agg.instanceID] = c
				totalRuns += c
			}
		}
	}

	// Two staggered concurrent rounds across all 4 replicas: only 1 leader runs once per round.
	for round := 0; round < 2; round++ {
		var wg sync.WaitGroup
		for _, agg := range aggs {
			wg.Add(1)
			go func(a *ChannelMonitorV2Aggregator) {
				defer wg.Done()
				a.runOnceWithInterval(time.Minute)
			}(agg)
		}
		wg.Wait()
	}

	recordCounts()
	require.Equal(t, 2, totalRuns, "4 replicas x 2 ticks must execute live aggregation only twice total")
	require.Len(t, runsByOwner, 1, "sticky lease must stay pinned to one leader across rounds")

	var leader *ChannelMonitorV2Aggregator
	for _, agg := range aggs {
		if runsByOwner[agg.instanceID] > 0 {
			leader = agg
			break
		}
	}
	require.NotNil(t, leader)

	// Advance 2m (< 4m lease TTL): leader renews, peers still stay locked out.
	mr.FastForward(2 * time.Minute)
	for _, agg := range aggs {
		agg.runOnceWithInterval(time.Minute)
	}
	recordCounts()
	require.Equal(t, 3, totalRuns)
	require.Len(t, runsByOwner, 1, "leader renewal must keep peers locked out")

	// Leader Stop() releases the sticky lease immediately; standby replica takes over on next tick.
	leader.Stop()
	require.False(t, mr.Exists("leader:lock:"+channelMonitorV2AggregatorLockKey), "Stop() must release sticky lease")

	for _, agg := range aggs {
		if agg == leader {
			continue
		}
		agg.runOnceWithInterval(time.Minute)
	}
	recordCounts()
	require.Equal(t, 4, totalRuns)
	require.Len(t, runsByOwner, 2, "standby replica must take over immediately after leader Stop()")
}
