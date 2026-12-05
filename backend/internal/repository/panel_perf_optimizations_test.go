//go:build unit

package repository

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestResolvePersonalOnlyFilter_RelaxesForNonTeamUserAndKeepsForTeamOrError(t *testing.T) {
	t.Run("non-team user relaxes PersonalOnly and caches result", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)

		mock.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM team_members WHERE user_id = \$1 AND deleted_at IS NULL\)`).
			WithArgs(int64(501)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))

		in := UsageLogFilters{UserID: 501, PersonalOnly: true}
		got1 := repo.resolvePersonalOnlyFilter(context.Background(), in)
		require.False(t, got1.PersonalOnly)

		// Second call hits in-process cache without querying DB again.
		got2 := repo.resolvePersonalOnlyFilter(context.Background(), in)
		require.False(t, got2.PersonalOnly)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("team user retains PersonalOnly=true", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)

		mock.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM team_members WHERE user_id = \$1 AND deleted_at IS NULL\)`).
			WithArgs(int64(502)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))

		got := repo.resolvePersonalOnlyFilter(context.Background(), UsageLogFilters{UserID: 502, PersonalOnly: true})
		require.True(t, got.PersonalOnly)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("DB error fails safe to PersonalOnly=true without caching error", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)

		mock.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM team_members WHERE user_id = \$1 AND deleted_at IS NULL\)`).
			WithArgs(int64(503)).
			WillReturnError(errors.New("transient db timeout"))
		mock.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM team_members WHERE user_id = \$1 AND deleted_at IS NULL\)`).
			WithArgs(int64(503)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))

		gotErr := repo.resolvePersonalOnlyFilter(context.Background(), UsageLogFilters{UserID: 503, PersonalOnly: true})
		require.True(t, gotErr.PersonalOnly)

		gotRecovered := repo.resolvePersonalOnlyFilter(context.Background(), UsageLogFilters{UserID: 503, PersonalOnly: true})
		require.False(t, gotRecovered.PersonalOnly)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestUsageTrendUnalignedMultiHourUsesHourlyRollupsPlusRawTail(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	// Legacy mode: rollupReadEnabled=false, but unaligned multi-hour range still reads
	// closed hourly buckets from usage_dashboard_hourly + <1h raw tail from usage_logs.
	now := time.Now().UTC()
	hourFloor := floorLocalHour(now)
	start := hourFloor.Add(-4 * time.Hour)
	end := hourFloor.Add(23 * time.Minute)
	watermark := hourFloor.Add(20 * time.Minute)

	mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark`).
		WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(watermark))
	mock.ExpectQuery(`SELECT COALESCE\(MIN\(bucket_start\)`).
		WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(start.Add(-24 * time.Hour)))
	mock.ExpectQuery(`FROM usage_dashboard_hourly WHERE bucket_start >= \$1 AND bucket_start < \$2`).
		WithArgs(instant(start), instant(hourFloor)).
		WillReturnRows(sqlmock.NewRows([]string{
			"bucket_start", "total_requests", "input_tokens", "output_tokens",
			"cache_creation_tokens", "cache_read_tokens", "total_cost", "actual_cost",
			"account_cost", "duration_count", "total_duration_ms",
		}).AddRow(start, int64(10), int64(100), int64(50), int64(0), int64(0), 1.0, 0.8, 0.7, int64(10), int64(500)))
	mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE created_at >= \$1 AND created_at < \$2`).
		WithArgs(instant(hourFloor), instant(end)).
		WillReturnRows(sqlmock.NewRows([]string{
			"date", "requests", "input_tokens", "output_tokens",
			"cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost", "actual_cost",
		}).AddRow(formatRollupDate(start, "day"), int64(2), int64(20), int64(10), int64(0), int64(0), int64(30), 0.2, 0.15))

	points, err := repo.getUsageTrendWithFilters(context.Background(), start, end, "day", 0, 0, 0, 0, "", "", nil, nil, nil, "", nil, nil)
	require.NoError(t, err)
	require.Len(t, points, 1)
	require.EqualValues(t, 12, points[0].Requests)
	require.InDelta(t, 0.95, points[0].ActualCost, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCustomGroupUsageSummaryUsesHourlyDimensionTailWhenRollupEnabled(t *testing.T) {
	db, mock, captured := newCapturingSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.SetDashboardRollupReadEnabled(true)

	now := time.Now().UTC()
	hourFloor := floorLocalHour(now)
	todayStart := hourFloor.Add(-3 * time.Hour)
	if !hourFloor.After(todayStart) {
		t.Skip("clock too close to midnight")
	}
	todayDate := todayStart.Format("2006-01-02")

	// Mock tx + rollup state + rollupBoundsForDimension + 3-CTE query
	mock.ExpectBegin()
	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"count", "closed_before", "retained_from", "timezone_name"}).
		AddRow(1, todayDate, todayStart.Add(-48*time.Hour), "UTC"))
	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now))
	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(todayStart.Add(-48 * time.Hour)))
	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"complete"}).AddRow(true))
	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"group_id", "total_cost", "today_cost", "yesterday_cost"}).
		AddRow(int64(7), 15.5, 5.5, 4.0))
	mock.ExpectCommit()

	rows, err := repo.GetAllGroupUsageSummary(context.Background(), todayStart)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, int64(7), rows[0].GroupID)
	require.InDelta(t, 15.5, rows[0].TotalCost, 1e-9)
	require.InDelta(t, 5.5, rows[0].TodayCost, 1e-9)
	require.Contains(t, captured.last(), "hourly_tail AS (")
	require.Contains(t, captured.last(), "FROM usage_dashboard_hourly_dimensions d")
	require.Contains(t, captured.last(), "WHERE ul.created_at >= $8")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGetBatchAPIKeyUsageStats_SplitsDuringFirstHourAndUsesUnionAll(t *testing.T) {
	cache, server := newUsageStatsTestCache(t)
	db, mock, captured := newCapturingSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.statsCache = cache

	// 15 minutes past midnight (inside userDashboardClosedGrace): still splits closed 29d + live UNION ALL.
	now := time.Date(2026, 11, 26, 0, 15, 0, 0, time.UTC)
	repo.clock = func() time.Time { return now }

	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "cost"}).AddRow(int64(7), 2.5))
	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "range_cost", "today_cost"}).AddRow(int64(7), 0.75, 0.25))

	got, err := repo.GetBatchAPIKeyUsageStats(context.Background(), []int64{7}, time.Time{}, time.Time{})
	require.NoError(t, err)
	require.InDelta(t, 3.25, got[7].TotalActualCost, 1e-9)
	require.InDelta(t, 0.25, got[7].TodayActualCost, 1e-9)
	require.Contains(t, captured.last(), "UNION ALL")
	require.NotContains(t, captured.last(), ") OR created_at >=")

	// Verify closed-days grace TTL is 5m (not 26h) during the first hour after midnight.
	var saw5mTTL bool
	for _, k := range server.Keys() {
		if server.TTL(k) == batchAPIKeyClosedGraceTTL {
			saw5mTTL = true
		}
	}
	require.True(t, saw5mTTL, "closed-days key during first hour after midnight should use 5m grace TTL")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGetAccountWindowStatsByStart_PerIDRedisMGetAndMissedOnlyDBQuery(t *testing.T) {
	cache, _ := newUsageStatsTestCache(t)
	db, mock, captured := newCapturingSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.statsCache = cache

	startA := time.Date(2026, 11, 26, 10, 0, 12, 0, time.UTC)
	startB := time.Date(2026, 11, 26, 11, 0, 45, 0, time.UTC)
	startC := time.Date(2026, 11, 26, 12, 0, 5, 0, time.UTC)

	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{
		"account_id", "requests", "tokens", "cost", "standard_cost", "user_cost",
	}).AddRow(int64(10), int64(5), int64(500), 1.5, 1.2, 1.0))

	res1, err := repo.GetAccountWindowStatsByStart(context.Background(), map[int64]time.Time{10: startA, 20: startB})
	require.NoError(t, err)
	require.Equal(t, int64(5), res1[10].Requests)
	require.Equal(t, int64(0), res1[20].Requests)

	// Subset {10} with timestamp in same minute -> pure Redis MGET hit, zero DB queries.
	res2, err := repo.GetAccountWindowStatsByStart(context.Background(), map[int64]time.Time{10: startA.Add(20 * time.Second)})
	require.NoError(t, err)
	require.Equal(t, int64(5), res2[10].Requests)

	// Mixed {10, 30} -> hits cache for 10, queries DB ONLY for 30 (single VALUES tuple).
	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{
		"account_id", "requests", "tokens", "cost", "standard_cost", "user_cost",
	}).AddRow(int64(30), int64(9), int64(900), 2.5, 2.2, 2.0))
	res3, err := repo.GetAccountWindowStatsByStart(context.Background(), map[int64]time.Time{10: startA, 30: startC})
	require.NoError(t, err)
	require.Equal(t, int64(5), res3[10].Requests)
	require.Equal(t, int64(9), res3[30].Requests)
	require.Contains(t, captured.last(), "VALUES ($1, $2::timestamptz)")
	require.NotContains(t, captured.last(), "$3")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGroupQualityCheckRepo_BatchRecentResultsAnd30dEventBound(t *testing.T) {
	db, mock, captured := newCapturingSQLMock(t)
	repo := &groupQualityCheckRepository{db: db}
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)

	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{
		"group_id", "id", "account_id", "status", "error_message", "latency_ms", "created_at",
	}).
		AddRow(int64(1), int64(101), int64(11), "success", nil, int64(120), now).
		AddRow(int64(2), int64(102), int64(12), "degraded", "slow", int64(500), now))

	byGroup, err := repo.ListRecentResultsByGroupIDs(context.Background(), []int64{1, 2}, now.Add(-time.Hour), 200)
	require.NoError(t, err)
	require.Len(t, byGroup[1], 1)
	require.Len(t, byGroup[2], 1)
	require.Equal(t, "degraded", byGroup[2][0].Status)
	require.Contains(t, captured.last(), "ROW_NUMBER() OVER (PARTITION BY group_id")

	mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{
		"id", "group_id", "account_id", "model_id", "status", "error_message", "created_at", "response_text",
	}))
	_, err = repo.ListGroupEvents(context.Background(), 1, 30)
	require.NoError(t, err)
	require.Contains(t, captured.last(), "r.created_at >= NOW() - INTERVAL '30 days'")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestMigration417ScheduledTestResultsNotxValid(t *testing.T) {
	path := filepath.Join("..", "..", "migrations", "417_scheduled_test_results_created_id_notx.sql")
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	sqlText := strings.TrimSpace(string(raw))
	require.Contains(t, sqlText, "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_scheduled_test_results_created_id")
	require.Contains(t, sqlText, "ON scheduled_test_results (created_at DESC, id DESC)")
	require.NotContains(t, strings.ToUpper(sqlText), "BEGIN")
	require.NotContains(t, strings.ToUpper(sqlText), "COMMIT")
}
