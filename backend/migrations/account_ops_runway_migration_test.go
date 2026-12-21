package migrations_test

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAccountOpsRunwayMigrations(t *testing.T) {
	m510, err := os.ReadFile("510_account_ops_threshold_monitors_runway.sql")
	require.NoError(t, err)
	s510 := string(m510)
	require.True(t, strings.HasPrefix(strings.TrimSpace(s510), "SET LOCAL lock_timeout = '5s';"))
	require.Contains(t, s510, "ALTER TABLE account_ops_threshold_monitors")
	require.NotContains(t, s510, "account_ops_threshold_events")
	for _, col := range []string{"last_alert_sent_at", "repeat_count", "eta_state"} {
		require.Contains(t, s510, col)
	}

	m511, err := os.ReadFile("511_account_ops_threshold_events_eta_remind.sql")
	require.NoError(t, err)
	s511 := string(m511)
	require.True(t, strings.HasPrefix(strings.TrimSpace(s511), "SET LOCAL lock_timeout = '5s';"))
	require.Contains(t, s511, "ALTER TABLE account_ops_threshold_events")
	require.NotContains(t, s511, "account_ops_threshold_monitors")
	require.Contains(t, s511, "'balance_eta'")
	require.Contains(t, s511, "'remind'")
	require.Contains(t, s511, "account_ops_threshold_events_kind_check")
	require.Contains(t, s511, "account_ops_threshold_events_phase_check")
}
