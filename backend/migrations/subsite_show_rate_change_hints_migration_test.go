package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSubsiteShowRateChangeHintsMigration(t *testing.T) {
	content, err := FS.ReadFile("519_subsite_show_rate_change_hints.sql")
	require.NoError(t, err)

	sql := string(content)
	trimmed := strings.TrimSpace(sql)
	require.True(t, strings.HasPrefix(trimmed, "SET LOCAL lock_timeout = '5s';"), "migration must start with lock_timeout")
	require.Contains(t, sql, "ALTER TABLE subsites")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS show_rate_change_hints BOOLEAN NOT NULL DEFAULT TRUE;")
}
