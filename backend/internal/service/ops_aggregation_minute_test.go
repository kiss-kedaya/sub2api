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
	require.False(t, mr.Exists(opsAggMinuteLeaderLockKey), "leader lock must be released after completion")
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
