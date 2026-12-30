package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSubsiteDisplayPreferencesMigration(t *testing.T) {
	content, err := FS.ReadFile("521_subsite_display_preferences.sql")
	require.NoError(t, err)

	sql := string(content)
	trimmed := strings.TrimSpace(sql)
	require.True(t, strings.HasPrefix(trimmed, "SET LOCAL lock_timeout = '5s';"), "migration must start with lock_timeout")
	require.Contains(t, sql, "ALTER TABLE subsites")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS api_key_platform_order JSONB NOT NULL DEFAULT '[]'::jsonb")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS channel_status_group_order JSONB NOT NULL DEFAULT '[]'::jsonb")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS default_smart_routing_enabled BOOLEAN NOT NULL DEFAULT FALSE;")
}
