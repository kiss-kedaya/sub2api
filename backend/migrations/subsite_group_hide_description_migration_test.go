package migrations

import (
	"io/fs"
	"strings"
	"testing"
)

func TestMigration436SubsiteGroupHideDescription(t *testing.T) {
	const name = "436_subsite_group_hide_description.sql"

	raw, err := fs.ReadFile(FS, name)
	if err != nil {
		t.Fatalf("expected migration %s to exist in embedded FS: %v", name, err)
	}
	content := string(raw)

	if !containsActiveLockTimeout(content) {
		t.Fatalf("migration %s must contain an active SET LOCAL lock_timeout statement", name)
	}
	if !strings.Contains(content, "ALTER TABLE subsite_group_configs") {
		t.Fatalf("migration %s must alter subsite_group_configs table", name)
	}
	if !strings.Contains(content, "ADD COLUMN IF NOT EXISTS hide_description BOOLEAN NOT NULL DEFAULT FALSE") {
		t.Fatalf("migration %s must add hide_description BOOLEAN column with FALSE default", name)
	}
	if violations := validateNewMigrations(FS, migrationGuardBaseline); len(violations) > 0 {
		t.Fatalf("migration guard violations:\n- %s", strings.Join(violations, "\n- "))
	}
}
