package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMigration478AddsOpsErrorLogsUserSubsiteIDWithoutBlockingLockOrBackfill(t *testing.T) {
	content, err := FS.ReadFile("478_ops_error_logs_user_subsite_id.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	upper := strings.ToUpper(sql)

	require.True(t, strings.HasPrefix(upper, "SET LOCAL LOCK_TIMEOUT = '5S';"),
		"hot-table DDL migration must start with SET LOCAL lock_timeout = '5s'; got: %s", sql)
	require.Contains(t, sql, "ALTER TABLE ops_error_logs ADD COLUMN IF NOT EXISTS user_subsite_id BIGINT;")
	// Must remain metadata-only: no FK constraint, no backfill UPDATE, no CONCURRENTLY inside tx.
	require.NotContains(t, upper, "REFERENCES")
	require.NotContains(t, upper, "FOREIGN KEY")
	require.NotContains(t, upper, "UPDATE ")
	require.NotContains(t, upper, "CONCURRENTLY")
}

func TestMigration479AddsOpsErrorLogsUserSubsitePartialIndexConcurrently(t *testing.T) {
	content, err := FS.ReadFile("479_ops_error_logs_user_subsite_time_index_notx.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	upper := strings.ToUpper(sql)

	require.Contains(t, sql, "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ops_error_logs_user_subsite_time")
	require.Contains(t, sql, "ON ops_error_logs (user_subsite_id, created_at DESC, id DESC)")
	require.Contains(t, sql, "WHERE user_subsite_id IS NOT NULL AND (COALESCE(status_code, 0) >= 400 OR error_type::text = 'cyber_policy'::text);")
	// *_notx.sql must only contain pure CONCURRENTLY index DDL without transaction statements.
	require.NotContains(t, upper, "BEGIN")
	require.NotContains(t, upper, "COMMIT")
	require.NotContains(t, upper, "DO $$")
	require.NotContains(t, upper, "SET LOCAL")
}
