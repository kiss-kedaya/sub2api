package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSubsiteOwnerOfflineRebateMigration(t *testing.T) {
	content, err := FS.ReadFile("488_subsite_owner_offline_rebate.sql")
	require.NoError(t, err)

	sqlText := strings.Join(strings.Fields(string(content)), " ")
	require.True(t, strings.HasPrefix(sqlText, "SET LOCAL lock_timeout = '5s';"), "migration must start with SET LOCAL lock_timeout = '5s';")

	require.Contains(t, sqlText, "CREATE TABLE IF NOT EXISTS subsite_owner_funding_rebates (")
	require.Contains(t, sqlText, "source_type VARCHAR(32) NOT NULL CHECK (source_type IN ('redeem_code', 'sub_user_transfer'))")
	require.Contains(t, sqlText, "principal_amount NUMERIC(20, 8) NOT NULL CHECK (principal_amount > 0)")
	require.Contains(t, sqlText, "rebate_rate_percent NUMERIC(10, 4) NOT NULL CHECK (rebate_rate_percent > 0 AND rebate_rate_percent <= 100)")
	require.Contains(t, sqlText, "rebate_amount NUMERIC(20, 8) NOT NULL CHECK (rebate_amount > 0)")
	require.Contains(t, sqlText, "reversed_principal NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (reversed_principal >= 0 AND reversed_principal <= principal_amount)")
	require.Contains(t, sqlText, "reversed_rebate NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (reversed_rebate >= 0 AND reversed_rebate <= rebate_amount)")
	require.Contains(t, sqlText, "CREATE UNIQUE INDEX IF NOT EXISTS uq_subsite_owner_funding_rebates_source ON subsite_owner_funding_rebates (source_type, source_ref_id);")
	require.Contains(t, sqlText, "idx_subsite_owner_funding_rebates_owner")
	require.Contains(t, sqlText, "idx_subsite_owner_funding_rebates_subsite_target_active")
	require.Contains(t, sqlText, "idx_subsite_owner_funding_rebates_ledger")
	require.Contains(t, sqlText, "GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE subsite_owner_funding_rebates TO sub2api_app;")
	require.Contains(t, sqlText, "GRANT USAGE, SELECT ON SEQUENCE subsite_owner_funding_rebates_id_seq TO sub2api_app;")

	// Zero hot-table locks: never alter/reference hot tables or drop/truncate anything.
	lower := strings.ToLower(sqlText)
	for _, forbidden := range []string{"alter table", "references users", "references subsites", "references redeem_codes", "references user_affiliate_ledger", "drop table", "truncate", "concurrently"} {
		require.NotContains(t, lower, forbidden)
	}
}
