package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type rollupEngineServiceRepoStub struct {
	*dashboardAggregationRepoTestStub
	routineCalls          int
	dirtyHealCalls        int
	dirtyHealLastLimit    int
	dirtyHealLastCutoff   time.Time
	dirtyHealReturn       int
	uncoveredHours        []time.Time
	findCalls             int
	findLastLimit         int
	backfilledHours       []time.Time
	backfillErrByHourUnix map[int64]error
	sizeBytes             int64
}

func (s *rollupEngineServiceRepoStub) AggregateRangeRoutine(ctx context.Context, start, end time.Time) error {
	s.routineCalls++
	s.lastStart = start
	s.lastEnd = end
	return s.aggregateErr
}

func (s *rollupEngineServiceRepoStub) HealDirtyRollupBuckets(_ context.Context, limit int, rawRetentionCutoff time.Time) (int, error) {
	s.dirtyHealCalls++
	s.dirtyHealLastLimit = limit
	s.dirtyHealLastCutoff = rawRetentionCutoff
	return s.dirtyHealReturn, nil
}

func (s *rollupEngineServiceRepoStub) FindUncoveredClosedRollupHours(_ context.Context, _, _ time.Time, limit int) ([]time.Time, error) {
	s.findCalls++
	s.findLastLimit = limit
	if len(s.uncoveredHours) > limit {
		return s.uncoveredHours[:limit], nil
	}
	return s.uncoveredHours, nil
}

func (s *rollupEngineServiceRepoStub) BackfillMissingClosedHourRollups(_ context.Context, bucketStart time.Time) error {
	if err, ok := s.backfillErrByHourUnix[bucketStart.UTC().Unix()]; ok {
		return err
	}
	s.backfilledHours = append(s.backfilledHours, bucketStart)
	return nil
}

func (s *rollupEngineServiceRepoStub) GetDashboardDimensionRollupSizeBytes(context.Context) (int64, error) {
	return s.sizeBytes, nil
}

func TestDashboardAggregationService_RoutineTickUsesRoutineAggregator(t *testing.T) {
	repo := &rollupEngineServiceRepoStub{
		dashboardAggregationRepoTestStub: &dashboardAggregationRepoTestStub{
			watermark: time.Now().UTC().Add(-2 * time.Minute),
		},
	}
	svc := &DashboardAggregationService{
		repo: repo,
		cfg: config.DashboardAggregationConfig{
			Enabled:                 true,
			IntervalSeconds:         60,
			LookbackSeconds:         120,
			DimensionRollupsEnabled: true,
			Retention: config.DashboardAggregationRetentionConfig{
				UsageLogsDays: 15,
				HourlyDays:    180,
				DailyDays:     730,
			},
		},
	}

	svc.runScheduledAggregation()
	require.Equal(t, 1, repo.routineCalls)
	require.Zero(t, repo.aggregateCalls, "routine tick should invoke AggregateRangeRoutine to skip already-covered closed hours")
}

func TestDashboardAggregationService_DirtyBucketHealAndIncrementalBackfillWithStickyLease(t *testing.T) {
	cache := &fakeLeaderLockCache{}
	baseHour := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	repo := &rollupEngineServiceRepoStub{
		dashboardAggregationRepoTestStub: &dashboardAggregationRepoTestStub{},
		dirtyHealReturn:                  3,
		uncoveredHours: []time.Time{
			baseHour,
			baseHour.Add(-time.Hour),
			baseHour.Add(-2 * time.Hour),
			baseHour.Add(-3 * time.Hour),
			baseHour.Add(-4 * time.Hour),
		},
		sizeBytes: 1 << 30, // 1 GB < 30 GB budget
	}
	svc := &DashboardAggregationService{
		repo:       repo,
		lockCache:  cache,
		instanceID: "leader-1",
		cfg: config.DashboardAggregationConfig{
			Enabled:                 true,
			DimensionRollupsEnabled: true,
			RollupStorageBudgetGB:   30,
			Retention: config.DashboardAggregationRetentionConfig{
				UsageLogsDays: 30,
				HourlyDays:    180,
			},
		},
	}

	// Dirty bucket heal claims up to 6 buckets and retains sticky lease.
	svc.runDirtyBucketHeal()
	require.Equal(t, 1, repo.dirtyHealCalls)
	require.Equal(t, defaultDirtyRollupHealBatchLimit, repo.dirtyHealLastLimit)
	require.Equal(t, "leader-1", cache.heldBy(dashboardAggregationDirtyHealLeaderLockKey))

	// Incremental backfill processes up to 4 uncovered closed hours per tick under sticky lease.
	svc.runIncrementalBackfill()
	require.Equal(t, 1, repo.findCalls)
	require.Equal(t, defaultIncrementalBackfillHoursPerTick, repo.findLastLimit)
	require.Len(t, repo.backfilledHours, 4)
	require.Equal(t, "leader-1", cache.heldBy(dashboardAggregationBackfillLeaderLockKey))

	// A peer instance must skip while leader-1 holds the sticky leases.
	peer := &DashboardAggregationService{
		repo:       repo,
		lockCache:  cache,
		instanceID: "peer-2",
		cfg:        svc.cfg,
	}
	peer.runDirtyBucketHeal()
	peer.runIncrementalBackfill()
	require.Equal(t, 1, repo.dirtyHealCalls)
	require.Equal(t, 1, repo.findCalls)

	// Storage budget exceeded pauses incremental backfill cleanly.
	repo.sizeBytes = 35 << 30 // 35 GB > 30 GB
	svc.runIncrementalBackfill()
	require.Equal(t, 1, repo.findCalls, "backfill must pause when rollup storage budget is exceeded")

	// Stop releases both sticky leases.
	svc.Stop()
	require.Empty(t, cache.heldBy(dashboardAggregationDirtyHealLeaderLockKey))
	require.Empty(t, cache.heldBy(dashboardAggregationBackfillLeaderLockKey))
}

