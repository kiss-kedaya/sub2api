package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSubsiteUserNotesMigration(t *testing.T) {
	content, err := FS.ReadFile("493_subsite_user_notes.sql")
	require.NoError(t, err)
	sql := strings.Join(strings.Fields(string(content)), " ")

	require.Contains(t, sql, "SET LOCAL lock_timeout = '5s';")
	require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS subsite_user_notes (")
	require.Contains(t, sql, "subsite_id BIGINT NOT NULL")
	require.Contains(t, sql, "user_id BIGINT NOT NULL")
	require.Contains(t, sql, "PRIMARY KEY (subsite_id, user_id)")
	require.Contains(t, sql, "GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE subsite_user_notes TO sub2api_app")
	require.NotContains(t, strings.ToLower(string(content)), "concurrent")
	require.NotContains(t, strings.ToUpper(sql), "ALTER TABLE")

	if violations := validateNewMigrations(FS, migrationGuardBaseline); len(violations) > 0 {
		t.Fatalf("migration guard violations:\n- %s", strings.Join(violations, "\n- "))
	}
}
