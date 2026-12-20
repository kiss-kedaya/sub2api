//go:build unit

package repository

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestDimensionWritersPreAggregateBaseCTEWithoutRawTempSpills(t *testing.T) {
	t.Run("usageAccountHourlyDimensionsUpsertSQL pre-aggregates base CTE and covers all 6 dimensions", func(t *testing.T) {
		require.Contains(t, usageAccountHourlyDimensionsUpsertSQL, "WITH base AS MATERIALIZED (")
		require.Contains(t, usageAccountHourlyDimensionsUpsertSQL, "GROUP BY 1, 2, 3, 4, 5, 6")
		require.NotContains(t, usageAccountHourlyDimensionsUpsertSQL, "WITH scoped AS")
		require.NotContains(t, usageAccountHourlyDimensionsUpsertSQL, "GROUPING SETS")
		require.Contains(t, usageAccountHourlyDimensionsUpsertSQL, "by_model AS MATERIALIZED (")
		require.Contains(t, usageAccountHourlyDimensionsUpsertSQL, "by_endpoint AS MATERIALIZED (")
		require.Contains(t, usageAccountHourlyDimensionsUpsertSQL, "DELETE FROM usage_account_hourly_dimensions t")
		for _, dim := range []string{
			"'model'::text",
			"'model_upstream'::text",
			"'model_mapping'::text",
			"'inbound_endpoint'::text",
			"'upstream_endpoint'::text",
			"'endpoint_path'::text",
		} {
			require.Contains(t, usageAccountHourlyDimensionsUpsertSQL, dim)
		}
		require.Contains(t, usageAccountHourlyDimensionsUpsertSQL, "COALESCE(SUM(actual_cost), 0) AS actual_cost")
		require.Contains(t, usageAccountHourlyDimensionsUpsertSQL, "COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0) AS account_cost")
	})

	t.Run("usageGroupHourlyDimensionsUpsertSQL pre-aggregates base CTE and covers all 7 dimensions", func(t *testing.T) {
		require.Contains(t, usageGroupHourlyDimensionsUpsertSQL, "WITH base AS MATERIALIZED (")
		require.Contains(t, usageGroupHourlyDimensionsUpsertSQL, "GROUP BY 1, 2, 3, 4, 5, 6")
		require.NotContains(t, usageGroupHourlyDimensionsUpsertSQL, "WITH scoped AS")
		require.NotContains(t, usageGroupHourlyDimensionsUpsertSQL, "GROUPING SETS")
		require.Contains(t, usageGroupHourlyDimensionsUpsertSQL, "by_model AS MATERIALIZED (")
		require.Contains(t, usageGroupHourlyDimensionsUpsertSQL, "by_endpoint AS MATERIALIZED (")
		require.Contains(t, usageGroupHourlyDimensionsUpsertSQL, "DELETE FROM usage_group_hourly_dimensions t")
		for _, dim := range []string{
			"'summary'::text",
			"'model'::text",
			"'model_upstream'::text",
			"'model_mapping'::text",
			"'inbound_endpoint'::text",
			"'upstream_endpoint'::text",
			"'endpoint_path'::text",
		} {
			require.Contains(t, usageGroupHourlyDimensionsUpsertSQL, dim)
		}
	})

	t.Run("daily and derived hourly rollups never scan raw usage_logs and preserve account_cost vs actual_cost", func(t *testing.T) {
		require.Contains(t, usageAccountDailyUpsertSQL, "FROM usage_account_hourly")
		require.NotContains(t, usageAccountDailyUpsertSQL, "FROM usage_logs")
		require.Contains(t, usageAccountDailyUpsertSQL, "actual_cost")
		require.Contains(t, usageAccountDailyUpsertSQL, "account_cost")

		require.Contains(t, usageAPIKeyModelDailyUpsertSQL, "FROM usage_api_key_model_hourly")
		require.NotContains(t, usageAPIKeyModelDailyUpsertSQL, "FROM usage_logs")

		require.Contains(t, usageAPIKeyHourlyUpsertSQL, "FROM usage_api_key_model_hourly")
		require.NotContains(t, usageAPIKeyHourlyUpsertSQL, "FROM usage_logs")

		// All usage rollups preserve every request_type (incl. 6 Claude refusal & 7 zero-output)
		// and preserve full unrounded account_cost precision before summing into usage_api_key_hourly.
		require.NotContains(t, usageAPIKeyModelHourlyUpsertSQL, "request_type")
		require.Contains(t, usageAPIKeyModelHourlyUpsertSQL, "COALESCE(SUM(actual_cost), 0)::numeric(20, 10) AS actual_cost")
		require.Contains(t, usageAPIKeyModelHourlyUpsertSQL, "COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0)::numeric(28, 16) AS account_cost")
	})
}

