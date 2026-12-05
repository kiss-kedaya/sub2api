package repository

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/accounttimer"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestApplyUpstreamRateGuardPauseShapesAtomicSQL(t *testing.T) {
	exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
	repo := newAccountRepositoryWithSQL(nil, exec, nil)
	expectedStamp := time.Date(2026, 12, 5, 8, 30, 0, 0, time.UTC)
	changed, err := repo.ApplyUpstreamRateGuardPause(context.Background(), 12, map[string]any{
		"reason":        "exceeded_selling_price",
		"upstream_rate": 1.5,
		"threshold":     1.0,
	}, expectedStamp)
	require.NoError(t, err)
	require.True(t, changed)
	require.Len(t, exec.execQueries, 1)
	q := normalizeSQLWhitespace(exec.execQueries[0])
	require.Contains(t, q, "WITH prior_stamp AS MATERIALIZED")
	require.Contains(t, q, "SET schedulable = FALSE")
	require.Contains(t, q, "'{upstream_rate_guard_pause}', $2::jsonb, true")
	require.Contains(t, q, "AND (NOT $4::boolean OR accounts.updated_at = $5)")
	require.Contains(t, q, "AND NOT "+accounttimer.ManualOffSQL)
	require.Contains(t, q, "UPDATE local_reasoning_owners o SET account_updated_at = c.updated_at")
	require.Contains(t, q, "UPDATE local_quality_group_owners o SET account_updated_at = c.updated_at")
	require.Contains(t, q, "UPDATE oauth_admission_leases o SET account_updated_at = c.updated_at")
	require.NotContains(t, q, "o.lease <> ''", "admission_owners CTE must refresh all matching leases")
	require.Contains(t, q, "INSERT INTO scheduler_outbox")
	require.NotContains(t, q, "jsonb_set(COALESCE(extra, '{}'::jsonb), '{schedulable_manual_off}", "automatic rate guard must never write manual-off marker")
	require.Equal(t, true, exec.execArgs[0][3])
	require.Equal(t, expectedStamp, exec.execArgs[0][4])
}

func TestClearUpstreamRateGuardPauseRespectsManualOffAndQualityGuards(t *testing.T) {
	exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
	repo := newAccountRepositoryWithSQL(nil, exec, nil)
	expectedStamp := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	groupStamp := time.Date(2026, 12, 5, 8, 55, 0, 0, time.UTC)
	changed, err := repo.ClearUpstreamRateGuardPause(context.Background(), 12, true, expectedStamp, map[int64]time.Time{11: groupStamp})
	require.NoError(t, err)
	require.True(t, changed)
	require.Len(t, exec.execQueries, 1)
	q := normalizeSQLWhitespace(exec.execQueries[0])
	require.Contains(t, q, "WITH prior_stamp AS MATERIALIZED")
	require.Contains(t, q, "- 'upstream_rate_guard_pause'")
	require.Contains(t, q, "AND (NOT $4::boolean OR accounts.updated_at = $5)")
	require.Contains(t, q, "g.updated_at IS DISTINCT FROM ($6::jsonb ->> g.id::text)::timestamptz")
	require.Contains(t, q, "AND NOT "+accounttimer.ManualOffSQL)
	require.Contains(t, q, "chanshui_quality_pauses")
	require.Contains(t, q, "local_reasoning_quality_pauses")
	require.Contains(t, q, "oauth_admission_pause")
	require.Contains(t, q, "UPDATE local_reasoning_owners o SET account_updated_at = c.updated_at")
	require.Contains(t, q, "UPDATE local_quality_group_owners o SET account_updated_at = c.updated_at")
	require.Contains(t, q, "UPDATE oauth_admission_leases o SET account_updated_at = c.updated_at")
	require.Contains(t, q, "AND "+accounttimer.RateGuardPauseSQL)
	require.Equal(t, true, exec.execArgs[0][3])
	require.Equal(t, expectedStamp, exec.execArgs[0][4])
	groupJSON, ok := exec.execArgs[0][5].(string)
	require.True(t, ok)
	require.Contains(t, groupJSON, `"11":`)
}

func TestAutomaticReenablePathsRespectRateGuardPause(t *testing.T) {
	t.Run("ClearError keeps rate-guard pause off", func(t *testing.T) {
		exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
		repo := newAccountRepositoryWithSQL(nil, exec, nil)
		require.NoError(t, repo.ClearError(context.Background(), 2))
		q := normalizeSQLWhitespace(exec.execQueries[0])
		require.Contains(t, q, "WHEN "+accounttimer.RateGuardPauseSQL+" THEN FALSE")
	})

	t.Run("BulkUpdate automatic schedulable=true keeps rate-guard pause off", func(t *testing.T) {
		exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
		repo := newAccountRepositoryWithSQL(nil, exec, nil)
		require.NoError(t, repo.SetSchedulable(context.Background(), 2, true))
		q := normalizeSQLWhitespace(exec.execQueries[0])
		require.Contains(t, q, "OR "+accounttimer.RateGuardPauseSQL+" OR "+accounttimer.ManualOffSQL)
	})

	t.Run("ApplyChanshuiQualityState resume keeps rate-guard pause off", func(t *testing.T) {
		exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
		repo := newAccountRepositoryWithSQL(nil, exec, nil)
		_, err := repo.ApplyChanshuiQualityState(context.Background(), 2, 3, time.Now().UTC(), false)
		require.NoError(t, err)
		q := normalizeSQLWhitespace(exec.execQueries[0])
		require.Contains(t, q, "AND NOT "+accounttimer.RateGuardPauseSQL)
	})

	t.Run("Generic extra patch cannot forge rate-guard pause marker", func(t *testing.T) {
		exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
		repo := newAccountRepositoryWithSQL(nil, exec, nil)
		_, err := repo.BulkUpdate(context.Background(), []int64{2}, service.AccountBulkUpdate{Extra: map[string]any{
			accounttimer.RateGuardPauseExtraKey: map[string]any{"reason": "forged"},
			"note":                              "kept",
		}})
		require.NoError(t, err)
		rawPatch, ok := exec.execArgs[0][0].([]byte)
		require.True(t, ok)
		var patch map[string]any
		require.NoError(t, json.Unmarshal(rawPatch, &patch))
		require.Equal(t, map[string]any{"note": "kept"}, patch)
	})
}
