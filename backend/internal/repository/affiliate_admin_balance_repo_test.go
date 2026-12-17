//go:build unit

package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func TestAffiliateRepo_AccrueAdminBalanceRebate_IdempotentAndSubsiteSplit(t *testing.T) {
	ctx := context.Background()

	t.Run("accrues main-site admin_balance rebate with idempotency claim and ledger audit row", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(adminBalanceRebateAdvisoryLockSQL)).
			WithArgs(int64(42)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO payment_audit_logs.*ON CONFLICT \(order_id, action\) DO NOTHING.*RETURNING id`).
			WithArgs("admin_balance:501", service.AdminBalanceRebateAuditActionApplied, sqlmock.AnyArg(), service.AdminBalanceRebateAuditActionSkipped).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9001)))
		mock.ExpectQuery(`SELECT user_id FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(7)))
		mock.ExpectExec(`UPDATE user_affiliates SET aff_frozen_quota = aff_frozen_quota \+ \$1, aff_history_quota = aff_history_quota \+ \$1, updated_at = NOW\(\) WHERE user_id = \$2`).
			WithArgs("10.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'accrue'.*make_interval.*RETURNING id`).
			WithArgs(int64(7), "10.00000000", int64(42), 72, "10.00000000", "0.00000000", nil, "0.00000000", "0.00000000").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(7001)))
		mock.ExpectExec(`UPDATE payment_audit_logs SET detail = \$1 WHERE id = \$2`).
			WithArgs(sqlmock.AnyArg(), int64(9001)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO payment_audit_logs.*ON CONFLICT \(order_id, action\) DO UPDATE SET detail = EXCLUDED\.detail`).
			WithArgs("aff_ledger:7001", service.AdminBalanceRebateAuditActionLedger, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		res, err := repo.AccrueAdminBalanceRebate(ctx, service.AffiliateAdminBalanceAccrualRepoInput{
			AdjustmentID:         501,
			SourceRefID:          "admin_balance:501",
			InviterID:            7,
			InviteeUserID:        42,
			Principal:            decimal.NewFromInt(100),
			PlatformAmount:       decimal.NewFromInt(10),
			OwnerExcessAmount:    decimal.Zero,
			EffectiveRatePercent: 10.0,
			BaselineRatePercent:  10.0,
			FreezeHours:          72,
		})
		require.NoError(t, err)
		require.InDelta(t, 10.0, res.TotalAccrued, 1e-9)
		require.InDelta(t, 10.0, res.PlatformAmount, 1e-9)
		require.Zero(t, res.OwnerExcessAmount)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("duplicate replay of same adjustmentID returns 0 without double accrual", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(adminBalanceRebateAdvisoryLockSQL)).
			WithArgs(int64(42)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO payment_audit_logs.*ON CONFLICT \(order_id, action\) DO NOTHING.*RETURNING id`).
			WithArgs("admin_balance:501", service.AdminBalanceRebateAuditActionApplied, sqlmock.AnyArg(), service.AdminBalanceRebateAuditActionSkipped).
			WillReturnRows(sqlmock.NewRows([]string{"id"})) // conflict -> 0 rows
		mock.ExpectCommit()

		res, err := repo.AccrueAdminBalanceRebate(ctx, service.AffiliateAdminBalanceAccrualRepoInput{
			AdjustmentID:   501,
			SourceRefID:    "admin_balance:501",
			InviterID:      7,
			InviteeUserID:  42,
			Principal:      decimal.NewFromInt(100),
			PlatformAmount: decimal.NewFromInt(10),
			FreezeHours:    72,
		})
		require.NoError(t, err)
		require.Zero(t, res.TotalAccrued)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestAffiliateRepo_ReverseAdminBalanceRebateDetailed_ProportionalWaterfallCapsAndIdempotency(t *testing.T) {
	ctx := context.Background()

	mustJSON := func(d adminBalanceRebateAuditDetail) string {
		b, err := json.Marshal(d)
		require.NoError(t, err)
		return string(b)
	}

	t.Run("partial clawback deducts proportional frozen rebate without clearing frozen_until", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		origDetail := mustJSON(adminBalanceRebateAuditDetail{
			AdjustmentID:            501,
			InviteeUserID:           42,
			InviterID:               7,
			AffiliateLedgerID:       7001,
			PrincipalAmount:         "100.00000000",
			RebateAmount:            "10.00000000",
			PlatformAmount:          "10.00000000",
			OwnerExcessAmount:       "0.00000000",
			OwnerCommissionDeducted: "0.00000000",
			OwnerBalanceDeducted:    "0.00000000",
			ReversedPrincipal:       "0.00000000",
			ReversedRebate:          "0.00000000",
			ReversedOwnerCommission: "0.00000000",
			ReversedOwnerBalance:    "0.00000000",
		})

		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(adminBalanceRebateAdvisoryLockSQL)).
			WithArgs(int64(42)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT 1 FROM payment_audit_logs WHERE order_id = \$1 AND action = \$2 LIMIT 1`).
			WithArgs("admin_balance_revoke:502", service.AdminBalanceRebateAuditActionReversed).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`(?s)SELECT id\s+FROM redeem_codes\s+WHERE used_by = \$1.*type = 'admin_balance'\s+AND value > 0`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(501)))
		mock.ExpectQuery(`(?s)SELECT id, order_id, detail\s+FROM payment_audit_logs\s+WHERE order_id = ANY\(\$1\)\s+AND action = \$2`).
			WithArgs(pq.Array([]string{"admin_balance:501"}), service.AdminBalanceRebateAuditActionApplied).
			WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "detail"}).AddRow(int64(9001), "admin_balance:501", origDetail))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(0.0, 10.0, 10.0))
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		mock.ExpectQuery(`(?s)SELECT id, \(frozen_until IS NOT NULL\)\s+FROM user_affiliate_ledger`).
			WithArgs(pq.Array([]int64{7001}), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "is_frozen"}).AddRow(int64(7001), true))
		mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 LIMIT 1`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(50.0))
		mock.ExpectExec(`(?s)UPDATE user_affiliates\s+SET aff_quota = \$2, aff_frozen_quota = \$3`).
			WithArgs(int64(7), "0.00000000", "6.00000000", "4.00000000").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE payment_audit_logs SET detail = \$1 WHERE id = \$2`).
			WithArgs(sqlmock.AnyArg(), int64(9001)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO payment_audit_logs.*ON CONFLICT \(order_id, action\) DO UPDATE SET detail = EXCLUDED\.detail`).
			WithArgs("aff_ledger:7001", service.AdminBalanceRebateAuditActionLedger, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Partial reversal -> frozen_until is NOT cleared!
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*RETURNING id`).
			WithArgs(int64(7), "-4.00000000", int64(42), 50.0, "0.00000000", "6.00000000", "6.00000000", nil, "0.00000000", "0.00000000").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(7002)))
		mock.ExpectExec(`(?s)INSERT INTO payment_audit_logs.*ON CONFLICT \(order_id, action\) DO UPDATE SET detail = EXCLUDED\.detail`).
			WithArgs("aff_ledger:7002", service.AdminBalanceRebateAuditActionReversalLedger, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO payment_audit_logs.*ON CONFLICT \(order_id, action\) DO NOTHING.*RETURNING id`).
			WithArgs("admin_balance_revoke:502", service.AdminBalanceRebateAuditActionReversed, sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9002)))
		mock.ExpectCommit()

		detail, err := repo.ReverseAdminBalanceRebateDetailed(ctx, 42, decimal.NewFromInt(40), 502)
		require.NoError(t, err)
		require.Equal(t, int64(7), detail.InviterID)
		require.InDelta(t, 4.0, detail.TotalReversed, 1e-9)
		require.InDelta(t, 4.0, detail.FrozenDeducted, 1e-9)
		require.Zero(t, detail.QuotaDeducted)
		require.Zero(t, detail.BalanceDeducted)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("over-clawback caps at historical net accrued, runs 4-tier waterfall into inviter balance, and scales subsite owner refund strictly by cash recovered", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		subID := int64(9)
		// Remaining principal = 60, remaining rebate = 10 (originally 100 -> 15 split: 10 plat + 5 excess = 3 comm + 2 bal; prior 40 -> 5 reversed with 1 comm + 0.5 bal refunded? Let's test clean full unreversed 100 -> 10 total: 6 plat + 4 excess = 2.4 comm + 1.6 bal).
		origDetail := mustJSON(adminBalanceRebateAuditDetail{
			AdjustmentID:            510,
			InviteeUserID:           42,
			InviterID:               7,
			AffiliateLedgerID:       7010,
			SubsiteID:               &subID,
			OwnerUserID:             99,
			PrincipalAmount:         "100.00000000",
			RebateAmount:            "10.00000000",
			PlatformAmount:          "6.00000000",
			OwnerExcessAmount:       "4.00000000",
			OwnerCommissionDeducted: "2.40000000",
			OwnerBalanceDeducted:    "1.60000000",
			ReversedPrincipal:       "0.00000000",
			ReversedRebate:          "0.00000000",
			ReversedOwnerCommission: "0.00000000",
			ReversedOwnerBalance:    "0.00000000",
		})
		// Request clawback of 250 (> 100 historical!) -> capped at 100 principal / 10.00 rebate.
		// Inviter has: ownFrozen=2 (accrue row is frozen, aff_frozen_quota=3), aff_quota=3, users.balance=1.50.
		// Waterfall for 10.00:
		//   (1) ownFrozenTake = 2.00 (wait: ownFrozenToClawback = 10, min(10, min(10, 3)) = 3.00! Let's set aff_frozen_quota=3 with row NOT frozen -> ownFrozen=0, avail=3, otherFrozen=3, balanceTake=4 from curBal=1.50 -> nextBal=-2.50!)
		//   Cash recovered = 3 (avail) + 3 (otherFrozen) + 1.50 (positive pre-deduction bal) = 7.50 -> scale = 0.75!
		//   Scaled owner comm refund = 2.40 * 0.75 = 1.80, owner bal refund = 1.60 * 0.75 = 1.20!
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(adminBalanceRebateAdvisoryLockSQL)).
			WithArgs(int64(42)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT 1 FROM payment_audit_logs WHERE order_id = \$1 AND action = \$2 LIMIT 1`).
			WithArgs("admin_balance_revoke:511", service.AdminBalanceRebateAuditActionReversed).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`(?s)SELECT id\s+FROM redeem_codes`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(510)))
		mock.ExpectQuery(`(?s)SELECT id, order_id, detail\s+FROM payment_audit_logs`).
			WithArgs(pq.Array([]string{"admin_balance:510"}), service.AdminBalanceRebateAuditActionApplied).
			WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "detail"}).AddRow(int64(9010), "admin_balance:510", origDetail))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(3.0, 3.0, 10.0))
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		mock.ExpectQuery(`(?s)SELECT id, \(frozen_until IS NOT NULL\)\s+FROM user_affiliate_ledger`).
			WithArgs(pq.Array([]int64{7010}), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "is_frozen"}).AddRow(int64(7010), false))
		// Lock subsite_wallets BEFORE users (canonical lock order!).
		mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
			WithArgs(int64(9)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(9)).
			WillReturnRows(sqlmock.NewRows([]string{"avail", "withdrawn", "debt"}).AddRow("10.00000000", "5.00000000", "0.00000000"))
		// Lock users in ascending ID order: 7 then 99.
		mock.ExpectQuery(`SELECT balance::text FROM users WHERE id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("1.50000000"))
		mock.ExpectQuery(`SELECT balance::text FROM users WHERE id = \$1 FOR UPDATE`).
			WithArgs(int64(99)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("20.00000000"))
		// Deduct 4.00 from inviter balance (1.50 -> -2.50).
		mock.ExpectQuery(`(?s)UPDATE users\s+SET balance = balance - \$1.*WHERE id = \$2\s+RETURNING balance::double precision`).
			WithArgs("4.00000000", int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(-2.5))
		// Refund scaled owner commission (1.80) and owner balance (1.20).
		mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET available_commission = \$1, total_withdrawn = \$2, debt_balance = \$3`).
			WithArgs("11.80000000", "3.20000000", "0.00000000", int64(9)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)UPDATE users\s+SET balance = balance \+ \$1.*WHERE id = \$2 AND deleted_at IS NULL\s+RETURNING balance::double precision`).
			WithArgs("1.20000000", int64(99)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(21.2))
		// Update inviter user_affiliates.
		mock.ExpectExec(`(?s)UPDATE user_affiliates\s+SET aff_quota = \$2, aff_frozen_quota = \$3`).
			WithArgs(int64(7), "0.00000000", "0.00000000", "10.00000000").
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Update accrual audit rows + clear frozen_until since full rebate reversed.
		mock.ExpectExec(`UPDATE payment_audit_logs SET detail = \$1 WHERE id = \$2`).
			WithArgs(sqlmock.AnyArg(), int64(9010)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO payment_audit_logs.*ON CONFLICT \(order_id, action\) DO UPDATE SET detail = EXCLUDED\.detail`).
			WithArgs("aff_ledger:7010", service.AdminBalanceRebateAuditActionLedger, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)UPDATE user_affiliate_ledger\s+SET frozen_until = NULL`).
			WithArgs(int64(7010), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Insert refund_reversal ledger + reversal ledger audit + subsite_commission_ledger.
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*RETURNING id`).
			WithArgs(int64(7), "-10.00000000", int64(42), -2.5, "0.00000000", "0.00000000", "0.00000000", int64(9), "-1.80000000", "-1.20000000").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(7011)))
		mock.ExpectExec(`(?s)INSERT INTO payment_audit_logs.*ON CONFLICT \(order_id, action\) DO UPDATE SET detail = EXCLUDED\.detail`).
			WithArgs("aff_ledger:7011", service.AdminBalanceRebateAuditActionReversalLedger, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(9), service.SubsiteLedgerSourceInviteRebateReversal, "aff:rev:admin_bal:511:ledger:7011", int64(7), "1.80000000", service.SubsiteLedgerStatusSettled, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO payment_audit_logs.*ON CONFLICT \(order_id, action\) DO NOTHING.*RETURNING id`).
			WithArgs("admin_balance_revoke:511", service.AdminBalanceRebateAuditActionReversed, sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9011)))
		mock.ExpectCommit()

		detail, err := repo.ReverseAdminBalanceRebateDetailed(ctx, 42, decimal.NewFromInt(250), 511)
		require.NoError(t, err)
		require.Equal(t, int64(7), detail.InviterID)
		require.Equal(t, int64(99), detail.OwnerUserID)
		require.InDelta(t, 10.0, detail.TotalReversed, 1e-9)
		require.InDelta(t, 3.0, detail.QuotaDeducted, 1e-9)
		require.InDelta(t, 3.0, detail.FrozenDeducted, 1e-9)
		require.InDelta(t, 4.0, detail.BalanceDeducted, 1e-9)
		require.InDelta(t, 1.8, detail.OwnerCommissionRefunded, 1e-9)
		require.InDelta(t, 1.2, detail.OwnerBalanceRefunded, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("duplicate replay of same revoke adjustmentID is idempotent (returns 0)", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(adminBalanceRebateAdvisoryLockSQL)).
			WithArgs(int64(42)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT 1 FROM payment_audit_logs WHERE order_id = \$1 AND action = \$2 LIMIT 1`).
			WithArgs("admin_balance_revoke:511", service.AdminBalanceRebateAuditActionReversed).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(1))
		mock.ExpectCommit()

		detail, err := repo.ReverseAdminBalanceRebateDetailed(ctx, 42, decimal.NewFromInt(100), 511)
		require.NoError(t, err)
		require.Zero(t, detail.TotalReversed)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestAffiliateRepo_SubsiteOwnerExternalCash_AdminBalanceInclusionAndExclusions(t *testing.T) {
	// 1. Verify exact PostgreSQL exclusion clauses in production SQL constant.
	normalizedSQL := strings.Join(strings.Fields(subsiteOwnerExternalRedeemAndAdminCashSQL), " ")
	require.Contains(t, normalizedSQL, "WHEN type = 'balance' AND value > 0 THEN value")
	require.Contains(t, normalizedSQL, "WHEN type = 'admin_balance' THEN value")
	require.Contains(t, normalizedSQL, "type IN ('balance', 'admin_balance')")
	for _, excludedPrefix := range []string{
		"crypto_deposit:%", "crypto:%", "payment:%", "payment_order:%",
		"invoice_fee:%", "invoice_fee_refund:%", "subsite:%", "refund:%",
	} {
		require.Contains(t, normalizedSQL, excludedPrefix)
	}

	// 2. Execute the exact SQL filter & CASE aggregation against a live SQLite table
	// (replacing PG's BTRIM/::text with SQLite TRIM/CAST) to prove net math & exclusions end-to-end.
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	_, err = db.Exec(`
CREATE TABLE redeem_codes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    code TEXT NULL,
    code_prefix TEXT NULL,
    type TEXT NOT NULL,
    value NUMERIC NOT NULL,
    status TEXT NOT NULL,
    used_by INTEGER NULL,
    subsite_id INTEGER NULL,
    source_ref TEXT NULL
)`)
	require.NoError(t, err)

	insertRow := func(code, prefix, typ string, val float64, status string, usedBy int64, subsiteID *int64, sourceRef string) {
		var subArg, srcArg any
		if subsiteID != nil {
			subArg = *subsiteID
		}
		if sourceRef != "" {
			srcArg = sourceRef
		}
		_, insErr := db.Exec(
			`INSERT INTO redeem_codes (code, code_prefix, type, value, status, used_by, subsite_id, source_ref) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			code, prefix, typ, val, status, usedBy, subArg, srcArg,
		)
		require.NoError(t, insErr)
	}

	sub7 := int64(7)
	// Eligible rows:
	insertRow("ADM1", "ADM1", "admin_balance", 500, "used", 10, nil, "")  // +500
	insertRow("ADM2", "ADM2", "admin_balance", -300, "used", 10, nil, "") // -300 -> net admin_balance = +200
	insertRow("BAL1", "BAL1", "balance", 50, "used", 10, nil, "")         // +50  -> total = +250
	// Excluded rows (must contribute 0):
	insertRow("INV1", "INV1", "admin_balance", 999, "used", 10, nil, "invoice_fee_refund:88")
	insertRow("INV2", "INV2", "admin_balance", 999, "used", 10, nil, "  INVOICE_FEE:12  ")
	insertRow("PAY1", "PAY1", "admin_balance", 999, "used", 10, nil, "payment:123")
	insertRow("PAY2", "PAY2", "admin_balance", 999, "used", 10, nil, "payment_order:456")
	insertRow("CRY1", "CRY1", "admin_balance", 999, "used", 10, nil, "crypto_deposit:tx1")
	insertRow("CRY2", "CRY2", "admin_balance", 999, "used", 10, nil, "crypto:tx2")
	insertRow("SUB1", "SUB1", "admin_balance", 999, "used", 10, nil, "subsite:7:fund:balance:r1")
	insertRow("REF1", "REF1", "admin_balance", 999, "used", 10, nil, "refund:run1:run1:user10")
	insertRow("PAY-9", "PAY-9", "admin_balance", 999, "used", 10, nil, "")
	insertRow("CRYPTO-9", "CRYPTO-9", "admin_balance", 999, "used", 10, nil, "")
	insertRow("SUBROW", "SUBROW", "admin_balance", 999, "used", 10, &sub7, "")
	insertRow("UNUSED", "UNUSED", "admin_balance", 999, "unused", 10, nil, "")
	insertRow("NEGBAL", "NEGBAL", "balance", -40, "used", 10, nil, "")
	insertRow("OTHER", "OTHER", "admin_balance", 999, "used", 11, nil, "")

	sqliteQuery := strings.ReplaceAll(subsiteOwnerExternalRedeemAndAdminCashSQL, "::text", "")
	sqliteQuery = strings.ReplaceAll(sqliteQuery, "BTRIM(", "TRIM(")
	sqliteQuery = strings.ReplaceAll(sqliteQuery, "$1", "?")

	var net float64
	require.NoError(t, db.QueryRow(sqliteQuery, int64(10)).Scan(&net))
	require.InDelta(t, 250.0, net, 1e-9)
}

