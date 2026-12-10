package repository

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestAPIKeyDashboardStats_ClosedAndTodaySplitWithHourlyRollups(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	ctx := context.Background()

	t.Run("cached split preserves exact rolling 30d start and uses short TTL so cleanup updates are observed", func(t *testing.T) {
		repo, mock, server := newKeyWindowRepo(t, time.Minute)
		repo.SetDashboardRollupReadEnabled(true)

		now := time.Date(2026, 12, 5, 10, 25, 0, 0, time.UTC)
		repo.clock = func() time.Time { return now }
		today := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
		windowStart := dashboardSubjectWindowStart(now, today) // Nov 5 10:25 UTC
		headHourStart := time.Date(2026, 11, 5, 11, 0, 0, 0, time.UTC)
		firstFullDay := time.Date(2026, 11, 6, 0, 0, 0, 0, time.UTC)
		cutoff := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
		coverageMin := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)

		partCols := []string{"r", "in", "out", "cc", "cr", "cost", "actual", "dur", "dur_n"}

		// 1. Head [Nov 5 10:25, Nov 6 00:00) -> hourly [11:00, 24:00) + raw <1h [10:25, 11:00)
		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, coverageMin, headHourStart, firstFullDay, rollupCoverageColAPIKey, true)
		mock.ExpectQuery(`FROM usage_api_key_hourly`).
			WithArgs(int64(7), instant(headHourStart), instant(firstFullDay)).
			WillReturnRows(sqlmock.NewRows(partCols).
				AddRow(int64(10), int64(100), int64(200), int64(0), int64(0), 0.5, 0.4, int64(1000), int64(10)))
		mock.ExpectQuery(`FROM usage_logs\s+WHERE api_key_id = \$1 AND created_at >= \$2 AND created_at < \$3`).
			WithArgs(int64(7), instant(windowStart), instant(headHourStart)).
			WillReturnRows(sqlmock.NewRows(partCols).
				AddRow(int64(2), int64(20), int64(30), int64(0), int64(0), 0.1, 0.08, int64(200), int64(2)))
		mock.ExpectRollback()

		// 2. Closed interior days [Nov 6 00:00, Dec 5 00:00) -> 100% from usage_api_key_daily!
		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, coverageMin, firstFullDay, today, rollupCoverageColAPIKey, true)
		mock.ExpectQuery(`FROM usage_api_key_daily`).
			WithArgs(int64(7), "2026-11-06", "2026-12-05").
			WillReturnRows(sqlmock.NewRows(partCols).
				AddRow(int64(200), int64(2000), int64(4000), int64(10), int64(20), 10.0, 8.0, int64(20000), int64(200)))
		mock.ExpectRollback()

		// 3. Today [Dec 5 00:00, open) -> usage_api_key_hourly [00:00, 10:00) + <1h raw tail [10:00, open) + 5m RPM/TPM
		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, coverageMin, today, cutoff, rollupCoverageColAPIKey, true)
		mock.ExpectQuery(`FROM usage_api_key_hourly`).
			WithArgs(int64(7), instant(today), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows(partCols).
				AddRow(int64(30), int64(300), int64(500), int64(5), int64(5), 1.5, 1.2, int64(3000), int64(30)))
		mock.ExpectQuery(`FROM usage_logs\s+WHERE api_key_id = \$1 AND created_at >= \$2$`).
			WithArgs(int64(7), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows(partCols).
				AddRow(int64(5), int64(50), int64(50), int64(0), int64(0), 0.25, 0.2, int64(500), int64(5)))
		mock.ExpectRollback()
		mock.ExpectQuery(`FROM usage_logs\s+WHERE created_at >= \$1 AND api_key_id = \$2`).
			WithArgs(sqlmock.AnyArg(), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"request_count", "token_count"}).AddRow(int64(15), int64(750)))

		got, err := repo.GetAPIKeyDashboardStats(ctx, 7)
		require.NoError(t, err)
		require.EqualValues(t, 247, got.TotalRequests)
		require.EqualValues(t, 35, got.TodayRequests)
		require.InDelta(t, 9.88, got.TotalActualCost, 1e-9)
		require.InDelta(t, 1.4, got.TodayActualCost, 1e-9)
		require.InDelta(t, 100.0, got.AverageDurationMs, 1e-9)
		require.EqualValues(t, 3, got.Rpm)
		require.EqualValues(t, 150, got.Tpm)
		require.NoError(t, mock.ExpectationsWereMet())

		// Second poll inside TTL hits cache with ZERO DB calls.
		cached, err := repo.GetAPIKeyDashboardStats(ctx, 7)
		require.NoError(t, err)
		require.Equal(t, got, cached)
		require.NoError(t, mock.ExpectationsWereMet())

		// After 61s, all parts expire at the standard short TTL so both historical
		// cleanup updates and fresh live tail traffic are picked up cleanly.
		server.FastForward(61 * time.Second)
		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, coverageMin, headHourStart, firstFullDay, rollupCoverageColAPIKey, true)
		mock.ExpectQuery(`FROM usage_api_key_hourly`).
			WithArgs(int64(7), instant(headHourStart), instant(firstFullDay)).
			WillReturnRows(sqlmock.NewRows(partCols).
				AddRow(int64(10), int64(100), int64(200), int64(0), int64(0), 0.5, 0.4, int64(1000), int64(10)))
		mock.ExpectQuery(`FROM usage_logs\s+WHERE api_key_id = \$1 AND created_at >= \$2 AND created_at < \$3`).
			WithArgs(int64(7), instant(windowStart), instant(headHourStart)).
			WillReturnRows(sqlmock.NewRows(partCols).
				AddRow(int64(2), int64(20), int64(30), int64(0), int64(0), 0.1, 0.08, int64(200), int64(2)))
		mock.ExpectRollback()

		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, coverageMin, firstFullDay, today, rollupCoverageColAPIKey, true)
		mock.ExpectQuery(`FROM usage_api_key_daily`).
			WithArgs(int64(7), "2026-11-06", "2026-12-05").
			WillReturnRows(sqlmock.NewRows(partCols).
				AddRow(int64(190), int64(1900), int64(3800), int64(10), int64(20), 9.5, 7.6, int64(19000), int64(190)))
		mock.ExpectRollback()

		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, coverageMin, today, cutoff, rollupCoverageColAPIKey, true)
		mock.ExpectQuery(`FROM usage_api_key_hourly`).
			WithArgs(int64(7), instant(today), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows(partCols).
				AddRow(int64(30), int64(300), int64(500), int64(5), int64(5), 1.5, 1.2, int64(3000), int64(30)))
		mock.ExpectQuery(`FROM usage_logs\s+WHERE api_key_id = \$1 AND created_at >= \$2$`).
			WithArgs(int64(7), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows(partCols).
				AddRow(int64(8), int64(80), int64(80), int64(0), int64(0), 0.4, 0.32, int64(800), int64(8)))
		mock.ExpectRollback()
		mock.ExpectQuery(`FROM usage_logs\s+WHERE created_at >= \$1 AND api_key_id = \$2`).
			WithArgs(sqlmock.AnyArg(), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"request_count", "token_count"}).AddRow(int64(20), int64(1000)))

		refreshed, err := repo.GetAPIKeyDashboardStats(ctx, 7)
		require.NoError(t, err)
		require.EqualValues(t, 240, refreshed.TotalRequests)
		require.EqualValues(t, 38, refreshed.TodayRequests)
		require.InDelta(t, 9.6, refreshed.TotalActualCost, 1e-9)
		require.InDelta(t, 1.52, refreshed.TodayActualCost, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("unsplit path still uses usage_api_key_hourly for today when older history has a coverage hole", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)

		now := time.Date(2026, 12, 5, 10, 20, 0, 0, time.UTC)
		repo.clock = func() time.Time { return now }
		today := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
		windowStart := dashboardSubjectWindowStart(now, today)
		from := ceilLocalHour(windowStart)
		cutoff := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

		mock.ExpectBegin()
		// Full 30d coverage check fails (hole yesterday)
		expectCoverageWindowSQL(mock, now, from, from, cutoff, rollupCoverageColAPIKey, false)
		// Fallback checks [today, now) coverage -> covered!
		expectCoverageWindowSQL(mock, now, from, today, cutoff, rollupCoverageColAPIKey, true)
		// Historical [windowStart, today) raw once
		mock.ExpectQuery(`FROM usage_logs\s+WHERE api_key_id = \$1 AND created_at >= \$2 AND created_at < \$3`).
			WithArgs(int64(7), instant(windowStart), instant(today)).
			WillReturnRows(sqlmock.NewRows([]string{"r", "in", "out", "cc", "cr", "cost", "actual", "dur", "dur_n"}).
				AddRow(int64(100), int64(1000), int64(1000), int64(0), int64(0), 5.0, 4.0, int64(10000), int64(100)))
		// Today closed hours [00:00, 10:00) from usage_api_key_hourly
		mock.ExpectQuery(`FROM usage_api_key_hourly`).
			WithArgs(int64(7), instant(today), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"r", "in", "out", "cc", "cr", "cost", "actual", "dur", "dur_n"}).
				AddRow(int64(20), int64(200), int64(200), int64(0), int64(0), 1.0, 0.8, int64(2000), int64(20)))
		// Open hour [10:00, open) raw
		mock.ExpectQuery(`FROM usage_logs\s+WHERE api_key_id = \$1 AND created_at >= \$2$`).
			WithArgs(int64(7), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"r", "in", "out", "cc", "cr", "cost", "actual", "dur", "dur_n"}).
				AddRow(int64(5), int64(50), int64(50), int64(0), int64(0), 0.25, 0.2, int64(500), int64(5)))
		mock.ExpectRollback()
		mock.ExpectQuery(`FROM usage_logs\s+WHERE created_at >= \$1 AND api_key_id = \$2`).
			WithArgs(sqlmock.AnyArg(), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"request_count", "token_count"}).AddRow(int64(5), int64(100)))

		got, err := repo.GetAPIKeyDashboardStats(ctx, 7)
		require.NoError(t, err)
		require.EqualValues(t, 125, got.TotalRequests)
		require.EqualValues(t, 25, got.TodayRequests)
		require.InDelta(t, 5.0, got.TotalActualCost, 1e-9)
		require.InDelta(t, 1.0, got.TodayActualCost, 1e-9)
		require.InDelta(t, 100.0, got.AverageDurationMs, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestAPIKeyUsageTrendByIDWithRollups(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 25, 0, 0, time.UTC)
	cutoff := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	t.Run("day granularity merges usage_api_key_daily, usage_api_key_hourly, and <1h raw tail with user_id guard", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		start := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
		today := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
		end := now

		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, start, start, cutoff, rollupCoverageColAPIKey, true)
		mock.ExpectQuery(`(?s)FROM usage_api_key_daily.*AND user_id = \$4`).
			WithArgs(int64(7), "2026-12-03", "2026-12-05", int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"date", "requests", "in", "out", "cc", "cr", "tot", "cost", "actual"}).
				AddRow("2026-12-03", int64(10), int64(100), int64(200), int64(0), int64(0), int64(300), 1.0, 0.8).
				AddRow("2026-12-04", int64(20), int64(200), int64(400), int64(0), int64(0), int64(600), 2.0, 1.6))
		mock.ExpectQuery(`(?s)FROM usage_api_key_hourly.*AND user_id = \$4`).
			WithArgs(int64(7), instant(today), instant(cutoff), int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"bucket_start", "requests", "in", "out", "cc", "cr", "cost", "actual"}).
				AddRow(time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC), int64(5), int64(50), int64(100), int64(0), int64(0), 0.5, 0.4))
		mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE created_at >= \$1 AND created_at < \$2 AND user_id = \$3 AND api_key_id = \$4`).
			WithArgs(instant(cutoff), instant(end), int64(42), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"date", "requests", "in", "out", "cc", "cr", "tot", "cost", "actual"}).
				AddRow("2026-12-05", int64(2), int64(20), int64(40), int64(0), int64(0), int64(60), 0.2, 0.16))
		mock.ExpectRollback()

		got, err := repo.GetUsageTrendWithFilters(ctx, start, end, "day", 42, 7, 0, 0, "", nil, nil, nil)
		require.NoError(t, err)
		require.Len(t, got, 3)
		require.Equal(t, "2026-12-03", got[0].Date)
		require.EqualValues(t, 10, got[0].Requests)
		require.Equal(t, "2026-12-05", got[2].Date)
		require.EqualValues(t, 7, got[2].Requests)
		require.EqualValues(t, 210, got[2].TotalTokens)
		require.InDelta(t, 0.56, got[2].ActualCost, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("hour granularity reads usage_api_key_hourly + raw tail and 42P01 falls back cleanly", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		start := time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC)
		end := now

		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, start, start, cutoff, rollupCoverageColAPIKey, true)
		mock.ExpectQuery(`FROM usage_api_key_hourly`).
			WithArgs(int64(7), instant(start), instant(cutoff)).
			WillReturnError(&pq.Error{Code: "42P01", Message: "relation usage_api_key_hourly does not exist"})
		mock.ExpectRollback()
		mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE created_at >= \$1 AND created_at < \$2 AND api_key_id = \$3`).
			WithArgs(instant(start), instant(end), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"date", "requests", "in", "out", "cc", "cr", "tot", "cost", "actual"}).
				AddRow("2026-12-05 08:00", int64(3), int64(30), int64(60), int64(0), int64(0), int64(90), 0.3, 0.24))

		got, err := repo.GetUsageTrendWithFilters(ctx, start, end, "hour", 0, 7, 0, 0, "", nil, nil, nil)
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Equal(t, "2026-12-05 08:00", got[0].Date)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteUsageTrendAndModelsWithRollups(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 25, 0, 0, time.UTC)
	cutoff := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	start := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	end := now

	t.Run("subsite trend uses usage_subsite_hourly with MVCC snapshot check + <1h raw tail", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, start, start, cutoff, rollupCoverageColSubsite, true)
		mock.ExpectQuery(`(?s)usage_subsite_hourly_invalidations.*FROM usage_dashboard_hourly_dimension_coverage c`).
			WithArgs(int64(77), instant(start), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"valid"}).AddRow(true))
		mock.ExpectQuery(`(?s)FROM usage_subsite_hourly\s+WHERE subsite_id = \$1.*bucket_start > TIMESTAMPTZ 'epoch'`).
			WithArgs(int64(77), instant(start), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"bucket_start", "r", "in", "out", "cc", "cr", "cost", "actual"}).
				AddRow(time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC), int64(10), int64(100), int64(200), int64(0), int64(0), 1.0, 1.2).
				AddRow(time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC), int64(5), int64(50), int64(50), int64(0), int64(0), 0.5, 0.6))
		// Raw tail resolves subsite users inside same REPEATABLE READ tx -> user_id = ANY($3)
		mock.ExpectQuery(`SELECT id, subsite_bound_at FROM users WHERE subsite_id = \$1 LIMIT \$2`).
			WithArgs(int64(77), maxSubsiteUsageUserIDs+1).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_bound_at"}).AddRow(int64(101), nil).AddRow(int64(102), nil))
		mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE created_at >= \$1 AND created_at < \$2 AND user_id = ANY\(\$3\)`).
			WithArgs(instant(cutoff), instant(end), "{101,102}").
			WillReturnRows(sqlmock.NewRows([]string{"date", "r", "in", "out", "cc", "cr", "tot", "cost", "actual"}).
				AddRow("2026-12-05", int64(2), int64(20), int64(30), int64(0), int64(0), int64(50), 0.2, 0.25))
		mock.ExpectRollback()

		got, err := repo.GetUsageTrendWithUsageFilters(ctx, start, end, "day", UsageLogFilters{
			UserSubsiteID:   77,
			StartTime:       &start,
			EndTime:         &end,
			OmitAccountCost: true,
		})
		require.NoError(t, err)
		require.Len(t, got, 2)
		require.Equal(t, "2026-12-04", got[0].Date)
		require.EqualValues(t, 10, got[0].Requests)
		require.Equal(t, "2026-12-05", got[1].Date)
		require.EqualValues(t, 7, got[1].Requests)
		require.InDelta(t, 0.85, got[1].ActualCost, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("subsite models uses usage_dashboard_hourly_dimensions user_model and never exposes account_cost", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		mock.ExpectBegin()
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now))
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(start))
		mock.ExpectQuery("x").WithArgs(instant(start), instant(cutoff)).WillReturnRows(sqlmock.NewRows([]string{"complete"}).AddRow(true))
		// resolveSubsiteUsageUserIDsForRollupEdge inside tx
		mock.ExpectQuery("x").WithArgs(int64(77), maxSubsiteUsageUserIDs+1).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_bound_at"}).AddRow(int64(101), nil).AddRow(int64(102), nil))
		// usage_dashboard_hourly_dimensions query (must NOT reference account_cost)
		mock.ExpectQuery("x").WithArgs("user_model", "{101,102}", instant(start), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"model", "r", "in", "out", "cc", "cr", "cost", "actual"}).
				AddRow("claude-sonnet-4-6", int64(20), int64(200), int64(300), int64(0), int64(0), 2.0, 2.5))
		// raw tail
		mock.ExpectQuery("x").WithArgs(int64(77), maxSubsiteUsageUserIDs+1).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_bound_at"}).AddRow(int64(101), nil).AddRow(int64(102), nil))
		mock.ExpectQuery("x").WithArgs(instant(cutoff), instant(end), "{101,102}").
			WillReturnRows(sqlmock.NewRows([]string{"model", "r", "in", "out", "cc", "cr", "tot", "cost", "actual", "acc"}).
				AddRow("claude-sonnet-4-6", int64(4), int64(40), int64(60), int64(0), int64(0), int64(100), 0.4, 0.5, 0.0).
				AddRow("gpt-5", int64(1), int64(10), int64(10), int64(0), int64(0), int64(20), 0.1, 0.12, 0.0))
		mock.ExpectRollback()

		// Even with OmitAccountCost: false, subsite scope must strictly zero account_cost.
		got, err := repo.GetModelStatsWithUsageFiltersBySource(ctx, start, end, UsageLogFilters{
			UserSubsiteID:   77,
			StartTime:       &start,
			EndTime:         &end,
			OmitAccountCost: false,
		}, usagestats.ModelSourceRequested)
		require.NoError(t, err)
		require.Len(t, got, 2)
		require.Equal(t, "claude-sonnet-4-6", got[0].Model)
		require.EqualValues(t, 24, got[0].Requests)
		require.EqualValues(t, 600, got[0].TotalTokens)
		require.Zero(t, got[0].AccountCost)
		require.Equal(t, "gpt-5", got[1].Model)
		require.Zero(t, got[1].AccountCost)
		require.Contains(t, captured.queries[4], "FROM usage_dashboard_hourly_dimensions")
		require.NotContains(t, captured.queries[4], "account_cost")
		require.Contains(t, captured.queries[6], "0::double precision as account_cost")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("subsite trend invalidated by MVCC marker falls back cleanly to raw usage_logs", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, start, start, cutoff, rollupCoverageColSubsite, true)
		mock.ExpectQuery(`(?s)usage_subsite_hourly_invalidations.*FROM usage_dashboard_hourly_dimension_coverage c`).
			WithArgs(int64(77), instant(start), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"valid"}).AddRow(false))
		mock.ExpectRollback()
		mock.ExpectQuery(`SELECT id, subsite_bound_at FROM users WHERE subsite_id = \$1 LIMIT \$2`).
			WithArgs(int64(77), maxSubsiteUsageUserIDs+1).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_bound_at"}).AddRow(int64(101), nil))
		mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE created_at >= \$1 AND created_at < \$2 AND user_id = ANY\(\$3\)`).
			WithArgs(instant(start), instant(end), "{101}").
			WillReturnRows(sqlmock.NewRows([]string{"date", "r", "in", "out", "cc", "cr", "tot", "cost", "actual"}).
				AddRow("2026-12-05", int64(3), int64(30), int64(60), int64(0), int64(0), int64(90), 0.3, 0.35))

		got, err := repo.GetUsageTrendWithUsageFilters(ctx, start, end, "day", UsageLogFilters{
			UserSubsiteID:   77,
			StartTime:       &start,
			EndTime:         &end,
			OmitAccountCost: true,
		})
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.EqualValues(t, 3, got[0].Requests)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("empty subsite models short-circuits without scanning usage_logs", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, start, start, cutoff, rollupCoverageColDimension, true)
		mock.ExpectQuery(`SELECT id, subsite_bound_at FROM users WHERE subsite_id = \$1 LIMIT \$2`).
			WithArgs(int64(99), maxSubsiteUsageUserIDs+1).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_bound_at"}))
		mock.ExpectRollback()

		got, err := repo.GetModelStatsWithUsageFiltersBySource(ctx, start, end, UsageLogFilters{
			UserSubsiteID:   99,
			StartTime:       &start,
			EndTime:         &end,
			OmitAccountCost: true,
		}, usagestats.ModelSourceRequested)
		require.NoError(t, err)
		require.Empty(t, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestGetUserBreakdownStatsWithRollups(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 25, 0, 0, time.UTC)
	cutoff := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	start := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	end := now

	t.Run("31d main-site user ranking merges rollup and raw tail before applying limit and zeroes account_cost", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		mock.ExpectBegin()
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now))
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(start))
		mock.ExpectQuery("x").WithArgs(instant(start), instant(cutoff)).WillReturnRows(sqlmock.NewRows([]string{"complete"}).AddRow(true))
		// Closed-hour rollup: user 1 leads, user 2 second, user 3 third
		mock.ExpectQuery("x").WithArgs("user", instant(start), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "email", "r", "in", "out", "cache", "tot", "cost", "actual", "acc"}).
				AddRow(int64(1), "u1@test", int64(10), int64(100), int64(100), int64(0), int64(200), 2.0, 2.0, 0.0).
				AddRow(int64(2), "u2@test", int64(8), int64(80), int64(80), int64(0), int64(160), 1.6, 1.6, 0.0).
				AddRow(int64(3), "u3@test", int64(5), int64(50), int64(50), int64(0), int64(100), 1.0, 1.0, 0.0))
		// Open-hour raw tail: user 3 surges to 500 total_tokens -> overtakes #1!
		mock.ExpectQuery("x").WithArgs(instant(cutoff), instant(end)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "email", "r", "in", "out", "cache", "tot", "cost", "actual", "acc"}).
				AddRow(int64(3), "u3@test", int64(20), int64(200), int64(200), int64(0), int64(400), 4.0, 4.0, 0.0))
		mock.ExpectRollback()

		got, err := repo.GetUserBreakdownStats(ctx, start, end, usagestats.UserBreakdownDimension{
			MainSiteOnly: true,
			SortBy:       "total_tokens",
		}, 2)
		require.NoError(t, err)
		require.Len(t, got, 2)
		require.Equal(t, int64(3), got[0].UserID)
		require.EqualValues(t, 500, got[0].TotalTokens)
		require.Zero(t, got[0].AccountCost)
		require.Equal(t, int64(1), got[1].UserID)
		require.EqualValues(t, 200, got[1].TotalTokens)
		require.Zero(t, got[1].AccountCost)
		require.Contains(t, captured.queries[3], "FROM usage_dashboard_hourly_dimensions d")
		require.Contains(t, captured.queries[3], "INNER JOIN users u ON u.id = d.user_id AND u.subsite_id IS NULL")
		require.Contains(t, captured.queries[3], "0::double precision as account_cost")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("admin group user breakdown preserves account_cost distinct from actual_cost on exact closed window", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		closedEnd := cutoff
		mock.ExpectBegin()
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now))
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(start))
		mock.ExpectQuery("x").WithArgs(instant(start), instant(closedEnd)).WillReturnRows(sqlmock.NewRows([]string{"complete"}).AddRow(true))
		mock.ExpectQuery("x").WithArgs("user_group", instant(start), instant(closedEnd), int64(9)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "email", "r", "in", "out", "cache", "tot", "cost", "actual", "acc"}).
				AddRow(int64(11), "admin-view@test", int64(50), int64(500), int64(500), int64(100), int64(1100), 10.0, 8.0, 3.25))
		mock.ExpectRollback()

		got, err := repo.GetUserBreakdownStats(ctx, start, closedEnd, usagestats.UserBreakdownDimension{
			GroupID: 9,
			SortBy:  "actual_cost",
		}, 20)
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.InDelta(t, 8.0, got[0].ActualCost, 1e-9)
		require.InDelta(t, 3.25, got[0].AccountCost, 1e-9)
		require.Contains(t, captured.queries[3], "COALESCE(SUM(d.account_cost), 0) as account_cost")
		require.Contains(t, captured.queries[3], "LIMIT 20")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("subsite user breakdown uses user_id = ANY partial index and zeroes account_cost", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		subID := int64(77)
		closedEnd := cutoff
		mock.ExpectBegin()
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now))
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(start))
		mock.ExpectQuery("x").WithArgs(instant(start), instant(closedEnd)).WillReturnRows(sqlmock.NewRows([]string{"complete"}).AddRow(true))
		mock.ExpectQuery("x").WithArgs(subID, maxSubsiteUsageUserIDs+1).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_bound_at"}).AddRow(int64(101), nil).AddRow(int64(102), nil))
		mock.ExpectQuery("x").WithArgs("user", instant(start), instant(closedEnd), "{101,102}").
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "email", "r", "in", "out", "cache", "tot", "cost", "actual", "acc"}).
				AddRow(int64(101), "s1@test", int64(12), int64(100), int64(200), int64(0), int64(300), 1.5, 1.8, 0.0))
		mock.ExpectRollback()

		got, err := repo.GetUserBreakdownStats(ctx, start, closedEnd, usagestats.UserBreakdownDimension{
			UserSubsiteID: &subID,
			SortBy:        "total_tokens",
		}, 10)
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Equal(t, int64(101), got[0].UserID)
		require.Zero(t, got[0].AccountCost)
		require.Contains(t, captured.queries[4], "AND d.user_id = ANY($4)")
		require.Contains(t, captured.queries[4], "0::double precision as account_cost")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("multi-dimension or unsupported filter bypasses rollup directly to raw", func(t *testing.T) {
		_, ok := resolveUserBreakdownRollupSpec(usagestats.UserBreakdownDimension{GroupID: 5, Model: "gpt-5"})
		require.False(t, ok)
		_, ok = resolveUserBreakdownRollupSpec(usagestats.UserBreakdownDimension{APIKeyID: 7})
		require.False(t, ok)
		_, ok = resolveUserBreakdownRollupSpec(usagestats.UserBreakdownDimension{AccountID: 3})
		require.False(t, ok)
		_, ok = resolveUserBreakdownRollupSpec(usagestats.UserBreakdownDimension{Endpoint: "unknown"})
		require.False(t, ok)
		spec, ok := resolveUserBreakdownRollupSpec(usagestats.UserBreakdownDimension{Endpoint: "/v1/messages", EndpointType: "inbound"})
		require.True(t, ok)
		require.Equal(t, "user_endpoint", spec.dimensionType)
		require.Equal(t, "inbound", spec.endpointType)
	})
}

