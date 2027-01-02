package repository

import (
	"context"
	"database/sql/driver"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestUserRepoGetLatestUsedAtByUserIDs_UsesLateralIndexProbe(t *testing.T) {
	db, mock, captured := newCapturingSQLMock(t)
	repo := newUserRepositoryWithSQL(nil, db)

	t1 := time.Date(2026, 11, 30, 2, 15, 0, 0, time.UTC)
	mock.ExpectQuery("x").
		WithArgs(pq.Array([]int64{10, 20})).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "last_used_at"}).AddRow(int64(10), t1))

	got, err := repo.GetLatestUsedAtByUserIDs(context.Background(), []int64{10, 10, 0, -3, 20})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Len(t, got, 1)
	require.NotNil(t, got[10])
	require.True(t, got[10].Equal(t1))
	require.NotContains(t, got, int64(20))

	sqlText := captured.last()
	require.Contains(t, sqlText, "CROSS JOIN LATERAL")
	require.Contains(t, sqlText, "WHERE ul.user_id BETWEEN requested.user_id AND requested.user_id")
	require.Contains(t, sqlText, "ORDER BY ul.user_id DESC, ul.created_at DESC")
	require.Contains(t, sqlText, "LIMIT 1")
	require.NotContains(t, sqlText, "GROUP BY")
}

func TestLatestUserUsedAtQuery_SQLiteFallback(t *testing.T) {
	query, args := latestUserUsedAtQuery([]int64{1, 2}, dbent.DialectSQLite)
	require.Contains(t, query, "GROUP BY user_id")
	require.Contains(t, query, "WHERE user_id IN (?, ?)")
	require.Equal(t, []any{int64(1), int64(2)}, args)
}

func TestBoundedListCountLimit(t *testing.T) {
	require.Equal(t, 10001, boundedListCountLimit(0, 20))
	require.Equal(t, 10001, boundedListCountLimit(5000, 50))
	require.Equal(t, 10051, boundedListCountLimit(10000, 50))
	require.Equal(t, 10001, boundedListCountLimit(-10, -5))
}

func TestUsageLogOrderBy_EntityFilterPrefersCreatedAt(t *testing.T) {
	require.Equal(t, "created_at DESC, id DESC", usageLogOrderByWithDefault(pagination.PaginationParams{SortBy: "zzq17426", SortOrder: "desc"}, true))
	require.Equal(t, "created_at DESC, id DESC", usageLogOrderByWithDefault(pagination.PaginationParams{}, true))
	require.Equal(t, "id DESC", usageLogOrderByWithDefault(pagination.PaginationParams{SortBy: "id", SortOrder: "desc"}, true))
	require.Equal(t, "id DESC", usageLogOrderByWithDefault(pagination.PaginationParams{}, false))
	require.Contains(t, usageLogOrderByWithDefault(pagination.PaginationParams{SortBy: "model", SortOrder: "asc"}, true), "requested_model")
}

func TestAPIKeyRepoListRecentIPAddresses_UsesBoundedIndexScan(t *testing.T) {
	db, mock, captured := newCapturingSQLMock(t)
	repo := &apiKeyRepository{sql: db}

	mock.ExpectQuery("x").
		WithArgs(int64(42), 50, 5000).
		WillReturnRows(sqlmock.NewRows([]string{"ip_address"}).AddRow("1.2.3.4").AddRow("5.6.7.8"))

	ips, err := repo.ListRecentIPAddresses(context.Background(), 42, 50)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Equal(t, []string{"1.2.3.4", "5.6.7.8"}, ips)

	sqlText := captured.last()
	require.Contains(t, sqlText, "ip_address IS NOT NULL")
	require.Contains(t, sqlText, "ip_address <> ''")
	require.NotContains(t, sqlText, "COALESCE(ip_address")
	require.Contains(t, sqlText, "ORDER BY created_at DESC, id DESC")
	require.Contains(t, sqlText, "LIMIT $3")
}