func TestAffiliateRepo_Path2_OwnerAdminAdd500ThenSubtract300_EndToEndMath(t *testing.T) {
	ctx := context.Background()
	frozenAt := time.Now().UTC().Add(72 * time.Hour)

	t.Run("step 1: admin_balance +500 enables Lock #2 for $500 transfer earning $15 (3%)", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT inviter_id FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"inviter_id"}).AddRow(nil))
		mock.ExpectQuery(`(?s)SELECT 1\s+FROM subsites s`).
			WithArgs(int64(7), int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(1))
		mock.ExpectQuery(`SELECT 1 FROM subsite_owner_funding_rebates WHERE source_type = \$1 AND source_ref_id = \$2 LIMIT 1`).
			WithArgs("sub_user_transfer", "xfer-500").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		// Lock #2: payment_orders = 0, redeem+admin_balance = +500 -> ownerExtCash = 500!
		mock.ExpectQuery(`(?s)FROM payment_orders po`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes.*type IN \('balance', 'admin_balance'\)`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("500.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates\s+WHERE owner_user_id = \$1`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("0.00000000"))
		// Step 3b target headroom = 500
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("500.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes\s+WHERE subsite_id = \$1\s+AND used_by = \$2`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"redeem"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates\s+WHERE subsite_id = \$1\s+AND owner_user_id = \$2\s+AND target_user_id = \$3`).
			WithArgs(int64(7), int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("0.00000000"))
		mock.ExpectExec(`UPDATE user_affiliates SET aff_frozen_quota = aff_frozen_quota \+ \$1, aff_history_quota = aff_history_quota \+ \$1, updated_at = NOW\(\) WHERE user_id = \$2`).
			WithArgs("15.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'accrue'.*RETURNING id, frozen_until`).
			WithArgs(int64(10), "15.00000000", int64(101), 72, int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "frozen_until"}).AddRow(int64(8001), frozenAt))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_owner_funding_rebates.*RETURNING id`).
			WithArgs(int64(7), int64(10), int64(101), "sub_user_transfer", "xfer-500", "500.00000000", "3.0000", "15.00000000", int64(8001), frozenAt).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(901)))
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			SourceType: service.SubsiteOwnerRebateSourceSubUserTransfer, SourceRefID: "xfer-500",
			Principal: decimal.NewFromInt(500), RatePercent: 3.0, FreezeHours: 72,
		})
		require.NoError(t, err)
		require.True(t, res.Applied)
		require.InDelta(t, 500.0, res.RebatedPrincipal, 1e-9)
		require.InDelta(t, 15.0, res.RebateAmount, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("step 2: admin_balance -300 drops ownerExtCash to $200 and reclaims $300 * 3% = $9 (net $6)", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT 1 FROM payment_audit_logs WHERE order_id = \$1 AND action = \$2 LIMIT 1`).
			WithArgs("admin_balance_owner_revoke:9001", service.AdminBalanceOwnerRebateAuditActionReversed).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates\s+WHERE owner_user_id = \$1`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"already"}).AddRow("500.00000000"))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(0.0, 15.0, 15.0))
		// Recomputed ownerExtCash: payment = 0, net admin_balance = +500 - 300 = +200 -> excessPrincipal = 500 - 200 = 300!
		mock.ExpectQuery(`(?s)FROM payment_orders po`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes.*type IN \('balance', 'admin_balance'\)`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("200.00000000"))
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates sofr\s+LEFT JOIN user_affiliate_ledger ual.*ORDER BY sofr\.id DESC\s+FOR UPDATE OF sofr`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "subsite_id", "target_user_id", "principal_amount", "rebate_amount",
				"reversed_principal", "reversed_rebate", "affiliate_ledger_id", "is_still_frozen",
			}).AddRow(int64(901), int64(7), int64(101), "500.00000000", "15.00000000", "0.00000000", "0.00000000", int64(8001), true))
		// Partial reversal of row 901: reversed_principal = 300, reversed_rebate = 9 (frozen_until stays for remaining 6!).
		mock.ExpectExec(`(?s)UPDATE subsite_owner_funding_rebates\s+SET reversed_principal = \$1,\s+reversed_rebate = \$2`).
			WithArgs("300.00000000", "9.00000000", int64(901)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 LIMIT 1`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(200.0))
		mock.ExpectExec(`(?s)UPDATE user_affiliates\s+SET aff_quota = \$2,\s+aff_frozen_quota = \$3`).
			WithArgs(int64(10), "0.00000000", "6.00000000", "9.00000000").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'`).
			WithArgs(int64(10), "-9.00000000", int64(101), 200.0, "0.00000000", "6.00000000", "6.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`(?s)INSERT INTO payment_audit_logs.*ON CONFLICT \(order_id, action\) DO NOTHING.*RETURNING id`).
			WithArgs("admin_balance_owner_revoke:9001", service.AdminBalanceOwnerRebateAuditActionReversed, sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9901)))
		mock.ExpectCommit()

		detail, err := repo.ReverseSubsiteOwnerOfflineRebatesForOwnerCashDrop(ctx, 10, 9001)
		require.NoError(t, err)
		require.Equal(t, int64(10), detail.OwnerUserID)
		require.InDelta(t, 300.0, detail.ExcessPrincipal, 1e-9)
		require.InDelta(t, 300.0, detail.ReversedPrincipal, 1e-9)
		require.InDelta(t, 9.0, detail.TotalReversed, 1e-9)
		require.InDelta(t, 9.0, detail.FrozenDeducted, 1e-9)
		require.Zero(t, detail.QuotaDeducted)
		require.Zero(t, detail.BalanceDeducted)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("step 3: duplicate replay of admin_balance_owner_revoke:9001 returns 0", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT 1 FROM payment_audit_logs WHERE order_id = \$1 AND action = \$2 LIMIT 1`).
			WithArgs("admin_balance_owner_revoke:9001", service.AdminBalanceOwnerRebateAuditActionReversed).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(1))
		mock.ExpectCommit()

		detail, err := repo.ReverseSubsiteOwnerOfflineRebatesForOwnerCashDrop(ctx, 10, 9001)
		require.NoError(t, err)
		require.Zero(t, detail.TotalReversed)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("step 4: multi-rate LIFO unwind hits Tier-4 owner balance when quota already transferred", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT 1 FROM payment_audit_logs WHERE order_id = \$1 AND action = \$2 LIMIT 1`).
			WithArgs("admin_balance_owner_revoke:9002", service.AdminBalanceOwnerRebateAuditActionReversed).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		// Two rows: row 902 (newest, 200 @ 5% = 10), row 901 (older, 300 @ 3% = 9) -> alreadyRebated = 500.
		// Owner cash dropped to 100 -> excessPrincipal = 400 -> unwinds ALL 200 of row 902 ($10) + 200 of row 901 ($6) = $16!
		// Owner affiliate has avail=2, frozen=0 -> Tier-4 deducts $14 from owner users.balance!
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates\s+WHERE owner_user_id = \$1`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"already"}).AddRow("500.00000000"))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(2.0, 0.0, 19.0))
		mock.ExpectQuery(`(?s)FROM payment_orders po`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes.*type IN \('balance', 'admin_balance'\)`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("100.00000000"))
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates sofr\s+LEFT JOIN user_affiliate_ledger ual.*ORDER BY sofr\.id DESC\s+FOR UPDATE OF sofr`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "subsite_id", "target_user_id", "principal_amount", "rebate_amount",
				"reversed_principal", "reversed_rebate", "affiliate_ledger_id", "is_still_frozen",
			}).
				AddRow(int64(902), int64(7), int64(102), "200.00000000", "10.00000000", "0.00000000", "0.00000000", int64(8002), false).
				AddRow(int64(901), int64(7), int64(101), "300.00000000", "9.00000000", "0.00000000", "0.00000000", int64(8001), false))
		// Row 902 fully reversed -> clears frozen_until!
		mock.ExpectExec(`(?s)UPDATE subsite_owner_funding_rebates\s+SET reversed_principal = \$1,\s+reversed_rebate = \$2`).
			WithArgs("200.00000000", "10.00000000", int64(902)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)UPDATE user_affiliate_ledger\s+SET frozen_until = NULL`).
			WithArgs(int64(8002), int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Row 901 partially reversed (200 of 300 -> 6 of 9).
		mock.ExpectExec(`(?s)UPDATE subsite_owner_funding_rebates\s+SET reversed_principal = \$1,\s+reversed_rebate = \$2`).
			WithArgs("200.00000000", "6.00000000", int64(901)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Tier-4 deducts $14 from owner users.balance (10 -> -4).
		mock.ExpectQuery(`(?s)UPDATE users\s+SET balance = balance - \$1.*WHERE id = \$2 AND deleted_at IS NULL\s+RETURNING balance::double precision`).
			WithArgs("14.00000000", int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(-4.0))
		mock.ExpectExec(`(?s)UPDATE user_affiliates\s+SET aff_quota = \$2,\s+aff_frozen_quota = \$3`).
			WithArgs(int64(10), "0.00000000", "0.00000000", "16.00000000").
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Two refund_reversal ledger rows: target 102 (-10) and target 101 (-6).
		mock.ExpectExec(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'`).
			WithArgs(int64(10), "-10.00000000", int64(102), -4.0, "0.00000000", "0.00000000", "3.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'`).
			WithArgs(int64(10), "-6.00000000", int64(101), -4.0, "0.00000000", "0.00000000", "3.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`(?s)INSERT INTO payment_audit_logs.*ON CONFLICT \(order_id, action\) DO NOTHING.*RETURNING id`).
			WithArgs("admin_balance_owner_revoke:9002", service.AdminBalanceOwnerRebateAuditActionReversed, sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9902)))
		mock.ExpectCommit()

		detail, err := repo.ReverseSubsiteOwnerOfflineRebatesForOwnerCashDrop(ctx, 10, 9002)
		require.NoError(t, err)
		require.InDelta(t, 400.0, detail.ExcessPrincipal, 1e-9)
		require.InDelta(t, 400.0, detail.ReversedPrincipal, 1e-9)
		require.InDelta(t, 16.0, detail.TotalReversed, 1e-9)
		require.InDelta(t, 2.0, detail.QuotaDeducted, 1e-9)
		require.Zero(t, detail.FrozenDeducted)
		require.InDelta(t, 14.0, detail.BalanceDeducted, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("step 5: fast exit for non-owner with zero active offline rebates", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(55)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT 1 FROM payment_audit_logs WHERE order_id = \$1 AND action = \$2 LIMIT 1`).
			WithArgs("admin_balance_owner_revoke:9003", service.AdminBalanceOwnerRebateAuditActionReversed).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates\s+WHERE owner_user_id = \$1`).
			WithArgs(int64(55)).
			WillReturnRows(sqlmock.NewRows([]string{"already"}).AddRow("0.00000000"))
		mock.ExpectCommit()

		detail, err := repo.ReverseSubsiteOwnerOfflineRebatesForOwnerCashDrop(ctx, 55, 9003)
		require.NoError(t, err)
		require.Zero(t, detail.TotalReversed)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestAffiliateRepo_AdminBalanceRecordsAndThawSQLInvariants(t *testing.T) {
	// Records SQL exposes principal_amount and reversal status via indexed aff_ledger:<id> lookup.
	require.Contains(t, affiliateLedgerAdminAuditLateralJoinSQL, "pal.order_id = 'aff_ledger:' || ual.id::text")
	require.Contains(t, affiliateLedgerAdminAuditLateralJoinSQL, "ADMIN_BALANCE_REBATE_LEDGER")
	require.Contains(t, affiliateLedgerAdminAuditLateralJoinSQL, "ADMIN_BALANCE_REBATE_REVERSAL_LEDGER")
	require.Contains(t, affiliateLedgerPrincipalAmountExpr, "adm_pal.principal_amount")
	require.Contains(t, affiliateLedgerStatusExpr, "adm_pal.action = 'ADMIN_BALANCE_REBATE_LEDGER'")
	require.Contains(t, affiliateLedgerStatusExpr, "adm_pal.reversed_rebate")

	// Thaw, overview, and user summary SQL attribute admin_balance reversals per row so
	// clawed-back admin_balance rebates never block subsequent frozen accruals from thawing.
	for name, sqlText := range map[string]string{
		"overview":    affiliateUserOverviewSQL,
		"userSummary": userAffiliateRecordSummarySQL,
	} {
		normalized := strings.Join(strings.Fields(sqlText), " ")
		require.Contains(t, normalized, "ADMIN_BALANCE_REBATE_LEDGER", name)
		require.Contains(t, normalized, "ADMIN_BALANCE_REBATE_REVERSAL_LEDGER", name)
	}

	raw, err := os.ReadFile("affiliate_repo.go")
	require.NoError(t, err)
	content := strings.Join(strings.Fields(string(raw)), " ")
	require.Contains(t, content, "adm_matured AS")
	require.Contains(t, content, "adm_locked AS")
	require.Contains(t, content, "ADMIN_BALANCE_REBATE_REVERSAL_LEDGER")
}
