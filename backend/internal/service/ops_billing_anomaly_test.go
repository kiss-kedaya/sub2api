//go:build unit

package service

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9" //nolint:depguard // Exercise opsAlertEvaluator Redis cadence & baseline keys against miniredis.
	"github.com/stretchr/testify/require"
)

// billingStubOpsRepo 只实现计费快照，其余方法由嵌入的接口提供（不会被调用）。
type billingStubOpsRepo struct {
	OpsRepository

	snapshot *BillingAnomalySnapshot
	err      error

	called   bool
	gotStart time.Time
	gotEnd   time.Time
}

func (s *billingStubOpsRepo) GetBillingAnomalySnapshot(
	_ context.Context, start, end time.Time,
) (*BillingAnomalySnapshot, error) {
	s.called = true
	s.gotStart = start
	s.gotEnd = end
	if s.err != nil {
		return nil, s.err
	}
	return s.snapshot, nil
}

// GetDashboardOverview 让非计费指标能走完自己的分支（那些分支会调用它）。
func (s *billingStubOpsRepo) GetDashboardOverview(
	context.Context, *OpsDashboardFilter,
) (*OpsDashboardOverview, error) {
	return &OpsDashboardOverview{}, nil
}

// GetLatencyPercentiles 让延迟分位数分支能跑（本文件的用例不会走到它）。
func (s *billingStubOpsRepo) GetLatencyPercentiles(
	context.Context, *OpsDashboardFilter, time.Time, time.Time,
) (*OpsLatencyPercentiles, error) {
	return &OpsLatencyPercentiles{}, nil
}

func TestComputeBillingAnomalyMetric_ZeroCostRequests(t *testing.T) {
	t.Parallel()

	repo := &billingStubOpsRepo{snapshot: &BillingAnomalySnapshot{
		MeteredRequests:  1000,
		ZeroCostRequests: 7,
	}}
	svc := &OpsAlertEvaluatorService{opsRepo: repo}

	now := time.Now().UTC()
	val, ok := svc.computeRuleMetric(context.Background(),
		&OpsAlertRule{MetricType: OpsMetricBillingZeroCostRequests},
		nil, now.Add(-5*time.Minute), now, "", nil)

	require.True(t, ok)
	require.InDelta(t, 7, val, 0.0001)
	require.True(t, repo.called)
}

func TestComputeBillingAnomalyMetric_ZeroCostRatio(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	ctx := context.Background()

	t.Run("25 of 1000 metered requests is 2.5%", func(t *testing.T) {
		t.Parallel()

		repo := &billingStubOpsRepo{snapshot: &BillingAnomalySnapshot{
			MeteredRequests:  1000,
			ZeroCostRequests: 25,
		}}
		svc := &OpsAlertEvaluatorService{opsRepo: repo}

		val, ok := svc.computeRuleMetric(ctx,
			&OpsAlertRule{MetricType: OpsMetricBillingZeroCostRatio},
			nil, now.Add(-5*time.Minute), now, "", nil)

		require.True(t, ok)
		require.InDelta(t, 2.5, val, 0.0001)
	})

	t.Run("no metered traffic leaves the ratio unavailable", func(t *testing.T) {
		t.Parallel()

		repo := &billingStubOpsRepo{snapshot: &BillingAnomalySnapshot{
			MeteredRequests:  0,
			ZeroCostRequests: 0,
		}}
		svc := &OpsAlertEvaluatorService{opsRepo: repo}

		_, ok := svc.computeRuleMetric(ctx,
			&OpsAlertRule{MetricType: OpsMetricBillingZeroCostRatio},
			nil, now.Add(-5*time.Minute), now, "", nil)

		require.False(t, ok, "a ratio without a denominator must not fire an alert")
	})
}

