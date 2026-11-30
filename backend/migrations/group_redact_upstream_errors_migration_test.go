package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGroupRedactUpstreamErrorsMigration(t *testing.T) {
	content, err := FS.ReadFile("372_group_redact_upstream_errors.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	require.Contains(t, sql, "SET LOCAL lock_timeout = '5s';")
	require.Contains(t, sql, "ALTER TABLE groups ADD COLUMN IF NOT EXISTS redact_upstream_errors BOOLEAN NOT NULL DEFAULT FALSE;")
	require.Contains(t, sql, "UPDATE groups SET redact_upstream_errors = TRUE WHERE platform = 'openai' AND redact_upstream_errors = FALSE;")
	require.Contains(t, sql, "enqueue_group_auth_cache_invalidation")
	require.Contains(t, sql, "OLD.redact_upstream_errors IS NOT DISTINCT FROM NEW.redact_upstream_errors")
}
