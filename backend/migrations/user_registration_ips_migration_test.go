package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUserRegistrationIPsMigration(t *testing.T) {
	content, err := FS.ReadFile("487_user_registration_ips.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	require.True(t, strings.HasPrefix(sql, "SET LOCAL lock_timeout = '5s';"), "migration must start with SET LOCAL lock_timeout = '5s';")
	require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS user_registration_ips")
	require.Contains(t, sql, "ip_key VARCHAR(64) NOT NULL")
	require.Contains(t, sql, "raw_ip VARCHAR(64) NOT NULL DEFAULT ''")
	require.Contains(t, sql, "user_id BIGINT NOT NULL UNIQUE,")
	require.NotContains(t, sql, "REFERENCES users", "migration must not acquire FK lock on hot users table")
	require.Contains(t, sql, "created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()")
	require.Contains(t, sql, "CREATE INDEX IF NOT EXISTS idx_user_registration_ips_ip_created ON user_registration_ips (ip_key, created_at DESC)")
}