func TestOpsAndAuditListQueries_UseBoundedCount(t *testing.T) {
	t.Run("ops error logs", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		mock.MatchExpectationsInOrder(false)
		repo := &opsRepository{db: db}
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM \(SELECT 1 FROM ops_error_logs e WHERE .* LIMIT \$1\) _c`).
			WithArgs(10001).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(12))
		mock.ExpectQuery(`SELECT\s+e\.id,\s+e\.created_at,`).
			WithArgs(20, 0).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))

		res, err := repo.ListErrorLogs(context.Background(), &service.OpsErrorLogFilter{Page: 1, PageSize: 20})
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
		require.Equal(t, 12, res.Total)
	})

	t.Run("ops system logs", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := &opsRepository{db: db}
		mock.ExpectQuery("x").WithArgs(10001).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(7))
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"id"}))

		res, err := repo.ListSystemLogs(context.Background(), &service.OpsSystemLogFilter{Page: 1, PageSize: 50})
		require.NoError(t, err)
		require.Equal(t, 7, res.Total)
		require.Contains(t, captured.queries[0], "SELECT COUNT(*) FROM (SELECT 1 FROM ops_system_logs l")
		require.Contains(t, captured.queries[0], "LIMIT $1")
	})

	t.Run("audit logs", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		mock.MatchExpectationsInOrder(false)
		repo := &auditLogRepository{db: db}
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM \(SELECT 1 FROM audit_logs l WHERE .* LIMIT \$1\) _c`).
			WithArgs(10001).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(5))
		mock.ExpectQuery(`(?s)SELECT\s+l\.id,\s+l\.created_at,.*'',\s+l\.status_code,\s+l\.latency_ms,.*FROM audit_logs l`).
			WithArgs(50, 0).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))

		res, err := repo.List(context.Background(), &service.AuditLogFilter{Page: 1, PageSize: 50})
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
		require.Equal(t, 5, res.Total)
	})

	t.Run("content moderation logs", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := &contentModerationRepository{db: db}
		mock.ExpectQuery("x").WithArgs(10001).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"id"}))

		_, page, err := repo.ListLogs(context.Background(), service.ContentModerationLogFilter{
			Pagination: pagination.PaginationParams{Page: 1, PageSize: 20},
		})
		require.NoError(t, err)
		require.EqualValues(t, 3, page.Total)
		require.Contains(t, captured.queries[0], "SELECT COUNT(*) FROM (SELECT 1 FROM content_moderation_logs l")
		require.Contains(t, captured.queries[0], "LIMIT $1")
	})
}

func TestOpsRepositoryListRequestDetails_PrunesKindAndOmitsCountJoins(t *testing.T) {
	db, mock, captured := newCapturingSQLMock(t)
	repo := &opsRepository{db: db}
	start := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	end := start.Add(2 * time.Hour)
	uid := int64(88)

	mock.ExpectQuery("x").
		WithArgs(start, end, uid, 10001).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	mock.ExpectQuery("x").
		WithArgs(start, end, uid, 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{
			"kind", "created_at", "request_id", "platform", "model", "duration_ms", "first_token_ms",
			"status_code", "error_id", "phase", "severity", "message", "user_id", "api_key_id", "account_id", "group_id", "stream",
		}))

	_, total, err := repo.ListRequestDetails(context.Background(), &service.OpsRequestDetailFilter{
		StartTime: &start,
		EndTime:   &end,
		Kind:      string(service.OpsRequestKindSuccess),
		UserID:    &uid,
		Page:      1,
		PageSize:  20,
	})
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Len(t, captured.queries, 2)
	// Success-only count omits ops_error_logs and omits groups/accounts joins when platform is unfiltered.
	require.Contains(t, captured.queries[0], "FROM usage_logs ul")
	require.Contains(t, captured.queries[0], "ul.user_id = $3")
	require.NotContains(t, captured.queries[0], "ops_error_logs")
	require.NotContains(t, captured.queries[0], "LEFT JOIN groups")
	require.NotContains(t, captured.queries[1], "ops_error_logs")
}

