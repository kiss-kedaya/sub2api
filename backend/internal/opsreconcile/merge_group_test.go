package opsreconcile

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/alicebob/miniredis/v2"
	"github.com/lib/pq"
	"github.com/redis/go-redis/v9"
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
		{1, otherGrpA, 1},
		{1, tgtGroup, 2},
		{1, otherGrpB, 3},
		{2, tgtGroup, 1},
		{2, otherGrpA, 2},
		{3, otherGrpA, 1},
		{3, tgtGroup, 2},
		{3, otherGrpB, 3},
		{4, otherGrpA, 2},
		{5, otherGrpA, 1},
		{5, tgtGroup, 2},
	}
	require.Equal(t, expected, actual)
}

func expectMergeTimeouts(mock sqlmock.Sqlmock) {
	mock.ExpectExec(`SET LOCAL search_path = "public", pg_catalog`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT set_config\('lock_timeout'`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("5000ms"))
	mock.ExpectQuery(`SELECT set_config\('statement_timeout'`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("60000ms"))
}

func expectMergeBackupTables(mock sqlmock.Sqlmock, runID string) {
	for _, suffix := range []string{"meta", "api_keys", "routes", "allowed", "account_groups", "group"} {
		mock.ExpectExec(`CREATE TABLE IF NOT EXISTS "public"\."ops_merge_` + runID + `_` + suffix + `"`).
			WillReturnResult(sqlmock.NewResult(0, 0))
	}
}

func expectMergeCoreApply(mock sqlmock.Sqlmock, runID string, srcID, tgtID int64, srcPlat, tgtPlat string) {
	mock.ExpectQuery(`SELECT source_group_id, target_group_id, delete_source, status, redis_apply_synced_at\s+FROM "public"\."ops_merge_` + runID + `_meta"`).
		WithArgs(runID).
		WillReturnError(sql.ErrNoRows)

	mock.ExpectQuery(`SELECT id, name, platform, subscription_type, status, deleted_at\s+FROM "public"\."groups"\s+WHERE id IN \(\$1, \$2\)\s+ORDER BY id\s+FOR UPDATE`).
		WithArgs(srcID, tgtID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "subscription_type", "status", "deleted_at"}).
			AddRow(srcID, "group-source", srcPlat, "standard", "active", nil).
			AddRow(tgtID, "group-target", tgtPlat, "standard", "active", nil))

	mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_meta"`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	mock.ExpectQuery(`SELECT id\s+FROM "public"\."api_keys".*ORDER BY id\s+FOR UPDATE`).
		WithArgs(srcID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)).AddRow(int64(2)))

	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint FROM "public"\."accounts" WHERE deleted_at IS NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(25)))

	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint,\s+COALESCE\(SUM\(r\.position::bigint\), 0\)::bigint,\s+COALESCE\(SUM\(r\.group_id\), 0\)::bigint\s+FROM "public"\."api_key_group_routes" r`).
		WithArgs(srcID, tgtID).
		WillReturnRows(sqlmock.NewRows([]string{"cnt", "pos_sum", "grp_sum"}).AddRow(int64(4), int64(9), int64(805)))

	// Preflight check: directly-bound active keys have no malformed non-empty key_hash.
	mock.ExpectQuery(`SELECT k\.id\s+FROM "public"\."api_keys" k\s+WHERE k\.group_id = \$1`).
		WithArgs(srcID).
		WillReturnError(sql.ErrNoRows)

	mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_api_keys"`).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`UPDATE "public"\."api_keys" k\s+SET group_id = \$2`).
		WillReturnResult(sqlmock.NewResult(0, 2))

	mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_routes"`).
		WillReturnResult(sqlmock.NewResult(0, 4))
	mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_routes"`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	// Preflight check: all route-only active keys have a valid 64-hex key_hash or plaintext fallback.
	mock.ExpectQuery(`SELECT k\.id\s+FROM "public"\."ops_merge_` + runID + `_routes" r`).
		WillReturnError(sql.ErrNoRows)

	mock.ExpectExec(`DELETE FROM "public"\."api_key_group_routes" r`).
		WithArgs(routeActionDeleteStaleDeleted).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`DELETE FROM "public"\."api_key_group_routes" r`).
		WithArgs(routeActionDeleteSourceOverlap).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`DELETE FROM "public"\."api_key_group_routes" r`).
		WithArgs(routeActionDeleteTargetLater).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "public"\."api_key_group_routes" r\s+SET group_id = \$1`).
		WithArgs(tgtID, routeActionUpdateToTarget).
		WillReturnResult(sqlmock.NewResult(0, 2))

	mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_allowed"`).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectExec(`WITH inserted AS \(\s*INSERT INTO "public"\."user_allowed_groups" \(user_id, group_id\).*RETURNING user_id, created_at\s*\)\s*UPDATE "public"\."ops_merge_` + runID + `_allowed" b`).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`DELETE FROM "public"\."user_allowed_groups" WHERE group_id = \$1`).
		WithArgs(srcID).
		WillReturnResult(sqlmock.NewResult(0, 3))

	mock.ExpectExec(`INSERT INTO "public"\."auth_cache_invalidation_outbox" \(cache_key\)`).
		WillReturnResult(sqlmock.NewResult(0, 2))
}

