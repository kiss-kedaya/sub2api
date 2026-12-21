package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type dashboardAggregationRepoTestStub struct {
	aggregateCalls       int
	recomputeCalls       int
	cleanupUsageCalls    int
	cleanupDedupCalls    int
	ensurePartitionCalls int
	lastStart            time.Time
	lastEnd              time.Time
	watermark            time.Time
	watermarkErr         error
	aggregateErr         error
	cleanupAggregatesErr error
	cleanupUsageErr      error
	cleanupDedupErr      error
	ensurePartitionErr   error
	aggregateCtx         context.Context
	events               *[]string
}

type dashboardAggregationRollupRepoTestStub struct {
	*dashboardAggregationRepoTestStub
	groupRollupCalls int
	groupRollupAt    time.Time
	groupRollupErr   error
	groupRollupCtx   context.Context
}

func (s *dashboardAggregationRollupRepoTestStub) SyncGroupUsageRollups(ctx context.Context, todayStart time.Time) error {
	s.groupRollupCalls++
	s.groupRollupAt = todayStart
	s.groupRollupCtx = ctx
	if s.events != nil {
		*s.events = append(*s.events, "group_rollup")
	}
	return s.groupRollupErr
}

func (s *dashboardAggregationRepoTestStub) AggregateRange(ctx context.Context, start, end time.Time) error {
	s.aggregateCalls++
	s.aggregateCtx = ctx
	s.lastStart = start
	s.lastEnd = end
	if s.events != nil {
		*s.events = append(*s.events, "dashboard_aggregation")
	}
	return s.aggregateErr
}

func (s *dashboardAggregationRepoTestStub) RecomputeRange(ctx context.Context, start, end time.Time) error {
	s.recomputeCalls++
	return s.AggregateRange(ctx, start, end)
}

func (s *dashboardAggregationRepoTestStub) GetAggregationWatermark(ctx context.Context) (time.Time, error) {
	if s.watermarkErr != nil {
		return time.Time{}, s.watermarkErr
	}
	return s.watermark, nil
}

func (s *dashboardAggregationRepoTestStub) UpdateAggregationWatermark(ctx context.Context, aggregatedAt time.Time) error {
	return nil
}

func (s *dashboardAggregationRepoTestStub) CleanupAggregates(ctx context.Context, hourlyCutoff, dailyCutoff time.Time) error {
	return s.cleanupAggregatesErr
}

func (s *dashboardAggregationRepoTestStub) CleanupUsageLogs(ctx context.Context, cutoff time.Time) error {
	s.cleanupUsageCalls++
	return s.cleanupUsageErr
}

func (s *dashboardAggregationRepoTestStub) CleanupUsageBillingDedup(ctx context.Context, cutoff time.Time) error {
	s.cleanupDedupCalls++
	return s.cleanupDedupErr
}

func (s *dashboardAggregationRepoTestStub) EnsureUsageLogsPartitions(ctx context.Context, now time.Time) error {
	s.ensurePartitionCalls++
	return s.ensurePartitionErr
}

func TestDashboardAggregationService_RunScheduledAggregation_EpochUsesRetentionStart(t *testing.T) {
	repo := &dashboardAggregationRepoTestStub{watermark: time.Unix(0, 0).UTC()}
	svc := &DashboardAggregationService{
		repo: repo,
		cfg: config.DashboardAggregationConfig{
			Enabled:         true,
			IntervalSeconds: 60,
			LookbackSeconds: 120,
			Retention: config.DashboardAggregationRetentionConfig{
				UsageLogsDays: 1,
				HourlyDays:    1,
				DailyDays:     1,
			},
		},
	}

	svc.runScheduledAggregation()

	require.Equal(t, 1, repo.aggregateCalls)
	require.False(t, repo.lastEnd.IsZero())
	require.Equal(t, truncateToDayUTC(repo.lastEnd.AddDate(0, 0, -1)), repo.lastStart)
}