func TestComputeBillingAnomalyMetric_CostSpikeRatio(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	ctx := context.Background()

	t.Run("doubling the spend reports 200", func(t *testing.T) {
		t.Parallel()

		repo := &billingStubOpsRepo{snapshot: &BillingAnomalySnapshot{
			WindowCostUSD:         40,
			PreviousWindowCostUSD: 20,
		}}
		svc := &OpsAlertEvaluatorService{opsRepo: repo}

		val, ok := svc.computeRuleMetric(ctx,
			&OpsAlertRule{MetricType: OpsMetricBillingCostSpikeRatio},
			nil, now.Add(-5*time.Minute), now, "", nil)

		require.True(t, ok)
		require.InDelta(t, 200, val, 0.0001)
	})

	t.Run("no previous baseline must not fire", func(t *testing.T) {
		t.Parallel()

		repo := &billingStubOpsRepo{snapshot: &BillingAnomalySnapshot{
			WindowCostUSD:         40,
			PreviousWindowCostUSD: 0,
		}}
		svc := &OpsAlertEvaluatorService{opsRepo: repo}

		_, ok := svc.computeRuleMetric(ctx,
			&OpsAlertRule{MetricType: OpsMetricBillingCostSpikeRatio},
			nil, now.Add(-5*time.Minute), now, "", nil)

		require.False(t, ok, "an empty previous window must not look like a cost spike")
	})
}

func TestComputeBillingAnomalyMetric_NegativeBalanceAndStuckHolds(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	ctx := context.Background()

	repo := &billingStubOpsRepo{snapshot: &BillingAnomalySnapshot{
		NegativeBalanceUsers: 3,
		StuckHolds:           11,
	}}
	svc := &OpsAlertEvaluatorService{opsRepo: repo}

	neg, ok := svc.computeRuleMetric(ctx,
		&OpsAlertRule{MetricType: OpsMetricBillingNegativeBalanceUsers},
		nil, now.Add(-5*time.Minute), now, "", nil)
	require.True(t, ok)
	require.InDelta(t, 3, neg, 0.0001)

	stuck, ok := svc.computeRuleMetric(ctx,
		&OpsAlertRule{MetricType: OpsMetricBillingStuckHolds},
		nil, now.Add(-5*time.Minute), now, "", nil)
	require.True(t, ok)
	require.InDelta(t, 11, stuck, 0.0001)
}

// 评估器按规则串行执行，因此计费指标必须将查询窗口限制在 opsBillingMetricMaxWindow。
func TestComputeBillingAnomalyMetric_ClampsOversizedWindow(t *testing.T) {
	t.Parallel()

	repo := &billingStubOpsRepo{snapshot: &BillingAnomalySnapshot{MeteredRequests: 1}}
	svc := &OpsAlertEvaluatorService{opsRepo: repo}

	now := time.Now().UTC()
	_, ok := svc.computeRuleMetric(context.Background(),
		&OpsAlertRule{MetricType: OpsMetricBillingZeroCostRequests},
		nil, now.Add(-48*time.Hour), now, "", nil)

	require.True(t, ok)
	require.True(t, repo.called)
	require.InDelta(t, opsBillingMetricMaxWindow.Seconds(),
		repo.gotEnd.Sub(repo.gotStart).Seconds(), 1,
		"an oversized window must be clamped before it reaches the database")
}

func TestComputeBillingAnomalyMetric_RepoErrorIsNotAnAlert(t *testing.T) {
	t.Parallel()

	repo := &billingStubOpsRepo{err: errors.New("db down")}
	svc := &OpsAlertEvaluatorService{opsRepo: repo}

	now := time.Now().UTC()
	_, ok := svc.computeRuleMetric(context.Background(),
		&OpsAlertRule{MetricType: OpsMetricBillingZeroCostRequests},
		nil, now.Add(-5*time.Minute), now, "", nil)

	require.False(t, ok, "a query failure must not be reported as a billing anomaly")
}

// 绝对值指标在生产上长期非零（未定价模型持续产生零扣费请求），所以告警改用增量。
func TestComputeBillingAnomalyMetric_ZeroCostDelta(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	ctx := context.Background()

	t.Run("steady state reports about zero", func(t *testing.T) {
		t.Parallel()
		// 本窗 52 笔、上窗 50 笔 —— 稳态，不该告警。
		repo := &billingStubOpsRepo{snapshot: &BillingAnomalySnapshot{
			MeteredRequests: 9000, ZeroCostRequests: 52, PreviousWindowZeroCostRequests: 50,
		}}
		svc := &OpsAlertEvaluatorService{opsRepo: repo}

		val, ok := svc.computeRuleMetric(ctx,
			&OpsAlertRule{MetricType: OpsMetricBillingZeroCostRequestsDelta},
			nil, now.Add(-5*time.Minute), now, "", nil)

		require.True(t, ok)
		require.InDelta(t, 2, val, 0.0001)
		require.False(t, compareMetric(val, ">", 300), "steady state must not breach")
	})

	t.Run("a real surge is reported", func(t *testing.T) {
		t.Parallel()
		repo := &billingStubOpsRepo{snapshot: &BillingAnomalySnapshot{
			MeteredRequests: 9000, ZeroCostRequests: 5000, PreviousWindowZeroCostRequests: 50,
		}}
		svc := &OpsAlertEvaluatorService{opsRepo: repo}

		val, ok := svc.computeRuleMetric(ctx,
			&OpsAlertRule{MetricType: OpsMetricBillingZeroCostRequestsDelta},
			nil, now.Add(-5*time.Minute), now, "", nil)

		require.True(t, ok)
		require.InDelta(t, 4950, val, 0.0001)
		require.True(t, compareMetric(val, ">", 300))
	})
}

