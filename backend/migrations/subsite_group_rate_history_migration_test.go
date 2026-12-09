package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSubsiteGroupRateHistoryMigration(t *testing.T) {
	content, err := FS.ReadFile("446_subsite_group_rate_history.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")

	require.Contains(t, sql, "SET LOCAL lock_timeout = '5s';")

	// Append-only tenant-isolated history table matching subsite_group_configs.rate_multiplier precision.
	require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS subsite_group_rate_history (")
	require.Contains(t, sql, "id BIGSERIAL PRIMARY KEY")
	require.Contains(t, sql, "subsite_id BIGINT NOT NULL")
	require.Contains(t, sql, "group_id BIGINT NOT NULL")
	require.Contains(t, sql, "old_rate NUMERIC(12, 6) NOT NULL")
	require.Contains(t, sql, "new_rate NUMERIC(12, 6) NOT NULL")
	require.Contains(t, sql, "changed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()")
	require.Contains(t, sql, "CREATE INDEX IF NOT EXISTS idx_subsite_group_rate_history_subsite_group_changed ON subsite_group_rate_history (subsite_id, group_id, changed_at DESC)")

	// Row trigger records published retail rate edits in the same transaction without leaking hidden draft floors.
	require.Contains(t, sql, "CREATE OR REPLACE FUNCTION record_subsite_group_rate_history()")
	require.Contains(t, sql, "SET search_path = pg_catalog, public")
	require.Contains(t, sql, "IF OLD.enabled IS TRUE AND NEW.enabled IS TRUE AND NEW.rate_multiplier IS DISTINCT FROM OLD.rate_multiplier THEN")
	require.Contains(t, sql, "INSERT INTO public.subsite_group_rate_history (subsite_id, group_id, old_rate, new_rate) VALUES (NEW.subsite_id, NEW.group_id, OLD.rate_multiplier, NEW.rate_multiplier)")
	require.Contains(t, sql, "DROP TRIGGER IF EXISTS trg_subsite_group_configs_rate_history ON subsite_group_configs")
	require.Contains(t, sql, "CREATE TRIGGER trg_subsite_group_configs_rate_history AFTER UPDATE OF rate_multiplier ON subsite_group_configs FOR EACH ROW WHEN (OLD.rate_multiplier IS DISTINCT FROM NEW.rate_multiplier) EXECUTE FUNCTION record_subsite_group_rate_history()")
	require.Contains(t, sql, "GRANT SELECT, INSERT ON TABLE public.subsite_group_rate_history TO sub2api_app;")
	require.Contains(t, sql, "GRANT USAGE, SELECT ON SEQUENCE public.subsite_group_rate_history_id_seq TO sub2api_app;")
}

func TestSubsiteGroupRateHistoryMigrationStaysAdditiveAndTransactional(t *testing.T) {
	content, err := FS.ReadFile("446_subsite_group_rate_history.sql")
	require.NoError(t, err)

	// The runner rejects non-transactional index builds anywhere in the file, comments included.
	require.NotContains(t, strings.ToLower(string(content)), "concurrent")

	var statements []string
	for _, line := range strings.Split(string(content), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" && !strings.HasPrefix(trimmed, "--") {
			statements = append(statements, trimmed)
		}
	}
	require.NotEmpty(t, statements)
	require.Equal(t, "SET LOCAL lock_timeout = '5s';", statements[0], "lock_timeout must be the first statement")

	lower := strings.ToLower(strings.Join(statements, " "))
	for _, forbidden := range []string{"drop table", "alter table", "truncate", "delete from", "update subsite_group_configs", "insert into subsite_group_configs"} {
		require.NotContains(t, lower, forbidden)
	}
	require.NotContains(t, lower, "foreign key")
	require.NotContains(t, lower, "references")

	// No backfill: rows exist only for changes made after the trigger exists.
	require.Equal(t, 1, strings.Count(lower, "insert into"), "only the trigger function inserts")
}
