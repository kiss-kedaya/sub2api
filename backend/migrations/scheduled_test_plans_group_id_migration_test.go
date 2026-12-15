package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestScheduledTestPlansGroupIDMigration(t *testing.T) {
	raw, err := FS.ReadFile("484_scheduled_test_plans_group_id.sql")
	require.NoError(t, err)
	lower := strings.ToLower(string(raw))

	require.True(t, strings.HasPrefix(strings.TrimSpace(lower), "set local lock_timeout = '5s';"))
	require.NotContains(t, lower, "concurrently")
	require.Contains(t, lower, "alter table scheduled_test_plans")
	require.Contains(t, lower, "add column if not exists group_id bigint references groups(id) on delete set null")
	require.Contains(t, lower, "grant select, insert, update, delete on table scheduled_test_plans to sub2api_app")
}
