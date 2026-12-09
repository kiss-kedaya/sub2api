package opsreconcile

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestPlanRateHistoryCollapse_PrevNotEqualTo(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	rows := []RateHistoryRow{
		{ID: 1, GroupID: 101, OldRate: decimal.RequireFromString("0.8"), NewRate: decimal.RequireFromString("1.0"), ChangedAt: t0},
		{ID: 2, GroupID: 101, OldRate: decimal.RequireFromString("1.0"), NewRate: decimal.RequireFromString("2.0"), ChangedAt: t0.Add(time.Hour)},
		{ID: 3, GroupID: 101, OldRate: decimal.RequireFromString("2.0"), NewRate: decimal.RequireFromString("1.5"), ChangedAt: t0.Add(2 * time.Hour)},
		{ID: 4, GroupID: 101, OldRate: decimal.RequireFromString("1.5"), NewRate: decimal.RequireFromString("1.6"), ChangedAt: t0.Add(24 * time.Hour)},
	}

	plan := PlanRateHistoryCollapse(
		rows,
		decimal.RequireFromString("2.0"),
		decimal.RequireFromString("1.5"),
		t0.Add(time.Hour+5*time.Minute),
		t0.Add(2*time.Hour-5*time.Minute),
	)
	require.Equal(t, 1, plan.MatchedHops)
	require.Equal(t, 1, plan.Collapsed)
	require.Equal(t, 0, plan.DeletedPairs)
	require.Equal(t, []int64{2}, plan.DeleteIDs)
	require.Len(t, plan.Updates, 1)
	require.Equal(t, int64(3), plan.Updates[0].ID)
	require.True(t, decimal.RequireFromString("1.0").Equal(plan.Updates[0].NewOldRate))
	require.Len(t, plan.Backups, 2)
	require.Equal(t, RateHistoryActionDeleted, plan.Backups[0].Action)
	require.Nil(t, plan.Backups[0].ExpectedNewOldRate)
	require.Equal(t, RateHistoryActionUpdated, plan.Backups[1].Action)
	require.NotNil(t, plan.Backups[1].ExpectedNewOldRate)
	require.True(t, decimal.RequireFromString("1.0").Equal(*plan.Backups[1].ExpectedNewOldRate))
}

func TestPlanRateHistoryCollapse_HalfOpenBoundaryAndPrevEqualTo(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	t2 := t0.Add(2 * time.Hour)
	t3 := t0.Add(3 * time.Hour)

	rows := []RateHistoryRow{
		// Earlier incident ended at EXACTLY t1: half-open [t0, t1) does NOT overlap [t1, t2).
		{ID: 1, GroupID: 101, OldRate: decimal.RequireFromString("1.0"), NewRate: decimal.RequireFromString("2.0"), ChangedAt: t0},
		{ID: 2, GroupID: 101, OldRate: decimal.RequireFromString("2.0"), NewRate: decimal.RequireFromString("1.0"), ChangedAt: t1},
		// Target incident active on [t1, t2): overlaps [t1, t2) cleanly.
		{ID: 10, GroupID: 101, OldRate: decimal.RequireFromString("1.0"), NewRate: decimal.RequireFromString("2.0"), ChangedAt: t1},
		{ID: 11, GroupID: 101, OldRate: decimal.RequireFromString("2.0"), NewRate: decimal.RequireFromString("1.0"), ChangedAt: t2},
		// Later incident started at EXACTLY t2: half-open [t2, t3) does NOT overlap [t1, t2).
		{ID: 20, GroupID: 101, OldRate: decimal.RequireFromString("1.0"), NewRate: decimal.RequireFromString("2.0"), ChangedAt: t2},
		{ID: 21, GroupID: 101, OldRate: decimal.RequireFromString("2.0"), NewRate: decimal.RequireFromString("1.0"), ChangedAt: t3},
	}

	plan := PlanRateHistoryCollapse(
		rows,
		decimal.RequireFromString("2.0"),
		decimal.RequireFromString("1.0"),
		t1,
		t2,
	)
	require.Equal(t, 1, plan.MatchedHops)
	require.Equal(t, 0, plan.Collapsed)
	require.Equal(t, 1, plan.DeletedPairs)
	require.Equal(t, []int64{10, 11}, plan.DeleteIDs)
	require.Empty(t, plan.Updates)
}