func TestDashboardAggregationService_RunScheduledAggregationSyncsGroupUsageRollups(t *testing.T) {
	baseRepo := &dashboardAggregationRepoTestStub{watermark: time.Now().UTC()}
	repo := &dashboardAggregationRollupRepoTestStub{dashboardAggregationRepoTestStub: baseRepo}
	svc := &DashboardAggregationService{
		repo: repo,
		cfg: config.DashboardAggregationConfig{
			Enabled:         true,
			IntervalSeconds: 60,
			LookbackSeconds: 120,
			Retention: config.DashboardAggregationRetentionConfig{
				UsageLogsDays:         1,
				UsageBillingDedupDays: 2,
				HourlyDays:            1,
				DailyDays:             1,
			},
		},
	}

	before := GroupUsageTodayStart(time.Now())
	svc.runScheduledAggregation()
	after := GroupUsageTodayStart(time.Now())

	require.Equal(t, 1, repo.groupRollupCalls)
	require.Contains(t, []time.Time{before, after}, repo.groupRollupAt)
}

func TestDashboardAggregationService_RunScheduledAggregationSyncsGroupAfterDashboardEarlyReturn(t *testing.T) {
	events := make([]string, 0, 2)
	baseRepo := &dashboardAggregationRepoTestStub{
		watermark:    time.Now().UTC(),
		aggregateErr: errors.New("dashboard aggregation failed"),
		events:       &events,
	}
	repo := &dashboardAggregationRollupRepoTestStub{
		dashboardAggregationRepoTestStub: baseRepo,
		groupRollupErr:                   errors.New("group rollup failed"),
	}
	svc := &DashboardAggregationService{
		repo: repo,
		cfg: config.DashboardAggregationConfig{
			LookbackSeconds: 120,
			Retention: config.DashboardAggregationRetentionConfig{
				UsageLogsDays: 1,
			},
		},
	}

	svc.runScheduledAggregation()

	require.Equal(t, []string{"dashboard_aggregation", "group_rollup"}, events)
	require.NotNil(t, repo.aggregateCtx)
	require.NotNil(t, repo.groupRollupCtx)
	if repo.aggregateCtx == repo.groupRollupCtx {
		t.Fatal("分组日汇总必须使用独立于 dashboard 聚合的 context")
	}
	groupDeadline, ok := repo.groupRollupCtx.Deadline()
	require.True(t, ok, "group rollup context must be bounded")
	require.Greater(t, time.Until(groupDeadline), 5*time.Minute, "允许重建越过数据库默认的 20 秒超时")
	require.LessOrEqual(t, time.Until(groupDeadline), 6*time.Minute)
	require.Greater(t, dashboardAggregationLeaderLockTTL, defaultDashboardAggregationTimeout+6*time.Minute)
}

type dashboardAggregationLeaderLockRecordingCache struct {
	delegate    *fakeLeaderLockCache
	acquireKeys []string
	acquireTTLs []time.Duration
}

func (c *dashboardAggregationLeaderLockRecordingCache) TryAcquireLeaderLock(ctx context.Context, key, owner string, ttl time.Duration) (bool, error) {
	c.acquireKeys = append(c.acquireKeys, key)
	c.acquireTTLs = append(c.acquireTTLs, ttl)
	return c.delegate.TryAcquireLeaderLock(ctx, key, owner, ttl)
}

func (c *dashboardAggregationLeaderLockRecordingCache) ReleaseLeaderLock(ctx context.Context, key, owner string) error {
	return c.delegate.ReleaseLeaderLock(ctx, key, owner)
}

func TestDashboardAggregationService_StartupGroupSyncUsesSharedLongLivedLeaderLock(t *testing.T) {
	delegate := &fakeLeaderLockCache{}
	_, err := delegate.TryAcquireLeaderLock(context.Background(), dashboardAggregationLeaderLockKey, "periodic-peer", time.Hour)
	require.NoError(t, err)
	cache := &dashboardAggregationLeaderLockRecordingCache{delegate: delegate}
	repo := &dashboardAggregationRollupRepoTestStub{dashboardAggregationRepoTestStub: &dashboardAggregationRepoTestStub{}}
	svc := &DashboardAggregationService{
		repo:       repo,
		lockCache:  cache,
		instanceID: "startup-instance",
	}

	svc.runStartupGroupUsageSync()

	require.Len(t, cache.acquireKeys, 1)
	require.Equal(t, dashboardAggregationGroupUsageLeaderLockKey, cache.acquireKeys[0])
	require.NotEqual(t, dashboardAggregationLeaderLockKey, cache.acquireKeys[0])
	require.Len(t, cache.acquireTTLs, 1)
	require.Greater(t, cache.acquireTTLs[0], defaultDashboardAggregationBackfillTimeout)
	require.Equal(t, 1, repo.groupRollupCalls)
}

