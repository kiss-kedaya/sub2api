package migrations

import (
	"io/fs"
	"strings"
	"testing"
)

func TestMigration516DropSubsitesMaxMarkupRatioCheck(t *testing.T) {
	const name = "516_drop_subsites_max_markup_ratio_check.sql"

	raw, err := fs.ReadFile(FS, name)
	if err != nil {
		t.Fatalf("expected migration %s to exist in embedded FS: %v", name, err)
	}
	content := string(raw)

	if !containsActiveLockTimeout(content) {
		t.Fatalf("migration %s must contain an active SET LOCAL lock_timeout statement", name)
	}
	if !strings.Contains(content, "ALTER TABLE subsites DROP CONSTRAINT IF EXISTS") {
		t.Fatalf("migration %s must idempotently drop CHECK constraint on subsites", name)
	}
	if !strings.Contains(content, "max_markup_ratio") {
		t.Fatalf("migration %s must target max_markup_ratio CHECK constraint", name)
	}
	if violations := validateNewMigrations(FS, migrationGuardBaseline); len(violations) > 0 {
		t.Fatalf("migration guard violations:\n- %s", strings.Join(violations, "\n- "))
	}
}
