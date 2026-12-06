package repository

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestSubsiteHourlyAndCommissionLedgerMigrations(t *testing.T) {
	raw422, err := os.ReadFile(filepath.Join("..", "..", "migrations", "422_usage_subsite_hourly.sql"))
	require.NoError(t, err)
	sql422 := string(raw422)
	require.Contains(t, sql422, "SET LOCAL lock_timeout = '5s';")
	require.Contains(t, sql422, "CREATE TABLE IF NOT EXISTS usage_subsite_hourly")
	require.Contains(t, sql422, "owner_cost NUMERIC(20, 8) NOT NULL DEFAULT 0")
	require.Contains(t, sql422, "PRIMARY KEY (subsite_id, bucket_start)")
	require.Contains(t, sql422, "ON usage_subsite_hourly (bucket_start)")

	raw425, err := os.ReadFile(filepath.Join("..", "..", "migrations", "425_subsite_commission_ledger_ref_index_notx.sql"))
	require.NoError(t, err)
	sql425 := strings.TrimSpace(string(raw425))
	require.Contains(t, sql425, "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_subsite_commission_ledger_subsite_ref")
	require.Contains(t, sql425, "ON subsite_commission_ledger (subsite_id, source_ref_id, id ASC)")
	require.Contains(t, sql425, "INCLUDE (platform_cost)")
	require.Contains(t, sql425, "WHERE source_type IN "+subsiteOwnerCostLedgerSourceTypes)
	upper425 := strings.ToUpper(sql425)
	require.NotContains(t, upper425, "SET LOCAL")
	require.NotContains(t, upper425, "BEGIN")
	require.NotContains(t, upper425, "COMMIT")
}

func TestUsageSubsiteHourlyWriter_ExactOwnerCostFormulaParity(t *testing.T) {
	// Verify usageSubsiteHourlyUpsertSQL matches usage_log_repo_subsite_owner_cost.go
	// down to the exact 8th decimal NUMERIC rounding, ledger source_type list,
	// LATERAL ORDER BY id ASC LIMIT 1, and soft-deleted user inclusion.
	require.Contains(t, usageSubsiteHourlyUpsertSQL, "INNER JOIN users u ON u.id = ul.user_id AND u.subsite_id IS NOT NULL AND u.subsite_id > 0")
	require.NotContains(t, usageSubsiteHourlyUpsertSQL, "deleted_at IS NULL", "soft-deleted subsite users must remain reconcilable")
	require.NotContains(t, usageSubsiteHourlyUpsertSQL, "subsite_usage_hourly", "must never read legacy subsite_usage_hourly.platform_cost")
	require.Contains(t, usageSubsiteHourlyUpsertSQL, "AND scl.source_type IN "+subsiteOwnerCostLedgerSourceTypes)
	require.Contains(t, usageSubsiteHourlyUpsertSQL, "ORDER BY scl.id ASC")
	require.Contains(t, usageSubsiteHourlyUpsertSQL, "LIMIT 1")
	require.Contains(t, usageSubsiteHourlyUpsertSQL, "ON ul.subsite_id IS DISTINCT FROM u.subsite_id AND ul.request_id <> ''")
	require.Contains(t, usageSubsiteHourlyUpsertSQL, "WHEN ul.subsite_id = u.subsite_id THEN")
	require.Contains(t, usageSubsiteHourlyUpsertSQL, "COALESCE(ul.account_stats_cost, ul.total_cost) * COALESCE(ul.account_rate_multiplier, 1)")
	require.Contains(t, usageSubsiteHourlyUpsertSQL, "ELSE COALESCE(scl.platform_cost, ul.actual_cost)")
	require.Contains(t, usageSubsiteHourlyUpsertSQL, "END, 8)), 0)::numeric(20, 8) AS owner_cost")
}

