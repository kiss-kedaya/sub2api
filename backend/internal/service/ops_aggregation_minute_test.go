package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9" //nolint:depguard // Exercise opsAggregation minute leader lock against miniredis.
	"github.com/stretchr/testify/require"
)

type minuteChunkCall struct {
	start time.Time
	end   time.Time
}

func newMinuteTestConfig() *config.Config {
	return &config.Config{
		Ops: config.OpsConfig{
			Enabled: true,
			Aggregation: config.OpsAggregationConfig{
				Enabled: true,
			},
		},
	}
}

func TestOpsAggregationService_MinuteBackfillEmptyTable(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	fixedNow := time.Date(2026, 12, 6, 12, 0, 15, 0, time.UTC)
	wantEnd := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	wantStart := wantEnd.Add(-12 * time.Hour)

	var (
		mu         sync.Mutex
		calls      []minuteChunkCall
		heartbeats []*OpsUpsertJobHeartbeatInput
	)
	repo := &opsRepoMock{
		GetLatestMinuteBucketStartFn: func(context.Context) (time.Time, bool, error) {
			return time.Time{}, false, nil
		},
		UpsertMinuteTrafficMetricsFn: func(_ context.Context, start, end time.Time) error {
			mu.Lock()
			calls = append(calls, minuteChunkCall{start: start, end: end})
			mu.Unlock()
			return nil
		},
		UpsertJobHeartbeatFn: func(_ context.Context, input *OpsUpsertJobHeartbeatInput) error {
			mu.Lock()
			heartbeats = append(heartbeats, input)
			mu.Unlock()
			return nil
		},
	}

	svc := NewOpsAggregationService(repo, nil, nil, rdb, newMinuteTestConfig())
	svc.nowFunc = func() time.Time { return fixedNow }
	svc.aggregateMinute()

	// 12h / 15m = 48 contiguous chunks.
	require.Len(t, calls, 48)
	require.Equal(t, wantStart, calls[0].start)
	require.Equal(t, wantEnd, calls[len(calls)-1].end)
	for i, c := range calls {
		require.Equal(t, 15*time.Minute, c.end.Sub(c.start))
		if i > 0 {
			require.Equal(t, calls[i-1].end, c.start)
		}
	}

	require.Len(t, heartbeats, 1)
	require.Equal(t, opsAggMinuteJobName, heartbeats[0].JobName)
	require.NotNil(t, heartbeats[0].LastSuccessAt)
	require.Nil(t, heartbeats[0].LastError)
	// Sticky leader lease stays held between ticks and is released on Stop().
	require.True(t, mr.Exists(opsAggMinuteLeaderLockKey), "sticky leader lease must remain held between ticks")
	val, err := mr.Get(opsAggMinuteLeaderLockKey)
	require.NoError(t, err)
	require.Equal(t, svc.instanceID, val)
	svc.Stop()
	require.False(t, mr.Exists(opsAggMinuteLeaderLockKey), "sticky leader lease must be released on Stop()")
}

func TestOpsAggregationService_MinuteSafeLagAndOverlap(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	// 5 seconds past 12:00:00 -> within 10s safety lag -> end must clamp to 11:59:00.
	fixedNow := time.Date(2026, 12, 6, 12, 0, 5, 0, time.UTC)
	latest := time.Date(2026, 12, 6, 11, 58, 0, 0, time.UTC)

	var calls []minuteChunkCall
	repo := &opsRepoMock{
		GetLatestMinuteBucketStartFn: func(context.Context) (time.Time, bool, error) {
			return latest, true, nil
		},
		UpsertMinuteTrafficMetricsFn: func(_ context.Context, start, end time.Time) error {
			calls = append(calls, minuteChunkCall{start: start, end: end})
			return nil
		},
	}

	svc := NewOpsAggregationService(repo, nil, nil, rdb, newMinuteTestConfig())
	svc.nowFunc = func() time.Time { return fixedNow }
	svc.aggregateMinute()

	require.Len(t, calls, 1)
	require.Equal(t, time.Date(2026, 12, 6, 11, 55, 0, 0, time.UTC), calls[0].start, "3m overlap before latest")
	require.Equal(t, time.Date(2026, 12, 6, 11, 59, 0, 0, time.UTC), calls[0].end, "10s safety lag excludes unclosed 11:59..12:00")
}