// 负余额是存量指标，基线在 Redis 上。Redis 不可用时必须报「不可用」而不是
// 拿 0 当增量——否则基数 1000+ 会每次 Redis 抖动都误报一次。
func TestComputeBillingAnomalyMetric_NegativeBalanceDeltaFailsSafe(t *testing.T) {
	t.Parallel()

	repo := &billingStubOpsRepo{snapshot: &BillingAnomalySnapshot{NegativeBalanceUsers: 1101}}
	svc := &OpsAlertEvaluatorService{opsRepo: repo} // 没有 redisClient

	now := time.Now().UTC()
	_, ok := svc.computeRuleMetric(context.Background(),
		&OpsAlertRule{MetricType: OpsMetricBillingNegativeBalanceUsersDelta},
		nil, now.Add(-5*time.Minute), now, "", nil)

	require.False(t, ok, "without a baseline the delta is unavailable, never zero")
}

func TestComputeBillingAnomalyMetric_NonBillingMetricNotIntercepted(t *testing.T) {
	t.Parallel()

	repo := &billingStubOpsRepo{snapshot: &BillingAnomalySnapshot{}}
	svc := &OpsAlertEvaluatorService{
		opsRepo:    repo,
		opsService: &OpsService{},
	}

	now := time.Now().UTC()
	// success_rate 走 dashboard overview 分支；仓储不应被调用。
	_, _ = svc.computeRuleMetric(context.Background(),
		&OpsAlertRule{MetricType: "success_rate"},
		nil, now.Add(-5*time.Minute), now, "", nil)

	require.False(t, repo.called, "non-billing metrics must not hit the billing repo")
}

type billingEvalStubOpsRepo struct {
	*opsRepoMock
	rules           []*OpsAlertRule
	snapshotCalls   atomic.Int32
	negBalanceCalls atomic.Int32
	stuckHoldsCalls atomic.Int32
	listRulesCalls  atomic.Int32
	listRulesErr    error
	createdEvents   atomic.Int32
	negBalanceVal   int64
	stuckHoldsVal   int64
}

func (r *billingEvalStubOpsRepo) CreateAlertEvent(_ context.Context, event *OpsAlertEvent) (*OpsAlertEvent, error) {
	r.createdEvents.Add(1)
	return event, nil
}

func (r *billingEvalStubOpsRepo) ListAlertRules(context.Context) ([]*OpsAlertRule, error) {
	r.listRulesCalls.Add(1)
	if r.listRulesErr != nil {
		return nil, r.listRulesErr
	}
	return r.rules, nil
}

func (r *billingEvalStubOpsRepo) GetBillingAnomalySnapshot(
	_ context.Context, start, end time.Time,
) (*BillingAnomalySnapshot, error) {
	r.snapshotCalls.Add(1)
	return &BillingAnomalySnapshot{
		WindowStart:                    start,
		WindowEnd:                      end,
		MeteredRequests:                1000,
		ZeroCostRequests:               10,
		PreviousWindowZeroCostRequests: 9,
		WindowCostUSD:                  50,
		PreviousWindowCostUSD:          45,
		NegativeBalanceUsers:           r.negBalanceVal,
		StuckHolds:                     r.stuckHoldsVal,
	}, nil
}

type billingStockEvalStubOpsRepo struct {
	*billingEvalStubOpsRepo
}

func (r *billingStockEvalStubOpsRepo) GetBillingNegativeBalanceUsers(context.Context) (int64, error) {
	r.negBalanceCalls.Add(1)
	return r.negBalanceVal, nil
}

func (r *billingStockEvalStubOpsRepo) GetBillingStuckHolds(context.Context) (int64, error) {
	r.stuckHoldsCalls.Add(1)
	return r.stuckHoldsVal, nil
}

