package repository

import (
	"context"
	"encoding/json"
	"regexp"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/accounttimer"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// #873: an explicit administrator "off" stamps the operator-owned marker in the
// same UPDATE that flips schedulable, and an explicit "on" removes it.
func TestManualSchedulingSwitchOwnsManualOffMarker(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "manual off stamps marker", true: "manual on clears marker"}[enabled], func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
			t.Cleanup(func() { _ = client.Close() })
			repo := newAccountRepositoryWithSQL(client, db, nil)
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT id FROM accounts WHERE id=ANY").
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
			mock.ExpectExec("WITH cancelled AS").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec("WITH cancelled AS").WillReturnResult(sqlmock.NewResult(0, 0))
			if enabled {
				mock.ExpectExec(regexp.QuoteMeta("- 'schedulable_manual_off')")).
					WithArgs(true, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
			} else {
				mock.ExpectExec(regexp.QuoteMeta("'{schedulable_manual_off}', jsonb_build_object('at', (NOW())::timestamptz, 'by', ($2)::bigint, 'source', 'manual')")).
					WithArgs(false, int64(42), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
			}
			mock.ExpectExec(regexp.QuoteMeta("INSERT INTO scheduler_outbox")).WillReturnResult(sqlmock.NewResult(1, 1))
			mock.ExpectCommit()

			ctx := service.WithAccountOwnerScope(accounttimer.WithManualIntent(context.Background(), 42), 42, 42)
			require.NoError(t, repo.SetSchedulable(ctx, 7, enabled))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// #873: automatic re-enables (group quality cleanup, background recovery) go
// through the same SetSchedulable without manual intent and must keep an
// operator-owned pause off without touching the marker.
func TestAutomaticReenableRespectsManualOffMarker(t *testing.T) {
	for _, scoped := range []bool{false, true} {
		exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
		repo := newAccountRepositoryWithSQL(nil, exec, nil)
		ctx := context.Background()
		if scoped {
			// e.g. GroupQualityCheckService.SetGroupEnabled called from an admin request.
			ctx = service.WithAccountOwnerScope(ctx, 7, 7)
		}
		require.NoError(t, repo.SetSchedulable(ctx, 2, true))
		require.NotEmpty(t, exec.execQueries)
		q := normalizeSQLWhitespace(exec.execQueries[0])
		require.Contains(t, q, "OR "+accounttimer.ManualOffSQL+" OR "+accounttimer.BalancePauseSQL+" THEN FALSE ELSE $1 END", "scoped=%v", scoped)
		require.NotContains(t, q, "'{schedulable_manual_off}'", "automatic writers never stamp the marker")
		require.NotContains(t, q, "- 'schedulable_manual_off'", "automatic writers never clear the marker")
	}
}

// Automatic "off" paths stay plain: they neither stamp nor clear the marker.
func TestAutomaticDisableDoesNotStampManualOffMarker(t *testing.T) {
	exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
	repo := newAccountRepositoryWithSQL(nil, exec, nil)
	require.NoError(t, repo.SetSchedulable(context.Background(), 2, false))
	q := normalizeSQLWhitespace(exec.execQueries[0])
	require.Contains(t, q, "schedulable = $1")
	require.NotContains(t, q, "schedulable_manual_off")
}

// Error recovery (scheduled tests, token refresh, usage refresh, RecoverAccountState,
// admin "clear error") clears the status but keeps an operator-owned pause off.
func TestClearErrorKeepsManualOffPause(t *testing.T) {
	exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
	repo := newAccountRepositoryWithSQL(nil, exec, nil)
	require.NoError(t, repo.ClearError(context.Background(), 2))
	q := normalizeSQLWhitespace(exec.execQueries[0])
	require.Contains(t, q, "WHEN "+accounttimer.ManualOffSQL+" THEN FALSE ELSE TRUE END")
}

// Quality and admission resumes must not reopen an operator-owned pause.
func TestQualityResumesRespectManualOffMarker(t *testing.T) {
	exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
	repo := newAccountRepositoryWithSQL(nil, exec, nil)
	_, err := repo.ApplyChanshuiQualityState(context.Background(), 2, 3, time.Now().UTC(), false)
	require.NoError(t, err)
	q := normalizeSQLWhitespace(exec.execQueries[0])
	require.Contains(t, q, "AND NOT "+accounttimer.ManualOffSQL+" THEN TRUE ELSE schedulable END")
}

// Generic extra patches can never forge or erase the operator-owned marker.
func TestGenericExtraPatchCannotWriteManualOffMarker(t *testing.T) {
	exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
	repo := newAccountRepositoryWithSQL(nil, exec, nil)
	_, err := repo.BulkUpdate(context.Background(), []int64{2}, service.AccountBulkUpdate{Extra: map[string]any{
		accounttimer.ManualOffExtraKey: map[string]any{"at": "forged"},
		"note":                         "kept",
	}})
	require.NoError(t, err)
	require.NotEmpty(t, exec.execArgs)
	rawPatch, ok := exec.execArgs[0][0].([]byte)
	require.True(t, ok, "expected JSONB patch bytes")
	var patch map[string]any
	require.NoError(t, json.Unmarshal(rawPatch, &patch))
	require.Equal(t, map[string]any{"note": "kept"}, patch)
}
