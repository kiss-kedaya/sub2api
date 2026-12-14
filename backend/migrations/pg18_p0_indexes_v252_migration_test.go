package migrations

import (
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPG18P0IndexesV252Migrations(t *testing.T) {
	violations := validateNewMigrations(FS, migrationGuardBaseline)
	require.Empty(t, violations, "migration guard violations: %v", violations)

	cases := []struct {
		name              string
		file              string
		afterFiles        []string
		expectedStatement string
	}{
		{
			name: "473 ensures global histogram rollup covering index includes sample_count",
			file: "473_cmv2_hist_rollup_global_bucket_covering_index_notx.sql",
			afterFiles: []string{
				"355_cmv2_hist_rollup_global_bucket_index_notx.sql",
				"472_drop_cmv2_hist_rollup_user_bucket_wide_index_notx.sql",
			},
			expectedStatement: "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_cmv2_hist_rollup_global_bucket " +
				"ON channel_monitor_v2_latency_histograms_rollup (bucket_seconds, bucket_start, platform, group_id, model, metric, upper_bound_ms) " +
				"INCLUDE (sample_count) " +
				"WHERE user_id = 0;",
		},
		{
			name: "474 drops legacy non-covering global histogram rollup v2 index",
			file: "474_drop_cmv2_hist_rollup_global_bucket_v2_index_notx.sql",
			afterFiles: []string{
				"473_cmv2_hist_rollup_global_bucket_covering_index_notx.sql",
			},
			expectedStatement: "DROP INDEX CONCURRENTLY IF EXISTS idx_cmv2_hist_rollup_global_bucket_v2;",
		},
		{
			name: "475 creates personal unsettled billing settlements partial index covering status 0..3",
			file: "475_billing_settlements_user_unsettled_v2_index_notx.sql",
			afterFiles: []string{
				"354_billing_settlements_user_unsettled_index_notx.sql",
				"474_drop_cmv2_hist_rollup_global_bucket_v2_index_notx.sql",
			},
			expectedStatement: "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_billing_balance_settlements_user_unsettled_v2 " +
				"ON billing_balance_settlements (user_id) " +
				"WHERE status IN (0, 1, 2, 3) AND user_id > 0;",
		},
		{
			name: "476 drops superseded v1 personal unsettled billing settlements index",
			file: "476_drop_billing_settlements_user_unsettled_v1_index_notx.sql",
			afterFiles: []string{
				"475_billing_settlements_user_unsettled_v2_index_notx.sql",
			},
			expectedStatement: "DROP INDEX CONCURRENTLY IF EXISTS idx_billing_balance_settlements_user_unsettled;",
		},
		{
			name: "477 creates media billing jobs recovery partial index",
			file: "477_media_billing_jobs_recovery_index_notx.sql",
			afterFiles: []string{
				"476_drop_billing_settlements_user_unsettled_v1_index_notx.sql",
			},
			expectedStatement: "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_media_billing_jobs_recovery_available_at " +
				"ON media_billing_jobs (available_at, created_at) " +
				"WHERE status IN ('creating', 'reconciliation');",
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
			require.Equal(t, 1, strings.Count(normalized, ";"), "each *_notx.sql must contain exactly one statement")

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
