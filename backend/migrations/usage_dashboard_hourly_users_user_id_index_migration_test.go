package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMigration495AddsUsageDashboardHourlyUsersUserIDCoveringIndexConcurrently(t *testing.T) {
	content, err := FS.ReadFile("495_usage_dashboard_hourly_users_user_id_index_notx.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	upper := strings.ToUpper(sql)

	require.Contains(t, sql, "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_usage_dashboard_hourly_users_user_id")
	require.Contains(t, sql, "ON usage_dashboard_hourly_users (user_id) INCLUDE (actual_cost);")
	require.Equal(t, 1, strings.Count(sql, ";"), "*_notx.sql must contain exactly one DDL statement")
	require.NotContains(t, upper, "BEGIN")
	require.NotContains(t, upper, "COMMIT")
	require.NotContains(t, upper, "SET LOCAL")
}
