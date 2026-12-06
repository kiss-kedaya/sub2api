package repository

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestWave7ParallelGuards(t *testing.T) {
	t.Parallel()

	require.False(t, canParallelizeWave7SQLDB(nil))
	require.False(t, canParallelizeWave7SQLExecutor(nil))

	mockDB, _ := newSQLMock(t)
	require.False(t, canParallelizeWave7SQLDB(mockDB))
	require.False(t, canParallelizeWave7SQLExecutor(mockDB))

	pgDB, err := sql.Open("postgres", "postgres://127.0.0.1:1/sub2api?sslmode=disable")
	require.NoError(t, err)
	t.Cleanup(func() { _ = pgDB.Close() })

	require.True(t, canParallelizeWave7SQLDB(pgDB))
	require.True(t, canParallelizeWave7SQLExecutor(pgDB))
	require.True(t, canParallelizeWave7StatsGate(nil, 2))
	require.False(t, canParallelizeWave7StatsGate(&usageStatsCache{gate: newUsageStatsGate(1, time.Second)}, 2))
	require.False(t, canParallelizeWave7StatsGate(&usageStatsCache{gate: newUsageStatsGate(4, 0)}, 2))
	require.True(t, canParallelizeWave7StatsGate(&usageStatsCache{gate: newUsageStatsGate(4, time.Second)}, 2))
}

