package migrations

import (
	"io/fs"
	"strings"
	"testing"
)

func TestOpsAndTrafficCorrelationMigrations(t *testing.T) {
	if violations := validateNewMigrations(FS, migrationGuardBaseline); len(violations) > 0 {
		t.Fatalf("migration guard violations:\n%s", strings.Join(violations, "\n"))
	}

	cases := []struct {
		file       string
		indexFile  string
		table      string
		column     string
		indexName  string
		whereCheck string
	}{
		{
			file:       "458_ops_error_logs_upstream_request_id.sql",
			indexFile:  "459_ops_error_logs_upstream_request_id_index_notx.sql",
			table:      "ops_error_logs",
			column:     "upstream_request_id VARCHAR(128)",
			indexName:  "idx_ops_error_logs_upstream_request_id",
			whereCheck: "WHERE upstream_request_id IS NOT NULL",
		},
		{
			file:       "463_user_traffic_events_client_request_id.sql",
			indexFile:  "464_user_traffic_events_client_request_id_index_notx.sql",
			table:      "user_traffic_events",
			column:     "client_request_id VARCHAR(128)",
			indexName:  "idx_user_traffic_events_client_request_id",
			whereCheck: "WHERE client_request_id IS NOT NULL",
		},
	}

	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			raw, err := fs.ReadFile(FS, tc.file)
			if err != nil {
				t.Fatalf("read %s: %v", tc.file, err)
			}
			sql := string(raw)
			if !strings.HasPrefix(strings.TrimSpace(sql), "SET LOCAL lock_timeout = '5s';") {
				t.Fatalf("%s must start with SET LOCAL lock_timeout = '5s';", tc.file)
			}
			if !strings.Contains(sql, "ALTER TABLE "+tc.table) {
				t.Fatalf("%s must alter %s", tc.file, tc.table)
			}
			if !strings.Contains(sql, "ADD COLUMN IF NOT EXISTS "+tc.column) {
				t.Fatalf("%s must add %s", tc.file, tc.column)
			}
			if strings.Contains(strings.ToUpper(sql), "CREATE INDEX") {
				t.Fatalf("%s must keep index creation in %s (CONCURRENTLY)", tc.file, tc.indexFile)
			}
			if strings.Count(strings.ToUpper(sql), "ALTER TABLE ") != 1 {
				t.Fatalf("%s must alter only one table", tc.file)
			}

			idxRaw, err := fs.ReadFile(FS, tc.indexFile)
			if err != nil {
				t.Fatalf("read %s: %v", tc.indexFile, err)
			}
			idxSQL := string(idxRaw)
			if !strings.Contains(idxSQL, "CREATE INDEX CONCURRENTLY IF NOT EXISTS "+tc.indexName) {
				t.Fatalf("%s must create partial index concurrently %s", tc.indexFile, tc.indexName)
			}
			if !strings.Contains(idxSQL, tc.whereCheck) {
				t.Fatalf("%s must include partial predicate %q", tc.indexFile, tc.whereCheck)
			}
		})
	}
}
