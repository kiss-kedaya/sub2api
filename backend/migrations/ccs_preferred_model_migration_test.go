package migrations

import (
	"io/fs"
	"strings"
	"testing"
)

func TestMigrations514And515CCSPreferredModel(t *testing.T) {
	cases := []struct {
		name   string
		table  string
		column string
	}{
		{
			name:   "514_subsite_group_configs_ccs_preferred_model.sql",
			table:  "ALTER TABLE subsite_group_configs",
			column: "ADD COLUMN IF NOT EXISTS ccs_preferred_model VARCHAR(128) NOT NULL DEFAULT ''",
		},
		{
			name:   "515_groups_ccs_preferred_model.sql",
			table:  "ALTER TABLE groups",
			column: "ADD COLUMN IF NOT EXISTS ccs_preferred_model VARCHAR(128) NOT NULL DEFAULT ''",
		},
	}

	for _, tc := range cases {
		raw, err := fs.ReadFile(FS, tc.name)
		if err != nil {
			t.Fatalf("expected migration %s to exist in embedded FS: %v", tc.name, err)
		}
		content := string(raw)
		if !containsActiveLockTimeout(content) {
			t.Fatalf("migration %s must contain an active SET LOCAL lock_timeout statement", tc.name)
		}
		if !strings.Contains(content, tc.table) {
			t.Fatalf("migration %s must contain %q", tc.name, tc.table)
		}
		if !strings.Contains(content, tc.column) {
			t.Fatalf("migration %s must contain %q", tc.name, tc.column)
		}
	}

	if violations := validateNewMigrations(FS, migrationGuardBaseline); len(violations) > 0 {
		t.Fatalf("migration guard violations:\n- %s", strings.Join(violations, "\n- "))
	}
}
