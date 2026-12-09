package opsreconcile

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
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
	require.Equal(t, int64(2), plan.Backups[0].Row.ID)
	require.Equal(t, RateHistoryActionUpdated, plan.Backups[1].Action)
	require.Equal(t, int64(3), plan.Backups[1].Row.ID)
}

func TestPlanRateHistoryCollapse_PrevEqualToDeletesBoth(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	rows := []RateHistoryRow{
		// Unrelated old spike outside [since, until] must NOT be touched.
		{ID: 1, GroupID: 101, OldRate: decimal.RequireFromString("1.0"), NewRate: decimal.RequireFromString("2.0"), ChangedAt: t0.Add(-72 * time.Hour)},
		{ID: 2, GroupID: 101, OldRate: decimal.RequireFromString("2.0"), NewRate: decimal.RequireFromString("1.0"), ChangedAt: t0.Add(-71 * time.Hour)},
		// Target accidental spike inside window: 1.0 -> 2.0 -> 1.0 (prev == to).
		{ID: 10, GroupID: 101, OldRate: decimal.RequireFromString("1.0"), NewRate: decimal.RequireFromString("2.0"), ChangedAt: t0},
		{ID: 11, GroupID: 101, OldRate: decimal.RequireFromString("2.0"), NewRate: decimal.RequireFromString("1.0"), ChangedAt: t0.Add(time.Hour)},
	}

	plan := PlanRateHistoryCollapse(
		rows,
		decimal.RequireFromString("2.0"),
		decimal.RequireFromString("1.0"),
		t0,
		t0.Add(time.Hour),
	)
	require.Equal(t, 1, plan.MatchedHops)
	require.Equal(t, 0, plan.Collapsed)
	require.Equal(t, 1, plan.DeletedPairs)
	require.Equal(t, []int64{10, 11}, plan.DeleteIDs)
	require.Empty(t, plan.Updates)
	require.Len(t, plan.Backups, 2)
	require.Equal(t, RateHistoryActionDeleted, plan.Backups[0].Action)
	require.Equal(t, RateHistoryActionDeleted, plan.Backups[1].Action)
}

func expectRepriceTimeouts(mock sqlmock.Sqlmock) {
	mock.ExpectQuery(`SELECT set_config\('lock_timeout'`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("5000ms"))
	mock.ExpectQuery(`SELECT set_config\('statement_timeout'`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("60000ms"))
}

func expectRepriceBackupTables(mock sqlmock.Sqlmock, runID string) {
	for _, suffix := range []string{"meta", "usage", "users", "keys", "rate_history"} {
		mock.ExpectExec(`CREATE TABLE IF NOT EXISTS ops_refund_` + runID + `_` + suffix).
			WillReturnResult(sqlmock.NewResult(0, 0))
	}
}

