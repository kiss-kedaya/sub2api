package migrations

import (
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPG18SlimIndexesPRAMigrations(t *testing.T) {
	violations := validateNewMigrations(FS, migrationGuardBaseline)
	require.Empty(t, violations, "migration guard violations: %v", violations)

	cases := []struct {
		name              string
		file              string
		afterFiles        []string
		expectedStatement string
		forbidden         []string
	}{
		{
			name: "470 drops request_connection_traces client_request_id index concurrently",
			file: "470_drop_conn_traces_client_request_idx_notx.sql",
			afterFiles: []string{
				"276_request_connection_traces.sql",
				"469_drop_unused_user_traffic_client_request_id_index_notx.sql",
			},
			expectedStatement: "DROP INDEX CONCURRENTLY IF EXISTS request_connection_traces_client_request_idx;",
			forbidden: []string{
				"user_traffic_events_key_cursor_idx",
				"idx_usage_logs_response_request_id",
				"idx_usage_logs_response_msg_id",
				"billing_usage_entries",
			},
		},
		{
			name: "471 creates slim partial user histogram rollup index without INCLUDE",
			file: "471_cmv2_hist_rollup_user_bucket_slim_index_notx.sql",
			afterFiles: []string{
				"424_cmv2_hist_rollup_user_bucket_index_notx.sql",
				"470_drop_conn_traces_client_request_idx_notx.sql",
			},
			expectedStatement: "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_cmv2_hist_rollup_user_bucket_slim " +
				"ON channel_monitor_v2_latency_histograms_rollup (bucket_seconds, user_id, bucket_start) " +
				"WHERE user_id > 0;",
			forbidden: []string{
				"INCLUDE",
				"user_traffic_events_key_cursor_idx",
				"idx_usage_logs_response_request_id",
				"idx_usage_logs_response_msg_id",
				"billing_usage_entries",
			},
		},
		{
			name: "472 drops wide user histogram rollup index after slim index exists",
			file: "472_drop_cmv2_hist_rollup_user_bucket_wide_index_notx.sql",
			afterFiles: []string{
				"424_cmv2_hist_rollup_user_bucket_index_notx.sql",
				"471_cmv2_hist_rollup_user_bucket_slim_index_notx.sql",
			},
			expectedStatement: "DROP INDEX CONCURRENTLY IF EXISTS idx_cmv2_hist_rollup_user_bucket;",
			forbidden: []string{
				"idx_cmv2_hist_rollup_user_bucket_slim",
				"idx_cmv2_hist_rollup_global_bucket",
				"user_traffic_events_key_cursor_idx",
				"idx_usage_logs_response_request_id",
				"idx_usage_logs_response_msg_id",
				"billing_usage_entries",
			},
		},
	}

	entries, err := FS.ReadDir(".")
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".sql") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := FS.ReadFile(tc.file)
			require.NoError(t, err)
			sqlText := string(raw)
			upper := strings.ToUpper(sqlText)

			require.NotContains(t, upper, "BEGIN")
			require.NotContains(t, upper, "COMMIT")
			require.NotContains(t, upper, "ROLLBACK")
			require.NotContains(t, upper, "SET LOCK_TIMEOUT")
			require.NotContains(t, upper, "SET LOCAL")
			require.NotContains(t, upper, "DO $$")

			var stmtLines []string
			for _, line := range strings.Split(sqlText, "\n") {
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
			normalized := strings.Join(strings.Fields(strings.Join(stmtLines, " ")), " ")
			require.Equal(t, tc.expectedStatement, normalized)
			require.Equal(t, 1, strings.Count(normalized, ";"), "each PR A *_notx.sql must contain exactly one statement")

			for _, forbidden := range tc.forbidden {
				require.NotContains(t, normalized, forbidden)
			}

			thisIdx := sort.SearchStrings(names, tc.file)
			require.Less(t, thisIdx, len(names))
			require.Equal(t, tc.file, names[thisIdx])
			for _, prev := range tc.afterFiles {
				prevIdx := sort.SearchStrings(names, prev)
				require.Less(t, prevIdx, len(names))
				require.Equal(t, prev, names[prevIdx])
				require.Greater(t, thisIdx, prevIdx, "%s must sort after %s", tc.file, prev)
			}
		})
	}
}