func TestDashboardAggregationService_DirtyHealAndBackfillSkipWhenDimensionRollupsDisabled(t *testing.T) {
	repo := &rollupEngineServiceRepoStub{
		dashboardAggregationRepoTestStub: &dashboardAggregationRepoTestStub{},
		uncoveredHours:                   []time.Time{time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)},
	}
	svc := &DashboardAggregationService{
		repo: repo,
		cfg: config.DashboardAggregationConfig{
			Enabled:                 true,
			DimensionRollupsEnabled: false,
		},
	}

	svc.runDirtyBucketHeal()
	svc.runIncrementalBackfill()
	require.Zero(t, repo.dirtyHealCalls)
	require.Zero(t, repo.findCalls)
	require.Empty(t, repo.backfilledHours)
}

func TestDashboardAggregationService_IncrementalBackfillDefersFailingHourAndConvergesOlderGaps(t *testing.T) {
	baseHour := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	badHour := baseHour
	good1 := baseHour.Add(-time.Hour)
	good2 := baseHour.Add(-2 * time.Hour)
	good3 := baseHour.Add(-3 * time.Hour)
	good4 := baseHour.Add(-4 * time.Hour)

	repo := &rollupEngineServiceRepoStub{
		dashboardAggregationRepoTestStub: &dashboardAggregationRepoTestStub{},
		uncoveredHours:                   []time.Time{badHour, good1, good2, good3, good4},
		backfillErrByHourUnix: map[int64]error{
			badHour.Unix(): errors.New("lock timeout on poisoned bucket"),
		},
	}
	svc := NewDashboardAggregationService(repo, nil, &config.Config{
		DashboardAgg: config.DashboardAggregationConfig{
			Enabled:                 true,
			DimensionRollupsEnabled: true,
			Retention: config.DashboardAggregationRetentionConfig{
				UsageLogsDays: 30,
				HourlyDays:    180,
			},
		},
	})

	// Tick 1: badHour fails and enters cooldown, but good1/good2/good3 STILL backfill in the same tick!
	svc.runIncrementalBackfill()
	require.Equal(t, []time.Time{good1, good2, good3}, repo.backfilledHours)

	// Tick 2: badHour is in cooldown, so fetch expands past it and reaches good4 instead of starving!
	repo.uncoveredHours = []time.Time{badHour, good4}
	repo.backfilledHours = nil
	svc.runIncrementalBackfill()
	require.Equal(t, []time.Time{good4}, repo.backfilledHours)
}

func TestDashboardAggregationService_PGFallbackDoesNotCreateOrphanedRedisLeaderKey(t *testing.T) {
	cache := &fakeLeaderLockCache{}
	repo := &rollupEngineServiceRepoStub{
		dashboardAggregationRepoTestStub: &dashboardAggregationRepoTestStub{},
	}
	svc := NewDashboardAggregationService(repo, nil, &config.Config{
		DashboardAgg: config.DashboardAggregationConfig{
			Enabled:                 true,
			BackfillBatchHours:      1,
			DimensionRollupsEnabled: true,
		},
	})
	svc.SetLeaderLock(cache, nil)

	start := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	end := start.Add(2 * time.Hour)
	// When renewRedisLease=false (PG advisory fallback), aggregateInBatches MUST NOT create a Redis key.
	require.NoError(t, svc.aggregateInBatches(context.Background(), start, end, false))
	require.Empty(t, cache.heldBy(dashboardAggregationLeaderLockKey))
}