func TestOpsAggregationService_MinuteBackfillClampsLargeGapTo12Hours(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	fixedNow := time.Date(2026, 12, 6, 12, 0, 20, 0, time.UTC)
	staleLatest := fixedNow.Add(-48 * time.Hour)

	var calls []minuteChunkCall
	repo := &opsRepoMock{
		GetLatestMinuteBucketStartFn: func(context.Context) (time.Time, bool, error) {
			return staleLatest, true, nil
		},
		UpsertMinuteTrafficMetricsFn: func(_ context.Context, start, end time.Time) error {
			calls = append(calls, minuteChunkCall{start: start, end: end})
			return nil
		},
	}

	svc := NewOpsAggregationService(repo, nil, nil, rdb, newMinuteTestConfig())
	svc.nowFunc = func() time.Time { return fixedNow }
	svc.aggregateMinute()

	require.Len(t, calls, 48)
	require.Equal(t, time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC), calls[0].start)
	require.Equal(t, time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC), calls[len(calls)-1].end)
}

func TestOpsAggregationService_MinuteLeaderLockAndErrorHeartbeat(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	// Pre-hold leader lock as another replica -> must skip completely.
	require.NoError(t, rdb.Set(context.Background(), opsAggMinuteLeaderLockKey, "other-replica", time.Minute).Err())
	called := false
	repo := &opsRepoMock{
		UpsertMinuteTrafficMetricsFn: func(context.Context, time.Time, time.Time) error {
			called = true
			return nil
		},
	}
	svc := NewOpsAggregationService(repo, nil, nil, rdb, newMinuteTestConfig())
	svc.nowFunc = func() time.Time { return time.Date(2026, 12, 6, 12, 0, 20, 0, time.UTC) }
	svc.aggregateMinute()
	require.False(t, called, "must skip when another replica holds minute leader lock")

	// Release lock and fail on chunk 2 -> must stop immediately and record error heartbeat.
	mr.Del(opsAggMinuteLeaderLockKey)
	attempt := 0
	var lastHB *OpsUpsertJobHeartbeatInput
	repo.GetLatestMinuteBucketStartFn = func(context.Context) (time.Time, bool, error) {
		return time.Date(2026, 12, 6, 11, 30, 0, 0, time.UTC), true, nil
	}
	repo.UpsertMinuteTrafficMetricsFn = func(context.Context, time.Time, time.Time) error {
		attempt++
		if attempt == 2 {
			return errors.New("chunk 2 db boom")
		}
		return nil
	}
	repo.UpsertJobHeartbeatFn = func(_ context.Context, input *OpsUpsertJobHeartbeatInput) error {
		lastHB = input
		return nil
	}

	svc.aggregateMinute()
	require.Equal(t, 2, attempt)
	require.NotNil(t, lastHB)
	require.Equal(t, opsAggMinuteJobName, lastHB.JobName)
	require.NotNil(t, lastHB.LastError)
	require.Contains(t, *lastHB.LastError, "chunk 2 db boom")
}

type alertModeCaptureOpsRepo struct {
	*opsRepoMock
	overviewMode   OpsQueryMode
	percentileMode OpsQueryMode
}

func (r *alertModeCaptureOpsRepo) GetDashboardOverview(_ context.Context, filter *OpsDashboardFilter) (*OpsDashboardOverview, error) {
	if filter != nil {
		r.overviewMode = filter.QueryMode
	}
	return &OpsDashboardOverview{RequestCountSLA: 100, ErrorRate: 0.05}, nil
}

