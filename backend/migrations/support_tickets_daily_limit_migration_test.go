package migrations

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMigrations489And490SupportTicketsDailyLimit(t *testing.T) {
	stripComments := func(raw []byte) string {
		cleaned := regexp.MustCompile(`(?m)--.*$`).ReplaceAllString(string(raw), "")
		return strings.Join(strings.Fields(cleaned), " ")
	}

	raw489, err := FS.ReadFile("489_support_tickets_user_day_index_notx.sql")
	require.NoError(t, err)
	stmt489 := stripComments(raw489)
	lower489 := strings.ToLower(stmt489)
	require.Contains(t, stmt489, "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_support_tickets_user_creation_day ON support_tickets (user_id, creation_day);")
	require.NotContains(t, lower489, "set local", "_notx migration must not contain SET LOCAL")
	require.NotContains(t, lower489, "drop constraint")

	raw490, err := FS.ReadFile("490_support_tickets_drop_user_day_unique.sql")
	require.NoError(t, err)
	stmt490 := stripComments(raw490)
	lower490 := strings.ToLower(stmt490)
	require.Contains(t, stmt490, "SET LOCAL lock_timeout = '5s';")
	require.Contains(t, stmt490, "ALTER TABLE support_tickets DROP CONSTRAINT IF EXISTS support_tickets_user_day_unique;")
	require.Less(t, strings.Index(stmt490, "SET LOCAL lock_timeout = '5s'"), strings.Index(stmt490, "ALTER TABLE support_tickets"))
	require.NotContains(t, lower490, "concurrently")

	entries, err := FS.ReadDir(".")
	require.NoError(t, err)
	idx488, idx489, idx490 := -1, -1, -1
	var with489, with490 []string
	for i, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, "489_") {
			with489 = append(with489, name)
		}
		if strings.HasPrefix(name, "490_") {
			with490 = append(with490, name)
		}
		switch name {
		case "488_subsite_owner_offline_rebate.sql":
			idx488 = i
		case "489_support_tickets_user_day_index_notx.sql":
			idx489 = i
		case "490_support_tickets_drop_user_day_unique.sql":
			idx490 = i
		}
	}
	require.Equal(t, []string{"489_support_tickets_user_day_index_notx.sql"}, with489)
	require.Equal(t, []string{"490_support_tickets_drop_user_day_unique.sql"}, with490)
	require.Greater(t, idx489, idx488)
	require.Greater(t, idx490, idx489)
}
