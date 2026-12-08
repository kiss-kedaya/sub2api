package migrations

import (
	"io/fs"
	"strings"
	"testing"
)

func TestMigrations437To439SubsiteWithdrawals(t *testing.T) {
	t.Run("437_subsite_withdrawals", func(t *testing.T) {
		const name = "437_subsite_withdrawals.sql"
		raw, err := fs.ReadFile(FS, name)
		if err != nil {
			t.Fatalf("expected migration %s to exist in embedded FS: %v", name, err)
		}
		content := string(raw)
		if !containsActiveLockTimeout(content) {
			t.Fatalf("migration %s must contain an active SET LOCAL lock_timeout statement", name)
		}
		for _, want := range []string{
			"CREATE TABLE IF NOT EXISTS subsite_payout_accounts",
			"CHECK (usdt_network IN ('', 'trc20', 'erc20', 'bep20', 'polygon', 'solana'))",
			"alipay_qr_data BYTEA NULL",
			"CREATE TABLE IF NOT EXISTS subsite_withdrawal_requests",
			"CHECK (payout_method IN ('usdt', 'alipay'))",
			"CHECK (status IN ('pending', 'approved', 'paid', 'rejected', 'cancelled'))",
			"snapshot_alipay_qr_data BYTEA NULL",
			"CREATE UNIQUE INDEX IF NOT EXISTS idx_subsite_withdrawal_requests_subsite_idempotency",
			"WHERE idempotency_key <> ''",
			"ON subsite_withdrawal_requests (subsite_id, created_at DESC, id DESC)",
			"ON subsite_withdrawal_requests (status, created_at DESC, id DESC)",
		} {
			if !strings.Contains(content, want) {
				t.Fatalf("migration %s missing expected clause %q", name, want)
			}
		}
	})

	t.Run("438_subsite_wallets_pending_withdrawal", func(t *testing.T) {
		const name = "438_subsite_wallets_pending_withdrawal.sql"
		raw, err := fs.ReadFile(FS, name)
		if err != nil {
			t.Fatalf("expected migration %s to exist in embedded FS: %v", name, err)
		}
		content := string(raw)
		if !containsActiveLockTimeout(content) {
			t.Fatalf("migration %s must contain an active SET LOCAL lock_timeout statement", name)
		}
		if !strings.Contains(content, "ALTER TABLE subsite_wallets") {
			t.Fatalf("migration %s must alter subsite_wallets", name)
		}
		if !strings.Contains(content, "ADD COLUMN IF NOT EXISTS pending_withdrawal NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (pending_withdrawal >= 0)") {
			t.Fatalf("migration %s must add pending_withdrawal column with >= 0 check", name)
		}
	})

	t.Run("439_subsite_commission_ledger_withdrawal_types", func(t *testing.T) {
		const name = "439_subsite_commission_ledger_withdrawal_types.sql"
		raw, err := fs.ReadFile(FS, name)
		if err != nil {
			t.Fatalf("expected migration %s to exist in embedded FS: %v", name, err)
		}
		content := string(raw)
		if !containsActiveLockTimeout(content) {
			t.Fatalf("migration %s must contain an active SET LOCAL lock_timeout statement", name)
		}
		for _, want := range []string{
			"subsite_commission_ledger_source_type_check",
			"'invite_rebate_excess'",
			"'invite_rebate_reversal'",
			"'withdrawal_request'",
			"'withdrawal_refund'",
		} {
			if !strings.Contains(content, want) {
				t.Fatalf("migration %s missing expected clause %q", name, want)
			}
		}
	})

	if violations := validateNewMigrations(FS, migrationGuardBaseline); len(violations) > 0 {
		t.Fatalf("migration guard violations:\n- %s", strings.Join(violations, "\n- "))
	}
}
