package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/accounttimer"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestApplyUpstreamBalancePauseShapesAtomicSQL(t *testing.T) {
	exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
	repo := newAccountRepositoryWithSQL(nil, exec, nil)
	expectedStamp := time.Date(2026, 12, 11, 8, 30, 0, 0, time.UTC)
	account := &service.Account{
		ID:       42,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "test-balance-pause-key",
			"base_url": "https://api.example.com",
		},
	}
	changed, err := repo.ApplyUpstreamBalancePause(context.Background(), account, map[string]any{
		"reason":                service.UpstreamBalancePauseReasonLowBalance,
		"balance":               0.5,
		"threshold":             1.0,
		"consecutive_low_count": 2,
	}, expectedStamp)
	require.NoError(t, err)
	require.True(t, changed)
	require.Len(t, exec.execQueries, 1)

	q := normalizeSQLWhitespace(exec.execQueries[0])
	require.Contains(t, q, "WITH prior_stamp AS MATERIALIZED")
	require.Contains(t, q, "SET schedulable = FALSE")
	require.NotContains(t, q, "status = 'disabled'", "low-balance auto-pause must never disable account status")
	require.Contains(t, q, "AND status = 'active'")
	require.Contains(t, q, "'{upstream_balance_pause}', $2::jsonb, true")
	require.Contains(t, q, "extra #>> '{upstream_balance_alert,auto_pause_enabled}' = 'true'")
	require.Contains(t, q, "AND (NOT $4::boolean OR accounts.updated_at = $5)")
	require.Contains(t, q, "AND NOT "+accounttimer.ManualOffSQL)
	require.Contains(t, q, "UPDATE local_reasoning_owners o SET account_updated_at = c.updated_at")
	require.Contains(t, q, "UPDATE local_quality_group_owners o SET account_updated_at = c.updated_at")
	require.Contains(t, q, "UPDATE oauth_admission_leases o SET account_updated_at = c.updated_at")
	require.Contains(t, q, "INSERT INTO scheduler_outbox")
	require.Equal(t, true, exec.execArgs[0][3])
	require.Equal(t, expectedStamp, exec.execArgs[0][4])
}

func TestClearUpstreamBalancePauseRespectsOtherGuards(t *testing.T) {
	exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
	repo := newAccountRepositoryWithSQL(nil, exec, nil)
	expectedStamp := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	changed, err := repo.ClearUpstreamBalancePause(context.Background(), 42, true, expectedStamp)
	require.NoError(t, err)
	require.True(t, changed)
	require.Len(t, exec.execQueries, 1)

	q := normalizeSQLWhitespace(exec.execQueries[0])
	require.Contains(t, q, "WITH prior_stamp AS MATERIALIZED")
	require.Contains(t, q, "- 'upstream_balance_pause'")
	require.Contains(t, q, "AND (NOT $4::boolean OR accounts.updated_at = $5)")
	require.Contains(t, q, "AND NOT "+accounttimer.ManualOffSQL)
	require.Contains(t, q, "AND NOT "+accounttimer.RateGuardPauseSQL)
	require.Contains(t, q, "chanshui_quality_pauses")
	require.Contains(t, q, "local_reasoning_quality_pauses")
	require.Contains(t, q, "oauth_admission_pause")
	require.Contains(t, q, "AND "+accounttimer.BalancePauseSQL)
}

func TestAutomaticReenablePathsRespectBalancePause(t *testing.T) {
	t.Run("ClearError keeps balance pause off", func(t *testing.T) {
		exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
		repo := newAccountRepositoryWithSQL(nil, exec, nil)
		require.NoError(t, repo.ClearError(context.Background(), 2))
		q := normalizeSQLWhitespace(exec.execQueries[0])
		require.Contains(t, q, "WHEN "+accounttimer.BalancePauseSQL+" THEN FALSE")
	})

	t.Run("BulkUpdate automatic schedulable=true keeps balance pause off", func(t *testing.T) {
		exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
		repo := newAccountRepositoryWithSQL(nil, exec, nil)
		require.NoError(t, repo.SetSchedulable(context.Background(), 2, true))
		q := normalizeSQLWhitespace(exec.execQueries[0])
		require.Contains(t, q, "OR "+accounttimer.BalancePauseSQL)
	})
}
