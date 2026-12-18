//go:build unit

package repository

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestComputeProtectedClawbackLimitsWithOnline_MathAndGuardrails(t *testing.T) {
	d := func(v string) decimal.Decimal { return decimal.RequireFromString(v) }

	t.Run("switch off (rawOnline=0) matches legacy computeProtectedClawbackLimits identically", func(t *testing.T) {
		w1, ref1, forf1, max1, prot1 := computeProtectedClawbackLimits(d("350"), d("20"), d("50"), d("100"), d("30"))
		w2, ref2, t1a, t1b, forf2, max2, prot2 := computeProtectedClawbackLimitsWithOnline(d("350"), d("20"), d("50"), d("0"), d("100"), d("30"), d("0"))
		require.True(t, w1.Equal(w2))
		require.True(t, ref1.Equal(ref2))
		require.True(t, t1a.Equal(ref1))
		require.True(t, t1b.IsZero())
		require.True(t, forf1.Equal(forf2))
		require.True(t, max1.Equal(max2))
		require.True(t, prot1.Equal(prot2))
	})

	t.Run("switch on unlocks Tier 1b while strictly preserving pre-migration and invoiced redeem protection", func(t *testing.T) {
		// bal=350, unsettled=10 (withdrawable=340), invoicedRedeem=40 (clawbackable=300),
		// preMigration=150 (protected=150), ownerNetFunded=50 (tier1a=50),
		// room = 300 - 50 - 150 = 100.
		// rawOnline=80 -> tier1b=80, maxRefundable=130, forfeitable=20, maxDeductible=150.
		w, ref, t1a, t1b, forf, maxDed, prot := computeProtectedClawbackLimitsWithOnline(
			d("350"), d("10"), d("50"), d("80"), d("150"), d("40"), d("0"),
		)
		require.True(t, w.Equal(d("340")))
		require.True(t, prot.Equal(d("150")))
		require.True(t, t1a.Equal(d("50")))
		require.True(t, t1b.Equal(d("80")))
		require.True(t, ref.Equal(d("130")))
		require.True(t, forf.Equal(d("20")))
		require.True(t, maxDed.Equal(d("150")))
	})

	t.Run("rawOnline exceeding remaining room is capped so pre-migration balance can NEVER be touched", func(t *testing.T) {
		// bal=220, preMigration=200, ownerNetFunded=0, rawOnline=100 -> room=20, tier1b=20, maxDeductible=20.
		_, ref, t1a, t1b, forf, maxDed, prot := computeProtectedClawbackLimitsWithOnline(
			d("220"), d("0"), d("0"), d("100"), d("200"), d("0"), d("0"),
		)
		require.True(t, prot.Equal(d("200")))
		require.True(t, t1a.IsZero())
		require.True(t, t1b.Equal(d("20")))
		require.True(t, ref.Equal(d("20")))
		require.True(t, forf.IsZero())
		require.True(t, maxDed.Equal(d("20")))
	})

	t.Run("Major #7: ineligibleProtected blocks fungible washing of invoiced online / admin_balance / promo / rebate transfers into Tier 1b", func(t *testing.T) {
		// User spent an old $100 uninvoiced online order (rawOnline=100), then received $100 via admin comp/rebate transfer/invoiced online order (ineligibleProtected=100).
		// bal=100, room=100, tier1bRoom=max(0, 100 - 100)=0 => tier1b=0, maxRefundable=0, forfeitable=100.
		_, ref, t1a, t1b, forf, maxDed, _ := computeProtectedClawbackLimitsWithOnline(
			d("100"), d("0"), d("0"), d("100"), d("0"), d("0"), d("100"),
		)
		require.True(t, t1a.IsZero())
		require.True(t, t1b.IsZero())
		require.True(t, ref.IsZero())
		require.True(t, forf.Equal(d("100")))
		require.True(t, maxDed.Equal(d("100")))

		// Legitimate excess above ineligibleProtected remains reclaimable:
		// bal=130, rawOnline=100, ineligibleProtected=30 => tier1bRoom=100, tier1b=100, forfeitable=30.
		_, ref2, _, t1b2, forf2, maxDed2, _ := computeProtectedClawbackLimitsWithOnline(
			d("130"), d("0"), d("0"), d("100"), d("0"), d("0"), d("30"),
		)
		require.True(t, t1b2.Equal(d("100")))
		require.True(t, ref2.Equal(d("100")))
		require.True(t, forf2.Equal(d("30")))
		require.True(t, maxDed2.Equal(d("130")))
	})
}

func TestSubsiteRepoOnlineClawback_Guardrail3_ExternalCashAndOwnerNetFundedSQL(t *testing.T) {
	// Lock #2 external cash SQL MUST NOT include subsite_offline_clawbacks or subsite_online_order_clawbacks
	// so online clawback credits returned to an owner can NEVER inflate external cash headroom for double-rebate farming.
	combinedExternalSQL := strings.ToLower(subsiteOwnerExternalPaymentCashSQL + " " + subsiteOwnerExternalRedeemAndAdminCashSQL)
	require.NotContains(t, combinedExternalSQL, "subsite_offline_clawbacks")
	require.NotContains(t, combinedExternalSQL, "subsite_online_order_clawbacks")
}

