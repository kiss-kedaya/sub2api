package migrations

import (
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMigration386DropsUsageLogsRequestIDTrgmIndexesConcurrently(t *testing.T) {
	const migrationFile = "386_drop_usage_logs_request_id_trgm_indexes_notx.sql"
	content, err := FS.ReadFile(migrationFile)
	require.NoError(t, err)
	sql := string(content)
	upper := strings.ToUpper(sql)

	// *_notx.sql must never contain transaction control statements or DO blocks.
	require.NotContains(t, upper, "BEGIN")
	require.NotContains(t, upper, "COMMIT")
	require.NotContains(t, upper, "ROLLBACK")
	require.NotContains(t, upper, "SET LOCK_TIMEOUT")
	require.NotContains(t, upper, "DO $$")

	// Comments in *_notx.sql must not contain semicolons because splitSQLStatements splits on ';'.
	var stmtLines []string
	for _, line := range strings.Split(sql, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "--") {
			require.NotContains(t, line, ";", "comments in *_notx.sql must not contain ';'")
			continue
		}
		stmtLines = append(stmtLines, trimmed)
	}
	statements := strings.Join(stmtLines, "\n")

	expectedDrops := []string{
		"DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_request_id_trgm;",
		"DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_upstream_request_id_trgm;",
		"DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_response_request_id_trgm;",
		"DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_client_request_id_trgm;",
		"DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_response_msg_id_trgm;",
	}
	require.Len(t, stmtLines, len(expectedDrops), "migration must contain only the 5 expected DROP INDEX CONCURRENTLY statements on usage_logs")
	for _, stmt := range expectedDrops {
		require.Contains(t, statements, stmt)
	}

	// Must never drop the 5 btree request-ID indexes on usage_logs.
	for _, preserved := range []string{
		"idx_usage_logs_request_id_api_key_unique",
		"idx_usage_logs_upstream_request_id;",
		"idx_usage_logs_response_request_id;",
		"idx_usage_logs_client_request_id;",
		"idx_usage_logs_response_msg_id;",
	} {
		require.NotContains(t, statements, preserved)
	}

	// Single hot table invariant: must never touch ops_error_logs or drop error_message trgm.
	require.NotContains(t, statements, "ops_error_logs")
	require.NotContains(t, statements, "idx_ops_error_logs_error_message_trgm")

	// Ensure lexical ordering comes strictly after 256b and 348.
	entries, err := FS.ReadDir(".")
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".sql") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	idx256b := sort.SearchStrings(names, "256b_add_usage_logs_request_id_trgm_indexes_notx.sql")
	idx348 := sort.SearchStrings(names, "348_usage_log_response_ids_indexes_notx.sql")
	idx385 := sort.SearchStrings(names, "385_upstream_channels_site_kind.sql")
	idx386 := sort.SearchStrings(names, migrationFile)
	require.Less(t, idx256b, len(names))
	require.Less(t, idx348, len(names))
	require.Less(t, idx385, len(names))
	require.Less(t, idx386, len(names))
	require.Equal(t, migrationFile, names[idx386])
	require.Greater(t, idx386, idx256b)
	require.Greater(t, idx386, idx348)
	require.Greater(t, idx386, idx385)
}
