package repository

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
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
	require.Contains(t, usageSubsiteHourlyUpsertSQL, "WITH agg AS MATERIALIZED (")
	require.Contains(t, usageSubsiteHourlyUpsertSQL, "DELETE FROM usage_subsite_hourly t")
	require.Contains(t, usageSubsiteHourlyUpsertSQL, "WHERE a.bucket_start = t.bucket_start AND a.subsite_id = t.subsite_id")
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

		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, from.Add(-time.Hour), from, cutoff, rollupCoverageColSubsite, true)
		mock.ExpectQuery(`SELECT computed_at FROM usage_subsite_hourly WHERE subsite_id = \$1 AND bucket_start = TIMESTAMPTZ 'epoch'`).
			WithArgs(int64(7)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`SELECT COALESCE\(SUM\(owner_cost\), 0\)::double precision FROM usage_subsite_hourly WHERE subsite_id = \$1 AND bucket_start >= \$2 AND bucket_start < \$3 AND bucket_start > TIMESTAMPTZ 'epoch'`).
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
		mock.ExpectRollback()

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
		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, start, start, cutoff, rollupCoverageColSubsite, true)
		mock.ExpectQuery(`FROM usage_subsite_hourly`).
			WillReturnError(&pq.Error{Code: "42P01", Message: "relation usage_subsite_hourly does not exist"})
		mock.ExpectRollback()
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

	// Eligible subsite summary merges usage_subsite_hourly + <1h raw tail inside a snapshot tx.
	mock.ExpectBegin()
	expectCoverageWindowSQL(mock, now, start, start, cutoff, rollupCoverageColSubsite, true)
	mock.ExpectQuery(`SELECT computed_at FROM usage_subsite_hourly WHERE subsite_id = \$1 AND bucket_start = TIMESTAMPTZ 'epoch'`).
		WithArgs(int64(7)).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`FROM usage_subsite_hourly\s+WHERE subsite_id = \$1 AND bucket_start >= \$2 AND bucket_start < \$3 AND bucket_start > TIMESTAMPTZ 'epoch'`).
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
	mock.ExpectRollback()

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

