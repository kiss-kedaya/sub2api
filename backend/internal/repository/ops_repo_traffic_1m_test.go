package repository

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestOpsTraffic1mHistPercentile(t *testing.T) {
	t.Parallel()

	t.Run("empty histogram returns unavailable", func(t *testing.T) {
		var h [opsTraffic1mHistBucketCount]int64
		v, ok := opsTraffic1mHistPercentile(h, nil, 0.95)
		require.False(t, ok)
		require.Zero(t, v)
	})

	t.Run("single bucket linear interpolation", func(t *testing.T) {
		var h [opsTraffic1mHistBucketCount]int64
		h[0] = 100 // [0, 50)
		maxMs := int64(50)

		p50, ok := opsTraffic1mHistPercentile(h, &maxMs, 0.50)
		require.True(t, ok)
		require.InDelta(t, 25.0, p50, 1e-6)

		p90, ok := opsTraffic1mHistPercentile(h, &maxMs, 0.90)
		require.True(t, ok)
		require.InDelta(t, 45.0, p90, 1e-6)

		p95, ok := opsTraffic1mHistPercentile(h, &maxMs, 0.95)
		require.True(t, ok)
		require.InDelta(t, 47.5, p95, 1e-6)

		p99, ok := opsTraffic1mHistPercentile(h, &maxMs, 0.99)
		require.True(t, ok)
		require.InDelta(t, 49.5, p99, 1e-6)
	})

	t.Run("multi-bucket interpolation matches exact formula", func(t *testing.T) {
		var h [opsTraffic1mHistBucketCount]int64
		h[0] = 50 // [0, 50)
		h[1] = 30 // [50, 100)
		h[2] = 20 // [100, 150)
		maxMs := int64(150)

		// rank = 50 -> end of bucket 0 -> 50.0
		p50, ok := opsTraffic1mHistPercentile(h, &maxMs, 0.50)
		require.True(t, ok)
		require.InDelta(t, 50.0, p50, 1e-6)

		// rank = 90 -> bucket 2 [100, 150), prevCum=80, count=20 -> 100 + 50*(10/20) = 125.0
		p90, ok := opsTraffic1mHistPercentile(h, &maxMs, 0.90)
		require.True(t, ok)
		require.InDelta(t, 125.0, p90, 1e-6)

		// rank = 95 -> bucket 2 [100, 150), prevCum=80, count=20 -> 100 + 50*(15/20) = 137.5
		p95, ok := opsTraffic1mHistPercentile(h, &maxMs, 0.95)
		require.True(t, ok)
		require.InDelta(t, 137.5, p95, 1e-6)
	})

	t.Run("top +Inf bucket clamps upper bound to max(600000, max_ms)", func(t *testing.T) {
		var h [opsTraffic1mHistBucketCount]int64
		h[opsTraffic1mHistBucketCount-1] = 10

		// With maxMs = 900000 -> hi = 900000 -> p50 = 600000 + 300000*0.5 = 750000
		highMax := int64(900000)
		p50, ok := opsTraffic1mHistPercentile(h, &highMax, 0.50)
		require.True(t, ok)
		require.InDelta(t, 750000.0, p50, 1e-6)

		// With nil maxMs -> hi = 600000 -> returns 600000
		p99Nil, ok := opsTraffic1mHistPercentile(h, nil, 0.99)
		require.True(t, ok)
		require.InDelta(t, 600000.0, p99Nil, 1e-6)

		// With maxMs < 600000 (defensive): hi = 600000, clamped to maxMs only if <= observed max
		lowMax := int64(600000)
		p99Low, ok := opsTraffic1mHistPercentile(h, &lowMax, 0.99)
		require.True(t, ok)
		require.InDelta(t, 600000.0, p99Low, 1e-6)
	})

	t.Run("observed max clamps upper interpolation so P99 never exceeds Max", func(t *testing.T) {
		var h [opsTraffic1mHistBucketCount]int64
		h[2] = 10 // [100, 150)
		maxMs := int64(120)

		pct := opsTraffic1mHistToPercentiles(10, 1150, &maxMs, h)
		require.NotNil(t, pct.P50)
		require.NotNil(t, pct.P90)
		require.NotNil(t, pct.P95)
		require.NotNil(t, pct.P99)
		require.NotNil(t, pct.Avg)
		require.NotNil(t, pct.Max)
		require.Equal(t, 120, *pct.Max)
		require.LessOrEqual(t, *pct.P50, *pct.P90)
		require.LessOrEqual(t, *pct.P90, *pct.P95)
		require.LessOrEqual(t, *pct.P95, *pct.P99)
		require.LessOrEqual(t, *pct.P99, *pct.Max)
	})
}