func expectRepriceCoreMutations(mock sqlmock.Sqlmock, runID string) {
	// Insert meta -> run_no = 1
	mock.ExpectQuery(`INSERT INTO ops_refund_` + runID + `_meta`).
		WillReturnRows(sqlmock.NewRows([]string{"run_no"}).AddRow(int64(1)))

	// Backup eligible usage_logs
	mock.ExpectExec(`INSERT INTO ops_refund_` + runID + `_usage`).
		WillReturnResult(sqlmock.NewResult(0, 3))

	// Update usage_logs (must ONLY update rate_multiplier and actual_cost)
	mock.ExpectExec(`UPDATE usage_logs ul\s+SET rate_multiplier = b\.new_rate_multiplier,\s+actual_cost = b\.new_actual_cost`).
		WillReturnResult(sqlmock.NewResult(0, 3))

	// Lock affected users ORDER BY u.id FOR UPDATE
	mock.ExpectQuery(`SELECT u\.id\s+FROM users u.*ORDER BY u\.id\s+FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(10)).AddRow(int64(20)))

	// Snapshot affected users
	mock.ExpectExec(`INSERT INTO ops_refund_` + runID + `_users`).
		WillReturnResult(sqlmock.NewResult(0, 2))

	// Credit users.balance with NOT EXISTS redeem_codes.source_ref guard
	mock.ExpectExec(`UPDATE users u.*NOT EXISTS \(\s*SELECT 1 FROM redeem_codes rc\s*WHERE rc\.source_ref = b\.source_ref`).
		WillReturnResult(sqlmock.NewResult(0, 2))

	// Insert redeem_codes + redeem_code_hashes with NOT EXISTS guard
	mock.ExpectExec(`INSERT INTO redeem_codes.*'admin_balance'.*'used'.*NOT EXISTS \(\s*SELECT 1 FROM redeem_codes rc\s*WHERE rc\.source_ref = b\.source_ref.*INSERT INTO redeem_code_hashes`).
		WillReturnResult(sqlmock.NewResult(0, 2))

	// Lock quota>0 api_keys ORDER BY k.id FOR UPDATE
	mock.ExpectQuery(`SELECT k\.id\s+FROM api_keys k\s+WHERE k\.quota > 0.*ORDER BY k\.id\s+FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(501)))

	// Snapshot quota>0 api_keys
	mock.ExpectExec(`INSERT INTO ops_refund_` + runID + `_keys`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	// Decrement api_keys.quota_used = GREATEST(..., 0)
	mock.ExpectExec(`UPDATE api_keys k\s+SET quota_used = GREATEST`).
		WillReturnResult(sqlmock.NewResult(0, 1))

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
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint\s+FROM ops_refund_` + runID + `_users b`).
		WillReturnRows(sqlmock.NewRows([]string{"missing"}).AddRow(missingRedeem))
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint\s+FROM usage_logs ul`).
		WillReturnRows(sqlmock.NewRows([]string{"remaining"}).AddRow(remRows))
	mock.ExpectQuery(`SELECT COALESCE\(MAX\(ABS\(k\.quota_used`).
		WillReturnRows(sqlmock.NewRows([]string{"qdrift"}).AddRow(quotaDrift))
}

func TestRunRepriceRefund_DryRunRollbacksWithFullReport(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	runID := "dry_01"

	mock.ExpectBegin()
	expectRepriceTimeouts(mock)
	mock.ExpectQuery(`FROM usage_logs ul`).
		WillReturnRows(sqlmock.NewRows([]string{"total", "eligible", "sub", "team", "subsite", "nonpos"}).
			AddRow(int64(6), int64(3), int64(1), int64(1), int64(1), int64(0)))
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
	require.Equal(t, int64(6), report.Preflight.TotalMatchedRows)
	require.Equal(t, int64(3), report.Preflight.EligibleRows)
	require.Equal(t, int64(1), report.Preflight.ExcludedSubscriptionRows)
	require.Equal(t, int64(1), report.Preflight.ExcludedTeamRows)
	require.Equal(t, int64(1), report.Preflight.ExcludedSubsiteCommissionHit)
	require.Equal(t, "3.75000000", report.TotalRefundUSD.StringFixed(8))
	require.NotNil(t, report.Reconciliation)
	require.True(t, report.Reconciliation.Passed())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRunRepriceRefund_ApplyCommitsWithRateHistoryCleanup(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	runID := "apply_01"

	mock.ExpectBegin()
	expectRepriceTimeouts(mock)
	mock.ExpectQuery(`FROM usage_logs ul`).
		WillReturnRows(sqlmock.NewRows([]string{"total", "eligible", "sub", "team", "subsite", "nonpos"}).
			AddRow(int64(3), int64(3), int64(0), int64(0), int64(0), int64(0)))

	// Load rate history rows: 1.0 -> 2.0 -> 1.5 (prev != to -> collapse)
	mock.ExpectQuery(`FROM group_rate_history\s+WHERE group_id = \$1\s+ORDER BY changed_at ASC, id ASC\s+FOR UPDATE`).
		WithArgs(int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "group_id", "old_rate", "new_rate", "changed_at"}).
			AddRow(int64(50), int64(101), "1.0000", "2.0000", t0).
			AddRow(int64(51), int64(101), "2.0000", "1.5000", t1))

	expectRepriceBackupTables(mock, runID)
	expectRepriceCoreMutations(mock, runID)

	// Rate history backup + update + delete
	mock.ExpectExec(`INSERT INTO ops_refund_` + runID + `_rate_history`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO ops_refund_` + runID + `_rate_history`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE group_rate_history SET old_rate = \$2::numeric WHERE id = \$1`).
		WithArgs(int64(51), "1.0000").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`DELETE FROM group_rate_history WHERE id = ANY\(\$1\)`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	expectRepriceReconcile(mock, runID, "0", 0, 0, "0")
	mock.ExpectCommit()

	report, err := RunRepriceRefund(context.Background(), db, nil, RepriceRefundOptions{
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
	require.Equal(t, 1, report.RateHistory.Collapsed)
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
			mock.ExpectQuery(`FROM usage_logs ul`).
				WillReturnRows(sqlmock.NewRows([]string{"total", "eligible", "sub", "team", "subsite", "nonpos"}).
					AddRow(int64(3), int64(3), int64(0), int64(0), int64(0), int64(0)))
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

func TestRunRepriceRefund_IdempotentNoOpWhenZeroEligibleRows(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)

	mock.ExpectBegin()
	expectRepriceTimeouts(mock)
	mock.ExpectQuery(`FROM usage_logs ul`).
		WillReturnRows(sqlmock.NewRows([]string{"total", "eligible", "sub", "team", "subsite", "nonpos"}).
			AddRow(int64(0), int64(0), int64(0), int64(0), int64(0), int64(0)))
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
	require.False(t, report.Committed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRunRepriceRefund_RollbackRestoresState(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	runID := "rb_01"
	mock.ExpectBegin()
	expectRepriceTimeouts(mock)

	mock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).
		WithArgs("ops_refund_" + runID + "_meta").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))

	mock.ExpectQuery(`SELECT run_no, group_id, from_rate::text, to_rate::text\s+FROM ops_refund_` + runID + `_meta`).
		WithArgs(runID).
		WillReturnRows(sqlmock.NewRows([]string{"run_no", "group_id", "from_rate", "to_rate"}).
			AddRow(int64(1), int64(101), "2.0000", "1.0000"))

	mock.ExpectQuery(`SELECT u\.id\s+FROM users u.*ORDER BY u\.id\s+FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(10)))
	mock.ExpectQuery(`SELECT k\.id\s+FROM api_keys k.*ORDER BY k\.id\s+FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(501)))

	mock.ExpectQuery(`SELECT user_id, ROUND\(SUM\(refund_amount\)`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "refund"}).AddRow(int64(10), "1.50000000"))
	mock.ExpectQuery(`SELECT api_key_id, MAX\(key_hash\), ROUND\(SUM\(applied_quota_delta\)`).
		WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "key_hash", "delta"}).
			AddRow(int64(501), strings.Repeat("a", 64), "1.50000000"))

	mock.ExpectExec(`UPDATE usage_logs ul\s+SET rate_multiplier = orig\.old_rate_multiplier`).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectExec(`UPDATE users u\s+SET balance = ROUND\(\(u\.balance - agg\.total_refund\)`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`DELETE FROM redeem_codes rc`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE api_keys k\s+SET quota_used = ROUND\(\(k\.quota_used \+ agg\.total_delta\)`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO group_rate_history.*ON CONFLICT \(id\) DO UPDATE`).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`UPDATE ops_refund_` + runID + `_meta\s+SET status = 'rolled_back'`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	report, err := RunRepriceRefund(context.Background(), db, nil, RepriceRefundOptions{
		RunID:   runID,
		GroupID: 101,
		Mode:    ModeRollback,
	})
	require.NoError(t, err)
	require.True(t, report.Committed)
	require.Equal(t, []int64{1}, report.RolledBackRunNos)
	require.Equal(t, int64(3), report.UsageRowsUpdated)
	require.Equal(t, int64(1), report.RedeemCodesDeleted)
	require.Equal(t, int64(2), report.RateHistoryRestored)
	require.Equal(t, "1.50000000", report.TotalRefundUSD.StringFixed(8))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRunRepriceRefund_RollbackRejectsAlreadyRolledBack(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	runID := "rb_done"
	mock.ExpectBegin()
	expectRepriceTimeouts(mock)
	mock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).
		WithArgs("ops_refund_" + runID + "_meta").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(`FROM ops_refund_` + runID + `_meta`).
		WithArgs(runID).
		WillReturnRows(sqlmock.NewRows([]string{"run_no", "group_id", "from_rate", "to_rate"}))
	mock.ExpectRollback()

	_, err = RunRepriceRefund(context.Background(), db, nil, RepriceRefundOptions{
		RunID: runID,
		Mode:  ModeRollback,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "no applied runs")
	require.NoError(t, mock.ExpectationsWereMet())
}