func TestSumSubsiteOwnerUsageCost_UsesRollupAndRawEdgesAndGuardsFilters(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 25, 0, 0, time.UTC)
	cutoff := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	t.Run("subsite-only window merges usage_subsite_hourly.owner_cost with <1h raw head and tail", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		start := time.Date(2026, 12, 5, 6, 15, 0, 0, time.UTC)
		from := time.Date(2026, 12, 5, 7, 0, 0, 0, time.UTC)
		end := now

		expectCoverageWindowSQL(mock, now, from.Add(-time.Hour), from, cutoff, rollupCoverageColSubsite, true)
		mock.ExpectQuery(`SELECT COALESCE\(SUM\(owner_cost\), 0\)::double precision FROM usage_subsite_hourly WHERE subsite_id = \$1 AND bucket_start >= \$2 AND bucket_start < \$3`).
			WithArgs(int64(7), instant(from), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow(12.12345678))
		// Head [06:15, 07:00) raw lookup (resolveSubsiteUsageUserIDs -> empty? no, simulate users [101])
		mock.ExpectQuery(`SELECT id FROM users WHERE subsite_id = \$1 LIMIT \$2`).
			WithArgs(int64(7), maxSubsiteUsageUserIDs+1).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(101)))
		mock.ExpectQuery(`FROM usage_logs.*LEFT JOIN LATERAL`).
			WithArgs("{101}", instant(start), instant(from), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow(0.50000001))
		// Tail [10:00, 10:25) raw lookup
		mock.ExpectQuery(`SELECT id FROM users WHERE subsite_id = \$1 LIMIT \$2`).
			WithArgs(int64(7), maxSubsiteUsageUserIDs+1).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(101)))
		mock.ExpectQuery(`FROM usage_logs.*LEFT JOIN LATERAL`).
			WithArgs("{101}", instant(cutoff), instant(end), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow(0.25000002))

		total, err := repo.SumSubsiteOwnerUsageCost(ctx, 7, UsageLogFilters{
			UserSubsiteID: 7, StartTime: &start, EndTime: &end,
		})
		require.NoError(t, err)
		require.InDelta(t, 12.87345681, total, 1e-12)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("extra filter bypasses usage_subsite_hourly directly to raw", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		start := time.Date(2026, 12, 5, 6, 0, 0, 0, time.UTC)
		end := cutoff
		mock.ExpectQuery(`SELECT id FROM users WHERE subsite_id = \$1 LIMIT \$2`).
			WithArgs(int64(7), maxSubsiteUsageUserIDs+1).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(101)))
		mock.ExpectQuery(`FROM usage_logs.*LEFT JOIN LATERAL`).
			WithArgs("{101}", "claude-sonnet", instant(start), instant(end), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow(1.23456789))

		total, err := repo.SumSubsiteOwnerUsageCost(ctx, 7, UsageLogFilters{
			UserSubsiteID: 7, Model: "claude-sonnet", StartTime: &start, EndTime: &end,
		})
		require.NoError(t, err)
		require.InDelta(t, 1.23456789, total, 1e-12)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("missing usage_subsite_hourly table (42P01) falls back cleanly to raw", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		start := time.Date(2026, 12, 5, 6, 0, 0, 0, time.UTC)
		end := cutoff
		expectCoverageWindowSQL(mock, now, start, start, cutoff, rollupCoverageColSubsite, true)
		mock.ExpectQuery(`FROM usage_subsite_hourly`).
			WillReturnError(&pq.Error{Code: "42P01", Message: "relation usage_subsite_hourly does not exist"})
		mock.ExpectQuery(`SELECT id FROM users WHERE subsite_id = \$1 LIMIT \$2`).
			WithArgs(int64(7), maxSubsiteUsageUserIDs+1).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(101)))
		mock.ExpectQuery(`FROM usage_logs.*LEFT JOIN LATERAL`).
			WithArgs("{101}", instant(start), instant(end), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow(3.45678901))

		total, err := repo.SumSubsiteOwnerUsageCost(ctx, 7, UsageLogFilters{
			UserSubsiteID: 7, StartTime: &start, EndTime: &end,
		})
		require.NoError(t, err)
		require.InDelta(t, 3.45678901, total, 1e-12)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestGetStatsWithFilters_SubsiteSummaryUsesUsageSubsiteHourly(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 25, 0, 0, time.UTC)
	start := time.Date(2026, 12, 5, 6, 0, 0, 0, time.UTC)
	cutoff := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.SetDashboardRollupReadEnabled(true)
	repo.clock = func() time.Time { return now }

	// Must NOT use usage_subsite_hourly when OmitAccountCost=false (table has owner_cost, not account_cost)
	// or when UserID > 0 or StatsScope != StatsScopeSummary.
	for _, f := range []UsageLogFilters{
		{UserSubsiteID: 7, StartTime: &start, EndTime: &now, StatsScope: usagestats.StatsScopeSummary, OmitAccountCost: false},
		{UserSubsiteID: 7, UserID: 11, StartTime: &start, EndTime: &now, StatsScope: usagestats.StatsScopeSummary, OmitAccountCost: true},
		{UserSubsiteID: 7, StartTime: &start, EndTime: &now, StatsScope: "", OmitAccountCost: true},
	} {
		_, covered, err := repo.GetStatsWithRollups(ctx, f)
		require.NoError(t, err)
		require.False(t, covered)
	}

	// Eligible subsite summary merges usage_subsite_hourly + <1h raw tail.
	expectCoverageWindowSQL(mock, now, start, start, cutoff, rollupCoverageColSubsite, true)
	mock.ExpectQuery(`FROM usage_subsite_hourly\s+WHERE subsite_id = \$1 AND bucket_start >= \$2 AND bucket_start < \$3`).
		WithArgs(int64(7), instant(start), instant(cutoff)).
		WillReturnRows(sqlmock.NewRows([]string{"r", "in", "out", "cc", "cr", "cost", "actual", "dur", "dur_n"}).
			AddRow(int64(10), int64(100), int64(200), int64(5), int64(5), 3.0, 2.5, int64(1000), int64(10)))
	mock.ExpectQuery(`SELECT id FROM users WHERE subsite_id = \$1 LIMIT \$2`).
		WithArgs(int64(7), maxSubsiteUsageUserIDs+1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(101)))
	mock.ExpectQuery(`FROM usage_logs`).
		WithArgs("{101}", instant(cutoff), instant(now)).
		WillReturnRows(sqlmock.NewRows([]string{"r", "in", "out", "cc", "cr", "cost", "actual", "acc", "dur", "dur_n"}).
			AddRow(int64(2), int64(20), int64(30), int64(0), int64(0), 0.6, 0.5, 0.0, int64(800), int64(2)))

	got, err := repo.GetStatsWithFilters(ctx, UsageLogFilters{
		UserSubsiteID:   7,
		StartTime:       &start,
		EndTime:         &now,
		StatsScope:      usagestats.StatsScopeSummary,
		OmitAccountCost: true,
	})
	require.NoError(t, err)
	require.Equal(t, int64(12), got.TotalRequests)
	require.Equal(t, int64(360), got.TotalTokens)
	require.InDelta(t, 3.0, got.TotalActualCost, 1e-9)
	require.InDelta(t, 150.0, got.AverageDurationMs, 1e-9)
	require.NotNil(t, got.TotalAccountCost)
	require.Zero(t, *got.TotalAccountCost)
	require.NoError(t, mock.ExpectationsWereMet())
}
