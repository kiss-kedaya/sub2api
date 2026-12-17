package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSubsiteOnlineBalanceClawbackMigration(t *testing.T) {
	const name = "494_subsite_online_balance_clawback.sql"
	content, err := FS.ReadFile(name)
	require.NoError(t, err)

	sqlText := strings.Join(strings.Fields(string(content)), " ")
	require.True(t, strings.HasPrefix(sqlText, "SET LOCAL lock_timeout = '5s';"), "migration must start with SET LOCAL lock_timeout = '5s';")

	require.Contains(t, sqlText, "ALTER TABLE subsites ADD COLUMN IF NOT EXISTS allow_online_balance_clawback BOOLEAN NOT NULL DEFAULT FALSE;")
	require.Contains(t, sqlText, "CREATE TABLE IF NOT EXISTS subsite_online_order_clawbacks (")
	require.Contains(t, sqlText, "clawback_id BIGINT NOT NULL REFERENCES subsite_offline_clawbacks(id) ON DELETE CASCADE")
	require.Contains(t, sqlText, "source_type VARCHAR(32) NOT NULL CHECK (source_type IN ('payment_order', 'crypto_deposit'))")
	require.Contains(t, sqlText, "amount NUMERIC(20, 8) NOT NULL CHECK (amount > 0)")
	require.Contains(t, sqlText, "rebate_reversed NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (rebate_reversed >= 0)")
	require.Contains(t, sqlText, "CREATE INDEX IF NOT EXISTS idx_subsite_online_order_clawbacks_source ON subsite_online_order_clawbacks (source_type, source_id);")
	require.Contains(t, sqlText, "CREATE INDEX IF NOT EXISTS idx_subsite_online_order_clawbacks_subsite_user ON subsite_online_order_clawbacks (subsite_id, user_id);")
	require.Contains(t, sqlText, "CREATE INDEX IF NOT EXISTS idx_subsite_online_order_clawbacks_clawback_id ON subsite_online_order_clawbacks (clawback_id);")
	require.Contains(t, sqlText, "GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE subsite_online_order_clawbacks TO sub2api_app;")
	require.Contains(t, sqlText, "GRANT USAGE, SELECT ON SEQUENCE subsite_online_order_clawbacks_id_seq TO sub2api_app;")

	// Must touch only the small subsites table and the new table; never alter hot tables or drop/truncate.
	lower := strings.ToLower(sqlText)
	require.Equal(t, 1, strings.Count(lower, "alter table"), "migration should only alter subsites")
	for _, forbidden := range []string{"alter table users", "alter table payment_orders", "alter table usage_logs", "drop table", "truncate", "concurrently"} {
		require.NotContains(t, lower, forbidden)
	}
}