func TestLateUsageRollupInvalidatesCoverageAndEnqueuesDirtyEvenOnQueueFailure(t *testing.T) {
	useRollupTestTimezone(t, "UTC")

	for _, tc := range []struct {
		name     string
		queueErr error
	}{
		{
			name:     "pre-migration-448 42P01 still invalidates coverage",
			queueErr: &pq.Error{Code: "42P01", Message: "relation usage_dashboard_hourly_dirty_buckets does not exist"},
		},
		{
			name:     "permission error 42501 on dirty queue still invalidates coverage",
			queueErr: &pq.Error{Code: "42501", Message: "permission denied for table usage_dashboard_hourly_dirty_buckets"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newSQLMock(t)
			repo := newUsageLogRepositoryWithSQL(nil, db)
			now := time.Date(2026, 12, 10, 12, 0, 30, 0, time.UTC)
			repo.clock = func() time.Time { return now }

			lateClosed := time.Date(2026, 12, 10, 11, 59, 50, 0, time.UTC)
			mock.ExpectExec(`(?s)DELETE FROM usage_dashboard_hourly_dimension_coverage`).
				WithArgs(instant(lateClosed), "UTC").
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dirty_buckets`).
				WithArgs(instant(lateClosed), "UTC").
				WillReturnError(tc.queueErr)

			repo.invalidateLateUsageRollupsBatch(context.Background(), db, []time.Time{lateClosed})
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestAggregateRangeRoutineSkipsAlreadyCoveredClosedHours(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	db, mock, captured := newCapturingSQLMock(t)
	repo := newDashboardAggregationRepositoryWithSQL(db)
	repo.SetDashboardDimensionRollupsEnabled(true)

	now := time.Date(2026, 12, 10, 11, 1, 30, 0, time.UTC)
	repo.clock = func() time.Time { return now }
	closedStart := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	closedEnd := time.Date(2026, 12, 10, 11, 0, 0, 0, time.UTC)

	mock.ExpectBegin()
	mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 0)) // SET LOCAL work_mem = '256MB'
	mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 5)) // hourly_users
	mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 5)) // daily_users
	mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 2)) // hourly
	// Coverage probe sees all 9 columns present -> returns complete=true -> SKIPS closed-hour rollups!
	mock.ExpectQuery("x").WithArgs(instant(closedStart), instant(closedEnd)).
		WillReturnRows(sqlmock.NewRows([]string{"complete"}).AddRow(true))
	mock.ExpectExec("x").WillReturnResult(sqlmock.NewResult(0, 1)) // dashboard_daily
	mock.ExpectCommit()

	require.NoError(t, repo.AggregateRangeRoutine(context.Background(), now.Add(-2*time.Minute), now))
	require.NoError(t, mock.ExpectationsWereMet())
	for _, q := range captured.queries {
		require.NotContains(t, q, "usage_dashboard_hourly_dimensions")
		require.NotContains(t, q, "usage_account_hourly_dimensions")
		require.NotContains(t, q, "usage_group_hourly_dimensions")
		require.NotContains(t, q, "usage_api_key_model_hourly")
	}
}

func TestHealDirtyRollupBucketsGuardsDeleteByRecomputeStartedAt(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	db, mock := newSQLMock(t)
	repo := newDashboardAggregationRepositoryWithSQL(db)
	repo.SetDashboardDimensionRollupsEnabled(true)

	now := time.Date(2026, 12, 10, 12, 5, 0, 0, time.UTC)
	repo.clock = func() time.Time { return now }
	closedCutoff := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	dirtyHour := time.Date(2026, 12, 9, 4, 0, 0, 0, time.UTC) // > 3h old: still healed in 1m tick!
	dirtyHourEnd := dirtyHour.Add(time.Hour)
	recomputeStartedAt := time.Date(2026, 12, 10, 12, 5, 1, 0, time.UTC)

	mock.ExpectQuery(`(?s)SELECT bucket_start\s+FROM usage_dashboard_hourly_dirty_buckets\s+WHERE bucket_start < \$1\s+ORDER BY dirty_at ASC, bucket_start DESC\s+LIMIT \$2`).
		WithArgs(instant(closedCutoff), 6).
		WillReturnRows(sqlmock.NewRows([]string{"bucket_start"}).AddRow(dirtyHour))

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT clock_timestamp\(\)`).
		WillReturnRows(sqlmock.NewRows([]string{"clock_timestamp"}).AddRow(recomputeStartedAt))
	mock.ExpectExec(`SET LOCAL work_mem = '256MB'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`INSERT INTO usage_dashboard_hourly_users`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO usage_dashboard_daily_users`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO usage_dashboard_hourly\b`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`pg_advisory_xact_lock\(hashtext\('usage_subsite_hourly_membership'\)\)`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT EXISTS \(`).WithArgs(instant(dirtyHour), instant(dirtyHourEnd)).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectExec(`INSERT INTO usage_dashboard_hourly_dimensions AS target`).WillReturnResult(sqlmock.NewResult(0, 10))
	mock.ExpectExec(`INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, computed_at\)`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`usage_api_key_daily:`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO usage_api_key_model_hourly AS target`).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`INSERT INTO usage_api_key_model_daily AS target`).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`api_key_model_computed_at`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO usage_api_key_hourly AS target`).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`INSERT INTO usage_api_key_daily AS target`).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`api_key_computed_at`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO usage_account_hourly AS target`).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`INSERT INTO usage_account_daily AS target`).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`account_computed_at`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`account_daily_computed_at`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO usage_account_hourly_dimensions AS target`).WillReturnResult(sqlmock.NewResult(0, 6))
	mock.ExpectExec(`account_dim_computed_at`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`account_dim_ext_computed_at`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO usage_group_hourly_dimensions AS target`).WillReturnResult(sqlmock.NewResult(0, 7))
	mock.ExpectExec(`group_dim_computed_at`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`pg_current_snapshot`).WillReturnRows(sqlmock.NewRows([]string{"snap"}).AddRow("123|1:1:"))
	mock.ExpectExec(`INSERT INTO usage_subsite_hourly AS target`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`subsite_computed_at`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO usage_dashboard_daily\b`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`(?s)DELETE FROM usage_dashboard_hourly_dirty_buckets\s+WHERE bucket_start = \$1 AND dirty_at <= \$2`).
		WithArgs(instant(dirtyHour), instant(recomputeStartedAt)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	healed, err := repo.HealDirtyRollupBuckets(context.Background(), 6, time.Time{})
	require.NoError(t, err)
	require.Equal(t, 1, healed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHealDirtyRollupBucketsRespectsRawRetentionAndContinuesAfterFailure(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	db, mock := newSQLMock(t)
	repo := newDashboardAggregationRepositoryWithSQL(db)
	repo.SetDashboardDimensionRollupsEnabled(true)

	now := time.Date(2026, 12, 10, 12, 5, 0, 0, time.UTC)
	repo.clock = func() time.Time { return now }
	closedCutoff := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	retentionCutoff := now.AddDate(0, 0, -90)
	minRetained := ceilLocalHour(retentionCutoff)

	failingHour := time.Date(2026, 12, 8, 3, 0, 0, 0, time.UTC)
	healthyHour := time.Date(2026, 12, 9, 4, 0, 0, 0, time.UTC)
	healthyHourEnd := healthyHour.Add(time.Hour)
	recomputeStartedAt := time.Date(2026, 12, 10, 12, 5, 2, 0, time.UTC)

	// 1. Expired dirty markers older than raw usage_logs retention are dropped without touching rollups.
	mock.ExpectExec(`(?s)DELETE FROM usage_dashboard_hourly_dirty_buckets\s+WHERE bucket_start < \$1`).
		WithArgs(instant(minRetained)).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectQuery(`(?s)SELECT bucket_start\s+FROM usage_dashboard_hourly_dirty_buckets\s+WHERE bucket_start >= \$1 AND bucket_start < \$2\s+ORDER BY dirty_at ASC, bucket_start DESC\s+LIMIT \$3`).
		WithArgs(instant(minRetained), instant(closedCutoff), 6).
		WillReturnRows(sqlmock.NewRows([]string{"bucket_start"}).AddRow(failingHour).AddRow(healthyHour))

	// 2. Bucket #1 fails -> rollback, defer dirty_at to back of queue, and CONTINUE to bucket #2!
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT clock_timestamp\(\)`).WillReturnError(errors.New("lock timeout"))
	mock.ExpectRollback()
	mock.ExpectExec(`(?s)UPDATE usage_dashboard_hourly_dirty_buckets\s+SET dirty_at = GREATEST\(dirty_at, clock_timestamp\(\)\)\s+WHERE bucket_start = \$1`).
		WithArgs(instant(failingHour)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	// 3. Bucket #2 still heals cleanly.
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT clock_timestamp\(\)`).
		WillReturnRows(sqlmock.NewRows([]string{"clock_timestamp"}).AddRow(recomputeStartedAt))
	mock.ExpectExec(`SET LOCAL work_mem = '256MB'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`INSERT INTO usage_dashboard_hourly_users`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO usage_dashboard_daily_users`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO usage_dashboard_hourly\b`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`pg_advisory_xact_lock\(hashtext\('usage_subsite_hourly_membership'\)\)`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT EXISTS \(`).WithArgs(instant(healthyHour), instant(healthyHourEnd)).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectExec(`INSERT INTO usage_dashboard_hourly_dimensions AS target`).WillReturnResult(sqlmock.NewResult(0, 10))
	mock.ExpectExec(`INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, computed_at\)`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`usage_api_key_daily:`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO usage_api_key_model_hourly AS target`).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`INSERT INTO usage_api_key_model_daily AS target`).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`api_key_model_computed_at`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO usage_api_key_hourly AS target`).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`INSERT INTO usage_api_key_daily AS target`).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`api_key_computed_at`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO usage_account_hourly AS target`).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`INSERT INTO usage_account_daily AS target`).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`account_computed_at`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`account_daily_computed_at`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO usage_account_hourly_dimensions AS target`).WillReturnResult(sqlmock.NewResult(0, 6))
	mock.ExpectExec(`account_dim_computed_at`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`account_dim_ext_computed_at`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO usage_group_hourly_dimensions AS target`).WillReturnResult(sqlmock.NewResult(0, 7))
	mock.ExpectExec(`group_dim_computed_at`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`pg_current_snapshot`).WillReturnRows(sqlmock.NewRows([]string{"snap"}).AddRow("123|1:1:"))
	mock.ExpectExec(`INSERT INTO usage_subsite_hourly AS target`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`subsite_computed_at`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO usage_dashboard_daily\b`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`(?s)DELETE FROM usage_dashboard_hourly_dirty_buckets\s+WHERE bucket_start = \$1 AND dirty_at <= \$2`).
		WithArgs(instant(healthyHour), instant(recomputeStartedAt)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	healed, err := repo.HealDirtyRollupBuckets(context.Background(), 6, retentionCutoff)
	require.Error(t, err)
	require.Equal(t, 1, healed, "healthy dirty bucket #2 must still heal when bucket #1 fails")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBackfillMissingClosedHourRollupsOnlyComputesMissingColumns(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	db, mock := newSQLMock(t)
	repo := newDashboardAggregationRepositoryWithSQL(db)
	repo.SetDashboardDimensionRollupsEnabled(true)

	now := time.Date(2026, 12, 10, 12, 5, 0, 0, time.UTC)
	repo.clock = func() time.Time { return now }
	hour := time.Date(2026, 12, 8, 6, 0, 0, 0, time.UTC)
	hourEnd := hour.Add(time.Hour)

	// Simulate an existing production hour where everything EXCEPT account_daily_computed_at is already filled:
	// must derive usage_account_daily strictly from usage_account_hourly with ZERO raw usage_logs scans!
	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)COALESCE\(BOOL_AND\(c\.computed_at IS NOT NULL\), FALSE\).*LEFT JOIN usage_dashboard_hourly_dimension_coverage c`).
		WithArgs(instant(hour), instant(hourEnd)).
		WillReturnRows(sqlmock.NewRows([]string{
			"dim", "ak", "akm", "acc", "acc_daily", "acc_dim", "acc_dim_ext", "grp_dim", "subsite",
		}).AddRow(true, true, true, true, false, true, true, true, true))
	mock.ExpectExec(`usage_api_key_daily:`).WithArgs(`{"2026-12-08"}`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`SET LOCAL work_mem = '256MB'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`(?s)FROM usage_account_hourly.*INSERT INTO usage_account_daily AS target`).
		WithArgs("UTC", sqlmock.AnyArg(), sqlmock.AnyArg(), `{"2026-12-08"}`).
		WillReturnResult(sqlmock.NewResult(0, 10))
	mock.ExpectExec(`INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, account_daily_computed_at\)`).
		WithArgs(instant(hour), instant(hourEnd)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.BackfillMissingClosedHourRollups(context.Background(), hour))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHoleTolerantRollupWindowMathAndCap(t *testing.T) {
	useRollupTestTimezone(t, "UTC")

	d1 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	d4 := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 4, 10, 30, 0, 0, time.UTC)
	cutoff := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

	// Two contiguous holes on Dec 2 (14:00 & 15:00):
	//   - Dec 1 is complete & hole-free -> daily [2026-12-01, 2026-12-02)
	//   - Dec 2 has holes -> MUST NOT use daily; hourly covers [Dec 2 00:00, 14:00) and [Dec 2 16:00, Dec 3 00:00)
	//   - Dec 3 is complete & hole-free -> daily [2026-12-03, 2026-12-04)
	//   - Dec 4 is partial [00:00, 10:00) -> hourly
	//   - Raw ranges coalesce [Dec 2 14:00, 16:00) + open tail [Dec 4 10:00, 10:30)
	hole1 := time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC)
	hole2 := time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)
	win := rollupWindow{
		start:        d1,
		from:         d1,
		cutoff:       cutoff,
		to:           end,
		missingHours: []time.Time{hole1, hole2},
	}

	split := win.coveredDailyHourlySplit()
	require.Equal(t, []dailyDateRange{
		{startDate: "2026-12-01", endDate: "2026-12-02"},
		{startDate: "2026-12-03", endDate: "2026-12-04"},
	}, split.dailyRanges)
	require.Equal(t, []timeRange{
		{start: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC), end: hole1},
		{start: time.Date(2026, 12, 2, 16, 0, 0, 0, time.UTC), end: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)},
		{start: d4, end: cutoff},
	}, split.hourlyRanges)
	require.Equal(t, []timeRange{
		{start: hole1, end: time.Date(2026, 12, 2, 16, 0, 0, 0, time.UTC)},
		{start: cutoff, end: end},
	}, win.rawRangesForEnd(end))

	// >6 missing hours must fail closed in getDimensionCoverageWindowHoleTolerant.
	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.SetDashboardRollupReadEnabled(true)
	repo.clock = func() time.Time { return end }

	tooManyHoles := make([]time.Time, defaultRollupMaxMissingHours+1)
	for i := range tooManyHoles {
		tooManyHoles[i] = d1.Add(time.Duration(i) * time.Hour)
	}
	expectCheckedCoverageWindowSQL(mock, end.Add(-10*time.Second), d1, d1, cutoff, rollupCoverageColAccount, tooManyHoles...)
	_, ok, txAborted := repo.getDimensionCoverageWindowHoleTolerant(context.Background(), d1, end, rollupCoverageColAccount)
	require.False(t, ok)
	require.False(t, txAborted)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAccountUsageHistoryWithHoleMergesDailyHourlyAndRawWithoutDoubleCount(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.SetDashboardRollupReadEnabled(true)

	now := time.Date(2026, 12, 4, 10, 30, 0, 0, time.UTC)
	repo.clock = func() time.Time { return now }
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	cutoff := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	hole := time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC)

	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL statement_timeout = '800ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	expectCheckedCoverageWindowSQL(mock, now.Add(-10*time.Second), start, start, cutoff, rollupCoverageColAccountDaily, hole)
	mock.ExpectExec(`SET LOCAL statement_timeout = '4500ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	// Complete hole-free Dec 1 from usage_account_daily
	mock.ExpectQuery(`FROM usage_account_daily`).
		WithArgs(int64(99), "2026-12-01", "2026-12-02").
		WillReturnRows(sqlmock.NewRows([]string{"date", "requests", "tokens", "cost", "actual_cost", "user_cost", "duration_sum", "duration_count"}).
			AddRow("2026-12-01", int64(100), int64(10000), 10.0, 8.0, 12.0, int64(50000), int64(100)))
	// Complete hole-free Dec 3 from usage_account_daily
	mock.ExpectQuery(`FROM usage_account_daily`).
		WithArgs(int64(99), "2026-12-03", "2026-12-04").
		WillReturnRows(sqlmock.NewRows([]string{"date", "requests", "tokens", "cost", "actual_cost", "user_cost", "duration_sum", "duration_count"}).
			AddRow("2026-12-03", int64(50), int64(5000), 5.0, 4.0, 6.0, int64(25000), int64(50)))
	// Dec 2 pre-hole [00:00, 14:00), post-hole [15:00, 24:00), and Dec 4 [00:00, 10:00) from usage_account_hourly
	mock.ExpectQuery(`FROM usage_account_hourly`).
		WithArgs(int64(99), time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC), hole, "UTC").
		WillReturnRows(sqlmock.NewRows([]string{"date", "requests", "tokens", "cost", "actual_cost", "user_cost", "duration_sum", "duration_count"}).
			AddRow("2026-12-02", int64(20), int64(2000), 2.0, 1.5, 2.5, int64(10000), int64(20)))
	mock.ExpectQuery(`FROM usage_account_hourly`).
		WithArgs(int64(99), hole.Add(time.Hour), time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), "UTC").
		WillReturnRows(sqlmock.NewRows([]string{"date", "requests", "tokens", "cost", "actual_cost", "user_cost", "duration_sum", "duration_count"}).
			AddRow("2026-12-02", int64(10), int64(1000), 1.0, 0.8, 1.2, int64(5000), int64(10)))
	mock.ExpectQuery(`FROM usage_account_hourly`).
		WithArgs(int64(99), time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC), cutoff, "UTC").
		WillReturnRows(sqlmock.NewRows([]string{"date", "requests", "tokens", "cost", "actual_cost", "user_cost", "duration_sum", "duration_count"}).
			AddRow("2026-12-04", int64(5), int64(500), 0.5, 0.4, 0.6, int64(2000), int64(5)))
	// Raw hole [Dec 2 14:00, 15:00) + raw open tail [Dec 4 10:00, Dec 5 00:00)
	mock.ExpectQuery(`FROM usage_logs`).
		WithArgs(int64(99), hole, hole.Add(time.Hour), "UTC").
		WillReturnRows(sqlmock.NewRows([]string{"date", "requests", "tokens", "cost", "actual_cost", "user_cost", "duration_sum", "duration_count"}).
			AddRow("2026-12-02", int64(3), int64(300), 0.3, 0.2, 0.4, int64(1500), int64(3)))
	mock.ExpectQuery(`FROM usage_logs`).
		WithArgs(int64(99), cutoff, end, "UTC").
		WillReturnRows(sqlmock.NewRows([]string{"date", "requests", "tokens", "cost", "actual_cost", "user_cost", "duration_sum", "duration_count"}).
			AddRow("2026-12-04", int64(2), int64(200), 0.2, 0.1, 0.3, int64(1000), int64(2)))
	mock.ExpectRollback()

	history, summary, covered, err := repo.queryAccountUsageHistoryWithRollups(context.Background(), db, 99, start, end)
	require.NoError(t, err)
	require.True(t, covered)
	require.Len(t, history, 4)
	// Dec 2 merges pre-hole (20) + post-hole (10) + raw hole (3) = 33
	require.Equal(t, "2026-12-02", history[1].Date)
	require.Equal(t, int64(33), history[1].Requests)
	require.InDelta(t, 2.5, history[1].ActualCost, 1e-9) // account_cost
	require.InDelta(t, 4.1, history[1].UserCost, 1e-9)   // actual_cost
	require.Equal(t, int64(190), summary.TotalRequests)
	require.InDelta(t, 15.0, summary.TotalCost, 1e-9)
	require.InDelta(t, 23.0, summary.TotalUserCost, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAccountExtendedDimsModelsAndStatsRollupReaders(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 10, 20, 0, 0, time.UTC)
	start := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	closedEnd := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)

	t.Run("GetModelStatsWithRollups serves upstream and mapping sources via account_dim_ext_computed_at", func(t *testing.T) {
		for _, tc := range []struct {
			source  string
			dimType string
			key     string
		}{
			{usagestats.ModelSourceUpstream, "model_upstream", "claude-opus-4-6-20260501"},
			{usagestats.ModelSourceMapping, "model_mapping", "claude-opus-4-6 -> claude-opus-4-6-20260501"},
		} {
			db, mock := newSQLMock(t)
			repo := newUsageLogRepositoryWithSQL(nil, db)
			repo.SetDashboardRollupReadEnabled(true)
			repo.clock = func() time.Time { return now }

			mock.ExpectBegin()
			expectCheckedCoverageWindowSQL(mock, now.Add(-10*time.Second), start, start, closedEnd, rollupCoverageColAccountDimExt)
			mock.ExpectQuery(`(?s)FROM usage_account_hourly_dimensions.*dimension_type = \$4`).
				WithArgs(int64(42), start, closedEnd, tc.dimType).
				WillReturnRows(sqlmock.NewRows([]string{
					"dimension_key", "requests", "input_tokens", "output_tokens",
					"cache_creation_tokens", "cache_read_tokens", "cost", "actual_cost", "account_cost",
				}).AddRow(tc.key, int64(15), int64(1000), int64(500), int64(0), int64(0), 2.0, 2.5, 1.8))
			mock.ExpectRollback()

			got, covered, err := repo.GetModelStatsWithRollups(ctx, start, closedEnd, UsageLogFilters{
				AccountID:       42,
				OmitAccountCost: false,
			}, tc.source)
			require.NoError(t, err)
			require.True(t, covered)
			require.Len(t, got, 1)
			require.Equal(t, tc.key, got[0].Model)
			require.InDelta(t, 2.5, got[0].ActualCost, 1e-9)
			require.InDelta(t, 1.8, got[0].AccountCost, 1e-9)
			require.NoError(t, mock.ExpectationsWereMet())
		}
	})

	t.Run("GetStatsWithRollups default scope for account_id merges account hourly + extended endpoints and obeys OmitAccountCost", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		mock.ExpectBegin()
		expectCheckedCoverageWindowSQL(mock, now.Add(-10*time.Second), start, start, closedEnd, rollupCoverageColAccountDimExt)
		expectCheckedCoverageWindowSQL(mock, now.Add(-10*time.Second), start, start, closedEnd, rollupCoverageColAccount)
		mock.ExpectQuery(`(?s)FROM usage_account_hourly\s+WHERE account_id = \$1`).
			WithArgs(int64(42), start, closedEnd).
			WillReturnRows(sqlmock.NewRows([]string{
				"reqs", "in", "out", "cc", "cr", "cost", "actual", "account", "dur", "cnt",
			}).AddRow(int64(50), int64(5000), int64(1000), int64(0), int64(0), 5.0, 6.0, 0.0, int64(25000), int64(50)))
		mock.ExpectQuery(`(?s)FROM usage_account_hourly_dimensions.*dimension_type = ANY\(\$4::text\[\]\)`).
			WithArgs(int64(42), start, closedEnd, pq.Array([]string{"inbound_endpoint", "upstream_endpoint", "endpoint_path"})).
			WillReturnRows(sqlmock.NewRows([]string{
				"dimension_type", "dimension_key", "reqs", "tokens", "cost", "actual", "account",
			}).
				AddRow("inbound_endpoint", "/v1/messages", int64(50), int64(6000), 5.0, 6.0, 4.2).
				AddRow("upstream_endpoint", "/v1/messages", int64(50), int64(6000), 5.0, 6.0, 4.2).
				AddRow("endpoint_path", "/v1/messages -> /v1/messages", int64(50), int64(6000), 5.0, 6.0, 4.2))
		mock.ExpectRollback()

		stats, covered, err := repo.GetStatsWithRollups(ctx, UsageLogFilters{
			AccountID:       42,
			StartTime:       &start,
			EndTime:         &closedEnd,
			OmitAccountCost: true,
		})
		require.NoError(t, err)
		require.True(t, covered)
		require.Equal(t, int64(50), stats.TotalRequests)
		require.InDelta(t, 500.0, stats.AverageDurationMs, 1e-6)
		require.Zero(t, *stats.TotalAccountCost)
		require.Len(t, stats.Endpoints, 1)
		require.Zero(t, stats.Endpoints[0].AccountCost)
		require.Len(t, stats.EndpointPaths, 1)
		require.Equal(t, "/v1/messages -> /v1/messages", stats.EndpointPaths[0].Endpoint)
		require.Zero(t, stats.EndpointPaths[0].AccountCost)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestAPIKeyModelStatsWithRollupsMergesDailyHourlyAndRawTail(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 10, 25, 0, 0, time.UTC)
	start := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 10, 10, 25, 0, 0, time.UTC)
	dec10 := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	cutoff := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)

	t.Run("merges daily + hourly + open raw tail with distinct actual_cost and account_cost", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		mock.ExpectBegin()
		expectCheckedCoverageWindowSQL(mock, now.Add(-10*time.Second), start, start, cutoff, rollupCoverageColAPIKeyModel)
		mock.ExpectQuery(`(?s)FROM usage_api_key_model_daily\s+WHERE api_key_id = \$1 AND bucket_date >= \$2::date AND bucket_date < \$3::date AND user_id = \$4 GROUP BY model`).
			WithArgs(int64(77), "2026-12-08", "2026-12-10", int64(501)).
			WillReturnRows(sqlmock.NewRows([]string{
				"model", "reqs", "in", "out", "cc", "cr", "cost", "actual", "account",
			}).AddRow("claude-sonnet-4", int64(100), int64(10000), int64(2000), int64(500), int64(1500), 10.0, 8.0, 9.0))
		mock.ExpectQuery(`(?s)FROM usage_api_key_model_hourly\s+WHERE api_key_id = \$1 AND bucket_start >= \$2 AND bucket_start < \$3 AND user_id = \$4 GROUP BY model`).
			WithArgs(int64(77), dec10, cutoff, int64(501)).
			WillReturnRows(sqlmock.NewRows([]string{
				"model", "reqs", "in", "out", "cc", "cr", "cost", "actual", "account",
			}).AddRow("claude-sonnet-4", int64(10), int64(1000), int64(200), int64(0), int64(0), 1.0, 0.8, 0.9))
		mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE created_at >= \$1 AND created_at < \$2 AND user_id = \$3 AND api_key_id = \$4`).
			WithArgs(cutoff, end, int64(501), int64(77)).
			WillReturnRows(sqlmock.NewRows([]string{
				"model", "requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost", "actual_cost", "account_cost",
			}).AddRow("claude-sonnet-4", int64(2), int64(200), int64(50), int64(0), int64(0), int64(250), 0.2, 0.15, 0.18))
		mock.ExpectRollback()

		stats, covered, err := repo.GetModelStatsWithRollups(ctx, start, end, UsageLogFilters{
			UserID:   501,
			APIKeyID: 77,
		}, usagestats.ModelSourceRequested)
		require.NoError(t, err)
		require.True(t, covered)
		require.Len(t, stats, 1)
		require.Equal(t, "claude-sonnet-4", stats[0].Model)
		require.Equal(t, int64(112), stats[0].Requests)
		require.Equal(t, int64(15450), stats[0].TotalTokens)
		require.InDelta(t, 11.2, stats[0].Cost, 1e-9)
		require.InDelta(t, 8.95, stats[0].ActualCost, 1e-9)
		require.InDelta(t, 10.08, stats[0].AccountCost, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("OmitAccountCost zeros AccountCost and unsupported model source falls back cleanly", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		repo.SetDashboardRollupReadEnabled(true)
		repo.clock = func() time.Time { return now }

		// Upstream source is not eligible for usage_api_key_model_* -> returns covered=false with 0 queries.
		_, covered, err := repo.GetModelStatsWithRollups(ctx, start, cutoff, UsageLogFilters{APIKeyID: 77}, usagestats.ModelSourceUpstream)
		require.NoError(t, err)
		require.False(t, covered)

		mock.ExpectBegin()
		expectCheckedCoverageWindowSQL(mock, now.Add(-10*time.Second), start, start, cutoff, rollupCoverageColAPIKeyModel)
		mock.ExpectQuery(`FROM usage_api_key_model_daily`).
			WithArgs(int64(77), "2026-12-08", "2026-12-10").
			WillReturnRows(sqlmock.NewRows([]string{
				"model", "reqs", "in", "out", "cc", "cr", "cost", "actual", "account",
			}).AddRow("gpt-5", int64(5), int64(500), int64(100), int64(0), int64(0), 1.0, 0.7, 0.9))
		mock.ExpectQuery(`FROM usage_api_key_model_hourly`).
			WithArgs(int64(77), dec10, cutoff).
			WillReturnRows(sqlmock.NewRows([]string{"model", "reqs", "in", "out", "cc", "cr", "cost", "actual", "account"}))
		mock.ExpectRollback()

		stats, covered, err := repo.GetModelStatsWithRollups(ctx, start, cutoff, UsageLogFilters{
			APIKeyID:        77,
			OmitAccountCost: true,
		}, usagestats.ModelSourceRequested)
		require.NoError(t, err)
		require.True(t, covered)
		require.Len(t, stats, 1)
		require.Zero(t, stats[0].AccountCost)
		require.InDelta(t, 0.7, stats[0].ActualCost, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestHoleTolerantRollupWindowRejectsSubHourDSTShift(t *testing.T) {
	useRollupTestTimezone(t, "Australia/Lord_Howe")
	loc, err := time.LoadLocation("Australia/Lord_Howe")
	require.NoError(t, err)

	// 2026-10-04 02:00+10:30 springs forward 30m to 02:30+11:00.
	start := time.Date(2026, 10, 4, 1, 0, 0, 0, loc)
	end := time.Date(2026, 10, 4, 5, 0, 0, 0, loc)
	now := end.Add(10 * time.Minute)
	require.True(t, hasSubHourOffsetShift(start.UTC(), end.UTC()))

	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.SetDashboardRollupReadEnabled(true)
	repo.clock = func() time.Time { return now }

	mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark WHERE id = 1`).
		WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now.Add(-10 * time.Second).UTC()))
	mock.ExpectQuery(`SELECT COALESCE\(MIN\(bucket_start\), TIMESTAMPTZ 'epoch'\) FROM usage_dashboard_hourly_dimension_coverage WHERE account_computed_at IS NOT NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(start.UTC()))

	// Must reject sub-hour DST transition BEFORE running fixed 1-hour missing-hours probe!
	_, ok, txAborted := repo.getDimensionCoverageWindowHoleTolerant(context.Background(), start, end, rollupCoverageColAccount)
	require.False(t, ok)
	require.False(t, txAborted)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAccountUsageHistoryPreBackfillPrefixUsesHourlyRollup(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.SetDashboardRollupReadEnabled(true)

	now := time.Date(2026, 12, 4, 10, 30, 0, 0, time.UTC)
	repo.clock = func() time.Time { return now }
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	dailyStart := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	cutoff := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)

	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL statement_timeout = '800ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	// Daily coverage only starts at Dec 3 (mid-backfill).
	expectCheckedCoverageWindowSQL(mock, now.Add(-10*time.Second), dailyStart, dailyStart, cutoff, rollupCoverageColAccountDaily)
	mock.ExpectExec(`SET LOCAL statement_timeout = '4500ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	// Pre-backfill prefix [Dec 1, Dec 3) probes usage_account_hourly inside the SAME snapshot!
	expectCheckedCoverageWindowSQL(mock, now.Add(-10*time.Second), start, start, dailyStart, rollupCoverageColAccount)
	// Reads [Dec 1, Dec 3) from usage_account_hourly (NO raw usage_logs scan for Dec 1-2!).
	mock.ExpectQuery(`FROM usage_account_hourly`).
		WithArgs(int64(42), instant(start), instant(dailyStart), "UTC").
		WillReturnRows(sqlmock.NewRows([]string{"date", "requests", "tokens", "cost", "actual_cost", "user_cost", "duration_sum", "duration_count"}).
			AddRow("2026-12-01", int64(50), int64(5000), 5.0, 4.0, 4.5, int64(5000), int64(50)).
			AddRow("2026-12-02", int64(60), int64(6000), 6.0, 4.8, 5.4, int64(6000), int64(60)))
	// Reads Dec 3 from usage_account_daily + Dec 4 [00:00, 10:00) from usage_account_hourly.
	mock.ExpectQuery(`FROM usage_account_daily`).
		WithArgs(int64(42), "2026-12-03", "2026-12-04").
		WillReturnRows(sqlmock.NewRows([]string{"date", "requests", "tokens", "cost", "actual_cost", "user_cost", "duration_sum", "duration_count"}).
			AddRow("2026-12-03", int64(70), int64(7000), 7.0, 5.6, 6.3, int64(7000), int64(70)))
	mock.ExpectQuery(`FROM usage_account_hourly`).
		WithArgs(int64(42), time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC), cutoff, "UTC").
		WillReturnRows(sqlmock.NewRows([]string{"date", "requests", "tokens", "cost", "actual_cost", "user_cost", "duration_sum", "duration_count"}).
			AddRow("2026-12-04", int64(20), int64(2000), 2.0, 1.6, 1.8, int64(2000), int64(20)))
	// ONLY open tail [Dec 4 10:00, Dec 5 00:00) reads raw usage_logs!
	mock.ExpectQuery(`FROM usage_logs`).
		WithArgs(int64(42), instant(cutoff), instant(end), "UTC").
		WillReturnRows(sqlmock.NewRows([]string{"date", "requests", "tokens", "cost", "actual_cost", "user_cost", "duration_sum", "duration_count"}).
			AddRow("2026-12-04", int64(5), int64(500), 0.5, 0.4, 0.45, int64(500), int64(5)))
	mock.ExpectRollback()

	history, summary, covered, err := repo.queryAccountUsageHistoryWithRollups(context.Background(), db, 42, start, end)
	require.NoError(t, err)
	require.True(t, covered)
	require.Len(t, history, 4)
	require.Equal(t, int64(205), summary.TotalRequests)
	require.InDelta(t, 16.4, summary.TotalCost, 1e-9)
	require.InDelta(t, 18.45, summary.TotalUserCost, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}
