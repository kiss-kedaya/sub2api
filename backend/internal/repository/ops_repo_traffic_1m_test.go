package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"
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
		"ul.total_cost AS total_cost",
		"ul.billing_type AS billing_type",
		"ul.rate_multiplier AS rate_multiplier",
		"ul.diag_flags AS diag_flags",
		"WHERE tokens > 0 AND actual_cost = 0 AND total_cost = 0 AND billing_type = 0 AND COALESCE(rate_multiplier, 1) > 0 AND (COALESCE(diag_flags, 0) & 514) = 0",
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
	mock.ExpectExec(regexp.QuoteMeta(opsTraffic1mAdvisoryLockSQL)).
		WithArgs(opsTraffic1mAdvisoryLockKey).
		WillReturnResult(sqlmock.NewResult(0, 1))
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

	// Advisory lock failure rolls back before running upsert or orphan delete.
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(opsTraffic1mAdvisoryLockSQL)).
		WithArgs(opsTraffic1mAdvisoryLockKey).
		WillReturnError(errors.New("advisory lock failed"))
	mock.ExpectRollback()

	require.ErrorContains(t, repo.UpsertMinuteTrafficMetrics(context.Background(), start, end), "advisory lock failed")
	require.NoError(t, mock.ExpectationsWereMet())

	// Delete failure rolls back the transaction.
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(opsTraffic1mAdvisoryLockSQL)).
		WithArgs(opsTraffic1mAdvisoryLockKey).
		WillReturnResult(sqlmock.NewResult(0, 1))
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

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(2), start.Add(time.Minute)))
		mock.ExpectQuery(`(?s)WITH per_minute AS.*scope = 2 AND group_id = \$1 AND bucket_start >= \$2 AND bucket_start < \$3\s+GROUP BY bucket_start.*MAX\(total_req\)`).
			WithArgs(gid, start, end).
			WillReturnRows(sqlmock.NewRows([]string{"max_req_per_min", "max_tokens_per_min"}).
				AddRow(int64(180), int64(12000)))
		mock.ExpectRollback()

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

		mock.ExpectBegin()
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
		mock.ExpectRollback()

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

		mock.ExpectBegin()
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
		mock.ExpectRollback()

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

		mock.ExpectBegin()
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
		mock.ExpectQuery(`SELECT set_config\('enable_indexonlyscan', 'off', true\)`).
			WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("off"))
		mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE created_at >= \$1 AND created_at < \$2`).
			WithArgs(coveredEnd, end).
			WillReturnRows(sqlmock.NewRows([]string{
				"metered_requests", "zero_cost_requests", "window_cost",
			}).AddRow(int64(50), int64(1), 2.25))
		mock.ExpectRollback()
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

		mock.ExpectBegin()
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
		mock.ExpectRollback()

		repo := &opsRepository{db: db}
		out, err := repo.GetLatencyPercentiles(context.Background(), &service.OpsDashboardFilter{
			Platform:  "openai",
			QueryMode: service.OpsQueryModeAuto,
		}, start, end)
		require.NoError(t, err)
		require.Equal(t, int64(100), out.SampleCount)
		require.Equal(t, int64(100), out.FirstTokenSampleCount)
		require.True(t, out.Approximate)
		// Total 100: 80 in [50,100), 20 in [150,200) -> P95 = 150 + 50*(15/20) = 187.5
		require.InDelta(t, 187.5, out.P95Ms, 1e-6)
		require.InDelta(t, 150.0, out.P95LowerMs, 1e-6)
		require.InDelta(t, 200.0, out.P95UpperMs, 1e-6)
		// P99 = 150 + 50*(19/20) = 197.5
		require.InDelta(t, 197.5, out.P99Ms, 1e-6)
		require.InDelta(t, 150.0, out.P99LowerMs, 1e-6)
		require.InDelta(t, 200.0, out.P99UpperMs, 1e-6)
		require.InDelta(t, 150.0, out.FirstTokenP95LowerMs, 1e-6)
		require.InDelta(t, 200.0, out.FirstTokenP95UpperMs, 1e-6)
		require.InDelta(t, 150.0, out.FirstTokenP99LowerMs, 1e-6)
		require.InDelta(t, 200.0, out.FirstTokenP99UpperMs, 1e-6)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetLatencyPercentiles OpsQueryModeRaw returns exact non-approximate percentiles", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		mock.ExpectQuery(`(?s)PERCENTILE_CONT\(0\.95\).*FROM usage_logs ul`).
			WithArgs(start, end, "openai").
			WillReturnRows(sqlmock.NewRows([]string{
				"p95_ms", "p99_ms", "sample_count",
				"ttfb_p95_ms", "ttfb_p99_ms", "ttfb_sample_count",
			}).AddRow(2000.0, 2999.0, int64(1001), 350.0, 800.0, int64(1001)))

		repo := &opsRepository{db: db}
		out, err := repo.GetLatencyPercentiles(context.Background(), &service.OpsDashboardFilter{
			Platform:  "openai",
			QueryMode: service.OpsQueryModeRaw,
		}, start, end)
		require.NoError(t, err)
		require.False(t, out.Approximate)
		require.InDelta(t, 2000.0, out.P95Ms, 1e-6)
		require.Equal(t, int64(1001), out.SampleCount)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("CountErrorLogs5xxBySource uses rollup when bucketSeconds%60==0", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		end10 := start.Add(10 * time.Minute)
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end10).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(10), end10.Add(-time.Minute)))
		mock.ExpectQuery(`(?s)SUM\(upstream_5xx_count\).*FROM ops_traffic_metrics_1m`).
			WithArgs(start, 300, start, end10).
			WillReturnRows(sqlmock.NewRows([]string{"bucket_idx", "upstream_5xx", "gateway_5xx"}).
				AddRow(int64(0), int64(42), int64(3)).
				AddRow(int64(1), int64(100), int64(7)))
		mock.ExpectRollback()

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

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(5), end.Add(-time.Minute)))
		mock.ExpectQuery(`(?s)SELECT duration_hist\s+FROM ops_traffic_metrics_1m`).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"duration_hist"}).AddRow(pq.Array(h)))
		mock.ExpectRollback()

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

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(5), end.Add(-time.Minute)))
		mock.ExpectQuery(`(?s)SUM\(success_count\).*FROM ops_traffic_metrics_1m`).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"s", "e", "t"}).AddRow(int64(100), int64(5), int64(50000)))
		mock.ExpectRollback()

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
		// Throughput trend (global -> main + platform breakdown inside one snapshot tx)
		mock.ExpectBegin()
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
		mock.ExpectRollback()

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
		mock.ExpectBegin()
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
		mock.ExpectRollback()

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
		mock.ExpectBegin()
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
		mock.ExpectRollback()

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

func TestOpsTraffic1mHistPercentileWithBounds(t *testing.T) {
	t.Parallel()

	exactPercentileCont := func(samples []int64, q float64) float64 {
		cp := append([]int64(nil), samples...)
		sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
		r := q * float64(len(cp)-1)
		k0 := int(math.Floor(r))
		k1 := int(math.Ceil(r))
		alpha := r - float64(k0)
		return (1-alpha)*float64(cp[k0]) + alpha*float64(cp[k1])
	}

	buildHist := func(samples []int64) ([opsTraffic1mHistBucketCount]int64, int64) {
		var h [opsTraffic1mHistBucketCount]int64
		var maxMs int64
		for idx, v := range samples {
			if idx == 0 || v > maxMs {
				maxMs = v
			}
			placed := false
			for i, upper := range opsTraffic1mHistUpperBoundsMs {
				if v < upper {
					h[i]++
					placed = true
					break
				}
			}
			if !placed {
				h[opsTraffic1mHistBucketCount-1]++
			}
		}
		return h, maxMs
	}

	t.Run("adversarial 1000x2000ms + 1x2999ms straddles 2000ms threshold", func(t *testing.T) {
		var h [opsTraffic1mHistBucketCount]int64
		h[10] = 1001 // [2000, 3000)
		maxMs := int64(2999)

		est, lo, hi, ok := opsTraffic1mHistPercentileWithBounds(h, &maxMs, 0.95)
		require.True(t, ok)
		require.InDelta(t, 2000.0, lo, 1e-6)
		require.InDelta(t, 2999.0, hi, 1e-6)
		require.GreaterOrEqual(t, est, lo)
		require.LessOrEqual(t, est, hi)
	})

	t.Run("cross-bucket PERCENTILE_CONT interpolation contains exact value", func(t *testing.T) {
		// 19 samples at 1999ms ([1500, 2000)) + 1 sample at 4500ms ([4000, 5000)).
		// Exact PERCENTILE_CONT(0.95) = 0.95*1999 + 0.05*4500 = 2124.05 > 2000.
		samples := make([]int64, 0, 20)
		for i := 0; i < 19; i++ {
			samples = append(samples, 1999)
		}
		samples = append(samples, 4500)

		h, maxMs := buildHist(samples)
		exact := exactPercentileCont(samples, 0.95)
		est, lo, hi, ok := opsTraffic1mHistPercentileWithBounds(h, &maxMs, 0.95)
		require.True(t, ok)
		require.InDelta(t, 1625.0, lo, 1e-6)
		require.InDelta(t, 2125.0, hi, 1e-6)
		require.GreaterOrEqual(t, exact, lo)
		require.LessOrEqual(t, exact, hi)
		require.GreaterOrEqual(t, est, lo)
		require.LessOrEqual(t, est, hi)
	})

	t.Run("exact containment across diverse sample distributions", func(t *testing.T) {
		cases := [][]int64{
			{0},
			{2000, 2000, 2000},
			{10, 60},
			{10, 49, 50, 99, 100, 1999, 2000, 2999, 4500, 650000},
			{1500, 1500, 1500, 1500, 1500, 1500, 1500, 1500, 1500, 5000},
		}
		for _, samples := range cases {
			h, maxMs := buildHist(samples)
			for _, q := range []float64{0.50, 0.90, 0.95, 0.99} {
				exact := exactPercentileCont(samples, q)
				est, lo, hi, ok := opsTraffic1mHistPercentileWithBounds(h, &maxMs, q)
				require.True(t, ok)
				require.LessOrEqual(t, lo, exact+1e-9)
				require.GreaterOrEqual(t, hi, exact-1e-9)
				require.LessOrEqual(t, lo, est+1e-9)
				require.GreaterOrEqual(t, hi, est-1e-9)
			}
		}
	})

	t.Run("top +Inf bucket upper bound is +Inf when maxMs is nil", func(t *testing.T) {
		var h [opsTraffic1mHistBucketCount]int64
		h[opsTraffic1mHistBucketCount-1] = 10
		est, lo, hi, ok := opsTraffic1mHistPercentileWithBounds(h, nil, 0.95)
		require.True(t, ok)
		require.InDelta(t, 600000.0, lo, 1e-6)
		require.True(t, math.IsInf(hi, 1))
		require.InDelta(t, 600000.0, est, 1e-6)
	})
}

type rawLatencyTimeoutTestConnector struct {
	mu            sync.Mutex
	latencyHook   func(ctx context.Context) error
	sawDeadline   bool
	remaining     time.Duration
	start         time.Time
	end           time.Time
	coveredEnd    time.Time
	txBeginCount  int
	txRollbackCnt int
	lastTxOpts    driver.TxOptions
	queryInTx     []bool
	execStmts     []string
	peakQueries   int
}

func (c *rawLatencyTimeoutTestConnector) Connect(context.Context) (driver.Conn, error) {
	return &rawLatencyTimeoutTestConn{parent: c}, nil
}

func (c *rawLatencyTimeoutTestConnector) Driver() driver.Driver { return nil }

type rawLatencyTimeoutTestConn struct {
	parent  *rawLatencyTimeoutTestConnector
	inTx    bool
	aborted bool
}

type rawLatencyTimeoutTestTx struct {
	conn *rawLatencyTimeoutTestConn
}

func (tx *rawLatencyTimeoutTestTx) Commit() error {
	tx.conn.inTx = false
	tx.conn.aborted = false
	return nil
}

func (tx *rawLatencyTimeoutTestTx) Rollback() error {
	tx.conn.inTx = false
	tx.conn.aborted = false
	tx.conn.parent.mu.Lock()
	tx.conn.parent.txRollbackCnt++
	tx.conn.parent.mu.Unlock()
	return nil
}

func (c *rawLatencyTimeoutTestConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("not implemented")
}
func (c *rawLatencyTimeoutTestConn) Close() error { return nil }
func (c *rawLatencyTimeoutTestConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}
func (c *rawLatencyTimeoutTestConn) BeginTx(_ context.Context, opts driver.TxOptions) (driver.Tx, error) {
	c.inTx = true
	c.aborted = false
	c.parent.mu.Lock()
	c.parent.txBeginCount++
	c.parent.lastTxOpts = opts
	c.parent.mu.Unlock()
	return &rawLatencyTimeoutTestTx{conn: c}, nil
}

func (c *rawLatencyTimeoutTestConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.parent.mu.Lock()
	c.parent.execStmts = append(c.parent.execStmts, query)
	c.parent.mu.Unlock()
	switch {
	case strings.HasPrefix(query, "ROLLBACK TO SAVEPOINT "):
		c.aborted = false
	case c.aborted:
		return nil, &pq.Error{Code: "25P02", Message: "current transaction is aborted"}
	}
	return driver.RowsAffected(0), nil
}

func (c *rawLatencyTimeoutTestConn) QueryContext(ctx context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if c.aborted {
		return nil, &pq.Error{Code: "25P02", Message: "current transaction is aborted"}
	}
	c.parent.mu.Lock()
	c.parent.queryInTx = append(c.parent.queryInTx, c.inTx)
	c.parent.mu.Unlock()
	switch {
	case strings.Contains(query, "covered_minutes"):
		coveredMins := int64(c.parent.coveredEnd.Sub(c.parent.start) / time.Minute)
		return &staticDriverRows{
			cols: []string{"covered_minutes", "max_bucket_start"},
			data: [][]driver.Value{{coveredMins, c.parent.coveredEnd.Add(-time.Minute)}},
		}, nil
	case strings.Contains(query, "FROM ops_traffic_metrics_1m"):
		hist := make([]int64, opsTraffic1mHistBucketCount)
		hist[1] = 60
		histVal, err := pq.Array(hist).Value()
		if err != nil {
			return nil, err
		}
		return &staticDriverRows{
			cols: []string{
				"bucket_start", "success_count", "token_consumed",
				"error_count_total", "business_limited_count", "error_count_sla",
				"upstream_error_count_excl_429_529", "upstream_429_count", "upstream_529_count",
				"duration_sample_count", "duration_sum_ms", "duration_max_ms", "duration_hist",
				"ttft_sample_count", "ttft_sum_ms", "ttft_max_ms", "ttft_hist",
			},
			data: [][]driver.Value{{
				c.parent.start, int64(60), int64(6000),
				int64(0), int64(0), int64(0),
				int64(0), int64(0), int64(0),
				int64(60), int64(4800), int64(95), histVal,
				int64(60), int64(2400), int64(50), histVal,
			}},
		}, nil
	case strings.Contains(query, "duration_sample_count"):
		dl, ok := ctx.Deadline()
		c.parent.mu.Lock()
		c.parent.sawDeadline = ok
		if ok {
			c.parent.remaining = time.Until(dl)
		}
		hook := c.parent.latencyHook
		c.parent.mu.Unlock()
		if hook != nil {
			if err := hook(ctx); err != nil {
				c.aborted = true
				return nil, err
			}
		}
		return nil, errors.New("unexpected success")
	case strings.Contains(query, "WITH usage_buckets AS"):
		c.parent.mu.Lock()
		c.parent.peakQueries++
		c.parent.mu.Unlock()
		return &staticDriverRows{
			cols: []string{"max_req_per_min", "max_tokens_per_min"},
			data: [][]driver.Value{{int64(240), int64(24000)}},
		}, nil
	case strings.Contains(query, "FROM ops_error_logs"):
		if strings.Contains(query, "is_business_limited") {
			return &staticDriverRows{
				cols: []string{"error_total", "business_limited", "error_sla", "upstream_excl", "upstream_429", "upstream_529"},
				data: [][]driver.Value{{int64(2), int64(0), int64(2), int64(1), int64(0), int64(0)}},
			}, nil
		}
		return &staticDriverRows{
			cols: []string{"cnt"},
			data: [][]driver.Value{{int64(0)}},
		}, nil
	case strings.Contains(query, "FROM usage_logs"):
		return &staticDriverRows{
			cols: []string{"success_count", "token_consumed"},
			data: [][]driver.Value{{int64(30), int64(3000)}},
		}, nil
	default:
		return nil, errors.New("unexpected query: " + query)
	}
}

type staticDriverRows struct {
	cols []string
	data [][]driver.Value
	idx  int
}

func (r *staticDriverRows) Columns() []string { return r.cols }
func (r *staticDriverRows) Close() error      { return nil }
func (r *staticDriverRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.idx])
	r.idx++
	return nil
}

func TestOpsTraffic1mDashboardOverviewRawLatencyTimeoutDegrades(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	end := start.Add(5 * time.Minute)
	coveredEnd := end.Add(-time.Minute)

	t.Run("enforces SET LOCAL statement_timeout inside savepoint without child context deadline and degrades on 57014 statement timeout", func(t *testing.T) {
		conn := &rawLatencyTimeoutTestConnector{
			start:      start,
			end:        end,
			coveredEnd: coveredEnd,
			latencyHook: func(ctx context.Context) error {
				return &pq.Error{Code: "57014", Message: "canceling statement due to statement timeout"}
			},
		}
		db := sql.OpenDB(conn)
		t.Cleanup(func() { _ = db.Close() })

		repo := &opsRepository{db: db}
		overview, err := repo.GetDashboardOverview(context.Background(), &service.OpsDashboardFilter{
			StartTime: start,
			EndTime:   end,
			QueryMode: service.OpsQueryModeAuto,
		})
		require.NoError(t, err)
		require.False(t, conn.sawDeadline, "snapshot tx must use SET LOCAL statement_timeout rather than child context.WithTimeout to avoid poisoning the connection")
		require.Contains(t, conn.execStmts, "SAVEPOINT ops_overview_optional")
		require.Contains(t, conn.execStmts, "SET LOCAL statement_timeout = '2000ms'")
		require.Contains(t, conn.execStmts, "ROLLBACK TO SAVEPOINT ops_overview_optional")
		require.Contains(t, conn.execStmts, "RELEASE SAVEPOINT ops_overview_optional")
		// Rollup (60) + raw tail (30) counts and tokens are preserved despite tail latency timeout.
		require.Equal(t, int64(90), overview.SuccessCount)
		require.Equal(t, int64(2), overview.ErrorCountTotal)
		require.Equal(t, int64(9000), overview.TokenConsumed)
		// Rollup latency percentiles are preserved.
		require.NotNil(t, overview.Duration.Max)
		require.Equal(t, 95, *overview.Duration.Max)
		require.Equal(t, 1, conn.txBeginCount)
		require.Equal(t, 1, conn.txRollbackCnt)
		require.Equal(t, driver.IsolationLevel(sql.LevelRepeatableRead), conn.lastTxOpts.Isolation)
		require.True(t, conn.lastTxOpts.ReadOnly)
		require.NotEmpty(t, conn.queryInTx)
		for _, inTx := range conn.queryInTx {
			require.True(t, inTx, "coverage, rollup, and raw edge queries must share one REPEATABLE READ snapshot tx")
		}
	})

	t.Run("returns non-timeout DB errors instead of silently degrading", func(t *testing.T) {
		dbErr := errors.New("relation usage_logs corrupted")
		conn := &rawLatencyTimeoutTestConnector{
			start:      start,
			end:        end,
			coveredEnd: coveredEnd,
			latencyHook: func(ctx context.Context) error {
				return dbErr
			},
		}
		db := sql.OpenDB(conn)
		t.Cleanup(func() { _ = db.Close() })

		repo := &opsRepository{db: db}
		_, err := repo.GetDashboardOverview(context.Background(), &service.OpsDashboardFilter{
			StartTime: start,
			EndTime:   end,
			QueryMode: service.OpsQueryModeAuto,
		})
		require.ErrorIs(t, err, dbErr)
	})

	t.Run("returns parent cancellation and non-timeout SQLSTATE 57014 errors", func(t *testing.T) {
		pq57014 := &pq.Error{Code: "57014", Message: "canceling statement due to user request"}
		conn := &rawLatencyTimeoutTestConnector{
			start:      start,
			end:        end,
			coveredEnd: coveredEnd,
			latencyHook: func(ctx context.Context) error {
				return pq57014
			},
		}
		db := sql.OpenDB(conn)
		t.Cleanup(func() { _ = db.Close() })

		repo := &opsRepository{db: db}
		_, err := repo.GetDashboardOverview(context.Background(), &service.OpsDashboardFilter{
			StartTime: start,
			EndTime:   end,
			QueryMode: service.OpsQueryModeAuto,
		})
		require.ErrorContains(t, err, "canceling statement")
	})

	t.Run("savepoint rollback on multi-minute raw latency 57014 statement timeout lets peak query succeed in same snapshot tx", func(t *testing.T) {
		conn := &rawLatencyTimeoutTestConnector{
			start:      start,
			end:        end,
			coveredEnd: end.Add(-2 * time.Minute), // 2-minute raw tail => multiMinute=true
			latencyHook: func(ctx context.Context) error {
				return &pq.Error{Code: "57014", Message: "canceling statement due to statement timeout"}
			},
		}
		db := sql.OpenDB(conn)
		t.Cleanup(func() { _ = db.Close() })

		repo := &opsRepository{db: db}
		overview, err := repo.GetDashboardOverview(context.Background(), &service.OpsDashboardFilter{
			StartTime: start,
			EndTime:   end,
			QueryMode: service.OpsQueryModeAuto,
		})
		require.NoError(t, err)
		require.False(t, conn.sawDeadline, "must not attach child context.WithTimeout inside snapshot tx")
		require.Equal(t, 1, conn.peakQueries, "peak query must still run after savepoint rollback of timed-out latency query")
		require.InDelta(t, 4.0, overview.QPS.Peak, 1e-6)
		require.InDelta(t, 400.0, overview.TPS.Peak, 1e-6)
		require.Contains(t, conn.execStmts, "SAVEPOINT ops_overview_optional")
		require.Contains(t, conn.execStmts, "SET LOCAL statement_timeout = '2000ms'")
		require.Contains(t, conn.execStmts, "ROLLBACK TO SAVEPOINT ops_overview_optional")
		require.Contains(t, conn.execStmts, "SET LOCAL statement_timeout = '1500ms'")
		require.Contains(t, conn.execStmts, "SET LOCAL statement_timeout = DEFAULT")
		require.Contains(t, conn.execStmts, "RELEASE SAVEPOINT ops_overview_optional")
		require.Equal(t, 1, conn.txBeginCount)
		require.Equal(t, 1, conn.txRollbackCnt)
		for _, inTx := range conn.queryInTx {
			require.True(t, inTx)
		}
	})
}

func TestOpsTraffic1mCleanupInvalidationTriggersBillingAnomalyRawFallback(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	start := time.Date(2026, 12, 5, 10, 5, 0, 0, time.UTC)
	end := start.Add(5 * time.Minute)
	prevStart := start.Add(-5 * time.Minute)
	deletedAt := time.Date(2026, 12, 5, 10, 2, 30, 0, time.UTC)
	affectedBucket := time.Date(2026, 12, 5, 10, 2, 0, 0, time.UTC)

	// Step 1: usage cleanup deletes a row at 10:02:30Z and atomically deletes
	// ops_traffic_metrics_1m bucket 10:02:00Z inside the same transaction.
	cleanupRepo := &usageCleanupRepository{sql: db}
	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)DELETE FROM usage_logs.*RETURNING created_at`).
		WithArgs(prevStart, end, 100).
		WillReturnRows(sqlmock.NewRows([]string{"created_at"}).AddRow(deletedAt))
	mock.ExpectExec(regexp.QuoteMeta(opsTraffic1mAdvisoryLockSQL)).
		WithArgs(opsTraffic1mAdvisoryLockKey).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`SAVEPOINT ops_traffic_1m_invalidate`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DELETE FROM ops_traffic_metrics_1m\s+WHERE bucket_start = ANY\(\$1::timestamptz\[\]\)`).
		WithArgs(pq.Array([]time.Time{affectedBucket})).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectExec(`RELEASE SAVEPOINT ops_traffic_1m_invalidate`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`SAVEPOINT dashboard_hourly_coverage_invalidate`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DELETE FROM usage_dashboard_hourly_dimension_coverage\s+WHERE bucket_start = ANY\(\$1::timestamptz\[\]\)`).
		WithArgs(pq.Array([]time.Time{floorLocalHour(deletedAt)})).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`RELEASE SAVEPOINT dashboard_hourly_coverage_invalidate`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	deleted, err := cleanupRepo.DeleteUsageLogsBatch(context.Background(), service.UsageCleanupFilters{
		StartTime: prevStart,
		EndTime:   end,
	}, 100)
	require.NoError(t, err)
	require.Equal(t, int64(1), deleted)

	// Step 2: GetBillingAnomalySnapshot checks ops_traffic_metrics_1m coverage
	// across [prevStart=10:00, end=10:10), sees a gap (9 covered minutes instead
	// of 10), rejects the gapped rollup, and falls back to raw usage_logs with
	// transaction-local enable_indexonlyscan=off inside a read-only snapshot.
	opsRepo := &opsRepository{db: db}
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
		WithArgs(prevStart, end).
		WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
			AddRow(int64(9), end.Add(-time.Minute)))
	mock.ExpectRollback()
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT set_config\('enable_indexonlyscan', 'off', true\)`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("off"))
	mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE created_at >= \$3 AND created_at < \$2`).
		WithArgs(start, end, prevStart).
		WillReturnRows(sqlmock.NewRows([]string{
			"metered_requests", "zero_cost_requests", "window_cost",
			"previous_window_cost", "previous_zero_cost_requests",
		}).AddRow(int64(120), int64(1), 6.0, 4.5, int64(0)))
	mock.ExpectRollback()
	mock.ExpectQuery(`FROM users`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery(`FROM billing_balance_settlements`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))

	snap, err := opsRepo.GetBillingAnomalySnapshot(context.Background(), start, end)
	require.NoError(t, err)
	require.Equal(t, int64(120), snap.MeteredRequests)
	require.Equal(t, int64(1), snap.ZeroCostRequests)
	require.InDelta(t, 6.0, snap.WindowCostUSD, 1e-9)
	require.InDelta(t, 4.5, snap.PreviousWindowCostUSD, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

type opsSnapshotProbeConnector struct {
	mu        sync.Mutex
	txOpts    []driver.TxOptions
	rollbacks int
	queriesIn []bool
	handler   func(query string) (driver.Rows, error)
}

func (c *opsSnapshotProbeConnector) Connect(context.Context) (driver.Conn, error) {
	return &opsSnapshotProbeConn{parent: c}, nil
}

func (c *opsSnapshotProbeConnector) Driver() driver.Driver { return nil }

type opsSnapshotProbeConn struct {
	parent *opsSnapshotProbeConnector
	inTx   bool
}

type opsSnapshotProbeTx struct{ conn *opsSnapshotProbeConn }

func (tx *opsSnapshotProbeTx) Commit() error {
	tx.conn.inTx = false
	return nil
}

func (tx *opsSnapshotProbeTx) Rollback() error {
	tx.conn.inTx = false
	tx.conn.parent.mu.Lock()
	tx.conn.parent.rollbacks++
	tx.conn.parent.mu.Unlock()
	return nil
}

func (c *opsSnapshotProbeConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("not implemented")
}
func (c *opsSnapshotProbeConn) Close() error { return nil }
func (c *opsSnapshotProbeConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}
func (c *opsSnapshotProbeConn) BeginTx(_ context.Context, opts driver.TxOptions) (driver.Tx, error) {
	c.inTx = true
	c.parent.mu.Lock()
	c.parent.txOpts = append(c.parent.txOpts, opts)
	c.parent.mu.Unlock()
	return &opsSnapshotProbeTx{conn: c}, nil
}
func (c *opsSnapshotProbeConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.parent.mu.Lock()
	c.parent.queriesIn = append(c.parent.queriesIn, c.inTx)
	c.parent.mu.Unlock()
	return c.parent.handler(query)
}

func TestOpsTraffic1mReadPathsEnforceRepeatableReadReadOnlySnapshot(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	end := start.Add(5 * time.Minute)
	hist := make([]int64, opsTraffic1mHistBucketCount)
	hist[1] = 10
	histVal, err := pq.Array(hist).Value()
	require.NoError(t, err)

	newRepo := func(t *testing.T, handler func(query string) (driver.Rows, error)) (*opsRepository, *opsSnapshotProbeConnector) {
		t.Helper()
		conn := &opsSnapshotProbeConnector{handler: handler}
		db := sql.OpenDB(conn)
		t.Cleanup(func() { _ = db.Close() })
		return &opsRepository{db: db}, conn
	}

	assertSingleRepeatableReadTx := func(t *testing.T, conn *opsSnapshotProbeConnector, minQueries int, allowOutsideTail int) {
		t.Helper()
		require.Len(t, conn.txOpts, 1, "must open exactly one snapshot tx")
		require.Equal(t, driver.IsolationLevel(sql.LevelRepeatableRead), conn.txOpts[0].Isolation)
		require.True(t, conn.txOpts[0].ReadOnly)
		require.Equal(t, 1, conn.rollbacks)
		require.GreaterOrEqual(t, len(conn.queriesIn), minQueries)
		inTxCount := 0
		for _, v := range conn.queriesIn {
			if v {
				inTxCount++
			}
		}
		require.Equal(t, len(conn.queriesIn)-allowOutsideTail, inTxCount)
	}

	t.Run("GetBillingAnomalySnapshot reads coverage + rollup + raw tail in one REPEATABLE READ tx", func(t *testing.T) {
		repo, conn := newRepo(t, func(q string) (driver.Rows, error) {
			switch {
			case strings.Contains(q, "covered_minutes"):
				return &staticDriverRows{cols: []string{"c", "m"}, data: [][]driver.Value{{int64(9), end.Add(-2 * time.Minute)}}}, nil
			case strings.Contains(q, "set_config"):
				return &staticDriverRows{cols: []string{"set_config"}, data: [][]driver.Value{{"off"}}}, nil
			case strings.Contains(q, "FROM ops_traffic_metrics_1m"):
				return &staticDriverRows{cols: []string{"m", "z", "wc", "pwc", "pwz"}, data: [][]driver.Value{{int64(10), int64(0), 1.5, 1.0, int64(0)}}}, nil
			case strings.Contains(q, "FROM usage_logs"):
				return &staticDriverRows{cols: []string{"m", "z", "wc"}, data: [][]driver.Value{{int64(2), int64(0), 0.5}}}, nil
			default:
				return &staticDriverRows{cols: []string{"cnt"}, data: [][]driver.Value{{int64(0)}}}, nil
			}
		})
		snap, err := repo.GetBillingAnomalySnapshot(context.Background(), start, end)
		require.NoError(t, err)
		require.Equal(t, int64(12), snap.MeteredRequests)
		// 4 queries inside snapshot tx (coverage + rollup + set_config + raw tail) + 2 stock queries outside tx.
		assertSingleRepeatableReadTx(t, conn, 6, 2)
	})

	t.Run("GetLatencyPercentiles, GetLatencyHistogram, GetWindowStats, CountErrorLogs5xxBySource, GetRealtimeTrafficSummary, GetThroughputTrend, GetErrorTrend", func(t *testing.T) {
		coveredEnd := end.Add(-time.Minute)
		cases := []struct {
			name string
			run  func(r *opsRepository) error
		}{
			{
				name: "GetLatencyPercentiles",
				run: func(r *opsRepository) error {
					_, err := r.GetLatencyPercentiles(context.Background(), &service.OpsDashboardFilter{QueryMode: service.OpsQueryModeAuto}, start, end)
					return err
				},
			},
			{
				name: "GetLatencyHistogram",
				run: func(r *opsRepository) error {
					_, err := r.GetLatencyHistogram(context.Background(), &service.OpsDashboardFilter{StartTime: start, EndTime: end, QueryMode: service.OpsQueryModeAuto})
					return err
				},
			},
			{
				name: "GetWindowStats",
				run: func(r *opsRepository) error {
					_, err := r.GetWindowStats(context.Background(), &service.OpsDashboardFilter{StartTime: start, EndTime: end, QueryMode: service.OpsQueryModeAuto})
					return err
				},
			},
			{
				name: "CountErrorLogs5xxBySource",
				run: func(r *opsRepository) error {
					_, err := r.CountErrorLogs5xxBySource(context.Background(), start, end, 300, "", nil)
					return err
				},
			},
			{
				name: "GetRealtimeTrafficSummary",
				run: func(r *opsRepository) error {
					_, err := r.GetRealtimeTrafficSummary(context.Background(), &service.OpsDashboardFilter{StartTime: start, EndTime: end, QueryMode: service.OpsQueryModeAuto})
					return err
				},
			},
			{
				name: "GetThroughputTrend",
				run: func(r *opsRepository) error {
					_, err := r.GetThroughputTrend(context.Background(), &service.OpsDashboardFilter{StartTime: start, EndTime: end, QueryMode: service.OpsQueryModeAuto}, 60)
					return err
				},
			},
			{
				name: "GetErrorTrend",
				run: func(r *opsRepository) error {
					_, err := r.GetErrorTrend(context.Background(), &service.OpsDashboardFilter{StartTime: start, EndTime: end, QueryMode: service.OpsQueryModeAuto}, 60)
					return err
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				repo, conn := newRepo(t, func(q string) (driver.Rows, error) {
					switch {
					case strings.Contains(q, "covered_minutes"):
						return &staticDriverRows{cols: []string{"c", "m"}, data: [][]driver.Value{{int64(4), coveredEnd.Add(-time.Minute)}}}, nil
					case strings.Contains(q, "SELECT duration_hist"):
						return &staticDriverRows{cols: []string{"duration_hist"}, data: [][]driver.Value{{histVal}}}, nil
					case strings.Contains(q, "duration_sample_count"):
						return &staticDriverRows{
							cols: []string{"dc", "ds", "dm", "dh", "tc", "ts", "tm", "th"},
							data: [][]driver.Value{{int64(10), int64(800), int64(90), histVal, int64(10), int64(400), int64(50), histVal}},
						}, nil
					case strings.Contains(q, "upstream_5xx"):
						return &staticDriverRows{cols: []string{"idx", "u", "g"}, data: [][]driver.Value{{int64(0), int64(1), int64(0)}}}, nil
					case strings.Contains(q, "last_min_requests"):
						return &staticDriverRows{cols: []string{"s", "e", "t", "pr", "pt", "lr", "lt"}, data: [][]driver.Value{{int64(10), int64(0), int64(100), int64(5), int64(50), int64(5), int64(50)}}}, nil
					case strings.Contains(q, "account_switch_count") || strings.Contains(q, "switch_count"):
						return &staticDriverRows{cols: []string{"b", "r", "t", "sw"}, data: [][]driver.Value{{start, int64(10), int64(100), int64(0)}}}, nil
					case strings.Contains(q, "WHERE scope = 1") || strings.Contains(q, "WITH usage_totals"):
						return &staticDriverRows{cols: []string{"p", "r", "t"}, data: [][]driver.Value{{"openai", int64(10), int64(100)}}}, nil
					case strings.Contains(q, "upstream_excl") && strings.Contains(q, "bucket"):
						return &staticDriverRows{cols: []string{"b", "et", "bl", "es", "ue", "u4", "u5"}, data: [][]driver.Value{{start, int64(1), int64(0), int64(1), int64(1), int64(0), int64(0)}}}, nil
					case strings.Contains(q, "upstream_excl"):
						return &staticDriverRows{cols: []string{"et", "bl", "es", "ue", "u4", "u5"}, data: [][]driver.Value{{int64(1), int64(0), int64(1), int64(1), int64(0), int64(0)}}}, nil
					case strings.Contains(q, "COALESCE(SUM(success_count), 0)::bigint") && strings.Contains(q, "error_count_total"):
						return &staticDriverRows{cols: []string{"s", "e", "t"}, data: [][]driver.Value{{int64(10), int64(1), int64(100)}}}, nil
					case strings.Contains(q, "peak_requests_per_min"):
						return &staticDriverRows{cols: []string{"s", "e", "t", "pr", "pt"}, data: [][]driver.Value{{int64(2), int64(0), int64(20), int64(2), int64(20)}}}, nil
					case strings.Contains(q, "AS ord"):
						return &staticDriverRows{cols: []string{"r", "c", "o"}, data: [][]driver.Value{{"0-100ms", int64(2), int64(1)}}}, nil
					default:
						return &staticDriverRows{cols: []string{"s", "t"}, data: [][]driver.Value{{int64(2), int64(20)}}}, nil
					}
				})
				require.NoError(t, tc.run(repo))
				assertSingleRepeatableReadTx(t, conn, 3, 0)
			})
		}
	})

	t.Run("OpsQueryModeRaw skips snapshot transaction", func(t *testing.T) {
		repo, conn := newRepo(t, func(q string) (driver.Rows, error) {
			return &staticDriverRows{cols: []string{"r", "c", "o"}, data: [][]driver.Value{{"0-100ms", int64(5), int64(1)}}}, nil
		})
		resp, err := repo.GetLatencyHistogram(context.Background(), &service.OpsDashboardFilter{
			StartTime: start,
			EndTime:   end,
			QueryMode: service.OpsQueryModeRaw,
		})
		require.NoError(t, err)
		require.Equal(t, int64(5), resp.TotalRequests)
		require.Empty(t, conn.txOpts)
		require.Zero(t, conn.rollbacks)
		require.Equal(t, []bool{false}, conn.queriesIn)
	})
}

func TestOpsRepositoryFindMissingMinuteBucketRanges(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 6, 11, 0, 0, 0, time.UTC)

	t.Run("full coverage skips gap scan", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(60), end.Add(-time.Minute)))

		repo := &opsRepository{db: db}
		gaps, err := repo.FindMissingMinuteBucketRanges(context.Background(), start, end, 8)
		require.NoError(t, err)
		require.Empty(t, gaps)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("gapped window returns contiguous ranges newest first", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
				AddRow(int64(57), end.Add(-time.Minute)))
		mock.ExpectQuery(regexp.QuoteMeta("WITH expected AS")).
			WithArgs(start, end, 8).
			WillReturnRows(sqlmock.NewRows([]string{"range_start", "range_end"}).
				AddRow(start.Add(40*time.Minute), start.Add(42*time.Minute)).
				AddRow(start.Add(10*time.Minute), start.Add(11*time.Minute)))

		repo := &opsRepository{db: db}
		gaps, err := repo.FindMissingMinuteBucketRanges(context.Background(), start, end, 8)
		require.NoError(t, err)
		require.Equal(t, []service.OpsMinuteBucketRange{
			{Start: start.Add(40 * time.Minute), End: start.Add(42 * time.Minute)},
			{Start: start.Add(10 * time.Minute), End: start.Add(11 * time.Minute)},
		}, gaps)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("missing relation 42P01 returns nil without error", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		mock.ExpectQuery(regexp.QuoteMeta("FROM ops_traffic_metrics_1m")).
			WithArgs(start, end).
			WillReturnError(&pq.Error{Code: "42P01", Message: `relation "ops_traffic_metrics_1m" does not exist`})

		repo := &opsRepository{db: db}
		gaps, err := repo.FindMissingMinuteBucketRanges(context.Background(), start, end, 8)
		require.NoError(t, err)
		require.Empty(t, gaps)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