func TestDashboardAggregationService_ScheduledGroupSyncSkipsWhileStartupSyncOwnsLock(t *testing.T) {
	cache := &fakeLeaderLockCache{}
	_, err := cache.TryAcquireLeaderLock(
		context.Background(),
		dashboardAggregationGroupUsageLeaderLockKey,
		"startup-peer",
		dashboardAggregationGroupUsageLeaderLockTTL,
	)
	require.NoError(t, err)

	repo := &dashboardAggregationRollupRepoTestStub{
		dashboardAggregationRepoTestStub: &dashboardAggregationRepoTestStub{},
	}
	svc := &DashboardAggregationService{
		repo:       repo,
		lockCache:  cache,
		instanceID: "scheduled-instance",
	}

	svc.runScheduledGroupUsageSync()

	require.Zero(t, repo.groupRollupCalls)
}

func TestDashboardAggregationService_CleanupRetentionFailure_DoesNotRecord(t *testing.T) {
	repo := &dashboardAggregationRepoTestStub{cleanupAggregatesErr: errors.New("清理失败")}
	svc := &DashboardAggregationService{
		repo: repo,
		cfg: config.DashboardAggregationConfig{
			Retention: config.DashboardAggregationRetentionConfig{
				UsageLogsDays: 1,
				HourlyDays:    1,
				DailyDays:     1,
			},
		},
	}

	svc.maybeCleanupRetention(context.Background(), time.Now().UTC())

	require.Nil(t, svc.lastRetentionCleanup.Load())
	require.Equal(t, 1, repo.cleanupUsageCalls)
	require.Equal(t, 1, repo.cleanupDedupCalls)
}

func TestDashboardAggregationService_CleanupDedupFailure_DoesNotRecord(t *testing.T) {
	repo := &dashboardAggregationRepoTestStub{cleanupDedupErr: errors.New("dedup cleanup failed")}
	svc := &DashboardAggregationService{
		repo: repo,
		cfg: config.DashboardAggregationConfig{
			Retention: config.DashboardAggregationRetentionConfig{
				UsageLogsDays: 1,
				HourlyDays:    1,
				DailyDays:     1,
			},
		},
	}

	svc.maybeCleanupRetention(context.Background(), time.Now().UTC())

	require.Nil(t, svc.lastRetentionCleanup.Load())
	require.Equal(t, 1, repo.cleanupDedupCalls)
}

func TestDashboardAggregationService_PartitionFailure_DoesNotAggregate(t *testing.T) {
	repo := &dashboardAggregationRepoTestStub{ensurePartitionErr: errors.New("partition failed")}
	svc := &DashboardAggregationService{
		repo: repo,
		cfg: config.DashboardAggregationConfig{
			Enabled:         true,
			IntervalSeconds: 60,
			LookbackSeconds: 120,
			Retention: config.DashboardAggregationRetentionConfig{
				UsageLogsDays:         1,
				UsageBillingDedupDays: 2,
				HourlyDays:            1,
				DailyDays:             1,
			},
		},
	}

	svc.runScheduledAggregation()

	require.Equal(t, 1, repo.ensurePartitionCalls)
	require.Equal(t, 1, repo.aggregateCalls)
}

func TestDashboardAggregationService_TriggerBackfill_TooLarge(t *testing.T) {
	repo := &dashboardAggregationRepoTestStub{}
	svc := &DashboardAggregationService{
		repo: repo,
		cfg: config.DashboardAggregationConfig{
			BackfillEnabled: true,
			BackfillMaxDays: 1,
		},
	}

	start := time.Now().AddDate(0, 0, -3)
	end := time.Now()
	err := svc.TriggerBackfill(start, end)
	require.ErrorIs(t, err, ErrDashboardBackfillTooLarge)
	require.Equal(t, 0, repo.aggregateCalls)
}

