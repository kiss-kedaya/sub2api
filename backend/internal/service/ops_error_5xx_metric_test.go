//go:build unit

package service

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func newFiveXXBuckets(upstream, gateway int64, count int) []*OpsError5xxBucket {
	buckets := make([]*OpsError5xxBucket, count)
	for i := range buckets {
		buckets[i] = &OpsError5xxBucket{Upstream5xx: upstream, Gateway5xx: gateway}
	}
	return buckets
}

// 拆分核心断言：上游透传的 5xx 绝不能计入 gateway_5xx。
func TestOpsError5xxMetricValue_GatewayExcludesUpstream(t *testing.T) {
	t.Parallel()

	// 线上场景：5 分钟 9506 条 5xx，其中 9480 条是上游透传。
	buckets := newFiveXXBuckets(9480, 26, 1)

	gatewayValue, ok := opsError5xxMetricValue(OpsMetricGateway5xx, buckets)
	require.True(t, ok)
	require.Equal(t, 26.0, gatewayValue, "gateway_5xx 只统计网关自产，不能被上游透传 9480 条带偏")

	upstreamValue, ok := opsError5xxMetricValue(OpsMetricUpstream5xx, buckets)
	require.True(t, ok)
	require.Equal(t, 9480.0, upstreamValue)

	// 极端：全部是上游透传时，网关指标必须是 0。
	allUpstream := newFiveXXBuckets(9506, 0, 1)
	gatewayValue, ok = opsError5xxMetricValue(OpsMetricGateway5xx, allUpstream)
	require.True(t, ok)
	require.Equal(t, 0.0, gatewayValue)
}

func TestOpsError5xxMetricValue_CountsSumWindowBuckets(t *testing.T) {
	t.Parallel()

	buckets := []*OpsError5xxBucket{
		{Upstream5xx: 10, Gateway5xx: 1},
		nil,
		{Upstream5xx: 5, Gateway5xx: 2},
	}

	gatewayValue, ok := opsError5xxMetricValue(OpsMetricGateway5xx, buckets)
	require.True(t, ok)
	require.Equal(t, 3.0, gatewayValue)

	upstreamValue, ok := opsError5xxMetricValue(OpsMetricUpstream5xx, buckets)
	require.True(t, ok)
	require.Equal(t, 15.0, upstreamValue)
}

func TestOpsError5xxMetricValue_SpikeRatio(t *testing.T) {
	t.Parallel()

	makeSeries := func(current int64, baseline ...int64) []*OpsError5xxBucket {
		buckets := make([]*OpsError5xxBucket, 0, len(baseline)+1)
		for _, value := range baseline {
			buckets = append(buckets, &OpsError5xxBucket{Upstream5xx: value})
		}
		buckets = append(buckets, &OpsError5xxBucket{Upstream5xx: current})
		return buckets
	}

	t.Run("明显突增", func(t *testing.T) {
		t.Parallel()
		value, ok := opsError5xxMetricValue(OpsMetricUpstream5xxSpike,
			makeSeries(40, 10, 10, 10, 10, 10, 10))
		require.True(t, ok)
		require.InDelta(t, 4.0, value, 0.0001)
	})

	t.Run("基线为 0 时按 1 条平滑，故障仍可观察", func(t *testing.T) {
		t.Parallel()
		value, ok := opsError5xxMetricValue(OpsMetricUpstream5xxSpike,
			makeSeries(100, 0, 0, 0, 0, 0, 0))
		require.True(t, ok)
		require.InDelta(t, 100.0, value, 0.0001)
	})

	t.Run("平稳不突增", func(t *testing.T) {
		t.Parallel()
		value, ok := opsError5xxMetricValue(OpsMetricUpstream5xxSpike,
			makeSeries(12, 10, 12, 9, 11, 10, 10))
		require.True(t, ok)
		require.InDelta(t, 1.2, value, 0.0001)
	})

	t.Run("只有当前桶时不可用", func(t *testing.T) {
		t.Parallel()
		_, ok := opsError5xxMetricValue(OpsMetricUpstream5xxSpike,
			makeSeries(40))
		require.False(t, ok)
	})
}

func TestMedianInt64(t *testing.T) {
	t.Parallel()

	require.Equal(t, 0.0, medianInt64(nil))
	require.Equal(t, 7.0, medianInt64([]int64{9, 7, 1}))
	require.Equal(t, 5.0, medianInt64([]int64{1, 9, 5, 5}))
	require.Equal(t, 2.5, medianInt64([]int64{1, 2, 3, 4}))
}

func TestComputeUpstream5xxSpikeRatio(t *testing.T) {
	t.Parallel()

	value, ok := computeUpstream5xxSpikeRatio(30, []int64{10, 10, 10, 10, 10, 10})
	require.True(t, ok)
	require.InDelta(t, 3.0, value, 0.0001)

	_, ok = computeUpstream5xxSpikeRatio(30, nil)
	require.False(t, ok)
}