func TestOpsTraffic1mHistToLatencyBuckets(t *testing.T) {
	t.Parallel()

	// Verify exact alignment of 28-bucket bounds with the 6 dashboard ranges.
	require.Equal(t, int64(100), opsTraffic1mHistUpperBoundsMs[1])
	require.Equal(t, int64(200), opsTraffic1mHistUpperBoundsMs[3])
	require.Equal(t, int64(500), opsTraffic1mHistUpperBoundsMs[5])
	require.Equal(t, int64(1000), opsTraffic1mHistUpperBoundsMs[7])
	require.Equal(t, int64(2000), opsTraffic1mHistUpperBoundsMs[9])
	require.Equal(t, int64(600000), opsTraffic1mHistUpperBoundsMs[26])

	var h [opsTraffic1mHistBucketCount]int64
	for i := range h {
		h[i] = int64(i + 1)
	}

	got := opsTraffic1mHistToLatencyBuckets(h)
	require.Equal(t, int64(1+2), got["0-100ms"])
	require.Equal(t, int64(3+4), got["100-200ms"])
	require.Equal(t, int64(5+6), got["200-500ms"])
	require.Equal(t, int64(7+8), got["500-1000ms"])
	require.Equal(t, int64(9+10), got["1000-2000ms"])

	var want2000Plus int64
	for i := 10; i < opsTraffic1mHistBucketCount; i++ {
		want2000Plus += int64(i + 1)
	}
	require.Equal(t, want2000Plus, got["2000ms+"])
}

