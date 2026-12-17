//go:build unit

package repository

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
	"testing"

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
		w2, ref2, t1a, t1b, forf2, max2, prot2 := computeProtectedClawbackLimitsWithOnline(d("350"), d("20"), d("50"), d("0"), d("100"), d("30"))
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
			d("350"), d("10"), d("50"), d("80"), d("150"), d("40"),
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
			d("220"), d("0"), d("0"), d("100"), d("200"), d("0"),
		)
		require.True(t, prot.Equal(d("200")))
		require.True(t, t1a.IsZero())
		require.True(t, t1b.Equal(d("20")))
		require.True(t, ref.Equal(d("20")))
		require.True(t, forf.IsZero())
		require.True(t, maxDed.Equal(d("20")))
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

	// Guardrail 1 SQL assertions: excludes active invoices & non-credited/provisional/revoked linked deposits.
	mock.ExpectQuery(`(?s)FROM payment_orders po\s+WHERE po\.subsite_id = \$1\s+AND po\.user_id = \$2\s+AND po\.order_type = 'balance'\s+AND po\.status IN \('COMPLETED', 'PARTIALLY_REFUNDED'\)\s+AND NOT EXISTS \(\s*SELECT 1\s+FROM invoice_request_orders iro.*ir\.status NOT IN \('REJECTED', 'CANCELLED'\)\s*\)\s+AND NOT EXISTS \(\s*SELECT 1\s+FROM deposit_transactions d.*d\.provisional = TRUE\)\s*\)\s+ORDER BY po\.id ASC`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "refund_amount", "prior_cb"}).
			// Order 501: $60 paid, $10 refunded, $10 previously clawed back => $40 remaining
			AddRow(int64(501), "60.00000000", "10.00000000", "10.00000000"))

	// Guardrail 1 standalone crypto deposit SQL: order_id IS NULL, credited, non-provisional, unrevoked, subsite_bound_at cutoff.
	mock.ExpectQuery(`(?s)FROM deposit_transactions d\s+WHERE d\.order_id IS NULL\s+AND d\.status = 'credited'\s+AND d\.provisional = FALSE\s+AND d\.revoked_at IS NULL.*u\.subsite_bound_at IS NULL OR COALESCE\(d\.credited_at, d\.created_at\) >= u\.subsite_bound_at`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "prior_cb"}).
			// Standalone USDT deposit 801: $15 remaining
			AddRow(int64(801), "15.00000000", "0.00000000"))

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
	mock.ExpectQuery(`(?s)SELECT DISTINCT l\.user_id\s+FROM user_affiliate_ledger l\s+JOIN payment_orders po ON po\.id = l\.source_order_id`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(55)))

	// Advisory lock on owner
	mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
		WithArgs(int64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	// Authoritative re-check of allow_online_balance_clawback under advisory lock
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"allow_online_balance_clawback"}).AddRow(true))

	// Lock 0: user_affiliates(ASC: [10, 55]) FOR UPDATE
	mock.ExpectQuery(`(?s)SELECT user_id, aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision\s+FROM user_affiliates\s+WHERE user_id = ANY\(\$1\)\s+ORDER BY user_id ASC\s+FOR UPDATE`).
		WithArgs(pq.Array([]int64{10, 55})).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "aff_quota", "aff_frozen_quota", "aff_history_quota"}).
			AddRow(int64(55), 1.0, 1.0, 10.0))

	// Lock 1: subsite_wallets
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("5.00000000"))

	// Lock 2: users(ASC: [10, 55, 101]) FOR UPDATE
	mock.ExpectQuery(`(?s)SELECT id, balance::text, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users\s+WHERE id = ANY\(\$1\) AND deleted_at IS NULL\s+ORDER BY id ASC\s+FOR UPDATE`).
		WithArgs(pq.Array([]int64{10, 55, 101})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig"}).
			AddRow(int64(10), "50.00000000", nil, "user", "0.00000000").
			AddRow(int64(55), "25.00000000", int64(7), "user", "0.00000000").
			AddRow(int64(101), "100.00000000", int64(7), "user", "0.00000000"))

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

	// Lock 3: payment_orders FOR UPDATE OF po + deposit_transactions FOR UPDATE OF d
	mock.ExpectQuery(`(?s)FROM payment_orders po.*ORDER BY po\.id ASC FOR UPDATE OF po`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "refund_amount", "prior_cb"}).
			AddRow(int64(501), "100.00000000", "50.00000000", "20.00000000"))
	mock.ExpectQuery(`(?s)FROM deposit_transactions d.*ORDER BY d\.id ASC FOR UPDATE OF d`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "prior_cb"}).
			AddRow(int64(801), "20.00000000", "0.00000000"))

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

	// In-tx online rebate reversal for payment_order #501 (inviter=55)
	mock.ExpectQuery(`(?s)SELECT user_id, COALESCE\(source_user_id, 0\)\s+FROM user_affiliate_ledger\s+WHERE source_order_id = \$1 AND action = 'accrue'`).
		WithArgs(int64(501)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "source_user_id"}).AddRow(int64(55), int64(101)))
	mock.ExpectQuery(`(?s)SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision\s+FROM user_affiliates\s+WHERE user_id = \$1`).
		WithArgs(int64(55)).
		WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(1.0, 1.0, 10.0))
	mock.ExpectQuery(`(?s)WITH matured_rows AS`).
		WithArgs(int64(55)).
		WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
	mock.ExpectQuery(`(?s)SELECT amount::double precision,\s+\(frozen_until IS NOT NULL\),.*FROM user_affiliate_ledger\s+WHERE source_order_id = \$1 AND user_id = \$2 AND action = 'accrue'`).
		WithArgs(int64(501), int64(55)).
		WillReturnRows(sqlmock.NewRows([]string{"amount", "is_frozen", "subsite_id", "comm", "bal"}).
			AddRow(10.0, true, int64(7), "4.00000000", "2.00000000"))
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
	mock.ExpectQuery(`(?s)SELECT DISTINCT l\.user_id\s+FROM user_affiliate_ledger l`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"user_id"}))
	mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
		WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(true))
	mock.ExpectQuery(`(?s)FROM user_affiliates\s+WHERE user_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{10})).WillReturnRows(sqlmock.NewRows([]string{"user_id", "q", "f", "h"}))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM users\s+WHERE id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{10, 101})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig"}).
			AddRow(int64(10), "10.00000000", nil, "user", "0.00000000").
			AddRow(int64(101), "30.00000000", int64(7), "user", "0.00000000"))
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
	mock.ExpectQuery(`(?s)FROM deposit_transactions d.*FOR UPDATE OF d`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "prior_cb"}))
	mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1`).
		WithArgs("30.00000000", int64(101), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1`).
		WithArgs("30.00000000", int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)INSERT INTO subsite_offline_clawbacks.*RETURNING id`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1001)))
	mock.ExpectQuery(`(?s)SELECT user_id, COALESCE\(source_user_id, 0\)\s+FROM user_affiliate_ledger`).
		WithArgs(int64(601)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "source_user_id"}).AddRow(int64(88), int64(101)))
	mock.ExpectRollback()

	// Attempt 1: now includes extraInviterID=88 in canonical ASC lock order [10, 88] and [10, 88, 101]!
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(true))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT inviter_id FROM user_affiliates WHERE user_id = $1`)).
		WithArgs(int64(101)).WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`(?s)SELECT DISTINCT l\.user_id\s+FROM user_affiliate_ledger l`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"user_id"}))
	mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
		WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(true))
	mock.ExpectQuery(`(?s)FROM user_affiliates\s+WHERE user_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{10, 88})).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "q", "f", "h"}).AddRow(int64(88), 3.0, 0.0, 3.0))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM users\s+WHERE id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{10, 88, 101})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig"}).
			AddRow(int64(10), "10.00000000", nil, "user", "0.00000000").
			AddRow(int64(88), "5.00000000", int64(7), "user", "0.00000000").
			AddRow(int64(101), "30.00000000", int64(7), "user", "0.00000000"))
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
	mock.ExpectQuery(`(?s)FROM deposit_transactions d.*FOR UPDATE OF d`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "prior_cb"}))
	mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1`).
		WithArgs("30.00000000", int64(101), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1`).
		WithArgs("30.00000000", int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)INSERT INTO subsite_offline_clawbacks.*RETURNING id`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1002)))
	mock.ExpectQuery(`(?s)SELECT user_id, COALESCE\(source_user_id, 0\)\s+FROM user_affiliate_ledger`).
		WithArgs(int64(601)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "source_user_id"}).AddRow(int64(88), int64(101)))
	mock.ExpectQuery(`(?s)SELECT aff_quota::double precision.*FROM user_affiliates`).
		WithArgs(int64(88)).WillReturnRows(sqlmock.NewRows([]string{"q", "f", "h"}).AddRow(3.0, 0.0, 3.0))
	mock.ExpectQuery(`(?s)WITH matured_rows AS`).
		WithArgs(int64(88)).WillReturnRows(sqlmock.NewRows([]string{"m"}).AddRow(0.0))
	mock.ExpectQuery(`(?s)SELECT amount::double precision.*FROM user_affiliate_ledger`).
		WithArgs(int64(601), int64(88)).
		WillReturnRows(sqlmock.NewRows([]string{"amount", "is_frozen", "subsite_id", "comm", "bal"}).AddRow(3.0, false, int64(7), "0.00000000", "0.00000000"))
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
	mock.ExpectQuery(`(?s)SELECT DISTINCT l\.user_id\s+FROM user_affiliate_ledger l`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"user_id"}))
	mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
		WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(true))
	mock.ExpectQuery(`(?s)FROM user_affiliates\s+WHERE user_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{10})).WillReturnRows(sqlmock.NewRows([]string{"user_id", "q", "f", "h"}))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM users\s+WHERE id = ANY\(\$1\) AND deleted_at IS NULL\s+ORDER BY id ASC\s+FOR UPDATE`).
		WithArgs(pq.Array([]int64{10, 101})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "status", "subsite_id", "role", "pre_mig"}).
			AddRow(int64(10), "50.00000000", "active", nil, "user", "0.00000000").
			AddRow(int64(101), "50.00000000", "active", int64(7), "user", "0.00000000"))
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
	mock.ExpectQuery(`(?s)FROM deposit_transactions d.*FOR UPDATE OF d`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "prior_cb"}))
	mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1`).
		WithArgs("50.00000000", int64(101), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1`).
		WithArgs("35.00000000", int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)INSERT INTO subsite_offline_clawbacks.*RETURNING id`).
		WithArgs(int64(7), int64(101), int64(10), int64(10), "dr:b:k-dr-online-1", true, "0.00000000", "50.00000000", "0.00000000", "35.00000000", "15.00000000", "disable all").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(2001)))
	mock.ExpectQuery(`(?s)SELECT user_id, COALESCE\(source_user_id, 0\)\s+FROM user_affiliate_ledger`).
		WithArgs(int64(701)).WillReturnError(sql.ErrNoRows)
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