// 评估器接入：metric_type 正确转发到分源聚合，且口径提示落进详情缓存。
func TestComputeRuleMetric_Error5xxSourceSplit(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, time.November, 23, 10, 0, 0, 0, time.UTC)
	end := start.Add(5 * time.Minute)

	var gotStart, gotEnd time.Time
	var gotBucketSeconds int
	repo := &opsRepoMock{
		CountErrorLogs5xxBySourceFn: func(_ context.Context, s, e time.Time, bucketSeconds int, platform string, groupID *int64) ([]*OpsError5xxBucket, error) {
			gotStart, gotEnd, gotBucketSeconds = s, e, bucketSeconds
			require.Equal(t, "openai", platform)
			require.Nil(t, groupID)
			return newFiveXXBuckets(9480, 26, 1), nil
		},
	}
	svc := &OpsAlertEvaluatorService{opsRepo: repo}

	gatewayValue, ok := svc.computeRuleMetric(context.Background(),
		&OpsAlertRule{ID: 7, MetricType: OpsMetricGateway5xx}, nil, start, end, "openai", nil)
	require.True(t, ok)
	require.Equal(t, 26.0, gatewayValue)
	require.Equal(t, start, gotStart, "计数指标整窗作为一个桶，起点就是规则窗口起点")
	require.Equal(t, end, gotEnd)
	require.Equal(t, 300, gotBucketSeconds)

	detail := svc.takeMetricDetail(7)
	require.Contains(t, detail, "【网关自身 5xx】")
	require.Contains(t, detail, "上游透传 9480 条")
	require.Contains(t, detail, "error_source=upstream_http")

	upstreamValue, ok := svc.computeRuleMetric(context.Background(),
		&OpsAlertRule{ID: 8, MetricType: OpsMetricUpstream5xx}, nil, start, end, "openai", nil)
	require.True(t, ok)
	require.Equal(t, 9480.0, upstreamValue)
	upstreamDetail := svc.takeMetricDetail(8)
	require.Contains(t, upstreamDetail, "【上游 503 透传】")
	require.Contains(t, upstreamDetail, "网关自产 26 条")
}

func TestComputeRuleMetric_Error5xxSpikeUsesSevenBuckets(t *testing.T) {
	t.Parallel()

	end := time.Date(2026, time.November, 23, 10, 0, 0, 0, time.UTC)
	start := end.Add(-5 * time.Minute)

	var gotStart, gotEnd time.Time
	var gotBucketSeconds int
	repo := &opsRepoMock{
		CountErrorLogs5xxBySourceFn: func(_ context.Context, s, e time.Time, bucketSeconds int, platform string, groupID *int64) ([]*OpsError5xxBucket, error) {
			gotStart, gotEnd, gotBucketSeconds = s, e, bucketSeconds
			return newFiveXXBuckets(10, 0, 7), nil
		},
	}
	svc := &OpsAlertEvaluatorService{opsRepo: repo}

	value, ok := svc.computeRuleMetric(context.Background(),
		&OpsAlertRule{ID: 9, MetricType: OpsMetricUpstream5xxSpike}, nil, start, end, "", nil)
	require.True(t, ok)
	require.Equal(t, 1.0, value, "平稳基线时突增倍数为 1")
	require.Equal(t, opsError5xxSpikeBucketSeconds, gotBucketSeconds)
	require.Equal(t, end.Add(-7*5*time.Minute), gotStart, "1 个当前桶 + 6 个基线桶")
	require.Equal(t, end, gotEnd)

	detail := svc.takeMetricDetail(9)
	require.Contains(t, detail, "【上游 503 透传突增】")
}

func TestComputeRuleMetric_Error5xxClampsLargeWindow(t *testing.T) {
	t.Parallel()

	end := time.Date(2026, time.November, 23, 10, 0, 0, 0, time.UTC)
	start := end.Add(-12 * time.Hour)

	var gotWindow time.Duration
	repo := &opsRepoMock{
		CountErrorLogs5xxBySourceFn: func(_ context.Context, s, e time.Time, bucketSeconds int, platform string, groupID *int64) ([]*OpsError5xxBucket, error) {
			gotWindow = e.Sub(s)
			return newFiveXXBuckets(1, 0, 1), nil
		},
	}
	svc := &OpsAlertEvaluatorService{opsRepo: repo}

	_, ok := svc.computeRuleMetric(context.Background(),
		&OpsAlertRule{ID: 10, MetricType: OpsMetricGateway5xx}, nil, start, end, "", nil)
	require.True(t, ok)
	require.Equal(t, opsError5xxMaxWindow, gotWindow)
}

func TestComputeRuleMetric_Error5xxRepoErrorIsUnavailable(t *testing.T) {
	t.Parallel()

	repo := &opsRepoMock{
		CountErrorLogs5xxBySourceFn: func(context.Context, time.Time, time.Time, int, string, *int64) ([]*OpsError5xxBucket, error) {
			return nil, errors.New("db down")
		},
	}
	svc := &OpsAlertEvaluatorService{opsRepo: repo}

	_, ok := svc.computeRuleMetric(context.Background(),
		&OpsAlertRule{ID: 11, MetricType: OpsMetricGateway5xx},
		nil, time.Now().Add(-5*time.Minute), time.Now(), "", nil)
	require.False(t, ok)
	require.Empty(t, svc.takeMetricDetail(11))
}

