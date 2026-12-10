//go:build unit

package migrations

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestZeroOutputProfileAndUsageDiagMetadataMigrations(t *testing.T) {
	t.Run("456_usage_zero_output_diagnostics_profile", func(t *testing.T) {
		raw, err := os.ReadFile("456_usage_zero_output_diagnostics_profile.sql")
		require.NoError(t, err)
		sql := string(raw)

		require.Contains(t, sql, "SET LOCAL lock_timeout = '5s';")
		require.Contains(t, sql, "ALTER TABLE usage_zero_output_diagnostics")
		require.NotContains(t, strings.ToUpper(sql), "ALTER TABLE USAGE_LOGS", "migration 456 must only touch usage_zero_output_diagnostics")
		for _, col := range []string{
			"ADD COLUMN IF NOT EXISTS upstream_progress VARCHAR(16)",
			"ADD COLUMN IF NOT EXISTS vendor_fingerprint VARCHAR(32)",
			"ADD COLUMN IF NOT EXISTS waive_reason VARCHAR(64)",
			"ADD COLUMN IF NOT EXISTS pre_waive_cost NUMERIC(20,10)",
			"ADD COLUMN IF NOT EXISTS stop_reason VARCHAR(64)",
			"ADD COLUMN IF NOT EXISTS delivered_content_bytes BIGINT NOT NULL DEFAULT 0",
			"ADD COLUMN IF NOT EXISTS raw_usage_json JSONB",
		} {
			require.Contains(t, sql, col)
		}
		require.Contains(t, sql, "ON usage_zero_output_diagnostics (account_id, created_at DESC)")
	})

	t.Run("457_usage_logs_diagnostic_metadata", func(t *testing.T) {
		raw, err := os.ReadFile("457_usage_logs_diagnostic_metadata.sql")
		require.NoError(t, err)
		sql := string(raw)

		require.Contains(t, sql, "SET LOCAL lock_timeout = '5s';")
		require.Contains(t, sql, "ALTER TABLE usage_logs")
		require.NotContains(t, strings.ToUpper(sql), "USAGE_ZERO_OUTPUT_DIAGNOSTICS", "migration 457 must only touch usage_logs")
		require.NotContains(t, strings.ToUpper(sql), "CREATE INDEX", "migration 457 must stay O(1) metadata-only on hot usage_logs")
		for _, col := range []string{
			"ADD COLUMN IF NOT EXISTS diag_flags SMALLINT NOT NULL DEFAULT 0",
			"ADD COLUMN IF NOT EXISTS upstream_status_code SMALLINT",
			"ADD COLUMN IF NOT EXISTS failover_attempts SMALLINT",
			"ADD COLUMN IF NOT EXISTS stop_reason VARCHAR(48)",
		} {
			require.Contains(t, sql, col)
		}
	})
}
