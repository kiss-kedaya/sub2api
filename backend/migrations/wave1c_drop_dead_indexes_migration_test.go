package migrations

import (
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWave1CDropDeadAndRedundantIndexesMigrations(t *testing.T) {
	violations := validateNewMigrations(FS, migrationGuardBaseline)
	require.Empty(t, violations, "migration guard violations: %v", violations)

	cases := []struct {
		name          string
		file          string
		afterFiles    []string
		expectedDrops []string
		preserved     []string
		forbidden     []string
	}{
		{
			name: "468 drops dead and prefix-redundant usage_logs indexes concurrently",
			file: "468_drop_dead_and_redundant_usage_logs_indexes_notx.sql",
			afterFiles: []string{
				"195_add_usage_log_upstream_model_mismatch_index_notx.sql",
				"433_usage_logs_account_created_index_notx.sql",
				"467_usage_export_jobs.sql",
			},
			expectedDrops: []string{
				"DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_upstream_model_mismatch_created_at;",
				"DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_account_id;",
			},
			preserved: []string{
				"idx_usage_logs_account_created_at",
				"idx_usage_logs_client_request_id",
			},
			forbidden: []string{
				"user_traffic_events",
				"channel_monitor_v2",
			},
		},
		{
			name: "469 drops unused user_traffic_events client_request_id index concurrently",
			file: "469_drop_unused_user_traffic_client_request_id_index_notx.sql",
			afterFiles: []string{
				"464_user_traffic_events_client_request_id_index_notx.sql",
				"468_drop_dead_and_redundant_usage_logs_indexes_notx.sql",
			},
			expectedDrops: []string{
				"DROP INDEX CONCURRENTLY IF EXISTS idx_user_traffic_events_client_request_id;",
			},
			preserved: []string{
				"user_traffic_events_user_cursor_idx",
				"user_traffic_events_key_cursor_idx",
				"user_traffic_events_cursor_idx",
			},
			forbidden: []string{
				"usage_logs",
				"channel_monitor_v2",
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
			statements := strings.Join(stmtLines, "\n")
			require.Equal(t, tc.expectedDrops, stmtLines)

			for _, kept := range tc.preserved {
				require.NotContains(t, statements, kept)
			}
			for _, otherTable := range tc.forbidden {
				require.NotContains(t, statements, otherTable)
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
