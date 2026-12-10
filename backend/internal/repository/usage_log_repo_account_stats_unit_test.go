//go:build unit

package repository

import (
	"context"
	"database/sql"
	"testing"
	"testing/fstest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// The admin account stats endpoint used to read usage_logs five times: the daily
// aggregate, a separate AVG(duration_ms), and one statement per breakdown. This
// asserts the shape that matters: one aggregate statement that already carries
// the duration sum, and one GROUPING SETS statement for all three breakdowns.
func TestGetAccountUsageStatsScansAggregateAndBreakdownOnceEach(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 30)

	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL statement_timeout = '4500ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)SELECT.*duration_sum.*duration_count.*FROM usage_logs.*GROUP BY created_at::date`).
		WithArgs(int64(7), start, end).
		WillReturnRows(sqlmock.NewRows([]string{
			"date", "requests", "tokens", "cost", "actual_cost", "user_cost", "duration_sum", "duration_count",
		}).
			AddRow("2026-11-01", int64(2), int64(300), 0.5, 0.4, 0.3, int64(2500), int64(2)).
			AddRow("2026-11-02", int64(1), int64(0), 0.0, 0.0, 0.0, int64(0), int64(0)))
	mock.ExpectQuery(`(?s)COALESCE\(SUM\(actual_cost\), 0\) AS actual_cost.*AS account_cost.*GROUP BY GROUPING SETS`).
		WithArgs(int64(7), start, end).
		WillReturnRows(sqlmock.NewRows([]string{
			"dim", "dim_key", "requests", "input_tokens", "output_tokens",
			"cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost", "actual_cost", "account_cost",
		}).
			AddRow(int64(1), "claude-sonnet", int64(2), int64(100), int64(200), int64(0), int64(0), int64(300), 0.5, 0.3, 0.4).
			AddRow(int64(2), "/v1/messages", int64(3), int64(100), int64(200), int64(0), int64(0), int64(300), 0.5, 0.3, 0.4).
			AddRow(int64(3), "/v1/responses", int64(3), int64(100), int64(200), int64(0), int64(0), int64(300), 0.5, 0.3, 0.4))
	mock.ExpectRollback()

	resp, err := repo.GetAccountUsageStats(context.Background(), 7, start, end)
	require.NoError(t, err)
	require.Len(t, resp.History, 2)
	require.Equal(t, int64(3), resp.Summary.TotalRequests)
	// 2500ms over 2 non-NULL durations: the NULL duration stays out of the
	// denominator exactly like AVG(duration_ms) did before the merge.
	require.Equal(t, 1250.0, resp.Summary.AvgDurationMs)
	require.Len(t, resp.Models, 1)
	require.InDelta(t, 0.3, resp.Models[0].ActualCost, 1e-9)
	require.InDelta(t, 0.4, resp.Models[0].AccountCost, 1e-9)
	require.Len(t, resp.Endpoints, 1)
	require.Equal(t, "/v1/messages", resp.Endpoints[0].Endpoint)
	require.InDelta(t, 0.3, resp.Endpoints[0].ActualCost, 1e-9)
	require.InDelta(t, 0.4, resp.Endpoints[0].AccountCost, 1e-9)
	require.Len(t, resp.UpstreamEndpoints, 1)
	require.InDelta(t, 0.3, resp.UpstreamEndpoints[0].ActualCost, 1e-9)
	require.InDelta(t, 0.4, resp.UpstreamEndpoints[0].AccountCost, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGetAccountUsageStatsReadsHourlyAndDimensionRollupsWithOpenTailMerge(t *testing.T) {
	origTZ := timezone.Name()
	require.NoError(t, timezone.Init("UTC"))
	t.Cleanup(func() { _ = timezone.Init(origTZ) })

	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.SetDashboardRollupReadEnabled(true)

	now := time.Date(2026, 12, 8, 10, 30, 0, 0, time.UTC)
	repo.clock = func() time.Time { return now }
	start := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	cutoff := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

	// 1. History snapshot tx: coverage check on account_daily_computed_at under short 800ms probe timeout
	//    -> raise to 4500ms -> usage_account_daily [Dec 6, Dec 8) + usage_account_hourly [Dec 8 00:00, 10:00) + raw tail [10:00, end)
	dec8Start := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL statement_timeout = '800ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark WHERE id = 1`).
		WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now.Add(-20 * time.Second)))
	mock.ExpectQuery(`SELECT COALESCE\(MIN\(bucket_start\), TIMESTAMPTZ 'epoch'\) FROM usage_dashboard_hourly_dimension_coverage WHERE account_daily_computed_at IS NOT NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(start))
	mock.ExpectQuery(`(?s)SELECT hours\.bucket_start.*account_daily_computed_at IS NOT NULL.*LIMIT \$3`).
		WithArgs(start, cutoff, defaultRollupMaxMissingHours+1).
		WillReturnRows(sqlmock.NewRows([]string{"bucket_start"}))
	mock.ExpectExec(`SET LOCAL statement_timeout = '4500ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)FROM usage_account_daily\s+WHERE account_id = \$1 AND bucket_date >= \$2::date AND bucket_date < \$3::date`).
		WithArgs(int64(7), "2026-12-06", "2026-12-08").
		WillReturnRows(sqlmock.NewRows([]string{
			"date", "requests", "tokens", "cost", "actual_cost", "user_cost", "duration_sum", "duration_count",
		}).
			AddRow("2026-12-07", int64(10), int64(1000), 1.5, 1.2, 1.8, int64(10000), int64(10)))
	mock.ExpectQuery(`(?s)FROM usage_account_hourly\s+WHERE account_id = \$1 AND bucket_start >= \$2 AND bucket_start < \$3`).
		WithArgs(int64(7), dec8Start, cutoff, "UTC").
		WillReturnRows(sqlmock.NewRows([]string{
			"date", "requests", "tokens", "cost", "actual_cost", "user_cost", "duration_sum", "duration_count",
		}).
			AddRow("2026-12-08", int64(4), int64(400), 0.6, 0.5, 0.7, int64(2000), int64(2)))
	mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE account_id = \$1 AND created_at >= \$2 AND created_at < \$3`).
		WithArgs(int64(7), cutoff, end, "UTC").
		WillReturnRows(sqlmock.NewRows([]string{
			"date", "requests", "tokens", "cost", "actual_cost", "user_cost", "duration_sum", "duration_count",
		}).
			AddRow("2026-12-08", int64(2), int64(250), 0.4, 0.3, 0.5, int64(1200), int64(2)))
	mock.ExpectRollback()

	// 2. Breakdown snapshot tx: coverage check under short 800ms probe timeout -> raise to 4500ms -> usage_account_hourly_dimensions -> raw tail [10:00, end)
	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL statement_timeout = '800ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark WHERE id = 1`).
		WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now.Add(-20 * time.Second)))
	mock.ExpectQuery(`SELECT COALESCE\(MIN\(bucket_start\), TIMESTAMPTZ 'epoch'\) FROM usage_dashboard_hourly_dimension_coverage WHERE account_dim_computed_at IS NOT NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(start))
	mock.ExpectQuery(`(?s)SELECT hours\.bucket_start.*account_dim_computed_at IS NOT NULL.*LIMIT \$3`).
		WithArgs(start, cutoff, defaultRollupMaxMissingHours+1).
		WillReturnRows(sqlmock.NewRows([]string{"bucket_start"}))
	mock.ExpectExec(`SET LOCAL statement_timeout = '4500ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)FROM usage_account_hourly_dimensions\s+WHERE account_id = \$1 AND bucket_start >= \$2 AND bucket_start < \$3`).
		WithArgs(int64(7), start, cutoff).
		WillReturnRows(sqlmock.NewRows([]string{
			"dimension_type", "dimension_key", "requests", "input_tokens", "output_tokens",
			"cache_creation_tokens", "cache_read_tokens", "cost", "actual_cost", "account_cost",
		}).
			AddRow("model", "claude-sonnet-4", int64(14), int64(800), int64(600), int64(0), int64(0), 2.1, 2.5, 1.7).
			AddRow("inbound_endpoint", "/v1/messages", int64(14), int64(800), int64(600), int64(0), int64(0), 2.1, 2.5, 1.7).
			AddRow("upstream_endpoint", "/v1/messages", int64(14), int64(800), int64(600), int64(0), int64(0), 2.1, 2.5, 1.7))
	mock.ExpectQuery(`(?s)GROUP BY GROUPING SETS`).
		WithArgs(int64(7), cutoff, end).
		WillReturnRows(sqlmock.NewRows([]string{
			"dim", "dim_key", "requests", "input_tokens", "output_tokens",
			"cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost", "actual_cost", "account_cost",
		}).
			AddRow(int64(1), "claude-sonnet-4", int64(2), int64(150), int64(100), int64(0), int64(0), int64(250), 0.4, 0.5, 0.3).
			AddRow(int64(2), "/v1/messages", int64(2), int64(150), int64(100), int64(0), int64(0), int64(250), 0.4, 0.5, 0.3).
			AddRow(int64(3), "/v1/messages", int64(2), int64(150), int64(100), int64(0), int64(0), int64(250), 0.4, 0.5, 0.3))
	mock.ExpectRollback()

	resp, err := repo.GetAccountUsageStats(context.Background(), 7, start, end)
	require.NoError(t, err)
	require.Len(t, resp.History, 2)
	require.Equal(t, "2026-12-07", resp.History[0].Date)
	require.Equal(t, "2026-12-08", resp.History[1].Date)
	require.Equal(t, int64(6), resp.History[1].Requests)
	require.Equal(t, int64(650), resp.History[1].Tokens)
	require.InDelta(t, 0.8, resp.History[1].ActualCost, 1e-9)
	require.InDelta(t, 1.2, resp.History[1].UserCost, 1e-9)
	require.Equal(t, int64(16), resp.Summary.TotalRequests)
	require.Equal(t, int64(1650), resp.Summary.TotalTokens)
	require.InDelta(t, 2.0, resp.Summary.TotalCost, 1e-9)
	require.InDelta(t, 3.0, resp.Summary.TotalUserCost, 1e-9)
	require.InDelta(t, 2.5, resp.Summary.TotalStandardCost, 1e-9)
	// (10000 + 2000 + 1200) / (10 + 2 + 2) = 13200 / 14
	require.InDelta(t, 13200.0/14.0, resp.Summary.AvgDurationMs, 1e-6)
	require.Len(t, resp.Models, 1)
	require.Equal(t, int64(16), resp.Models[0].Requests)
	require.Equal(t, int64(1650), resp.Models[0].TotalTokens)
	require.InDelta(t, 3.0, resp.Models[0].ActualCost, 1e-9)
	require.InDelta(t, 2.0, resp.Models[0].AccountCost, 1e-9)
	require.Len(t, resp.Endpoints, 1)
	require.Equal(t, int64(16), resp.Endpoints[0].Requests)
	require.Len(t, resp.UpstreamEndpoints, 1)
	require.Equal(t, int64(16), resp.UpstreamEndpoints[0].Requests)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGetAccountUsageStatsFallsBackCleanlyWhenAccountDimColumnMissing(t *testing.T) {
	origTZ := timezone.Name()
	require.NoError(t, timezone.Init("UTC"))
	t.Cleanup(func() { _ = timezone.Init(origTZ) })

	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.SetDashboardRollupReadEnabled(true)

	now := time.Date(2026, 12, 8, 10, 30, 0, 0, time.UTC)
	repo.clock = func() time.Time { return now }
	start := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

	// History: account_daily_computed_at missing (42703 pre-453) -> rolls back and falls back to usage_account_hourly
	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL statement_timeout = '800ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark WHERE id = 1`).
		WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now.Add(-10 * time.Second)))
	mock.ExpectQuery(`account_daily_computed_at IS NOT NULL`).
		WillReturnError(&pq.Error{Code: "42703", Message: "column account_daily_computed_at does not exist"})
	mock.ExpectRollback()

	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL statement_timeout = '800ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark WHERE id = 1`).
		WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now.Add(-10 * time.Second)))
	mock.ExpectQuery(`account_computed_at IS NOT NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(start))
	mock.ExpectQuery(`(?s)SELECT hours\.bucket_start.*account_computed_at IS NOT NULL.*LIMIT \$3`).
		WithArgs(start, end, defaultRollupMaxMissingHours+1).
		WillReturnRows(sqlmock.NewRows([]string{"bucket_start"}))
	mock.ExpectExec(`SET LOCAL statement_timeout = '4500ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`FROM usage_account_hourly`).
		WithArgs(int64(7), start, end, "UTC").
		WillReturnRows(sqlmock.NewRows([]string{
			"date", "requests", "tokens", "cost", "actual_cost", "user_cost", "duration_sum", "duration_count",
		}).AddRow("2026-12-07", int64(5), int64(500), 1.0, 0.8, 1.1, int64(5000), int64(5)))
	mock.ExpectRollback()

	// Breakdown coverage query gets 42703 undefined column under 800ms probe timeout -> snapshot tx rolls back cleanly, raw fallback tx runs
	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL statement_timeout = '800ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark WHERE id = 1`).
		WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now.Add(-10 * time.Second)))
	mock.ExpectQuery(`account_dim_computed_at IS NOT NULL`).
		WillReturnError(&pq.Error{Code: "42703", Message: "column account_dim_computed_at does not exist"})
	mock.ExpectRollback()

	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL statement_timeout = '4500ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)GROUP BY GROUPING SETS`).
		WithArgs(int64(7), start, end).
		WillReturnRows(sqlmock.NewRows([]string{
			"dim", "dim_key", "requests", "input_tokens", "output_tokens",
			"cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost", "actual_cost", "account_cost",
		}).AddRow(int64(1), "gpt-5", int64(5), int64(300), int64(200), int64(0), int64(0), int64(500), 1.0, 1.1, 0.8))
	mock.ExpectRollback()

	resp, err := repo.GetAccountUsageStats(context.Background(), 7, start, end)
	require.NoError(t, err)
	require.Equal(t, int64(5), resp.Summary.TotalRequests)
	require.Len(t, resp.Models, 1)
	require.Equal(t, "gpt-5", resp.Models[0].Model)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAccountFilteredModelTrendAndSummaryUseAccountRollups(t *testing.T) {
	origTZ := timezone.Name()
	require.NoError(t, timezone.Init("UTC"))
	t.Cleanup(func() { _ = timezone.Init(origTZ) })

	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.SetDashboardRollupReadEnabled(true)

	now := time.Date(2026, 12, 8, 10, 30, 0, 0, time.UTC)
	repo.clock = func() time.Time { return now }
	start := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

	// 1. GetModelStatsWithRollups (account-only, requested source, OmitAccountCost=true)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark WHERE id = 1`).
		WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now.Add(-15 * time.Second)))
	mock.ExpectQuery(`account_dim_computed_at IS NOT NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(start))
	mock.ExpectQuery(`(?s)SELECT hours\.bucket_start.*account_dim_computed_at IS NOT NULL.*LIMIT \$3`).
		WithArgs(start, end, defaultRollupMaxMissingHours+1).
		WillReturnRows(sqlmock.NewRows([]string{"bucket_start"}))
	mock.ExpectQuery(`(?s)FROM usage_account_hourly_dimensions.*dimension_type = \$4`).
		WithArgs(int64(42), start, end, "model").
		WillReturnRows(sqlmock.NewRows([]string{
			"dimension_key", "requests", "input_tokens", "output_tokens",
			"cache_creation_tokens", "cache_read_tokens", "cost", "actual_cost", "account_cost",
		}).AddRow("gemini-2.5-pro", int64(20), int64(1000), int64(500), int64(0), int64(0), 2.0, 2.4, 1.6))
	mock.ExpectRollback()

	models, covered, err := repo.GetModelStatsWithRollups(context.Background(), start, end, UsageLogFilters{
		AccountID:       42,
		OmitAccountCost: true,
	}, usagestats.ModelSourceRequested)
	require.NoError(t, err)
	require.True(t, covered)
	require.Len(t, models, 1)
	require.Equal(t, "gemini-2.5-pro", models[0].Model)
	require.Equal(t, int64(1500), models[0].TotalTokens)
	require.InDelta(t, 2.4, models[0].ActualCost, 1e-9)
	require.Zero(t, models[0].AccountCost, "OmitAccountCost must zero AccountCost")

	// 2. GetUsageTrendWithRollups (account-only)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark WHERE id = 1`).
		WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now.Add(-15 * time.Second)))
	mock.ExpectQuery(`account_computed_at IS NOT NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(start))
	mock.ExpectQuery(`(?s)SELECT hours\.bucket_start.*account_computed_at IS NOT NULL.*LIMIT \$3`).
		WithArgs(start, end, defaultRollupMaxMissingHours+1).
		WillReturnRows(sqlmock.NewRows([]string{"bucket_start"}))
	mock.ExpectQuery(`(?s)FROM usage_account_hourly\s+WHERE account_id = \$1`).
		WithArgs(int64(42), start, end).
		WillReturnRows(sqlmock.NewRows([]string{
			"bucket_start", "total_requests", "input_tokens", "output_tokens",
			"cache_creation_tokens", "cache_read_tokens", "total_cost", "actual_cost",
		}).AddRow(start, int64(8), int64(400), int64(200), int64(0), int64(0), 0.9, 1.1))
	mock.ExpectRollback()

	trend, covered, err := repo.GetUsageTrendWithRollups(context.Background(), start, end, "day", UsageLogFilters{
		AccountID: 42,
	})
	require.NoError(t, err)
	require.True(t, covered)
	require.Len(t, trend, 1)
	require.Equal(t, "2026-12-07", trend[0].Date)
	require.Equal(t, int64(8), trend[0].Requests)
	require.Equal(t, int64(600), trend[0].TotalTokens)

	// 3. GetStatsWithRollups (account-only StatsScopeSummary)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark WHERE id = 1`).
		WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now.Add(-15 * time.Second)))
	mock.ExpectQuery(`account_computed_at IS NOT NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(start))
	mock.ExpectQuery(`(?s)SELECT hours\.bucket_start.*account_computed_at IS NOT NULL.*LIMIT \$3`).
		WithArgs(start, end, defaultRollupMaxMissingHours+1).
		WillReturnRows(sqlmock.NewRows([]string{"bucket_start"}))
	mock.ExpectQuery(`(?s)FROM usage_account_hourly\s+WHERE account_id = \$1`).
		WithArgs(int64(42), start, end).
		WillReturnRows(sqlmock.NewRows([]string{
			"total_requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens",
			"total_cost", "actual_cost", "account_cost", "total_duration_ms", "duration_count",
		}).AddRow(int64(8), int64(400), int64(200), int64(0), int64(0), 0.9, 1.1, 0.7, int64(8000), int64(4)))
	mock.ExpectRollback()

	summary, covered, err := repo.GetStatsWithRollups(context.Background(), UsageLogFilters{
		AccountID:  42,
		StatsScope: usagestats.StatsScopeSummary,
		StartTime:  &start,
		EndTime:    &end,
	})
	require.NoError(t, err)
	require.True(t, covered)
	require.Equal(t, int64(8), summary.TotalRequests)
	require.InDelta(t, 1.1, summary.TotalActualCost, 1e-9)
	require.NotNil(t, summary.TotalAccountCost)
	require.InDelta(t, 0.7, *summary.TotalAccountCost, 1e-9)
	require.InDelta(t, 2000.0, summary.AverageDurationMs, 1e-6)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGetAccountUsageStatsCoverageProbeTimeoutFallsBackToRaw(t *testing.T) {
	origTZ := timezone.Name()
	require.NoError(t, timezone.Init("UTC"))
	t.Cleanup(func() { _ = timezone.Init(origTZ) })

	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.SetDashboardRollupReadEnabled(true)

	now := time.Date(2026, 12, 8, 10, 30, 0, 0, time.UTC)
	repo.clock = func() time.Time { return now }
	start := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

	// History coverage probe times out at 800ms -> rolls back snapshot tx immediately without trying secondary probe
	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL statement_timeout = '800ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark WHERE id = 1`).
		WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now.Add(-10 * time.Second)))
	mock.ExpectQuery(`account_daily_computed_at IS NOT NULL`).
		WillReturnError(&pq.Error{Code: "57014", Message: "canceling statement due to statement timeout"})
	mock.ExpectRollback()

	// Raw history fallback runs with the full 4500ms statement_timeout and remaining parent budget
	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL statement_timeout = '4500ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)FROM usage_logs.*GROUP BY created_at::date`).
		WithArgs(int64(7), start, end).
		WillReturnRows(sqlmock.NewRows([]string{
			"date", "requests", "tokens", "cost", "actual_cost", "user_cost", "duration_sum", "duration_count",
		}).AddRow("2026-12-07", int64(3), int64(300), 0.6, 0.5, 0.7, int64(3000), int64(3)))
	mock.ExpectRollback()

	// Breakdown coverage probe also times out -> raw breakdown fallback succeeds
	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL statement_timeout = '800ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark WHERE id = 1`).
		WillReturnError(&pq.Error{Code: "57014", Message: "canceling statement due to statement timeout"})
	mock.ExpectRollback()

	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL statement_timeout = '4500ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)GROUP BY GROUPING SETS`).
		WithArgs(int64(7), start, end).
		WillReturnRows(sqlmock.NewRows([]string{
			"dim", "dim_key", "requests", "input_tokens", "output_tokens",
			"cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost", "actual_cost", "account_cost",
		}).AddRow(int64(1), "claude-sonnet-4", int64(3), int64(180), int64(120), int64(0), int64(0), int64(300), 0.6, 0.7, 0.5))
	mock.ExpectRollback()

	resp, err := repo.GetAccountUsageStats(context.Background(), 7, start, end)
	require.NoError(t, err)
	require.Equal(t, int64(3), resp.Summary.TotalRequests)
	require.Len(t, resp.Models, 1)
	require.Equal(t, "claude-sonnet-4", resp.Models[0].Model)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestMigration433AccountCreatedIndexRepairsInvalidAndSupportsPartitionedLayout(t *testing.T) {
	t.Run("prepareNonTransactionalMigration drops invalid idx_usage_logs_account_created_at on non-partitioned usage_logs", func(t *testing.T) {
		db, mock := newSQLMock(t)
		mock.ExpectQuery(`FROM pg_partitioned_table pt`).
			WithArgs("usage_logs").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectQuery(`SELECT EXISTS`).
			WithArgs(usageLogsAccountCreatedIndex).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectExec(`DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_account_created_at`).
			WillReturnResult(sqlmock.NewResult(0, 0))

		require.NoError(t, prepareNonTransactionalMigration(context.Background(), db, usageLogsAccountCreatedIndexMigration))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("prepareNonTransactionalMigration skips concurrent parent drop on partitioned usage_logs", func(t *testing.T) {
		db, mock := newSQLMock(t)
		mock.ExpectQuery(`FROM pg_partitioned_table pt`).
			WithArgs("usage_logs").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))

		require.NoError(t, prepareNonTransactionalMigration(context.Background(), db, usageLogsAccountCreatedIndexMigration))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("applyPartitionedUsageLogsAccountCreatedIndex builds ON ONLY parent and concurrent missing child partitions", func(t *testing.T) {
		db, mock := newSQLMock(t)
		mock.ExpectQuery(`(?s)SELECT\s+c\.relname.*has_attached_index\s+FROM pg_inherits i`).
			WithArgs(usageLogsAccountCreatedIndex).
			WillReturnRows(sqlmock.NewRows([]string{"relname", "has_attached_index"}).
				AddRow("usage_logs_202610", true).
				AddRow("usage_logs_202611", false).
				AddRow("usage_logs_202612", false))
		mock.ExpectExec(`CREATE INDEX IF NOT EXISTS "idx_usage_logs_account_created_at" ON ONLY usage_logs \(account_id, created_at\)`).
			WillReturnResult(sqlmock.NewResult(0, 0))

		// First unattached partition has a leftover invalid index -> dropped before rebuild + attach.
		mock.ExpectQuery(`SELECT EXISTS`).
			WithArgs("idx_usage_logs_202611_account_created_at").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectExec(`DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_202611_account_created_at`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`CREATE INDEX CONCURRENTLY IF NOT EXISTS "idx_usage_logs_202611_account_created_at" ON "usage_logs_202611" \(account_id, created_at\)`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`ALTER INDEX "idx_usage_logs_account_created_at" ATTACH PARTITION "idx_usage_logs_202611_account_created_at"`).
			WillReturnResult(sqlmock.NewResult(0, 0))

		// Second unattached partition has no invalid index -> build concurrently + attach.
		mock.ExpectQuery(`SELECT EXISTS`).
			WithArgs("idx_usage_logs_202612_account_created_at").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectExec(`CREATE INDEX CONCURRENTLY IF NOT EXISTS "idx_usage_logs_202612_account_created_at" ON "usage_logs_202612" \(account_id, created_at\)`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`ALTER INDEX "idx_usage_logs_account_created_at" ATTACH PARTITION "idx_usage_logs_202612_account_created_at"`).
			WillReturnResult(sqlmock.NewResult(0, 0))

		require.NoError(t, applyPartitionedUsageLogsAccountCreatedIndex(context.Background(), db))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("applyPartitionedUsageLogsAccountCreatedIndex with zero partitions creates valid parent index without ON ONLY", func(t *testing.T) {
		db, mock := newSQLMock(t)
		mock.ExpectQuery(`(?s)SELECT\s+c\.relname.*has_attached_index\s+FROM pg_inherits i`).
			WithArgs(usageLogsAccountCreatedIndex).
			WillReturnRows(sqlmock.NewRows([]string{"relname", "has_attached_index"}))
		mock.ExpectQuery(`SELECT EXISTS`).
			WithArgs(usageLogsAccountCreatedIndex).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectExec(`DROP INDEX IF EXISTS "idx_usage_logs_account_created_at"`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`CREATE INDEX IF NOT EXISTS "idx_usage_logs_account_created_at" ON usage_logs \(account_id, created_at\)`).
			WillReturnResult(sqlmock.NewResult(0, 0))

		require.NoError(t, applyPartitionedUsageLogsAccountCreatedIndex(context.Background(), db))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("applyPartitionedUsageLogsAccountCreatedIndex is a no-op when all partitions already have valid attached indexes", func(t *testing.T) {
		db, mock := newSQLMock(t)
		mock.ExpectQuery(`(?s)SELECT\s+c\.relname.*has_attached_index\s+FROM pg_inherits i`).
			WithArgs(usageLogsAccountCreatedIndex).
			WillReturnRows(sqlmock.NewRows([]string{"relname", "has_attached_index"}).
				AddRow("usage_logs_202611", true).
				AddRow("usage_logs_202612", true))

		require.NoError(t, applyPartitionedUsageLogsAccountCreatedIndex(context.Background(), db))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("applyMigrationsFS runs partitioned path for migration 433 without executing CONCURRENTLY on parent", func(t *testing.T) {
		db, mock := newSQLMock(t)
		prepareMigrationsBootstrapExpectations(mock)
		mock.ExpectQuery(`SELECT checksum FROM schema_migrations WHERE filename = \$1`).
			WithArgs(usageLogsAccountCreatedIndexMigration).
			WillReturnError(sql.ErrNoRows)
		expectNonTransactionalTimeoutsDisabled(mock)
		// prepareNonTransactionalMigration checks partitioned -> returns nil
		mock.ExpectQuery(`FROM pg_partitioned_table pt`).
			WithArgs("usage_logs").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		// applyNonTransactionalMigration checks partitioned -> delegates to applyPartitionedUsageLogsAccountCreatedIndex
		mock.ExpectQuery(`FROM pg_partitioned_table pt`).
			WithArgs("usage_logs").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectQuery(`(?s)SELECT\s+c\.relname.*has_attached_index\s+FROM pg_inherits i`).
			WithArgs(usageLogsAccountCreatedIndex).
			WillReturnRows(sqlmock.NewRows([]string{"relname", "has_attached_index"}).
				AddRow("usage_logs_202612", false))
		mock.ExpectExec(`CREATE INDEX IF NOT EXISTS "idx_usage_logs_account_created_at" ON ONLY usage_logs \(account_id, created_at\)`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT EXISTS`).
			WithArgs("idx_usage_logs_202612_account_created_at").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectExec(`CREATE INDEX CONCURRENTLY IF NOT EXISTS "idx_usage_logs_202612_account_created_at" ON "usage_logs_202612" \(account_id, created_at\)`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`ALTER INDEX "idx_usage_logs_account_created_at" ATTACH PARTITION "idx_usage_logs_202612_account_created_at"`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		expectNonTransactionalTimeoutsReset(mock)
		mock.ExpectExec(`INSERT INTO schema_migrations \(filename, checksum\) VALUES \(\$1, \$2\)`).
			WithArgs(usageLogsAccountCreatedIndexMigration, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(`SELECT pg_advisory_unlock\(\$1\)`).
			WithArgs(migrationsAdvisoryLockID).
			WillReturnResult(sqlmock.NewResult(0, 1))

		fsys := fstest.MapFS{
			usageLogsAccountCreatedIndexMigration: &fstest.MapFile{
				Data: []byte("CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_usage_logs_account_created_at ON usage_logs (account_id, created_at);"),
			},
		}
		require.NoError(t, applyMigrationsFS(context.Background(), db, fsys))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