var _ OpsBillingStockReader = (*billingStockEvalStubOpsRepo)(nil)

func TestOpsAlertEvaluator_MemoizesBillingSnapshotsAndUsesStockReaders(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	require.NoError(t, rdb.Set(context.Background(), negativeBalanceBaselineKey, "2", time.Hour).Err())

	base := &billingEvalStubOpsRepo{
		opsRepoMock:   &opsRepoMock{},
		negBalanceVal: 5,
		stuckHoldsVal: 2,
		rules: []*OpsAlertRule{
			// Two 5m usage-window rules sharing one window -> 1 GetBillingAnomalySnapshot call.
			{ID: 9, Name: "zero_cost_delta", Enabled: true, MetricType: OpsMetricBillingZeroCostRequestsDelta, Operator: ">", Threshold: 300, WindowMinutes: 5},
			{ID: 10, Name: "zero_cost_ratio", Enabled: true, MetricType: OpsMetricBillingZeroCostRatio, Operator: ">", Threshold: 50, WindowMinutes: 5},
			// Two stock negative-balance rules -> 1 GetBillingNegativeBalanceUsers call, 0 usage_logs scans.
			{ID: 11, Name: "neg_bal_delta", Enabled: true, MetricType: OpsMetricBillingNegativeBalanceUsersDelta, Operator: ">", Threshold: 100, WindowMinutes: 5},
			{ID: 110, Name: "neg_bal_abs", Enabled: true, MetricType: OpsMetricBillingNegativeBalanceUsers, Operator: ">", Threshold: 100, WindowMinutes: 5},
			// One 60m usage-window rule -> 2nd GetBillingAnomalySnapshot call.
			{ID: 12, Name: "cost_spike", Enabled: true, MetricType: OpsMetricBillingCostSpikeRatio, Operator: ">", Threshold: 500, WindowMinutes: 60},
			// Two stock stuck-holds rules -> 1 GetBillingStuckHolds call, 0 usage_logs scans.
			{ID: 13, Name: "stuck_holds_1", Enabled: true, MetricType: OpsMetricBillingStuckHolds, Operator: ">", Threshold: 50, WindowMinutes: 60},
			{ID: 130, Name: "stuck_holds_2", Enabled: true, MetricType: OpsMetricBillingStuckHolds, Operator: ">", Threshold: 50, WindowMinutes: 15},
		},
	}
	repo := &billingStockEvalStubOpsRepo{billingEvalStubOpsRepo: base}

	svc := NewOpsAlertEvaluatorService(nil, repo, nil, rdb, nil, nil)
	svc.evaluateOnce(60 * time.Second)

	require.Equal(t, int32(2), base.snapshotCalls.Load(), "expected 1 call for 5m window + 1 call for 60m window")
	require.Equal(t, int32(1), base.negBalanceCalls.Load(), "negative balance stock count must be queried once per pass")
	require.Equal(t, int32(1), base.stuckHoldsCalls.Load(), "stuck holds stock count must be queried once per pass")
}

func TestOpsAlertEvaluator_StockOnlyRulesNeverScanUsageLogs(t *testing.T) {
	t.Parallel()

	base := &billingEvalStubOpsRepo{
		opsRepoMock:   &opsRepoMock{},
		negBalanceVal: 3,
		stuckHoldsVal: 1,
		rules: []*OpsAlertRule{
			{ID: 11, Name: "neg_bal", Enabled: true, MetricType: OpsMetricBillingNegativeBalanceUsers, Operator: ">", Threshold: 100, WindowMinutes: 5},
			{ID: 13, Name: "stuck_holds", Enabled: true, MetricType: OpsMetricBillingStuckHolds, Operator: ">", Threshold: 100, WindowMinutes: 60},
		},
	}
	repo := &billingStockEvalStubOpsRepo{billingEvalStubOpsRepo: base}

	svc := NewOpsAlertEvaluatorService(nil, repo, nil, nil, nil, nil)
	svc.evaluateOnce(60 * time.Second)

	require.Zero(t, base.snapshotCalls.Load(), "stock-only billing rules must not call GetBillingAnomalySnapshot")
	require.Equal(t, int32(1), base.negBalanceCalls.Load())
	require.Equal(t, int32(1), base.stuckHoldsCalls.Load())
}