// 触发矩阵：上游透传大流量不能触发网关告警；网关自产超阈值才触发。
func TestOps5xxAlertTriggerMatrix(t *testing.T) {
	t.Parallel()

	type testCase struct {
		name       string
		metricType string
		operator   string
		threshold  float64
		upstream   int64
		gateway    int64
		baseline   int64
		wantValue  float64
		wantFire   bool
	}

	cases := []testCase{
		{
			name:       "线上误报场景：9506 条 5xx 里 9480 条上游透传，网关规则不该触发",
			metricType: OpsMetricGateway5xx,
			operator:   ">",
			threshold:  500,
			upstream:   9480,
			gateway:    26,
			wantValue:  26,
			wantFire:   false,
		},
		{
			name:       "网关自产 500 条整不触发（严格大于）",
			metricType: OpsMetricGateway5xx,
			operator:   ">",
			threshold:  500,
			upstream:   0,
			gateway:    500,
			wantValue:  500,
			wantFire:   false,
		},
		{
			name:       "网关自产 501 条触发",
			metricType: OpsMetricGateway5xx,
			operator:   ">",
			threshold:  500,
			upstream:   0,
			gateway:    501,
			wantValue:  501,
			wantFire:   true,
		},
		{
			name:       "上游透传 30000 条整不触发硬顶",
			metricType: OpsMetricUpstream5xx,
			operator:   ">",
			threshold:  30000,
			upstream:   30000,
			wantValue:  30000,
			wantFire:   false,
		},
		{
			name:       "上游透传 30001 条触发硬顶观察",
			metricType: OpsMetricUpstream5xx,
			operator:   ">",
			threshold:  30000,
			upstream:   30001,
			wantValue:  30001,
			wantFire:   true,
		},
		{
			name:       "上游透传 3 倍整不触发突增观察（严格大于）",
			metricType: OpsMetricUpstream5xxSpike,
			operator:   ">",
			threshold:  3,
			upstream:   30,
			baseline:   10,
			wantValue:  3,
			wantFire:   false,
		},
		{
			name:       "上游透传超过 3 倍触发突增观察",
			metricType: OpsMetricUpstream5xxSpike,
			operator:   ">",
			threshold:  3,
			upstream:   31,
			baseline:   10,
			wantValue:  3.1,
			wantFire:   true,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var buckets []*OpsError5xxBucket
			switch tc.metricType {
			case OpsMetricUpstream5xxSpike:
				baseline := make([]int64, opsError5xxSpikeBaselineBucket)
				for i := range baseline {
					baseline[i] = tc.baseline
				}
				buckets = make([]*OpsError5xxBucket, 0, len(baseline)+1)
				for _, value := range baseline {
					buckets = append(buckets, &OpsError5xxBucket{Upstream5xx: value})
				}
				buckets = append(buckets, &OpsError5xxBucket{Upstream5xx: tc.upstream})
			default:
				buckets = []*OpsError5xxBucket{{Upstream5xx: tc.upstream, Gateway5xx: tc.gateway}}
			}

			value, ok := opsError5xxMetricValue(tc.metricType, buckets)
			require.True(t, ok)
			require.InDelta(t, tc.wantValue, value, 0.0001)

			rule := &OpsAlertRule{MetricType: tc.metricType, Operator: tc.operator, Threshold: tc.threshold}
			require.Equal(t, tc.wantFire, compareMetric(value, rule.Operator, rule.Threshold))
		})
	}
}

func TestBuildOpsAlertDescriptionWithDetail(t *testing.T) {
	t.Parallel()

	rule := &OpsAlertRule{
		Name:       "网关自身 5xx 激增",
		MetricType: OpsMetricGateway5xx,
		Operator:   ">",
		Threshold:  500,
	}

	description := buildOpsAlertDescriptionWithDetail(rule, 501, 5, "", nil,
		"【网关自身 5xx】窗口内 5xx 共 9506 条，上游透传 9480 条不计入。")
	require.True(t, strings.HasPrefix(description, "【网关自身 5xx】"),
		"口径归属必须排在数值前面，值班先看到是网关故障还是上游透传")
	require.Contains(t, description, "gateway_5xx > 500.00")
	require.Contains(t, description, "current 501.00")

	// 没有详情时保持原描述格式不变。
	plain := buildOpsAlertDescriptionWithDetail(rule, 501, 5, "openai", nil, "")
	require.NotContains(t, plain, "【")
	require.Contains(t, plain, "platform=openai")
}

func TestOpsError5xxMetricDetail_SourceDistribution(t *testing.T) {
	t.Parallel()

	buckets := []*OpsError5xxBucket{{Upstream5xx: 9, Gateway5xx: 1}}

	gatewayDetail := opsError5xxMetricDetail(OpsMetricGateway5xx, buckets)
	require.Contains(t, gatewayDetail, "5xx 共 10 条")
	require.Contains(t, gatewayDetail, "上游透传 9 条")
	require.Contains(t, gatewayDetail, "网关自产 1 条")
	require.Contains(t, gatewayDetail, "占比 10.0%")

	upstreamDetail := opsError5xxMetricDetail(OpsMetricUpstream5xx, buckets)
	require.Contains(t, upstreamDetail, "【上游 503 透传】")
	require.Contains(t, upstreamDetail, "占比 90.0%")
	require.Contains(t, upstreamDetail, "网关自产 1 条不计入本指标")
}

type opsEvalReplayRepo struct {
	*opsRepoMock
	rules          []*OpsAlertRule
	systemMetrics  *OpsSystemMetricsSnapshot
	createdEvents  []*OpsAlertEvent
	activeEvents   map[int64]*OpsAlertEvent
	resolvedEvents []int64

	overviewCalls   atomic.Int64
	latencyCalls    atomic.Int64
	latencyRawCalls atomic.Int64
	error5xxCalls   atomic.Int64
	billingCalls    atomic.Int64

	overviewFn func(ctx context.Context, filter *OpsDashboardFilter) (*OpsDashboardOverview, error)
	latencyFn  func(ctx context.Context, filter *OpsDashboardFilter, start, end time.Time) (*OpsLatencyPercentiles, error)
	error5xxFn func(ctx context.Context, start, end time.Time, bucketSeconds int, platform string, groupID *int64) ([]*OpsError5xxBucket, error)
	billingFn  func(ctx context.Context, start, end time.Time) (*BillingAnomalySnapshot, error)
}

func (r *opsEvalReplayRepo) ListAlertRules(context.Context) ([]*OpsAlertRule, error) {
	return r.rules, nil
}

func (r *opsEvalReplayRepo) GetLatestSystemMetrics(context.Context, int) (*OpsSystemMetricsSnapshot, error) {
	return r.systemMetrics, nil
}

