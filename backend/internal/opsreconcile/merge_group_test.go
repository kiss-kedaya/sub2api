package opsreconcile

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestPlanAndSimulateRouteDeduplication_AllThreeCasesAndOtherRoutes(t *testing.T) {
	t.Parallel()

	const (
		srcGroup  int64 = 101
		tgtGroup  int64 = 102
		otherGrpA int64 = 201
		otherGrpB int64 = 202
	)
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	input := []APIKeyGroupRoute{
		// Key 1 (Case 1: non-overlapping — target absent): src@pos2 alongside otherA@pos1, otherB@pos3
		{APIKeyID: 1, GroupID: otherGrpA, Position: 1, CreatedAt: now},
		{APIKeyID: 1, GroupID: srcGroup, Position: 2, CreatedAt: now},
		{APIKeyID: 1, GroupID: otherGrpB, Position: 3, CreatedAt: now},

		// Key 2 (Case 2: overlap with pos(target) < pos(source)): tgt@pos1, otherA@pos2, src@pos3
		{APIKeyID: 2, GroupID: tgtGroup, Position: 1, CreatedAt: now},
		{APIKeyID: 2, GroupID: otherGrpA, Position: 2, CreatedAt: now},
		{APIKeyID: 2, GroupID: srcGroup, Position: 3, CreatedAt: now},

		// Key 3 (Case 3: overlap with pos(source) < pos(target)): otherA@pos1, src@pos2, otherB@pos3, tgt@pos4
		{APIKeyID: 3, GroupID: otherGrpA, Position: 1, CreatedAt: now},
		{APIKeyID: 3, GroupID: srcGroup, Position: 2, CreatedAt: now},
		{APIKeyID: 3, GroupID: otherGrpB, Position: 3, CreatedAt: now},
		{APIKeyID: 3, GroupID: tgtGroup, Position: 4, CreatedAt: now},

		// Key 4 (Soft-deleted key with stale source route): src@pos1, otherA@pos2
		{APIKeyID: 4, GroupID: srcGroup, Position: 1, CreatedAt: now, KeyDeleted: true},
		{APIKeyID: 4, GroupID: otherGrpA, Position: 2, CreatedAt: now, KeyDeleted: true},

		// Key 5 (Unrelated key with no source route): otherA@pos1, tgt@pos2
		{APIKeyID: 5, GroupID: otherGrpA, Position: 1, CreatedAt: now},
		{APIKeyID: 5, GroupID: tgtGroup, Position: 2, CreatedAt: now},
	}

	plan := PlanRouteDeduplication(input, srcGroup, tgtGroup)
	require.Len(t, plan.NonOverlappingUpdates, 1)
	require.Equal(t, int64(1), plan.NonOverlappingUpdates[0].APIKeyID)
	require.Equal(t, 2, plan.NonOverlappingUpdates[0].Position)

	require.Len(t, plan.OverlapDeleteSource, 1)
	require.Equal(t, int64(2), plan.OverlapDeleteSource[0].APIKeyID)
	require.Equal(t, 3, plan.OverlapDeleteSource[0].Position)

	require.Len(t, plan.OverlapDeleteTarget, 1)
	require.Equal(t, int64(3), plan.OverlapDeleteTarget[0].APIKeyID)
	require.Equal(t, 4, plan.OverlapDeleteTarget[0].Position)
	require.Len(t, plan.OverlapUpdateSource, 1)
	require.Equal(t, int64(3), plan.OverlapUpdateSource[0].APIKeyID)
	require.Equal(t, 2, plan.OverlapUpdateSource[0].Position)

	require.Len(t, plan.StaleDeletedKeyRoutes, 1)
	require.Equal(t, int64(4), plan.StaleDeletedKeyRoutes[0].APIKeyID)

	// Untouched other routes: Key1(A,B) + Key2(A) + Key3(A,B) + Key4(A) + Key5(A) = 7
	require.Len(t, plan.UntouchedOtherRoutes, 7)

	got := SimulateRouteDeduplication(input, srcGroup, tgtGroup)
	type simpleRoute struct {
		keyID int64
		grpID int64
		pos   int
	}
	actual := make([]simpleRoute, 0, len(got))
	for _, r := range got {
		actual = append(actual, simpleRoute{r.APIKeyID, r.GroupID, r.Position})
	}
	expected := []simpleRoute{
		// Key 1: src@pos2 updated in-place to tgt@pos2; others untouched
		{1, otherGrpA, 1},
		{1, tgtGroup, 2},
		{1, otherGrpB, 3},
		// Key 2: src@pos3 deleted; tgt@pos1 kept at earlier position; otherA@pos2 untouched
		{2, tgtGroup, 1},
		{2, otherGrpA, 2},
		// Key 3: later tgt@pos4 deleted, src@pos2 updated to tgt@pos2; otherA@pos1 & otherB@pos3 untouched
		{3, otherGrpA, 1},
		{3, tgtGroup, 2},
		{3, otherGrpB, 3},
		// Key 4: stale src@pos1 deleted; otherA@pos2 untouched
		{4, otherGrpA, 2},
		// Key 5: completely untouched
		{5, otherGrpA, 1},
		{5, tgtGroup, 2},
	}
	require.Equal(t, expected, actual)
}

