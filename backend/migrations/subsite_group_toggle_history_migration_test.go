package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSubsiteGroupToggleHistoryMigration(t *testing.T) {
	content, err := FS.ReadFile("491_subsite_group_toggle_history.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")

	require.Contains(t, sql, "SET LOCAL lock_timeout = '5s';")

	// Append-only tenant-isolated history table for enabled transitions.
	require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS subsite_group_toggle_history (")
	require.Contains(t, sql, "id BIGSERIAL PRIMARY KEY")
	require.Contains(t, sql, "subsite_id BIGINT NOT NULL")
	require.Contains(t, sql, "group_id BIGINT NOT NULL")
	require.Contains(t, sql, "old_enabled BOOLEAN NOT NULL")
	require.Contains(t, sql, "new_enabled BOOLEAN NOT NULL")
	require.Contains(t, sql, "changed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()")
	require.Contains(t, sql, "CREATE INDEX IF NOT EXISTS idx_subsite_group_toggle_history_subsite_changed ON subsite_group_toggle_history (subsite_id, changed_at DESC, id DESC)")

	// Row trigger records publish/hide transitions in the same transaction.
	require.Contains(t, sql, "CREATE OR REPLACE FUNCTION record_subsite_group_toggle_history()")
	require.Contains(t, sql, "SET search_path = pg_catalog")
	require.Contains(t, sql, "IF TG_OP = 'INSERT' THEN")
	require.Contains(t, sql, "IF NEW.enabled IS TRUE THEN")
	require.Contains(t, sql, "IF OLD.enabled IS TRUE THEN")
	require.Contains(t, sql, "IF OLD.enabled IS DISTINCT FROM NEW.enabled THEN")
	require.Contains(t, sql, "VALUES ($1, $2, FALSE, TRUE)")
	require.Contains(t, sql, "VALUES ($1, $2, TRUE, FALSE)")
	require.Contains(t, sql, "VALUES ($1, $2, $3, $4)")
	require.Contains(t, sql, "TG_TABLE_SCHEMA")
	require.Contains(t, sql, "DROP TRIGGER IF EXISTS trg_subsite_group_configs_toggle_history ON subsite_group_configs")
	require.Contains(t, sql, "CREATE TRIGGER trg_subsite_group_configs_toggle_history AFTER INSERT OR UPDATE OF enabled OR DELETE ON subsite_group_configs FOR EACH ROW EXECUTE FUNCTION record_subsite_group_toggle_history()")
	require.Contains(t, sql, "GRANT SELECT, INSERT ON TABLE %I.subsite_group_toggle_history TO sub2api_app")
	require.Contains(t, sql, "GRANT USAGE, SELECT ON SEQUENCE %I.subsite_group_toggle_history_id_seq TO sub2api_app")

	if violations := validateNewMigrations(FS, migrationGuardBaseline); len(violations) > 0 {
		t.Fatalf("migration guard violations:\n- %s", strings.Join(violations, "\n- "))
	}
}

func TestSubsiteGroupToggleHistoryMigrationStaysAdditiveAndTransactional(t *testing.T) {
	content, err := FS.ReadFile("491_subsite_group_toggle_history.sql")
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
}
