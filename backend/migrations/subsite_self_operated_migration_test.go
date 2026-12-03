package migrations

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSubsiteSelfOperatedMigrationsInvariants(t *testing.T) {
	txFiles := []string{
		"386_subsites_invite_rebate_config.sql",
		"387_subsite_user_invite_rates.sql",
		"388_user_affiliate_ledger_subsite_attribution.sql",
		"389_groups_subsite_self_operated.sql",
		"391_accounts_subsite_id.sql",
		"393_subsite_bonus_wallets_and_ledger.sql",
		"394_usage_logs_subsite_self_operated.sql",
		"395_batch_image_jobs_subsite_self_operated.sql",
		"396_media_billing_jobs_subsite_self_operated.sql",
		"397_subsite_commission_ledger_invite_rebate_types.sql",
		"401_channels_subsite_id.sql",
		"402_subsite_offline_clawbacks.sql",
		"404_channels_subsite_id_validate_fk.sql",
		"405_channels_subsite_id_reconcile.sql",
	}

	hotTables := []string{
		"users",
		"groups",
		"accounts",
		"api_keys",
		"usage_logs",
		"redeem_codes",
		"payment_orders",
		"batch_image_jobs",
		"media_billing_jobs",
		"billing_balance_settlements",
		"user_affiliate_ledger",
		"subsite_commission_ledger",
	}

	for _, name := range txFiles {
		raw, err := FS.ReadFile(name)
		require.NoError(t, err, "read %s", name)
		sqlText := string(raw)
		lower := strings.ToLower(sqlText)

		require.True(t, strings.HasPrefix(strings.TrimSpace(lower), "set local lock_timeout = '5s';"),
			"%s must start with SET LOCAL lock_timeout = '5s';", name)
		require.NotContains(t, lower, "concurrently", "%s is transactional and must not use CONCURRENTLY", name)

		touchedHot := make([]string, 0)
		for _, tbl := range hotTables {
			alterRe := regexp.MustCompile(`\balter\s+table\s+(?:if\s+exists\s+)?` + regexp.QuoteMeta(tbl) + `\b`)
			idxRe := regexp.MustCompile(`\bcreate\s+(?:unique\s+)?index\b[^;]*\bon\s+` + regexp.QuoteMeta(tbl) + `\b`)
			if alterRe.MatchString(lower) || idxRe.MatchString(lower) {
				touchedHot = append(touchedHot, tbl)
			}
		}
		require.LessOrEqual(t, len(touchedHot), 1, "%s must touch at most one hot table, found %v", name, touchedHot)
	}

	notxFiles := map[string]string{
		"390_groups_subsite_id_index_notx.sql":     "idx_groups_subsite_id",
		"392_accounts_subsite_id_index_notx.sql":   "idx_accounts_subsite_id",
		"403_channels_subsite_id_indexes_notx.sql": "idx_channels_subsite_id",
	}
	for name, idxName := range notxFiles {
		raw, err := FS.ReadFile(name)
		require.NoError(t, err, "read %s", name)
		lower := strings.ToLower(string(raw))
		require.Contains(t, lower, "create index concurrently if not exists "+idxName)
		require.NotContains(t, lower, "begin;")
		require.NotContains(t, lower, "commit;")
		require.NotContains(t, lower, "set local")
		for _, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "--") {
				require.NotContains(t, trimmed, ";", "%s comment must not contain ';'", name)
			}
		}
	}
}
