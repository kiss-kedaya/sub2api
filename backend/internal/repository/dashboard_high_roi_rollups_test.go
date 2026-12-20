package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func expectCoverageWindowSQL(mock sqlmock.Sqlmock, watermark, coverageStart, from, cutoff time.Time, coverageCol string, complete bool) {
	mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark`).
		WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(watermark))
	mock.ExpectQuery(`SELECT COALESCE\(MIN\(bucket_start\), TIMESTAMPTZ 'epoch'\) FROM usage_dashboard_hourly_dimension_coverage WHERE ` + coverageCol + ` IS NOT NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(coverageStart))
	mock.ExpectQuery(`(?s)SELECT NOT EXISTS .*AND c\.`+coverageCol+` IS NOT NULL`).
		WithArgs(instant(from), instant(cutoff)).
		WillReturnRows(sqlmock.NewRows([]string{"complete"}).AddRow(complete))
}

func expectCheckedCoverageWindowSQL(mock sqlmock.Sqlmock, watermark, coverageStart, from, cutoff time.Time, coverageCol string, missing ...time.Time) {
	mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark`).
		WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(watermark))
	mock.ExpectQuery(`SELECT COALESCE\(MIN\(bucket_start\), TIMESTAMPTZ 'epoch'\) FROM usage_dashboard_hourly_dimension_coverage WHERE ` + coverageCol + ` IS NOT NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(coverageStart))
	rows := sqlmock.NewRows([]string{"bucket_start"})
	for _, h := range missing {
		rows.AddRow(h)
	}
	mock.ExpectQuery(`(?s)SELECT hours\.bucket_start.*AND c\.`+coverageCol+` IS NOT NULL.*LIMIT \$3`).
		WithArgs(instant(from), instant(cutoff), defaultRollupMaxMissingHours+1).
		WillReturnRows(rows)
}

func TestHighROIMigrationsSchemaAndInvariants(t *testing.T) {
	for _, tc := range []struct {
		file     string
		mustHave []string
		mustNot  []string
	}{
		{
			file: "419_usage_api_key_hourly.sql",
			mustHave: []string{
				"SET LOCAL lock_timeout = '5s';",
				"CREATE TABLE IF NOT EXISTS usage_api_key_hourly",
				"PRIMARY KEY (api_key_id, bucket_start)",
				"user_id BIGINT NOT NULL DEFAULT 0",
				"NUMERIC(20, 10)",
				"ON usage_api_key_hourly (bucket_start)",
			},
		},
		{
			file: "420_usage_api_key_daily.sql",
			mustHave: []string{
				"SET LOCAL lock_timeout = '5s';",
				"CREATE TABLE IF NOT EXISTS usage_api_key_daily",
				"bucket_date DATE NOT NULL",
				"PRIMARY KEY (api_key_id, bucket_date)",
				"ON usage_api_key_daily (bucket_date)",
			},
		},
		{
			file: "421_usage_account_hourly.sql",
			mustHave: []string{
				"SET LOCAL lock_timeout = '5s';",
				"CREATE TABLE IF NOT EXISTS usage_account_hourly",
				"PRIMARY KEY (account_id, bucket_start)",
				"ON usage_account_hourly (bucket_start)",
			},
			mustNot: []string{"user_id"},
		},
		{
			file: "423_dashboard_rollup_coverage_columns.sql",
			mustHave: []string{
				"SET LOCAL lock_timeout = '5s';",
				"ALTER TABLE usage_dashboard_hourly_dimension_coverage",
				"ADD COLUMN IF NOT EXISTS api_key_computed_at TIMESTAMPTZ",
				"ADD COLUMN IF NOT EXISTS account_computed_at TIMESTAMPTZ",
				"ADD COLUMN IF NOT EXISTS subsite_computed_at TIMESTAMPTZ",
			},
		},
	} {
		t.Run(tc.file, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("..", "..", "migrations", tc.file))
			require.NoError(t, err)
			sqlText := string(raw)
			for _, want := range tc.mustHave {
				require.Contains(t, sqlText, want)
			}
			for _, forbid := range tc.mustNot {
				require.NotContains(t, sqlText, forbid)
			}
		})
	}
}

func TestAggregateRange_ClosedHourGateSkipsOpenHourAndRunsFreshVsRecomputeDimensionSQL(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	ctx := context.Background()

	t.Run("minute tick strictly inside open hour skips dimension and 4 new rollups", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := newDashboardAggregationRepositoryWithSQL(db)
		repo.SetDashboardDimensionRollupsEnabled(true)
		now := time.Date(2026, 12, 5, 10, 15, 0, 0, time.UTC)
		repo.clock = func() time.Time { return now }

		mock.ExpectBegin()
		mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 0)) // SET LOCAL work_mem = '256MB'
		mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 5)) // hourly_users
		mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 5)) // daily_users
		mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 1)) // hourly (from hourly_users)
		mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 1)) // daily
		mock.ExpectCommit()

		require.NoError(t, repo.AggregateRange(ctx, now.Add(-2*time.Minute), now))
		require.NoError(t, mock.ExpectationsWereMet())

		joined := strings.Join(captured.queries, "\n")
		require.NotContains(t, joined, "usage_dashboard_hourly_dimensions")
		require.NotContains(t, joined, "usage_api_key_hourly")
		require.NotContains(t, joined, "usage_api_key_daily")
		require.NotContains(t, joined, "usage_account_hourly")
		require.NotContains(t, joined, "usage_subsite_hourly")
		// Transaction-local work_mem must apply before insertHourlyActiveUsers even when closed-hour rollups are skipped.
		require.Equal(t, "SET LOCAL work_mem = '256MB'", captured.queries[0])
		require.Equal(t, 1, strings.Count(joined, "SET LOCAL work_mem"))
		// insertHourlyActiveUsers must prune deleted users in [start, end) in a single CTE.
		require.Contains(t, captured.queries[1], "WITH agg AS MATERIALIZED (")
		require.Contains(t, captured.queries[1], "DELETE FROM usage_dashboard_hourly_users u")
		require.Contains(t, captured.queries[1], "WHERE a.bucket_start = u.bucket_start AND a.user_id = u.user_id")
		// upsertHourlyAggregates must read from usage_dashboard_hourly_users (zero second scan of usage_logs) and prune vanished hours.
		require.Contains(t, captured.queries[3], "FROM usage_dashboard_hourly_users")
		require.NotContains(t, captured.queries[3], "FROM usage_logs")
		require.Contains(t, captured.queries[3], "DELETE FROM usage_dashboard_hourly h")
	})

	t.Run("hour close XX:00 runs fresh insert without LEFT JOIN cur and skips new open hour", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := newDashboardAggregationRepositoryWithSQL(db)
		repo.SetDashboardDimensionRollupsEnabled(true)
		now := time.Date(2026, 12, 5, 11, 0, 10, 0, time.UTC)
		repo.clock = func() time.Time { return now }

		closedStart := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
		closedEnd := time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC)

		mock.ExpectBegin()
		mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 0)) // SET LOCAL work_mem = '256MB'
		mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 5)) // hourly_users
		mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 5)) // daily_users
		mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 2)) // hourly
		mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 1)) // lockSubsiteHourlyMembership
		mock.ExpectQuery("x").WithArgs(instant(closedStart), instant(closedEnd)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectExec("x").WithArgs("UTC", instant(closedStart), instant(closedEnd)).WillReturnResult(sqlmock.NewResult(0, 15))
		mock.ExpectExec("x").WithArgs(instant(closedStart), instant(closedEnd)).WillReturnResult(sqlmock.NewResult(0, 1))                                                                                              // computed_at
		mock.ExpectExec("x").WithArgs(`{"2026-12-05"}`).WillReturnResult(sqlmock.NewResult(0, 1))                                                                                                                      // lockAPIKeyDailyDates
		mock.ExpectExec("x").WithArgs("UTC", instant(closedStart), instant(closedEnd)).WillReturnResult(sqlmock.NewResult(0, 3))                                                                                       // api_key_model_hourly
		mock.ExpectExec("x").WithArgs("UTC", instant(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)), instant(time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)), `{"2026-12-05"}`).WillReturnResult(sqlmock.NewResult(0, 3)) // api_key_model_daily
		mock.ExpectExec("x").WithArgs(instant(closedStart), instant(closedEnd)).WillReturnResult(sqlmock.NewResult(0, 1))                                                                                              // api_key_model_computed_at
		mock.ExpectExec("x").WithArgs(instant(closedStart), instant(closedEnd)).WillReturnResult(sqlmock.NewResult(0, 3))                                                                                              // api_key_hourly (from api_key_model_hourly)
		mock.ExpectExec("x").WithArgs("UTC", instant(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)), instant(time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC))).WillReturnResult(sqlmock.NewResult(0, 3))                   // api_key_daily
		mock.ExpectExec("x").WithArgs(instant(closedStart), instant(closedEnd)).WillReturnResult(sqlmock.NewResult(0, 1))                                                                                              // api_key_computed_at
		mock.ExpectExec("x").WithArgs("UTC", instant(closedStart), instant(closedEnd)).WillReturnResult(sqlmock.NewResult(0, 2))                                                                                       // account_hourly
		mock.ExpectExec("x").WithArgs("UTC", instant(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)), instant(time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)), `{"2026-12-05"}`).WillReturnResult(sqlmock.NewResult(0, 2)) // account_daily
		mock.ExpectExec("x").WithArgs(instant(closedStart), instant(closedEnd)).WillReturnResult(sqlmock.NewResult(0, 1))                                                                                              // account_computed_at
		mock.ExpectExec("x").WithArgs(instant(closedStart), instant(closedEnd)).WillReturnResult(sqlmock.NewResult(0, 1))                                                                                              // account_daily_computed_at
		mock.ExpectExec("x").WithArgs("UTC", instant(closedStart), instant(closedEnd)).WillReturnResult(sqlmock.NewResult(0, 4))                                                                                       // account_hourly_dimensions
		mock.ExpectExec("x").WithArgs(instant(closedStart), instant(closedEnd)).WillReturnResult(sqlmock.NewResult(0, 1))                                                                                              // account_dim_computed_at
		mock.ExpectExec("x").WithArgs(instant(closedStart), instant(closedEnd)).WillReturnResult(sqlmock.NewResult(0, 1))                                                                                              // account_dim_ext_computed_at
		mock.ExpectExec("x").WithArgs("UTC", instant(closedStart), instant(closedEnd)).WillReturnResult(sqlmock.NewResult(0, 7))                                                                                       // group_hourly_dimensions
		mock.ExpectExec("x").WithArgs(instant(closedStart), instant(closedEnd)).WillReturnResult(sqlmock.NewResult(0, 1))                                                                                              // group_dim_computed_at
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"snap"}).AddRow("100:100:"))                                                                                                                     // pg_current_snapshot
		mock.ExpectExec("x").WithArgs("UTC", instant(closedStart), instant(closedEnd)).WillReturnResult(sqlmock.NewResult(0, 1))                                                                                       // subsite_hourly
		mock.ExpectExec("x").WithArgs(instant(closedStart), instant(closedEnd), "100:100:").WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 1)) // daily
		mock.ExpectCommit()

		require.NoError(t, repo.AggregateRange(ctx, now.Add(-3*time.Minute), now))
		require.NoError(t, mock.ExpectationsWereMet())

		var dimSQL, dailyKeySQL, apiKeyLockSQL string
		for _, q := range captured.queries {
			if strings.Contains(q, "INSERT INTO usage_dashboard_hourly_dimensions") {
				dimSQL = q
			}
			if strings.Contains(q, "INSERT INTO usage_api_key_daily") {
				dailyKeySQL = q
			}
			if strings.Contains(q, "usage_api_key_daily:") {
				apiKeyLockSQL = q
			}
		}
		require.NotEmpty(t, dimSQL)
		require.NotContains(t, dimSQL, "LEFT JOIN usage_dashboard_hourly_dimensions cur", "fresh closed hour must skip 6-col LEFT JOIN cur")
		require.NotEmpty(t, dailyKeySQL)
		require.Contains(t, dailyKeySQL, "FROM usage_api_key_hourly", "usage_api_key_daily must aggregate strictly from usage_api_key_hourly")
		require.NotContains(t, dailyKeySQL, "FROM usage_logs")
		require.Contains(t, apiKeyLockSQL, "pg_advisory_xact_lock(hashtext('usage_api_key_daily:' || d))")
		require.Contains(t, apiKeyLockSQL, "ORDER BY d ASC")
	})

	t.Run("XX:02 lookback on existing closed hour keeps LEFT JOIN cur", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := newDashboardAggregationRepositoryWithSQL(db)
		repo.SetDashboardDimensionRollupsEnabled(true)
		now := time.Date(2026, 12, 5, 11, 1, 30, 0, time.UTC)
		repo.clock = func() time.Time { return now }

		closedStart := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
		closedEnd := time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC)

		mock.ExpectBegin()
		mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 0)) // SET LOCAL work_mem = '256MB'
		mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 5)) // hourly_users
		mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 5)) // daily_users
		mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 2)) // hourly
		mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 1)) // lockSubsiteHourlyMembership
		mock.ExpectQuery("x").WithArgs(instant(closedStart), instant(closedEnd)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		for range 18 {
			mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 1))
		}
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"snap"}).AddRow("100:100:"))
		for range 3 {
			mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 1))
		}
		mock.ExpectCommit()

		require.NoError(t, repo.AggregateRange(ctx, now.Add(-3*time.Minute), now))
		require.NoError(t, mock.ExpectationsWereMet())

		var dimSQL string
		for _, q := range captured.queries {
			if strings.Contains(q, "INSERT INTO usage_dashboard_hourly_dimensions") {
				dimSQL = q
			}
		}
		require.Contains(t, dimSQL, "LEFT JOIN usage_dashboard_hourly_dimensions cur", "existing hour recompute must preserve LEFT JOIN cur")
	})
}