type boundedDashboardAggregationRepoTestStub struct {
	*dashboardAggregationRepoTestStub
	aggCalls            int
	usageBoundedCalls   int
	dedupBoundedCalls   int
	usageMaxBatchesSeen []int
	dedupMaxBatchesSeen []int
	usageMoreByCall     []bool
	dedupMoreByCall     []bool
	usageBoundedErr     error
	dedupBoundedErr     error
}

func (s *boundedDashboardAggregationRepoTestStub) CleanupAggregates(ctx context.Context, hourlyCutoff, dailyCutoff time.Time) error {
	s.aggCalls++
	return s.dashboardAggregationRepoTestStub.CleanupAggregates(ctx, hourlyCutoff, dailyCutoff)
}

func (s *boundedDashboardAggregationRepoTestStub) CleanupUsageLogsBounded(_ context.Context, _ time.Time, maxBatches int) (bool, error) {
	s.usageBoundedCalls++
	s.usageMaxBatchesSeen = append(s.usageMaxBatchesSeen, maxBatches)
	if s.usageBoundedErr != nil {
		return true, s.usageBoundedErr
	}
	idx := s.usageBoundedCalls - 1
	if idx < len(s.usageMoreByCall) {
		return s.usageMoreByCall[idx], nil
	}
	return false, nil
}

func (s *boundedDashboardAggregationRepoTestStub) CleanupUsageBillingDedupBounded(_ context.Context, _ time.Time, maxBatches int) (bool, error) {
	s.dedupBoundedCalls++
	s.dedupMaxBatchesSeen = append(s.dedupMaxBatchesSeen, maxBatches)
	if s.dedupBoundedErr != nil {
		return true, s.dedupBoundedErr
	}
	idx := s.dedupBoundedCalls - 1
	if idx < len(s.dedupMoreByCall) {
		return s.dedupMoreByCall[idx], nil
	}
	return false, nil
}

func TestDashboardAggregationService_CleanupRetentionBacklogDoesNotSleepSixHours(t *testing.T) {
	repo := &boundedDashboardAggregationRepoTestStub{
		dashboardAggregationRepoTestStub: &dashboardAggregationRepoTestStub{},
		usageMoreByCall:                  []bool{false, false},
		dedupMoreByCall:                  []bool{true, true, false, false},
	}
	svc := &DashboardAggregationService{
		repo: repo,
		cfg: config.DashboardAggregationConfig{
			Retention: config.DashboardAggregationRetentionConfig{
				UsageLogsDays:         1,
				UsageBillingDedupDays: 2,
				HourlyDays:            1,
				DailyDays:             1,
			},
		},
	}

	t0 := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)

	// Tick 1 (t=0): aggregates & usage_logs drain and enter 6h cooldown; dedup has backlog (more=true).
	svc.maybeCleanupRetention(context.Background(), t0)
	require.Equal(t, 1, repo.aggCalls)
	require.Equal(t, 1, repo.usageBoundedCalls)
	require.Equal(t, 1, repo.dedupBoundedCalls)
	require.Equal(t, []int{defaultDashboardDedupRetentionMaxBatches}, repo.dedupMaxBatchesSeen)
	require.Equal(t, 6, defaultDashboardDedupRetentionMaxBatches)
	require.Equal(t, 2, defaultDashboardRetentionMaxBatches)
	require.Equal(t, []int{defaultDashboardRetentionMaxBatches}, repo.usageMaxBatchesSeen)
	require.Nil(t, svc.lastRetentionCleanup.Load(), "must not mark whole retention cooled while dedup still has backlog")

	// Tick 2 (t=+1m): dedup continues draining on next 1m tick; aggregates & usage_logs are NOT re-triggered.
	svc.maybeCleanupRetention(context.Background(), t0.Add(time.Minute))
	require.Equal(t, 1, repo.aggCalls)
	require.Equal(t, 1, repo.usageBoundedCalls)
	require.Equal(t, 2, repo.dedupBoundedCalls)
	require.Nil(t, svc.lastRetentionCleanup.Load())

	// Tick 3 (t=+2m): dedup finally drains (more=false) and now enters its 6h cooldown.
	svc.maybeCleanupRetention(context.Background(), t0.Add(2*time.Minute))
	require.Equal(t, 1, repo.aggCalls)
	require.Equal(t, 1, repo.usageBoundedCalls)
	require.Equal(t, 3, repo.dedupBoundedCalls)
	require.NotNil(t, svc.lastRetentionCleanup.Load())

	// Tick 4 (t=+3m): all three items are drained and in cooldown — nothing runs.
	svc.maybeCleanupRetention(context.Background(), t0.Add(3*time.Minute))
	require.Equal(t, 1, repo.aggCalls)
	require.Equal(t, 1, repo.usageBoundedCalls)
	require.Equal(t, 3, repo.dedupBoundedCalls)

	// Tick 5 (t=+6h): aggregates & usage_logs cooldown expired, while dedup (drained at +2m) stays in cooldown.
	svc.maybeCleanupRetention(context.Background(), t0.Add(dashboardAggregationRetentionInterval))
	require.Equal(t, 2, repo.aggCalls)
	require.Equal(t, 2, repo.usageBoundedCalls)
	require.Equal(t, 3, repo.dedupBoundedCalls)

	// Tick 6 (t=+6h2m): dedup's own 6h cooldown expires; aggregates & usage_logs stay in cooldown.
	svc.maybeCleanupRetention(context.Background(), t0.Add(dashboardAggregationRetentionInterval+2*time.Minute))
	require.Equal(t, 2, repo.aggCalls)
	require.Equal(t, 2, repo.usageBoundedCalls)
	require.Equal(t, 4, repo.dedupBoundedCalls)
}

