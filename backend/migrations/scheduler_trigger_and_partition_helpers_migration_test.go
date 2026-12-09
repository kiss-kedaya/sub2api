package migrations

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSchedulerAccountsTriggerCredentialsCipherMigration(t *testing.T) {
	raw, err := FS.ReadFile("443_scheduler_accounts_trigger_credentials_cipher.sql")
	require.NoError(t, err)
	sql := string(raw)

	require.Contains(t, sql, "SET LOCAL lock_timeout = '5s';")
	require.Contains(t, sql, "CREATE OR REPLACE FUNCTION public.scheduler_accounts_source_from_update()")
	require.Contains(t, sql, "o.credentials IS DISTINCT FROM n.credentials OR")
	require.Contains(t, sql, "o.credentials_cipher IS DISTINCT FROM n.credentials_cipher OR")
	require.Contains(t, sql, "INSERT INTO public.scheduler_dirty_account_sources")
}

func TestUsageLogsPartitionHelpersMigration(t *testing.T) {
	raw, err := FS.ReadFile("444_usage_logs_partition_helpers.sql")
	require.NoError(t, err)
	sql := string(raw)

	require.Contains(t, sql, "SET LOCAL lock_timeout = '5s';")
	require.Contains(t, sql, "CREATE OR REPLACE FUNCTION public.ensure_usage_logs_partition(")
	require.Contains(t, sql, "CREATE OR REPLACE FUNCTION public.drop_usage_logs_partition(p_name text)")
	require.Contains(t, sql, "SECURITY DEFINER")
	require.Contains(t, sql, "SET search_path = public, pg_temp")
	require.Contains(t, sql, "^usage_logs_[0-9]{6}$")
	require.Contains(t, sql, "pg_catalog.pg_inherits")
	require.Contains(t, sql, "REVOKE ALL ON FUNCTION public.ensure_usage_logs_partition(text, timestamptz, timestamptz) FROM PUBLIC;")
	require.Contains(t, sql, "REVOKE ALL ON FUNCTION public.drop_usage_logs_partition(text) FROM PUBLIC;")
	require.Contains(t, sql, "OWNER TO sub2api;")
	require.Contains(t, sql, "GRANT EXECUTE ON FUNCTION public.ensure_usage_logs_partition(text, timestamptz, timestamptz) TO sub2api_app;")
	require.Contains(t, sql, "GRANT EXECUTE ON FUNCTION public.drop_usage_logs_partition(text) TO sub2api_app;")
}
