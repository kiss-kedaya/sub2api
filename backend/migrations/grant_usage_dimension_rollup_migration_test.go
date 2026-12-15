package migrations

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGrantUsageDimensionRollupAppPrivilegesMigration(t *testing.T) {
	const name = "486_grant_usage_dimension_rollup_app_privileges.sql"
	raw, err := FS.ReadFile(name)
	require.NoError(t, err)

	sqlText := string(raw)
	require.Contains(t, sqlText, "SET LOCAL lock_timeout = '5s';")
	require.Contains(t, sqlText, "rolname = 'sub2api_app'")
	require.Contains(t, sqlText, "to_regclass")
	require.Contains(t, sqlText, "GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE")

	for _, table := range []string{
		"usage_dashboard_hourly_dirty_buckets",
		"usage_account_daily",
		"usage_api_key_model_hourly",
		"usage_api_key_model_daily",
		"usage_account_hourly_dimensions",
		"usage_group_hourly_dimensions",
		"usage_account_model_hourly",
		"usage_account_model_daily",
		"usage_group_model_hourly",
		"usage_group_model_daily",
	} {
		require.Contains(t, sqlText, "'"+table+"'", "migration %s must cover table %s", name, table)
	}
}