func TestModelStatsLeaveAccountCostOutForUsers(t *testing.T) {
	start, end := usagePageWindow()
	cols := []string{"model", "requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost", "actual_cost", "account_cost"}

	db, mock, captured := newCapturingSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows(cols).AddRow("claude-sonnet", int64(5), int64(10), int64(20), int64(0), int64(0), int64(30), 1.0, 0.8, 0.0))

	got, err := repo.getModelStatsWithUsageFiltersBySourceResolved(context.Background(), start, end, usagestats.UsageLogFilters{
		UserID:          7,
		OmitAccountCost: true,
	}, usagestats.ModelSourceRequested)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.NotContains(t, captured.last(), "account_stats_cost")
	require.Contains(t, captured.last(), "0::double precision as account_cost")
}

func TestRollupBounds_ClampsPartialCoveragePrefix(t *testing.T) {
	useRollupTestTimezone(t, "Asia/Shanghai")
	now := time.Now().UTC()
	coverageStart := now.Truncate(time.Hour).Add(-48 * time.Hour)
	start := coverageStart.Add(-15 * 24 * time.Hour)
	end := now

	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.SetDashboardRollupReadEnabled(true)

	mock.ExpectQuery("usage_dashboard_aggregation_watermark").
		WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now))
	mock.ExpectQuery(`SELECT COALESCE\(MIN\(bucket_start\)`).
		WillReturnRows(sqlmock.NewRows([]string{"coverage_start"}).AddRow(coverageStart))

	window, ok := repo.rollupBounds(context.Background(), start, end)
	require.True(t, ok)
	require.True(t, window.start.Equal(start))
	require.True(t, window.from.Equal(coverageStart), "from should clamp to coverageStart instead of rejecting the whole window")
	raw := window.rawRanges()
	require.GreaterOrEqual(t, len(raw), 1)
	require.True(t, raw[0].start.Equal(start))
	require.True(t, raw[0].end.Equal(coverageStart))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBatchUserUsageStatsWithOptions_UsesRollupAndRawTail(t *testing.T) {
	useRollupTestTimezone(t, "Asia/Shanghai")
	now := time.Now().In(timezone.Location())
	hourStart := now.Truncate(time.Hour)
	today := timezone.StartOfDay(now)
	start := today.Add(-24 * time.Hour)

	db, mock, captured := newCapturingSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.SetDashboardRollupReadEnabled(true)
	repo.clock = func() time.Time { return now }

	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now))
	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"coverage_start"}).AddRow(start))
	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"user_id", "total_cost", "today_cost"}).AddRow(int64(7), 12.5, 2.0))
	if now.After(hourStart) {
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"user_id", "total_cost", "today_cost"}).AddRow(int64(7), 0.5, 0.5))
	}

	got, err := repo.GetBatchUserUsageStatsWithOptions(context.Background(), []int64{9, 7}, start, now, false, false)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	expectedTotal := 12.5
	expectedToday := 2.0
	if now.After(hourStart) {
		expectedTotal += 0.5
		expectedToday += 0.5
	}
	require.InDelta(t, expectedTotal, got[7].TotalActualCost, 1e-9)
	require.InDelta(t, expectedToday, got[7].TodayActualCost, 1e-9)
	require.InDelta(t, 0, got[9].TotalActualCost, 1e-9)
	require.Contains(t, captured.queries[2], "FROM usage_dashboard_hourly_users")
}

func TestBatchUserUsageStatsWithOptions_IncludesCumulativeSpend(t *testing.T) {
	useRollupTestTimezone(t, "Asia/Shanghai")
	now := time.Now().In(timezone.Location())
	start := timezone.StartOfDay(now).Add(-24 * time.Hour)

	db, mock, captured := newCapturingSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.clock = func() time.Time { return now }

	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"user_id", "total_cost", "today_cost"}).AddRow(int64(7), 1.5, 0.5))
	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"user_id", "cumulative_cost"}).AddRow(int64(7), 42.25))

	got, err := repo.GetBatchUserUsageStatsWithOptions(context.Background(), []int64{7}, start, now, false, true)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.InDelta(t, 1.5, got[7].TotalActualCost, 1e-9)
	require.InDelta(t, 42.25, got[7].CumulativeActualCost, 1e-9)
	require.Contains(t, captured.queries[1], "FROM usage_dashboard_hourly_users")
}

