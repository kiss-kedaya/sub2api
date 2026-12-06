package migrations

import (
	"io/fs"
	"strings"
	"testing"
)

func TestMigration430SubsitesGroupAutoSyncRule(t *testing.T) {
	const name = "430_subsites_group_auto_sync_rule.sql"

	raw, err := fs.ReadFile(FS, name)
	if err != nil {
		t.Fatalf("expected migration %s to exist in embedded FS: %v", name, err)
	}
	content := string(raw)

	if !containsActiveLockTimeout(content) {
		t.Fatalf("migration %s must contain an active SET LOCAL lock_timeout statement", name)
	}
	if !strings.Contains(content, "ALTER TABLE subsites") {
		t.Fatalf("migration %s must alter subsites table", name)
	}
	if !strings.Contains(content, "ADD COLUMN IF NOT EXISTS group_auto_sync_rule JSONB NOT NULL DEFAULT '{}'::jsonb") {
		t.Fatalf("migration %s must add group_auto_sync_rule JSONB column with '{}' default", name)
	}
	if violations := validateNewMigrations(FS, migrationGuardBaseline); len(violations) > 0 {
		t.Fatalf("migration guard violations:\n- %s", strings.Join(violations, "\n- "))
	}
}