func expectMergeTimeouts(mock sqlmock.Sqlmock) {
	mock.ExpectQuery(`SELECT set_config\('lock_timeout'`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("5000ms"))
	mock.ExpectQuery(`SELECT set_config\('statement_timeout'`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("60000ms"))
}

func expectMergeBackupTables(mock sqlmock.Sqlmock, runID string) {
	for _, suffix := range []string{"meta", "api_keys", "routes", "allowed", "account_groups", "group"} {
		mock.ExpectExec(`CREATE TABLE IF NOT EXISTS ops_merge_` + runID + `_` + suffix).
			WillReturnResult(sqlmock.NewResult(0, 0))
	}
}

func expectMergeCoreApply(mock sqlmock.Sqlmock, runID string, srcID, tgtID int64, srcPlat, tgtPlat string) {
	// Check prior meta -> none
	mock.ExpectQuery(`SELECT source_group_id, target_group_id, status FROM ops_merge_` + runID + `_meta`).
		WithArgs(runID).
		WillReturnError(sql.ErrNoRows)

	// Lock both groups ORDER BY id FOR UPDATE
	mock.ExpectQuery(`SELECT id, name, platform, status, deleted_at\s+FROM groups\s+WHERE id IN \(\$1, \$2\)\s+ORDER BY id\s+FOR UPDATE`).
		WithArgs(srcID, tgtID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "status", "deleted_at"}).
			AddRow(srcID, "group-source", srcPlat, "active", nil).
			AddRow(tgtID, "group-target", tgtPlat, "active", nil))

	// Insert meta
	mock.ExpectExec(`INSERT INTO ops_merge_` + runID + `_meta`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	// Lock affected api_keys ORDER BY id FOR UPDATE
	mock.ExpectQuery(`SELECT id\s+FROM api_keys.*ORDER BY id\s+FOR UPDATE`).
		WithArgs(srcID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)).AddRow(int64(2)))

	// Baseline active accounts count
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint FROM accounts WHERE deleted_at IS NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(25)))

	// Baseline other-group routes signature
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint,\s+COALESCE\(SUM\(r\.position::bigint\), 0\)::bigint,\s+COALESCE\(SUM\(r\.group_id\), 0\)::bigint\s+FROM api_key_group_routes r`).
		WithArgs(srcID, tgtID).
		WillReturnRows(sqlmock.NewRows([]string{"cnt", "pos_sum", "grp_sum"}).AddRow(int64(4), int64(9), int64(805)))

	// Backup & migrate active api_keys
	mock.ExpectExec(`INSERT INTO ops_merge_` + runID + `_api_keys`).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`UPDATE api_keys k\s+SET group_id = \$2`).
		WillReturnResult(sqlmock.NewResult(0, 2))

	// Backup routes (source rows + later target rows)
	mock.ExpectExec(`INSERT INTO ops_merge_` + runID + `_routes`).
		WillReturnResult(sqlmock.NewResult(0, 4))
	mock.ExpectExec(`INSERT INTO ops_merge_` + runID + `_routes`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	// 4 route mutation steps in collision-free order
	mock.ExpectExec(`DELETE FROM api_key_group_routes r`).
		WithArgs(routeActionDeleteStaleDeleted).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`DELETE FROM api_key_group_routes r`).
		WithArgs(routeActionDeleteSourceOverlap).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`DELETE FROM api_key_group_routes r`).
		WithArgs(routeActionDeleteTargetLater).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE api_key_group_routes r\s+SET group_id = \$1`).
		WithArgs(tgtID, routeActionUpdateToTarget).
		WillReturnResult(sqlmock.NewResult(0, 2))

	// Backup & migrate user_allowed_groups
	mock.ExpectExec(`INSERT INTO ops_merge_` + runID + `_allowed`).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectExec(`INSERT INTO user_allowed_groups \(user_id, group_id\)`).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`DELETE FROM user_allowed_groups WHERE group_id = \$1`).
		WithArgs(srcID).
		WillReturnResult(sqlmock.NewResult(0, 3))

	// Enqueue route-only active keys into auth_cache_invalidation_outbox
	mock.ExpectExec(`INSERT INTO auth_cache_invalidation_outbox \(cache_key\)`).
		WillReturnResult(sqlmock.NewResult(0, 2))
}

