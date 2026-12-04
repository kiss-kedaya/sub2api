package migrations

import (
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

const migrationGuardBaseline = 407

var (
	migrationPrefixRe = regexp.MustCompile(`^(\d+)`)
	lockTimeoutStmtRe = regexp.MustCompile(`(?i)\bSET\s+LOCAL\s+lock_timeout\b`)
)

// validateNewMigrations enforces two invariants for any SQL migration numbered > migrationGuardBaseline:
//  1. Its numeric prefix must be unique across all migrations > migrationGuardBaseline.
//  2. Non-*_notx.sql migrations must set a transaction-scoped lock_timeout (SET LOCAL lock_timeout)
//     to avoid blocking live production queries during blue-green upgrades.
func validateNewMigrations(fsys fs.FS, baseline int) []string {
	files, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return []string{fmt.Sprintf("glob *.sql: %v", err)}
	}
	sort.Strings(files)

	var violations []string
	seenPrefix := make(map[int]string)

	for _, name := range files {
		matches := migrationPrefixRe.FindStringSubmatch(name)
		if len(matches) < 2 {
			continue
		}
		num, err := strconv.Atoi(matches[1])
		if err != nil || num <= baseline {
			continue
		}

		if prev, dup := seenPrefix[num]; dup {
			violations = append(violations, fmt.Sprintf(
				"duplicate numeric migration prefix %d (> %d): %s conflicts with %s",
				num, baseline, name, prev,
			))
		} else {
			seenPrefix[num] = name
		}

		if strings.HasSuffix(strings.ToLower(name), "_notx.sql") {
			continue
		}

		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			violations = append(violations, fmt.Sprintf("read %s: %v", name, err))
			continue
		}
		if !containsActiveLockTimeout(string(raw)) {
			violations = append(violations, fmt.Sprintf(
				"transactional migration %s (> %d) must contain SET LOCAL lock_timeout",
				name, baseline,
			))
		}
	}

	return violations
}

// containsActiveLockTimeout strips SQL line comments (--) and block comments (/* ... */)
// before checking for SET LOCAL lock_timeout so commented-out lines do not satisfy the guard.
func containsActiveLockTimeout(sqlContent string) bool {
	var b strings.Builder
	b.Grow(len(sqlContent))

	inBlockComment := false
	inLineComment := false
	for i := 0; i < len(sqlContent); i++ {
		if inLineComment {
			if sqlContent[i] == '\n' {
				inLineComment = false
				b.WriteByte('\n')
			}
			continue
		}
		if inBlockComment {
			if sqlContent[i] == '*' && i+1 < len(sqlContent) && sqlContent[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}
		if sqlContent[i] == '-' && i+1 < len(sqlContent) && sqlContent[i+1] == '-' {
			inLineComment = true
			i++
			continue
		}
		if sqlContent[i] == '/' && i+1 < len(sqlContent) && sqlContent[i+1] == '*' {
			inBlockComment = true
			i++
			continue
		}
		b.WriteByte(sqlContent[i])
	}

	return lockTimeoutStmtRe.MatchString(b.String())
}

func TestNewMigrationsGuard(t *testing.T) {
	violations := validateNewMigrations(FS, migrationGuardBaseline)
	if len(violations) > 0 {
		t.Fatalf("migration guard violations:\n- %s", strings.Join(violations, "\n- "))
	}
}

func TestValidateNewMigrationsRules(t *testing.T) {
	t.Run("accepts valid transactional and notx migrations above baseline", func(t *testing.T) {
		mockFS := fstest.MapFS{
			"001_legacy.sql":           &fstest.MapFile{Data: []byte("CREATE TABLE legacy(id INT);")},
			"407_baseline_dup_a.sql":   &fstest.MapFile{Data: []byte("SELECT 1;")},
			"407_baseline_dup_b.sql":   &fstest.MapFile{Data: []byte("SELECT 1;")},
			"408_add_feature.sql":      &fstest.MapFile{Data: []byte("SET LOCAL lock_timeout = '5s';\nCREATE TABLE IF NOT EXISTS t(id INT);")},
			"409_add_feature_notx.sql": &fstest.MapFile{Data: []byte("CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_t ON t(id);")},
		}
		if got := validateNewMigrations(mockFS, migrationGuardBaseline); len(got) != 0 {
			t.Fatalf("expected no violations, got %v", got)
		}
	})

	t.Run("rejects duplicate numeric prefix above baseline", func(t *testing.T) {
		mockFS := fstest.MapFS{
			"408_first.sql":  &fstest.MapFile{Data: []byte("SET LOCAL lock_timeout = '5s';\nSELECT 1;")},
			"408_second.sql": &fstest.MapFile{Data: []byte("SET LOCAL lock_timeout = '5s';\nSELECT 2;")},
		}
		got := validateNewMigrations(mockFS, migrationGuardBaseline)
		if len(got) != 1 || !strings.Contains(got[0], "duplicate numeric migration prefix 408") {
			t.Fatalf("expected duplicate prefix violation, got %v", got)
		}
	})

	t.Run("rejects transactional migration missing SET LOCAL lock_timeout", func(t *testing.T) {
		mockFS := fstest.MapFS{
			"408_missing_timeout.sql": &fstest.MapFile{Data: []byte("-- SET LOCAL lock_timeout = '5s';\n/* SET LOCAL lock_timeout = '5s'; */\nALTER TABLE users ADD COLUMN IF NOT EXISTS x INT;")},
		}
		got := validateNewMigrations(mockFS, migrationGuardBaseline)
		if len(got) != 1 || !strings.Contains(got[0], "must contain SET LOCAL lock_timeout") {
			t.Fatalf("expected missing lock_timeout violation, got %v", got)
		}
	})
}
