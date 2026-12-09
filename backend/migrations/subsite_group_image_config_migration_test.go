package migrations

import (
	"io/fs"
	"strings"
	"testing"
)

func TestMigration445SubsiteGroupImageConfig(t *testing.T) {
	const name = "445_subsite_group_image_config.sql"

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
	if !strings.Contains(content, "ADD COLUMN IF NOT EXISTS allow_image_generation BOOLEAN") {
		t.Fatalf("migration %s must add nullable allow_image_generation BOOLEAN column", name)
	}
	if !strings.Contains(content, "ADD COLUMN IF NOT EXISTS image_rate_multiplier NUMERIC(12,6);") {
		t.Fatalf("migration %s must add nullable image_rate_multiplier NUMERIC(12,6) column without inline CHECK", name)
	}
	if !strings.Contains(content, "conname = 'chk_subsite_group_configs_image_rate_positive'") {
		t.Fatalf("migration %s must guard chk_subsite_group_configs_image_rate_positive creation with pg_constraint check", name)
	}
	if !strings.Contains(content, "ADD CONSTRAINT chk_subsite_group_configs_image_rate_positive") {
		t.Fatalf("migration %s must add named constraint chk_subsite_group_configs_image_rate_positive", name)
	}
	if !strings.Contains(content, "CHECK (image_rate_multiplier IS NULL OR image_rate_multiplier > 0) NOT VALID;") {
		t.Fatalf("migration %s must add CHECK constraint with NOT VALID to avoid table-scan lock during ADD CONSTRAINT", name)
	}
	if !strings.Contains(content, "VALIDATE CONSTRAINT chk_subsite_group_configs_image_rate_positive;") {
		t.Fatalf("migration %s must validate chk_subsite_group_configs_image_rate_positive in a separate VALIDATE CONSTRAINT step", name)
	}
	if violations := validateNewMigrations(FS, migrationGuardBaseline); len(violations) > 0 {
		t.Fatalf("migration guard violations:\n- %s", strings.Join(violations, "\n- "))
	}
}