func TestResolvePersonalOnlySnapshotAndCacheSafety(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	ctx := context.Background()
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

	t.Run("relaxes PersonalOnly for personal API key and rejects team API key", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)

		mock.ExpectQuery(regexp.QuoteMeta(`SELECT EXISTS (SELECT 1 FROM api_keys WHERE id = $1 AND user_id = $2 AND team_id IS NULL)`)).
			WithArgs(int64(77), int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		require.True(t, repo.canRelaxPersonalOnlyInSnapshot(ctx, UsageLogFilters{
			UserID: 42, APIKeyID: 77, PersonalOnly: true,
		}, start, end))

		mock.ExpectQuery(regexp.QuoteMeta(`SELECT EXISTS (SELECT 1 FROM api_keys WHERE id = $1 AND user_id = $2 AND team_id IS NULL)`)).
			WithArgs(int64(88), int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		require.False(t, repo.canRelaxPersonalOnlyInSnapshot(ctx, UsageLogFilters{
			UserID: 42, APIKeyID: 88, PersonalOnly: true,
		}, start, end))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("refuses range relaxation without an active transaction snapshot", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)

		// No SQL queries should even run when not inside a REPEATABLE READ tx.
		require.False(t, repo.canRelaxPersonalOnlyInSnapshot(ctx, UsageLogFilters{
			UserID: 42, PersonalOnly: true,
		}, start, end))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("checks team usage absence inside the snapshot tx and fails closed on team rows or DB errors", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM api_keys WHERE user_id = $1 AND team_id IS NOT NULL LIMIT $2`)).
			WithArgs(int64(42), maxPersonalOnlyTeamKeysCheck+1).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(901)))
		mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE api_key_id = ANY\(\$1\).*AND team_id IS NOT NULL`).
			WithArgs("{901}", instant(start), instant(end)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT DISTINCT team_id FROM team_members WHERE user_id = $1 LIMIT $2`)).
			WithArgs(int64(42), maxPersonalOnlyTeamIDsCheck+1).
			WillReturnRows(sqlmock.NewRows([]string{"team_id"}).AddRow(int64(5)))
		mock.ExpectQuery(`(?s)FROM team_usage_daily\s+WHERE team_id = ANY\(\$1\)`).
			WithArgs("{5}", int64(42), "2026-11-30", "2026-12-11").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectRollback()

		var relaxed bool
		err := repo.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
			relaxed = snap.canRelaxPersonalOnlyInSnapshot(ctx, UsageLogFilters{
				UserID: 42, PersonalOnly: true,
			}, start, end)
			return nil
		})
		require.NoError(t, err)
		require.True(t, relaxed)

		// Team row present -> returns false.
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM api_keys WHERE user_id = $1 AND team_id IS NOT NULL LIMIT $2`)).
			WithArgs(int64(42), maxPersonalOnlyTeamKeysCheck+1).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(901)))
		mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE api_key_id = ANY\(\$1\).*AND team_id IS NOT NULL`).
			WithArgs("{901}", instant(start), instant(end)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectRollback()

		err = repo.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
			relaxed = snap.canRelaxPersonalOnlyInSnapshot(ctx, UsageLogFilters{
				UserID: 42, PersonalOnly: true,
			}, start, end)
			return nil
		})
		require.NoError(t, err)
		require.False(t, relaxed)

		// DB error -> fails closed to false.
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM api_keys WHERE user_id = $1 AND team_id IS NOT NULL LIMIT $2`)).
			WithArgs(int64(43), maxPersonalOnlyTeamKeysCheck+1).
			WillReturnError(errors.New("db timeout"))
		mock.ExpectRollback()

		err = repo.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
			relaxed = snap.canRelaxPersonalOnlyInSnapshot(ctx, UsageLogFilters{
				UserID: 43, PersonalOnly: true,
			}, start, end)
			return nil
		})
		require.NoError(t, err)
		require.False(t, relaxed)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("warm cache hit issues zero DB queries and raw fallback preserves team_id IS NULL", func(t *testing.T) {
		repo, mock, _ := newKeyWindowRepo(t, time.Minute)
		repo.SetDashboardRollupReadEnabled(true)
		now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
		repo.clock = func() time.Time { return now }

		// Use a unique user ID so sharedUserTeamHistoryCache starts cold.
		const uid int64 = 948271
		// First call: resolvePersonalOnlyFilter sees team history (cached in memory/Redis).
		mock.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM team_members`).
			WithArgs(uid).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		// Cache miss enters loader -> opens ONE REPEATABLE READ snapshot for absence check + rollup.
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM api_keys WHERE user_id = $1 AND team_id IS NOT NULL LIMIT $2`)).
			WithArgs(uid, maxPersonalOnlyTeamKeysCheck+1).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(901)))
		mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE api_key_id = ANY\(\$1\).*AND team_id IS NOT NULL`).
			WithArgs("{901}", instant(start), instant(end)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT DISTINCT team_id FROM team_members WHERE user_id = $1 LIMIT $2`)).
			WithArgs(uid, maxPersonalOnlyTeamIDsCheck+1).
			WillReturnRows(sqlmock.NewRows([]string{"team_id"}).AddRow(int64(5)))
		mock.ExpectQuery(`(?s)FROM team_usage_daily\s+WHERE team_id = ANY\(\$1\)`).
			WithArgs("{5}", uid, "2026-11-30", "2026-12-11").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		// Rollup watermark check fails (uncovered) -> snapshot rolls back, raw fallback MUST retain team_id IS NULL!
		mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark`).
			WillReturnError(errors.New("watermark unavailable"))
		mock.ExpectRollback()
		mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE created_at >= \$1 AND created_at < \$2\s+AND team_id IS NULL\s+AND user_id = \$3`).
			WithArgs(instant(start), instant(end), uid).
			WillReturnRows(sqlmock.NewRows([]string{"date", "requests", "in", "out", "cc", "cr", "tot", "cost", "actual"}).
				AddRow("2026-12-01", int64(4), int64(40), int64(60), int64(0), int64(0), int64(100), 0.4, 0.3))

		filters := UsageLogFilters{UserID: uid, PersonalOnly: true}
		got1, err := repo.GetUsageTrendWithUsageFilters(ctx, start, end, "day", filters)
		require.NoError(t, err)
		require.Len(t, got1, 1)
		require.EqualValues(t, 4, got1[0].Requests)
		require.NoError(t, mock.ExpectationsWereMet())

		// Second call (warm cache hit): ZERO DB queries (neither team-usage probes nor aggregate SQL)!
		got2, err := repo.GetUsageTrendWithUsageFilters(ctx, start, end, "day", filters)
		require.NoError(t, err)
		require.Equal(t, got1, got2)
		require.NoError(t, mock.ExpectationsWereMet())

		// Model & group stats also avoid DB probes on warm cache hit and preserve team_id IS NULL on raw fallback.
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM api_keys WHERE user_id = $1 AND team_id IS NOT NULL LIMIT $2`)).
			WithArgs(uid, maxPersonalOnlyTeamKeysCheck+1).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT DISTINCT team_id FROM team_members WHERE user_id = $1 LIMIT $2`)).
			WithArgs(uid, maxPersonalOnlyTeamIDsCheck+1).
			WillReturnRows(sqlmock.NewRows([]string{"team_id"}))
		mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark`).
			WillReturnError(errors.New("watermark unavailable"))
		mock.ExpectRollback()
		mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE created_at >= \$1 AND created_at < \$2\s+AND team_id IS NULL\s+AND user_id = \$3`).
			WithArgs(instant(start), instant(end), uid).
			WillReturnRows(sqlmock.NewRows([]string{
				"model", "requests", "in", "out", "cc", "cr", "tot", "cost", "actual", "account_cost",
			}).AddRow("claude-sonnet-4-6", int64(3), int64(30), int64(70), int64(0), int64(0), int64(100), 0.3, 0.25, 0.0))

		m1, err := repo.GetModelStatsWithUsageFiltersBySource(ctx, start, end, UsageLogFilters{UserID: uid, PersonalOnly: true, OmitAccountCost: true}, usagestats.ModelSourceRequested)
		require.NoError(t, err)
		require.Len(t, m1, 1)
		m2, err := repo.GetModelStatsWithUsageFiltersBySource(ctx, start, end, UsageLogFilters{UserID: uid, PersonalOnly: true, OmitAccountCost: true}, usagestats.ModelSourceRequested)
		require.NoError(t, err)
		require.Equal(t, m1, m2)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM api_keys WHERE user_id = $1 AND team_id IS NOT NULL LIMIT $2`)).
			WithArgs(uid, maxPersonalOnlyTeamKeysCheck+1).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT DISTINCT team_id FROM team_members WHERE user_id = $1 LIMIT $2`)).
			WithArgs(uid, maxPersonalOnlyTeamIDsCheck+1).
			WillReturnRows(sqlmock.NewRows([]string{"team_id"}))
		mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark`).
			WillReturnError(errors.New("watermark unavailable"))
		mock.ExpectRollback()
		mock.ExpectQuery(`(?s)FROM usage_logs ul\s+LEFT JOIN groups g ON g\.id = ul\.group_id\s+WHERE ul\.created_at >= \$1 AND ul\.created_at < \$2\s+AND ul\.team_id IS NULL\s+AND ul\.user_id = \$3`).
			WithArgs(instant(start), instant(end), uid).
			WillReturnRows(sqlmock.NewRows([]string{
				"group_id", "group_name", "requests", "total_tokens", "cost", "actual_cost", "account_cost",
			}).AddRow(int64(9), "Default", int64(3), int64(100), 0.3, 0.25, 0.0))

		g1, err := repo.GetGroupStatsWithUsageFilters(ctx, start, end, UsageLogFilters{UserID: uid, PersonalOnly: true, OmitAccountCost: true})
		require.NoError(t, err)
		require.Len(t, g1, 1)
		g2, err := repo.GetGroupStatsWithUsageFilters(ctx, start, end, UsageLogFilters{UserID: uid, PersonalOnly: true, OmitAccountCost: true})
		require.NoError(t, err)
		require.Equal(t, g1, g2)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