func (r *opsEvalReplayRepo) GetActiveAlertEvent(_ context.Context, ruleID int64) (*OpsAlertEvent, error) {
	if r.activeEvents != nil {
		if ev, ok := r.activeEvents[ruleID]; ok && ev != nil {
			cp := *ev
			return &cp, nil
		}
	}
	return nil, nil
}

func (r *opsEvalReplayRepo) GetLatestAlertEvent(context.Context, int64) (*OpsAlertEvent, error) {
	return nil, nil
}

func (r *opsEvalReplayRepo) CreateAlertEvent(_ context.Context, event *OpsAlertEvent) (*OpsAlertEvent, error) {
	cp := *event
	cp.ID = int64(len(r.createdEvents) + 1)
	r.createdEvents = append(r.createdEvents, &cp)
	if r.activeEvents == nil {
		r.activeEvents = make(map[int64]*OpsAlertEvent)
	}
	r.activeEvents[cp.RuleID] = &cp
	return &cp, nil
}

func (r *opsEvalReplayRepo) UpdateAlertEventStatus(_ context.Context, eventID int64, status string, _ *time.Time) error {
	if status == OpsAlertStatusResolved {
		r.resolvedEvents = append(r.resolvedEvents, eventID)
		for ruleID, ev := range r.activeEvents {
			if ev != nil && ev.ID == eventID {
				delete(r.activeEvents, ruleID)
			}
		}
	}
	return nil
}

func (r *opsEvalReplayRepo) GetDashboardOverview(ctx context.Context, filter *OpsDashboardFilter) (*OpsDashboardOverview, error) {
	r.overviewCalls.Add(1)
	if r.overviewFn != nil {
		return r.overviewFn(ctx, filter)
	}
	return &OpsDashboardOverview{}, nil
}

func (r *opsEvalReplayRepo) GetLatencyPercentiles(ctx context.Context, filter *OpsDashboardFilter, start, end time.Time) (*OpsLatencyPercentiles, error) {
	r.latencyCalls.Add(1)
	if filter != nil && filter.QueryMode == OpsQueryModeRaw {
		r.latencyRawCalls.Add(1)
	}
	if r.latencyFn != nil {
		return r.latencyFn(ctx, filter, start, end)
	}
	return &OpsLatencyPercentiles{SampleCount: 100, FirstTokenSampleCount: 100, P95Ms: 500, P99Ms: 900, FirstTokenP95Ms: 200, FirstTokenP99Ms: 400}, nil
}

func (r *opsEvalReplayRepo) CountErrorLogs5xxBySource(ctx context.Context, start, end time.Time, bucketSeconds int, platform string, groupID *int64) ([]*OpsError5xxBucket, error) {
	r.error5xxCalls.Add(1)
	if r.error5xxFn != nil {
		return r.error5xxFn(ctx, start, end, bucketSeconds, platform, groupID)
	}
	return []*OpsError5xxBucket{{BucketStart: start}}, nil
}

func (r *opsEvalReplayRepo) GetBillingAnomalySnapshot(ctx context.Context, start, end time.Time) (*BillingAnomalySnapshot, error) {
	r.billingCalls.Add(1)
	if r.billingFn != nil {
		return r.billingFn(ctx, start, end)
	}
	return &BillingAnomalySnapshot{MeteredRequests: 1000, WindowCostUSD: 10, PreviousWindowCostUSD: 10}, nil
}

// 回放线上事件 #15190 (17:38): 33 条平台自产 5xx + 183 条 client 400 + 540 条 provider + 2227 条成功。
// 排除 client 400 后 error_count_sla = 575, request_count_sla = 2802, gateway_5xx_rate = 33/2802 = 1.18% -> 不报 P0。
func TestOpsGateway5xxRate_Replay1738DoesNotFireP0(t *testing.T) {
	t.Parallel()

	repo := &opsEvalReplayRepo{
		opsRepoMock: &opsRepoMock{},
		rules: []*OpsAlertRule{
			{
				ID:               8,
				Name:             "平台自产 5xx 占比极高",
				Enabled:          true,
				MetricType:       OpsMetricGateway5xxRate,
				Operator:         ">",
				Threshold:        10,
				WindowMinutes:    1,
				SustainedMinutes: 1,
				Severity:         "P0",
			},
		},
		overviewFn: func(_ context.Context, _ *OpsDashboardFilter) (*OpsDashboardOverview, error) {
			// 17:38 桶：success=2227, client 400(183) 已被排除在 error_count_sla 外 -> error_count_sla=575, total_sla=2802
			return &OpsDashboardOverview{
				SuccessCount:    2227,
				ErrorCountTotal: 758,
				ErrorCountSLA:   575,
				RequestCountSLA: 2802,
				ErrorRate:       float64(575) / float64(2802),
			}, nil
		},
		error5xxFn: func(_ context.Context, start, _ time.Time, _ int, _ string, _ *int64) ([]*OpsError5xxBucket, error) {
			return []*OpsError5xxBucket{{
				BucketStart: start,
				Gateway5xx:  33,
				Upstream5xx: 540,
			}}, nil
		},
	}

	svc := NewOpsAlertEvaluatorService(nil, repo, nil, nil, nil, nil)
	svc.evaluateOnce(time.Minute)

	require.Empty(t, repo.createdEvents, "17:38 场景仅 33 条网关自产 5xx (1.18%)，绝不能误报 P0")
	require.Equal(t, int64(1), repo.overviewCalls.Load())
	require.Equal(t, int64(1), repo.error5xxCalls.Load())
}