func TestDashboardAggregationService_CleanupUsageLogsBacklogDecoupledFromOtherItems(t *testing.T) {
	repo := &boundedDashboardAggregationRepoTestStub{
		dashboardAggregationRepoTestStub: &dashboardAggregationRepoTestStub{},
		usageMoreByCall:                  []bool{true, false},
		dedupMoreByCall:                  []bool{false},
	}
	svc := &DashboardAggregationService{
		repo: repo,
		cfg: config.DashboardAggregationConfig{
			Retention: config.DashboardAggregationRetentionConfig{
				UsageLogsDays:         1,
				UsageBillingDedupDays: 2,
				HourlyDays:            1,
				DailyDays:             1,
			},
		},
	}

	t0 := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)

	svc.maybeCleanupRetention(context.Background(), t0)
	require.Equal(t, 1, repo.aggCalls)
	require.Equal(t, 1, repo.usageBoundedCalls)
	require.Equal(t, 1, repo.dedupBoundedCalls)
	require.Equal(t, []int{defaultDashboardRetentionMaxBatches}, repo.usageMaxBatchesSeen)
	require.Nil(t, svc.lastRetentionCleanup.Load())

	// Next 1m tick only continues draining usage_logs.
	svc.maybeCleanupRetention(context.Background(), t0.Add(time.Minute))
	require.Equal(t, 1, repo.aggCalls)
	require.Equal(t, 2, repo.usageBoundedCalls)
	require.Equal(t, 1, repo.dedupBoundedCalls)
	require.NotNil(t, svc.lastRetentionCleanup.Load())

	// After draining, usage_logs enters 6h cooldown too.
	svc.maybeCleanupRetention(context.Background(), t0.Add(2*time.Minute))
	require.Equal(t, 1, repo.aggCalls)
	require.Equal(t, 2, repo.usageBoundedCalls)
	require.Equal(t, 1, repo.dedupBoundedCalls)
}