func expectMergePreDeleteInvariants(
	mock sqlmock.Sqlmock,
	runID string,
	remKeys, remRoutes, dupTgt, missingTgt int64,
	otherCnt, otherPos, otherGrp int64,
	remAllowed int64,
) {
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint FROM "public"\."api_keys" WHERE group_id = \$1 AND deleted_at IS NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"c"}).AddRow(remKeys))
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint FROM "public"\."api_key_group_routes" WHERE group_id = \$1`).
		WillReturnRows(sqlmock.NewRows([]string{"c"}).AddRow(remRoutes))
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint FROM \(\s*SELECT api_key_id\s+FROM "public"\."api_key_group_routes"`).
		WillReturnRows(sqlmock.NewRows([]string{"c"}).AddRow(dupTgt))
	mock.ExpectQuery(`SELECT COUNT\(DISTINCT b\.api_key_id\)::bigint\s+FROM "public"\."ops_merge_` + runID + `_routes" b`).
		WillReturnRows(sqlmock.NewRows([]string{"c"}).AddRow(missingTgt))
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint,\s+COALESCE\(SUM\(r\.position::bigint\), 0\)::bigint,\s+COALESCE\(SUM\(r\.group_id\), 0\)::bigint\s+FROM "public"\."api_key_group_routes" r\s+WHERE r\.api_key_id IN \(SELECT DISTINCT api_key_id FROM "public"\."ops_merge_` + runID + `_routes"\)`).
		WillReturnRows(sqlmock.NewRows([]string{"cnt", "pos_sum", "grp_sum"}).AddRow(otherCnt, otherPos, otherGrp))
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint FROM "public"\."user_allowed_groups" WHERE group_id = \$1`).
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
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint FROM "public"\."accounts" WHERE deleted_at IS NULL`).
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

func TestRunMergeGroup_MalformedKeyHashFailsPreflightWithKeyID(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	runID := "mg_bad_hash"
	mock.ExpectBegin()
	expectMergeTimeouts(mock)
	expectMergeBackupTables(mock, runID)
	mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_meta"`).WithArgs(runID).WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`FROM "public"\."groups"`).WithArgs(int64(101), int64(102)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "subscription_type", "status", "deleted_at"}).
			AddRow(int64(101), "src", "anthropic", "standard", "active", nil).
			AddRow(int64(102), "tgt", "anthropic", "standard", "active", nil))
	mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_meta"`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`FROM "public"\."api_keys".*FOR UPDATE`).WithArgs(int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(777)))
	mock.ExpectQuery(`FROM "public"\."accounts"`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(10)))
	mock.ExpectQuery(`FROM "public"\."api_key_group_routes" r`).WillReturnRows(sqlmock.NewRows([]string{"cnt", "pos", "grp"}).AddRow(int64(0), int64(0), int64(0)))
	mock.ExpectQuery(`SELECT k\.id\s+FROM "public"\."api_keys" k\s+WHERE k\.group_id = \$1`).
		WithArgs(int64(101)).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_api_keys"`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`UPDATE "public"\."api_keys" k`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_routes"`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_routes"`).WillReturnResult(sqlmock.NewResult(0, 0))

	// Offending active route-only key 777 has malformed key_hash and NULL plaintext key!
	mock.ExpectQuery(`SELECT k\.id\s+FROM "public"\."ops_merge_` + runID + `_routes" r`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(777)))
	mock.ExpectRollback()

	_, err = RunMergeGroup(context.Background(), db, nil, MergeGroupOptions{
		RunID:         runID,
		SourceGroupID: 101,
		TargetGroupID: 102,
		Mode:          ModeApply,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "api_key 777")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRunMergeGroup_DirectBoundMalformedKeyHashFailsPreflightWithKeyID(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	runID := "mg_bad_direct"
	mock.ExpectBegin()
	expectMergeTimeouts(mock)
	expectMergeBackupTables(mock, runID)
	mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_meta"`).WithArgs(runID).WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`FROM "public"\."groups"`).WithArgs(int64(101), int64(102)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "subscription_type", "status", "deleted_at"}).
			AddRow(int64(101), "src", "anthropic", "standard", "active", nil).
			AddRow(int64(102), "tgt", "anthropic", "standard", "active", nil))
	mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_meta"`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`FROM "public"\."api_keys".*FOR UPDATE`).WithArgs(int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(888)))
	mock.ExpectQuery(`FROM "public"\."accounts"`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(10)))
	mock.ExpectQuery(`FROM "public"\."api_key_group_routes" r`).WillReturnRows(sqlmock.NewRows([]string{"cnt", "pos", "grp"}).AddRow(int64(0), int64(0), int64(0)))

	// Direct-bound active key 888 has malformed non-empty key_hash (fails trigger outbox CHECK).
	mock.ExpectQuery(`SELECT k\.id\s+FROM "public"\."api_keys" k\s+WHERE k\.group_id = \$1`).
		WithArgs(int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(888)))
	mock.ExpectRollback()

	_, err = RunMergeGroup(context.Background(), db, nil, MergeGroupOptions{
		RunID:         runID,
		SourceGroupID: 101,
		TargetGroupID: 102,
		Mode:          ModeApply,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "api_key 888")
	require.Contains(t, err.Error(), "malformed non-empty key_hash")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRunMergeGroup_TargetStatusGuard(t *testing.T) {
	t.Parallel()

	t.Run("rejects_disabled_target", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		runID := "mg_dis_tgt"
		mock.ExpectBegin()
		expectMergeTimeouts(mock)
		expectMergeBackupTables(mock, runID)
		mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_meta"`).WithArgs(runID).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`FROM "public"\."groups"`).WithArgs(int64(101), int64(102)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "subscription_type", "status", "deleted_at"}).
				AddRow(int64(101), "src", "anthropic", "standard", "active", nil).
				AddRow(int64(102), "tgt", "anthropic", "standard", "disabled", nil))
		mock.ExpectRollback()

		_, err = RunMergeGroup(context.Background(), db, nil, MergeGroupOptions{
			RunID:         runID,
			SourceGroupID: 101,
			TargetGroupID: 102,
			Mode:          ModeApply,
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), `status is "disabled"`)
		require.Contains(t, err.Error(), "expected active")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("allows_disabled_source_into_active_target", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		runID := "mg_dis_src"
		mock.ExpectBegin()
		expectMergeTimeouts(mock)
		expectMergeBackupTables(mock, runID)
		mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_meta"`).WithArgs(runID).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`FROM "public"\."groups"`).WithArgs(int64(101), int64(102)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "subscription_type", "status", "deleted_at"}).
				AddRow(int64(101), "src", "anthropic", "standard", "disabled", nil).
				AddRow(int64(102), "tgt", "anthropic", "standard", "active", nil))
		mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_meta"`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM "public"\."api_keys".*FOR UPDATE`).WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(`FROM "public"\."accounts"`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(10)))
		mock.ExpectQuery(`FROM "public"\."api_key_group_routes" r`).WillReturnRows(sqlmock.NewRows([]string{"cnt", "pos", "grp"}).AddRow(int64(0), int64(0), int64(0)))
		mock.ExpectQuery(`SELECT k\.id\s+FROM "public"\."api_keys" k\s+WHERE k\.group_id = \$1`).WithArgs(int64(101)).WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_api_keys"`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`UPDATE "public"\."api_keys" k`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_routes"`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_routes"`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT k\.id\s+FROM "public"\."ops_merge_` + runID + `_routes" r`).WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(`DELETE FROM "public"\."api_key_group_routes" r`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`DELETE FROM "public"\."api_key_group_routes" r`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`DELETE FROM "public"\."api_key_group_routes" r`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`UPDATE "public"\."api_key_group_routes" r`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_allowed"`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`WITH inserted AS.*INSERT INTO "public"\."user_allowed_groups"`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`DELETE FROM "public"\."user_allowed_groups"`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`INSERT INTO "public"\."auth_cache_invalidation_outbox"`).WillReturnResult(sqlmock.NewResult(0, 0))
		expectMergePreDeleteInvariants(mock, runID, 0, 0, 0, 0, 0, 0, 0, 0)
		mock.ExpectQuery(`FROM "public"\."accounts"`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(10)))
		mock.ExpectRollback()

		report, err := RunMergeGroup(context.Background(), db, nil, MergeGroupOptions{
			RunID:         runID,
			SourceGroupID: 101,
			TargetGroupID: 102,
			Mode:          ModeDryRun,
		})
		require.NoError(t, err)
		require.True(t, report.Reconciliation.AllPassed())
		require.NoError(t, mock.ExpectationsWereMet())
	})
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

	mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_account_groups"`).
		WithArgs(int64(101)).
		WillReturnResult(sqlmock.NewResult(0, 4))
	mock.ExpectQuery(`SELECT id FROM "public"\."composite_model_routes" WHERE group_id = \$1 AND deleted_at IS NULL ORDER BY id`).
		WithArgs(int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(801)).AddRow(int64(802)))
	mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_group"`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`DELETE FROM "public"\."account_groups" WHERE group_id = \$1`).
		WithArgs(int64(101)).
		WillReturnResult(sqlmock.NewResult(0, 4))
	mock.ExpectExec(`UPDATE "public"\."composite_model_routes" SET deleted_at = NOW\(\)`).
		WithArgs(int64(101)).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`UPDATE "public"\."groups" SET deleted_at = NOW\(\)`).
		WithArgs(int64(101)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO "public"\."scheduler_outbox"`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint FROM "public"\."accounts" WHERE deleted_at IS NULL`).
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