func (r *alertModeCaptureOpsRepo) GetLatencyPercentiles(_ context.Context, filter *OpsDashboardFilter, _, _ time.Time) (*OpsLatencyPercentiles, error) {
	if filter != nil {
		r.percentileMode = filter.QueryMode
	}
	return &OpsLatencyPercentiles{SampleCount: 100, P95Ms: 250}, nil
}

func TestOpsAlertEvaluatorUsesAutoQueryMode(t *testing.T) {
	t.Parallel()

	repo := &alertModeCaptureOpsRepo{opsRepoMock: &opsRepoMock{}}
	svc := &OpsAlertEvaluatorService{opsRepo: repo}
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	val, ok := svc.computeRuleMetric(context.Background(),
		&OpsAlertRule{ID: 1, MetricType: "error_rate"},
		nil, now.Add(-5*time.Minute), now, "", nil)
	require.True(t, ok)
	require.InDelta(t, 5.0, val, 1e-6)
	require.Equal(t, OpsQueryModeAuto, repo.overviewMode)

	p95, ok := svc.computeRuleMetric(context.Background(),
		&OpsAlertRule{ID: 2, MetricType: OpsMetricP95LatencyMs},
		nil, now.Add(-5*time.Minute), now, "", nil)
	require.True(t, ok)
	require.InDelta(t, 250.0, p95, 1e-6)
	require.Equal(t, OpsQueryModeAuto, repo.percentileMode)
}

type hourlyOpsRepoStub struct {
	*opsRepoMock
	getLatestHourlyFn func(context.Context) (time.Time, bool, error)
	upsertHourlyFn    func(context.Context, time.Time, time.Time) error
}

func (r *hourlyOpsRepoStub) GetLatestHourlyBucketStart(ctx context.Context) (time.Time, bool, error) {
	if r.getLatestHourlyFn != nil {
		return r.getLatestHourlyFn(ctx)
	}
	return r.opsRepoMock.GetLatestHourlyBucketStart(ctx)
}

func (r *hourlyOpsRepoStub) UpsertHourlyMetrics(ctx context.Context, start, end time.Time) error {
	if r.upsertHourlyFn != nil {
		return r.upsertHourlyFn(ctx, start, end)
	}
	return r.opsRepoMock.UpsertHourlyMetrics(ctx, start, end)
}

func TestOpsAggregationService_LeaseTTLsAtLeastThreeIntervals(t *testing.T) {
	t.Parallel()
	require.GreaterOrEqual(t, opsAggMinuteLeaderLockTTL, 3*opsAggMinuteInterval)
	require.GreaterOrEqual(t, opsAggHourlyLeaderLockTTL, 3*opsAggHourlyInterval)
	require.GreaterOrEqual(t, opsAggDailyLeaderLockTTL, 3*opsAggDailyInterval)
}