func TestDashboardAggregationService_MultiInstanceCadenceGuardSkipsRecentWatermark(t *testing.T) {
	cache := &fakeLeaderLockCache{}
	baseRepo := &dashboardAggregationRepoTestStub{
		watermark: time.Now().UTC().Add(-10 * time.Second),
	}
	repo := &dashboardAggregationRollupRepoTestStub{dashboardAggregationRepoTestStub: baseRepo}
	svc := &DashboardAggregationService{
		repo:       repo,
		lockCache:  cache,
		instanceID: "peer-2",
		cfg: config.DashboardAggregationConfig{
			Enabled:         true,
			IntervalSeconds: 60,
			LookbackSeconds: 120,
			Retention: config.DashboardAggregationRetentionConfig{
				UsageLogsDays: 1,
				HourlyDays:    1,
				DailyDays:     1,
			},
		},
	}

	// Watermark was updated 10s ago (< 55s cadence): peer must skip both
	// dashboard aggregation and group usage rollup sync, and release its lock.
	svc.runScheduledAggregation()
	require.Zero(t, repo.aggregateCalls, "peer must skip redundant aggregation within cadence window")
	require.Zero(t, repo.groupRollupCalls, "skipped cycle must not trigger group usage rollup sync")

	ok, err := cache.TryAcquireLeaderLock(context.Background(), dashboardAggregationLeaderLockKey, "peer-3", time.Minute)
	require.NoError(t, err)
	require.True(t, ok, "leader lock must be released on skipped cycle")
	require.NoError(t, cache.ReleaseLeaderLock(context.Background(), dashboardAggregationLeaderLockKey, "peer-3"))

	// Once watermark ages past interval - 5s (55s), the next peer runs normally.
	baseRepo.watermark = time.Now().UTC().Add(-57 * time.Second)
	svc.runScheduledAggregation()
	require.Equal(t, 1, repo.aggregateCalls)
	require.Equal(t, 1, repo.groupRollupCalls)

	// If watermark read errors, never skip silently — fall through to aggregate.
	baseRepo.watermarkErr = errors.New("watermark unavailable")
	svc.runScheduledAggregation()
	require.Equal(t, 2, repo.aggregateCalls)
	require.Equal(t, 2, repo.groupRollupCalls)
}

func TestDashboardAggregationService_MultiInstanceCadenceGuardHandlesClockSkewAndFarFuture(t *testing.T) {
	cache := &fakeLeaderLockCache{}
	baseRepo := &dashboardAggregationRepoTestStub{
		watermark: time.Now().UTC().Add(2 * time.Second), // minor peer clock skew
	}
	repo := &dashboardAggregationRollupRepoTestStub{dashboardAggregationRepoTestStub: baseRepo}
	svc := &DashboardAggregationService{
		repo:       repo,
		lockCache:  cache,
		instanceID: "peer-skew",
		cfg: config.DashboardAggregationConfig{
			Enabled:         true,
			IntervalSeconds: 60,
			LookbackSeconds: 120,
		},
	}

	svc.runScheduledAggregation()
	require.Zero(t, repo.aggregateCalls, "small positive clock skew should still skip")
	require.Zero(t, repo.groupRollupCalls)

	// A far-future watermark must not wedge scheduled aggregation.
	baseRepo.watermark = time.Now().UTC().Add(time.Hour)
	svc.runScheduledAggregation()
	require.Equal(t, 1, repo.aggregateCalls)
	require.Equal(t, 1, repo.groupRollupCalls)
}

type archiveBoundedDashboardAggregationRepoTestStub struct {
	*boundedDashboardAggregationRepoTestStub
	archiveCalls          int
	archiveMaxBatchesSeen []int
	archiveCutoffsSeen    []time.Time
	archiveMoreByCall     []bool
	archiveErr            error
}

func (s *archiveBoundedDashboardAggregationRepoTestStub) CleanupUsageBillingDedupArchiveBounded(_ context.Context, cutoff time.Time, maxBatches int) (bool, error) {
	s.archiveCalls++
	s.archiveCutoffsSeen = append(s.archiveCutoffsSeen, cutoff)
	s.archiveMaxBatchesSeen = append(s.archiveMaxBatchesSeen, maxBatches)
	if s.archiveErr != nil {
		return true, s.archiveErr
	}
	idx := s.archiveCalls - 1
	if idx < len(s.archiveMoreByCall) {
		return s.archiveMoreByCall[idx], nil
	}
	return false, nil
}