func TestRunMergeGroup_DeleteSourceWithZeroCompositeRoutesEncodesEmptyArray(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	runID := "mg_empty_comp"
	mock.ExpectBegin()
	expectMergeTimeouts(mock)
	expectMergeBackupTables(mock, runID)
	expectMergeCoreApply(mock, runID, 101, 102, "openai", "openai")
	expectMergePreDeleteInvariants(mock, runID, 0, 0, 0, 0, 4, 9, 805, 0)

	mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_account_groups"`).
		WithArgs(int64(101)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	// Zero active composite_model_routes: must pass non-nil pq.Array([]int64{}) -> "{}" (NOT SQL NULL).
	mock.ExpectQuery(`SELECT id FROM "public"\."composite_model_routes" WHERE group_id = \$1 AND deleted_at IS NULL ORDER BY id`).
		WithArgs(int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectExec(`INSERT INTO "public"\."ops_merge_`+runID+`_group"`).
		WithArgs(int64(101), "group-source", "openai", "active", sql.NullTime{}, pq.Array([]int64{})).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`DELETE FROM "public"\."account_groups" WHERE group_id = \$1`).
		WithArgs(int64(101)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`UPDATE "public"\."composite_model_routes" SET deleted_at = NOW\(\)`).
		WithArgs(int64(101)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`UPDATE "public"\."groups" SET deleted_at = NOW\(\)`).
		WithArgs(int64(101)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO "public"\."scheduler_outbox"`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint FROM "public"\."accounts" WHERE deleted_at IS NULL`).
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
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRunMergeGroup_SubscriptionTargetPreflightCoverage(t *testing.T) {
	t.Parallel()

	t.Run("rejects_when_owners_lack_target_subscription", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		runID := "mg_sub_miss"
		mock.ExpectBegin()
		expectMergeTimeouts(mock)
		expectMergeBackupTables(mock, runID)
		mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_meta"`).WithArgs(runID).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`FROM "public"\."groups"`).WithArgs(int64(101), int64(102)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "subscription_type", "status", "deleted_at"}).
				AddRow(int64(101), "src", "anthropic", "standard", "active", nil).
				AddRow(int64(102), "tgt", "anthropic", "subscription", "active", nil))
		mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_meta"`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM "public"\."api_keys".*FOR UPDATE`).WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))

		// 2 non-team owners lack active subscription on target group 102 (first missing user_id=42).
		mock.ExpectQuery(`k\.team_id IS NOT NULL.*FROM "public"\."user_subscriptions" us.*FROM "public"\."api_keys" k`).
			WithArgs(int64(101), int64(102)).
			WillReturnRows(sqlmock.NewRows([]string{"team_keys", "sample_team_key_id", "missing", "sample_uid"}).
				AddRow(int64(0), int64(0), int64(2), int64(42)))
		mock.ExpectRollback()

		_, err = RunMergeGroup(context.Background(), db, nil, MergeGroupOptions{
			RunID:         runID,
			SourceGroupID: 101,
			TargetGroupID: 102,
			Mode:          ModeApply,
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "subscription_type='subscription'")
		require.Contains(t, err.Error(), "2 non-team")
		require.Contains(t, err.Error(), "user_id=42")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rejects_when_active_team_keys_present", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		runID := "mg_sub_team"
		mock.ExpectBegin()
		expectMergeTimeouts(mock)
		expectMergeBackupTables(mock, runID)
		mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_meta"`).WithArgs(runID).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`FROM "public"\."groups"`).WithArgs(int64(101), int64(102)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "subscription_type", "status", "deleted_at"}).
				AddRow(int64(101), "src", "anthropic", "standard", "active", nil).
				AddRow(int64(102), "tgt", "anthropic", "subscription", "active", nil))
		mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_meta"`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM "public"\."api_keys".*FOR UPDATE`).WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(505)))

		// 2 active team-scoped migrated keys (first key_id=505) cannot use subscription groups.
		mock.ExpectQuery(`k\.team_id IS NOT NULL.*FROM "public"\."user_subscriptions" us.*FROM "public"\."api_keys" k`).
			WithArgs(int64(101), int64(102)).
			WillReturnRows(sqlmock.NewRows([]string{"team_keys", "sample_team_key_id", "missing", "sample_uid"}).
				AddRow(int64(2), int64(505), int64(0), int64(0)))
		mock.ExpectRollback()

		_, err = RunMergeGroup(context.Background(), db, nil, MergeGroupOptions{
			RunID:         runID,
			SourceGroupID: 101,
			TargetGroupID: 102,
			Mode:          ModeApply,
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "TEAM_SUBSCRIPTION_NOT_SUPPORTED")
		require.Contains(t, err.Error(), "key_id=505")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("passes_when_all_owners_covered", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		runID := "mg_sub_ok"
		mock.ExpectBegin()
		expectMergeTimeouts(mock)
		expectMergeBackupTables(mock, runID)
		mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_meta"`).WithArgs(runID).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`FROM "public"\."groups"`).WithArgs(int64(101), int64(102)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "subscription_type", "status", "deleted_at"}).
				AddRow(int64(101), "src", "anthropic", "subscription", "active", nil).
				AddRow(int64(102), "tgt", "anthropic", "subscription", "active", nil))
		mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_meta"`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM "public"\."api_keys".*FOR UPDATE`).WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))

		// All non-team owners have active subscription and no active team keys exist.
		mock.ExpectQuery(`k\.team_id IS NOT NULL.*FROM "public"\."user_subscriptions" us.*FROM "public"\."api_keys" k`).
			WithArgs(int64(101), int64(102)).
			WillReturnRows(sqlmock.NewRows([]string{"team_keys", "sample_team_key_id", "missing", "sample_uid"}).
				AddRow(int64(0), int64(0), int64(0), int64(0)))

		mock.ExpectQuery(`FROM "public"\."accounts"`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(10)))
		mock.ExpectQuery(`FROM "public"\."api_key_group_routes" r`).WillReturnRows(sqlmock.NewRows([]string{"cnt", "pos", "grp"}).AddRow(int64(0), int64(0), int64(0)))
		mock.ExpectQuery(`SELECT k\.id\s+FROM "public"\."api_keys" k\s+WHERE k\.group_id = \$1`).WithArgs(int64(101)).WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_api_keys"`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE "public"\."api_keys" k`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_routes"`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_routes"`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT k\.id\s+FROM "public"\."ops_merge_` + runID + `_routes" r`).WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(`DELETE FROM "public"\."api_key_group_routes" r`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`DELETE FROM "public"\."api_key_group_routes" r`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`DELETE FROM "public"\."api_key_group_routes" r`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`UPDATE "public"\."api_key_group_routes" r`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`INSERT INTO "public"\."ops_merge_` + runID + `_allowed"`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`WITH inserted AS.*INSERT INTO "public"\."user_allowed_groups"`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`DELETE FROM "public"\."user_allowed_groups"`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`INSERT INTO "public"\."auth_cache_invalidation_outbox"`).WillReturnResult(sqlmock.NewResult(0, 0))
		expectMergePreDeleteInvariants(mock, runID, 0, 0, 0, 0, 0, 0, 0, 0)
		mock.ExpectQuery(`FROM "public"\."accounts"`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(10)))
		mock.ExpectRollback()

		report, err := RunMergeGroup(context.Background(), db, nil, MergeGroupOptions{
			RunID:         runID,
			SourceGroupID: 101,
			TargetGroupID: 102,
			Mode:          ModeDryRun,
		})
		require.NoError(t, err)
		require.True(t, report.Reconciliation.AllPassed())
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestRunMergeGroup_CrossPlatformGuardAndOverride(t *testing.T) {
	t.Parallel()

	t.Run("rejected_by_default", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		runID := "mg_xplat_no"
		mock.ExpectBegin()
		expectMergeTimeouts(mock)
		expectMergeBackupTables(mock, runID)
		mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_meta"`).
			WithArgs(runID).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`FROM "public"\."groups"\s+WHERE id IN \(\$1, \$2\)\s+ORDER BY id\s+FOR UPDATE`).
			WithArgs(int64(101), int64(102)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "subscription_type", "status", "deleted_at"}).
				AddRow(int64(101), "src", "anthropic", "standard", "active", nil).
				AddRow(int64(102), "tgt", "openai", "standard", "active", nil))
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
		mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint FROM "public"\."accounts" WHERE deleted_at IS NULL`).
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
	mock.ExpectQuery(`SELECT COUNT\(\*\)::bigint FROM "public"\."accounts" WHERE deleted_at IS NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(24)))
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

