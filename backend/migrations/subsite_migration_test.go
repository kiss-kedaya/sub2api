package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSubsiteMigrationsInvariants(t *testing.T) {
	txFiles := []string{
		"356_subsite_core_tables.sql",
		"357_users_subsite_id.sql",
		"359_groups_subsite_distribution.sql",
		"360_announcements_subsite_id.sql",
		"361_payment_orders_subsite_id.sql",
		"362_support_tickets_subsite_id.sql",
		"363_redeem_codes_subsite_id.sql",
		"368_batch_image_jobs_subsite_rates.sql",
		"370_subsite_applications.sql",
		"371_subsite_security_configs.sql",
		"384_subsite_default_rebate_mode_hybrid.sql",
		"398_subsites_model_plaza_description.sql",
		"400_subsite_security_smtp_cloudflare.sql",
		"401_channels_subsite_id.sql",
		"402_subsite_offline_clawbacks.sql",
		"404_channels_subsite_id_validate_fk.sql",
		"405_channels_subsite_id_reconcile.sql",
		"412_users_balance_disabled.sql",
		"413_subsite_offline_clawbacks_forfeited_amount.sql",
		"414_subsite_disable_reclaims.sql",
	}

	for _, name := range txFiles {
		t.Run(name+"_lock_timeout_and_no_concurrently", func(t *testing.T) {
			raw, err := FS.ReadFile(name)
			require.NoError(t, err)
			sql := strings.Join(strings.Fields(string(raw)), " ")
			lockIdx := strings.Index(sql, "SET LOCAL lock_timeout = '5s';")
			require.NotEqual(t, -1, lockIdx, "%s must declare SET LOCAL lock_timeout = '5s';", name)
			require.NotContains(t, strings.ToUpper(sql), "CONCURRENTLY", "%s is transactional and must not use CONCURRENTLY", name)

			firstStmt := firstDDLOrDMLOffset(strings.ToUpper(sql))
			require.NotEqual(t, -1, firstStmt, "%s must contain DDL or DML", name)
			require.Less(t, lockIdx, firstStmt, "%s must set lock_timeout before DDL/DML", name)
		})
	}

	t.Run("356_core_tables", func(t *testing.T) {
		raw, err := FS.ReadFile("356_subsite_core_tables.sql")
		require.NoError(t, err)
		sql := strings.Join(strings.Fields(string(raw)), " ")
		for _, table := range []string{
			"CREATE TABLE IF NOT EXISTS subsites",
			"CREATE TABLE IF NOT EXISTS subsite_domains",
			"CREATE TABLE IF NOT EXISTS subsite_group_configs",
			"CREATE TABLE IF NOT EXISTS subsite_user_group_rates",
			"CREATE TABLE IF NOT EXISTS subsite_wallets",
			"CREATE TABLE IF NOT EXISTS subsite_commission_ledger",
			"CREATE TABLE IF NOT EXISTS subsite_usage_hourly",
			"CREATE TABLE IF NOT EXISTS subsite_usage_daily",
			"CREATE TABLE IF NOT EXISTS subsite_audit_logs",
		} {
			require.Contains(t, sql, table)
		}
		require.Contains(t, sql, "show_main_announcements BOOLEAN NOT NULL DEFAULT TRUE")
		require.Contains(t, sql, "auto_approve_domains BOOLEAN NOT NULL DEFAULT FALSE")
		require.Contains(t, sql, "DEFAULT 'spread_only'")
		require.Contains(t, sql, "DEFAULT 3.000000")
		require.Contains(t, sql, "DEFAULT 7")
		require.Contains(t, sql, "CONSTRAINT uq_subsite_commission_ledger_source UNIQUE (source_type, source_ref_id)")
		require.NotContains(t, strings.ToUpper(sql), "ALTER TABLE")
	})

	t.Run("357_users_subsite_id_and_immutability_trigger", func(t *testing.T) {
		raw, err := FS.ReadFile("357_users_subsite_id.sql")
		require.NoError(t, err)
		sql := strings.Join(strings.Fields(string(raw)), " ")
		require.Contains(t, sql, "ALTER TABLE users ADD COLUMN IF NOT EXISTS subsite_id BIGINT NULL REFERENCES subsites(id) ON DELETE RESTRICT;")
		require.Contains(t, sql, "prevent_user_subsite_reassignment")
		require.Contains(t, sql, "OLD.subsite_id IS NOT NULL AND NEW.subsite_id IS NOT NULL AND NEW.subsite_id <> OLD.subsite_id")
		require.Contains(t, sql, "CREATE TRIGGER trg_users_subsite_id_immutable")
		require.Equal(t, 1, strings.Count(strings.ToUpper(sql), "ALTER TABLE "))
	})

	notxIndexChecks := []struct {
		file     string
		expected string
	}{
		{
			file:     "358_users_subsite_id_index_notx.sql",
			expected: "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_users_subsite_id ON users (subsite_id) WHERE subsite_id IS NOT NULL;",
		},
		{
			file:     "364_announcements_subsite_id_index_notx.sql",
			expected: "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_announcements_subsite_id ON announcements (subsite_id) WHERE subsite_id IS NOT NULL;",
		},
		{
			file:     "365_payment_orders_subsite_id_index_notx.sql",
			expected: "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_payment_orders_subsite_id ON payment_orders (subsite_id) WHERE subsite_id IS NOT NULL;",
		},
		{
			file:     "366_support_tickets_subsite_id_index_notx.sql",
			expected: "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_support_tickets_subsite_id ON support_tickets (subsite_id) WHERE subsite_id IS NOT NULL;",
		},
		{
			file:     "367_redeem_codes_subsite_id_index_notx.sql",
			expected: "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_redeem_codes_subsite_id ON redeem_codes (subsite_id) WHERE subsite_id IS NOT NULL;",
		},
	}

	for _, tc := range notxIndexChecks {
		t.Run(tc.file+"_concurrent_notx", func(t *testing.T) {
			raw, err := FS.ReadFile(tc.file)
			require.NoError(t, err)
			sql := strings.Join(strings.Fields(string(raw)), " ")
			upper := strings.ToUpper(sql)
			require.Contains(t, sql, tc.expected)
			require.NotContains(t, upper, "SET LOCAL")
			require.NotContains(t, upper, "BEGIN")
			require.NotContains(t, upper, "COMMIT")
		})
	}

	singleTableChecks := []struct {
		file      string
		table     string
		fragments []string
		forbidIdx bool
	}{
		{
			file:  "359_groups_subsite_distribution.sql",
			table: "groups",
			fragments: []string{
				"ADD COLUMN IF NOT EXISTS subsite_distributable BOOLEAN NOT NULL DEFAULT FALSE;",
				"ADD COLUMN IF NOT EXISTS subsite_min_rate_multiplier NUMERIC(12,6) NULL CHECK (subsite_min_rate_multiplier IS NULL OR subsite_min_rate_multiplier > 0);",
			},
			forbidIdx: true,
		},
		{
			file:  "360_announcements_subsite_id.sql",
			table: "announcements",
			fragments: []string{
				"ADD COLUMN IF NOT EXISTS subsite_id BIGINT NULL REFERENCES subsites(id) ON DELETE CASCADE;",
				"ADD COLUMN IF NOT EXISTS show_on_subsites BOOLEAN NOT NULL DEFAULT FALSE;",
			},
			forbidIdx: true,
		},
		{
			file:  "361_payment_orders_subsite_id.sql",
			table: "payment_orders",
			fragments: []string{
				"ADD COLUMN IF NOT EXISTS subsite_id BIGINT NULL REFERENCES subsites(id) ON DELETE SET NULL;",
			},
			forbidIdx: true,
		},
		{
			file:  "362_support_tickets_subsite_id.sql",
			table: "support_tickets",
			fragments: []string{
				"ADD COLUMN IF NOT EXISTS subsite_id BIGINT NULL REFERENCES subsites(id) ON DELETE SET NULL;",
			},
			forbidIdx: true,
		},
		{
			file:  "363_redeem_codes_subsite_id.sql",
			table: "redeem_codes",
			fragments: []string{
				"ADD COLUMN IF NOT EXISTS subsite_id BIGINT NULL REFERENCES subsites(id) ON DELETE SET NULL;",
			},
			forbidIdx: true,
		},
		{
			file:  "368_batch_image_jobs_subsite_rates.sql",
			table: "batch_image_jobs",
			fragments: []string{
				"ADD COLUMN IF NOT EXISTS subsite_floor_rate NUMERIC(12,6) NULL;",
				"ADD COLUMN IF NOT EXISTS subsite_spread_eligible BOOLEAN NULL;",
			},
			forbidIdx: true,
		},
	}

	for _, tc := range singleTableChecks {
		t.Run(tc.file+"_single_table", func(t *testing.T) {
			raw, err := FS.ReadFile(tc.file)
			require.NoError(t, err)
			sql := strings.Join(strings.Fields(string(raw)), " ")
			for _, f := range tc.fragments {
				require.Contains(t, sql, f)
			}
			if tc.forbidIdx {
				require.NotContains(t, strings.ToUpper(sql), "CREATE INDEX", "%s must not create blocking indexes on hot tables", tc.file)
			}
			// Verify only the declared table is altered.
			otherTables := []string{"users", "groups", "announcements", "payment_orders", "support_tickets", "redeem_codes", "batch_image_jobs"}
			for _, other := range otherTables {
				if other == tc.table {
					continue
				}
				require.NotContains(t, strings.ToLower(sql), "alter table "+other+" ")
			}
		})
	}

	t.Run("370_subsite_applications", func(t *testing.T) {
		raw, err := FS.ReadFile("370_subsite_applications.sql")
		require.NoError(t, err)
		sql := strings.Join(strings.Fields(string(raw)), " ")
		require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS subsite_applications")
		require.Contains(t, sql, "CREATE UNIQUE INDEX IF NOT EXISTS uq_subsite_applications_pending_user ON subsite_applications (user_id) WHERE status = 'pending'")
		require.Contains(t, sql, "CREATE UNIQUE INDEX IF NOT EXISTS uq_subsite_applications_fee_ref ON subsite_applications (fee_ref_id) WHERE fee_ref_id IS NOT NULL")
		require.Contains(t, sql, "CREATE UNIQUE INDEX IF NOT EXISTS uq_subsite_applications_refund_ref ON subsite_applications (refund_ref_id) WHERE refund_ref_id IS NOT NULL")
		require.Contains(t, sql, "CREATE INDEX IF NOT EXISTS idx_subsite_applications_user_id ON subsite_applications (user_id, id DESC)")
		require.Contains(t, sql, "fee_refunded_at")
		require.Contains(t, sql, "fee_ref_id")
		require.Contains(t, sql, "refund_ref_id")
		require.Contains(t, sql, "reviewed_by")
		require.Contains(t, sql, "reviewed_at")
		require.Contains(t, sql, "review_note")
		require.NotContains(t, strings.ToUpper(sql), "ALTER TABLE")
	})

	t.Run("371_subsite_security_configs", func(t *testing.T) {
		raw, err := FS.ReadFile("371_subsite_security_configs.sql")
		require.NoError(t, err)
		sql := strings.Join(strings.Fields(string(raw)), " ")
		require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS subsite_security_configs")
		require.Contains(t, sql, "subsite_id BIGINT PRIMARY KEY REFERENCES subsites(id) ON DELETE CASCADE")
		require.Contains(t, sql, "captcha_provider VARCHAR(24) NOT NULL DEFAULT 'disabled'")
		require.Contains(t, sql, "captcha_public_json JSONB NOT NULL DEFAULT '{}'::jsonb")
		require.Contains(t, sql, "captcha_secrets_enc TEXT NOT NULL DEFAULT ''")
		require.Contains(t, sql, "oauth_configs_json JSONB NOT NULL DEFAULT '{}'::jsonb")
		require.Contains(t, sql, "oauth_secrets_enc TEXT NOT NULL DEFAULT ''")
		require.Contains(t, sql, "smtp_mode VARCHAR(24) NOT NULL DEFAULT 'inherit_platform'")
		require.Contains(t, sql, "smtp_password_enc TEXT NOT NULL DEFAULT ''")
		require.Contains(t, sql, "admin_disabled_captcha BOOLEAN NOT NULL DEFAULT FALSE")
		require.Contains(t, sql, "admin_disabled_oauth BOOLEAN NOT NULL DEFAULT FALSE")
		require.Contains(t, sql, "admin_disabled_smtp BOOLEAN NOT NULL DEFAULT FALSE")
		require.Contains(t, sql, "admin_reset_reason VARCHAR(500) NOT NULL DEFAULT ''")
		require.Contains(t, sql, "admin_updated_by BIGINT NULL REFERENCES users(id) ON DELETE SET NULL")
		require.NotContains(t, strings.ToUpper(sql), "ALTER TABLE")
	})

	t.Run("384_subsite_default_rebate_mode_hybrid", func(t *testing.T) {
		raw, err := FS.ReadFile("384_subsite_default_rebate_mode_hybrid.sql")
		require.NoError(t, err)
		sql := strings.Join(strings.Fields(string(raw)), " ")
		require.Contains(t, sql, "ALTER TABLE subsites ALTER COLUMN rebate_mode SET DEFAULT 'hybrid';")
		require.Equal(t, 1, strings.Count(strings.ToUpper(sql), "ALTER TABLE "))
	})

	t.Run("400_subsite_security_smtp_cloudflare", func(t *testing.T) {
		raw, err := FS.ReadFile("400_subsite_security_smtp_cloudflare.sql")
		require.NoError(t, err)
		sql := strings.Join(strings.Fields(string(raw)), " ")
		require.Contains(t, sql, "ALTER TABLE subsite_security_configs")
		require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS smtp_provider VARCHAR(24) NOT NULL DEFAULT 'smtp'")
		require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS smtp_cloudflare_account_id VARCHAR(64) NOT NULL DEFAULT ''")
		require.Equal(t, 1, strings.Count(strings.ToUpper(sql), "ALTER TABLE "))
	})

	t.Run("401_403_404_405_channels_subsite_id_split", func(t *testing.T) {
		raw401, err := FS.ReadFile("401_channels_subsite_id.sql")
		require.NoError(t, err)
		sql401 := strings.Join(strings.Fields(string(raw401)), " ")
		upper401 := strings.ToUpper(sql401)
		require.Contains(t, sql401, "ADD COLUMN IF NOT EXISTS subsite_id BIGINT NULL;")
		require.Contains(t, sql401, "ADD CONSTRAINT fk_channels_subsite_id FOREIGN KEY (subsite_id) REFERENCES subsites(id) ON DELETE RESTRICT NOT VALID;")
		require.NotContains(t, upper401, "DELETE FROM", "401 must not run cross-table reconciliation DML while holding ACCESS EXCLUSIVE on channels")
		require.NotContains(t, upper401, "UPDATE ", "401 must not run cross-table reconciliation DML while holding ACCESS EXCLUSIVE on channels")
		require.NotContains(t, upper401, "CREATE INDEX", "401 must not build blocking indexes")
		require.NotContains(t, upper401, "CREATE UNIQUE INDEX", "401 must not build blocking unique indexes")
		require.NotContains(t, upper401, "DROP INDEX", "401 must not drop indexes while holding ACCESS EXCLUSIVE")
		require.NotContains(t, upper401, "VALIDATE CONSTRAINT", "401 must defer FK validation to 404")

		raw403, err := FS.ReadFile("403_channels_subsite_id_indexes_notx.sql")
		require.NoError(t, err)
		sql403 := strings.Join(strings.Fields(string(raw403)), " ")
		upper403 := strings.ToUpper(sql403)
		require.Contains(t, sql403, "CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_channels_main_name_unique ON channels (name) WHERE subsite_id IS NULL;")
		require.Contains(t, sql403, "CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_channels_subsite_name_unique ON channels (subsite_id, name) WHERE subsite_id IS NOT NULL;")
		require.Contains(t, sql403, "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_channels_subsite_id ON channels (subsite_id) WHERE subsite_id IS NOT NULL;")
		require.Contains(t, sql403, "DROP INDEX CONCURRENTLY IF EXISTS idx_channels_name;")
		require.NotContains(t, upper403, "SET LOCAL")
		require.NotContains(t, upper403, "BEGIN")
		require.NotContains(t, upper403, "COMMIT")
		require.NotContains(t, upper403, "ALTER TABLE")

		raw404, err := FS.ReadFile("404_channels_subsite_id_validate_fk.sql")
		require.NoError(t, err)
		sql404 := strings.Join(strings.Fields(string(raw404)), " ")
		require.Contains(t, sql404, "SET LOCAL lock_timeout = '5s';")
		require.Contains(t, sql404, "ALTER TABLE channels VALIDATE CONSTRAINT fk_channels_subsite_id;")

		raw405, err := FS.ReadFile("405_channels_subsite_id_reconcile.sql")
		require.NoError(t, err)
		sql405 := strings.Join(strings.Fields(string(raw405)), " ")
		upper405 := strings.ToUpper(sql405)
		require.Contains(t, sql405, "SET LOCAL lock_timeout = '5s';")
		require.Contains(t, sql405, "DELETE FROM channel_groups cg USING channels c, groups g")
		require.Contains(t, sql405, "UPDATE channel_account_stats_pricing_rules r")
		require.NotContains(t, upper405, "ALTER TABLE")
		require.NotContains(t, upper405, "CONCURRENTLY")
	})

	t.Run("402_subsite_offline_clawbacks", func(t *testing.T) {
		raw, err := FS.ReadFile("402_subsite_offline_clawbacks.sql")
		require.NoError(t, err)
		sql := strings.Join(strings.Fields(string(raw)), " ")
		upper := strings.ToUpper(sql)
		require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS subsite_offline_clawbacks")
		require.Contains(t, sql, "CREATE UNIQUE INDEX IF NOT EXISTS uq_subsite_offline_clawbacks_subsite_idemp ON subsite_offline_clawbacks (subsite_id, idempotency_key)")
		require.Contains(t, sql, "CREATE INDEX IF NOT EXISTS idx_subsite_offline_clawbacks_subsite_user_channel ON subsite_offline_clawbacks (subsite_id, user_id, channel, created_at DESC)")
		require.NotContains(t, upper, "ALTER TABLE")
		for _, hot := range []string{"USERS", "PAYMENT_ORDERS", "REDEEM_CODES", "SUBSITE_COMMISSION_LEDGER"} {
			require.NotContains(t, upper, "ON "+hot+" ")
		}
	})

	t.Run("400_to_405_unique_numeric_prefixes", func(t *testing.T) {
		entries, err := FS.ReadDir(".")
		require.NoError(t, err)
		seen := make(map[string]string)
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasSuffix(name, ".sql") {
				continue
			}
			prefix, _, ok := strings.Cut(name, "_")
			if !ok || prefix < "400" || prefix > "499" {
				continue
			}
			if prev, dup := seen[prefix]; dup {
				t.Fatalf("duplicate migration prefix %s: %s and %s", prefix, prev, name)
			}
			seen[prefix] = name
		}
		require.Equal(t, "400_subsite_security_smtp_cloudflare.sql", seen["400"])
		require.Equal(t, "401_channels_subsite_id.sql", seen["401"])
		require.Equal(t, "402_subsite_offline_clawbacks.sql", seen["402"])
		require.Equal(t, "403_channels_subsite_id_indexes_notx.sql", seen["403"])
		require.Equal(t, "404_channels_subsite_id_validate_fk.sql", seen["404"])
		require.Equal(t, "405_channels_subsite_id_reconcile.sql", seen["405"])
		require.Equal(t, "412_users_balance_disabled.sql", seen["412"])
		require.Equal(t, "413_subsite_offline_clawbacks_forfeited_amount.sql", seen["413"])
		require.Equal(t, "414_subsite_disable_reclaims.sql", seen["414"])
	})

	t.Run("412_users_balance_disabled_single_table", func(t *testing.T) {
		raw, err := FS.ReadFile("412_users_balance_disabled.sql")
		require.NoError(t, err)
		sql := strings.Join(strings.Fields(string(raw)), " ")
		require.Contains(t, sql, "ALTER TABLE users ADD COLUMN IF NOT EXISTS balance_disabled BOOLEAN NOT NULL DEFAULT FALSE;")
		require.Contains(t, sql, "OLD.balance_disabled IS NOT DISTINCT FROM NEW.balance_disabled")
		require.Equal(t, 1, strings.Count(strings.ToUpper(sql), "ALTER TABLE "))
	})

	t.Run("413_subsite_offline_clawbacks_forfeited_amount_single_table", func(t *testing.T) {
		raw, err := FS.ReadFile("413_subsite_offline_clawbacks_forfeited_amount.sql")
		require.NoError(t, err)
		sql := strings.Join(strings.Fields(string(raw)), " ")
		require.Contains(t, sql, "ALTER TABLE subsite_offline_clawbacks ADD COLUMN IF NOT EXISTS forfeited_amount NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (forfeited_amount >= 0);")
		require.Equal(t, 1, strings.Count(strings.ToUpper(sql), "ALTER TABLE "))
	})

	t.Run("414_subsite_disable_reclaims", func(t *testing.T) {
		raw, err := FS.ReadFile("414_subsite_disable_reclaims.sql")
		require.NoError(t, err)
		sql := strings.Join(strings.Fields(string(raw)), " ")
		require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS subsite_disable_reclaims")
		require.Contains(t, sql, "CREATE UNIQUE INDEX IF NOT EXISTS uq_subsite_disable_reclaims_subsite_idemp ON subsite_disable_reclaims (subsite_id, idempotency_key)")
		require.NotContains(t, strings.ToUpper(sql), "ALTER TABLE")
	})
}

func firstDDLOrDMLOffset(upperSQL string) int {
	best := -1
	for _, kw := range []string{"CREATE TABLE", "ALTER TABLE", "CREATE INDEX", "CREATE UNIQUE INDEX", "DELETE FROM", "UPDATE "} {
		if idx := strings.Index(upperSQL, kw); idx != -1 && (best == -1 || idx < best) {
			best = idx
		}
	}
	return best
}