func TestUserPlatformUsageFast_UsesUserGroupRollup(t *testing.T) {
	useRollupTestTimezone(t, "Asia/Shanghai")
	now := time.Now().UTC()
	start := now.Truncate(time.Hour).Add(-4 * time.Hour)
	cutoff := now.Truncate(time.Hour)
	today := timezone.StartOfDay(now.In(timezone.Location()))

	db, mock, captured := newCapturingSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.SetDashboardRollupReadEnabled(true)
	repo.clock = func() time.Time { return now }

	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now))
	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"coverage_start"}).AddRow(start))
	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"complete"}).AddRow(true))
	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{
		"group_id", "platform", "total_requests", "total_tokens", "total_actual_cost",
		"today_requests", "today_tokens", "today_actual_cost",
	}).AddRow(int64(11), "anthropic", int64(100), int64(50000), 12.0, int64(40), int64(20000), 4.0))
	if now.After(cutoff) {
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows(dashPlatformCols).
			AddRow([]driver.Value{"anthropic", int64(5), int64(1000), 0.5, int64(5), int64(1000), 0.5}...))
	}

	got, err := repo.userPlatformUsageFast(context.Background(), 42, today, start, time.Time{})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Len(t, got, 1)
	require.Equal(t, "anthropic", got[0].Platform)
	expectedReqs := int64(100)
	if now.After(cutoff) {
		expectedReqs += 5
	}
	require.Equal(t, expectedReqs, got[0].TotalRequests)
	require.Contains(t, captured.queries[3], "FROM usage_dashboard_hourly_dimensions d")
	require.Contains(t, captured.queries[3], "HAVING COALESCE(SUM(d.actual_cost), 0) > 0")
}

func TestIsRepeatedLocalHour_DSTFallbackGuard(t *testing.T) {
	useRollupTestTimezone(t, "America/New_York")
	// 2026-11-01 01:00 EDT is 05:00 UTC (first occurrence); 01:00 EST is 06:00 UTC (repeated).
	firstOccurrence := time.Date(2026, 11, 1, 5, 0, 0, 0, time.UTC)
	secondOccurrence := time.Date(2026, 11, 1, 6, 0, 0, 0, time.UTC)
	ordinaryHour := time.Date(2026, 11, 1, 7, 0, 0, 0, time.UTC)

	require.False(t, isRepeatedLocalHour(firstOccurrence))
	require.True(t, isRepeatedLocalHour(secondOccurrence))
	require.False(t, isRepeatedLocalHour(ordinaryHour))
}

func TestGetModelStatsWithRollups_OmitsAccountCostWhenRequested(t *testing.T) {
	useRollupTestTimezone(t, "Asia/Shanghai")
	now := time.Now().UTC()
	start := now.Truncate(time.Hour).Add(-3 * time.Hour)
	cutoff := now.Truncate(time.Hour)

	db, mock, _ := newCapturingSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.SetDashboardRollupReadEnabled(true)

	metricCols := []string{
		"bucket_start", "dimension_key", "user_id", "group_id", "endpoint_type",
		"total_requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens",
		"total_cost", "actual_cost", "account_cost", "duration_count", "total_duration_ms",
	}
	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now))
	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"coverage_start"}).AddRow(start))
	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"complete"}).AddRow(true))
	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows(metricCols).AddRow(
		start, "claude-sonnet", int64(7), int64(0), "", int64(10), int64(100), int64(200), int64(0), int64(0), 1.5, 1.2, 7.0, int64(10), int64(500),
	))
	if now.After(cutoff) {
		rawCols := []string{"model", "requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost", "actual_cost", "account_cost"}
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows(rawCols))
	}

	got, covered, err := repo.GetModelStatsWithRollups(context.Background(), start, now, usagestats.UsageLogFilters{
		UserID:          7,
		OmitAccountCost: true,
	}, usagestats.ModelSourceRequested)
	require.NoError(t, err)
	require.True(t, covered)
	require.Len(t, got, 1)
	require.InDelta(t, 1.2, got[0].ActualCost, 1e-9)
	require.Zero(t, got[0].AccountCost)
	require.NoError(t, mock.ExpectationsWereMet())
}