func TestOpsAlertEvaluator_FallbackWithoutStockReaderStillMemoizesSnapshots(t *testing.T) {
	t.Parallel()

	// billingEvalStubOpsRepo does NOT implement OpsBillingStockReader.
	repo := &billingEvalStubOpsRepo{
		opsRepoMock:   &opsRepoMock{},
		negBalanceVal: 3,
		stuckHoldsVal: 1,
		rules: []*OpsAlertRule{
			{ID: 9, Name: "zero_cost_delta", Enabled: true, MetricType: OpsMetricBillingZeroCostRequestsDelta, Operator: ">", Threshold: 300, WindowMinutes: 5},
			{ID: 10, Name: "zero_cost_ratio", Enabled: true, MetricType: OpsMetricBillingZeroCostRatio, Operator: ">", Threshold: 50, WindowMinutes: 5},
			{ID: 11, Name: "neg_bal", Enabled: true, MetricType: OpsMetricBillingNegativeBalanceUsers, Operator: ">", Threshold: 100, WindowMinutes: 5},
		},
	}

	svc := NewOpsAlertEvaluatorService(nil, repo, nil, nil, nil, nil)
	svc.evaluateOnce(60 * time.Second)

	require.Equal(t, int32(1), repo.snapshotCalls.Load(), "all three 5m rules must reuse one snapshot on fallback")
}

func TestOpsAlertEvaluator_StickyLeaderLeasePreservesSustainedBreachesAndFailsOver(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	repo := &billingEvalStubOpsRepo{
		opsRepoMock: &opsRepoMock{},
		rules: []*OpsAlertRule{
			// Threshold 0 with delta = 1 (10 - 9) breaches every tick; SustainedMinutes=3 needs 3 consecutive breaches.
			{ID: 9, Name: "zero_cost_delta", Enabled: true, MetricType: OpsMetricBillingZeroCostRequestsDelta, Operator: ">", Threshold: 0, WindowMinutes: 5, SustainedMinutes: 3},
		},
	}

	replica1 := NewOpsAlertEvaluatorService(nil, repo, nil, rdb, nil, nil)
	replica2 := NewOpsAlertEvaluatorService(nil, repo, nil, rdb, nil, nil)

	// 3 consecutive intervals: replica1 holds & renews the sticky lease so its sustained counter reaches 3/3,
	// while staggered replica2 skips every tick without stealing or resetting consecutive breaches.
	for i := 0; i < 3; i++ {
		replica1.evaluateOnce(60 * time.Second)
		replica2.evaluateOnce(60 * time.Second)
		mr.FastForward(60 * time.Second)
	}
	require.Equal(t, int32(3), repo.listRulesCalls.Load(), "only sticky leader should evaluate each cycle")
	require.Equal(t, int32(1), repo.createdEvents.Load(), "sustained breach must fire across consecutive leader ticks")
	require.True(t, mr.Exists(opsAlertEvaluatorLeaderLockKey), "sticky lease must stay active between ticks")

	// Graceful Stop() releases the sticky lease so replica2 takes over immediately.
	replica1.Stop()
	require.False(t, mr.Exists(opsAlertEvaluatorLeaderLockKey), "Stop must release sticky leader lease")
	replica2.evaluateOnce(60 * time.Second)
	require.Equal(t, int32(4), repo.listRulesCalls.Load(), "peer must take over immediately after leader Stop()")

	// Crash failover: without Stop(), once the 3*interval (180s) lease TTL expires, replica1 can re-acquire.
	mr.FastForward(181 * time.Second)
	replica1.evaluateOnce(60 * time.Second)
	require.Equal(t, int32(5), repo.listRulesCalls.Load(), "peer must fail over once lease TTL expires")

	// DB error on leader must release the sticky lease immediately so a healthy peer can take over.
	failingRepo := &billingEvalStubOpsRepo{
		opsRepoMock:  &opsRepoMock{},
		listRulesErr: errors.New("db unavailable"),
	}
	sickLeader := NewOpsAlertEvaluatorService(nil, failingRepo, nil, rdb, nil, nil)
	replica1.Stop()
	sickLeader.evaluateOnce(60 * time.Second)
	require.False(t, mr.Exists(opsAlertEvaluatorLeaderLockKey), "ListAlertRules failure must release sticky lease")
	replica2.evaluateOnce(60 * time.Second)
	require.Equal(t, int32(6), repo.listRulesCalls.Load(), "healthy peer must evaluate immediately after sick leader releases lease")
}