// 回放线上事件 #15189 (14:38): 2797 条平台自产 503，占 SLA 总样本 17.90% -> 必报 P0。
func TestOpsGateway5xxRate_Replay1438MustFireP0(t *testing.T) {
	t.Parallel()

	repo := &opsEvalReplayRepo{
		opsRepoMock: &opsRepoMock{},
		rules: []*OpsAlertRule{
			{
				ID:               8,
				Name:             "平台自产 5xx 占比极高",
				Enabled:          true,
				MetricType:       OpsMetricGateway5xxRate,
				Operator:         ">",
				Threshold:        10,
				WindowMinutes:    1,
				SustainedMinutes: 1,
				Severity:         "P0",
			},
		},
		overviewFn: func(_ context.Context, _ *OpsDashboardFilter) (*OpsDashboardOverview, error) {
			return &OpsDashboardOverview{
				SuccessCount:    12000,
				ErrorCountTotal: 3626,
				ErrorCountSLA:   3626,
				RequestCountSLA: 15626,
			}, nil
		},
		error5xxFn: func(_ context.Context, start, _ time.Time, _ int, _ string, _ *int64) ([]*OpsError5xxBucket, error) {
			return []*OpsError5xxBucket{{
				BucketStart: start,
				Gateway5xx:  2797,
				Upstream5xx: 829,
			}}, nil
		},
	}

	svc := NewOpsAlertEvaluatorService(nil, repo, nil, nil, nil, nil)
	svc.evaluateOnce(time.Minute)

	require.Len(t, repo.createdEvents, 1, "14:38 真平台 503 故障 (2797/15626 = 17.90%) 必须触发 P0")
	ev := repo.createdEvents[0]
	require.Equal(t, "P0", ev.Severity)
	require.Equal(t, OpsAlertStatusFiring, ev.Status)
	require.NotNil(t, ev.MetricValue)
	require.InDelta(t, 17.8996, *ev.MetricValue, 0.01)
	require.True(t, strings.HasPrefix(ev.Description, "【网关自身 5xx 占比】"))
	require.Contains(t, ev.Description, "gateway_5xx_rate > 10.00")
}

// 低样本护栏：窗口总样本 < 50 跳过（返回不可用），避免小流量窗口误报 P0。
func TestOpsGateway5xxRate_LowSampleGuardrail(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, time.December, 7, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Minute)

	lowSampleRepo := &opsEvalReplayRepo{
		opsRepoMock: &opsRepoMock{},
		overviewFn: func(_ context.Context, _ *OpsDashboardFilter) (*OpsDashboardOverview, error) {
			return &OpsDashboardOverview{
				SuccessCount:    24,
				ErrorCountSLA:   25,
				RequestCountSLA: 49,
			}, nil
		},
		error5xxFn: func(_ context.Context, s, _ time.Time, _ int, _ string, _ *int64) ([]*OpsError5xxBucket, error) {
			return []*OpsError5xxBucket{{BucketStart: s, Gateway5xx: 25}}, nil
		},
	}
	svcLow := &OpsAlertEvaluatorService{opsRepo: lowSampleRepo}
	_, ok := svcLow.computeRuleMetric(context.Background(), &OpsAlertRule{ID: 1, MetricType: OpsMetricGateway5xxRate, Operator: ">", Threshold: 10}, nil, start, end, "", nil)
	require.False(t, ok, "总样本 49 < 50 且存在网关 5xx 必须跳过防误报")

	// 低样本且网关 5xx 归零时，对上限规则（> 10）返回 0% 允许自动恢复；但对 0 会触发的规则（>= 0）仍跳过防误报。
	zeroErrLowRepo := &opsEvalReplayRepo{
		opsRepoMock: &opsRepoMock{},
		overviewFn: func(_ context.Context, _ *OpsDashboardFilter) (*OpsDashboardOverview, error) {
			return &OpsDashboardOverview{SuccessCount: 20, ErrorCountSLA: 0, RequestCountSLA: 20}, nil
		},
		error5xxFn: func(_ context.Context, s, _ time.Time, _ int, _ string, _ *int64) ([]*OpsError5xxBucket, error) {
			return []*OpsError5xxBucket{{BucketStart: s, Gateway5xx: 0}}, nil
		},
	}
	svcZeroLow := &OpsAlertEvaluatorService{opsRepo: zeroErrLowRepo}
	valZero, okZero := svcZeroLow.computeRuleMetric(context.Background(), &OpsAlertRule{ID: 3, MetricType: OpsMetricGateway5xxRate, Operator: ">", Threshold: 10}, nil, start, end, "", nil)
	require.True(t, okZero, "低样本但网关 5xx 归零时应返回 0% 允许自动恢复")
	require.InDelta(t, 0.0, valZero, 0.0001)

	_, okUnsafeOp := svcZeroLow.computeRuleMetric(context.Background(), &OpsAlertRule{ID: 4, MetricType: OpsMetricGateway5xxRate, Operator: ">=", Threshold: 0}, nil, start, end, "", nil)
	require.False(t, okUnsafeOp, "0 会触发规则本身时绝不能经由低样本分支触发告警")

	// 样本刚好等于 50：正常计算 6/50 = 12%。
	okSampleRepo := &opsEvalReplayRepo{
		opsRepoMock: &opsRepoMock{},
		overviewFn: func(_ context.Context, _ *OpsDashboardFilter) (*OpsDashboardOverview, error) {
			return &OpsDashboardOverview{
				SuccessCount:    44,
				ErrorCountSLA:   6,
				RequestCountSLA: 50,
			}, nil
		},
		error5xxFn: func(_ context.Context, s, _ time.Time, _ int, _ string, _ *int64) ([]*OpsError5xxBucket, error) {
			return []*OpsError5xxBucket{{BucketStart: s, Gateway5xx: 6}}, nil
		},
	}
	svcOK := &OpsAlertEvaluatorService{opsRepo: okSampleRepo}
	val, ok := svcOK.computeRuleMetric(context.Background(), &OpsAlertRule{ID: 2, MetricType: OpsMetricGateway5xxRate}, nil, start, end, "", nil)
	require.True(t, ok)
	require.InDelta(t, 12.0, val, 0.0001)
}

