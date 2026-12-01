package migrations

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUpstreamChannelsSiteKindMigration(t *testing.T) {
	content, err := FS.ReadFile("385_upstream_channels_site_kind.sql")
	require.NoError(t, err)

	raw := string(content)
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	require.NotEmpty(t, lines)
	require.Equal(t, "SET LOCAL lock_timeout = '5s';", strings.TrimSpace(lines[0]),
		"first line must enforce 5s lock_timeout")

	// Strip SQL line comments before checking DDL statements.
	var nonCommentLines []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		nonCommentLines = append(nonCommentLines, trimmed)
	}
	sql := strings.Join(strings.Fields(strings.Join(nonCommentLines, " ")), " ")

	require.Contains(t, sql, "SET LOCAL lock_timeout = '5s';")
	require.Contains(t, sql, "ALTER TABLE upstream_channels")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS site_kind VARCHAR(20) NOT NULL DEFAULT 'sub2api' CHECK (site_kind IN ('sub2api', 'newapi'))")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS auth_user_id BIGINT NULL CHECK (auth_user_id IS NULL OR auth_user_id > 0)")

	// Single-table invariant: only upstream_channels may be altered or touched.
	tablePattern := regexp.MustCompile(`(?i)\b(?:ALTER|CREATE|DROP|TRUNCATE|UPDATE|DELETE\s+FROM|INSERT\s+INTO)\s+(?:TABLE\s+)?(?:IF\s+(?:NOT\s+)?EXISTS\s+)?([a-zA-Z_][a-zA-Z0-9_]*)`)
	matches := tablePattern.FindAllStringSubmatch(sql, -1)
	require.Len(t, matches, 1, "migration must alter only one table")
	require.Equal(t, "upstream_channels", strings.ToLower(matches[0][1]))
}
