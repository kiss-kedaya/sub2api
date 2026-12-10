package migrations

import (
	"io/fs"
	"strings"
	"testing"
)

func TestMigration465SubsiteUserMigrations(t *testing.T) {
	const name = "465_subsite_user_migrations.sql"

	raw, err := fs.ReadFile(FS, name)
	if err != nil {
		t.Fatalf("expected migration %s to exist in embedded FS: %v", name, err)
	}
	content := string(raw)
	upper := strings.ToUpper(content)

	if !containsActiveLockTimeout(content) {
		t.Fatalf("migration %s must contain an active SET LOCAL lock_timeout statement", name)
	}
	if !strings.HasPrefix(strings.TrimSpace(content), "SET LOCAL lock_timeout = '5s';") {
		t.Fatalf("migration %s must start with SET LOCAL lock_timeout = '5s';", name)
	}

	requiredSnippets := []string{
		"CREATE TABLE IF NOT EXISTS subsite_user_migration_batches",
		"CONSTRAINT uq_subsite_user_migration_batches_idem UNIQUE (subsite_id, idempotency_key)",
		"CREATE INDEX IF NOT EXISTS idx_subsite_user_migration_batches_subsite_created",
		"ON subsite_user_migration_batches (subsite_id, created_at DESC, id DESC)",
		"CREATE TABLE IF NOT EXISTS subsite_user_migration_items",
		"CONSTRAINT uq_subsite_user_migration_items_batch_user UNIQUE (batch_id, user_id)",
		"CREATE INDEX IF NOT EXISTS idx_subsite_user_migration_items_batch_status",
		"ON subsite_user_migration_items (batch_id, status, id ASC)",
		"CREATE INDEX IF NOT EXISTS idx_subsite_user_migration_items_user_id",
		"ON subsite_user_migration_items (user_id, id DESC)",
	}
	for _, snippet := range requiredSnippets {
		if !strings.Contains(content, snippet) {
			t.Fatalf("migration %s must contain %q", name, snippet)
		}
	}

	// Must only create the two new tables and never lock or mutate any existing hot tables.
	forbidden := []string{
		"ALTER TABLE",
		"DROP TABLE",
		"UPDATE ",
		"DELETE FROM",
		"TRUNCATE ",
	}
	for _, kw := range forbidden {
		if strings.Contains(upper, kw) {
			t.Fatalf("migration %s must not contain %q (no existing hot-table locks or mutations)", name, kw)
		}
	}

	if violations := validateNewMigrations(FS, migrationGuardBaseline); len(violations) > 0 {
		t.Fatalf("migration guard violations:\n- %s", strings.Join(violations, "\n- "))
	}
}

func TestMigration466SubsiteUserMigrationsGrants(t *testing.T) {
	const name = "466_subsite_user_migrations_grants.sql"

	raw, err := fs.ReadFile(FS, name)
	if err != nil {
		t.Fatalf("expected migration %s to exist in embedded FS: %v", name, err)
	}
	content := string(raw)

	if !containsActiveLockTimeout(content) {
		t.Fatalf("migration %s must contain an active SET LOCAL lock_timeout statement", name)
	}
	if !strings.HasPrefix(strings.TrimSpace(content), "SET LOCAL lock_timeout = '5s';") {
		t.Fatalf("migration %s must start with SET LOCAL lock_timeout = '5s';", name)
	}

	requiredSnippets := []string{
		"IF EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'sub2api_app')",
		"GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE %I.subsite_user_migration_batches TO sub2api_app",
		"GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE %I.subsite_user_migration_items TO sub2api_app",
		"GRANT USAGE, SELECT ON SEQUENCE %I.subsite_user_migration_batches_id_seq TO sub2api_app",
		"GRANT USAGE, SELECT ON SEQUENCE %I.subsite_user_migration_items_id_seq TO sub2api_app",
	}
	for _, snippet := range requiredSnippets {
		if !strings.Contains(content, snippet) {
			t.Fatalf("migration %s must contain %q", name, snippet)
		}
	}

	if violations := validateNewMigrations(FS, migrationGuardBaseline); len(violations) > 0 {
		t.Fatalf("migration guard violations:\n- %s", strings.Join(violations, "\n- "))
	}
}