// 断言单轮 19 条启用规则对同窗 (start, end, platform, groupID) 仅发 1 次 overview、
// 1 次 latency (auto) 与 1 次 5xx 分源查询，不重复打库。
func TestOpsAlertEvaluator_EvaluateOnceDeduplicatesSameWindowQueries(t *testing.T) {
	t.Parallel()

	cpu := 35.0
	mem := 42.0
	qd := 2
	group109 := int64(109)

	rules := []*OpsAlertRule{
		// 同窗 5m overall overview 组（4 条共用 1 次 GetDashboardOverview）
		{ID: 1, Name: "r1", Enabled: true, MetricType: "success_rate", Operator: "<", Threshold: 95, WindowMinutes: 5, SustainedMinutes: 1, Severity: "P1"},
		{ID: 2, Name: "r2", Enabled: true, MetricType: "error_rate", Operator: ">", Threshold: 10, WindowMinutes: 5, SustainedMinutes: 1, Severity: "P1"},
		{ID: 3, Name: "r3", Enabled: true, MetricType: "upstream_error_rate", Operator: ">", Threshold: 15, WindowMinutes: 5, SustainedMinutes: 1, Severity: "P2"},
		{ID: 4, Name: "r4", Enabled: true, MetricType: OpsMetricGateway5xxRate, Operator: ">", Threshold: 10, WindowMinutes: 5, SustainedMinutes: 1, Severity: "P0"},
		// 同窗 5m overall 5xx 组（与 r4 共用 1 次 CountErrorLogs5xxBySource）
		{ID: 5, Name: "r5", Enabled: true, MetricType: OpsMetricGateway5xx, Operator: ">", Threshold: 500, WindowMinutes: 5, SustainedMinutes: 1, Severity: "P0"},
		{ID: 6, Name: "r6", Enabled: true, MetricType: OpsMetricUpstream5xx, Operator: ">", Threshold: 30000, WindowMinutes: 5, SustainedMinutes: 1, Severity: "P2"},
		// 同窗 5m overall latency 组（4 条共用 1 次 GetLatencyPercentiles Auto）
		{ID: 7, Name: "r7", Enabled: true, MetricType: OpsMetricP95LatencyMs, Operator: ">", Threshold: 5000, WindowMinutes: 5, SustainedMinutes: 1, Severity: "P2"},
		{ID: 8, Name: "r8", Enabled: true, MetricType: OpsMetricP99LatencyMs, Operator: ">", Threshold: 8000, WindowMinutes: 5, SustainedMinutes: 1, Severity: "P2"},
		{ID: 9, Name: "r9", Enabled: true, MetricType: OpsMetricP95FirstTokenMs, Operator: ">", Threshold: 60000, WindowMinutes: 5, SustainedMinutes: 1, Severity: "P2"},
		{ID: 10, Name: "r10", Enabled: true, MetricType: OpsMetricP99FirstTokenMs, Operator: ">", Threshold: 120000, WindowMinutes: 5, SustainedMinutes: 1, Severity: "P2"},
		// 同窗 1m overall overview 组（2 条共用 1 次 GetDashboardOverview）
		{ID: 11, Name: "r11", Enabled: true, MetricType: "error_rate", Operator: ">", Threshold: 20, WindowMinutes: 1, SustainedMinutes: 1, Severity: "P1"},
		{ID: 12, Name: "r12", Enabled: true, MetricType: OpsMetricGateway5xxRate, Operator: ">", Threshold: 10, WindowMinutes: 1, SustainedMinutes: 1, Severity: "P0"},
		// 不同 scope (platform=openai, group_id=109) 5m（独立 key，再发 1 次 overview）
		{ID: 13, Name: "r13", Enabled: true, MetricType: "error_rate", Operator: ">", Threshold: 10, WindowMinutes: 5, SustainedMinutes: 1, Severity: "P1", Filters: map[string]any{"platform": "openai", "group_id": group109}},
		{ID: 14, Name: "r14", Enabled: true, MetricType: "success_rate", Operator: "<", Threshold: 90, WindowMinutes: 5, SustainedMinutes: 1, Severity: "P1", Filters: map[string]any{"platform": "openai", "group_id": group109}},
		// 同窗 60m billing 组（2 条共用 1 次 GetBillingAnomalySnapshot）
		{ID: 15, Name: "r15", Enabled: true, MetricType: OpsMetricBillingZeroCostRequests, Operator: ">", Threshold: 100, WindowMinutes: 60, SustainedMinutes: 1, Severity: "P1"},
		{ID: 16, Name: "r16", Enabled: true, MetricType: OpsMetricBillingZeroCostRatio, Operator: ">", Threshold: 5, WindowMinutes: 60, SustainedMinutes: 1, Severity: "P1"},
		// 系统指标 3 条（0 额外库查询）
		{ID: 17, Name: "r17", Enabled: true, MetricType: "cpu_usage_percent", Operator: ">", Threshold: 90, WindowMinutes: 1, SustainedMinutes: 1, Severity: "P1"},
		{ID: 18, Name: "r18", Enabled: true, MetricType: "memory_usage_percent", Operator: ">", Threshold: 90, WindowMinutes: 1, SustainedMinutes: 1, Severity: "P1"},
		{ID: 19, Name: "r19", Enabled: true, MetricType: "concurrency_queue_depth", Operator: ">", Threshold: 50, WindowMinutes: 1, SustainedMinutes: 1, Severity: "P1"},
	}

	repo := &opsEvalReplayRepo{
		opsRepoMock: &opsRepoMock{},
		rules:       rules,
		systemMetrics: &OpsSystemMetricsSnapshot{
			CPUUsagePercent:       &cpu,
			MemoryUsagePercent:    &mem,
			ConcurrencyQueueDepth: &qd,
		},
		overviewFn: func(_ context.Context, _ *OpsDashboardFilter) (*OpsDashboardOverview, error) {
			return &OpsDashboardOverview{
				SuccessCount:      980,
				ErrorCountSLA:     20,
				RequestCountSLA:   1000,
				SLA:               0.98,
				ErrorRate:         0.02,
				UpstreamErrorRate: 0.01,
			}, nil
		},
		error5xxFn: func(_ context.Context, start, _ time.Time, _ int, _ string, _ *int64) ([]*OpsError5xxBucket, error) {
			return []*OpsError5xxBucket{{BucketStart: start, Gateway5xx: 5, Upstream5xx: 15}}, nil
		},
		latencyFn: func(_ context.Context, _ *OpsDashboardFilter, _, _ time.Time) (*OpsLatencyPercentiles, error) {
			return &OpsLatencyPercentiles{
				SampleCount:           500,
				FirstTokenSampleCount: 500,
				P95Ms:                 1200,
				P95LowerMs:            1000,
				P95UpperMs:            1500,
				P99Ms:                 2200,
				P99LowerMs:            2000,
				P99UpperMs:            3000,
				FirstTokenP95Ms:       800,
				FirstTokenP95LowerMs:  500,
				FirstTokenP95UpperMs:  1000,
				FirstTokenP99Ms:       1500,
				FirstTokenP99LowerMs:  1000,
				FirstTokenP99UpperMs:  2000,
				Approximate:           true,
			}, nil
		},
	}

	svc := NewOpsAlertEvaluatorService(nil, repo, nil, nil, nil, nil)
	svc.evaluateOnce(time.Minute)

	require.Equal(t, int64(3), repo.overviewCalls.Load(),
		"19 条规则仅涉及 3 个唯一 overview 窗口/作用域: (5m,overall), (1m,overall), (5m,openai,109)")
	require.Equal(t, int64(1), repo.latencyCalls.Load(),
		"4 条同窗 5m 延迟规则必须复用 1 次 GetLatencyPercentiles 查询")
	require.Equal(t, int64(0), repo.latencyRawCalls.Load())
	require.Equal(t, int64(2), repo.error5xxCalls.Load(),
		"3 条 5m 5xx 规则共用 1 次 + 1 条 1m gateway_5xx_rate 1 次 = 2 次 CountErrorLogs5xxBySource")
	require.Equal(t, int64(1), repo.billingCalls.Load())
}