// TestSubsiteMembershipChangeInvalidatesSubsiteRollupsAndStopsDisclosure verifies
// CWE-863 defense with per-subsite isolation: mutating users.subsite_id deletes
// only the affected subsite's usage_subsite_hourly rows and writes an epoch
// sentinel for that subsite, leaving unrelated subsites' rollups and global
// subsite_computed_at intact.
func TestSubsiteMembershipChangeInvalidatesSubsiteRollupsAndStopsDisclosure(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	ctx := context.Background()

	expectPerSubsiteInvalidation := func(mock sqlmock.Sqlmock, sidsArg string) {
		mock.ExpectExec(`(?s)pg_advisory_xact_lock_shared\(hashtext\('usage_subsite_hourly_membership'\)\).*pg_advisory_xact_lock\(hashtext\('usage_subsite_hourly_membership:' \|\| o\.sid::text\)\)`).
			WithArgs(sidsArg).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`SAVEPOINT usage_subsite_hourly_invalidate`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`(?s)DELETE FROM usage_subsite_hourly\s+WHERE subsite_id = ANY\(\$1::bigint\[\]\)\s+AND bucket_start > TIMESTAMPTZ 'epoch'`).
			WithArgs(sidsArg).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO usage_subsite_hourly \(subsite_id, bucket_start, computed_at\).*TIMESTAMPTZ 'epoch', clock_timestamp\(\)`).
			WithArgs(sidsArg).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`RELEASE SAVEPOINT usage_subsite_hourly_invalidate`).
			WillReturnResult(sqlmock.NewResult(0, 0))
	}

	t.Run("BindUserSubsiteIfEmpty invalidates only target subsite in tx when row updated", func(t *testing.T) {
		db, mock := newSQLMock(t)
		subRepo, ok := NewSubsiteRepository(db).(*subsiteRepository)
		require.True(t, ok)

		// Row updated -> must invalidate only subsite 7 inside same tx.
		mock.ExpectBegin()
		mock.ExpectExec(`(?s)UPDATE users SET subsite_id = \$2, updated_at = NOW\(\)\s+WHERE id = \$1 AND subsite_id IS NULL AND deleted_at IS NULL`).
			WithArgs(int64(42), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		expectPerSubsiteInvalidation(mock, "{7}")
		mock.ExpectCommit()

		bound, err := subRepo.BindUserSubsiteIfEmpty(ctx, 42, 7)
		require.NoError(t, err)
		require.True(t, bound)

		// No-op bind (user already bound) -> must NOT issue invalidation SQL.
		mock.ExpectBegin()
		mock.ExpectExec(`(?s)UPDATE users SET subsite_id = \$2, updated_at = NOW\(\)\s+WHERE id = \$1 AND subsite_id IS NULL AND deleted_at IS NULL`).
			WithArgs(int64(42), int64(8)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()

		bound2, err := subRepo.BindUserSubsiteIfEmpty(ctx, 42, 8)
		require.NoError(t, err)
		require.False(t, bound2)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("membership removal isolates invalidation to subsite 7 while preserving subsite 8 rollups and allowing post-rebuild recovery", func(t *testing.T) {
		db, mock := newSQLMock(t)
		subRepo, ok := NewSubsiteRepository(db).(*subsiteRepository)
		require.True(t, ok)
		usageRepo := newUsageLogRepositoryWithSQL(nil, db)
		usageRepo.SetDashboardRollupReadEnabled(true)

		now := time.Date(2026, 12, 5, 10, 25, 0, 0, time.UTC)
		usageRepo.clock = func() time.Time { return now }
		start := time.Date(2026, 12, 5, 6, 0, 0, 0, time.UTC)
		cutoff := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
		end := now
		invalidatedAt := time.Date(2026, 12, 5, 10, 10, 0, 0, time.UTC)

		// Step 1: Member 101 leaves subsite 7 -> ClearUserSubsiteID captures prior subsite_id=7 and invalidates ONLY subsite 7.
		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT t\.id\s+FROM teams t.*FOR UPDATE`).WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(`(?s)SELECT tm\.id\s+FROM team_members tm.*FOR UPDATE`).WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(regexp.QuoteMeta(`SELECT id FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).WithArgs(int64(101)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM teams WHERE owner_user_id = $1 AND subsite_id IS NOT NULL AND deleted_at IS NULL LIMIT 1 FOR UPDATE`)).WithArgs(int64(101)).WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_members tm`)).WithArgs(int64(101)).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE api_keys k`)).WithArgs(int64(101)).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_invitations ti`)).WithArgs(int64(101)).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`(?s)UPDATE users u\s+SET subsite_id = NULL, updated_at = NOW\(\).*RETURNING prev\.subsite_id`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"subsite_id"}).AddRow(int64(7)))
		expectPerSubsiteInvalidation(mock, "{7}")
		mock.ExpectCommit()

		require.NoError(t, subRepo.ClearUserSubsiteID(ctx, 101))

		// Step 2: Subsite 7 summary read sees sentinel invalidatedAt >= MIN(subsite_computed_at) -> falls back to live members (empty -> zero usage).
		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, start, start, cutoff, rollupCoverageColSubsite, true)
		mock.ExpectQuery(`SELECT computed_at FROM usage_subsite_hourly WHERE subsite_id = \$1 AND bucket_start = TIMESTAMPTZ 'epoch'`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"computed_at"}).AddRow(invalidatedAt))
		mock.ExpectQuery(`SELECT COALESCE\(MIN\(subsite_computed_at\), TIMESTAMPTZ 'epoch'\) > \$1 FROM usage_dashboard_hourly_dimension_coverage WHERE bucket_start >= \$2 AND bucket_start < \$3`).
			WithArgs(instant(invalidatedAt), instant(start), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"rebuilt"}).AddRow(false))
		mock.ExpectRollback()
		mock.ExpectQuery(`SELECT id FROM users WHERE subsite_id = \$1 LIMIT \$2`).
			WithArgs(int64(7), maxSubsiteUsageUserIDs+1).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))

		stats, err := usageRepo.GetStatsWithFilters(ctx, UsageLogFilters{
			UserSubsiteID:   7,
			StartTime:       &start,
			EndTime:         &end,
			StatsScope:      usagestats.StatsScopeSummary,
			OmitAccountCost: true,
		})
		require.NoError(t, err)
		require.Zero(t, stats.TotalRequests)
		require.Zero(t, stats.TotalActualCost)

		// Step 3: Unrelated subsite 8 has NO sentinel row -> keeps 100% of its historical usage_subsite_hourly rollups!
		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, start, start, cutoff, rollupCoverageColSubsite, true)
		mock.ExpectQuery(`SELECT computed_at FROM usage_subsite_hourly WHERE subsite_id = \$1 AND bucket_start = TIMESTAMPTZ 'epoch'`).
			WithArgs(int64(8)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`SELECT COALESCE\(SUM\(owner_cost\), 0\)::double precision FROM usage_subsite_hourly WHERE subsite_id = \$1 AND bucket_start >= \$2 AND bucket_start < \$3 AND bucket_start > TIMESTAMPTZ 'epoch'`).
			WithArgs(int64(8), instant(start), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow(42.5))
		mock.ExpectQuery(`SELECT id FROM users WHERE subsite_id = \$1 LIMIT \$2`).
			WithArgs(int64(8), maxSubsiteUsageUserIDs+1).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectRollback()

		sub8Cost, err := usageRepo.SumSubsiteOwnerUsageCost(ctx, 8, UsageLogFilters{
			UserSubsiteID: 8,
			StartTime:     &start,
			EndTime:       &end,
		})
		require.NoError(t, err)
		require.InDelta(t, 42.5, sub8Cost, 1e-12)

		// Step 4: Subsite 7 owner-cost read for a rebuilt window (MIN(subsite_computed_at) > invalidatedAt) immediately re-enters rollups.
		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, start, start, cutoff, rollupCoverageColSubsite, true)
		mock.ExpectQuery(`SELECT computed_at FROM usage_subsite_hourly WHERE subsite_id = \$1 AND bucket_start = TIMESTAMPTZ 'epoch'`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"computed_at"}).AddRow(invalidatedAt))
		mock.ExpectQuery(`SELECT COALESCE\(MIN\(subsite_computed_at\), TIMESTAMPTZ 'epoch'\) > \$1 FROM usage_dashboard_hourly_dimension_coverage WHERE bucket_start >= \$2 AND bucket_start < \$3`).
			WithArgs(instant(invalidatedAt), instant(start), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"rebuilt"}).AddRow(true))
		mock.ExpectQuery(`SELECT COALESCE\(SUM\(owner_cost\), 0\)::double precision FROM usage_subsite_hourly WHERE subsite_id = \$1 AND bucket_start >= \$2 AND bucket_start < \$3 AND bucket_start > TIMESTAMPTZ 'epoch'`).
			WithArgs(int64(7), instant(start), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow(11.25))
		mock.ExpectQuery(`SELECT id FROM users WHERE subsite_id = \$1 LIMIT \$2`).
			WithArgs(int64(7), maxSubsiteUsageUserIDs+1).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectRollback()

		sub7RebuiltCost, err := usageRepo.SumSubsiteOwnerUsageCost(ctx, 7, UsageLogFilters{
			UserSubsiteID: 7,
			StartTime:     &start,
			EndTime:       &end,
		})
		require.NoError(t, err)
		require.InDelta(t, 11.25, sub7RebuiltCost, 1e-12)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestLateSubsiteCommissionLedgerCommitInvalidatesClosedHour(t *testing.T) {
	useRollupTestTimezone(t, "Asia/Shanghai")
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 0, 1, 0, time.UTC)
	uid := int64(50)
	gid := int64(10)

	t.Run("late consumption ledger commit in closed hour invalidates only that hour atomically", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
		require.True(t, ok)
		repo.clock = func() time.Time { return now }

		occurredAt := time.Date(2026, 12, 5, 9, 59, 59, 0, time.UTC)
		wantFloor := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)

		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(901)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT frozen_commission::text, available_commission::text, total_earned::text, debt_balance::text`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"f", "a", "e", "d"}).AddRow("0", "0", "0", "0"))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_wallets`)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)pg_advisory_xact_lock_shared\(hashtext\('usage_subsite_hourly_membership'\)\).*pg_advisory_xact_lock\(hashtext\('usage_subsite_hourly_membership:' \|\| \$1::text\)\)`).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`SAVEPOINT usage_subsite_hourly_hour_invalidate`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`(?s)UPDATE usage_dashboard_hourly_dimension_coverage\s+SET subsite_computed_at = NULL`).
			WithArgs(instant(occurredAt), "Asia/Shanghai", instant(wantFloor)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)DELETE FROM usage_subsite_hourly\s+WHERE subsite_id = \$1\s+AND bucket_start > TIMESTAMPTZ 'epoch'`).
			WithArgs(int64(7), instant(occurredAt), "Asia/Shanghai", instant(wantFloor)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`RELEASE SAVEPOINT usage_subsite_hourly_hour_invalidate`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()

		inserted, err := repo.CreditFrozenCommissionAtomic(ctx, service.SubsiteCommissionCreditInput{
			SubsiteID:    7,
			SourceType:   service.SubsiteLedgerSourceUsage,
			SourceRefID:  "req-late-boundary-1",
			UserID:       &uid,
			GroupID:      &gid,
			FundingScope: service.SubsiteCommissionFundingScopePersonal,
			BilledAmount: decimal.NewFromInt(2),
			PlatformCost: decimal.NewFromInt(1),
			SpreadAmount: decimal.NewFromInt(1),
			FreezeDays:   7,
			OccurredAt:   occurredAt,
		})
		require.NoError(t, err)
		require.True(t, inserted)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("late consumption ledger ignores missing table/column (42703) cleanly via savepoint", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
		require.True(t, ok)
		repo.clock = func() time.Time { return now }

		occurredAt := time.Date(2026, 12, 5, 9, 45, 0, 0, time.UTC)
		wantFloor := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)

		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(902)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT frozen_commission::text, available_commission::text, total_earned::text, debt_balance::text`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"f", "a", "e", "d"}).AddRow("0", "0", "0", "0"))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_wallets`)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)pg_advisory_xact_lock_shared\(hashtext\('usage_subsite_hourly_membership'\)\)`).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`SAVEPOINT usage_subsite_hourly_hour_invalidate`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`(?s)UPDATE usage_dashboard_hourly_dimension_coverage\s+SET subsite_computed_at = NULL`).
			WithArgs(instant(occurredAt), "Asia/Shanghai", instant(wantFloor)).
			WillReturnError(&pq.Error{Code: "42703", Message: "column subsite_computed_at does not exist"})
		mock.ExpectExec(`ROLLBACK TO SAVEPOINT usage_subsite_hourly_hour_invalidate`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`RELEASE SAVEPOINT usage_subsite_hourly_hour_invalidate`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()

		inserted, err := repo.CreditFrozenCommissionAtomic(ctx, service.SubsiteCommissionCreditInput{
			SubsiteID:    7,
			SourceType:   service.SubsiteLedgerSourceVideo,
			SourceRefID:  "req-late-video-1",
			UserID:       &uid,
			GroupID:      &gid,
			FundingScope: service.SubsiteCommissionFundingScopePersonal,
			BilledAmount: decimal.NewFromInt(2),
			PlatformCost: decimal.NewFromInt(1),
			SpreadAmount: decimal.NewFromInt(1),
			FreezeDays:   7,
			OccurredAt:   occurredAt,
		})
		require.NoError(t, err)
		require.True(t, inserted)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("live open-hour consumption commit issues zero extra invalidation queries", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
		require.True(t, ok)
		repo.clock = func() time.Time { return now }

		openHourOccurredAt := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(903)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT frozen_commission::text, available_commission::text, total_earned::text, debt_balance::text`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"f", "a", "e", "d"}).AddRow("0", "0", "0", "0"))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_wallets`)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		inserted, err := repo.CreditFrozenCommissionAtomic(ctx, service.SubsiteCommissionCreditInput{
			SubsiteID:    7,
			SourceType:   service.SubsiteLedgerSourceUsage,
			SourceRefID:  "req-live-open-1",
			UserID:       &uid,
			GroupID:      &gid,
			FundingScope: service.SubsiteCommissionFundingScopePersonal,
			BilledAmount: decimal.NewFromInt(2),
			PlatformCost: decimal.NewFromInt(1),
			SpreadAmount: decimal.NewFromInt(1),
			FreezeDays:   7,
			OccurredAt:   openHourOccurredAt,
		})
		require.NoError(t, err)
		require.True(t, inserted)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