func TestOpsAggregationService_StickyLeaderLease_MultiReplicaAndFailover(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	const replicas = 4
	var (
		mu             sync.Mutex
		minuteByInst   = make(map[string]int)
		hourlyByInst   = make(map[string]int)
		totalMinute    int
		totalHourly    int
		fixedNowMinute = time.Date(2026, 12, 7, 12, 6, 20, 0, time.UTC)
	)

	services := make([]*OpsAggregationService, replicas)
	for i := range services {
		idx := i
		repo := &hourlyOpsRepoStub{
			opsRepoMock: &opsRepoMock{
				GetLatestMinuteBucketStartFn: func(context.Context) (time.Time, bool, error) {
					return fixedNowMinute.Add(-2 * time.Minute), true, nil
				},
				UpsertMinuteTrafficMetricsFn: func(context.Context, time.Time, time.Time) error {
					mu.Lock()
					minuteByInst[services[idx].instanceID]++
					totalMinute++
					mu.Unlock()
					return nil
				},
			},
			getLatestHourlyFn: func(context.Context) (time.Time, bool, error) {
				// One hour behind end-1h so every leader tick would aggregate unless locked out.
				return time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC), true, nil
			},
			upsertHourlyFn: func(context.Context, time.Time, time.Time) error {
				mu.Lock()
				hourlyByInst[services[idx].instanceID]++
				totalHourly++
				mu.Unlock()
				return nil
			},
		}
		svc := NewOpsAggregationService(repo, nil, nil, rdb, newMinuteTestConfig())
		svc.nowFunc = func() time.Time { return fixedNowMinute }
		services[i] = svc
	}
	// Drain all services BEFORE closing rdb / miniredis (LIFO cleanup order).
	t.Cleanup(func() { _ = rdb.Close() })
	t.Cleanup(func() {
		for _, svc := range services {
			svc.Stop()
		}
	})

	// Round 1 & Round 2: all 4 staggered replicas tick concurrently; only 1 elected leader runs each round.
	for round := 1; round <= 2; round++ {
		var wg sync.WaitGroup
		for _, svc := range services {
			wg.Add(1)
			go func(s *OpsAggregationService) {
				defer wg.Done()
				s.aggregateMinute()
				s.aggregateHourly()
			}(svc)
		}
		wg.Wait()
	}

	mu.Lock()
	require.Equal(t, 2, totalMinute, "4 replicas x 2 ticks must execute minute aggregation exactly twice (1 leader per round)")
	require.Len(t, minuteByInst, 1, "minute sticky lease must stay pinned to a single leader across rounds")
	require.Equal(t, 2, totalHourly, "4 replicas x 2 ticks must execute hourly aggregation exactly twice (1 leader per round)")
	require.Len(t, hourlyByInst, 1, "hourly sticky lease must stay pinned to a single leader across rounds")
	var minuteLeaderID string
	for id := range minuteByInst {
		minuteLeaderID = id
	}
	mu.Unlock()

	// Verify lease TTL is refreshed across ticks (advance 70s < 2m TTL, leader renews, peers still blocked).
	mr.FastForward(70 * time.Second)
	for _, svc := range services {
		svc.aggregateMinute()
	}
	mu.Lock()
	require.Equal(t, 3, totalMinute)
	require.Len(t, minuteByInst, 1, "renewed lease must prevent peers from taking over")
	mu.Unlock()

	// Stop the active minute leader -> lease releases immediately -> a standby replica takes over.
	var stoppedLeader *OpsAggregationService
	for _, svc := range services {
		if svc.instanceID == minuteLeaderID {
			stoppedLeader = svc
			break
		}
	}
	require.NotNil(t, stoppedLeader)
	stoppedLeader.Stop()
	require.False(t, mr.Exists(opsAggMinuteLeaderLockKey), "Stop() must release minute sticky lease immediately")

	for _, svc := range services {
		if svc == stoppedLeader {
			continue
		}
		svc.aggregateMinute()
	}
	mu.Lock()
	require.Equal(t, 4, totalMinute)
	require.Len(t, minuteByInst, 2, "a standby replica must take over after leader Stop()")
	mu.Unlock()
}