func TestRunMergeGroup_IdempotentReRunAndSyncRedisOnly(t *testing.T) {
	t.Parallel()

	t.Run("already_applied_clean", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		runID := "mg_idem_01"
		mock.ExpectBegin()
		expectMergeTimeouts(mock)
		expectMergeBackupTables(mock, runID)
		mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_meta"`).
			WithArgs(runID).
			WillReturnRows(sqlmock.NewRows([]string{"src", "tgt", "del", "status", "synced"}).
				AddRow(int64(101), int64(102), false, "applied", time.Now().UTC()))
		mock.ExpectRollback()

		report, err := RunMergeGroup(context.Background(), db, nil, MergeGroupOptions{
			RunID:         runID,
			SourceGroupID: 101,
			TargetGroupID: 102,
			Mode:          ModeApply,
		})
		require.NoError(t, err)
		require.True(t, report.AlreadyApplied)
		require.False(t, report.RedisSyncPending)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("applied_replay_mismatched_delete_source_rejected", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		runID := "mg_idem_diff"
		mock.ExpectBegin()
		expectMergeTimeouts(mock)
		expectMergeBackupTables(mock, runID)
		mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_meta"`).
			WithArgs(runID).
			WillReturnRows(sqlmock.NewRows([]string{"src", "tgt", "del", "status", "synced"}).
				AddRow(int64(101), int64(102), false, "applied", time.Now().UTC()))
		mock.ExpectRollback()

		_, err = RunMergeGroup(context.Background(), db, nil, MergeGroupOptions{
			RunID:         runID,
			SourceGroupID: 101,
			TargetGroupID: 102,
			DeleteSource:  true,
			Mode:          ModeApply,
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "delete_source=false")
		require.Contains(t, err.Error(), "new --run-id")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("sync_redis_only_resumes", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mr := miniredis.RunT(t)
		rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { _ = rdb.Close() })
		keyHash := strings.Repeat("e", 64)
		require.NoError(t, mr.Set(RedisAuthCacheKey(keyHash), `{"cached":1}`))

		runID := "mg_resume_01"
		mock.ExpectBegin()
		expectMergeTimeouts(mock)
		mock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).
			WithArgs(`"public"."ops_merge_` + runID + `_meta"`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_meta"`).
			WithArgs(runID).
			WillReturnRows(sqlmock.NewRows([]string{"src", "tgt", "status", "apply_s", "rb_s"}).
				AddRow(int64(101), int64(102), "applied", nil, nil))
		mock.ExpectQuery(`SELECT DISTINCT h FROM`).
			WillReturnRows(sqlmock.NewRows([]string{"h"}).AddRow(keyHash))
		mock.ExpectRollback()
		mock.ExpectExec(`UPDATE "public"\."ops_merge_` + runID + `_meta" SET redis_apply_synced_at = NOW\(\)`).
			WithArgs(runID).
			WillReturnResult(sqlmock.NewResult(0, 1))

		report, err := RunMergeGroup(context.Background(), db, NewRedisCacheSyncer(rdb), MergeGroupOptions{
			RunID: runID,
			Mode:  ModeSyncRedisOnly,
		})
		require.NoError(t, err)
		require.True(t, report.Committed)
		require.Equal(t, 1, report.Redis.AuthCacheEntriesDeleted)
		require.False(t, mr.Exists(RedisAuthCacheKey(keyHash)))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("sync_redis_only_rejects_mismatched_group_ids", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mr := miniredis.RunT(t)
		rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { _ = rdb.Close() })

		runID := "mg_resume_bad_gid"
		mock.ExpectBegin()
		expectMergeTimeouts(mock)
		mock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).
			WithArgs(`"public"."ops_merge_` + runID + `_meta"`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_meta"`).
			WithArgs(runID).
			WillReturnRows(sqlmock.NewRows([]string{"src", "tgt", "status", "apply_s", "rb_s"}).
				AddRow(int64(101), int64(102), "applied", nil, nil))
		mock.ExpectRollback()

		_, err = RunMergeGroup(context.Background(), db, NewRedisCacheSyncer(rdb), MergeGroupOptions{
			RunID:         runID,
			SourceGroupID: 999,
			Mode:          ModeSyncRedisOnly,
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "source_group_id is 101, not 999")
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestRunMergeGroup_RollbackRestoresEverythingAndEnforcesDriftGuards(t *testing.T) {
	t.Parallel()

	t.Run("happy_path", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		runID := "mg_rb_01"
		mock.ExpectBegin()
		expectMergeTimeouts(mock)
		mock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).
			WithArgs(`"public"."ops_merge_` + runID + `_meta"`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_meta"`).
			WithArgs(runID).
			WillReturnRows(sqlmock.NewRows([]string{"src", "tgt", "sp", "tp", "del", "status"}).
				AddRow(int64(101), int64(102), "anthropic", "anthropic", true, "applied"))
		mock.ExpectQuery(`SELECT id, deleted_at FROM "public"\."groups" WHERE id IN \(\$1, \$2\) ORDER BY id FOR UPDATE`).
			WithArgs(int64(101), int64(102)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "deleted_at"}).
				AddRow(int64(101), time.Now().UTC()).
				AddRow(int64(102), nil))
		mock.ExpectQuery(`SELECT id\s+FROM "public"\."api_keys".*ORDER BY id\s+FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)).AddRow(int64(2)))

		// Drift checks pass (0 api_keys drift, 0 route drift, 0 user_allowed_groups drift) + valid hash preflight
		mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_api_keys" b\s+LEFT JOIN "public"\."api_keys" k`).
			WillReturnRows(sqlmock.NewRows([]string{"drift"}).AddRow(int64(0)))
		mock.ExpectQuery(`FROM "public"\."ops_merge_`+runID+`_routes" b\s+WHERE`).
			WithArgs(int64(102), routeActionUpdateToTarget).
			WillReturnRows(sqlmock.NewRows([]string{"drift"}).AddRow(int64(0)))
		mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_allowed" b\s+LEFT JOIN "public"\."user_allowed_groups" uag`).
			WithArgs(int64(102)).
			WillReturnRows(sqlmock.NewRows([]string{"drift"}).AddRow(int64(0)))
		mock.ExpectQuery(`SELECT k\.id\s+FROM "public"\."ops_merge_` + runID + `_routes" r`).
			WillReturnError(sql.ErrNoRows)

		mock.ExpectQuery(`SELECT old_deleted_at, composite_route_ids FROM "public"\."ops_merge_` + runID + `_group"`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"old_deleted_at", "composite_route_ids"}).
				AddRow(nil, pq.Int64Array{801, 802}))
		mock.ExpectExec(`UPDATE "public"\."groups" SET deleted_at = \$2`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE "public"\."composite_model_routes" SET deleted_at = NULL`).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`INSERT INTO "public"\."account_groups"`).
			WillReturnResult(sqlmock.NewResult(0, 4))
		mock.ExpectExec(`INSERT INTO "public"\."scheduler_outbox"`).
			WillReturnResult(sqlmock.NewResult(0, 1))

		mock.ExpectExec(`DELETE FROM "public"\."user_allowed_groups" uag.*uag\.created_at = b\.target_created_at`).
			WithArgs(int64(102)).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`INSERT INTO "public"\."user_allowed_groups"`).
			WillReturnResult(sqlmock.NewResult(0, 3))

		mock.ExpectExec(`DELETE FROM "public"\."api_key_group_routes" r`).
			WithArgs(int64(102), routeActionUpdateToTarget).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`INSERT INTO "public"\."api_key_group_routes" \(api_key_id, group_id, position, created_at\)\s+SELECT api_key_id, group_id, position, created_at\s+FROM "public"\."ops_merge_` + runID + `_routes"`).
			WillReturnResult(sqlmock.NewResult(0, 5))

		mock.ExpectExec(`UPDATE "public"\."api_keys" k\s+SET group_id = b\.old_group_id`).
			WillReturnResult(sqlmock.NewResult(0, 2))

		mock.ExpectExec(`INSERT INTO "public"\."auth_cache_invalidation_outbox"`).
			WillReturnResult(sqlmock.NewResult(0, 2))

		mock.ExpectExec(`UPDATE "public"\."ops_merge_` + runID + `_meta" SET status = 'rolled_back'`).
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
	})

	t.Run("aborts_on_route_drift", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		runID := "mg_rb_drift"
		mock.ExpectBegin()
		expectMergeTimeouts(mock)
		mock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).
			WithArgs(`"public"."ops_merge_` + runID + `_meta"`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_meta"`).
			WithArgs(runID).
			WillReturnRows(sqlmock.NewRows([]string{"src", "tgt", "sp", "tp", "del", "status"}).
				AddRow(int64(101), int64(102), "anthropic", "anthropic", false, "applied"))
		mock.ExpectQuery(`SELECT id, deleted_at FROM "public"\."groups".*FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "deleted_at"}).AddRow(int64(101), nil).AddRow(int64(102), nil))
		mock.ExpectQuery(`FROM "public"\."api_keys".*FOR UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))

		mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_api_keys" b\s+LEFT JOIN "public"\."api_keys" k`).
			WillReturnRows(sqlmock.NewRows([]string{"drift"}).AddRow(int64(0)))
		mock.ExpectQuery(`FROM "public"\."ops_merge_`+runID+`_routes" b\s+WHERE`).
			WithArgs(int64(102), routeActionUpdateToTarget).
			WillReturnRows(sqlmock.NewRows([]string{"drift"}).AddRow(int64(1)))
		mock.ExpectRollback()

		_, err = RunMergeGroup(context.Background(), db, nil, MergeGroupOptions{
			RunID: runID,
			Mode:  ModeRollback,
		})
		require.ErrorIs(t, err, ErrRollbackDrift)
		require.Contains(t, err.Error(), "api_key_group_routes")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("aborts_when_source_soft_deleted_after_non_delete_merge", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		runID := "mg_rb_src_del"
		mock.ExpectBegin()
		expectMergeTimeouts(mock)
		mock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).
			WithArgs(`"public"."ops_merge_` + runID + `_meta"`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_meta"`).
			WithArgs(runID).
			WillReturnRows(sqlmock.NewRows([]string{"src", "tgt", "sp", "tp", "del", "status"}).
				AddRow(int64(101), int64(102), "anthropic", "anthropic", false, "applied"))
		mock.ExpectQuery(`SELECT id, deleted_at FROM "public"\."groups".*FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "deleted_at"}).
				AddRow(int64(101), time.Now().UTC()).
				AddRow(int64(102), nil))
		mock.ExpectRollback()

		_, err = RunMergeGroup(context.Background(), db, nil, MergeGroupOptions{
			RunID: runID,
			Mode:  ModeRollback,
		})
		require.ErrorIs(t, err, ErrRollbackDrift)
		require.Contains(t, err.Error(), "source group 101 was soft-deleted")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("aborts_on_user_allowed_groups_drift", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		runID := "mg_rb_uag_drift"
		mock.ExpectBegin()
		expectMergeTimeouts(mock)
		mock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).
			WithArgs(`"public"."ops_merge_` + runID + `_meta"`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_meta"`).
			WithArgs(runID).
			WillReturnRows(sqlmock.NewRows([]string{"src", "tgt", "sp", "tp", "del", "status"}).
				AddRow(int64(101), int64(102), "anthropic", "anthropic", false, "applied"))
		mock.ExpectQuery(`SELECT id, deleted_at FROM "public"\."groups".*FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "deleted_at"}).AddRow(int64(101), nil).AddRow(int64(102), nil))
		mock.ExpectQuery(`FROM "public"\."api_keys".*FOR UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))

		mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_api_keys" b\s+LEFT JOIN "public"\."api_keys" k`).
			WillReturnRows(sqlmock.NewRows([]string{"drift"}).AddRow(int64(0)))
		mock.ExpectQuery(`FROM "public"\."ops_merge_`+runID+`_routes" b\s+WHERE`).
			WithArgs(int64(102), routeActionUpdateToTarget).
			WillReturnRows(sqlmock.NewRows([]string{"drift"}).AddRow(int64(0)))
		mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_allowed" b\s+LEFT JOIN "public"\."user_allowed_groups" uag`).
			WithArgs(int64(102)).
			WillReturnRows(sqlmock.NewRows([]string{"drift"}).AddRow(int64(1)))
		mock.ExpectRollback()

		_, err = RunMergeGroup(context.Background(), db, nil, MergeGroupOptions{
			RunID: runID,
			Mode:  ModeRollback,
		})
		require.ErrorIs(t, err, ErrRollbackDrift)
		require.Contains(t, err.Error(), "user_allowed_groups")
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