func TestCleanupAggregatesPrunesAllHighROIRollupTables(t *testing.T) {
	const (
		expiredSubsiteInvPattern = `(?s)WITH victims AS \(\s*SELECT ctid\s+FROM usage_subsite_hourly_invalidations\s+WHERE bucket_start > TIMESTAMPTZ 'epoch' AND bucket_start < \$1\s+LIMIT \$2\s*\)\s*DELETE FROM usage_subsite_hourly_invalidations`
		epochSubsiteInvPattern   = `(?s)WITH current_cluster AS \(.*pg_control_system\(\).*victims AS \(.*WHERE inv\.bucket_start = TIMESTAMPTZ 'epoch'.*split_part\(c\.subsite_snapshot, '\|', 1\) = cur\.sys_id.*pg_visible_in_snapshot\(inv\.tx_xid, split_part\(c\.subsite_snapshot, '\|', 2\)::pg_snapshot\).*LIMIT \$1.*DELETE FROM usage_subsite_hourly_invalidations`
	)

	t.Run("normal retention deletes rollup tables first, then prunes invalidations in bounded batches and advisory-locked epoch tx", func(t *testing.T) {
		useRollupTestTimezone(t, "UTC")
		db, mock := newSQLMock(t)
		repo := newDashboardAggregationRepositoryWithSQL(db)
		hourlyCutoff := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
		dailyCutoff := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)

		// Tx 1: rollup table retention deletes (no usage_subsite_hourly_invalidations row locks held across Tx 1).
		mock.ExpectBegin()
		for _, tc := range []struct {
			pattern string
			arg     any
		}{
			{`DELETE FROM usage_dashboard_hourly WHERE bucket_start < \$1`, hourlyCutoff},
			{`DELETE FROM usage_dashboard_hourly_users WHERE bucket_start < \$1`, hourlyCutoff},
			{`DELETE FROM usage_dashboard_hourly_dimensions WHERE bucket_start < \$1`, hourlyCutoff},
			{`DELETE FROM usage_dashboard_hourly_dimension_coverage WHERE bucket_start < \$1`, hourlyCutoff},
			{`DELETE FROM usage_dashboard_hourly_dirty_buckets WHERE bucket_start < \$1`, hourlyCutoff},
			{`DELETE FROM usage_api_key_hourly WHERE bucket_start < \$1`, hourlyCutoff},
			{`DELETE FROM usage_api_key_model_hourly WHERE bucket_start < \$1`, hourlyCutoff},
			{`DELETE FROM usage_account_hourly WHERE bucket_start < \$1`, hourlyCutoff},
			{`DELETE FROM usage_account_hourly_dimensions WHERE bucket_start < \$1`, hourlyCutoff},
			{`DELETE FROM usage_group_hourly_dimensions WHERE bucket_start < \$1`, hourlyCutoff},
			{`DELETE FROM usage_subsite_hourly WHERE bucket_start < \$1`, hourlyCutoff},
			{`DELETE FROM usage_api_key_daily WHERE bucket_date < \$1::date`, "2026-09-01"},
			{`DELETE FROM usage_api_key_model_daily WHERE bucket_date < \$1::date`, "2026-09-01"},
			{`DELETE FROM usage_account_daily WHERE bucket_date < \$1::date`, "2026-09-01"},
			{`DELETE FROM usage_dashboard_daily WHERE bucket_date < \$1::date`, dailyCutoff},
			{`DELETE FROM usage_dashboard_daily_users WHERE bucket_date < \$1::date`, dailyCutoff},
		} {
			mock.ExpectExec(tc.pattern).WithArgs(tc.arg).WillReturnResult(sqlmock.NewResult(0, 1))
		}
		mock.ExpectCommit()

		// Step 2: bounded batch delete of expired per-hour invalidations outside Tx 1.
		mock.ExpectExec(expiredSubsiteInvPattern).
			WithArgs(hourlyCutoff, subsiteInvalidationCleanupBatchSize).
			WillReturnResult(sqlmock.NewResult(0, 1))

		// Tx 2: separate transaction acquires subsite rebuild advisory lock without holding earlier cleanup row locks.
		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock\(hashtext\('usage_subsite_hourly_membership'\)\)`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(epochSubsiteInvPattern).
			WithArgs(subsiteInvalidationCleanupBatchSize).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		require.NoError(t, repo.CleanupAggregates(context.Background(), hourlyCutoff, dailyCutoff))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("clamps usage_api_key_daily cutoff so daily never prunes days still covered by hourly", func(t *testing.T) {
		useRollupTestTimezone(t, "Asia/Shanghai")
		loc := timezone.Location()
		db, mock := newSQLMock(t)
		repo := newDashboardAggregationRepositoryWithSQL(db)

		// Hourly retains back to 2026-11-10 06:00 +08 while dailyCutoff asks for 2026-11-20 00:00 +08.
		// usage_api_key_daily must clamp to "2026-11-10" so hourly coverage never outlives daily rows.
		hourlyCutoff := time.Date(2026, 11, 10, 6, 0, 0, 0, loc)
		dailyCutoff := time.Date(2026, 11, 20, 0, 0, 0, 0, loc)

		mock.ExpectBegin()
		for _, pattern := range []string{
			`DELETE FROM usage_dashboard_hourly WHERE bucket_start < \$1`,
			`DELETE FROM usage_dashboard_hourly_users WHERE bucket_start < \$1`,
			`DELETE FROM usage_dashboard_hourly_dimensions WHERE bucket_start < \$1`,
			`DELETE FROM usage_dashboard_hourly_dimension_coverage WHERE bucket_start < \$1`,
			`DELETE FROM usage_dashboard_hourly_dirty_buckets WHERE bucket_start < \$1`,
			`DELETE FROM usage_api_key_hourly WHERE bucket_start < \$1`,
			`DELETE FROM usage_api_key_model_hourly WHERE bucket_start < \$1`,
			`DELETE FROM usage_account_hourly WHERE bucket_start < \$1`,
			`DELETE FROM usage_account_hourly_dimensions WHERE bucket_start < \$1`,
			`DELETE FROM usage_group_hourly_dimensions WHERE bucket_start < \$1`,
			`DELETE FROM usage_subsite_hourly WHERE bucket_start < \$1`,
		} {
			mock.ExpectExec(pattern).WithArgs(hourlyCutoff.UTC()).WillReturnResult(sqlmock.NewResult(0, 1))
		}
		mock.ExpectExec(`DELETE FROM usage_api_key_daily WHERE bucket_date < \$1::date`).
			WithArgs("2026-11-10").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM usage_api_key_model_daily WHERE bucket_date < \$1::date`).
			WithArgs("2026-11-10").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM usage_account_daily WHERE bucket_date < \$1::date`).
			WithArgs("2026-11-10").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM usage_dashboard_daily WHERE bucket_date < \$1::date`).
			WithArgs(dailyCutoff.UTC()).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM usage_dashboard_daily_users WHERE bucket_date < \$1::date`).
			WithArgs(dailyCutoff.UTC()).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		mock.ExpectExec(expiredSubsiteInvPattern).
			WithArgs(hourlyCutoff.UTC(), subsiteInvalidationCleanupBatchSize).
			WillReturnResult(sqlmock.NewResult(0, 0))

		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock\(hashtext\('usage_subsite_hourly_membership'\)\)`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(epochSubsiteInvPattern).
			WithArgs(subsiteInvalidationCleanupBatchSize).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()

		require.NoError(t, repo.CleanupAggregates(context.Background(), hourlyCutoff, dailyCutoff))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("paginates expired hourly invalidations and epoch markers across bounded batches", func(t *testing.T) {
		useRollupTestTimezone(t, "UTC")
		db, mock := newSQLMock(t)
		repo := newDashboardAggregationRepositoryWithSQL(db)
		hourlyCutoff := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
		dailyCutoff := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)

		mock.ExpectBegin()
		for range 16 {
			mock.ExpectExec(`DELETE FROM `).WillReturnResult(sqlmock.NewResult(0, 1))
		}
		mock.ExpectCommit()

		// Two bounded batches for expired per-hour markers.
		mock.ExpectExec(expiredSubsiteInvPattern).
			WithArgs(hourlyCutoff, subsiteInvalidationCleanupBatchSize).
			WillReturnResult(sqlmock.NewResult(0, subsiteInvalidationCleanupBatchSize))
		mock.ExpectExec(expiredSubsiteInvPattern).
			WithArgs(hourlyCutoff, subsiteInvalidationCleanupBatchSize).
			WillReturnResult(sqlmock.NewResult(0, 42))

		// Two separate advisory-locked transactions for epoch markers.
		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock\(hashtext\('usage_subsite_hourly_membership'\)\)`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(epochSubsiteInvPattern).
			WithArgs(subsiteInvalidationCleanupBatchSize).
			WillReturnResult(sqlmock.NewResult(0, subsiteInvalidationCleanupBatchSize))
		mock.ExpectCommit()

		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock\(hashtext\('usage_subsite_hourly_membership'\)\)`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(epochSubsiteInvPattern).
			WithArgs(subsiteInvalidationCleanupBatchSize).
			WillReturnResult(sqlmock.NewResult(0, 3))
		mock.ExpectCommit()

		require.NoError(t, repo.CleanupAggregates(context.Background(), hourlyCutoff, dailyCutoff))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSplitCoveredDailyAndHourly_DSTAndPartialDays(t *testing.T) {
	t.Run("full normal day and multi-day edges in Asia/Shanghai", func(t *testing.T) {
		useRollupTestTimezone(t, "Asia/Shanghai")
		loc := timezone.Location()

		d1 := time.Date(2026, 12, 1, 0, 0, 0, 0, loc)
		d2 := time.Date(2026, 12, 2, 0, 0, 0, 0, loc)
		d4 := time.Date(2026, 12, 4, 0, 0, 0, 0, loc)

		full := splitCoveredDailyAndHourly(d1.UTC(), d2.UTC())
		require.True(t, full.hasDaily)
		require.Equal(t, "2026-12-01", full.dailyStartDate)
		require.Equal(t, "2026-12-02", full.dailyEndDate)
		require.Empty(t, full.hourlyRanges)

		partial := splitCoveredDailyAndHourly(d1.Add(time.Hour).UTC(), d2.UTC())
		require.False(t, partial.hasDaily, "23 of 24 hours must not read daily table")
		require.Len(t, partial.hourlyRanges, 1)

		mixed := splitCoveredDailyAndHourly(d1.Add(3*time.Hour).UTC(), d4.Add(5*time.Hour).UTC())
		require.True(t, mixed.hasDaily)
		require.Equal(t, "2026-12-02", mixed.dailyStartDate)
		require.Equal(t, "2026-12-04", mixed.dailyEndDate)
		require.Equal(t, []timeRange{
			{start: d1.Add(3 * time.Hour).UTC(), end: d2.UTC()},
			{start: d4.UTC(), end: d4.Add(5 * time.Hour).UTC()},
		}, mixed.hourlyRanges)
	})

	t.Run("DST fall-back 25h day requires all 25 hours before promoting to daily", func(t *testing.T) {
		useRollupTestTimezone(t, "America/New_York")
		// 2026-11-01 in America/New_York is 25 hours: 04:00 UTC -> 05:00 UTC next day.
		dayStart := time.Date(2026, 11, 1, 4, 0, 0, 0, time.UTC)

		only24h := splitCoveredDailyAndHourly(dayStart, dayStart.Add(24*time.Hour))
		require.False(t, only24h.hasDaily, "missing the 25th DST hour must stay on hourly")
		require.Len(t, only24h.hourlyRanges, 1)

		all25h := splitCoveredDailyAndHourly(dayStart, dayStart.Add(25*time.Hour))
		require.True(t, all25h.hasDaily)
		require.Equal(t, "2026-11-01", all25h.dailyStartDate)
		require.Equal(t, "2026-11-02", all25h.dailyEndDate)
		require.Empty(t, all25h.hourlyRanges)
	})

	t.Run("DST spring-forward 23h day promotes when all 23 hours covered", func(t *testing.T) {
		useRollupTestTimezone(t, "America/New_York")
		// 2026-03-08 in America/New_York is 23 hours: 05:00 UTC -> 04:00 UTC next day.
		dayStart := time.Date(2026, 3, 8, 5, 0, 0, 0, time.UTC)

		all23h := splitCoveredDailyAndHourly(dayStart, dayStart.Add(23*time.Hour))
		require.True(t, all23h.hasDaily)
		require.Equal(t, "2026-03-08", all23h.dailyStartDate)
		require.Equal(t, "2026-03-09", all23h.dailyEndDate)
		require.Empty(t, all23h.hourlyRanges)

		only22h := splitCoveredDailyAndHourly(dayStart.Add(time.Hour), dayStart.Add(23*time.Hour))
		require.False(t, only22h.hasDaily)
	})

	t.Run("sub-hour DST shift (Australia/Lord_Howe) stays safely on hourly", func(t *testing.T) {
		useRollupTestTimezone(t, "Australia/Lord_Howe")
		loc := timezone.Location()
		start := time.Date(2026, 4, 5, 0, 0, 0, 0, loc)
		end := time.Date(2026, 4, 6, 0, 0, 0, 0, loc)
		got := splitCoveredDailyAndHourly(start.UTC(), end.UTC())
		require.False(t, got.hasDaily)
		require.Len(t, got.hourlyRanges, 1)
	})

	t.Run("fractional fixed offset (Asia/Kolkata) promotes exact local day", func(t *testing.T) {
		useRollupTestTimezone(t, "Asia/Kolkata")
		loc := timezone.Location()
		start := time.Date(2026, 12, 5, 0, 0, 0, 0, loc)
		end := time.Date(2026, 12, 6, 0, 0, 0, 0, loc)
		got := splitCoveredDailyAndHourly(start.UTC(), end.UTC())
		require.True(t, got.hasDaily)
		require.Equal(t, "2026-12-05", got.dailyStartDate)
		require.Equal(t, "2026-12-06", got.dailyEndDate)
		require.Empty(t, got.hourlyRanges)
	})

	t.Run("America/Santiago midnight spring-forward falls back to hourly with zero skipped hours", func(t *testing.T) {
		useRollupTestTimezone(t, "America/Santiago")
		loc := timezone.Location()
		// 2025-09-07 00:00 does not exist in America/Santiago (clocks jump 00:00 -04 -> 01:00 -03).
		from := time.Date(2025, 9, 6, 0, 0, 0, 0, loc).UTC()
		cutoff := time.Date(2025, 9, 7, 1, 0, 0, 0, loc).UTC()
		got := splitCoveredDailyAndHourly(from, cutoff)
		require.False(t, got.hasDaily)
		require.Equal(t, []timeRange{{start: from, end: cutoff}}, got.hourlyRanges)
	})

	t.Run("America/Sao_Paulo midnight spring-forward terminates immediately without infinite loop", func(t *testing.T) {
		useRollupTestTimezone(t, "America/Sao_Paulo")
		loc := timezone.Location()
		// 2018-11-04 00:00 does not exist in America/Sao_Paulo (clocks jump 00:00 -03 -> 01:00 -02).
		from := time.Date(2018, 11, 3, 0, 0, 0, 0, loc).UTC()
		cutoff := time.Date(2018, 11, 5, 1, 0, 0, 0, loc).UTC()
		got := splitCoveredDailyAndHourly(from, cutoff)
		require.False(t, got.hasDaily)
		require.Equal(t, []timeRange{{start: from, end: cutoff}}, got.hourlyRanges)
		// Also verify localCalendarDatesInRange terminates and returns ascending civil dates.
		require.Equal(t, []string{"2018-11-03", "2018-11-04", "2018-11-05"}, localCalendarDatesInRange(from, cutoff))
	})

	t.Run("month boundary normalizes civil date addition cleanly", func(t *testing.T) {
		useRollupTestTimezone(t, "Asia/Shanghai")
		loc := timezone.Location()
		from := time.Date(2026, 11, 30, 3, 0, 0, 0, loc).UTC()
		cutoff := time.Date(2026, 12, 2, 5, 0, 0, 0, loc).UTC()
		got := splitCoveredDailyAndHourly(from, cutoff)
		require.True(t, got.hasDaily)
		require.Equal(t, "2026-12-01", got.dailyStartDate)
		require.Equal(t, "2026-12-02", got.dailyEndDate)
		require.Equal(t, []timeRange{
			{start: from, end: time.Date(2026, 12, 1, 0, 0, 0, 0, loc).UTC()},
			{start: time.Date(2026, 12, 2, 0, 0, 0, 0, loc).UTC(), end: cutoff},
		}, got.hourlyRanges)
	})
}

func TestGetBatchAPIKeyUsageStats_DailyHourlyRawMergeAndFallback(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	ctx := context.Background()

	t.Run("merges daily, hourly edge, and <1h raw head/tail while preserving per-ID Redis cache", func(t *testing.T) {
		cache, _ := newUsageStatsTestCache(t)
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.statsCache = cache
		repo.SetDashboardRollupReadEnabled(true)

		now := time.Date(2026, 12, 5, 10, 25, 0, 0, time.UTC)
		repo.clock = func() time.Time { return now }
		today := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
		closedStart := time.Date(2026, 12, 3, 2, 15, 0, 0, time.UTC)
		closedFrom := time.Date(2026, 12, 3, 3, 0, 0, 0, time.UTC)
		dayStart := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
		todayCutoff := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

		// Closed range [2026-12-03 02:15, 2026-12-05 00:00) inside REPEATABLE READ snapshot:
		//   raw head: [02:15, 03:00), hourly edge: [03:00, Dec 4 00:00), daily: [Dec 4, Dec 5)
		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, closedFrom, closedFrom, today, rollupCoverageColAPIKey, true)
		mock.ExpectQuery(`FROM usage_api_key_daily`).
			WithArgs("{7}", "2026-12-04", "2026-12-05").
			WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "cost"}).AddRow(int64(7), 10.0))
		mock.ExpectQuery(`FROM usage_api_key_hourly`).
			WithArgs("{7}", instant(closedFrom), instant(dayStart)).
			WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "cost"}).AddRow(int64(7), 2.5))
		mock.ExpectQuery(`FROM usage_logs`).
			WithArgs("{7}", instant(closedStart), instant(closedFrom)).
			WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "cost"}).AddRow(int64(7), 0.5))
		mock.ExpectRollback()

		// Live range [Dec 5 00:00, open) inside REPEATABLE READ snapshot: hourly [00:00, 10:00) + raw tail [10:00, open)
		mock.ExpectBegin()
		expectCheckedCoverageWindowSQL(mock, now, closedFrom, today, todayCutoff, rollupCoverageColAPIKey)
		mock.ExpectQuery(`FROM usage_api_key_hourly`).
			WithArgs("{7}", instant(today), instant(todayCutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "range_cost", "today_cost"}).AddRow(int64(7), 3.0, 3.0))
		mock.ExpectQuery(`FROM usage_logs`).
			WithArgs("{7}", instant(todayCutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "range_cost", "today_cost"}).AddRow(int64(7), 0.25, 0.25))
		mock.ExpectRollback()

		got, err := repo.GetBatchAPIKeyUsageStats(ctx, []int64{7}, closedStart, time.Time{})
		require.NoError(t, err)
		require.InDelta(t, 16.25, got[7].TotalActualCost, 1e-9)
		require.InDelta(t, 3.25, got[7].TodayActualCost, 1e-9)

		// Second call hits per-ID Redis cache with ZERO DB queries!
		cached, err := repo.GetBatchAPIKeyUsageStats(ctx, []int64{7}, closedStart, time.Time{})
		require.NoError(t, err)
		require.Equal(t, got, cached)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("missing coverage column (42703) or rollup table (42P01) rolls back snapshot and falls back cleanly to raw usage_logs", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		now := time.Date(2026, 12, 5, 10, 25, 0, 0, time.UTC)
		repo.clock = func() time.Time { return now }
		start := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
		end := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)

		// Case 1: 42703 on api_key_computed_at coverage lookup -> rolls back snapshot -> falls back to raw.
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark`).
			WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now))
		mock.ExpectQuery(`FROM usage_dashboard_hourly_dimension_coverage`).
			WillReturnError(&pq.Error{Code: "42703", Message: "column api_key_computed_at does not exist"})
		mock.ExpectRollback()
		mock.ExpectQuery(`FROM usage_logs`).
			WithArgs("{7}", instant(start), instant(end)).
			WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "cost"}).AddRow(int64(7), 4.2))

		got, err := repo.queryBatchAPIKeyActualCostRange(ctx, []int64{7}, start, end)
		require.NoError(t, err)
		require.InDelta(t, 4.2, got[7], 1e-9)

		// Case 2: 42P01 on usage_api_key_daily -> rolls back snapshot -> falls back to raw.
		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, start, start, end, rollupCoverageColAPIKey, true)
		mock.ExpectQuery(`FROM usage_api_key_daily`).
			WillReturnError(&pq.Error{Code: "42P01", Message: "relation usage_api_key_daily does not exist"})
		mock.ExpectRollback()
		mock.ExpectQuery(`FROM usage_logs`).
			WithArgs("{7}", instant(start), instant(end)).
			WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "cost"}).AddRow(int64(7), 8.4))

		got2, err := repo.queryBatchAPIKeyActualCostRange(ctx, []int64{7}, start, end)
		require.NoError(t, err)
		require.InDelta(t, 8.4, got2[7], 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestAPIKeyRollupReaders_24hDashboardAggregatedTrendAndStats(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 20, 0, 0, time.UTC)
	cutoff := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	t.Run("GetAPIKeysUsage24h reads hourly rollup plus <1h head and tail inside snapshot", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		since := time.Date(2026, 12, 4, 10, 20, 0, 0, time.UTC)
		from := time.Date(2026, 12, 4, 11, 0, 0, 0, time.UTC)
		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, from.Add(-time.Hour), from, cutoff, rollupCoverageColAPIKey, true)
		mock.ExpectQuery(`FROM usage_api_key_hourly`).
			WithArgs("{5,9}", instant(from), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "requests", "actual_cost"}).AddRow(int64(5), int64(20), 2.0))
		mock.ExpectQuery(`FROM usage_logs`).
			WithArgs("{5,9}", instant(since), instant(from)).
			WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "requests", "actual_cost"}).AddRow(int64(5), int64(2), 0.2))
		mock.ExpectQuery(`FROM usage_logs`).
			WithArgs("{5,9}", instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "requests", "actual_cost"}).AddRow(int64(5), int64(3), 0.3).AddRow(int64(9), int64(1), 0.1))
		mock.ExpectRollback()

		got, err := repo.GetAPIKeysUsage24h(ctx, []int64{9, 5}, since)
		require.NoError(t, err)
		require.Equal(t, int64(25), got[5].Requests)
		require.InDelta(t, 2.5, got[5].Cost, 1e-9)
		require.Equal(t, int64(1), got[9].Requests)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetAPIKeyDashboardStats mirrors hourly users with daily + hourly + tail inside snapshot", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		today := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
		windowStart := dashboardSubjectWindowStart(now, today)
		from := ceilLocalHour(windowStart)
		firstFullDay := time.Date(2026, 11, 6, 0, 0, 0, 0, time.UTC)

		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, from, from, cutoff, rollupCoverageColAPIKey, true)
		// Daily: 2026-11-06..2026-12-05
		mock.ExpectQuery(`FROM usage_api_key_daily`).
			WithArgs(int64(7), "2026-11-06", "2026-12-05").
			WillReturnRows(sqlmock.NewRows([]string{"r", "in", "out", "cc", "cr", "cost", "actual", "dur", "dur_n"}).
				AddRow(int64(100), int64(1000), int64(2000), int64(10), int64(20), 5.0, 4.0, int64(10000), int64(100)))
		// Hourly edge 1: Nov 5 11:00..Nov 6 00:00
		mock.ExpectQuery(`FROM usage_api_key_hourly`).
			WithArgs(int64(7), instant(from), instant(firstFullDay), instant(today)).
			WillReturnRows(sqlmock.NewRows([]string{"r", "in", "out", "cc", "cr", "cost", "actual", "dur", "dur_n", "tr", "tin", "tout", "tcc", "tcr", "tcost", "tactual"}).
				AddRow(int64(5), int64(50), int64(50), int64(0), int64(0), 0.5, 0.4, int64(500), int64(5), int64(0), int64(0), int64(0), int64(0), int64(0), 0.0, 0.0))
		// Hourly edge 2 (today closed): Dec 5 00:00..10:00
		mock.ExpectQuery(`FROM usage_api_key_hourly`).
			WithArgs(int64(7), instant(today), instant(cutoff), instant(today)).
			WillReturnRows(sqlmock.NewRows([]string{"r", "in", "out", "cc", "cr", "cost", "actual", "dur", "dur_n", "tr", "tin", "tout", "tcc", "tcr", "tcost", "tactual"}).
				AddRow(int64(10), int64(100), int64(100), int64(0), int64(0), 1.0, 0.8, int64(1000), int64(10), int64(10), int64(100), int64(100), int64(0), int64(0), 1.0, 0.8))
		// Raw head: Nov 5 10:20..11:00
		mock.ExpectQuery(`FROM usage_logs`).
			WithArgs(int64(7), instant(windowStart), instant(today), instant(from)).
			WillReturnRows(sqlmock.NewRows([]string{"r", "in", "out", "cc", "cr", "cost", "actual", "dur", "dur_n", "tr", "tin", "tout", "tcc", "tcr", "tcost", "tactual"}).
				AddRow(int64(1), int64(10), int64(10), int64(0), int64(0), 0.1, 0.1, int64(100), int64(1), int64(0), int64(0), int64(0), int64(0), int64(0), 0.0, 0.0))
		// Raw tail: Dec 5 10:00..open
		mock.ExpectQuery(`FROM usage_logs`).
			WithArgs(int64(7), instant(cutoff), instant(today)).
			WillReturnRows(sqlmock.NewRows([]string{"r", "in", "out", "cc", "cr", "cost", "actual", "dur", "dur_n", "tr", "tin", "tout", "tcc", "tcr", "tcost", "tactual"}).
				AddRow(int64(4), int64(40), int64(40), int64(0), int64(0), 0.4, 0.3, int64(400), int64(4), int64(4), int64(40), int64(40), int64(0), int64(0), 0.4, 0.3))
		mock.ExpectRollback()
		// RPM/TPM
		mock.ExpectQuery(`FROM usage_logs\s+WHERE created_at >= \$1 AND api_key_id = \$2`).
			WithArgs(sqlmock.AnyArg(), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"request_count", "token_count"}).AddRow(int64(10), int64(500)))

		got, err := repo.GetAPIKeyDashboardStats(ctx, 7)
		require.NoError(t, err)
		require.Equal(t, int64(120), got.TotalRequests)
		require.Equal(t, int64(14), got.TodayRequests)
		require.InDelta(t, 5.6, got.TotalActualCost, 1e-9)
		require.InDelta(t, 1.1, got.TodayActualCost, 1e-9)
		require.InDelta(t, 100.0, got.AverageDurationMs, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetAPIKeyStatsAggregated merges daily + hourly + raw tail inside snapshot", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		start := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
		end := now
		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, start, start, cutoff, rollupCoverageColAPIKey, true)
		mock.ExpectQuery(`FROM usage_api_key_daily`).
			WithArgs(int64(7), "2026-12-04", "2026-12-05").
			WillReturnRows(sqlmock.NewRows([]string{"r", "in", "out", "cc", "cr", "cost", "actual", "dur"}).
				AddRow(int64(10), int64(100), int64(200), int64(5), int64(5), 2.0, 1.5, int64(1000)))
		mock.ExpectQuery(`FROM usage_api_key_hourly`).
			WithArgs(int64(7), instant(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"r", "in", "out", "cc", "cr", "cost", "actual", "dur"}).
				AddRow(int64(5), int64(50), int64(50), int64(0), int64(0), 1.0, 0.8, int64(500)))
		mock.ExpectQuery(`FROM usage_logs`).
			WithArgs(int64(7), instant(cutoff), instant(end)).
			WillReturnRows(sqlmock.NewRows([]string{"r", "in", "out", "cc", "cr", "cost", "actual", "dur"}).
				AddRow(int64(5), int64(50), int64(50), int64(0), int64(0), 0.5, 0.4, int64(1500)))
		mock.ExpectRollback()

		got, err := repo.GetAPIKeyStatsAggregated(ctx, 7, start, end)
		require.NoError(t, err)
		require.Equal(t, int64(20), got.TotalRequests)
		require.Equal(t, int64(510), got.TotalTokens)
		require.InDelta(t, 2.7, got.TotalActualCost, 1e-9)
		require.InDelta(t, 150.0, got.AverageDurationMs, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetAPIKeyUsageTrend ranks top_keys in a single SQL CTE inside snapshot", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		start := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
		end := now
		today := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)

		mock.ExpectBegin()
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now))
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(start))
		mock.ExpectQuery("x").WithArgs(instant(start), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"complete"}).AddRow(true))
		// Single CTE combining usage_api_key_daily + usage_api_key_hourly + usage_logs, ranking top_keys and joining api_keys in SQL.
		mock.ExpectQuery("x").
			WithArgs("2026-12-04", "2026-12-05", "UTC", instant(today), instant(cutoff), instant(cutoff), instant(end), 1).
			WillReturnRows(sqlmock.NewRows([]string{"date", "api_key_id", "key_name", "requests", "tokens"}).
				AddRow("2026-12-04", int64(1), "primary-key", int64(10), int64(500)).
				AddRow("2026-12-05", int64(1), "primary-key", int64(5), int64(500)))
		mock.ExpectRollback()

		got, err := repo.GetAPIKeyUsageTrend(ctx, start, end, "day", 1)
		require.NoError(t, err)
		require.Len(t, got, 2)
		require.Equal(t, "2026-12-04", got[0].Date)
		require.Equal(t, "primary-key", got[0].KeyName)
		require.Equal(t, int64(500), got[0].Tokens)
		require.Equal(t, "2026-12-05", got[1].Date)
		require.Equal(t, int64(5), got[1].Requests)
		require.Equal(t, int64(500), got[1].Tokens)
		require.NoError(t, mock.ExpectationsWereMet())

		trendSQL := captured.queries[3]
		require.Contains(t, trendSQL, "WITH parts AS (")
		require.Contains(t, trendSQL, "FROM usage_api_key_daily")
		require.Contains(t, trendSQL, "FROM usage_api_key_hourly")
		require.Contains(t, trendSQL, "FROM usage_logs")
		require.Contains(t, trendSQL, "combined AS MATERIALIZED (")
		require.Contains(t, trendSQL, "top_keys AS (")
		require.Contains(t, trendSQL, "ORDER BY SUM(tokens) DESC, api_key_id ASC")
		require.Contains(t, trendSQL, "LIMIT $8")
		require.Contains(t, trendSQL, "LEFT JOIN api_keys k ON k.id = c.api_key_id")

		// Verify daily-only range omits unused timezone bind parameter.
		dailyOnlySQL, dailyOnlyArgs := buildAPIKeyUsageTrendRollupQuery(
			rollupWindow{start: start, from: start, cutoff: today, to: today},
			today, "day", "UTC", 5,
		)
		require.Equal(t, []any{"2026-12-04", "2026-12-05", 5}, dailyOnlyArgs)
		require.NotContains(t, dailyOnlySQL, "AT TIME ZONE")
		require.Contains(t, dailyOnlySQL, "LIMIT $3")
	})

	t.Run("GetStatsWithFilters routes APIKeyID summary to usage_api_key_hourly inside snapshot and guards unsupported filters", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		start := time.Date(2026, 12, 5, 6, 0, 0, 0, time.UTC)
		end := now

		// Unsupported filter (Model set) or non-summary scope bypasses API key rollup without DB calls.
		_, covered, err := repo.GetStatsWithRollups(ctx, UsageLogFilters{
			APIKeyID: 7, Model: "claude", StartTime: &start, EndTime: &end, StatsScope: usagestats.StatsScopeSummary,
		})
		require.NoError(t, err)
		require.False(t, covered)
		_, covered, err = repo.GetStatsWithRollups(ctx, UsageLogFilters{
			APIKeyID: 7, StartTime: &start, EndTime: &end, StatsScope: "",
		})
		require.NoError(t, err)
		require.False(t, covered)

		// Supported summary scope with UserID + APIKeyID enforces user_id predicate on usage_api_key_hourly.
		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, start, start, cutoff, rollupCoverageColAPIKey, true)
		mock.ExpectQuery(`(?s)FROM usage_api_key_hourly\s+WHERE api_key_id = \$1 AND bucket_start >= \$2 AND bucket_start < \$3 AND user_id = \$4`).
			WithArgs(int64(7), instant(start), instant(cutoff), int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"r", "in", "out", "cc", "cr", "cost", "actual", "acc", "dur", "dur_n"}).
				AddRow(int64(8), int64(80), int64(120), int64(0), int64(0), 2.0, 1.6, 0.0, int64(800), int64(8)))
		mock.ExpectQuery(`FROM usage_logs`).
			WithArgs(int64(42), int64(7), instant(cutoff), instant(end)).
			WillReturnRows(sqlmock.NewRows([]string{"r", "in", "out", "cc", "cr", "cost", "actual", "acc", "dur", "dur_n"}).
				AddRow(int64(2), int64(20), int64(30), int64(0), int64(0), 0.5, 0.4, 0.0, int64(400), int64(2)))
		mock.ExpectRollback()

		got, err := repo.GetStatsWithFilters(ctx, UsageLogFilters{
			UserID: 42, APIKeyID: 7, StartTime: &start, EndTime: &end,
			StatsScope: usagestats.StatsScopeSummary, OmitAccountCost: true,
		})
		require.NoError(t, err)
		require.Equal(t, int64(10), got.TotalRequests)
		require.Equal(t, int64(250), got.TotalTokens)
		require.InDelta(t, 2.0, got.TotalActualCost, 1e-9)
		require.InDelta(t, 120.0, got.AverageDurationMs, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestAccountRollupReaders_BatchByStartTodayWindowCostsAndAggregated(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 25, 0, 0, time.UTC)
	cutoff := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	t.Run("GetAccountWindowStatsByStart uses single VALUES closed SQL + single UNION ALL raw SQL inside snapshot and preserves Redis MGET/MSET", func(t *testing.T) {
		cache, _ := newUsageStatsTestCache(t)
		db, mock, captured := newCapturingSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.statsCache = cache
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		// Account 10: starts mid-hour 05:15 -> head [05:15, 06:00) + closed [06:00, 10:00) + tail [10:00, open)
		// Account 20: starts on hour 07:00 -> closed [07:00, 10:00) + tail [10:00, open)
		// Account 30: starts in open hour 10:10 -> tail ONLY [10:10, open)
		start10 := time.Date(2026, 12, 5, 5, 15, 0, 0, time.UTC)
		start20 := time.Date(2026, 12, 5, 7, 0, 0, 0, time.UTC)
		start30 := time.Date(2026, 12, 5, 10, 10, 0, 0, time.UTC)
		minFrom := time.Date(2026, 12, 5, 6, 0, 0, 0, time.UTC)

		mock.ExpectBegin()
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now))
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(minFrom))
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"complete"}).AddRow(true))
		// Closed SQL: VALUES (10, 06:00), (20, 07:00) + cutoff 10:00
		mock.ExpectQuery("x").
			WithArgs(int64(10), instant(minFrom), int64(20), instant(start20), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"account_id", "requests", "tokens", "cost", "standard_cost", "user_cost"}).
				AddRow(int64(10), int64(40), int64(4000), 8.0, 4.0, 6.0).
				AddRow(int64(20), int64(20), int64(2000), 4.0, 2.0, 3.0))
		// Raw edges SQL: head (10, 05:15, 06:00) UNION ALL tails (10, 10:00), (20, 10:00), (30, 10:10)
		mock.ExpectQuery("x").
			WithArgs(int64(10), instant(start10), instant(minFrom), int64(10), instant(cutoff), int64(20), instant(cutoff), int64(30), instant(start30)).
			WillReturnRows(sqlmock.NewRows([]string{"account_id", "requests", "tokens", "cost", "standard_cost", "user_cost"}).
				AddRow(int64(10), int64(5), int64(500), 1.0, 0.5, 0.75).
				AddRow(int64(20), int64(1), int64(100), 0.2, 0.1, 0.15).
				AddRow(int64(30), int64(3), int64(300), 0.6, 0.3, 0.45))
		mock.ExpectRollback()

		got, err := repo.GetAccountWindowStatsByStart(ctx, map[int64]time.Time{10: start10, 20: start20, 30: start30})
		require.NoError(t, err)
		require.Equal(t, int64(45), got[10].Requests)
		require.InDelta(t, 9.0, got[10].Cost, 1e-9)
		require.Equal(t, int64(21), got[20].Requests)
		require.Equal(t, int64(3), got[30].Requests)

		require.Contains(t, captured.queries[3], "FROM usage_account_hourly u")
		require.Contains(t, captured.queries[3], "AS w(account_id, closed_start)")
		require.Contains(t, captured.queries[4], "UNION ALL")
		require.Contains(t, captured.queries[4], "FROM usage_logs u")

		// Cache hit for subset {10, 30} issues ZERO DB queries.
		cached, err := repo.GetAccountWindowStatsByStart(ctx, map[int64]time.Time{10: start10.Add(15 * time.Second), 30: start30})
		require.NoError(t, err)
		require.Equal(t, int64(45), cached[10].Requests)
		require.Equal(t, int64(3), cached[30].Requests)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetAccountWindowStatsBatch, Today, Window, CostsBatch, and Aggregated merge hourly + raw edges inside snapshots", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		today := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
		winStart := time.Date(2026, 12, 5, 5, 30, 0, 0, time.UTC)
		winFrom := time.Date(2026, 12, 5, 6, 0, 0, 0, time.UTC)

		// 1. GetAccountWindowStatsBatch
		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, today, winFrom, cutoff, rollupCoverageColAccount, true)
		mock.ExpectQuery(`FROM usage_account_hourly`).
			WithArgs("{10,20}", instant(winFrom), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"account_id", "r", "tok", "cost", "std", "usr"}).
				AddRow(int64(10), int64(10), int64(1000), 2.0, 1.0, 1.5))
		mock.ExpectQuery(`FROM usage_logs`).
			WithArgs("{10,20}", instant(winStart), instant(winFrom)).
			WillReturnRows(sqlmock.NewRows([]string{"account_id", "r", "tok", "cost", "std", "usr"}).
				AddRow(int64(10), int64(1), int64(100), 0.2, 0.1, 0.15))
		mock.ExpectQuery(`FROM usage_logs`).
			WithArgs("{10,20}", instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"account_id", "r", "tok", "cost", "std", "usr"}).
				AddRow(int64(10), int64(2), int64(200), 0.4, 0.2, 0.3))
		mock.ExpectRollback()
		batchStats, err := repo.GetAccountWindowStatsBatch(ctx, []int64{10, 20}, winStart)
		require.NoError(t, err)
		require.Equal(t, int64(13), batchStats[10].Requests)
		require.InDelta(t, 2.6, batchStats[10].Cost, 1e-9)
		require.Equal(t, int64(0), batchStats[20].Requests)

		// 2. GetAccountTodayStats
		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, today, today, cutoff, rollupCoverageColAccount, true)
		mock.ExpectQuery(`FROM usage_account_hourly`).
			WithArgs(int64(10), instant(today), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"r", "tok", "cost", "std", "usr"}).AddRow(int64(50), int64(5000), 10.0, 5.0, 7.5))
		mock.ExpectQuery(`FROM usage_logs`).
			WithArgs(int64(10), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"r", "tok", "cost", "std", "usr"}).AddRow(int64(4), int64(400), 0.8, 0.4, 0.6))
		mock.ExpectRollback()
		todayStats, err := repo.GetAccountTodayStats(ctx, 10)
		require.NoError(t, err)
		require.Equal(t, int64(54), todayStats.Requests)
		require.InDelta(t, 10.8, todayStats.Cost, 1e-9)

		// 3. GetAccountWindowCostsBatch (standard total_cost)
		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, today, today, cutoff, rollupCoverageColAccount, true)
		mock.ExpectQuery(`SELECT account_id, COALESCE\(SUM\(total_cost\), 0\)\s+FROM usage_account_hourly`).
			WithArgs("{10,20}", instant(today), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"account_id", "cost"}).AddRow(int64(10), 5.0))
		mock.ExpectQuery(`SELECT account_id, COALESCE\(SUM\(total_cost\), 0\)\s+FROM usage_logs`).
			WithArgs("{10,20}", instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"account_id", "cost"}).AddRow(int64(10), 0.75))
		mock.ExpectRollback()
		costs, err := repo.GetAccountWindowCostsBatch(ctx, []int64{10, 20}, today)
		require.NoError(t, err)
		require.InDelta(t, 5.75, costs[10], 1e-9)
		require.Zero(t, costs[20])

		// 4. GetAccountStatsAggregated
		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, today, today, cutoff, rollupCoverageColAccount, true)
		mock.ExpectQuery(`FROM usage_account_hourly`).
			WithArgs(int64(10), instant(today), instant(cutoff)).
			WillReturnRows(sqlmock.NewRows([]string{"r", "in", "out", "cc", "cr", "cost", "actual", "dur"}).
				AddRow(int64(8), int64(80), int64(120), int64(0), int64(0), 2.0, 1.5, int64(800)))
		mock.ExpectQuery(`FROM usage_logs`).
			WithArgs(int64(10), instant(cutoff), instant(now)).
			WillReturnRows(sqlmock.NewRows([]string{"r", "in", "out", "cc", "cr", "cost", "actual", "dur"}).
				AddRow(int64(2), int64(20), int64(30), int64(0), int64(0), 0.5, 0.4, int64(200)))
		mock.ExpectRollback()
		aggStats, err := repo.GetAccountStatsAggregated(ctx, 10, today, now)
		require.NoError(t, err)
		require.Equal(t, int64(10), aggStats.TotalRequests)
		require.InDelta(t, 100.0, aggStats.AverageDurationMs, 1e-9)

		// 5. Fallback on missing usage_account_hourly table (42P01) rolls back snapshot first
		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, today, today, cutoff, rollupCoverageColAccount, true)
		mock.ExpectQuery(`FROM usage_account_hourly`).
			WillReturnError(&pq.Error{Code: "42P01", Message: "relation usage_account_hourly does not exist"})
		mock.ExpectRollback()
		mock.ExpectQuery(`FROM usage_logs`).
			WithArgs(int64(10), instant(today)).
			WillReturnRows(sqlmock.NewRows([]string{"r", "tok", "cost", "std", "usr"}).AddRow(int64(9), int64(900), 1.8, 0.9, 1.35))
		fbStats, err := repo.GetAccountWindowStats(ctx, 10, today)
		require.NoError(t, err)
		require.Equal(t, int64(9), fbStats.Requests)

		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestLateUsageRowInvalidatesMinuteAndClosedHourRollups(t *testing.T) {
	useRollupTestTimezone(t, "Asia/Shanghai")
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 25, 0, 0, time.UTC)

	t.Run("fresh live row within 2m issues zero invalidation queries", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.clock = func() time.Time { return now }

		fresh := now.Add(-30 * time.Second)
		repo.invalidateLateUsageRollups(ctx, fresh)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("late row inside current open hour invalidates only ops_traffic_metrics_1m under advisory lock", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.clock = func() time.Time { return now }

		lateSameHour := time.Date(2026, 12, 5, 10, 15, 30, 0, time.UTC)
		wantBucket := time.Date(2026, 12, 5, 10, 15, 0, 0, time.UTC)
		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock\(\$1\)`).
			WithArgs(opsTraffic1mAdvisoryLockKey).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`SAVEPOINT ops_traffic_1m_invalidate`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`(?s)DELETE FROM ops_traffic_metrics_1m\s+WHERE bucket_start = ANY\(\$1::timestamptz\[\]\)`).
			WithArgs(pq.Array([]time.Time{wantBucket})).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`RELEASE SAVEPOINT ops_traffic_1m_invalidate`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()

		repo.invalidateLateUsageRollups(ctx, lateSameHour)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("late row in closed hour invalidates both minute and local-hour coverage and ignores 42P01 via savepoint", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.clock = func() time.Time { return now }

		lateClosedHour := time.Date(2026, 12, 5, 8, 12, 45, 0, time.UTC)
		wantBucket := time.Date(2026, 12, 5, 8, 12, 0, 0, time.UTC)
		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock\(\$1\)`).
			WithArgs(opsTraffic1mAdvisoryLockKey).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`SAVEPOINT ops_traffic_1m_invalidate`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`(?s)DELETE FROM ops_traffic_metrics_1m\s+WHERE bucket_start = ANY\(\$1::timestamptz\[\]\)`).
			WithArgs(pq.Array([]time.Time{wantBucket})).
			WillReturnError(&pq.Error{Code: "42P01", Message: "relation ops_traffic_metrics_1m does not exist"})
		mock.ExpectExec(`ROLLBACK TO SAVEPOINT ops_traffic_1m_invalidate`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`RELEASE SAVEPOINT ops_traffic_1m_invalidate`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()
		mock.ExpectExec(`(?s)DELETE FROM usage_dashboard_hourly_dimension_coverage\s+WHERE bucket_start = date_trunc\('hour', \$1::timestamptz AT TIME ZONE \$2\) AT TIME ZONE \$2`).
			WithArgs(instant(lateClosedHour), "Asia/Shanghai").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dirty_buckets \(bucket_start, dirty_at, reason\).*date_trunc\('hour', \$1::timestamptz AT TIME ZONE \$2\) AT TIME ZONE \$2`).
			WithArgs(instant(lateClosedHour), "Asia/Shanghai").
			WillReturnResult(sqlmock.NewResult(0, 1))

		// Duplicate timestamps in the same minute/hour deduplicate to a single delete each.
		repo.invalidateLateUsageRollupsBatch(ctx, db, []time.Time{
			lateClosedHour,
			lateClosedHour.Add(5 * time.Second),
			now.Add(-10 * time.Second), // fresh row ignored
		})
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Create with empty RequestID and late CreatedAt triggers post-insert invalidation", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.clock = func() time.Time { return now }

		lateClosedHour := time.Date(2026, 12, 5, 7, 30, 0, 0, time.UTC)
		wantBucket := time.Date(2026, 12, 5, 7, 30, 0, 0, time.UTC)
		logRow := &service.UsageLog{
			UserID:    1,
			APIKeyID:  2,
			AccountID: 3,
			Model:     "gemini-2.5-pro",
			CreatedAt: lateClosedHour,
		}
		mock.ExpectQuery(`INSERT INTO usage_logs`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(501), lateClosedHour))
		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock\(\$1\)`).
			WithArgs(opsTraffic1mAdvisoryLockKey).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`SAVEPOINT ops_traffic_1m_invalidate`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`(?s)DELETE FROM ops_traffic_metrics_1m\s+WHERE bucket_start = ANY\(\$1::timestamptz\[\]\)`).
			WithArgs(pq.Array([]time.Time{wantBucket})).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`RELEASE SAVEPOINT ops_traffic_1m_invalidate`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()
		mock.ExpectExec(`(?s)DELETE FROM usage_dashboard_hourly_dimension_coverage`).
			WithArgs(instant(lateClosedHour), "Asia/Shanghai").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dirty_buckets`).
			WithArgs(instant(lateClosedHour), "Asia/Shanghai").
			WillReturnResult(sqlmock.NewResult(0, 1))

		inserted, err := repo.Create(ctx, logRow)
		require.NoError(t, err)
		require.True(t, inserted)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("flushBestEffortBatch invalidates late usage rows and skips fresh ones", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.clock = func() time.Time { return now }

		lateClosedHour := time.Date(2026, 12, 5, 8, 5, 0, 0, time.UTC)
		wantBucket := time.Date(2026, 12, 5, 8, 5, 0, 0, time.UTC)
		fresh := now.Add(-15 * time.Second)

		mock.ExpectQuery(`(?s)INSERT INTO usage_logs`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "request_id", "api_key_id"}).
				AddRow(int64(101), "live-late", int64(2)).
				AddRow(int64(102), "live-fresh", int64(2)))
		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock\(\$1\)`).
			WithArgs(opsTraffic1mAdvisoryLockKey).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`SAVEPOINT ops_traffic_1m_invalidate`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`(?s)DELETE FROM ops_traffic_metrics_1m\s+WHERE bucket_start = ANY\(\$1::timestamptz\[\]\)`).
			WithArgs(pq.Array([]time.Time{wantBucket})).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`RELEASE SAVEPOINT ops_traffic_1m_invalidate`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()
		mock.ExpectExec(`(?s)DELETE FROM usage_dashboard_hourly_dimension_coverage`).
			WithArgs(instant(lateClosedHour), "Asia/Shanghai").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dirty_buckets`).
			WithArgs(instant(lateClosedHour), "Asia/Shanghai").
			WillReturnResult(sqlmock.NewResult(0, 1))

		ch1 := make(chan error, 1)
		ch2 := make(chan error, 1)
		repo.flushBestEffortBatch(db, []usageLogBestEffortRequest{
			{
				prepared: prepareUsageLogInsert(&service.UsageLog{UserID: 1, APIKeyID: 2, AccountID: 3, RequestID: "live-late", Model: "gpt-5", CreatedAt: lateClosedHour}),
				apiKeyID: 2,
				resultCh: ch1,
			},
			{
				prepared: prepareUsageLogInsert(&service.UsageLog{UserID: 1, APIKeyID: 2, AccountID: 3, RequestID: "live-fresh", Model: "gpt-5", CreatedAt: fresh}),
				apiKeyID: 2,
				resultCh: ch2,
			},
		})
		require.NoError(t, <-ch1)
		require.NoError(t, <-ch2)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Ops invalidation timeout does not expire dashboard dimension coverage delete context", func(t *testing.T) {
		conn := &lateInvalidationTimeoutConnector{}
		db := sql.OpenDB(conn)
		t.Cleanup(func() { _ = db.Close() })

		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.clock = func() time.Time { return now }
		repo.lateInvalidationTimeout = 30 * time.Millisecond

		lateClosedHour := time.Date(2026, 12, 5, 8, 12, 45, 0, time.UTC)
		repo.invalidateLateUsageRollupsBatch(ctx, db, []time.Time{lateClosedHour})

		require.True(t, conn.sawOpsLockWait, "Ops invalidation must attempt advisory lock")
		require.True(t, conn.opsTimedOut, "Ops invalidation must time out on its own bounded context")
		require.True(t, conn.sawDashboardDelete, "dashboard coverage invalidation must still run after Ops timeout")
		require.NoError(t, conn.dashboardCtxErr, "dashboard coverage delete must receive a fresh non-expired context")
		require.Greater(t, conn.dashboardRemaining, time.Duration(0), "dashboard coverage delete must carry its own positive deadline")
	})

	t.Run("row under 2m old committed after hour closes invalidates closed-hour coverage without touching 1m ops table", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		justAfterRollover := time.Date(2026, 12, 5, 10, 0, 30, 0, time.UTC)
		repo.clock = func() time.Time { return justAfterRollover }

		// 35s old, but timestamped inside the 09:00 closed hour -> must invalidate 09:00 coverage.
		closedHourRecent := time.Date(2026, 12, 5, 9, 59, 55, 0, time.UTC)
		// 25s old inside the 10:00 open hour -> must remain untouched (0 queries).
		openHourRecent := time.Date(2026, 12, 5, 10, 0, 5, 0, time.UTC)

		mock.ExpectExec(`(?s)DELETE FROM usage_dashboard_hourly_dimension_coverage\s+WHERE bucket_start = date_trunc\('hour', \$1::timestamptz AT TIME ZONE \$2\) AT TIME ZONE \$2`).
			WithArgs(instant(closedHourRecent), "Asia/Shanghai").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dirty_buckets \(bucket_start, dirty_at, reason\).*date_trunc\('hour', \$1::timestamptz AT TIME ZONE \$2\) AT TIME ZONE \$2`).
			WithArgs(instant(closedHourRecent), "Asia/Shanghai").
			WillReturnResult(sqlmock.NewResult(0, 1))

		repo.invalidateLateUsageRollupsBatch(ctx, db, []time.Time{closedHourRecent, openHourRecent})
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("flushBestEffortBatch invalidates closed-hour coverage even when row is under 2m old", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		justAfterRollover := time.Date(2026, 12, 5, 10, 0, 30, 0, time.UTC)
		repo.clock = func() time.Time { return justAfterRollover }

		closedHourRecent := time.Date(2026, 12, 5, 9, 59, 55, 0, time.UTC)
		openHourRecent := time.Date(2026, 12, 5, 10, 0, 15, 0, time.UTC)

		mock.ExpectQuery(`(?s)INSERT INTO usage_logs`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "request_id", "api_key_id"}).
				AddRow(int64(201), "rollover-closed", int64(2)).
				AddRow(int64(202), "rollover-open", int64(2)))
		mock.ExpectExec(`(?s)DELETE FROM usage_dashboard_hourly_dimension_coverage`).
			WithArgs(instant(closedHourRecent), "Asia/Shanghai").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dirty_buckets`).
			WithArgs(instant(closedHourRecent), "Asia/Shanghai").
			WillReturnResult(sqlmock.NewResult(0, 1))

		ch1 := make(chan error, 1)
		ch2 := make(chan error, 1)
		repo.flushBestEffortBatch(db, []usageLogBestEffortRequest{
			{
				prepared: prepareUsageLogInsert(&service.UsageLog{UserID: 1, APIKeyID: 2, AccountID: 3, RequestID: "rollover-closed", Model: "gpt-5", CreatedAt: closedHourRecent}),
				apiKeyID: 2,
				resultCh: ch1,
			},
			{
				prepared: prepareUsageLogInsert(&service.UsageLog{UserID: 1, APIKeyID: 2, AccountID: 3, RequestID: "rollover-open", Model: "gpt-5", CreatedAt: openHourRecent}),
				apiKeyID: 2,
				resultCh: ch2,
			},
		})
		require.NoError(t, <-ch1)
		require.NoError(t, <-ch2)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestHighROIRollups_EdgeRegressionGuards(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 25, 0, 0, time.UTC)
	cutoff := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	t.Run("GetAPIKeyUsageTrend hour granularity single CTE and 42P01 snapshot rollback fallback", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		start := time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC)
		end := now

		// 42P01 on usage_api_key_hourly inside snapshot -> rolls back and answers via raw query.
		mock.ExpectBegin()
		expectCoverageWindowSQL(mock, now, start, start, cutoff, rollupCoverageColAPIKey, true)
		mock.ExpectQuery(`(?s)WITH parts AS .*FROM usage_api_key_hourly.*top_keys AS`).
			WithArgs("UTC", instant(start), instant(cutoff), instant(cutoff), instant(end), 3).
			WillReturnError(&pq.Error{Code: "42P01", Message: "relation usage_api_key_hourly does not exist"})
		mock.ExpectRollback()
		mock.ExpectQuery(`(?s)WITH top_keys AS .*FROM usage_logs u`).
			WithArgs(instant(start), instant(end), 3, instant(start), instant(end)).
			WillReturnRows(sqlmock.NewRows([]string{"date", "api_key_id", "key_name", "requests", "tokens"}).
				AddRow("2026-12-05 08:00", int64(9), "fallback-key", int64(4), int64(400)))

		got, err := repo.GetAPIKeyUsageTrend(ctx, start, end, "hour", 3)
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Equal(t, "fallback-key", got[0].KeyName)
		require.Equal(t, int64(400), got[0].Tokens)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("queryBatchAPIKeyLiveActualCost rolls back immediately on 42703 without touching aborted tx", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		headStart := time.Date(2026, 11, 5, 10, 25, 0, 0, time.UTC)
		closedStart := time.Date(2026, 11, 6, 0, 0, 0, 0, time.UTC)
		today := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark`).
			WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now))
		mock.ExpectQuery(`FROM usage_dashboard_hourly_dimension_coverage`).
			WillReturnError(&pq.Error{Code: "42703", Message: "column api_key_computed_at does not exist"})
		// Must roll back immediately instead of calling getDimensionCoverageWindow again for headStart on the aborted tx!
		mock.ExpectRollback()
		mock.ExpectQuery(`(?s)FROM usage_logs.*UNION ALL.*FROM usage_logs`).
			WithArgs("{7}", instant(headStart), instant(closedStart), instant(today)).
			WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "range_cost", "today_cost"}).AddRow(int64(7), 9.5, 1.5))

		got, err := repo.queryBatchAPIKeyLiveActualCost(ctx, []int64{7}, headStart, closedStart, today, time.Time{})
		require.NoError(t, err)
		require.InDelta(t, 9.5, got[7].RangeCost, 1e-9)
		require.InDelta(t, 1.5, got[7].TodayCost, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("RecomputeRange locks multi-day API key dates in ascending order before delete without double-locking", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newDashboardAggregationRepositoryWithSQL(db)
		repo.SetDashboardDimensionRollupsEnabled(true)
		repo.clock = func() time.Time { return now }

		start := time.Date(2026, 12, 3, 23, 0, 0, 0, time.UTC)
		end := time.Date(2026, 12, 4, 1, 0, 0, 0, time.UTC)

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id FROM usage_group_rollup_state.*FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
		mock.ExpectExec(`UPDATE usage_group_rollup_state`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM usage_dashboard_hourly WHERE`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM usage_dashboard_hourly_users WHERE`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM usage_dashboard_hourly_dimensions WHERE`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`SELECT pg_advisory_xact_lock\(hashtext\('usage_subsite_hourly_membership'\)\)`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM usage_dashboard_hourly_dimension_coverage WHERE`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)pg_advisory_xact_lock\(hashtext\('usage_api_key_daily:' \|\| d\)\)`).
			WithArgs(`{"2026-12-03","2026-12-04"}`).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`DELETE FROM usage_api_key_hourly WHERE`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM usage_api_key_daily WHERE`).WithArgs("2026-12-03", "2026-12-05").WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM usage_api_key_model_hourly WHERE`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM usage_api_key_model_daily WHERE`).WithArgs("2026-12-03", "2026-12-05").WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM usage_account_hourly WHERE`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM usage_account_daily WHERE`).WithArgs("2026-12-03", "2026-12-05").WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM usage_account_hourly_dimensions WHERE`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM usage_group_hourly_dimensions WHERE`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM usage_subsite_hourly WHERE`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM usage_dashboard_daily WHERE`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM usage_dashboard_daily_users WHERE`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`SET LOCAL work_mem = '256MB'`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`INSERT INTO usage_dashboard_hourly_users`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO usage_dashboard_daily_users`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO usage_dashboard_hourly\b`).WillReturnResult(sqlmock.NewResult(0, 1))
		for range 2 {
			mock.ExpectQuery(`SELECT EXISTS \(`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
			mock.ExpectExec(`INSERT INTO usage_dashboard_hourly_dimensions AS target`).WillReturnResult(sqlmock.NewResult(0, 1))
		}
		mock.ExpectExec(`INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, computed_at\)`).WillReturnResult(sqlmock.NewResult(0, 2))
		// No second advisory lock query before usage_api_key_model_hourly / usage_api_key_hourly!
		for range 2 {
			mock.ExpectExec(`INSERT INTO usage_api_key_model_hourly AS target`).WillReturnResult(sqlmock.NewResult(0, 1))
		}
		mock.ExpectExec(`INSERT INTO usage_api_key_model_daily AS target`).WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, api_key_model_computed_at\)`).WillReturnResult(sqlmock.NewResult(0, 2))
		for range 2 {
			mock.ExpectExec(`INSERT INTO usage_api_key_hourly AS target`).WillReturnResult(sqlmock.NewResult(0, 1))
		}
		mock.ExpectExec(`INSERT INTO usage_api_key_daily AS target`).WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, api_key_computed_at\)`).WillReturnResult(sqlmock.NewResult(0, 2))
		for range 2 {
			mock.ExpectExec(`INSERT INTO usage_account_hourly AS target`).WillReturnResult(sqlmock.NewResult(0, 1))
		}
		mock.ExpectExec(`INSERT INTO usage_account_daily AS target`).WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, account_computed_at\)`).WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, account_daily_computed_at\)`).WillReturnResult(sqlmock.NewResult(0, 2))
		for range 2 {
			mock.ExpectExec(`INSERT INTO usage_account_hourly_dimensions AS target`).WillReturnResult(sqlmock.NewResult(0, 3))
		}
		mock.ExpectExec(`INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, account_dim_computed_at\)`).WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, account_dim_ext_computed_at\)`).WillReturnResult(sqlmock.NewResult(0, 2))
		for range 2 {
			mock.ExpectExec(`INSERT INTO usage_group_hourly_dimensions AS target`).WillReturnResult(sqlmock.NewResult(0, 7))
		}
		mock.ExpectExec(`INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, group_dim_computed_at\)`).WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectQuery(`SELECT \(SELECT system_identifier::text FROM pg_control_system\(\)\) \|\| '\|' \|\| pg_current_snapshot\(\)::text`).WillReturnRows(sqlmock.NewRows([]string{"snap"}).AddRow("731234567890|200:200:"))
		for range 2 {
			mock.ExpectExec(`INSERT INTO usage_subsite_hourly AS target`).WillReturnResult(sqlmock.NewResult(0, 1))
		}
		mock.ExpectExec(`INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, subsite_computed_at, subsite_snapshot\)`).
			WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), "731234567890|200:200:").
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`INSERT INTO usage_dashboard_daily\b`).WillReturnResult(sqlmock.NewResult(0, 2))
		// syncGroupUsageRollupsInTx
		mock.ExpectExec(`SET LOCAL statement_timeout = '5min'`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`SET LOCAL work_mem = '256MB'`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT closed_before::text, retained_from.*FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"closed_before", "retained_from", "timezone_name"}).AddRow("2026-12-03", time.Unix(0, 0).UTC(), "UTC"))
		mock.ExpectQuery(`SELECT MIN\(created_at\) FROM usage_logs`).
			WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(start))
		mock.ExpectExec(`DELETE FROM usage_group_daily_rollups`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO usage_group_daily_rollups`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE usage_group_rollup_state`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		require.NoError(t, repo.RecomputeRange(ctx, start, end))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

type lateInvalidationTimeoutConnector struct {
	mu                 sync.Mutex
	sawOpsLockWait     bool
	opsTimedOut        bool
	sawDashboardDelete bool
	dashboardCtxErr    error
	dashboardRemaining time.Duration
}

func (c *lateInvalidationTimeoutConnector) Connect(context.Context) (driver.Conn, error) {
	return &lateInvalidationTimeoutConn{parent: c}, nil
}

func (c *lateInvalidationTimeoutConnector) Driver() driver.Driver { return nil }

type lateInvalidationTimeoutConn struct {
	parent *lateInvalidationTimeoutConnector
}

type lateInvalidationTimeoutTx struct{}

func (lateInvalidationTimeoutTx) Commit() error   { return nil }
func (lateInvalidationTimeoutTx) Rollback() error { return nil }

func (c *lateInvalidationTimeoutConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("not implemented")
}
func (c *lateInvalidationTimeoutConn) Close() error { return nil }
func (c *lateInvalidationTimeoutConn) Begin() (driver.Tx, error) {
	return lateInvalidationTimeoutTx{}, nil
}
func (c *lateInvalidationTimeoutConn) BeginTx(_ context.Context, _ driver.TxOptions) (driver.Tx, error) {
	return lateInvalidationTimeoutTx{}, nil
}

func (c *lateInvalidationTimeoutConn) ExecContext(ctx context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	switch {
	case strings.Contains(query, "pg_advisory_xact_lock"):
		c.parent.mu.Lock()
		c.parent.sawOpsLockWait = true
		c.parent.mu.Unlock()
		<-ctx.Done()
		c.parent.mu.Lock()
		c.parent.opsTimedOut = errors.Is(ctx.Err(), context.DeadlineExceeded)
		c.parent.mu.Unlock()
		return nil, ctx.Err()
	case strings.Contains(query, "INSERT INTO usage_dashboard_hourly_dirty_buckets"):
		dl, ok := ctx.Deadline()
		c.parent.mu.Lock()
		c.parent.sawDashboardDelete = true
		c.parent.dashboardCtxErr = ctx.Err()
		if ok {
			c.parent.dashboardRemaining = time.Until(dl)
		}
		c.parent.mu.Unlock()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return driver.RowsAffected(1), nil
	default:
		return driver.RowsAffected(0), nil
	}
}