func TestOpsAggregationService_HourlySkipsSealedHourAfterLateArrivalGrace(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	var (
		latest     time.Time
		now        time.Time
		calls      []minuteChunkCall
		heartbeats []*OpsUpsertJobHeartbeatInput
	)
	repo := &hourlyOpsRepoStub{
		opsRepoMock: &opsRepoMock{
			UpsertJobHeartbeatFn: func(_ context.Context, input *OpsUpsertJobHeartbeatInput) error {
				heartbeats = append(heartbeats, input)
				return nil
			},
		},
		getLatestHourlyFn: func(context.Context) (time.Time, bool, error) {
			return latest, !latest.IsZero(), nil
		},
		upsertHourlyFn: func(_ context.Context, start, end time.Time) error {
			calls = append(calls, minuteChunkCall{start: start, end: end})
			latest = end.Add(-time.Hour)
			return nil
		},
	}

	svc := NewOpsAggregationService(repo, nil, nil, rdb, newMinuteTestConfig())
	svc.nowFunc = func() time.Time { return now }
	t.Cleanup(svc.Stop)

	// Realistic 10m ticker phase starting at :06 (:06 -> :16 -> :26 -> :36 -> :46 -> :56 -> 13:06):
	// 12:06 UTC: end=12:00, latest=10:00 (< 11:00) -> must aggregate [11:00, 12:00).
	latest = time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	now = time.Date(2026, 12, 7, 12, 6, 0, 0, time.UTC)
	svc.aggregateHourly()
	require.Len(t, calls, 1)
	require.Equal(t, time.Date(2026, 12, 7, 11, 0, 0, 0, time.UTC), calls[0].start)
	require.Equal(t, time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC), calls[0].end)
	require.Len(t, heartbeats, 1)

	// 12:16 UTC (exact 10m ticker step): still within late-arrival grace (12:00 + 5m + 15m = 12:20)
	// so every :05..:09 phase is guaranteed 1 late-arrival reconciliation pass.
	now = time.Date(2026, 12, 7, 12, 16, 0, 0, time.UTC)
	svc.aggregateHourly()
	require.Len(t, calls, 2)
	require.Len(t, heartbeats, 2)

	// 12:26, 12:36, 12:46, 12:56 UTC (all >= 12:20): MUST SKIP UpsertHourlyMetrics
	// while still updating job heartbeat so Ops health (>15m check) stays green.
	for i, ts := range []time.Time{
		time.Date(2026, 12, 7, 12, 26, 0, 0, time.UTC),
		time.Date(2026, 12, 7, 12, 36, 0, 0, time.UTC),
		time.Date(2026, 12, 7, 12, 46, 0, 0, time.UTC),
		time.Date(2026, 12, 7, 12, 56, 0, 0, time.UTC),
	} {
		now = ts
		svc.aggregateHourly()
		require.Len(t, calls, 2, "sealed hour must be skipped at %s", ts.Format(time.RFC3339))
		require.Len(t, heartbeats, 3+i, "sealed-hour skip must still record heartbeat at %s", ts.Format(time.RFC3339))
		hb := heartbeats[len(heartbeats)-1]
		require.Equal(t, opsAggHourlyJobName, hb.JobName)
		require.NotNil(t, hb.LastSuccessAt)
		require.Nil(t, hb.LastError)
		require.NotNil(t, hb.LastResult)
		require.Contains(t, *hb.LastResult, "skipped=sealed_hour")
	}

	// 13:06 UTC: new hour sealed (end=13:00, latest=11:00 < 12:00) -> must aggregate [12:00, 13:00).
	now = time.Date(2026, 12, 7, 13, 6, 0, 0, time.UTC)
	svc.aggregateHourly()
	require.Len(t, calls, 3)
	require.Equal(t, time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC), calls[2].start)
	require.Equal(t, time.Date(2026, 12, 7, 13, 0, 0, 0, time.UTC), calls[2].end)
}

type gapAwareOpsRepoStub struct {
	*opsRepoMock
	findGapsFn func(ctx context.Context, start, end time.Time, maxRanges int) ([]OpsMinuteBucketRange, error)
}

func (r *gapAwareOpsRepoStub) FindMissingMinuteBucketRanges(
	ctx context.Context,
	start, end time.Time,
	maxRanges int,
) ([]OpsMinuteBucketRange, error) {
	if r.findGapsFn != nil {
		return r.findGapsFn(ctx, start, end, maxRanges)
	}
	return nil, nil
}

