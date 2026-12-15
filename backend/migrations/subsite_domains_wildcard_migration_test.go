package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMigration485AddsSubsiteDomainsWildcardColumns(t *testing.T) {
	content, err := FS.ReadFile("485_subsite_domains_wildcard.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	require.True(t, strings.HasPrefix(sql, "SET LOCAL lock_timeout = '5s';"), "must start with lock_timeout guard")
	require.Contains(t, sql, "ALTER TABLE subsite_domains ADD COLUMN IF NOT EXISTS domain_type VARCHAR(24) NOT NULL DEFAULT 'custom' CHECK (domain_type IN ('custom', 'wildcard'))")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS wildcard_base_domain VARCHAR(253) NOT NULL DEFAULT ''")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS wildcard_prefix VARCHAR(63) NOT NULL DEFAULT ''")
	require.Contains(t, sql, "CREATE INDEX IF NOT EXISTS idx_subsite_domains_subsite_type_status ON subsite_domains (subsite_id, domain_type, status);")
	require.Contains(t, sql, "IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'sub2api_app') THEN")
	require.Contains(t, sql, "GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE subsite_domains TO sub2api_app;")
	require.Contains(t, sql, "GRANT USAGE, SELECT ON SEQUENCE subsite_domains_id_seq TO sub2api_app;")
	require.NotContains(t, strings.ToUpper(sql), "CONCURRENTLY")
}
