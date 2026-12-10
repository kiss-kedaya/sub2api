package migrations

import (
	"io/fs"
	"strings"
	"testing"
)

func TestMigration455SubsiteMainSiteAffPolicy(t *testing.T) {
	const name = "455_subsite_main_site_aff_policy.sql"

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
	if strings.Contains(content, "ALTER TABLE users") {
		t.Fatalf("migration %s must only touch subsites table", name)
	}
	if !strings.Contains(content, "ADD COLUMN IF NOT EXISTS main_site_aff_policy VARCHAR(32) NOT NULL DEFAULT 'keep_main_site'") {
		t.Fatalf("migration %s must add main_site_aff_policy VARCHAR(32) NOT NULL DEFAULT 'keep_main_site'", name)
	}
	if !strings.Contains(content, "'keep_main_site'") || !strings.Contains(content, "'auto_bind_subsite'") {
		t.Fatalf("migration %s must constrain main_site_aff_policy to keep_main_site/auto_bind_subsite", name)
	}
	if !strings.Contains(content, "NOT VALID") {
		t.Fatalf("migration %s must add CHECK constraint as NOT VALID", name)
	}
	if strings.Contains(content, "VALIDATE CONSTRAINT") {
		t.Fatalf("migration %s must NOT run VALIDATE CONSTRAINT in the same transaction as ADD COLUMN/ADD CONSTRAINT", name)
	}
	if violations := validateNewMigrations(FS, migrationGuardBaseline); len(violations) > 0 {
		t.Fatalf("migration guard violations:\n- %s", strings.Join(violations, "\n- "))
	}
}

func TestMigration457ValidateSubsiteMainSiteAffPolicy(t *testing.T) {
	const name = "457_validate_subsite_main_site_aff_policy.sql"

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
	if !strings.Contains(content, "VALIDATE CONSTRAINT chk_subsites_main_site_aff_policy") {
		t.Fatalf("migration %s must validate chk_subsites_main_site_aff_policy", name)
	}
	if strings.Contains(content, "ADD COLUMN") || strings.Contains(content, "ADD CONSTRAINT") {
		t.Fatalf("migration %s must only validate constraint in its own transaction", name)
	}
	if violations := validateNewMigrations(FS, migrationGuardBaseline); len(violations) > 0 {
		t.Fatalf("migration guard violations:\n- %s", strings.Join(violations, "\n- "))
	}
}

func TestMigration456UsersSubsiteBoundAt(t *testing.T) {
	const name = "456_users_subsite_bound_at.sql"

	raw, err := fs.ReadFile(FS, name)
	if err != nil {
		t.Fatalf("expected migration %s to exist in embedded FS: %v", name, err)
	}
	content := string(raw)

	if !containsActiveLockTimeout(content) {
		t.Fatalf("migration %s must contain an active SET LOCAL lock_timeout statement", name)
	}
	if !strings.Contains(content, "ALTER TABLE users") {
		t.Fatalf("migration %s must alter users table", name)
	}
	if strings.Contains(content, "ALTER TABLE subsites") {
		t.Fatalf("migration %s must only touch users table", name)
	}
	if !strings.Contains(content, "ADD COLUMN IF NOT EXISTS subsite_bound_at TIMESTAMPTZ") {
		t.Fatalf("migration %s must add subsite_bound_at TIMESTAMPTZ", name)
	}
	if !strings.Contains(content, "ADD COLUMN IF NOT EXISTS subsite_pre_migration_balance NUMERIC(20,8) NOT NULL DEFAULT 0") {
		t.Fatalf("migration %s must add subsite_pre_migration_balance NUMERIC(20,8) NOT NULL DEFAULT 0", name)
	}
	if violations := validateNewMigrations(FS, migrationGuardBaseline); len(violations) > 0 {
		t.Fatalf("migration guard violations:\n- %s", strings.Join(violations, "\n- "))
	}
}