// 验证延迟分位数近似区间跨阈值触发 Raw 回退时，Auto 与 Raw 各自按 mode 缓存不串味。
func TestOpsAlertEvaluator_LatencyCacheSeparatesAutoAndRawFallback(t *testing.T) {
	t.Parallel()

	rules := []*OpsAlertRule{
		{ID: 1, Name: "p95-straddle-1", Enabled: true, MetricType: OpsMetricP95LatencyMs, Operator: ">", Threshold: 2500, WindowMinutes: 5, SustainedMinutes: 1, Severity: "P1"},
		{ID: 2, Name: "p95-straddle-2", Enabled: true, MetricType: OpsMetricP95LatencyMs, Operator: ">", Threshold: 2600, WindowMinutes: 5, SustainedMinutes: 1, Severity: "P2"},
	}
	repo := &opsEvalReplayRepo{
		opsRepoMock: &opsRepoMock{},
		rules:       rules,
		latencyFn: func(_ context.Context, filter *OpsDashboardFilter, _, _ time.Time) (*OpsLatencyPercentiles, error) {
			if filter != nil && filter.QueryMode == OpsQueryModeRaw {
				return &OpsLatencyPercentiles{SampleCount: 100, P95Ms: 2800, Approximate: false}, nil
			}
			return &OpsLatencyPercentiles{
				SampleCount: 100,
				P95Ms:       2400,
				P95LowerMs:  2000,
				P95UpperMs:  3000,
				Approximate: true,
			}, nil
		},
	}

	svc := NewOpsAlertEvaluatorService(nil, repo, nil, nil, nil, nil)
	svc.evaluateOnce(time.Minute)

	require.Equal(t, int64(2), repo.latencyCalls.Load(), "1 次 Auto + 1 次 Raw（两条跨阈值规则共用同一次 Raw 结果）")
	require.Equal(t, int64(1), repo.latencyRawCalls.Load())
	require.Len(t, repo.createdEvents, 2, "精确回退值 2800ms 同时超过 2500 与 2600")
}