func TestSubsiteRepoOnlineClawback_PreviewWithSwitchEnabled(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
	ctx := context.Background()

	mock.ExpectQuery(`SELECT email, COALESCE\(username, ''\), role, status, balance_disabled, subsite_id, balance::text, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users`).
		WithArgs(int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"email", "username", "role", "status", "balance_disabled", "subsite_id", "balance", "pre_mig"}).
			AddRow("alice@sub7.test", "alice", "user", "active", false, int64(7), "100.00000000", "0.00000000"))
	mock.ExpectQuery(`SELECT balance::text\s+FROM subsite_bonus_wallets`).
		WithArgs(int64(7), int64(101)).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
		WithArgs(int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("20.00000000"))
	mock.ExpectQuery(`(?s)FROM redeem_codes`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"uninvoiced", "invoiced"}).AddRow("0.00000000", "0.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks c`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
	mock.ExpectQuery(`SELECT debt_balance::text\s+FROM subsite_wallets`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("5.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"allow_online_balance_clawback"}).AddRow(true))

	// Guardrail 1 SQL assertions: excludes active invoices (iro.active = TRUE) & non-credited/provisional/revoked linked deposits.
	mock.ExpectQuery(`(?s)FROM payment_orders po\s+WHERE po\.subsite_id = \$1\s+AND po\.user_id = \$2\s+AND po\.order_type = 'balance'\s+AND po\.status IN \('COMPLETED', 'PARTIALLY_REFUNDED'\)\s+AND NOT EXISTS \(\s*SELECT 1\s+FROM invoice_request_orders iro.*iro\.active = TRUE.*ir\.status NOT IN \('REJECTED', 'CANCELLED'\)\s*\)\s+AND NOT EXISTS \(\s*SELECT 1\s+FROM deposit_transactions d.*d\.provisional = TRUE\)\s*\)\s+ORDER BY po\.id ASC`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "refund_amount", "prior_cb"}).
			// Order 501: $60 paid, $10 refunded, $10 previously clawed back => $40 remaining
			AddRow(int64(501), "60.00000000", "10.00000000", "10.00000000"))
	// Critical #1 refund audit safety lookup
	mock.ExpectQuery(`(?s)FROM payment_audit_logs\s+WHERE order_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]string{"501"})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail"}))

	// Guardrail 1 standalone crypto deposit SQL: order_id IS NULL, credited, non-provisional, unrevoked, valuation unit guard, tx_hash anti-double-count, subsite_bound_at cutoff.
	mock.ExpectQuery(`(?s)FROM deposit_transactions d\s+WHERE d\.order_id IS NULL\s+AND d\.status = 'credited'\s+AND d\.provisional = FALSE\s+AND d\.revoked_at IS NULL\s+AND \(COALESCE\(d\.native_price_usd, 0\) > 0 OR UPPER\(COALESCE\(d\.token, ''\)\) IN \('USDT', 'USDC'\)\)\s+AND NOT EXISTS \(\s*SELECT 1\s+FROM payment_orders po.*po\.payment_type = 'crypto'.*po\.payment_trade_no.*d\.tx_hash.*u\.subsite_bound_at IS NULL OR COALESCE\(d\.credited_at, d\.created_at\) >= u\.subsite_bound_at`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "prior_cb"}).
			// Standalone USDT deposit 801: $15 remaining
			AddRow(int64(801), "15.00000000", "0.00000000"))

	// Major #7 fungible balance ineligible protection floor
	mock.ExpectQuery(`(?s)FROM users u\s+WHERE u\.id = \$2`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"inv_online", "admin_net", "main_redeem", "rebate_xfer"}).
			AddRow("0.00000000", "0.00000000", "0.00000000", "0.00000000"))

	got, err := repo.GetSubsiteUserClawbackPreview(ctx, 7, 10, 101)
	require.NoError(t, err)
	require.True(t, got.AllowOnlineBalanceClawback)
	require.InDelta(t, 20.0, got.OwnerNetFunded, 1e-9)
	require.InDelta(t, 55.0, got.OnlineReclaimableBalance, 1e-9)
	require.InDelta(t, 75.0, got.MaxRefundableClawback, 1e-9)
	require.InDelta(t, 25.0, got.ForfeitableBalance, 1e-9)
	require.InDelta(t, 100.0, got.MaxBalanceClawback, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepoOnlineClawback_BalanceAtomic_Tier1aTier1bTier2AndRebateReversal(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
	ctx := context.Background()

	// Scenario:
	//   User 101 (subsite 7, owner 10) has balance=$100, ownerNetFunded=$20 (Tier 1a),
	//   payment_order #501 ($100 order, $70 already refunded/clawed -> $30 remaining; accrued $10 invite rebate to inviter 55,
	//   of which $4 was owner commission excess & $2 was owner balance excess),
	//   standalone crypto_deposit #801 ($20 remaining).
	//   Owner debt_balance = $5.
	//   Owner requests clawback of $80:
	//     - Tier 1a = $20
	//     - Tier 1b = $50 ($30 from order #501 + $20 from crypto_deposit #801)
	//     - refundable = $70 -> debt_offset = $5, owner_refunded = $65
	//     - Tier 2 (forfeited) = $10 (NEVER sent to owner)
	//     - Order #501 cumulative reversed ratio = (0 + 70 + 30) / 100 = 1.0 (already reversed $7 -> delta $3)
	//       inviter 55 has avail=$1, frozen=$1 (order frozen=$10 already rev $7 -> $3 rem), balance take=$1
	//       subsite owner excess refund: comm = $4 * (10 - 7) / 10 = $1.20, bal = $2 * (10 - 7) / 10 = $0.60
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"allow_online_balance_clawback"}).AddRow(true))
	// Pre-lock inviter discovery (indexed lookups only)
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT inviter_id FROM user_affiliates WHERE user_id = $1`)).
		WithArgs(int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"inviter_id"}).AddRow(int64(55)))
	mock.ExpectQuery(`(?s)SELECT DISTINCT l\.user_id, l\.wallet_subsite_id\s+FROM user_affiliate_ledger l\s+JOIN payment_orders po ON po\.id = l\.source_order_id`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "wallet_subsite_id"}).AddRow(int64(55), nil))

	// Advisory lock on owner
	mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
		WithArgs(int64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	// Authoritative re-check of allow_online_balance_clawback under advisory lock
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"allow_online_balance_clawback"}).AddRow(true))

	// L1: subsites(SHARE) for active/suspended owners among [10, 55]
	mock.ExpectQuery(`(?s)SELECT id, owner_user_id, status\s+FROM subsites\s+WHERE owner_user_id = ANY\(\$1\)\s+AND status IN \('active', 'suspended', 'pending'\)\s+ORDER BY id ASC\s+FOR SHARE`).
		WithArgs(pq.Array([]int64{10, 55})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "owner_user_id", "status"}).AddRow(int64(7), int64(10), "active"))

	// L2: user_affiliates(ASC: [10, 55]) FOR UPDATE
	mock.ExpectQuery(`(?s)SELECT user_id, aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision\s+FROM user_affiliates\s+WHERE user_id = ANY\(\$1\)\s+ORDER BY user_id ASC\s+FOR UPDATE`).
		WithArgs(pq.Array([]int64{10, 55})).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "aff_quota", "aff_frozen_quota", "aff_history_quota"}).
			AddRow(int64(55), 1.0, 1.0, 10.0))

	// L3: prelock frozen affiliate commission ledger rows BEFORE L4 subsite_wallets
	mock.ExpectQuery(`(?s)SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'\s+ORDER BY id ASC\s+FOR UPDATE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	// Lock 1: subsite_wallets
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("5.00000000"))

	// Lock 2: users(ASC: [10, 55, 101]) FOR UPDATE (Minor #8: no deleted_at filter in WHERE, scans deleted_at)
	mock.ExpectQuery(`(?s)SELECT id, balance::text, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text, deleted_at\s+FROM users\s+WHERE id = ANY\(\$1\)\s+ORDER BY id ASC\s+FOR UPDATE`).
		WithArgs(pq.Array([]int64{10, 55, 101})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig", "deleted_at"}).
			AddRow(int64(10), "50.00000000", nil, "user", "0.00000000", nil).
			AddRow(int64(55), "25.00000000", int64(7), "user", "0.00000000", nil).
			AddRow(int64(101), "100.00000000", int64(7), "user", "0.00000000", nil))

	// Idempotency + async/provisional + limits
	mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
		WithArgs(int64(7), "k-online-full-1").WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
		WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
	mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
		WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("20.00000000"))
	mock.ExpectQuery(`(?s)FROM redeem_codes`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"uninvoiced", "invoiced"}).AddRow("0.00000000", "0.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks c`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))

	// Lock 3: payment_orders FOR UPDATE OF po + refund audit safety check + deposit_transactions FOR UPDATE OF d + Major #7 ineligible floor
	mock.ExpectQuery(`(?s)FROM payment_orders po.*ORDER BY po\.id ASC FOR UPDATE OF po`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "refund_amount", "prior_cb"}).
			AddRow(int64(501), "100.00000000", "50.00000000", "20.00000000"))
	mock.ExpectQuery(`(?s)FROM payment_audit_logs\s+WHERE order_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]string{"501"})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail"}))
	mock.ExpectQuery(`(?s)FROM deposit_transactions d.*ORDER BY d\.id ASC FOR UPDATE OF d`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "prior_cb"}).
			AddRow(int64(801), "20.00000000", "0.00000000"))
	mock.ExpectQuery(`(?s)FROM users u\s+WHERE u\.id = \$2`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"inv_online", "admin_net", "main_redeem", "rebate_xfer"}).
			AddRow("0.00000000", "0.00000000", "0.00000000", "0.00000000"))

	// Balance updates: target -80, debt -5, owner +65
	mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1, updated_at = NOW\(\)`).
		WithArgs("80.00000000", int64(101), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE subsite_wallets\s+SET debt_balance = debt_balance - \$1, updated_at = NOW\(\)`).
		WithArgs("5.00000000", int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1, updated_at = NOW\(\)`).
		WithArgs("65.00000000", int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))

	// Insert subsite_offline_clawbacks RETURNING id (id=999)
	mock.ExpectQuery(`(?s)INSERT INTO subsite_offline_clawbacks.*RETURNING id`).
		WithArgs(int64(7), int64(101), int64(10), int64(10), "k-online-full-1", false, "80.00000000", "80.00000000", "5.00000000", "65.00000000", "10.00000000", "online reclaim").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(999)))

	// Batch accrual owner lookup + in-tx online rebate reversal for payment_order #501 (inviter=55)
	mock.ExpectQuery(`(?s)SELECT source_order_id, user_id, COALESCE\(source_user_id, 0\), wallet_subsite_id\s+FROM user_affiliate_ledger\s+WHERE source_order_id = ANY\(\$1\) AND action = 'accrue'`).
		WithArgs(pq.Array([]int64{501})).
		WillReturnRows(sqlmock.NewRows([]string{"source_order_id", "user_id", "source_user_id", "wallet_subsite_id"}).AddRow(int64(501), int64(55), int64(101), nil))
	mock.ExpectQuery(`(?s)SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision\s+FROM user_affiliates\s+WHERE user_id = \$1`).
		WithArgs(int64(55)).
		WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(1.0, 1.0, 10.0))
	mock.ExpectQuery(`(?s)WITH matured_rows AS`).
		WithArgs(int64(55)).
		WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
	mock.ExpectQuery(`(?s)SELECT id,\s+amount::double precision,\s+\(frozen_until IS NOT NULL\),.*FROM user_affiliate_ledger\s+WHERE source_order_id = \$1 AND user_id = \$2 AND action = 'accrue'`).
		WithArgs(int64(501), int64(55)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "is_frozen", "subsite_id", "wallet_target", "wallet_subsite_id", "comm", "bal"}).
			AddRow(int64(50101), 10.0, true, int64(7), "affiliate", nil, "4.00000000", "2.00000000"))
	mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(ABS\(amount\)\), 0\)::double precision.*FROM user_affiliate_ledger\s+WHERE source_order_id = \$1 AND user_id = \$2 AND action = 'refund_reversal'`).
		WithArgs(int64(501), int64(55)).
		WillReturnRows(sqlmock.NewRows([]string{"rev", "comm", "bal"}).AddRow(7.0, "2.80000000", "1.40000000"))
	// Inviter 55 balance shortfall ($1) deducted from users.balance
	mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1`).
		WithArgs(int64(55)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(25.0))
	mock.ExpectQuery(`(?s)UPDATE users\s+SET balance = balance - \$1, updated_at = NOW\(\)\s+WHERE id = \$2\s+RETURNING balance::double precision`).
		WithArgs(1.0, int64(55)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(24.0))
	// Subsite wallet excess commission refund ($1.20)
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1`)).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"avail", "withdrawn", "debt"}).AddRow("10.00000000", "4.00000000", "0.00000000"))
	mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET available_commission = \$1, total_withdrawn = \$2, debt_balance = \$3`).
		WithArgs("11.20000000", "2.80000000", "0.00000000", int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	// Subsite owner excess balance refund ($0.60)
	mock.ExpectQuery(`(?s)UPDATE users\s+SET balance = balance \+ \$1, updated_at = NOW\(\)\s+WHERE id = \$2 AND deleted_at IS NULL\s+RETURNING balance::double precision`).
		WithArgs("0.60000000", int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(115.6))
	// Update inviter 55 user_affiliates + ledger + subsite_commission_ledger + clear frozen_until
	mock.ExpectExec(`(?s)UPDATE user_affiliates\s+SET aff_quota = \$2, aff_frozen_quota = \$3`).
		WithArgs(int64(55), 0.0, 0.0, 3.0).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*RETURNING id`).
		WithArgs(int64(55), -3.0, int64(101), int64(501), 24.0, 0.0, 0.0, 7.0, int64(7), "-1.20000000", "-0.60000000").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(7001)))
	mock.ExpectExec(`(?s)INSERT INTO subsite_commission_ledger`).
		WithArgs(int64(7), service.SubsiteLedgerSourceInviteRebateReversal, "aff:rev:order:501:ledger:7001", int64(55), int64(501), "1.20000000", service.SubsiteLedgerStatusSettled, "invite rebate reversal for online clawback order #501").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(`(?s)UPDATE user_affiliate_ledger\s+SET frozen_until = NULL`).
		WithArgs(int64(501), int64(55)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	// Insert subsite_online_order_clawbacks for payment_order #501 ($30, rebate_reversed=$3) and crypto_deposit #801 ($20, rebate_reversed=$0)
	mock.ExpectExec(`(?s)INSERT INTO subsite_online_order_clawbacks`).
		WithArgs(int64(7), int64(999), int64(101), service.SubsiteOnlineClawbackSourcePaymentOrder, int64(501), "30.00000000", "3.00000000").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(`(?s)INSERT INTO subsite_online_order_clawbacks`).
		WithArgs(int64(7), int64(999), int64(101), service.SubsiteOnlineClawbackSourceCryptoDeposit, int64(801), "20.00000000", "0.00000000").
		WillReturnResult(sqlmock.NewResult(2, 1))

	mock.ExpectCommit()

	res, err := repo.ClawbackUserBalanceAtomic(ctx, service.SubsiteBalanceClawbackAtomicInput{
		SubsiteID:      7,
		OwnerUserID:    10,
		ActorUserID:    10,
		TargetUserID:   101,
		Amount:         decimal.NewFromInt(80),
		Reason:         "online reclaim",
		IdempotencyKey: "k-online-full-1",
	})
	require.NoError(t, err)
	require.InDelta(t, 80.0, res.DeductedAmount, 1e-9)
	require.InDelta(t, 5.0, res.DebtOffset, 1e-9)
	require.InDelta(t, 65.0, res.OwnerRefunded, 1e-9)
	require.InDelta(t, 50.0, res.OnlineClawedBack, 1e-9)
	require.InDelta(t, 10.0, res.ForfeitedAmount, 1e-9)
	require.InDelta(t, 3.0, res.RebateReversed, 1e-9)
	require.InDelta(t, 1.0, res.RebateBalanceDeducted, 1e-9, "Minor #10: RebateBalanceDeducted must include Tier 1b inviter balance deduction")
	require.InDelta(t, 1.0, res.OnlineRebateBalanceDeducted, 1e-9)
	require.InDelta(t, 0.0, res.OwnerNetFundedRemaining, 1e-9)
	require.InDelta(t, 0.0, res.OnlineReclaimableRemaining, 1e-9)
	require.InDelta(t, 20.0, res.MaxDeductibleRemaining, 1e-9)
	require.Len(t, res.OnlineRebateBalanceDeltas, 2)
	require.Equal(t, service.SubsiteClawbackBalanceDelta{UserID: 55, Delta: -1.0}, res.OnlineRebateBalanceDeltas[0])
	require.Equal(t, service.SubsiteClawbackBalanceDelta{UserID: 10, Delta: 0.6}, res.OnlineRebateBalanceDeltas[1])
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepoOnlineClawback_RetriesOnceWhenNewInviterAppearsBeforeLock(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
	ctx := context.Background()

	// Attempt 0: discovery misses inviter 88, then in-tx ledger sees inviter 88 -> triggers errOnlineClawbackMissingInviterLock -> rollback!
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(true))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT inviter_id FROM user_affiliates WHERE user_id = $1`)).
		WithArgs(int64(101)).WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`(?s)SELECT DISTINCT l\.user_id, l\.wallet_subsite_id\s+FROM user_affiliate_ledger l`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"user_id", "wallet_subsite_id"}))
	mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
		WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(true))
	mock.ExpectQuery(`(?s)SELECT id, owner_user_id, status\s+FROM subsites\s+WHERE owner_user_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{10})).WillReturnRows(sqlmock.NewRows([]string{"id", "owner_user_id", "status"}).AddRow(int64(7), int64(10), "active"))
	mock.ExpectQuery(`(?s)FROM user_affiliates\s+WHERE user_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{10})).WillReturnRows(sqlmock.NewRows([]string{"user_id", "q", "f", "h"}))
	mock.ExpectQuery(`(?s)SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'`).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM users\s+WHERE id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{10, 101})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig", "deleted_at"}).
			AddRow(int64(10), "10.00000000", nil, "user", "0.00000000", nil).
			AddRow(int64(101), "30.00000000", int64(7), "user", "0.00000000", nil))
	mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
		WithArgs(int64(7), "k-retry-1").WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
		WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
	mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
		WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM redeem_codes`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"u", "i"}).AddRow("0.00000000", "0.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks c`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM payment_orders po.*FOR UPDATE OF po`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "refund_amount", "prior_cb"}).AddRow(int64(601), "30.00000000", "0.00000000", "0.00000000"))
	mock.ExpectQuery(`(?s)FROM payment_audit_logs\s+WHERE order_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]string{"601"})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail"}))
	mock.ExpectQuery(`(?s)FROM deposit_transactions d.*FOR UPDATE OF d`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "prior_cb"}))
	mock.ExpectQuery(`(?s)FROM users u\s+WHERE u\.id = \$2`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"inv_online", "admin_net", "main_redeem", "rebate_xfer"}).
			AddRow("0.00000000", "0.00000000", "0.00000000", "0.00000000"))
	mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1`).
		WithArgs("30.00000000", int64(101), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1`).
		WithArgs("30.00000000", int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)INSERT INTO subsite_offline_clawbacks.*RETURNING id`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1001)))
	mock.ExpectQuery(`(?s)SELECT source_order_id, user_id, COALESCE\(source_user_id, 0\), wallet_subsite_id\s+FROM user_affiliate_ledger`).
		WithArgs(pq.Array([]int64{601})).
		WillReturnRows(sqlmock.NewRows([]string{"source_order_id", "user_id", "source_user_id", "wallet_subsite_id"}).AddRow(int64(601), int64(88), int64(101), nil))
	mock.ExpectRollback()

	// Attempt 1: now includes extraInviterID=88 in canonical ASC lock order [10, 88] and [10, 88, 101]!
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(true))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT inviter_id FROM user_affiliates WHERE user_id = $1`)).
		WithArgs(int64(101)).WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`(?s)SELECT DISTINCT l\.user_id, l\.wallet_subsite_id\s+FROM user_affiliate_ledger l`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"user_id", "wallet_subsite_id"}))
	mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
		WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(true))
	mock.ExpectQuery(`(?s)SELECT id, owner_user_id, status\s+FROM subsites\s+WHERE owner_user_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{10, 88})).WillReturnRows(sqlmock.NewRows([]string{"id", "owner_user_id", "status"}).AddRow(int64(7), int64(10), "active"))
	mock.ExpectQuery(`(?s)FROM user_affiliates\s+WHERE user_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{10, 88})).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "q", "f", "h"}).AddRow(int64(88), 3.0, 0.0, 3.0))
	mock.ExpectQuery(`(?s)SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'`).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM users\s+WHERE id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{10, 88, 101})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig", "deleted_at"}).
			AddRow(int64(10), "10.00000000", nil, "user", "0.00000000", nil).
			AddRow(int64(88), "5.00000000", int64(7), "user", "0.00000000", nil).
			AddRow(int64(101), "30.00000000", int64(7), "user", "0.00000000", nil))
	mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
		WithArgs(int64(7), "k-retry-1").WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
		WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
	mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
		WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM redeem_codes`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"u", "i"}).AddRow("0.00000000", "0.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks c`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM payment_orders po.*FOR UPDATE OF po`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "refund_amount", "prior_cb"}).AddRow(int64(601), "30.00000000", "0.00000000", "0.00000000"))
	mock.ExpectQuery(`(?s)FROM payment_audit_logs\s+WHERE order_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]string{"601"})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail"}))
	mock.ExpectQuery(`(?s)FROM deposit_transactions d.*FOR UPDATE OF d`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "prior_cb"}))
	mock.ExpectQuery(`(?s)FROM users u\s+WHERE u\.id = \$2`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"inv_online", "admin_net", "main_redeem", "rebate_xfer"}).
			AddRow("0.00000000", "0.00000000", "0.00000000", "0.00000000"))
	mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1`).
		WithArgs("30.00000000", int64(101), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1`).
		WithArgs("30.00000000", int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)INSERT INTO subsite_offline_clawbacks.*RETURNING id`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1002)))
	mock.ExpectQuery(`(?s)SELECT source_order_id, user_id, COALESCE\(source_user_id, 0\), wallet_subsite_id\s+FROM user_affiliate_ledger`).
		WithArgs(pq.Array([]int64{601})).
		WillReturnRows(sqlmock.NewRows([]string{"source_order_id", "user_id", "source_user_id", "wallet_subsite_id"}).AddRow(int64(601), int64(88), int64(101), nil))
	mock.ExpectQuery(`(?s)SELECT aff_quota::double precision.*FROM user_affiliates`).
		WithArgs(int64(88)).WillReturnRows(sqlmock.NewRows([]string{"q", "f", "h"}).AddRow(3.0, 0.0, 3.0))
	mock.ExpectQuery(`(?s)WITH matured_rows AS`).
		WithArgs(int64(88)).WillReturnRows(sqlmock.NewRows([]string{"m"}).AddRow(0.0))
	mock.ExpectQuery(`(?s)SELECT id,\s+amount::double precision.*FROM user_affiliate_ledger`).
		WithArgs(int64(601), int64(88)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "is_frozen", "subsite_id", "wallet_target", "wallet_subsite_id", "comm", "bal"}).AddRow(int64(60101), 3.0, false, int64(7), "affiliate", nil, "0.00000000", "0.00000000"))
	mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(ABS\(amount\)\), 0\)::double precision`).
		WithArgs(int64(601), int64(88)).
		WillReturnRows(sqlmock.NewRows([]string{"rev", "comm", "bal"}).AddRow(0.0, "0.00000000", "0.00000000"))
	mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 LIMIT 1`).
		WithArgs(int64(88)).WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(5.0))
	mock.ExpectExec(`(?s)UPDATE user_affiliates`).
		WithArgs(int64(88), 0.0, 0.0, 3.0).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*RETURNING id`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(7002)))
	mock.ExpectExec(`(?s)INSERT INTO subsite_online_order_clawbacks`).
		WithArgs(int64(7), int64(1002), int64(101), service.SubsiteOnlineClawbackSourcePaymentOrder, int64(601), "30.00000000", "3.00000000").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	res, err := repo.ClawbackUserBalanceAtomic(ctx, service.SubsiteBalanceClawbackAtomicInput{
		SubsiteID: 7, OwnerUserID: 10, ActorUserID: 10, TargetUserID: 101,
		Amount: decimal.NewFromInt(30), Reason: "retry lock", IdempotencyKey: "k-retry-1",
	})
	require.NoError(t, err)
	require.InDelta(t, 30.0, res.OnlineClawedBack, 1e-9)
	require.InDelta(t, 3.0, res.RebateReversed, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepoOnlineClawback_DisableAndReclaim_AllAvailableUnlocksOnline(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
	ctx := context.Background()

	// Disable + all_available when switch is ON:
	//   user bal=$50, ownerNetFunded=$10, online order #701=$25 -> Tier 1a=$10, Tier 1b=$25, Tier 2=$15.
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(true))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT inviter_id FROM user_affiliates WHERE user_id = $1`)).
		WithArgs(int64(101)).WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`(?s)SELECT DISTINCT l\.user_id, l\.wallet_subsite_id\s+FROM user_affiliate_ledger l`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"user_id", "wallet_subsite_id"}))
	mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
		WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(true))
	mock.ExpectQuery(`(?s)SELECT id, owner_user_id, status\s+FROM subsites\s+WHERE owner_user_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{10})).WillReturnRows(sqlmock.NewRows([]string{"id", "owner_user_id", "status"}).AddRow(int64(7), int64(10), "active"))
	mock.ExpectQuery(`(?s)FROM user_affiliates\s+WHERE user_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{10})).WillReturnRows(sqlmock.NewRows([]string{"user_id", "q", "f", "h"}))
	mock.ExpectQuery(`(?s)SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'`).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM users\s+WHERE id = ANY\(\$1\)\s+ORDER BY id ASC\s+FOR UPDATE`).
		WithArgs(pq.Array([]int64{10, 101})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "status", "subsite_id", "role", "pre_mig", "deleted_at"}).
			AddRow(int64(10), "50.00000000", "active", nil, "user", "0.00000000", nil).
			AddRow(int64(101), "50.00000000", "active", int64(7), "user", "0.00000000", nil))
	mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_disable_reclaims`)).
		WithArgs(int64(7), "k-dr-online-1").WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
		WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
	mock.ExpectExec(`UPDATE users\s+SET status = \$1, updated_at = NOW\(\)`).
		WithArgs(service.StatusDisabled, int64(101), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
		WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("10.00000000"))
	mock.ExpectQuery(`(?s)FROM redeem_codes`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"u", "i"}).AddRow("0.00000000", "0.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks c`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM payment_orders po.*FOR UPDATE OF po`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "refund_amount", "prior_cb"}).AddRow(int64(701), "25.00000000", "0.00000000", "0.00000000"))
	mock.ExpectQuery(`(?s)FROM payment_audit_logs\s+WHERE order_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]string{"701"})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail"}))
	mock.ExpectQuery(`(?s)FROM deposit_transactions d.*FOR UPDATE OF d`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "prior_cb"}))
	mock.ExpectQuery(`(?s)FROM users u\s+WHERE u\.id = \$2`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"inv_online", "admin_net", "main_redeem", "rebate_xfer"}).
			AddRow("0.00000000", "0.00000000", "0.00000000", "0.00000000"))
	mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1`).
		WithArgs("50.00000000", int64(101), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1`).
		WithArgs("35.00000000", int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)INSERT INTO subsite_offline_clawbacks.*RETURNING id`).
		WithArgs(int64(7), int64(101), int64(10), int64(10), "dr:b:k-dr-online-1", true, "0.00000000", "50.00000000", "0.00000000", "35.00000000", "15.00000000", "disable all").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(2001)))
	mock.ExpectQuery(`(?s)SELECT source_order_id, user_id, COALESCE\(source_user_id, 0\), wallet_subsite_id\s+FROM user_affiliate_ledger`).
		WithArgs(pq.Array([]int64{701})).
		WillReturnRows(sqlmock.NewRows([]string{"source_order_id", "user_id", "source_user_id", "wallet_subsite_id"}))
	mock.ExpectExec(`(?s)INSERT INTO subsite_online_order_clawbacks`).
		WithArgs(int64(7), int64(2001), int64(101), service.SubsiteOnlineClawbackSourcePaymentOrder, int64(701), "25.00000000", "0.00000000").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM subsite_bonus_wallets`)).
		WithArgs(int64(7), int64(101)).WillReturnError(sql.ErrNoRows)
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_disable_reclaims`)).
		WithArgs(int64(7), int64(101), int64(10), int64(10), "k-dr-online-1", service.SubsiteDisableReclaimModeAllAvailable, "disable all", "50.00000000", "50.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000", "35.00000000", "15.00000000").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	res, err := repo.DisableSubsiteUserAndReclaimAtomic(ctx, service.SubsiteDisableAndReclaimAtomicInput{
		SubsiteID: 7, OwnerUserID: 10, ActorUserID: 10, TargetUserID: 101,
		ReclaimMode: service.SubsiteDisableReclaimModeAllAvailable, Reason: "disable all", IdempotencyKey: "k-dr-online-1",
	})
	require.NoError(t, err)
	require.InDelta(t, 50.0, res.BalanceDeducted, 1e-9)
	require.InDelta(t, 35.0, res.OwnerRefunded, 1e-9)
	require.InDelta(t, 25.0, res.OnlineClawedBack, 1e-9)
	require.InDelta(t, 15.0, res.ForfeitedAmount, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHasUnresolvedRefundAttemptOrRollbackMarker_Critical1(t *testing.T) {
	t.Run("unresolved REFUND_ATTEMPT with timeout gateway fail blocks order", func(t *testing.T) {
		entries := []onlineClawbackRefundAuditEntry{
			{ID: 12, OrderID: "501", Action: "REFUND_GATEWAY_FAILED", Detail: `{"attemptID":"att-1","providerFailed":false}`},
			{ID: 10, OrderID: "501", Action: "REFUND_ATTEMPT", Detail: `{"attemptID":"att-1"}`},
		}
		require.True(t, hasUnresolvedRefundAttemptOrRollbackMarker(entries))
	})

	t.Run("confirmed providerFailed REFUND_ATTEMPT allows order", func(t *testing.T) {
		entries := []onlineClawbackRefundAuditEntry{
			{ID: 12, OrderID: "501", Action: "REFUND_GATEWAY_FAILED_abc12345", Detail: `{"attemptID":"att-1","providerFailed":true}`},
			{ID: 10, OrderID: "501", Action: "REFUND_ATTEMPT_abc12345", Detail: `{"attemptID":"att-1"}`},
		}
		require.False(t, hasUnresolvedRefundAttemptOrRollbackMarker(entries))
	})

	t.Run("settled REFUND_ATTEMPT via REFUND_SUCCESS allows remaining order amount", func(t *testing.T) {
		entries := []onlineClawbackRefundAuditEntry{
			{ID: 15, OrderID: "501", Action: "REFUND_SUCCESS", Detail: `{"attemptID":"att-1"}`},
			{ID: 10, OrderID: "501", Action: "REFUND_ATTEMPT", Detail: `{"attemptID":"att-1"}`},
		}
		require.False(t, hasUnresolvedRefundAttemptOrRollbackMarker(entries))
	})

	t.Run("malformed or empty attemptID newer than maxSuccessID fails closed", func(t *testing.T) {
		require.True(t, hasUnresolvedRefundAttemptOrRollbackMarker([]onlineClawbackRefundAuditEntry{
			{ID: 20, OrderID: "501", Action: "REFUND_ATTEMPT", Detail: `{bad-json`},
		}))
		require.True(t, hasUnresolvedRefundAttemptOrRollbackMarker([]onlineClawbackRefundAuditEntry{
			{ID: 21, OrderID: "501", Action: "REFUND_ATTEMPT", Detail: `{"attemptID":""}`},
		}))
	})

	t.Run("unconsumed REFUND_ROLLBACK_FAILED marker blocks order", func(t *testing.T) {
		entries := []onlineClawbackRefundAuditEntry{
			{ID: 30, OrderID: "501", Action: "REFUND_ROLLBACK_FAILED_11223344", Detail: `{"attemptID":"att-2","balanceDeducted":20}`},
		}
		require.True(t, hasUnresolvedRefundAttemptOrRollbackMarker(entries))
	})

	t.Run("consumed or settled REFUND_ROLLBACK_FAILED marker allows order", func(t *testing.T) {
		consumed := []onlineClawbackRefundAuditEntry{
			{ID: 35, OrderID: "501", Action: "REFUND_GATEWAY_FAILED_2", Detail: `{"attemptID":"att-2","providerFailed":true,"consumedRollbackMarker":"REFUND_ROLLBACK_FAILED_11223344"}`},
			{ID: 30, OrderID: "501", Action: "REFUND_ROLLBACK_FAILED_11223344", Detail: `{"attemptID":"att-2"}`},
		}
		require.False(t, hasUnresolvedRefundAttemptOrRollbackMarker(consumed))

		settled := []onlineClawbackRefundAuditEntry{
			{ID: 36, OrderID: "501", Action: "REFUND_SUCCESS_2", Detail: `{"attemptID":"att-2"}`},
			{ID: 30, OrderID: "501", Action: "REFUND_ROLLBACK_FAILED_11223344", Detail: `{"attemptID":"att-2"}`},
		}
		require.False(t, hasUnresolvedRefundAttemptOrRollbackMarker(settled))
	})
}

func TestSubsiteRepoOnlineClawback_Critical1_SkipsOrdersWithUnresolvedRefundOrRollbackMarker(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	ctx := context.Background()

	// Order 501 has unresolved REFUND_ATTEMPT; Order 502 has unconsumed REFUND_ROLLBACK_FAILED; Order 503 is clean!
	mock.ExpectQuery(`(?s)FROM payment_orders po.*ORDER BY po\.id ASC FOR UPDATE OF po`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "refund_amount", "prior_cb"}).
			AddRow(int64(501), "100.00000000", "0.00000000", "0.00000000").
			AddRow(int64(502), "80.00000000", "0.00000000", "0.00000000").
			AddRow(int64(503), "45.00000000", "5.00000000", "0.00000000"))
	mock.ExpectQuery(`(?s)FROM payment_audit_logs\s+WHERE order_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]string{"501", "502", "503"})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail"}).
			AddRow(int64(30), "502", "REFUND_ROLLBACK_FAILED", `{"attemptID":"rb-2"}`).
			AddRow(int64(25), "503", "REFUND_SUCCESS", `{"attemptID":"ok-3"}`).
			AddRow(int64(24), "503", "REFUND_ATTEMPT", `{"attemptID":"ok-3"}`).
			AddRow(int64(20), "501", "REFUND_GATEWAY_FAILED", `{"attemptID":"ambig-1","providerFailed":false}`).
			AddRow(int64(19), "501", "REFUND_ATTEMPT", `{"attemptID":"ambig-1"}`))
	mock.ExpectQuery(`(?s)FROM deposit_transactions d.*ORDER BY d\.id ASC FOR UPDATE OF d`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "prior_cb"}))

	sources, total, blockedProtected, err := queryEligibleOnlineClawbackSources(ctx, db, 7, 101, true)
	require.NoError(t, err)
	require.Len(t, sources, 1)
	require.Equal(t, int64(503), sources[0].sourceID)
	require.True(t, total.Equal(decimal.NewFromInt(40)))
	require.True(t, blockedProtected.Equal(decimal.NewFromInt(180)), "blocked orders 501 ($100) + 502 ($80) must be accumulated into blockedProtected")
	require.NoError(t, mock.ExpectationsWereMet())

	// Fail closed when payment_audit_logs query errors.
	mock.ExpectQuery(`(?s)FROM payment_orders po.*ORDER BY po\.id ASC`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "refund_amount", "prior_cb"}).
			AddRow(int64(504), "50.00000000", "0.00000000", "0.00000000"))
	mock.ExpectQuery(`(?s)FROM payment_audit_logs\s+WHERE order_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]string{"504"})).
		WillReturnError(errors.New("audit log timeout"))
	_, _, _, err = queryEligibleOnlineClawbackSources(ctx, db, 7, 101, false)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepoOnlineClawback_Major7_IneligibleProtectedCapsPreviewTier1b(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
	ctx := context.Background()

	// User balance=$100, rawOnlineReclaimable=$100 (old spent order),
	// ineligibleProtected = $30 (invoiced online) + $20 (admin_balance net) + $10 (main promo) + $15 (rebate transfer) = $75.
	// => tier1bMax MUST be capped to 100 - 75 = $25!
	mock.ExpectQuery(`SELECT email, COALESCE\(username, ''\), role, status, balance_disabled, subsite_id, balance::text, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users`).
		WithArgs(int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"email", "username", "role", "status", "balance_disabled", "subsite_id", "balance", "pre_mig"}).
			AddRow("wash@sub7.test", "wash", "user", "active", false, int64(7), "100.00000000", "0.00000000"))
	mock.ExpectQuery(`SELECT balance::text\s+FROM subsite_bonus_wallets`).
		WithArgs(int64(7), int64(101)).WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
		WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM redeem_codes`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"uninvoiced", "invoiced"}).AddRow("0.00000000", "0.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks c`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
	mock.ExpectQuery(`SELECT debt_balance::text\s+FROM subsite_wallets`).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(true))
	mock.ExpectQuery(`(?s)FROM payment_orders po.*ORDER BY po\.id ASC`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "refund_amount", "prior_cb"}).
			AddRow(int64(501), "100.00000000", "0.00000000", "0.00000000"))
	mock.ExpectQuery(`(?s)FROM payment_audit_logs\s+WHERE order_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]string{"501"})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail"}))
	mock.ExpectQuery(`(?s)FROM deposit_transactions d.*ORDER BY d\.id ASC`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "prior_cb"}))
	mock.ExpectQuery(`(?s)iro\.active = TRUE.*rc\.type = 'admin_balance'.*rc\.type = 'balance'.*ual\.action = 'transfer'.*FROM users u\s+WHERE u\.id = \$2`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"inv_online", "admin_net", "main_redeem", "rebate_xfer"}).
			AddRow("30.00000000", "20.00000000", "10.00000000", "15.00000000"))

	got, err := repo.GetSubsiteUserClawbackPreview(ctx, 7, 10, 101)
	require.NoError(t, err)
	require.InDelta(t, 25.0, got.OnlineReclaimableBalance, 1e-9)
	require.InDelta(t, 25.0, got.MaxRefundableClawback, 1e-9)
	require.InDelta(t, 75.0, got.ForfeitableBalance, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepoOnlineClawback_Major5_ReplayAfterSwitchDisabledPreservesOnlineAndInviters(t *testing.T) {
	ctx := context.Background()

	t.Run("ClawbackUserBalanceAtomic replay with switch OFF still reports online_clawed_back and affected inviters", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(false))
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(7), "active"))
		mock.ExpectQuery(`SELECT aff_quota::double precision.*FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'`).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM users\s+WHERE id IN \(\$1, \$2\) AND deleted_at IS NULL`).
			WithArgs(int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig"}).
				AddRow(int64(10), "80.00000000", nil, "user", "0.00000000").
				AddRow(int64(101), "0.00000000", int64(7), "user", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
			WithArgs(int64(7), "k-replay-switchoff").
			WillReturnRows(sqlmock.NewRows([]string{"ch", "uid", "zo", "req", "amt", "debt", "ref", "forf", "reason"}).
				AddRow("balance", int64(101), false, "30.00000000", "30.00000000", "0.00000000", "30.00000000", "0.00000000", "reclaim"))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
			WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"u", "i"}).AddRow("0.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks c`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"cb"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_online_order_clawbacks oc\s+JOIN subsite_offline_clawbacks c ON c\.id = oc\.clawback_id`).
			WithArgs(int64(7), "k-replay-switchoff").
			WillReturnRows(sqlmock.NewRows([]string{"online_sum", "rebate_sum"}).AddRow("30.00000000", "3.00000000"))
		mock.ExpectQuery(`(?s)SELECT DISTINCT l\.user_id\s+FROM subsite_online_order_clawbacks oc.*JOIN user_affiliate_ledger l`).
			WithArgs(int64(7), "k-replay-switchoff").
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(55)).AddRow(int64(66)))
		mock.ExpectRollback()

		res, err := repo.ClawbackUserBalanceAtomic(ctx, service.SubsiteBalanceClawbackAtomicInput{
			SubsiteID: 7, OwnerUserID: 10, ActorUserID: 10, TargetUserID: 101,
			Amount: decimal.NewFromInt(30), Reason: "reclaim", IdempotencyKey: "k-replay-switchoff",
		})
		require.NoError(t, err)
		require.True(t, res.IdempotentReplay)
		require.InDelta(t, 30.0, res.OnlineClawedBack, 1e-9)
		require.InDelta(t, 3.0, res.RebateReversed, 1e-9)
		require.Equal(t, []int64{55, 66}, res.ReplayAffectedInviterIDs)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("DisableSubsiteUserAndReclaimAtomic replay propagates error when online summary query fails", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(false))
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(7), "active"))
		mock.ExpectQuery(`SELECT aff_quota::double precision.*FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'`).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM users\s+WHERE id IN \(\$1, \$2\) AND deleted_at IS NULL`).
			WithArgs(int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "status", "subsite_id", "role", "pre_mig"}).
				AddRow(int64(10), "80.00000000", "active", nil, "user", "0.00000000").
				AddRow(int64(101), "0.00000000", "disabled", int64(7), "user", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_disable_reclaims`)).
			WithArgs(int64(7), "k-dr-replay-err").
			WillReturnRows(sqlmock.NewRows([]string{"uid", "mode", "reason", "bd", "bb", "ab", "gd", "bg", "ag", "debt", "ref", "forf"}).
				AddRow(int64(101), service.SubsiteDisableReclaimModeAllAvailable, "ban", "30", "30", "0", "0", "0", "0", "0", "30", "0"))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
			WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_online_order_clawbacks oc\s+JOIN subsite_offline_clawbacks c ON c\.id = oc\.clawback_id`).
			WithArgs(int64(7), "dr:b:k-dr-replay-err").
			WillReturnError(errors.New("db error"))
		mock.ExpectRollback()

		_, err = repo.DisableSubsiteUserAndReclaimAtomic(ctx, service.SubsiteDisableAndReclaimAtomicInput{
			SubsiteID: 7, OwnerUserID: 10, ActorUserID: 10, TargetUserID: 101,
			ReclaimMode: service.SubsiteDisableReclaimModeAllAvailable, Reason: "ban", IdempotencyKey: "k-dr-replay-err",
		})
		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepoOnlineClawback_Minor8_SoftDeletedInviterLockedWhileSoftDeletedTargetRejected(t *testing.T) {
	ctx := context.Background()
	deletedAt := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	t.Run("soft-deleted target user is rejected even without WHERE deleted_at IS NULL", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(true))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT inviter_id FROM user_affiliates WHERE user_id = $1`)).
			WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"inviter_id"}).AddRow(int64(55)))
		mock.ExpectQuery(`(?s)SELECT DISTINCT l\.user_id, l\.wallet_subsite_id\s+FROM user_affiliate_ledger l`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"user_id", "wallet_subsite_id"}))
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(true))
		mock.ExpectQuery(`(?s)SELECT id, owner_user_id, status\s+FROM subsites\s+WHERE owner_user_id = ANY\(\$1\)`).
			WithArgs(pq.Array([]int64{10, 55})).WillReturnRows(sqlmock.NewRows([]string{"id", "owner_user_id", "status"}).AddRow(int64(7), int64(10), "active"))
		mock.ExpectQuery(`(?s)FROM user_affiliates\s+WHERE user_id = ANY\(\$1\)`).
			WithArgs(pq.Array([]int64{10, 55})).WillReturnRows(sqlmock.NewRows([]string{"uid", "q", "f", "h"}))
		mock.ExpectQuery(`(?s)SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'`).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)SELECT id, balance::text, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text, deleted_at\s+FROM users\s+WHERE id = ANY\(\$1\)\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(pq.Array([]int64{10, 55, 101})).
			WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig", "deleted_at"}).
				AddRow(int64(10), "50.00000000", nil, "user", "0.00000000", nil).
				AddRow(int64(55), "10.00000000", int64(7), "user", "0.00000000", deletedAt).
				AddRow(int64(101), "30.00000000", int64(7), "user", "0.00000000", deletedAt))
		mock.ExpectRollback()

		_, err = repo.ClawbackUserBalanceAtomic(ctx, service.SubsiteBalanceClawbackAtomicInput{
			SubsiteID: 7, OwnerUserID: 10, ActorUserID: 10, TargetUserID: 101,
			Amount: decimal.NewFromInt(10), Reason: "soft del target", IdempotencyKey: "k-softdel-target",
		})
		require.ErrorIs(t, err, service.ErrSubsiteUserNotMember)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("soft-deleted inviter is pre-locked and accepted while owner/target are active", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(true))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT inviter_id FROM user_affiliates WHERE user_id = $1`)).
			WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"inviter_id"}).AddRow(int64(55)))
		mock.ExpectQuery(`(?s)SELECT DISTINCT l\.user_id, l\.wallet_subsite_id\s+FROM user_affiliate_ledger l`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"user_id", "wallet_subsite_id"}).AddRow(int64(55), nil))
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(true))
		mock.ExpectQuery(`(?s)SELECT id, owner_user_id, status\s+FROM subsites\s+WHERE owner_user_id = ANY\(\$1\)`).
			WithArgs(pq.Array([]int64{10, 55})).WillReturnRows(sqlmock.NewRows([]string{"id", "owner_user_id", "status"}).AddRow(int64(7), int64(10), "active"))
		mock.ExpectQuery(`(?s)FROM user_affiliates\s+WHERE user_id = ANY\(\$1\)`).
			WithArgs(pq.Array([]int64{10, 55})).WillReturnRows(sqlmock.NewRows([]string{"uid", "q", "f", "h"}).AddRow(int64(55), 0.0, 0.0, 3.0))
		mock.ExpectQuery(`(?s)SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'`).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)SELECT id, balance::text, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text, deleted_at\s+FROM users\s+WHERE id = ANY\(\$1\)\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(pq.Array([]int64{10, 55, 101})).
			WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig", "deleted_at"}).
				AddRow(int64(10), "50.00000000", nil, "user", "0.00000000", nil).
				AddRow(int64(55), "10.00000000", int64(7), "user", "0.00000000", deletedAt).
				AddRow(int64(101), "30.00000000", int64(7), "user", "0.00000000", nil))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
			WithArgs(int64(7), "k-softdel-inv").WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
			WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"u", "i"}).AddRow("0.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks c`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"cb"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM payment_orders po.*FOR UPDATE OF po`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "refund_amount", "prior_cb"}).AddRow(int64(710), "30.00000000", "0.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM payment_audit_logs\s+WHERE order_id = ANY\(\$1\)`).
			WithArgs(pq.Array([]string{"710"})).
			WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail"}))
		mock.ExpectQuery(`(?s)FROM deposit_transactions d.*FOR UPDATE OF d`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "prior_cb"}))
		mock.ExpectQuery(`(?s)FROM users u\s+WHERE u\.id = \$2`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"inv_online", "admin_net", "main_redeem", "rebate_xfer"}).
				AddRow("0.00000000", "0.00000000", "0.00000000", "0.00000000"))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1`).
			WithArgs("30.00000000", int64(101), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1`).
			WithArgs("30.00000000", int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_offline_clawbacks.*RETURNING id`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(3001)))
		mock.ExpectQuery(`(?s)SELECT source_order_id, user_id, COALESCE\(source_user_id, 0\), wallet_subsite_id\s+FROM user_affiliate_ledger`).
			WithArgs(pq.Array([]int64{710})).
			WillReturnRows(sqlmock.NewRows([]string{"source_order_id", "user_id", "source_user_id", "wallet_subsite_id"}))
		mock.ExpectExec(`(?s)INSERT INTO subsite_online_order_clawbacks`).
			WithArgs(int64(7), int64(3001), int64(101), service.SubsiteOnlineClawbackSourcePaymentOrder, int64(710), "30.00000000", "0.00000000").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		res, err := repo.ClawbackUserBalanceAtomic(ctx, service.SubsiteBalanceClawbackAtomicInput{
			SubsiteID: 7, OwnerUserID: 10, ActorUserID: 10, TargetUserID: 101,
			Amount: decimal.NewFromInt(30), Reason: "soft del inv", IdempotencyKey: "k-softdel-inv",
		})
		require.NoError(t, err)
		require.InDelta(t, 30.0, res.OnlineClawedBack, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepoOnlineClawback_Minor10_CollectsAllMissingInvitersAndExhaustsToErrServiceUnavailable(t *testing.T) {
	ctx := context.Background()

	expectMissingAttempt := func(mock sqlmock.Sqlmock, expectedAffIDs, expectedUserIDs []int64, returnedOwners []struct{ oid, inv int64 }) {
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(true))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT inviter_id FROM user_affiliates WHERE user_id = $1`)).
			WithArgs(int64(101)).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)SELECT DISTINCT l\.user_id, l\.wallet_subsite_id\s+FROM user_affiliate_ledger l`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"user_id", "wallet_subsite_id"}))
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(true))
		mock.ExpectQuery(`(?s)SELECT id, owner_user_id, status\s+FROM subsites\s+WHERE owner_user_id = ANY\(\$1\)`).
			WithArgs(pq.Array(expectedAffIDs)).WillReturnRows(sqlmock.NewRows([]string{"id", "owner_user_id", "status"}).AddRow(int64(7), int64(10), "active"))
		mock.ExpectQuery(`(?s)FROM user_affiliates\s+WHERE user_id = ANY\(\$1\)`).
			WithArgs(pq.Array(expectedAffIDs)).WillReturnRows(sqlmock.NewRows([]string{"uid", "q", "f", "h"}))
		mock.ExpectQuery(`(?s)SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'`).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt"}).AddRow("0.00000000"))
		uRows := sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig", "deleted_at"})
		for _, uid := range expectedUserIDs {
			switch uid {
			case 10:
				uRows.AddRow(uid, "10.00000000", nil, "user", "0.00000000", nil)
			case 101:
				uRows.AddRow(uid, "40.00000000", int64(7), "user", "0.00000000", nil)
			default:
				uRows.AddRow(uid, "5.00000000", int64(7), "user", "0.00000000", nil)
			}
		}
		mock.ExpectQuery(`(?s)FROM users\s+WHERE id = ANY\(\$1\)`).
			WithArgs(pq.Array(expectedUserIDs)).WillReturnRows(uRows)
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
			WithArgs(int64(7), "k-exhaust-1").WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
			WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"u", "i"}).AddRow("0.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks c`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"cb"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM payment_orders po.*FOR UPDATE OF po`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "refund_amount", "prior_cb"}).
				AddRow(int64(801), "20.00000000", "0.00000000", "0.00000000").
				AddRow(int64(802), "20.00000000", "0.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM payment_audit_logs\s+WHERE order_id = ANY\(\$1\)`).
			WithArgs(pq.Array([]string{"801", "802"})).
			WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail"}))
		mock.ExpectQuery(`(?s)FROM deposit_transactions d.*FOR UPDATE OF d`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "prior_cb"}))
		mock.ExpectQuery(`(?s)FROM users u\s+WHERE u\.id = \$2`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"inv_online", "admin_net", "main_redeem", "rebate_xfer"}).
				AddRow("0.00000000", "0.00000000", "0.00000000", "0.00000000"))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1`).
			WithArgs("40.00000000", int64(101), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1`).
			WithArgs("40.00000000", int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_offline_clawbacks.*RETURNING id`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(4001)))
		oRows := sqlmock.NewRows([]string{"source_order_id", "user_id", "source_user_id", "wallet_subsite_id"})
		for _, o := range returnedOwners {
			oRows.AddRow(o.oid, o.inv, int64(101), nil)
		}
		mock.ExpectQuery(`(?s)SELECT source_order_id, user_id, COALESCE\(source_user_id, 0\), wallet_subsite_id\s+FROM user_affiliate_ledger`).
			WithArgs(pq.Array([]int64{801, 802})).WillReturnRows(oRows)
		mock.ExpectRollback()
	}

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

	// Attempt 0 misses BOTH 88 and 99 in a SINGLE pass; Attempt 1 locks [10, 88, 99] and hits 110;
	// Attempt 2 locks [10, 88, 99, 110] and hits 111; Attempt 3 locks [10, 88, 99, 110, 111] and hits 112 -> exhausted -> returns ErrServiceUnavailable!
	expectMissingAttempt(mock, []int64{10}, []int64{10, 101}, []struct{ oid, inv int64 }{{801, 88}, {802, 99}})
	expectMissingAttempt(mock, []int64{10, 88, 99}, []int64{10, 88, 99, 101}, []struct{ oid, inv int64 }{{801, 88}, {802, 110}})
	expectMissingAttempt(mock, []int64{10, 88, 99, 110}, []int64{10, 88, 99, 101, 110}, []struct{ oid, inv int64 }{{801, 88}, {802, 111}})
	expectMissingAttempt(mock, []int64{10, 88, 99, 110, 111}, []int64{10, 88, 99, 101, 110, 111}, []struct{ oid, inv int64 }{{801, 88}, {802, 112}})

	_, err = repo.ClawbackUserBalanceAtomic(ctx, service.SubsiteBalanceClawbackAtomicInput{
		SubsiteID: 7, OwnerUserID: 10, ActorUserID: 10, TargetUserID: 101,
		Amount: decimal.NewFromInt(40), Reason: "retry exhaust", IdempotencyKey: "k-exhaust-1",
	})
	require.ErrorIs(t, err, service.ErrServiceUnavailable, "exhausting retries MUST return service.ErrServiceUnavailable and never leak internal lock error")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepoOnlineClawback_BlockedOrdersAccumulatedIntoIneligibleProtected(t *testing.T) {
	// Multi-order protection (P1-1): User has Order 901 ($100 clean) + Order 902 ($100 blocked by
	// unresolved REFUND_ATTEMPT). After spending $100 (remaining balance = $100), blocked Order 902's
	// $100 principal MUST be added to ineligibleProtected so Order 901 cannot wash that balance into
	// the owner's wallet before Order 902's refund settles externally.
	runPreview := func(t *testing.T, userBal string) *service.SubsiteUserClawbackPreview {
		t.Helper()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
		ctx := context.Background()

		mock.ExpectQuery(`SELECT email, COALESCE\(username, ''\), role, status, balance_disabled, subsite_id, balance::text, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"email", "username", "role", "status", "balance_disabled", "subsite_id", "balance", "pre_mig"}).
				AddRow("multi@sub7.test", "multi", "user", "active", false, int64(7), userBal, "0.00000000"))
		mock.ExpectQuery(`SELECT balance::text\s+FROM subsite_bonus_wallets`).
			WithArgs(int64(7), int64(101)).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
			WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"uninvoiced", "invoiced"}).AddRow("0.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks c`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
		mock.ExpectQuery(`SELECT debt_balance::text\s+FROM subsite_wallets`).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(true))
		mock.ExpectQuery(`(?s)FROM payment_orders po.*ORDER BY po\.id ASC`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "refund_amount", "prior_cb"}).
				AddRow(int64(901), "100.00000000", "0.00000000", "0.00000000").
				AddRow(int64(902), "100.00000000", "0.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM payment_audit_logs\s+WHERE order_id = ANY\(\$1\)`).
			WithArgs(pq.Array([]string{"901", "902"})).
			WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail"}).
				AddRow(int64(41), "902", "REFUND_ATTEMPT", `{"attemptID":"rf-902-1"}`))
		mock.ExpectQuery(`(?s)FROM deposit_transactions d.*ORDER BY d\.id ASC`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "prior_cb"}))
		mock.ExpectQuery(`(?s)FROM users u\s+WHERE u\.id = \$2`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"inv_online", "admin_net", "main_redeem", "rebate_xfer"}).
				AddRow("0.00000000", "0.00000000", "0.00000000", "0.00000000"))

		preview, err := repo.GetSubsiteUserClawbackPreview(ctx, 7, 10, 101)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
		return preview
	}

	// Balance=$100: blocked Order 902 ($100) fully protects the $100 balance -> tier1bMax=0.
	p100 := runPreview(t, "100.00000000")
	require.InDelta(t, 0.0, p100.OnlineReclaimableBalance, 1e-9)
	require.InDelta(t, 0.0, p100.MaxRefundableClawback, 1e-9)
	require.InDelta(t, 100.0, p100.ForfeitableBalance, 1e-9)

	// Balance=$160: $100 stays protected for blocked Order 902, leaving $60 reclaimable from clean Order 901.
	p160 := runPreview(t, "160.00000000")
	require.InDelta(t, 60.0, p160.OnlineReclaimableBalance, 1e-9)
	require.InDelta(t, 60.0, p160.MaxRefundableClawback, 1e-9)
	require.InDelta(t, 100.0, p160.ForfeitableBalance, 1e-9)
}