func expectMergePreDeleteInvariants(
	mock sqlmock.Sqlmock,
	runID string,
	remKeys, remRoutes, dupTgt, missingTgt int64,
	otherCnt, otherPos, otherGrp int64,
	remAllowed int64,
) {
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint FROM api_keys WHERE group_id = \$1 AND deleted_at IS NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"c"}).AddRow(remKeys))
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint FROM api_key_group_routes WHERE group_id = \$1`).
		WillReturnRows(sqlmock.NewRows([]string{"c"}).AddRow(remRoutes))
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint FROM \(\s*SELECT api_key_id\s+FROM api_key_group_routes`).
		WillReturnRows(sqlmock.NewRows([]string{"c"}).AddRow(dupTgt))
	mock.ExpectQuery(`SELECT COUNT\(DISTINCT b\.api_key_id\)::bigint\s+FROM ops_merge_` + runID + `_routes b`).
		WillReturnRows(sqlmock.NewRows([]string{"c"}).AddRow(missingTgt))
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint,\s+COALESCE\(SUM\(r\.position::bigint\), 0\)::bigint,\s+COALESCE\(SUM\(r\.group_id\), 0\)::bigint\s+FROM api_key_group_routes r\s+WHERE r\.api_key_id IN \(SELECT DISTINCT api_key_id FROM ops_merge_` + runID + `_routes\)`).
		WillReturnRows(sqlmock.NewRows([]string{"cnt", "pos_sum", "grp_sum"}).AddRow(otherCnt, otherPos, otherGrp))
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint FROM user_allowed_groups WHERE group_id = \$1`).
		WillReturnRows(sqlmock.NewRows([]string{"c"}).AddRow(remAllowed))
}

