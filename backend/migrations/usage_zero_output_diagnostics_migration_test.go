//go:build unit

package migrations

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUsageZeroOutputDiagnosticsMigrationInvariants(t *testing.T) {
	raw, err := os.ReadFile("442_usage_zero_output_diagnostics.sql")
	require.NoError(t, err)
	sql := string(raw)

	require.Contains(t, sql, "SET LOCAL lock_timeout = '5s';")
	require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS usage_zero_output_diagnostics")
	require.NotContains(t, strings.ToUpper(sql), "REFERENCES ", "must not attach inline FK to hot usage_logs table")
	require.NotContains(t, strings.ToUpper(sql), "ALTER TABLE USAGE_LOGS", "must not lock usage_logs")

	for _, col := range []string{
		"usage_log_id BIGINT NOT NULL DEFAULT 0",
		"request_id VARCHAR(128) NOT NULL DEFAULT ''",
		"client_request_id VARCHAR(128) NOT NULL DEFAULT ''",
		"phase VARCHAR(64) NOT NULL DEFAULT ''",
		"request_written BOOLEAN NOT NULL DEFAULT false",
		"upstream_status INT NOT NULL DEFAULT 0",
		"upstream_request_id VARCHAR(128) NOT NULL DEFAULT ''",
		"upstream_headers JSONB",
		"upstream_body_snippet TEXT NOT NULL DEFAULT ''",
		"body_bytes_total BIGINT NOT NULL DEFAULT 0",
		"body_truncated BOOLEAN NOT NULL DEFAULT false",
		"sse_event_count INT NOT NULL DEFAULT 0",
		"last_sse_event_type VARCHAR(128) NOT NULL DEFAULT ''",
		"response_bytes BIGINT NOT NULL DEFAULT 0",
		"downstream_bytes BIGINT NOT NULL DEFAULT 0",
		"duration_ms INT NOT NULL DEFAULT 0",
		"error_summary TEXT NOT NULL DEFAULT ''",
		"created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()",
	} {
		require.Contains(t, sql, col)
	}

	require.Contains(t, sql, "ON usage_zero_output_diagnostics (usage_log_id)")
	require.Contains(t, sql, "WHERE usage_log_id > 0")
	require.Contains(t, sql, "ON usage_zero_output_diagnostics (request_id, created_at DESC)")
	require.Contains(t, sql, "ON usage_zero_output_diagnostics (created_at)")
}
