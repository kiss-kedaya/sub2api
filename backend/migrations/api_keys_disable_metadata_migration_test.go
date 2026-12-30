//go:build unit

package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAPIKeysDisableMetadataMigration520(t *testing.T) {
	data, err := FS.ReadFile("520_api_keys_disable_metadata.sql")
	require.NoError(t, err)

	sql := strings.TrimSpace(string(data))
	require.True(t, strings.HasPrefix(sql, "SET LOCAL lock_timeout = '5s';"), "migration 520 must start with SET LOCAL lock_timeout = '5s';")
	require.Contains(t, sql, "ALTER TABLE api_keys")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS disabled_by_scope VARCHAR(32) NOT NULL DEFAULT ''")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS disabled_by_subsite_id BIGINT")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS disable_reason TEXT NOT NULL DEFAULT ''")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS disabled_at TIMESTAMPTZ")
	// Single hot table invariant: must not touch users or subsites.
	require.NotContains(t, sql, "ALTER TABLE users")
	require.NotContains(t, sql, "ALTER TABLE subsites")
}