// 验证已 firing 的 gateway_5xx_rate P0 告警在切流止血（样本=0, 5xx=0）或进入夜间低流量
// （样本=20, 5xx=0）时正常自动恢复，但在仍存在网关 5xx（样本=20, 5xx=5）时保持 firing 不误恢复。
func TestOpsGateway5xxRate_AutoResolvesOnTrafficDrainAndQuietHealthyTraffic(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		recoverSamples int64
	}{
		{name: "traffic_drained_zero_samples", recoverSamples: 0},
		{name: "quiet_healthy_low_traffic", recoverSamples: 20},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var phase atomic.Int32
			repo := &opsEvalReplayRepo{
				opsRepoMock: &opsRepoMock{},
				rules: []*OpsAlertRule{
					{
						ID:               88,
						Name:             "平台自产 5xx 占比极高",
						Enabled:          true,
						MetricType:       OpsMetricGateway5xxRate,
						Operator:         ">",
						Threshold:        10,
						WindowMinutes:    1,
						SustainedMinutes: 1,
						Severity:         "P0",
					},
				},
				overviewFn: func(_ context.Context, _ *OpsDashboardFilter) (*OpsDashboardOverview, error) {
					switch phase.Load() {
					case 0: // 故障触发：1000 样本，200 条网关 5xx (20%)
						return &OpsDashboardOverview{SuccessCount: 800, ErrorCountSLA: 200, RequestCountSLA: 1000}, nil
					case 1: // 半切流但仍报错：20 样本，5 条网关 5xx
						return &OpsDashboardOverview{SuccessCount: 15, ErrorCountSLA: 5, RequestCountSLA: 20}, nil
					default: // 已止血/低流量全健康：0 条网关 5xx
						return &OpsDashboardOverview{SuccessCount: tc.recoverSamples, ErrorCountSLA: 0, RequestCountSLA: tc.recoverSamples}, nil
					}
				},
				error5xxFn: func(_ context.Context, start, _ time.Time, _ int, _ string, _ *int64) ([]*OpsError5xxBucket, error) {
					switch phase.Load() {
					case 0:
						return []*OpsError5xxBucket{{BucketStart: start, Gateway5xx: 200}}, nil
					case 1:
						return []*OpsError5xxBucket{{BucketStart: start, Gateway5xx: 5}}, nil
					default:
						return []*OpsError5xxBucket{{BucketStart: start, Gateway5xx: 0}}, nil
					}
				},
			}

			svc := NewOpsAlertEvaluatorService(nil, repo, nil, nil, nil, nil)

			// Phase 0: fires P0.
			phase.Store(0)
			svc.evaluateOnce(time.Minute)
			require.Len(t, repo.createdEvents, 1)
			require.Empty(t, repo.resolvedEvents)

			// Phase 1: low sample with ongoing gateway 5xx -> must NOT prematurely resolve.
			phase.Store(1)
			svc.evaluateOnce(time.Minute)
			require.Empty(t, repo.resolvedEvents, "仍有网关 5xx 时不得在低样本下误恢复")

			// Phase 2: traffic drained or quiet healthy traffic (gateway_5xx == 0) -> auto-resolves!
			phase.Store(2)
			svc.evaluateOnce(time.Minute)
			require.Equal(t, []int64{1}, repo.resolvedEvents, "网关 5xx 归零后必须自动恢复已触发的 firing 告警")
		})
	}
}

type opsAtomicGateway5xxRateRepo struct {
	*opsEvalReplayRepo
	snapshotCalls atomic.Int64
	snapshotFn    func(ctx context.Context, start, end time.Time, platform string, groupID *int64) (*OpsGateway5xxRateSnapshot, error)
}

func (r *opsAtomicGateway5xxRateRepo) GetGateway5xxRateSnapshot(
	ctx context.Context,
	start, end time.Time,
	platform string,
	groupID *int64,
) (*OpsGateway5xxRateSnapshot, error) {
	r.snapshotCalls.Add(1)
	return r.snapshotFn(ctx, start, end, platform, groupID)
}

// 验证仓储实现 OpsGateway5xxRateReader 时，gateway_5xx_rate 走单次原子快照接口并在同窗规则间去重，
// 绝不混用 GetDashboardOverview 缓存与独立 CountErrorLogs5xxBySource 查询。
func TestOpsGateway5xxRate_UsesAtomicSnapshotReaderAndDeduplicates(t *testing.T) {
	t.Parallel()

	base := &opsEvalReplayRepo{
		opsRepoMock: &opsRepoMock{},
		rules: []*OpsAlertRule{
			{ID: 91, Name: "r-p0", Enabled: true, MetricType: OpsMetricGateway5xxRate, Operator: ">", Threshold: 10, WindowMinutes: 1, SustainedMinutes: 1, Severity: "P0"},
			{ID: 92, Name: "r-p1", Enabled: true, MetricType: OpsMetricGateway5xxRate, Operator: ">", Threshold: 5, WindowMinutes: 1, SustainedMinutes: 1, Severity: "P1"},
		},
	}
	repo := &opsAtomicGateway5xxRateRepo{
		opsEvalReplayRepo: base,
		snapshotFn: func(_ context.Context, _, _ time.Time, _ string, _ *int64) (*OpsGateway5xxRateSnapshot, error) {
			return &OpsGateway5xxRateSnapshot{
				RequestCountSLA: 1000,
				Gateway5xx:      80, // 8% -> fires P1 (>5%), does not fire P0 (>10%)
				Upstream5xx:     120,
			}, nil
		},
	}

	svc := NewOpsAlertEvaluatorService(nil, repo, nil, nil, nil, nil)
	svc.evaluateOnce(time.Minute)

	require.Equal(t, int64(1), repo.snapshotCalls.Load(), "两条同窗 gateway_5xx_rate 规则应复用 1 次原子快照查询")
	require.Zero(t, base.overviewCalls.Load(), "实现 OpsGateway5xxRateReader 时不应回退调用 GetDashboardOverview")
	require.Zero(t, base.error5xxCalls.Load(), "实现 OpsGateway5xxRateReader 时不应回退调用 CountErrorLogs5xxBySource")
	require.Len(t, base.createdEvents, 1)
	require.Equal(t, int64(92), base.createdEvents[0].RuleID)
	require.InDelta(t, 8.0, *base.createdEvents[0].MetricValue, 0.001)
}