func TestOpsTraffic1mUpsertSQLAndTransaction(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"generate_series(",
		"GROUP BY GROUPING SETS",
		"(bucket_start),",
		"(bucket_start, platform),",
		"(bucket_start, platform, group_id)",
		"duration_ms IS NOT NULL AND duration_ms < 50",
		"duration_ms >= 450000 AND duration_ms < 600000",
		"duration_ms >= 600000",
		"first_token_ms IS NOT NULL AND first_token_ms < 50",
		"COALESCE(e.is_count_tokens, FALSE) = FALSE",
		"jsonb_typeof(e.upstream_errors) = 'array'",
		"ON CONFLICT (scope, bucket_start, platform, group_id) DO UPDATE SET",
	} {
		require.Contains(t, opsTraffic1mUpsertSQL, want)
	}
	require.Contains(t, opsTraffic1mDeleteOrphansSQL, "WHERE scope > 0")
	require.Contains(t, opsTraffic1mDeleteOrphansSQL, "computed_at < NOW()")

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	start := time.Date(2026, 12, 5, 10, 0, 25, 0, time.UTC)
	end := time.Date(2026, 12, 5, 10, 15, 40, 0, time.UTC)
	wantStart := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	wantEnd := time.Date(2026, 12, 5, 10, 15, 0, 0, time.UTC)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO ops_traffic_metrics_1m")).
		WithArgs(wantStart, wantEnd).
		WillReturnResult(sqlmock.NewResult(0, 45))
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM ops_traffic_metrics_1m")).
		WithArgs(wantStart, wantEnd).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	repo := &opsRepository{db: db}
	require.NoError(t, repo.UpsertMinuteTrafficMetrics(context.Background(), start, end))
	require.NoError(t, mock.ExpectationsWereMet())

	// Delete failure rolls back the transaction.
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO ops_traffic_metrics_1m")).
		WithArgs(wantStart, wantEnd).
		WillReturnResult(sqlmock.NewResult(0, 15))
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM ops_traffic_metrics_1m")).
		WithArgs(wantStart, wantEnd).
		WillReturnError(errors.New("delete orphan failed"))
	mock.ExpectRollback()

	require.ErrorContains(t, repo.UpsertMinuteTrafficMetrics(context.Background(), start, end), "delete orphan failed")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestOpsTraffic1mCoverageAndFallback(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	end := start.Add(10 * time.Minute)

	t.Run("exact full coverage", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(10), end.Add(-time.Minute)))

		repo := &opsRepository{db: db}
		win, ok, err := repo.resolveOpsTraffic1mCoverage(context.Background(), start, end, true)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, start, win.rollupStart)
		require.Equal(t, end, win.rollupEnd)
		require.False(t, win.hasRawHead())
		require.False(t, win.hasRawTail())
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("1-minute live lag exposes raw tail", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(9), end.Add(-2*time.Minute)))

		repo := &opsRepository{db: db}
		win, ok, err := repo.resolveOpsTraffic1mCoverage(context.Background(), start, end, true)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, end.Add(-time.Minute), win.rollupEnd)
		require.True(t, win.hasRawTail())
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("gap in middle rejected", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		// 9 rows spanning 10 minutes (max_bucket = end - 1m) => 1 missing minute in the middle!
		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(9), end.Add(-time.Minute)))

		repo := &opsRepository{db: db}
		_, ok, err := repo.resolveOpsTraffic1mCoverage(context.Background(), start, end, true)
		require.NoError(t, err)
		require.False(t, ok)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("stale rollup exceeding max raw tail rejected", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		// Only first 4 minutes exist, leaving 6 minutes uncovered (> 5m max raw tail).
		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(4), start.Add(3*time.Minute)))

		repo := &opsRepository{db: db}
		_, ok, err := repo.resolveOpsTraffic1mCoverage(context.Background(), start, end, true)
		require.NoError(t, err)
		require.False(t, ok)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("missing relation 42P01 silently falls back", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end).
			WillReturnError(&pq.Error{Code: "42P01", Message: `relation "ops_traffic_metrics_1m" does not exist`})

		repo := &opsRepository{db: db}
		_, ok, err := repo.resolveOpsTraffic1mCoverage(context.Background(), start, end, true)
		require.NoError(t, err)
		require.False(t, ok)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestOpsTraffic1mGroupWithoutPlatformPeakAggregation(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	end := start.Add(2 * time.Minute)
	gid := int64(42)

	t.Run("scope where omits platform filter when platform is empty", func(t *testing.T) {
		where, args, next := buildOpsTraffic1mScopeWhere("", &gid, start, end, 1)
		require.Equal(t, "scope = 2 AND group_id = $1 AND bucket_start >= $2 AND bucket_start < $3", where)
		require.Equal(t, []any{gid, start, end}, args)
		require.Equal(t, 4, next)

		whereWithPlat, argsWithPlat, nextWithPlat := buildOpsTraffic1mScopeWhere(" OpenAI ", &gid, start, end, 1)
		require.Equal(t, "scope = 2 AND group_id = $1 AND bucket_start >= $2 AND bucket_start < $3 AND platform = $4", whereWithPlat)
		require.Equal(t, []any{gid, start, end, "openai"}, argsWithPlat)
		require.Equal(t, 5, nextWithPlat)
	})

	t.Run("queryPeakRates groups by bucket_start before MAX", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(2), start.Add(time.Minute)))
		mock.ExpectQuery(`(?s)WITH per_minute AS.*scope = 2 AND group_id = \$1 AND bucket_start >= \$2 AND bucket_start < \$3\s+GROUP BY bucket_start.*MAX\(total_req\)`).
			WithArgs(gid, start, end).
			WillReturnRows(sqlmock.NewRows([]string{"max_req_per_min", "max_tokens_per_min"}).
				AddRow(int64(180), int64(12000)))

		repo := &opsRepository{db: db}
		qpsPeak, tpsPeak, err := repo.queryPeakRates(context.Background(), &service.OpsDashboardFilter{
			StartTime: start,
			EndTime:   end,
			GroupID:   &gid,
			QueryMode: service.OpsQueryModeAuto,
		}, start, end)
		require.NoError(t, err)
		require.InDelta(t, 3.0, qpsPeak, 1e-6)
		require.InDelta(t, 200.0, tpsPeak, 1e-6)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetRealtimeTrafficSummary groups by bucket_start before MAX", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(2), start.Add(time.Minute)))
		mock.ExpectQuery(`(?s)WITH per_minute AS.*scope = 2 AND group_id = \$1 AND bucket_start >= \$2 AND bucket_start < \$3\s+GROUP BY bucket_start.*MAX\(success_count \+ error_count\)`).
			WithArgs(gid, start, end, start.Add(time.Minute)).
			WillReturnRows(sqlmock.NewRows([]string{
				"success_total", "error_total", "token_total",
				"peak_requests_per_min", "peak_tokens_per_min",
				"last_min_requests", "last_min_tokens",
			}).AddRow(int64(210), int64(30), int64(18000), int64(180), int64(12000), int64(180), int64(12000)))

		repo := &opsRepository{db: db}
		summary, err := repo.GetRealtimeTrafficSummary(context.Background(), &service.OpsDashboardFilter{
			StartTime: start,
			EndTime:   end,
			GroupID:   &gid,
			QueryMode: service.OpsQueryModeRaw, // even when caller sets OpsQueryModeRaw
		})
		require.NoError(t, err)
		require.InDelta(t, 3.0, summary.QPS.Peak, 1e-6)
		require.InDelta(t, 3.0, summary.QPS.Current, 1e-6)
		require.InDelta(t, 2.0, summary.QPS.Avg, 1e-6)
		require.InDelta(t, 200.0, summary.TPS.Peak, 1e-6)
		require.InDelta(t, 200.0, summary.TPS.Current, 1e-6)
		require.InDelta(t, 150.0, summary.TPS.Avg, 1e-6)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetDashboardOverview sums multiple platform rows per minute before peak", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		histA := make([]int64, opsTraffic1mHistBucketCount)
		histA[1] = 60 // [50, 100)
		histB := make([]int64, opsTraffic1mHistBucketCount)
		histB[3] = 120 // [150, 200)

		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(2), start.Add(time.Minute)))
		mock.ExpectQuery(`(?s)FROM ops_traffic_metrics_1m\s+WHERE scope = 2 AND group_id = \$1 AND bucket_start >= \$2 AND bucket_start < \$3\s+ORDER BY bucket_start ASC`).
			WithArgs(gid, start, end).
			WillReturnRows(sqlmock.NewRows([]string{
				"bucket_start", "success_count", "token_consumed",
				"error_count_total", "business_limited_count", "error_count_sla",
				"upstream_error_count_excl_429_529", "upstream_429_count", "upstream_529_count",
				"duration_sample_count", "duration_sum_ms", "duration_max_ms", "duration_hist",
				"ttft_sample_count", "ttft_sum_ms", "ttft_max_ms", "ttft_hist",
			}).
				// Minute 0: single platform with 60 requests
				AddRow(start, int64(50), int64(3000), int64(10), int64(2), int64(8), int64(4), int64(1), int64(0),
					int64(50), int64(4000), int64(95), pq.Array(histA),
					int64(50), int64(2000), int64(50), pq.Array(histA)).
				// Minute 1: TWO platform rows for the same group_id (60 + 120 = 180 req/min => 3.0 QPS peak!)
				AddRow(start.Add(time.Minute), int64(60), int64(6000), int64(0), int64(0), int64(0), int64(0), int64(0), int64(0),
					int64(60), int64(4800), int64(98), pq.Array(histA),
					int64(60), int64(2400), int64(50), pq.Array(histA)).
				AddRow(start.Add(time.Minute), int64(120), int64(12000), int64(0), int64(0), int64(0), int64(0), int64(0), int64(0),
					int64(120), int64(21600), int64(195), pq.Array(histB),
					int64(120), int64(10800), int64(100), pq.Array(histB)))

		repo := &opsRepository{db: db}
		overview, err := repo.GetDashboardOverview(context.Background(), &service.OpsDashboardFilter{
			StartTime: start,
			EndTime:   end,
			GroupID:   &gid,
			QueryMode: service.OpsQueryModeAuto,
		})
		require.NoError(t, err)
		require.Equal(t, int64(230), overview.SuccessCount)
		require.Equal(t, int64(10), overview.ErrorCountTotal)
		require.Equal(t, int64(21000), overview.TokenConsumed)
		// Peak must sum both platforms in minute 1: (60+120)/60 = 3.0 QPS, (6000+12000)/60 = 300.0 TPS
		require.InDelta(t, 3.0, overview.QPS.Peak, 1e-6)
		require.InDelta(t, 3.0, overview.QPS.Current, 1e-6)
		require.InDelta(t, 300.0, overview.TPS.Peak, 1e-6)
		require.InDelta(t, 300.0, overview.TPS.Current, 1e-6)
		require.NotNil(t, overview.Duration.P95)
		require.NotNil(t, overview.Duration.Max)
		require.Equal(t, 195, *overview.Duration.Max)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestOpsTraffic1mReadPathsEndToEndWithSQLMock(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	end := start.Add(5 * time.Minute)

	t.Run("GetBillingAnomalySnapshot uses rollup + 1m raw tail", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		prevStart := start.Add(-5 * time.Minute)
		coveredEnd := end.Add(-time.Minute)

		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(prevStart, end).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(9), coveredEnd.Add(-time.Minute)))
		mock.ExpectQuery(`(?s)FROM ops_traffic_metrics_1m\s+WHERE scope = 0`).
			WithArgs(start, coveredEnd, prevStart).
			WillReturnRows(sqlmock.NewRows([]string{
				"metered_requests", "zero_cost_requests", "window_cost",
				"previous_window_cost", "previous_zero_cost_requests",
			}).AddRow(int64(150), int64(3), 10.25, 8.5, int64(2)))
		mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE created_at >= \$1 AND created_at < \$2`).
			WithArgs(coveredEnd, end).
			WillReturnRows(sqlmock.NewRows([]string{
				"metered_requests", "zero_cost_requests", "window_cost",
			}).AddRow(int64(50), int64(1), 2.25))
		mock.ExpectQuery(`FROM users`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(4)))
		mock.ExpectQuery(`FROM billing_balance_settlements`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(2)))

		repo := &opsRepository{db: db}
		snap, err := repo.GetBillingAnomalySnapshot(context.Background(), start, end)
		require.NoError(t, err)
		require.Equal(t, int64(200), snap.MeteredRequests)
		require.Equal(t, int64(4), snap.ZeroCostRequests)
		require.InDelta(t, 12.5, snap.WindowCostUSD, 1e-9)
		require.InDelta(t, 8.5, snap.PreviousWindowCostUSD, 1e-9)
		require.Equal(t, int64(2), snap.PreviousWindowZeroCostRequests)
		require.Equal(t, int64(4), snap.NegativeBalanceUsers)
		require.Equal(t, int64(2), snap.StuckHolds)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetLatencyPercentiles folds rollup histogram + raw tail", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		coveredEnd := end.Add(-time.Minute)
		rollupHist := make([]int64, opsTraffic1mHistBucketCount)
		rollupHist[1] = 80 // [50, 100)
		tailHist := make([]int64, opsTraffic1mHistBucketCount)
		tailHist[3] = 20 // [150, 200)

		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(4), coveredEnd.Add(-time.Minute)))
		mock.ExpectQuery(`(?s)FROM ops_traffic_metrics_1m\s+WHERE scope = 1 AND platform = \$1`).
			WithArgs("openai", start, coveredEnd).
			WillReturnRows(sqlmock.NewRows([]string{
				"duration_sample_count", "duration_sum_ms", "duration_max_ms", "duration_hist",
				"ttft_sample_count", "ttft_sum_ms", "ttft_max_ms", "ttft_hist",
			}).AddRow(
				int64(80), int64(6400), int64(99), pq.Array(rollupHist),
				int64(80), int64(6400), int64(99), pq.Array(rollupHist),
			))
		mock.ExpectQuery(`(?s)FROM usage_logs ul`).
			WithArgs(coveredEnd, end, "openai").
			WillReturnRows(sqlmock.NewRows([]string{
				"duration_sample_count", "duration_sum_ms", "duration_max_ms", "duration_hist",
				"ttft_sample_count", "ttft_sum_ms", "ttft_max_ms", "ttft_hist",
			}).AddRow(
				int64(20), int64(3600), int64(200), pq.Array(tailHist),
				int64(20), int64(3600), int64(200), pq.Array(tailHist),
			))

		repo := &opsRepository{db: db}
		out, err := repo.GetLatencyPercentiles(context.Background(), &service.OpsDashboardFilter{
			Platform:  "openai",
			QueryMode: service.OpsQueryModeAuto,
		}, start, end)
		require.NoError(t, err)
		require.Equal(t, int64(100), out.SampleCount)
		require.Equal(t, int64(100), out.FirstTokenSampleCount)
		// Total 100: 80 in [50,100), 20 in [150,200) -> P95 = 150 + 50*(15/20) = 187.5
		require.InDelta(t, 187.5, out.P95Ms, 1e-6)
		// P99 = 150 + 50*(19/20) = 197.5
		require.InDelta(t, 197.5, out.P99Ms, 1e-6)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("CountErrorLogs5xxBySource uses rollup when bucketSeconds%60==0", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		end10 := start.Add(10 * time.Minute)
		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end10).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(10), end10.Add(-time.Minute)))
		mock.ExpectQuery(`(?s)SUM\(upstream_5xx_count\).*FROM ops_traffic_metrics_1m`).
			WithArgs(start, 300, start, end10).
			WillReturnRows(sqlmock.NewRows([]string{"bucket_idx", "upstream_5xx", "gateway_5xx"}).
				AddRow(int64(0), int64(42), int64(3)).
				AddRow(int64(1), int64(100), int64(7)))

		repo := &opsRepository{db: db}
		buckets, err := repo.CountErrorLogs5xxBySource(context.Background(), start, end10, 300, "", nil)
		require.NoError(t, err)
		require.Len(t, buckets, 2)
		require.Equal(t, int64(42), buckets[0].Upstream5xx)
		require.Equal(t, int64(3), buckets[0].Gateway5xx)
		require.Equal(t, int64(100), buckets[1].Upstream5xx)
		require.Equal(t, int64(7), buckets[1].Gateway5xx)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("CountErrorLogs5xxBySource skips rollup when bucketSeconds%60!=0", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_error_logs")).
			WithArgs(start, 45, start.Add(90*time.Second), "", int64(0)).
			WillReturnRows(sqlmock.NewRows([]string{"bucket_idx", "upstream_5xx", "gateway_5xx"}).
				AddRow(int64(0), int64(1), int64(2)))

		repo := &opsRepository{db: db}
		buckets, err := repo.CountErrorLogs5xxBySource(context.Background(), start, start.Add(90*time.Second), 45, "", nil)
		require.NoError(t, err)
		require.Len(t, buckets, 2)
		require.Equal(t, int64(1), buckets[0].Upstream5xx)
		require.Equal(t, int64(2), buckets[0].Gateway5xx)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetLatencyHistogram maps 28 rollup buckets to 6 ranges", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		h := make([]int64, opsTraffic1mHistBucketCount)
		h[0], h[1] = 10, 5  // 0-100ms = 15
		h[2], h[3] = 4, 6   // 100-200ms = 10
		h[5] = 7            // 200-500ms = 7
		h[7] = 3            // 500-1000ms = 3
		h[9] = 2            // 1000-2000ms = 2
		h[10], h[27] = 8, 5 // 2000ms+ = 13

		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(5), end.Add(-time.Minute)))
		mock.ExpectQuery(`(?s)SELECT duration_hist\s+FROM ops_traffic_metrics_1m`).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"duration_hist"}).AddRow(pq.Array(h)))

		repo := &opsRepository{db: db}
		resp, err := repo.GetLatencyHistogram(context.Background(), &service.OpsDashboardFilter{
			StartTime: start,
			EndTime:   end,
			QueryMode: service.OpsQueryModeAuto,
		})
		require.NoError(t, err)
		require.Equal(t, int64(50), resp.TotalRequests)
		require.Len(t, resp.Buckets, 6)
		require.Equal(t, int64(15), resp.Buckets[0].Count)
		require.Equal(t, int64(10), resp.Buckets[1].Count)
		require.Equal(t, int64(7), resp.Buckets[2].Count)
		require.Equal(t, int64(3), resp.Buckets[3].Count)
		require.Equal(t, int64(2), resp.Buckets[4].Count)
		require.Equal(t, int64(13), resp.Buckets[5].Count)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetWindowStats reads rollup", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(5), end.Add(-time.Minute)))
		mock.ExpectQuery(`(?s)SUM\(success_count\).*FROM ops_traffic_metrics_1m`).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"s", "e", "t"}).AddRow(int64(100), int64(5), int64(50000)))

		repo := &opsRepository{db: db}
		stats, err := repo.GetWindowStats(context.Background(), &service.OpsDashboardFilter{
			StartTime: start,
			EndTime:   end,
		})
		require.NoError(t, err)
		require.Equal(t, int64(100), stats.SuccessCount)
		require.Equal(t, int64(5), stats.ErrorCountTotal)
		require.Equal(t, int64(50000), stats.TokenConsumed)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetThroughputTrend and GetErrorTrend read rollup", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		end2 := start.Add(2 * time.Minute)
		// Throughput trend (global -> main + platform breakdown)
		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end2).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(2), start.Add(time.Minute)))
		mock.ExpectQuery(`(?s)SUM\(account_switch_count\).*FROM ops_traffic_metrics_1m`).
			WithArgs(start, end2).
			WillReturnRows(sqlmock.NewRows([]string{"bucket", "request_count", "token_consumed", "switch_count"}).
				AddRow(start, int64(60), int64(6000), int64(3)))
		mock.ExpectQuery(`(?s)FROM ops_traffic_metrics_1m\s+WHERE scope = 1`).
			WithArgs(start, end2).
			WillReturnRows(sqlmock.NewRows([]string{"platform", "request_count", "token_consumed"}).
				AddRow("anthropic", int64(40), int64(4000)).
				AddRow("openai", int64(20), int64(2000)))

		repo := &opsRepository{db: db}
		tResp, err := repo.GetThroughputTrend(context.Background(), &service.OpsDashboardFilter{
			StartTime: start,
			EndTime:   end2,
			QueryMode: service.OpsQueryModeAuto,
		}, 60)
		require.NoError(t, err)
		require.Len(t, tResp.Points, 2)
		require.Equal(t, int64(60), tResp.Points[0].RequestCount)
		require.Equal(t, int64(3), tResp.Points[0].SwitchCount)
		require.Len(t, tResp.ByPlatform, 2)
		require.Equal(t, "anthropic", tResp.ByPlatform[0].Platform)

		// Top groups by platform
		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end2).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(2), start.Add(time.Minute)))
		mock.ExpectQuery(`(?s)SUM\(account_switch_count\).*FROM ops_traffic_metrics_1m\s+WHERE scope = 1`).
			WithArgs("openai", start, end2).
			WillReturnRows(sqlmock.NewRows([]string{"bucket", "request_count", "token_consumed", "switch_count"}).
				AddRow(start, int64(20), int64(2000), int64(1)))
		mock.ExpectQuery(`(?s)FROM ops_traffic_metrics_1m m\s+LEFT JOIN groups g`).
			WithArgs("openai", start, end2, 10).
			WillReturnRows(sqlmock.NewRows([]string{"group_id", "group_name", "request_count", "token_consumed"}).
				AddRow(int64(7), "gpt-prod", int64(20), int64(2000)))

		tgResp, err := repo.GetThroughputTrend(context.Background(), &service.OpsDashboardFilter{
			StartTime: start,
			EndTime:   end2,
			Platform:  "openai",
			QueryMode: service.OpsQueryModeAuto,
		}, 60)
		require.NoError(t, err)
		require.Len(t, tgResp.TopGroups, 1)
		require.Equal(t, int64(7), tgResp.TopGroups[0].GroupID)
		require.Equal(t, "gpt-prod", tgResp.TopGroups[0].GroupName)

		// Error trend
		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end2).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(2), start.Add(time.Minute)))
		mock.ExpectQuery(`(?s)SUM\(error_count_total\).*FROM ops_traffic_metrics_1m`).
			WithArgs(start, end2).
			WillReturnRows(sqlmock.NewRows([]string{
				"bucket", "error_total", "business_limited", "error_sla",
				"upstream_excl", "upstream_429", "upstream_529",
			}).AddRow(start, int64(12), int64(2), int64(10), int64(5), int64(3), int64(1)))

		eResp, err := repo.GetErrorTrend(context.Background(), &service.OpsDashboardFilter{
			StartTime: start,
			EndTime:   end2,
			QueryMode: service.OpsQueryModeAuto,
		}, 60)
		require.NoError(t, err)
		require.Len(t, eResp.Points, 2)
		require.Equal(t, int64(12), eResp.Points[0].ErrorCountTotal)
		require.Equal(t, int64(10), eResp.Points[0].ErrorCountSLA)
		require.Equal(t, int64(5), eResp.Points[0].UpstreamErrorCountExcl429529)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