func TestWave7GetDashboardStats_ParallelAllSevenQueries(t *testing.T) {
	t.Parallel()

	db, mock := newSQLMock(t)
	mock.MatchExpectationsInOrder(false)
	repo := newUsageLogRepositoryWithSQL(nil, db)

	mock.ExpectQuery(`FROM users`).
		WillReturnRows(sqlmock.NewRows([]string{"total_users", "today_new_users", "users_with_balance", "users_with_balance_total"}).
			AddRow(int64(500), int64(12), int64(300), 12345.6))
	mock.ExpectQuery(`FROM api_keys`).
		WillReturnRows(sqlmock.NewRows([]string{"total_api_keys", "active_api_keys"}).AddRow(int64(800), int64(600)))
	mock.ExpectQuery(`FROM accounts`).
		WillReturnRows(sqlmock.NewRows([]string{"total", "normal", "error", "rl", "ov"}).AddRow(int64(40), int64(35), int64(2), int64(1), int64(0)))
	mock.ExpectQuery(`COALESCE\(SUM\(total_requests\), 0\)`).
		WillReturnRows(sqlmock.NewRows([]string{"tr", "ti", "to", "tcc", "tcr", "tc", "ta", "tac", "td"}).
			AddRow(int64(10000), int64(1000), int64(2000), int64(100), int64(200), 50.0, 40.0, 35.0, int64(2000000)))
	mock.ExpectQuery(`FROM usage_dashboard_daily\s+WHERE bucket_date = \$1::date`).
		WillReturnRows(sqlmock.NewRows([]string{"tr", "ti", "to", "tcc", "tcr", "tc", "ta", "tac", "au"}).
			AddRow(int64(250), int64(50), int64(60), int64(5), int64(10), 2.5, 2.0, 1.8, int64(77)))
	mock.ExpectQuery(`FROM usage_dashboard_hourly\s+WHERE bucket_start = \$1`).
		WillReturnRows(sqlmock.NewRows([]string{"active_users"}).AddRow(int64(19)))
	mock.ExpectQuery(`FROM usage_logs\s+WHERE created_at >= \$1`).
		WillReturnRows(sqlmock.NewRows([]string{"request_count", "token_count"}).AddRow(int64(50), int64(5000)))

	stats, err := repo.getDashboardStatsWithMode(context.Background(), true)
	require.NoError(t, err)
	require.EqualValues(t, 500, stats.TotalUsers)
	require.EqualValues(t, 600, stats.ActiveAPIKeys)
	require.EqualValues(t, 35, stats.NormalAccounts)
	require.EqualValues(t, 10000, stats.TotalRequests)
	require.EqualValues(t, 3300, stats.TotalTokens)
	require.EqualValues(t, 250, stats.TodayRequests)
	require.EqualValues(t, 77, stats.ActiveUsers)
	require.EqualValues(t, 19, stats.HourlyActiveUsers)
	require.EqualValues(t, 10, stats.Rpm)
	require.EqualValues(t, 1000, stats.Tpm)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWave7GetUserDashboardStats_ParallelKeyCountsAndUsage(t *testing.T) {
	t.Parallel()

	db, mock := newSQLMock(t)
	mock.MatchExpectationsInOrder(false)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	userID := int64(42)

	mock.ExpectQuery(`SELECT COUNT\(\*\), COUNT\(\*\) FILTER \(WHERE status = \$2\) FROM api_keys WHERE user_id = \$1 AND deleted_at IS NULL`).
		WithArgs(userID, service.StatusActive).
		WillReturnRows(sqlmock.NewRows([]string{"total", "active"}).AddRow(int64(5), int64(3)))
	mock.ExpectQuery(`FROM usage_dashboard_hourly_users`).
		WithArgs(userID, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{
			"hourly_rows", "total_requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens",
			"total_cost", "actual_cost", "total_duration_ms", "duration_count",
			"today_requests", "today_input_tokens", "today_output_tokens", "today_cache_creation_tokens", "today_cache_read_tokens",
			"today_cost", "today_actual_cost",
		}).AddRow(int64(2), int64(20), int64(100), int64(200), int64(0), int64(0), 2.0, 1.8, int64(400), int64(20),
			int64(5), int64(25), int64(50), int64(0), int64(0), 0.5, 0.4))
	mock.ExpectQuery(`FROM usage_logs\s+WHERE user_id = \$1 AND created_at >= \$2`).
		WithArgs(userID, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{
			"c", "in", "out", "cc", "cr", "cost", "actual", "dur", "dur_n",
			"today_c", "today_in", "today_out", "today_cc", "today_cr", "today_cost", "today_actual",
		}).AddRow(int64(2), int64(10), int64(20), int64(0), int64(0), 0.2, 0.2, int64(40), int64(2),
			int64(2), int64(10), int64(20), int64(0), int64(0), 0.2, 0.2))
	mock.ExpectQuery(`FROM usage_logs\s+WHERE created_at >= \$1 AND user_id = \$2`).
		WithArgs(sqlmock.AnyArg(), userID).
		WillReturnRows(sqlmock.NewRows([]string{"request_count", "token_count"}).AddRow(int64(15), int64(150)))
	mock.ExpectQuery(`FROM usage_logs ul`).
		WithArgs(userID, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{
			"platform", "total_requests", "total_tokens", "total_actual_cost", "today_requests", "today_tokens", "today_actual_cost",
		}).AddRow("openai", int64(22), int64(330), 2.0, int64(7), int64(105), 0.6))

	stats, err := repo.getUserDashboardStatsWithMode(context.Background(), userID, true)
	require.NoError(t, err)
	require.EqualValues(t, 5, stats.TotalAPIKeys)
	require.EqualValues(t, 3, stats.ActiveAPIKeys)
	require.EqualValues(t, 22, stats.TotalRequests)
	require.EqualValues(t, 3, stats.Rpm)
	require.Len(t, stats.ByPlatform, 1)
	require.Equal(t, "openai", stats.ByPlatform[0].Platform)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWave7OpsThroughputTrend_ParallelMainAndPlatformBreakdown(t *testing.T) {
	t.Parallel()

	db, mock := newSQLMock(t)
	mock.MatchExpectationsInOrder(false)
	repo := &opsRepository{db: db}

	start := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC)
	end := start.Add(2 * time.Minute)
	filter := &service.OpsDashboardFilter{StartTime: start, EndTime: end, QueryMode: service.OpsQueryModeRaw}

	mock.ExpectQuery(`WITH usage_buckets AS`).
		WillReturnRows(sqlmock.NewRows([]string{"bucket", "request_count", "token_consumed", "switch_count"}).
			AddRow(start, int64(60), int64(6000), int64(2)))
	mock.ExpectQuery(`WITH usage_totals AS`).
		WithArgs(start, end).
		WillReturnRows(sqlmock.NewRows([]string{"platform", "request_count", "token_consumed"}).
			AddRow("anthropic", int64(40), int64(4000)).
			AddRow("openai", int64(20), int64(2000)))

	resp, err := repo.getThroughputTrendWithMode(context.Background(), filter, 60, true)
	require.NoError(t, err)
	require.Equal(t, "1m", resp.Bucket)
	require.Len(t, resp.Points, 2)
	require.EqualValues(t, 60, resp.Points[0].RequestCount)
	require.Len(t, resp.ByPlatform, 2)
	require.Equal(t, "anthropic", resp.ByPlatform[0].Platform)
	require.NoError(t, mock.ExpectationsWereMet())
}