func TestOpsAggregationService_MinuteHealsInteriorGapsWithinBudget(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	fixedNow := time.Date(2026, 12, 6, 12, 0, 20, 0, time.UTC)
	latest := time.Date(2026, 12, 6, 11, 59, 0, 0, time.UTC)

	var (
		calls      []minuteChunkCall
		heartbeats []*OpsUpsertJobHeartbeatInput
		probeStart time.Time
		probeEnd   time.Time
	)
	// Two gaps: a recent 20m gap [11:20, 11:40) and a huge older 2h gap [08:00, 10:00).
	// Total missing = 140m, but per-tick budget is 60m -> must heal newest 20m + newest 40m of older gap.
	repo := &gapAwareOpsRepoStub{
		opsRepoMock: &opsRepoMock{
			GetLatestMinuteBucketStartFn: func(context.Context) (time.Time, bool, error) {
				return latest, true, nil
			},
			UpsertMinuteTrafficMetricsFn: func(_ context.Context, start, end time.Time) error {
				calls = append(calls, minuteChunkCall{start: start, end: end})
				return nil
			},
			UpsertJobHeartbeatFn: func(_ context.Context, input *OpsUpsertJobHeartbeatInput) error {
				heartbeats = append(heartbeats, input)
				return nil
			},
		},
		findGapsFn: func(_ context.Context, start, end time.Time, maxRanges int) ([]OpsMinuteBucketRange, error) {
			probeStart, probeEnd = start, end
			require.Equal(t, opsAggMinuteGapMaxRanges, maxRanges)
			return []OpsMinuteBucketRange{
				{Start: time.Date(2026, 12, 6, 11, 20, 0, 0, time.UTC), End: time.Date(2026, 12, 6, 11, 40, 0, 0, time.UTC)},
				{Start: time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC), End: time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)},
			}, nil
		},
	}

	svc := NewOpsAggregationService(repo, nil, nil, rdb, newMinuteTestConfig())
	svc.nowFunc = func() time.Time { return fixedNow }
	svc.aggregateMinute()

	require.Equal(t, time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC), probeStart)
	require.Equal(t, time.Date(2026, 12, 6, 11, 56, 0, 0, time.UTC), probeEnd)

	// Call 0: normal tail [11:56, 12:00).
	// Calls 1..2: gap 1 newest-first -> [11:25, 11:40) (15m), [11:20, 11:25) (5m).
	// Calls 3..5: gap 2 newest-first within remaining 40m budget -> [09:45, 10:00) (15m), [09:30, 09:45) (15m), [09:20, 09:30) (10m).
	require.Len(t, calls, 6)
	require.Equal(t, minuteChunkCall{
		start: time.Date(2026, 12, 6, 11, 56, 0, 0, time.UTC),
		end:   time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
	}, calls[0])
	require.Equal(t, minuteChunkCall{
		start: time.Date(2026, 12, 6, 11, 25, 0, 0, time.UTC),
		end:   time.Date(2026, 12, 6, 11, 40, 0, 0, time.UTC),
	}, calls[1])
	require.Equal(t, minuteChunkCall{
		start: time.Date(2026, 12, 6, 11, 20, 0, 0, time.UTC),
		end:   time.Date(2026, 12, 6, 11, 25, 0, 0, time.UTC),
	}, calls[2])
	require.Equal(t, minuteChunkCall{
		start: time.Date(2026, 12, 6, 9, 45, 0, 0, time.UTC),
		end:   time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC),
	}, calls[3])
	require.Equal(t, minuteChunkCall{
		start: time.Date(2026, 12, 6, 9, 30, 0, 0, time.UTC),
		end:   time.Date(2026, 12, 6, 9, 45, 0, 0, time.UTC),
	}, calls[4])
	require.Equal(t, minuteChunkCall{
		start: time.Date(2026, 12, 6, 9, 20, 0, 0, time.UTC),
		end:   time.Date(2026, 12, 6, 9, 30, 0, 0, time.UTC),
	}, calls[5])

	require.Len(t, heartbeats, 1)
	require.NotNil(t, heartbeats[0].LastResult)
	require.Contains(t, *heartbeats[0].LastResult, "gap_healed_m=60")
}