func expectRepriceTimeouts(mock sqlmock.Sqlmock) {
	mock.ExpectExec(`SET LOCAL search_path = "public", pg_catalog`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT set_config\('lock_timeout'`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("5000ms"))
	mock.ExpectQuery(`SELECT set_config\('statement_timeout'`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("60000ms"))
}

func expectRepriceBackupTables(mock sqlmock.Sqlmock, runID string) {
	for _, suffix := range []string{"meta", "usage", "users", "keys", "rate_history"} {
		mock.ExpectExec(`CREATE TABLE IF NOT EXISTS "public"\."ops_refund_` + runID + `_` + suffix + `"`).
			WillReturnResult(sqlmock.NewResult(0, 0))
	}
}

func expectRepriceCoreMutations(mock sqlmock.Sqlmock, runID string) {
	// Insert meta -> run_no = 1
	mock.ExpectQuery(`INSERT INTO "public"\."ops_refund_` + runID + `_meta"`).
		WillReturnRows(sqlmock.NewRows([]string{"run_no"}).AddRow(int64(1)))

	// Single atomic UPDATE usage_logs ... RETURNING -> INSERT ops_refund_<run_id>_usage
	// with bonus-funded exclusion and 8-decimal per-row billing quantization.
	mock.ExpectExec(`WITH target AS.*subsite_funding_mode.*subsite_bonus_deducted.*FOR UPDATE.*UPDATE "public"\."usage_logs" ul.*RETURNING.*ROUND\(t\.old_actual_cost::numeric, 8\) - ROUND\(t\.new_actual_cost::numeric, 8\).*INSERT INTO "public"\."ops_refund_` + runID + `_usage"`).
		WillReturnResult(sqlmock.NewResult(0, 3))

	// Lock affected users ORDER BY u.id FOR UPDATE
	mock.ExpectQuery(`SELECT u\.id\s+FROM "public"\."users" u.*ORDER BY u\.id\s+FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(10)).AddRow(int64(20)))

	// Snapshot affected users
	mock.ExpectExec(`INSERT INTO "public"\."ops_refund_` + runID + `_users"`).
		WillReturnResult(sqlmock.NewResult(0, 2))

	// Atomic CTE: INSERT redeem_codes (NOT EXISTS) + redeem_code_hashes -> UPDATE users FROM inserted_redeems
	mock.ExpectExec(`WITH inserted_redeems AS \(\s*INSERT INTO "public"\."redeem_codes".*'admin_balance'.*'used'.*NOT EXISTS.*INSERT INTO "public"\."redeem_code_hashes".*UPDATE "public"\."users" u.*FROM inserted_redeems ir`).
		WillReturnResult(sqlmock.NewResult(0, 2))

	// Lock quota>0 api_keys ORDER BY k.id FOR UPDATE
	mock.ExpectQuery(`SELECT k\.id\s+FROM "public"\."api_keys" k\s+WHERE k\.quota > 0.*ORDER BY k\.id\s+FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(501)))

	// Snapshot quota>0 api_keys (with old_status / new_status)
	mock.ExpectExec(`INSERT INTO "public"\."ops_refund_` + runID + `_keys".*old_status, new_status`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	// Decrement api_keys.quota_used and recover quota_exhausted -> active
	mock.ExpectQuery(`WITH updated AS \(\s*UPDATE "public"\."api_keys" k\s+SET quota_used = GREATEST.*WHEN k\.status = 'quota_exhausted'`).
		WillReturnRows(sqlmock.NewRows([]string{"updated", "reactivated"}).AddRow(int64(1), int64(1)))

	// Load user deltas & key deltas
	mock.ExpectQuery(`SELECT user_id, ROUND\(SUM\(refund_amount\)`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "refund"}).
			AddRow(int64(10), "1.50000000").
			AddRow(int64(20), "2.25000000"))

	mock.ExpectQuery(`SELECT api_key_id, MAX\(key_hash\), ROUND\(SUM\(applied_quota_delta\)`).
		WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "key_hash", "delta"}).
			AddRow(int64(501), strings.Repeat("a", 64), "1.50000000"))
}

func expectRepriceReconcile(mock sqlmock.Sqlmock, runID string, balDrift string, missingRedeem, remRows int64, quotaDrift string) {
	mock.ExpectQuery(`SELECT COALESCE\(MAX\(ABS\(u\.balance`).
		WillReturnRows(sqlmock.NewRows([]string{"drift"}).AddRow(balDrift))
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint\s+FROM "public"\."ops_refund_` + runID + `_users" b`).
		WillReturnRows(sqlmock.NewRows([]string{"missing"}).AddRow(missingRedeem))
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint\s+FROM "public"\."usage_logs" ul.*subsite_funding_mode.*subsite_bonus_deducted`).
		WillReturnRows(sqlmock.NewRows([]string{"remaining"}).AddRow(remRows))
	mock.ExpectQuery(`SELECT COALESCE\(MAX\(ABS\(k\.quota_used`).
		WillReturnRows(sqlmock.NewRows([]string{"qdrift"}).AddRow(quotaDrift))
}

func TestRunRepriceRefund_DryRunRollbacksWithFullReportAndBonusExclusion(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	runID := "dry_01"

	mock.ExpectBegin()
	expectRepriceTimeouts(mock)
	mock.ExpectQuery(`FROM "public"\."usage_logs" ul.*ul\.created_at >= \$3\s+AND ul\.created_at < \$4`).
		WillReturnRows(sqlmock.NewRows([]string{"total", "eligible", "sub", "team", "bonus", "subsite", "nonpos"}).
			AddRow(int64(8), int64(3), int64(1), int64(1), int64(2), int64(1), int64(0)))
	expectRepriceBackupTables(mock, runID)
	expectRepriceCoreMutations(mock, runID)
	expectRepriceReconcile(mock, runID, "0", 0, 0, "0")
	mock.ExpectRollback()

	report, err := RunRepriceRefund(context.Background(), db, nil, RepriceRefundOptions{
		RunID:    runID,
		GroupID:  101,
		FromRate: decimal.RequireFromString("2.0"),
		ToRate:   decimal.RequireFromString("1.0"),
		Since:    t0,
		Until:    t1,
		Mode:     ModeDryRun,
	})
	require.NoError(t, err)
	require.False(t, report.Committed)
	require.Equal(t, int64(1), report.RunNo)
	require.Equal(t, int64(8), report.Preflight.TotalMatchedRows)
	require.Equal(t, int64(3), report.Preflight.EligibleRows)
	require.Equal(t, int64(2), report.Preflight.ExcludedSubsiteBonusRows)
	require.Equal(t, int64(1), report.APIKeysReactivated)
	require.Equal(t, "3.75000000", report.TotalRefundUSD.StringFixed(8))
	require.NotNil(t, report.Reconciliation)
	require.True(t, report.Reconciliation.Passed())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRunRepriceRefund_ConcurrentLosingRunBecomesSafeNoOp(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	runID := "race_loser"

	mock.ExpectBegin()
	expectRepriceTimeouts(mock)
	// Preflight saw 3 rows before concurrent winner committed.
	mock.ExpectQuery(`FROM "public"\."usage_logs" ul`).
		WillReturnRows(sqlmock.NewRows([]string{"total", "eligible", "sub", "team", "bonus", "subsite", "nonpos"}).
			AddRow(int64(3), int64(3), int64(0), int64(0), int64(0), int64(0), int64(0)))
	expectRepriceBackupTables(mock, runID)
	mock.ExpectQuery(`INSERT INTO "public"\."ops_refund_` + runID + `_meta"`).
		WillReturnRows(sqlmock.NewRows([]string{"run_no"}).AddRow(int64(1)))
	// Atomic UPDATE ... RETURNING mutates 0 rows because concurrent winner already repriced them!
	mock.ExpectExec(`WITH target AS.*UPDATE "public"\."usage_logs" ul.*RETURNING`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	// Losing transaction MUST rollback immediately without crediting users or api_keys!
	mock.ExpectRollback()

	report, err := RunRepriceRefund(context.Background(), db, nil, RepriceRefundOptions{
		RunID:    runID,
		GroupID:  101,
		FromRate: decimal.RequireFromString("2.0"),
		ToRate:   decimal.RequireFromString("1.0"),
		Since:    t0,
		Until:    t1,
		Mode:     ModeApply,
	})
	require.NoError(t, err)
	require.True(t, report.NoOp)
	require.False(t, report.Committed)
	require.Zero(t, report.UsersRefunded)
	require.Zero(t, report.RedeemCodesIssued)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRunRepriceRefund_ApplyCommitsWithRateHistoryAndRedisSync(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	require.NoError(t, mr.Set(RedisBalanceKey(10), "20.00000000"))
	mr.SetTTL(RedisBalanceKey(10), 200*time.Second)

	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	runID := "apply_01"

	mock.ExpectBegin()
	expectRepriceTimeouts(mock)
	mock.ExpectQuery(`FROM "public"\."usage_logs" ul`).
		WillReturnRows(sqlmock.NewRows([]string{"total", "eligible", "sub", "team", "bonus", "subsite", "nonpos"}).
			AddRow(int64(3), int64(3), int64(0), int64(0), int64(0), int64(0), int64(0)))

	mock.ExpectQuery(`FROM "public"\."group_rate_history"\s+WHERE group_id = \$1\s+ORDER BY changed_at ASC, id ASC\s+FOR UPDATE`).
		WithArgs(int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "group_id", "old_rate", "new_rate", "changed_at"}).
			AddRow(int64(50), int64(101), "1.0000", "2.0000", t0).
			AddRow(int64(51), int64(101), "2.0000", "1.5000", t1))

	expectRepriceBackupTables(mock, runID)
	expectRepriceCoreMutations(mock, runID)

	mock.ExpectExec(`INSERT INTO "public"\."ops_refund_` + runID + `_rate_history"`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO "public"\."ops_refund_` + runID + `_rate_history"`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "public"\."group_rate_history" SET old_rate = \$2::numeric WHERE id = \$1`).
		WithArgs(int64(51), "1.0000").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`DELETE FROM "public"\."group_rate_history" WHERE id = ANY\(\$1\)`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	expectRepriceReconcile(mock, runID, "0", 0, 0, "0")
	mock.ExpectCommit()

	// Post-commit redis_apply_synced_at watermark update
	mock.ExpectExec(`UPDATE "public"\."ops_refund_` + runID + `_meta" SET redis_apply_synced_at = NOW\(\)`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	report, err := RunRepriceRefund(context.Background(), db, NewRedisCacheSyncer(rdb), RepriceRefundOptions{
		RunID:            runID,
		GroupID:          101,
		FromRate:         decimal.RequireFromString("2.0"),
		ToRate:           decimal.RequireFromString("1.5"),
		Since:            t0,
		Until:            t1,
		Mode:             ModeApply,
		CleanRateHistory: true,
	})
	require.NoError(t, err)
	require.True(t, report.Committed)
	require.False(t, report.RedisSyncPending)
	require.Equal(t, 1, report.RateHistory.Collapsed)
	require.Equal(t, 1, report.Redis.BalanceKeysAdjusted)

	gotBal, err := mr.Get(RedisBalanceKey(10))
	require.NoError(t, err)
	require.Equal(t, "21.50000000", gotBal)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRunRepriceRefund_ReconcileFailureAbortsAndRollbacks(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		balDrift      string
		missingRedeem int64
		remRows       int64
		quotaDrift    string
		wantSubstr    string
	}{
		{name: "balance_drift", balDrift: "0.00000001", wantSubstr: "max_balance_drift=0.00000001"},
		{name: "missing_redeem", balDrift: "0", missingRedeem: 1, wantSubstr: "users_missing_redeem=1"},
		{name: "remaining_from_rate", balDrift: "0", remRows: 2, wantSubstr: "remaining_from_rate_rows=2"},
		{name: "quota_drift", balDrift: "0", quotaDrift: "0.05", wantSubstr: "quota_drift=0.05"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()

			t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
			t1 := t0.Add(time.Hour)
			runID := "abort_" + tc.name
			if len(runID) > 35 {
				runID = runID[:35]
			}
			quotaDrift := tc.quotaDrift
			if quotaDrift == "" {
				quotaDrift = "0"
			}

			mock.ExpectBegin()
			expectRepriceTimeouts(mock)
			mock.ExpectQuery(`FROM "public"\."usage_logs" ul`).
				WillReturnRows(sqlmock.NewRows([]string{"total", "eligible", "sub", "team", "bonus", "subsite", "nonpos"}).
					AddRow(int64(3), int64(3), int64(0), int64(0), int64(0), int64(0), int64(0)))
			expectRepriceBackupTables(mock, runID)
			expectRepriceCoreMutations(mock, runID)
			expectRepriceReconcile(mock, runID, tc.balDrift, tc.missingRedeem, tc.remRows, quotaDrift)
			mock.ExpectRollback()

			report, err := RunRepriceRefund(context.Background(), db, nil, RepriceRefundOptions{
				RunID:    runID,
				GroupID:  101,
				FromRate: decimal.RequireFromString("2.0"),
				ToRate:   decimal.RequireFromString("1.0"),
				Since:    t0,
				Until:    t1,
				Mode:     ModeApply,
			})
			require.ErrorIs(t, err, ErrReconciliationFailed)
			require.Contains(t, err.Error(), tc.wantSubstr)
			require.NotNil(t, report)
			require.False(t, report.Committed)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestRunRepriceRefund_IdempotentNoOpAndPendingRedisNotice(t *testing.T) {
	t.Parallel()

	t.Run("clean_noop", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
		t1 := t0.Add(time.Hour)

		mock.ExpectBegin()
		expectRepriceTimeouts(mock)
		mock.ExpectQuery(`FROM "public"\."usage_logs" ul`).
			WillReturnRows(sqlmock.NewRows([]string{"total", "eligible", "sub", "team", "bonus", "subsite", "nonpos"}).
				AddRow(int64(0), int64(0), int64(0), int64(0), int64(0), int64(0), int64(0)))
		mock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).
			WithArgs(`"public"."ops_refund_idem_01_meta"`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectRollback()

		report, err := RunRepriceRefund(context.Background(), db, nil, RepriceRefundOptions{
			RunID:    "idem_01",
			GroupID:  101,
			FromRate: decimal.RequireFromString("2.0"),
			ToRate:   decimal.RequireFromString("1.0"),
			Since:    t0,
			Until:    t1,
			Mode:     ModeApply,
		})
		require.NoError(t, err)
		require.True(t, report.NoOp)
		require.False(t, report.RedisSyncPending)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("surfaces_pending_redis_sync", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
		t1 := t0.Add(time.Hour)

		mock.ExpectBegin()
		expectRepriceTimeouts(mock)
		mock.ExpectQuery(`FROM "public"\."usage_logs" ul`).
			WillReturnRows(sqlmock.NewRows([]string{"total", "eligible", "sub", "team", "bonus", "subsite", "nonpos"}).
				AddRow(int64(0), int64(0), int64(0), int64(0), int64(0), int64(0), int64(0)))
		mock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).
			WithArgs(`"public"."ops_refund_idem_pending_meta"`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectQuery(`FROM "public"\."ops_refund_idem_pending_meta"`).
			WithArgs("idem_pending").
			WillReturnRows(sqlmock.NewRows([]string{"cnt"}).AddRow(int64(1)))
		mock.ExpectRollback()

		report, err := RunRepriceRefund(context.Background(), db, nil, RepriceRefundOptions{
			RunID:    "idem_pending",
			GroupID:  101,
			FromRate: decimal.RequireFromString("2.0"),
			ToRate:   decimal.RequireFromString("1.0"),
			Since:    t0,
			Until:    t1,
			Mode:     ModeApply,
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "--sync-redis-only")
		require.True(t, report.RedisSyncPending)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestRunRepriceRefund_RollbackRestoresStateAndEnforcesDriftGuards(t *testing.T) {
	t.Parallel()

	t.Run("happy_path_restores_and_reexhausts", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		runID := "rb_01"
		mock.ExpectBegin()
		expectRepriceTimeouts(mock)
		mock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).
			WithArgs(`"public"."ops_refund_` + runID + `_meta"`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectQuery(`FROM "public"\."ops_refund_` + runID + `_meta"`).
			WithArgs(runID).
			WillReturnRows(sqlmock.NewRows([]string{"run_no", "group_id", "from_rate", "to_rate"}).
				AddRow(int64(1), int64(101), "2.0000", "1.0000"))

		// Deterministic locks: usage_logs, group_rate_history, users, api_keys
		mock.ExpectQuery(`SELECT ul\.id\s+FROM "public"\."usage_logs" ul.*ORDER BY ul\.id\s+FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))
		mock.ExpectQuery(`SELECT id\s+FROM "public"\."group_rate_history".*ORDER BY id\s+FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(51)))
		mock.ExpectQuery(`SELECT u\.id\s+FROM "public"\."users" u.*ORDER BY u\.id\s+FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(10)))
		mock.ExpectQuery(`SELECT k\.id\s+FROM "public"\."api_keys" k.*ORDER BY k\.id\s+FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(501)))

		// Drift checks pass (0 drifted usage_logs, 0 drifted group_rate_history)
		mock.ExpectQuery(`FROM expected e\s+LEFT JOIN "public"\."usage_logs" ul`).
			WillReturnRows(sqlmock.NewRows([]string{"drift"}).AddRow(int64(0)))
		mock.ExpectQuery(`FROM expected e\s+LEFT JOIN "public"\."group_rate_history" h`).
			WillReturnRows(sqlmock.NewRows([]string{"drift"}).AddRow(int64(0)))

		mock.ExpectQuery(`SELECT user_id, ROUND\(SUM\(refund_amount\)`).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "refund"}).AddRow(int64(10), "1.50000000"))
		mock.ExpectQuery(`SELECT api_key_id, MAX\(key_hash\), ROUND\(SUM\(applied_quota_delta\)`).
			WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "key_hash", "delta"}).
				AddRow(int64(501), strings.Repeat("a", 64), "1.50000000"))

		mock.ExpectExec(`UPDATE "public"\."usage_logs" ul\s+SET rate_multiplier = orig\.old_rate_multiplier`).
			WillReturnResult(sqlmock.NewResult(0, 3))
		mock.ExpectExec(`UPDATE "public"\."users" u\s+SET balance = ROUND\(\(u\.balance - agg\.total_refund\)`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM "public"\."redeem_codes" rc`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`UPDATE "public"\."api_keys" k.*WHEN fs\.old_status = 'quota_exhausted'`).
			WillReturnRows(sqlmock.NewRows([]string{"updated", "reexhausted"}).AddRow(int64(1), int64(1)))
		mock.ExpectExec(`INSERT INTO "public"\."group_rate_history".*ON CONFLICT \(id\) DO UPDATE`).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`UPDATE "public"\."ops_refund_` + runID + `_meta"\s+SET status = 'rolled_back'`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		report, err := RunRepriceRefund(context.Background(), db, nil, RepriceRefundOptions{
			RunID:   runID,
			GroupID: 101,
			Mode:    ModeRollback,
		})
		require.NoError(t, err)
		require.True(t, report.Committed)
		require.Equal(t, int64(1), report.APIKeysReexhausted)
		require.Equal(t, int64(2), report.RateHistoryRestored)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("aborts_on_usage_logs_drift", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		runID := "rb_drift_ul"
		mock.ExpectBegin()
		expectRepriceTimeouts(mock)
		mock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).
			WithArgs(`"public"."ops_refund_` + runID + `_meta"`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectQuery(`FROM "public"\."ops_refund_` + runID + `_meta"`).
			WithArgs(runID).
			WillReturnRows(sqlmock.NewRows([]string{"run_no", "group_id", "from_rate", "to_rate"}).
				AddRow(int64(1), int64(101), "2.0000", "1.0000"))
		mock.ExpectQuery(`FROM "public"\."usage_logs" ul.*FOR UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))
		mock.ExpectQuery(`FROM "public"\."group_rate_history".*FOR UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(`FROM "public"\."users" u.*FOR UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(10)))
		mock.ExpectQuery(`FROM "public"\."api_keys" k.*FOR UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id"}))

		// 1 usage_log changed by a newer correction -> MUST abort!
		mock.ExpectQuery(`FROM expected e\s+LEFT JOIN "public"\."usage_logs" ul`).
			WillReturnRows(sqlmock.NewRows([]string{"drift"}).AddRow(int64(1)))
		mock.ExpectRollback()

		_, err = RunRepriceRefund(context.Background(), db, nil, RepriceRefundOptions{
			RunID: runID,
			Mode:  ModeRollback,
		})
		require.ErrorIs(t, err, ErrRollbackDrift)
		require.Contains(t, err.Error(), "usage_logs")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("aborts_on_rate_history_drift", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		runID := "rb_drift_rh"
		mock.ExpectBegin()
		expectRepriceTimeouts(mock)
		mock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).
			WithArgs(`"public"."ops_refund_` + runID + `_meta"`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectQuery(`FROM "public"\."ops_refund_` + runID + `_meta"`).
			WithArgs(runID).
			WillReturnRows(sqlmock.NewRows([]string{"run_no", "group_id", "from_rate", "to_rate"}).
				AddRow(int64(1), int64(101), "2.0000", "1.0000"))
		mock.ExpectQuery(`FROM "public"\."usage_logs" ul.*FOR UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))
		mock.ExpectQuery(`FROM "public"\."group_rate_history".*FOR UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(51)))
		mock.ExpectQuery(`FROM "public"\."users" u.*FOR UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(10)))
		mock.ExpectQuery(`FROM "public"\."api_keys" k.*FOR UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id"}))

		mock.ExpectQuery(`FROM expected e\s+LEFT JOIN "public"\."usage_logs" ul`).
			WillReturnRows(sqlmock.NewRows([]string{"drift"}).AddRow(int64(0)))
		mock.ExpectQuery(`FROM expected e\s+LEFT JOIN "public"\."group_rate_history" h`).
			WillReturnRows(sqlmock.NewRows([]string{"drift"}).AddRow(int64(1)))
		mock.ExpectRollback()

		_, err = RunRepriceRefund(context.Background(), db, nil, RepriceRefundOptions{
			RunID: runID,
			Mode:  ModeRollback,
		})
		require.ErrorIs(t, err, ErrRollbackDrift)
		require.Contains(t, err.Error(), "group_rate_history")
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestRunRepriceRefund_SyncRedisOnlyResumesSafely(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	require.NoError(t, mr.Set(RedisBalanceKey(10), "50.00000000"))
	mr.SetTTL(RedisBalanceKey(10), 120*time.Second)

	runID := "resume_01"
	mock.ExpectBegin()
	expectRepriceTimeouts(mock)
	mock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).
		WithArgs(`"public"."ops_refund_` + runID + `_meta"`).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(`FROM "public"\."ops_refund_` + runID + `_meta"`).
		WithArgs(runID).
		WillReturnRows(sqlmock.NewRows([]string{"run_no", "group_id", "status"}).
			AddRow(int64(1), int64(101), "applied"))
	mock.ExpectQuery(`SELECT user_id, ROUND\(SUM\(refund_amount\)`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "refund"}).AddRow(int64(10), "3.00000000"))
	mock.ExpectQuery(`SELECT api_key_id, MAX\(key_hash\), ROUND\(SUM\(applied_quota_delta\)`).
		WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "key_hash", "delta"}).
			AddRow(int64(501), strings.Repeat("a", 64), "3.00000000"))
	mock.ExpectRollback()

	mock.ExpectExec(`UPDATE "public"\."ops_refund_` + runID + `_meta" SET redis_apply_synced_at = NOW\(\)`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	report, err := RunRepriceRefund(context.Background(), db, NewRedisCacheSyncer(rdb), RepriceRefundOptions{
		RunID: runID,
		Mode:  ModeSyncRedisOnly,
	})
	require.NoError(t, err)
	require.True(t, report.Committed)
	require.Equal(t, []int64{1}, report.SyncedRunNos)
	require.Equal(t, 1, report.Redis.BalanceKeysAdjusted)

	gotBal, err := mr.Get(RedisBalanceKey(10))
	require.NoError(t, err)
	require.Equal(t, "53.00000000", gotBal)
	require.NoError(t, mock.ExpectationsWereMet())
}