func TestRunMergeGroup_DryRunRollbacks(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	runID := "mg_dry_01"
	mock.ExpectBegin()
	expectMergeTimeouts(mock)
	expectMergeBackupTables(mock, runID)
	expectMergeCoreApply(mock, runID, 101, 102, "anthropic", "anthropic")
	expectMergePreDeleteInvariants(mock, runID, 0, 0, 0, 0, 4, 9, 805, 0)
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint FROM accounts WHERE deleted_at IS NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(25)))
	mock.ExpectRollback()

	report, err := RunMergeGroup(context.Background(), db, nil, MergeGroupOptions{
		RunID:         runID,
		SourceGroupID: 101,
		TargetGroupID: 102,
		Mode:          ModeDryRun,
	})
	require.NoError(t, err)
	require.False(t, report.Committed)
	require.Equal(t, int64(2), report.APIKeysMigrated)
	require.Equal(t, int64(2), report.RouteStats.SourceUpdatedToTarget)
	require.Equal(t, int64(1), report.RouteStats.OverlapSourceDeleted)
	require.Equal(t, int64(1), report.RouteStats.OverlapTargetLaterDeleted)
	require.Equal(t, int64(1), report.RouteStats.StaleDeletedKeyRoutesDeleted)
	require.Equal(t, int64(2), report.OutboxEnqueued)
	require.True(t, report.Reconciliation.AllPassed())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRunMergeGroup_ApplyWithDeleteSourceNeverTouchesAccounts(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	runID := "mg_del_01"
	mock.ExpectBegin()
	expectMergeTimeouts(mock)
	expectMergeBackupTables(mock, runID)
	expectMergeCoreApply(mock, runID, 101, 102, "openai", "openai")
	expectMergePreDeleteInvariants(mock, runID, 0, 0, 0, 0, 4, 9, 805, 0)

	// Delete-source steps (ONLY after pre-delete invariants pass; accounts table is NEVER mutated)
	mock.ExpectExec(`INSERT INTO ops_merge_` + runID + `_account_groups`).
		WithArgs(int64(101)).
		WillReturnResult(sqlmock.NewResult(0, 4))
	mock.ExpectQuery(`SELECT id FROM composite_model_routes WHERE group_id = \$1 AND deleted_at IS NULL ORDER BY id`).
		WithArgs(int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(801)).AddRow(int64(802)))
	mock.ExpectExec(`INSERT INTO ops_merge_` + runID + `_group`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`DELETE FROM account_groups WHERE group_id = \$1`).
		WithArgs(int64(101)).
		WillReturnResult(sqlmock.NewResult(0, 4))
	mock.ExpectExec(`UPDATE composite_model_routes SET deleted_at = NOW\(\)`).
		WithArgs(int64(101)).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`UPDATE groups SET deleted_at = NOW\(\)`).
		WithArgs(int64(101)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO scheduler_outbox`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	// Post-delete active accounts count assertion
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint FROM accounts WHERE deleted_at IS NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(25)))
	mock.ExpectCommit()

	report, err := RunMergeGroup(context.Background(), db, nil, MergeGroupOptions{
		RunID:         runID,
		SourceGroupID: 101,
		TargetGroupID: 102,
		Mode:          ModeApply,
		DeleteSource:  true,
	})
	require.NoError(t, err)
	require.True(t, report.Committed)
	require.True(t, report.SourceGroupSoftDeleted)
	require.Equal(t, int64(4), report.AccountGroupsDetached)
	require.Equal(t, int64(2), report.CompositeRoutesTouched)
	require.Equal(t, int64(0), report.Reconciliation.ActiveAccountsDrift)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRunMergeGroup_CrossPlatformGuardAndOverride(t *testing.T) {
	t.Parallel()

	// Without --allow-cross-platform -> rejected before any mutation.
	t.Run("rejected_by_default", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		runID := "mg_xplat_no"
		mock.ExpectBegin()
		expectMergeTimeouts(mock)
		expectMergeBackupTables(mock, runID)
		mock.ExpectQuery(`FROM ops_merge_` + runID + `_meta`).
			WithArgs(runID).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`FROM groups\s+WHERE id IN \(\$1, \$2\)\s+ORDER BY id\s+FOR UPDATE`).
			WithArgs(int64(101), int64(102)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "status", "deleted_at"}).
				AddRow(int64(101), "src", "anthropic", "active", nil).
				AddRow(int64(102), "tgt", "openai", "active", nil))
		mock.ExpectRollback()

		_, err = RunMergeGroup(context.Background(), db, nil, MergeGroupOptions{
			RunID:         runID,
			SourceGroupID: 101,
			TargetGroupID: 102,
			Mode:          ModeApply,
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "platform mismatch")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	// With --allow-cross-platform -> allowed.
	t.Run("allowed_with_flag", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		runID := "mg_xplat_ok"
		mock.ExpectBegin()
		expectMergeTimeouts(mock)
		expectMergeBackupTables(mock, runID)
		expectMergeCoreApply(mock, runID, 101, 102, "anthropic", "openai")
		expectMergePreDeleteInvariants(mock, runID, 0, 0, 0, 0, 4, 9, 805, 0)
		mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint FROM accounts WHERE deleted_at IS NULL`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(25)))
		mock.ExpectRollback()

		report, err := RunMergeGroup(context.Background(), db, nil, MergeGroupOptions{
			RunID:              runID,
			SourceGroupID:      101,
			TargetGroupID:      102,
			Mode:               ModeDryRun,
			AllowCrossPlatform: true,
		})
		require.NoError(t, err)
		require.Equal(t, "anthropic", report.SourcePlatform)
		require.Equal(t, "openai", report.TargetPlatform)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestRunMergeGroup_InvariantFailureAbortsBeforeDeleteSource(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		remKeys    int64
		remRoutes  int64
		dupTgt     int64
		missingTgt int64
		otherPos   int64
		wantSubstr string
	}{
		{name: "rem_active_keys", remKeys: 1, otherPos: 9, wantSubstr: "rem_active_keys_src=1"},
		{name: "rem_routes_src", remRoutes: 1, otherPos: 9, wantSubstr: "rem_routes_src=1"},
		{name: "dup_tgt_routes", dupTgt: 1, otherPos: 9, wantSubstr: "duplicate_tgt_routes=1"},
		{name: "missing_tgt", missingTgt: 1, otherPos: 9, wantSubstr: "route_keys_missing_tgt=1"},
		{name: "other_drift", otherPos: 12, wantSubstr: "other_routes_drift=3"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()

			runID := "mg_fail_" + tc.name
			mock.ExpectBegin()
			expectMergeTimeouts(mock)
			expectMergeBackupTables(mock, runID)
			expectMergeCoreApply(mock, runID, 101, 102, "anthropic", "anthropic")
			expectMergePreDeleteInvariants(mock, runID, tc.remKeys, tc.remRoutes, tc.dupTgt, tc.missingTgt, 4, tc.otherPos, 805, 0)
			// Notice: NO delete-source statements expected and NO commit — strictly rolled back!
			mock.ExpectRollback()

			report, err := RunMergeGroup(context.Background(), db, nil, MergeGroupOptions{
				RunID:         runID,
				SourceGroupID: 101,
				TargetGroupID: 102,
				Mode:          ModeApply,
				DeleteSource:  true,
			})
			require.ErrorIs(t, err, ErrReconciliationFailed)
			require.Contains(t, err.Error(), tc.wantSubstr)
			require.NotNil(t, report)
			require.False(t, report.Committed)
			require.False(t, report.SourceGroupSoftDeleted)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestRunMergeGroup_ActiveAccountsDriftAbortsCommit(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	runID := "mg_acct_drift"
	mock.ExpectBegin()
	expectMergeTimeouts(mock)
	expectMergeBackupTables(mock, runID)
	expectMergeCoreApply(mock, runID, 101, 102, "anthropic", "anthropic")
	expectMergePreDeleteInvariants(mock, runID, 0, 0, 0, 0, 4, 9, 805, 0)
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint FROM accounts WHERE deleted_at IS NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(24))) // changed from 25!
	mock.ExpectRollback()

	report, err := RunMergeGroup(context.Background(), db, nil, MergeGroupOptions{
		RunID:         runID,
		SourceGroupID: 101,
		TargetGroupID: 102,
		Mode:          ModeApply,
	})
	require.ErrorIs(t, err, ErrReconciliationFailed)
	require.Contains(t, err.Error(), "active_accounts_drift=1")
	require.False(t, report.Committed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRunMergeGroup_IdempotentReRun(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	runID := "mg_idem_01"
	mock.ExpectBegin()
	expectMergeTimeouts(mock)
	expectMergeBackupTables(mock, runID)
	mock.ExpectQuery(`FROM ops_merge_` + runID + `_meta`).
		WithArgs(runID).
		WillReturnRows(sqlmock.NewRows([]string{"source_group_id", "target_group_id", "status"}).
			AddRow(int64(101), int64(102), "applied"))
	mock.ExpectRollback()

	report, err := RunMergeGroup(context.Background(), db, nil, MergeGroupOptions{
		RunID:         runID,
		SourceGroupID: 101,
		TargetGroupID: 102,
		Mode:          ModeApply,
		DeleteSource:  true,
	})
	require.NoError(t, err)
	require.True(t, report.AlreadyApplied)
	require.False(t, report.Committed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRunMergeGroup_RollbackRestoresEverything(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	runID := "mg_rb_01"
	mock.ExpectBegin()
	expectMergeTimeouts(mock)
	mock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).
		WithArgs("ops_merge_" + runID + "_meta").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(`FROM ops_merge_` + runID + `_meta`).
		WithArgs(runID).
		WillReturnRows(sqlmock.NewRows([]string{"src", "tgt", "sp", "tp", "del", "status"}).
			AddRow(int64(101), int64(102), "anthropic", "anthropic", true, "applied"))
	mock.ExpectQuery(`SELECT id FROM groups WHERE id IN \(\$1, \$2\) ORDER BY id FOR UPDATE`).
		WithArgs(int64(101), int64(102)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(101)).AddRow(int64(102)))

	// Restore source group, composite routes, account_groups, scheduler outbox
	mock.ExpectQuery(`SELECT old_deleted_at, composite_route_ids FROM ops_merge_` + runID + `_group`).
		WithArgs(int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"old_deleted_at", "composite_route_ids"}).
			AddRow(nil, pq.Int64Array{801, 802}))
	mock.ExpectExec(`UPDATE groups SET deleted_at = \$2`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE composite_model_routes SET deleted_at = NULL`).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`INSERT INTO account_groups`).
		WillReturnResult(sqlmock.NewResult(0, 4))
	mock.ExpectExec(`INSERT INTO scheduler_outbox`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	// Restore user_allowed_groups
	mock.ExpectExec(`DELETE FROM user_allowed_groups uag`).
		WithArgs(int64(102)).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`INSERT INTO user_allowed_groups`).
		WillReturnResult(sqlmock.NewResult(0, 3))

	// Restore api_key_group_routes
	mock.ExpectExec(`DELETE FROM api_key_group_routes r`).
		WithArgs(int64(102), routeActionUpdateToTarget).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`INSERT INTO api_key_group_routes`).
		WillReturnResult(sqlmock.NewResult(0, 5))

	// Restore api_keys.group_id
	mock.ExpectExec(`UPDATE api_keys k\s+SET group_id = b\.old_group_id`).
		WillReturnResult(sqlmock.NewResult(0, 2))

	// Enqueue route-only outbox
	mock.ExpectExec(`INSERT INTO auth_cache_invalidation_outbox`).
		WillReturnResult(sqlmock.NewResult(0, 2))

	// Mark meta rolled_back
	mock.ExpectExec(`UPDATE ops_merge_` + runID + `_meta SET status = 'rolled_back'`).
		WithArgs(runID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	report, err := RunMergeGroup(context.Background(), db, nil, MergeGroupOptions{
		RunID: runID,
		Mode:  ModeRollback,
	})
	require.NoError(t, err)
	require.True(t, report.Committed)
	require.True(t, report.SourceGroupRestored)
	require.Equal(t, int64(4), report.AccountGroupsRestored)
	require.Equal(t, int64(5), report.RoutesRestored)
	require.Equal(t, int64(2), report.APIKeysMigrated)
	require.NoError(t, mock.ExpectationsWereMet())
}
