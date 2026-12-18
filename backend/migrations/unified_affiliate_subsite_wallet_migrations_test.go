package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUnifiedAffiliateSubsiteWalletMigrations496To507(t *testing.T) {
	txMigrations := []struct {
		file           string
		mustContain    []string
		mustNotContain []string
	}{
		{
			file: "496_user_affiliates_withdrawal_columns.sql",
			mustContain: []string{
				"ALTER TABLE user_affiliates",
				"aff_pending_withdrawal NUMERIC(20, 8) NOT NULL DEFAULT 0",
				"aff_total_withdrawn NUMERIC(20, 8) NOT NULL DEFAULT 0",
				"user_affiliates_aff_pending_withdrawal_nonneg",
				"user_affiliates_aff_total_withdrawn_nonneg",
				"NOT VALID",
			},
			mustNotContain: []string{"user_affiliate_ledger", "subsite_commission_ledger", "subsite_withdrawal_requests", "concurrently"},
		},
		{
			file: "497_user_affiliate_ledger_wallet_target.sql",
			mustContain: []string{
				"ALTER TABLE user_affiliate_ledger",
				"wallet_target VARCHAR(16) NOT NULL DEFAULT 'affiliate'",
				"wallet_subsite_id BIGINT NULL",
				"user_affiliate_ledger_wallet_target_check",
				"user_affiliate_ledger_wallet_target_subsite_check",
				"NOT VALID",
			},
			mustNotContain: []string{"references subsites", "user_affiliates", "subsite_commission_ledger", "concurrently"},
		},
		{
			file: "498_subsite_commission_ledger_affiliate_sources.sql",
			mustContain: []string{
				"subsite_commission_ledger_source_type_v2_check",
				"'main_site_invite_rebate'",
				"'subsite_invite_rebate'",
				"'affiliate_wallet_merge'",
				"'affiliate_rebate_reversal'",
				"NOT VALID",
				"DROP CONSTRAINT",
			},
			mustNotContain: []string{"user_affiliates", "user_affiliate_ledger", "concurrently"},
		},
		{
			file: "499_user_payout_accounts.sql",
			mustContain: []string{
				"CREATE TABLE IF NOT EXISTS user_payout_accounts (",
				"user_id BIGINT PRIMARY KEY",
				"INSERT INTO user_payout_accounts",
				"FROM subsite_payout_accounts spa",
				"ON CONFLICT (user_id) DO NOTHING",
				"GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE user_payout_accounts TO sub2api_app;",
			},
			mustNotContain: []string{"references users", "drop table", "concurrently"},
		},
		{
			file: "500_withdrawal_requests_affiliate_source.sql",
			mustContain: []string{
				"ALTER TABLE subsite_withdrawal_requests",
				"source_type VARCHAR(16) NOT NULL DEFAULT 'subsite'",
				"ALTER COLUMN subsite_id DROP NOT NULL",
				"subsite_withdrawal_requests_source_type_check",
				"subsite_withdrawal_requests_source_subsite_check",
				"NOT VALID",
			},
			mustNotContain: []string{"user_affiliates", "user_affiliate_ledger", "concurrently"},
		},
		{
			file: "501_validate_ual_wallet_target_constraints.sql",
			mustContain: []string{
				"ALTER TABLE user_affiliate_ledger VALIDATE CONSTRAINT user_affiliate_ledger_wallet_target_check;",
				"ALTER TABLE user_affiliate_ledger VALIDATE CONSTRAINT user_affiliate_ledger_wallet_target_subsite_check;",
			},
			mustNotContain: []string{"subsite_commission_ledger", "user_affiliates", "subsite_withdrawal_requests"},
		},
		{
			file: "502_validate_scl_source_type_constraint.sql",
			mustContain: []string{
				"ALTER TABLE subsite_commission_ledger VALIDATE CONSTRAINT subsite_commission_ledger_source_type_v2_check;",
			},
			mustNotContain: []string{"user_affiliate_ledger", "user_affiliates", "subsite_withdrawal_requests"},
		},
		{
			file: "503_validate_user_affiliates_withdrawal_constraints.sql",
			mustContain: []string{
				"ALTER TABLE user_affiliates VALIDATE CONSTRAINT user_affiliates_aff_pending_withdrawal_nonneg;",
				"ALTER TABLE user_affiliates VALIDATE CONSTRAINT user_affiliates_aff_total_withdrawn_nonneg;",
			},
			mustNotContain: []string{"subsite_withdrawal_requests", "user_affiliate_ledger", "subsite_commission_ledger"},
		},
		{
			file: "504_validate_withdrawal_requests_affiliate_constraints.sql",
			mustContain: []string{
				"ALTER TABLE subsite_withdrawal_requests VALIDATE CONSTRAINT subsite_withdrawal_requests_source_type_check;",
				"ALTER TABLE subsite_withdrawal_requests VALIDATE CONSTRAINT subsite_withdrawal_requests_source_subsite_check;",
			},
			mustNotContain: []string{"user_affiliates", "user_affiliate_ledger", "subsite_commission_ledger"},
		},
	}

	for _, tc := range txMigrations {
		t.Run(tc.file, func(t *testing.T) {
			content, err := FS.ReadFile(tc.file)
			require.NoError(t, err)
			sqlText := strings.Join(strings.Fields(string(content)), " ")
			require.True(t, strings.HasPrefix(sqlText, "SET LOCAL lock_timeout = '5s';"),
				"migration %s must start with SET LOCAL lock_timeout = '5s';", tc.file)
			for _, want := range tc.mustContain {
				require.Contains(t, sqlText, want)
			}
			lower := strings.ToLower(sqlText)
			for _, forbidden := range tc.mustNotContain {
				require.NotContains(t, lower, strings.ToLower(forbidden))
			}
		})
	}

	// Verify 498 adds v2 NOT VALID constraint strictly BEFORE dropping old constraints.
	content498, err := FS.ReadFile("498_subsite_commission_ledger_affiliate_sources.sql")
	require.NoError(t, err)
	text498 := string(content498)
	addIdx := strings.Index(text498, "ADD CONSTRAINT subsite_commission_ledger_source_type_v2_check")
	dropIdx := strings.Index(text498, "DROP CONSTRAINT")
	require.Greater(t, addIdx, 0)
	require.Greater(t, dropIdx, addIdx, "498 must add v2 NOT VALID constraint before dropping old constraint")

	notxMigrations := []struct {
		file        string
		stmtCount   int
		mustContain []string
	}{
		{
			file:      "505_ual_wallet_target_index_notx.sql",
			stmtCount: 1,
			mustContain: []string{
				"CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ual_affiliate_frozen_thaw",
				"ON user_affiliate_ledger (user_id, frozen_until)",
				"WHERE wallet_target = 'affiliate' AND frozen_until IS NOT NULL;",
			},
		},
		{
			file:      "506_scl_affiliate_frozen_index_notx.sql",
			stmtCount: 1,
			mustContain: []string{
				"CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_scl_subsite_affiliate_frozen",
				"ON subsite_commission_ledger (subsite_id, id)",
				"WHERE funding_scope = 'affiliate' AND status = 'frozen';",
			},
		},
		{
			file:      "507_swr_affiliate_indexes_notx.sql",
			stmtCount: 3,
			mustContain: []string{
				"CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_swr_affiliate_idempotency",
				"ON subsite_withdrawal_requests (owner_user_id, idempotency_key)",
				"WHERE source_type = 'affiliate' AND idempotency_key <> '';",
				"CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_swr_owner_source_created",
				"CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_swr_source_status_created",
			},
		},
	}

	for _, tc := range notxMigrations {
		t.Run(tc.file, func(t *testing.T) {
			content, err := FS.ReadFile(tc.file)
			require.NoError(t, err)
			sqlText := strings.Join(strings.Fields(string(content)), " ")
			upper := strings.ToUpper(sqlText)
			require.Equal(t, tc.stmtCount, strings.Count(sqlText, ";"))
			require.NotContains(t, upper, "BEGIN")
			require.NotContains(t, upper, "COMMIT")
			require.NotContains(t, upper, "SET LOCAL")
			for _, want := range tc.mustContain {
				require.Contains(t, sqlText, want)
			}
		})
	}
}
