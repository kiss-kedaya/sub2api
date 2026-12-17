package migrations

import (
	"io/fs"
	"strings"
	"testing"
)

func TestMigration492GroupAutoPriorityByRate(t *testing.T) {
	const name = "492_group_auto_priority_by_rate.sql"

	raw, err := fs.ReadFile(FS, name)
	if err != nil {
		t.Fatalf("expected migration %s to exist in embedded FS: %v", name, err)
	}
	content := string(raw)

	if !containsActiveLockTimeout(content) {
		t.Fatalf("migration %s must contain an active SET LOCAL lock_timeout statement", name)
	}
	if !strings.Contains(content, "ALTER TABLE groups") {
		t.Fatalf("migration %s must alter groups table", name)
	}
	if !strings.Contains(content, "ADD COLUMN IF NOT EXISTS auto_priority_by_rate_enabled BOOLEAN NOT NULL DEFAULT FALSE;") {
		t.Fatalf("migration %s must add auto_priority_by_rate_enabled BOOLEAN NOT NULL DEFAULT FALSE column", name)
	}
	if violations := validateNewMigrations(FS, migrationGuardBaseline); len(violations) > 0 {
		t.Fatalf("migration guard violations:\n- %s", strings.Join(violations, "\n- "))
	}
}
