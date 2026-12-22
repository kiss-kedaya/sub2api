package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGroupStrictMessagesValidationMigration(t *testing.T) {
	content, err := FS.ReadFile("513_group_strict_messages_validation.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	require.Contains(t, sql, "SET LOCAL lock_timeout = '5s';")
	require.Contains(t, sql, "ALTER TABLE groups ADD COLUMN IF NOT EXISTS strict_messages_validation BOOLEAN NOT NULL DEFAULT FALSE;")
	require.Contains(t, sql, "enqueue_group_auth_cache_invalidation")
	require.Contains(t, sql, "OLD.redact_upstream_errors IS NOT DISTINCT FROM NEW.redact_upstream_errors")
	require.Contains(t, sql, "OLD.strict_messages_validation IS NOT DISTINCT FROM NEW.strict_messages_validation")
}
