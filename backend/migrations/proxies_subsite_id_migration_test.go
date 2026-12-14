package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMigration482AddsProxiesSubsiteID(t *testing.T) {
	content, err := FS.ReadFile("482_proxies_subsite_id.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	require.True(t, strings.HasPrefix(sql, "SET LOCAL lock_timeout = '5s';"), "must start with lock_timeout guard")
	require.Contains(t, sql, "ALTER TABLE proxies ADD COLUMN IF NOT EXISTS subsite_id BIGINT REFERENCES subsites(id) ON DELETE RESTRICT;")
	require.Contains(t, sql, "IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'sub2api_app') THEN")
	require.Contains(t, sql, "GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE proxies TO sub2api_app;")
	require.Contains(t, sql, "GRANT USAGE, SELECT ON SEQUENCE proxies_id_seq TO sub2api_app;")
	require.NotContains(t, strings.ToUpper(sql), "CONCURRENTLY")
}

func TestMigration483AddsProxiesSubsiteActiveIndexNoTx(t *testing.T) {
	content, err := FS.ReadFile("483_proxies_subsite_id_index_notx.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	require.Contains(t, sql, "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_proxies_subsite_active")
	require.Contains(t, sql, "ON proxies (subsite_id, status, id DESC)")
	require.Contains(t, sql, "WHERE deleted_at IS NULL;")
	// *_notx.sql must only contain pure CONCURRENTLY DDL with no transaction control blocks.
	require.NotContains(t, strings.ToUpper(sql), "DO $$")
	require.NotContains(t, strings.ToUpper(sql), "BEGIN")
	require.NotContains(t, strings.ToUpper(sql), "COMMIT")
}