func TestDashboardAggregationService_CleanupDedupArchiveRetentionDecoupledAndEffectiveDays(t *testing.T) {
	t0 := time.Date(2026, 12, 21, 4, 0, 0, 0, time.UTC)

	t.Run("backlog_and_error_do_not_block_other_items_and_default_is_90d", func(t *testing.T) {
		repo := &archiveBoundedDashboardAggregationRepoTestStub{
			boundedDashboardAggregationRepoTestStub: &boundedDashboardAggregationRepoTestStub{
				dashboardAggregationRepoTestStub: &dashboardAggregationRepoTestStub{},
			},
			// Tick 1 fails before consulting archiveMoreByCall; Tick 2 (idx=1) returns true; Tick 3 (idx=2) drains.
			archiveMoreByCall: []bool{false, true, false},
			archiveErr:        errors.New("statement timeout"),
		}
		svc := &DashboardAggregationService{
			repo: repo,
			cfg: config.DashboardAggregationConfig{
				Retention: config.DashboardAggregationRetentionConfig{
					UsageLogsDays:         15,
					UsageBillingDedupDays: 15,
					HourlyDays:            180,
					DailyDays:             730,
				},
			},
		}

		// Tick 1: archive error logs and does NOT enter cooldown, while agg/usage/dedup drain normally.
		svc.maybeCleanupRetention(context.Background(), t0)
		require.Equal(t, 1, repo.aggCalls)
		require.Equal(t, 1, repo.usageBoundedCalls)
		require.Equal(t, 1, repo.dedupBoundedCalls)
		require.Equal(t, 1, repo.archiveCalls)
		require.Equal(t, []int{defaultDashboardDedupArchiveRetentionMaxBatches}, repo.archiveMaxBatchesSeen)
		require.Equal(t, t0.AddDate(0, 0, -90), repo.archiveCutoffsSeen[0])
		require.Nil(t, svc.lastRetentionCleanup.Load())

		// Tick 2: archive clears error with more=true; other items stay cooled.
		repo.archiveErr = nil
		svc.maybeCleanupRetention(context.Background(), t0.Add(time.Minute))
		require.Equal(t, 1, repo.aggCalls)
		require.Equal(t, 1, repo.usageBoundedCalls)
		require.Equal(t, 1, repo.dedupBoundedCalls)
		require.Equal(t, 2, repo.archiveCalls)
		require.Nil(t, svc.lastRetentionCleanup.Load())

		// Tick 3: archive drains on next 1m tick and marks overall retention cooled.
		svc.maybeCleanupRetention(context.Background(), t0.Add(2*time.Minute))
		require.Equal(t, 3, repo.archiveCalls)
		require.NotNil(t, svc.lastRetentionCleanup.Load())
	})

	t.Run("explicit_60d_and_clamp_to_dedup_days", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			dedupDays   int
			archiveDays int
			wantDays    int
		}{
			{"explicit_60d_when_dedup_15d", 15, 60, 60},
			{"default_0_when_dedup_120d_clamps_to_dedup_days", 120, 0, 120},
		} {
			t.Run(tc.name, func(t *testing.T) {
				repo := &archiveBoundedDashboardAggregationRepoTestStub{
					boundedDashboardAggregationRepoTestStub: &boundedDashboardAggregationRepoTestStub{
						dashboardAggregationRepoTestStub: &dashboardAggregationRepoTestStub{},
					},
				}
				svc := &DashboardAggregationService{
					repo: repo,
					cfg: config.DashboardAggregationConfig{
						Retention: config.DashboardAggregationRetentionConfig{
							UsageLogsDays:                tc.dedupDays,
							UsageBillingDedupDays:        tc.dedupDays,
							UsageBillingDedupArchiveDays: tc.archiveDays,
							HourlyDays:                   180,
							DailyDays:                    730,
						},
					},
				}
				svc.maybeCleanupRetention(context.Background(), t0)
				require.Equal(t, []time.Time{t0.AddDate(0, 0, -tc.wantDays)}, repo.archiveCutoffsSeen)
			})
		}
	})
}
