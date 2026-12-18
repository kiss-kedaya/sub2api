//go:build unit

package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestUnifiedLedger_AccrueQuotaWithCap_ActiveAndSuspendedOwnerRouteToSubsiteWallet(t *testing.T) {
	ctx := context.Background()
	orderID := int64(9001)
	frozenUntil := time.Now().UTC().Add(72 * time.Hour).Truncate(time.Second)

	t.Run("active owner credits subsite_wallets frozen_commission with 72h thaw_at and preserves NULL ual.subsite_id", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		// L1: subsites(SHARE) identifies active owned subsite #10
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(10), "active"))
		// L2: user_affiliates(FOR UPDATE)
		mock.ExpectQuery(`SELECT user_id FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(7)))
		// Only aff_history_quota is updated (aff_quota and aff_frozen_quota untouched!)
		mock.ExpectExec(`UPDATE user_affiliates SET aff_history_quota = aff_history_quota \+ \$1, updated_at = NOW\(\) WHERE user_id = \$2`).
			WithArgs(5.0, int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// ual.wallet_target='subsite', ual.wallet_subsite_id=10, ual.subsite_id remains NULL (main-site invitee!)
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'subsite', \$6.*RETURNING id, frozen_until`).
			WithArgs(int64(7), 5.0, int64(8), int64(9001), 72, int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "frozen_until"}).AddRow(int64(701), frozenUntil))
		// L4: subsite_wallets + subsite_commission_ledger (funding_scope='affiliate', source_type='main_site_invite_rebate')
		mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, debt_balance::text, total_earned::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt", "earned"}).AddRow("2.00000000", "10.00000000", "0.00000000", "12.00000000"))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_commission_ledger.*RETURNING id`).
			WithArgs(int64(10), service.SubsiteLedgerSourceMainSiteInviteRebate, "aff:accrue:701", int64(8), int64(9001), service.SubsiteCommissionFundingScopeAffiliate, "5.00000000", service.SubsiteLedgerStatusFrozen, frozenUntil, sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(301)))
		mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET frozen_commission = \$1,\s+total_earned = \$2`).
			WithArgs("7.00000000", "17.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		applied, err := repo.AccrueQuotaWithCap(ctx, 7, 8, 5.0, 72, &orderID, 0)
		require.NoError(t, err)
		require.InDelta(t, 5.0, applied, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("suspended owner with 0 freeze hours routes to subsite_wallets and offsets debt_balance first", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(10), "suspended"))
		mock.ExpectQuery(`SELECT user_id FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(7)))
		mock.ExpectExec(`UPDATE user_affiliates SET aff_history_quota = aff_history_quota \+ \$1, updated_at = NOW\(\) WHERE user_id = \$2`).
			WithArgs(10.0, int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'subsite', \$5.*RETURNING id, frozen_until`).
			WithArgs(int64(7), 10.0, int64(8), int64(9001), int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "frozen_until"}).AddRow(int64(702), nil))
		mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Existing debt = 3.00 -> offsets 3.00 first, adds 7.00 to available_commission!
		mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, debt_balance::text, total_earned::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt", "earned"}).AddRow("0.00000000", "0.00000000", "3.00000000", "5.00000000"))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_commission_ledger.*RETURNING id`).
			WithArgs(int64(10), service.SubsiteLedgerSourceMainSiteInviteRebate, "aff:accrue:702", int64(8), int64(9001), service.SubsiteCommissionFundingScopeAffiliate, "10.00000000", service.SubsiteLedgerStatusThawed, sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(302)))
		mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET available_commission = \$1,\s+debt_balance = \$2,\s+total_earned = \$3`).
			WithArgs("7.00000000", "0.00000000", "15.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		applied, err := repo.AccrueQuotaWithCap(ctx, 7, 8, 10.0, 0, &orderID, 0)
		require.NoError(t, err)
		require.InDelta(t, 10.0, applied, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestUnifiedLedger_AccrueSubsiteSplitQuotaWithCap_OwnerInviterRoutesToSubsiteWallet(t *testing.T) {
	ctx := context.Background()
	orderID := int64(9101)
	frozenUntil := time.Now().UTC().Add(72 * time.Hour).Truncate(time.Second)

	repo, mock := newMockAffiliateRepo(t)
	mock.ExpectBegin()
	// L1: inviter 900 IS the owner of subsite 10
	mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended'\)\s+LIMIT 1\s+FOR SHARE`).
		WithArgs(int64(900)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(10), "active"))
	// L2: user_affiliates
	mock.ExpectQuery(`SELECT user_id FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
		WithArgs(int64(900)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(900)))
	// L4: subsite_wallets(10) locked ONCE before L6 users(900)
	mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
		WithArgs(int64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"avail", "withdrawn", "debt"}).AddRow("5.00000000", "0.00000000", "0.00000000"))
	// L6: owner users(900)
	mock.ExpectQuery(`SELECT balance::text, frozen_balance::text FROM users WHERE id = \$1 AND deleted_at IS NULL FOR UPDATE`).
		WithArgs(int64(900)).
		WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance"}).AddRow("10.00000000", "0.00000000"))
	mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
		WithArgs(int64(900)).
		WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
	// Deduct excess (4.00 from commission, 0 from balance)
	mock.ExpectExec(`UPDATE subsite_wallets SET available_commission = \$1, total_withdrawn = \$2, updated_at = NOW\(\) WHERE subsite_id = \$3`).
		WithArgs("1.00000000", "4.00000000", int64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	// Update user_affiliates: history ONLY (no aff_quota / aff_frozen_quota!)
	mock.ExpectExec(`UPDATE user_affiliates SET aff_history_quota = aff_history_quota \+ \$1, updated_at = NOW\(\) WHERE user_id = \$2`).
		WithArgs("7.00000000", int64(900)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	// Insert ual with wallet_target='subsite', wallet_subsite_id=10, subsite_id=10
	mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'subsite', \$11.*RETURNING id, frozen_until`).
		WithArgs(int64(900), "7.00000000", int64(8), int64(9101), 72, "3.00000000", "4.00000000", int64(10), "4.00000000", "0.00000000", int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "frozen_until"}).AddRow(int64(710), frozenUntil))
	// Credit unified subsite_wallets (WalletAlreadyLocked=true -> SELECT without FOR UPDATE)
	mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, debt_balance::text, total_earned::text FROM subsite_wallets WHERE subsite_id = \$1`).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt", "earned"}).AddRow("0.00000000", "1.00000000", "0.00000000", "5.00000000"))
	mock.ExpectQuery(`(?s)INSERT INTO subsite_commission_ledger.*RETURNING id`).
		WithArgs(int64(10), service.SubsiteLedgerSourceSubsiteInviteRebate, "aff:accrue:710", int64(8), int64(9101), service.SubsiteCommissionFundingScopeAffiliate, "7.00000000", service.SubsiteLedgerStatusFrozen, frozenUntil, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(310)))
	mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET frozen_commission = \$1,\s+total_earned = \$2`).
		WithArgs("7.00000000", "12.00000000", int64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	// Insert invite_rebate_excess audit row
	mock.ExpectExec(`(?s)INSERT INTO subsite_commission_ledger`).
		WithArgs(int64(10), service.SubsiteLedgerSourceInviteRebateExcess, "aff:ledger:710", int64(900), int64(9101), "-4.00000000", service.SubsiteLedgerStatusSettled, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	res, err := repo.AccrueSubsiteSplitQuotaWithCap(ctx, service.AffiliateSubsiteSplitAccrualInput{
		InviterID:            900,
		InviteeUserID:        8,
		SubsiteID:            10,
		OwnerUserID:          900,
		PlatformAmount:       decimal.NewFromInt(3),
		OwnerExcessAmount:    decimal.NewFromInt(4),
		EffectiveRatePercent: 7,
		BaselineRatePercent:  3,
		FreezeHours:          72,
		SourceOrderID:        &orderID,
	})
	require.NoError(t, err)
	require.InDelta(t, 7.0, res.TotalAccrued, 1e-9)
	require.InDelta(t, 4.0, res.OwnerCommissionDeducted, 1e-9)
	require.Zero(t, res.OwnerBalanceDeducted)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUnifiedLedger_AccrueAdminBalanceRebate_ActiveOwnerRoutesToSubsiteWallet(t *testing.T) {
	ctx := context.Background()
	frozenUntil := time.Now().UTC().Add(72 * time.Hour).Truncate(time.Second)
	repo, mock := newMockAffiliateRepo(t)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(adminBalanceRebateAdvisoryLockSQL)).
		WithArgs(int64(42)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)INSERT INTO payment_audit_logs.*ON CONFLICT \(order_id, action\) DO NOTHING.*RETURNING id`).
		WithArgs("admin_balance:801", service.AdminBalanceRebateAuditActionApplied, sqlmock.AnyArg(), service.AdminBalanceRebateAuditActionSkipped).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9801)))
	mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(value\), 0\)::text\s+FROM redeem_codes.*type = 'admin_balance'`).
		WithArgs(int64(42)).WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("100.00000000"))
	mock.ExpectQuery(`(?s)SELECT id\s+FROM redeem_codes.*type = 'admin_balance'\s+AND value > 0`).
		WithArgs(int64(42)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(801)))
	mock.ExpectQuery(`(?s)SELECT ual\.id\s+FROM user_affiliates ua\s+JOIN user_affiliate_ledger ual`).
		WithArgs(int64(42)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`(?s)SELECT id, order_id, detail\s+FROM payment_audit_logs`).
		WithArgs(pq.Array([]string{"admin_balance:801"}), service.AdminBalanceRebateAuditActionApplied).
		WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "detail"}).AddRow(int64(9801), "admin_balance:801", `{"status":"reserved"}`))
	// L1: inviter 7 owns active subsite #15
	mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended'\)\s+LIMIT 1\s+FOR SHARE`).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(15), "active"))
	// L2: user_affiliates
	mock.ExpectQuery(`SELECT user_id FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(7)))
	// Only history increments
	mock.ExpectExec(`UPDATE user_affiliates SET aff_history_quota = aff_history_quota \+ \$1, updated_at = NOW\(\) WHERE user_id = \$2`).
		WithArgs("10.00000000", int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'subsite', \$10.*RETURNING id, frozen_until`).
		WithArgs(int64(7), "10.00000000", int64(42), 72, "10.00000000", "0.00000000", nil, "0.00000000", "0.00000000", int64(15)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "frozen_until"}).AddRow(int64(7801), frozenUntil))
	// L4: credit subsite_wallets #15
	mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
		WithArgs(int64(15)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, debt_balance::text, total_earned::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
		WithArgs(int64(15)).WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt", "earned"}).AddRow("0.00000000", "0.00000000", "0.00000000", "0.00000000"))
	mock.ExpectQuery(`(?s)INSERT INTO subsite_commission_ledger.*RETURNING id`).
		WithArgs(int64(15), service.SubsiteLedgerSourceMainSiteInviteRebate, "aff:accrue:7801", int64(42), nil, service.SubsiteCommissionFundingScopeAffiliate, "10.00000000", service.SubsiteLedgerStatusFrozen, frozenUntil, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(3801)))
	mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET frozen_commission = \$1,\s+total_earned = \$2`).
		WithArgs("10.00000000", "10.00000000", int64(15)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE payment_audit_logs SET detail = \$1 WHERE id = \$2`).
		WithArgs(sqlmock.AnyArg(), int64(9801)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`(?s)INSERT INTO payment_audit_logs.*ON CONFLICT \(order_id, action\) DO UPDATE SET detail = EXCLUDED\.detail`).
		WithArgs("aff_ledger:7801", service.AdminBalanceRebateAuditActionLedger, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	res, err := repo.AccrueAdminBalanceRebate(ctx, service.AffiliateAdminBalanceAccrualRepoInput{
		AdjustmentID:         801,
		SourceRefID:          "admin_balance:801",
		InviterID:            7,
		InviteeUserID:        42,
		Principal:            decimal.NewFromInt(100),
		PlatformAmount:       decimal.NewFromInt(10),
		EffectiveRatePercent: 10,
		BaselineRatePercent:  10,
		FreezeHours:          72,
	})
	require.NoError(t, err)
	require.InDelta(t, 10.0, res.TotalAccrued, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUnifiedLedger_ReverseQuotaForOrderDetailed_CaseA_And_CaseB_CrossMerge(t *testing.T) {
	ctx := context.Background()

	t.Run("Case A: wallet_target=subsite reverses frozen -> avail -> debt in subsite_wallets and never touches users.balance", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT user_id, COALESCE\(source_user_id, 0\)`).
			WithArgs(int64(9201)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "source_user_id"}).AddRow(int64(7), int64(8)))
		// L1: subsites(SHARE)
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(10), "active"))
		// L2: user_affiliates (zero avail/frozen, history=10)
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(0.0, 0.0, 10.0))
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		// L3a: ual accrue row has wallet_target='subsite', wallet_subsite_id=10
		mock.ExpectQuery(`(?s)SELECT id, amount::double precision, \(frozen_until IS NOT NULL\)`).
			WithArgs(int64(9201), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "is_frozen", "subsite_id", "wallet_target", "wallet_subsite_id", "comm", "bal"}).
				AddRow(int64(7201), 10.0, true, nil, "subsite", int64(10), "0", "0"))
		mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(ABS\(amount\)\), 0\)::double precision`).
			WithArgs(int64(9201), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"rev", "comm", "bal"}).AddRow(0.0, "0", "0"))
		// L3b: lock matching subsite_commission_ledger rows BEFORE L4 subsite_wallets (4.00 still frozen)
		mock.ExpectQuery(`(?s)SELECT id, source_ref_id, spread_amount::text, reversed_amount::text, status\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'`).
			WithArgs(int64(10), pq.Array([]string{"aff:accrue:7201", "aff:merge:frozen:7201"})).
			WillReturnRows(sqlmock.NewRows([]string{"id", "source_ref_id", "spread_amount", "reversed_amount", "status"}).
				AddRow(int64(501), "aff:accrue:7201", "4.00000000", "0.00000000", "frozen"))
		// L4: lock subsite_wallets(10) in canonical ASC order before L6 users, then read inside reverseAffiliateRebateFromSubsiteWalletTx
		mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
			WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"avail", "withdrawn", "debt"}).AddRow("3.00000000", "0.00000000", "0.00000000"))
		mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt"}).AddRow("4.00000000", "3.00000000", "0.00000000"))
		// Marks SCL row #501 status='reversed' so thaw never resurrects it!
		mock.ExpectExec(`UPDATE subsite_commission_ledger SET reversed_amount = \$1, status = \$2 WHERE id = \$3`).
			WithArgs("4.00000000", service.SubsiteLedgerStatusReversed, int64(501)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET frozen_commission = \$1,\s+available_commission = \$2,\s+debt_balance = \$3`).
			WithArgs("0.00000000", "0.00000000", "3.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Snapshot balance (read-only, NO UPDATE users!)
		mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 LIMIT 1`).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(50.0))
		mock.ExpectExec(`(?s)UPDATE user_affiliates`).
			WithArgs(int64(7), 0.0, 0.0, 10.0).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*'subsite', \$12.*RETURNING id`).
			WithArgs(int64(7), -10.0, int64(8), int64(9201), 50.0, 0.0, 0.0, 0.0, nil, "0.00000000", "0.00000000", int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(7202)))
		mock.ExpectExec(`(?s)INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(10), service.SubsiteLedgerSourceAffiliateRebateReversal, "aff:rev:7202", int64(8), int64(9201), service.SubsiteCommissionFundingScopeAffiliate, "-10.00000000", "10.00000000", service.SubsiteLedgerStatusReversed, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(`(?s)UPDATE user_affiliate_ledger\s+SET frozen_until = NULL`).
			WithArgs(int64(9201), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		detail, err := repo.ReverseQuotaForOrderDetailed(ctx, 9201, 1.0)
		require.NoError(t, err)
		require.InDelta(t, 10.0, detail.TotalReversed, 1e-9)
		require.InDelta(t, 4.0, detail.FrozenDeducted, 1e-9)
		require.InDelta(t, 6.0, detail.QuotaDeducted, 1e-9)
		require.Zero(t, detail.BalanceDeducted)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Case B: cross-merge historical affiliate accrual overflows into subsite_wallets instead of users.balance", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT user_id, COALESCE\(source_user_id, 0\)`).
			WithArgs(int64(9202)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "source_user_id"}).AddRow(int64(7), int64(8)))
		// Inviter 7 now owns active subsite 10 (funds were merged into subsite_wallets)
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(10), "active"))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(0.0, 0.0, 8.0))
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		// Historical row had wallet_target='affiliate' (pre-subsite), already thawed before merge
		mock.ExpectQuery(`(?s)SELECT id, amount::double precision, \(frozen_until IS NOT NULL\)`).
			WithArgs(int64(9202), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "is_frozen", "subsite_id", "wallet_target", "wallet_subsite_id", "comm", "bal"}).
				AddRow(int64(7203), 8.0, false, nil, "affiliate", nil, "0", "0"))
		mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(ABS\(amount\)\), 0\)::double precision`).
			WithArgs(int64(9202), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"rev", "comm", "bal"}).AddRow(0.0, "0", "0"))
		// L4: subsite_wallets(10) has 15.00 avail -> deducts 8.00 cleanly, leaves users.balance untouched!
		mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
			WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"avail", "withdrawn", "debt"}).AddRow("15.00000000", "0.00000000", "0.00000000"))
		mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt"}).AddRow("0.00000000", "15.00000000", "0.00000000"))
		mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET frozen_commission = \$1,\s+available_commission = \$2,\s+debt_balance = \$3`).
			WithArgs("0.00000000", "7.00000000", "0.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 LIMIT 1`).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(100.0))
		mock.ExpectExec(`(?s)UPDATE user_affiliates`).
			WithArgs(int64(7), 0.0, 0.0, 8.0).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*'subsite', \$12.*RETURNING id`).
			WithArgs(int64(7), -8.0, int64(8), int64(9202), 100.0, 0.0, 0.0, 0.0, nil, "0.00000000", "0.00000000", int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(7204)))
		mock.ExpectExec(`(?s)INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(10), service.SubsiteLedgerSourceAffiliateRebateReversal, "aff:rev:7204", int64(8), int64(9202), service.SubsiteCommissionFundingScopeAffiliate, "-8.00000000", "8.00000000", service.SubsiteLedgerStatusReversed, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		detail, err := repo.ReverseQuotaForOrderDetailed(ctx, 9202, 1.0)
		require.NoError(t, err)
		require.InDelta(t, 8.0, detail.TotalReversed, 1e-9)
		require.Zero(t, detail.BalanceDeducted)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestUnifiedLedger_ReverseAdminBalanceRebateDetailed_SubsiteWalletRouted(t *testing.T) {
	ctx := context.Background()
	repo, mock := newMockAffiliateRepo(t)
	origBytes, err := json.Marshal(adminBalanceRebateAuditDetail{
		AdjustmentID:      850,
		InviteeUserID:     42,
		InviterID:         7,
		AffiliateLedgerID: 7850,
		PrincipalAmount:   "100.00000000",
		RebateAmount:      "10.00000000",
		PlatformAmount:    "10.00000000",
		ReversedPrincipal: "0.00000000",
		ReversedRebate:    "0.00000000",
	})
	require.NoError(t, err)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(adminBalanceRebateAdvisoryLockSQL)).
		WithArgs(int64(42)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT 1 FROM payment_audit_logs WHERE order_id = \$1 AND action = \$2 LIMIT 1`).
		WithArgs("admin_balance_revoke:851", service.AdminBalanceRebateAuditActionReversed).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}))
	mock.ExpectQuery(`(?s)SELECT id\s+FROM redeem_codes`).
		WithArgs(int64(42)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(850)))
	mock.ExpectQuery(`(?s)SELECT ual\.id\s+FROM user_affiliates ua\s+JOIN user_affiliate_ledger ual`).
		WithArgs(int64(42)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`(?s)SELECT id, order_id, detail\s+FROM payment_audit_logs`).
		WithArgs(pq.Array([]string{"admin_balance:850"}), service.AdminBalanceRebateAuditActionApplied).
		WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "detail"}).AddRow(int64(9850), "admin_balance:850", string(origBytes)))
	// L1: inviter 7 owns active subsite 15
	mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended'\)\s+LIMIT 1\s+FOR SHARE`).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(15), "active"))
	// L2: user_affiliates
	mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"q", "f", "h"}).AddRow(0.0, 0.0, 10.0))
	mock.ExpectQuery(`(?s)WITH matured_rows AS`).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"m"}).AddRow(0.0))
	// L3a: ual row targets subsite 15
	mock.ExpectQuery(`(?s)SELECT id, \(frozen_until IS NOT NULL\), COALESCE\(wallet_target, 'affiliate'\), wallet_subsite_id\s+FROM user_affiliate_ledger`).
		WithArgs(pq.Array([]int64{7850}), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "is_frozen", "wallet_target", "wallet_subsite_id"}).AddRow(int64(7850), true, "subsite", int64(15)))
	// L3b: lock SCL rows for subsite 15 BEFORE L4 subsite_wallets
	mock.ExpectQuery(`(?s)SELECT id, source_ref_id, spread_amount::text, reversed_amount::text, status\s+FROM subsite_commission_ledger`).
		WithArgs(int64(15), pq.Array([]string{"aff:accrue:7850", "aff:merge:frozen:7850"})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "ref", "spread", "rev", "status"}).AddRow(int64(5850), "aff:accrue:7850", "10.00000000", "0.00000000", "frozen"))
	// L4: subsite_wallets 15 locked in ASC order, then read by reverseAffiliateRebateFromSubsiteWalletTx
	mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
		WithArgs(int64(15)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
		WithArgs(int64(15)).WillReturnRows(sqlmock.NewRows([]string{"a", "w", "d"}).AddRow("0.00000000", "0.00000000", "0.00000000"))
	mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1`).
		WithArgs(int64(15)).WillReturnRows(sqlmock.NewRows([]string{"f", "a", "d"}).AddRow("10.00000000", "0.00000000", "0.00000000"))
	mock.ExpectExec(`UPDATE subsite_commission_ledger SET reversed_amount = \$1, status = \$2 WHERE id = \$3`).
		WithArgs("10.00000000", service.SubsiteLedgerStatusReversed, int64(5850)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET frozen_commission = \$1,\s+available_commission = \$2,\s+debt_balance = \$3`).
		WithArgs("0.00000000", "0.00000000", "0.00000000", int64(15)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 LIMIT 1`).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(20.0))
	mock.ExpectExec(`(?s)UPDATE user_affiliates`).
		WithArgs(int64(7), "0.00000000", "0.00000000", "10.00000000").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE payment_audit_logs SET detail = \$1 WHERE id = \$2`).
		WithArgs(sqlmock.AnyArg(), int64(9850)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`(?s)INSERT INTO payment_audit_logs.*ON CONFLICT \(order_id, action\) DO UPDATE`).
		WithArgs("aff_ledger:7850", service.AdminBalanceRebateAuditActionLedger, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`(?s)UPDATE user_affiliate_ledger\s+SET frozen_until = NULL`).
		WithArgs(int64(7850), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*'subsite', \$11.*RETURNING id`).
		WithArgs(int64(7), "-10.00000000", int64(42), 20.0, "0.00000000", "0.00000000", "0.00000000", nil, "0.00000000", "0.00000000", int64(15)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(7851)))
	mock.ExpectExec(`(?s)INSERT INTO subsite_commission_ledger`).
		WithArgs(int64(15), service.SubsiteLedgerSourceAffiliateRebateReversal, "aff:rev:7851", int64(42), nil, service.SubsiteCommissionFundingScopeAffiliate, "-10.00000000", "10.00000000", service.SubsiteLedgerStatusReversed, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(`(?s)INSERT INTO payment_audit_logs.*ON CONFLICT \(order_id, action\) DO UPDATE`).
		WithArgs("aff_ledger:7851", service.AdminBalanceRebateAuditActionReversalLedger, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)INSERT INTO payment_audit_logs.*ON CONFLICT \(order_id, action\) DO NOTHING.*RETURNING id`).
		WithArgs("admin_balance_revoke:851", service.AdminBalanceRebateAuditActionReversed, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9851)))
	mock.ExpectCommit()

	detail, err := repo.ReverseAdminBalanceRebateDetailed(ctx, 42, decimal.NewFromInt(100), 851)
	require.NoError(t, err)
	require.InDelta(t, 10.0, detail.TotalReversed, 1e-9)
	require.InDelta(t, 10.0, detail.FrozenDeducted, 1e-9)
	require.Zero(t, detail.BalanceDeducted)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUnifiedLedger_OnlineClawback_R5_SubsiteWalletRoutedAndPrelocked(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
	ctx := context.Background()

	// Inviter 55 owns subsite 20; order #501 accrued $3.00 into wallet_subsite_id=20 (frozen).
	// Clawing back $30 of $30 online order on subsite 7 MUST:
	//   1) Discover inviter 55 AND wallet_subsite_id=20
	//   2) Lock L1 subsites(SHARE) for [10, 55] -> [7, 20]
	//   3) Lock L2 user_affiliates(ASC: [10, 55])
	//   4) Lock L3 frozen affiliate SCL for [7, 20] BEFORE L4 subsite_wallets([7, 20] ASC)
	//   5) Reverse $3.00 from subsite_wallets(20) without touching users.balance(55)!
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(true))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT inviter_id FROM user_affiliates WHERE user_id = $1`)).
		WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"inviter_id"}).AddRow(int64(55)))
	mock.ExpectQuery(`(?s)SELECT DISTINCT l\.user_id, l\.wallet_subsite_id\s+FROM user_affiliate_ledger l`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "wallet_subsite_id"}).AddRow(int64(55), int64(20)))
	mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
		WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow"}).AddRow(true))
	mock.ExpectQuery(`(?s)SELECT id, owner_user_id\s+FROM subsites\s+WHERE owner_user_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{10, 55})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "owner_user_id"}).AddRow(int64(7), int64(10)).AddRow(int64(20), int64(55)))
	mock.ExpectQuery(`(?s)FROM user_affiliates\s+WHERE user_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{10, 55})).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "q", "f", "h"}).AddRow(int64(55), 0.0, 0.0, 3.0))
	// L3 prelock across both subsites [7, 20]
	mock.ExpectQuery(`(?s)SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = ANY\(\$1\)\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'`).
		WithArgs(pq.Array([]int64{7, 20})).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9001)))
	// L4 lock both subsite_wallets in ASC order [7, 20]
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(20)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT subsite_id, debt_balance::text FROM subsite_wallets WHERE subsite_id = ANY\(\$1\) ORDER BY subsite_id ASC FOR UPDATE`).
		WithArgs(pq.Array([]int64{7, 20})).
		WillReturnRows(sqlmock.NewRows([]string{"subsite_id", "debt"}).AddRow(int64(7), "0.00000000").AddRow(int64(20), "0.00000000"))
	mock.ExpectQuery(`(?s)FROM users\s+WHERE id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{10, 55, 101})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig", "deleted_at"}).
			AddRow(int64(10), "50.00000000", nil, "user", "0.00000000", nil).
			AddRow(int64(55), "10.00000000", nil, "user", "0.00000000", nil).
			AddRow(int64(101), "30.00000000", int64(7), "user", "0.00000000", nil))
	mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
		WithArgs(int64(7), "k-r5-subsite").WillReturnError(sql.ErrNoRows)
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
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "refund_amount", "prior_cb"}).AddRow(int64(501), "30.00000000", "0.00000000", "0.00000000"))
	mock.ExpectQuery(`(?s)FROM payment_audit_logs\s+WHERE order_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]string{"501"})).WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail"}))
	mock.ExpectQuery(`(?s)FROM deposit_transactions d.*FOR UPDATE OF d`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "prior_cb"}))
	mock.ExpectQuery(`(?s)FROM users u\s+WHERE u\.id = \$2`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"inv", "adm", "main", "reb"}).AddRow("0", "0", "0", "0"))
	mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1`).
		WithArgs("30.00000000", int64(101), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1`).
		WithArgs("30.00000000", int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)INSERT INTO subsite_offline_clawbacks.*RETURNING id`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(5001)))
	mock.ExpectQuery(`(?s)SELECT source_order_id, user_id, COALESCE\(source_user_id, 0\), wallet_subsite_id\s+FROM user_affiliate_ledger`).
		WithArgs(pq.Array([]int64{501})).
		WillReturnRows(sqlmock.NewRows([]string{"oid", "uid", "src", "wsid"}).AddRow(int64(501), int64(55), int64(101), int64(20)))
	mock.ExpectQuery(`(?s)SELECT aff_quota::double precision.*FROM user_affiliates`).
		WithArgs(int64(55)).WillReturnRows(sqlmock.NewRows([]string{"q", "f", "h"}).AddRow(0.0, 0.0, 3.0))
	mock.ExpectQuery(`(?s)WITH matured_rows AS`).
		WithArgs(int64(55)).WillReturnRows(sqlmock.NewRows([]string{"m"}).AddRow(0.0))
	mock.ExpectQuery(`(?s)SELECT id,\s+amount::double precision.*FROM user_affiliate_ledger`).
		WithArgs(int64(501), int64(55)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "is_frozen", "subsite_id", "wallet_target", "wallet_subsite_id", "comm", "bal"}).
			AddRow(int64(601), 3.0, true, int64(7), "subsite", int64(20), "0.00000000", "0.00000000"))
	mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(ABS\(amount\)\), 0\)::double precision`).
		WithArgs(int64(501), int64(55)).
		WillReturnRows(sqlmock.NewRows([]string{"rev", "comm", "bal"}).AddRow(0.0, "0.00000000", "0.00000000"))
	// Reverse from subsite_wallets(20) (WalletAlreadyLocked=true!): must only re-lock
	// still-frozen SCL rows that were prelocked at L3; thawed rows must NOT be locked
	// after the L4 wallet lock (prevents AB-BA deadlock with order/admin reversals).
	mock.ExpectQuery(`(?s)SELECT id, source_ref_id, spread_amount::text, reversed_amount::text, status\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND source_ref_id = ANY\(\$2\)\s+AND status = 'frozen'`).
		WithArgs(int64(20), pq.Array([]string{"aff:accrue:601", "aff:merge:frozen:601"})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "ref", "spread", "rev", "status"}).AddRow(int64(9001), "aff:accrue:601", "3.00000000", "0.00000000", "frozen"))
	mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1`).
		WithArgs(int64(20)).WillReturnRows(sqlmock.NewRows([]string{"f", "a", "d"}).AddRow("3.00000000", "0.00000000", "0.00000000"))
	mock.ExpectExec(`UPDATE subsite_commission_ledger SET reversed_amount = \$1, status = \$2 WHERE id = \$3`).
		WithArgs("3.00000000", service.SubsiteLedgerStatusReversed, int64(9001)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET frozen_commission = \$1,\s+available_commission = \$2,\s+debt_balance = \$3`).
		WithArgs("0.00000000", "0.00000000", "0.00000000", int64(20)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 LIMIT 1`).
		WithArgs(int64(55)).WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(10.0))
	mock.ExpectExec(`(?s)UPDATE user_affiliates`).
		WithArgs(int64(55), 0.0, 0.0, 3.0).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*'subsite', \$12.*RETURNING id`).
		WithArgs(int64(55), -3.0, int64(101), int64(501), 10.0, 0.0, 0.0, 0.0, int64(7), "0.00000000", "0.00000000", int64(20)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(602)))
	mock.ExpectExec(`(?s)INSERT INTO subsite_commission_ledger`).
		WithArgs(int64(20), service.SubsiteLedgerSourceAffiliateRebateReversal, "aff:rev:602", int64(101), int64(501), service.SubsiteCommissionFundingScopeAffiliate, "-3.00000000", "3.00000000", service.SubsiteLedgerStatusReversed, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(`(?s)UPDATE user_affiliate_ledger\s+SET frozen_until = NULL`).
		WithArgs(int64(501), int64(55)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`(?s)INSERT INTO subsite_online_order_clawbacks`).
		WithArgs(int64(7), int64(5001), int64(101), service.SubsiteOnlineClawbackSourcePaymentOrder, int64(501), "30.00000000", "3.00000000").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	res, err := repo.ClawbackUserBalanceAtomic(ctx, service.SubsiteBalanceClawbackAtomicInput{
		SubsiteID: 7, OwnerUserID: 10, ActorUserID: 10, TargetUserID: 101,
		Amount: decimal.NewFromInt(30), Reason: "r5 subsite", IdempotencyKey: "k-r5-subsite",
	})
	require.NoError(t, err)
	require.InDelta(t, 3.0, res.RebateReversed, 1e-9)
	require.Zero(t, res.RebateBalanceDeducted)
	require.Empty(t, res.OnlineRebateBalanceDeltas)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUnifiedLedger_MergeOwnerAffiliateWalletIntoSubsiteAtomic_IdempotentAndPreservesFrozenUntil(t *testing.T) {
	ctx := context.Background()
	f1 := time.Now().UTC().Add(36 * time.Hour).Truncate(time.Second)
	f2 := time.Now().UTC().Add(60 * time.Hour).Truncate(time.Second)

	t.Run("merges available (debt-offset first) and 2 unmatured frozen rows preserving exact frozen_until", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		// L0 advisory -> L1 subsites(SHARE) -> L2 user_affiliates -> L3 ual -> L4 subsite_wallets
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(7), "active"))
		mock.ExpectQuery(`SELECT aff_quota::text, aff_frozen_quota::text, aff_history_quota::text\s+FROM user_affiliates\s+WHERE user_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"q", "f", "h"}).AddRow("12.00000000", "9.00000000", "30.00000000"))
		// Pre-merge thaw of matured rows returns 0
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		// L3: lock unmatured frozen rows (row 101 order 501 amount 6.00 with 1.00 prior reversal -> net 5.00; row 102 null order sofr amount 4.00 -> net 4.00)
		mock.ExpectQuery(`(?s)SELECT ual\.id,\s+ual\.amount::text.*WHERE ual\.user_id = \$1\s+AND ual\.action = 'accrue'\s+AND ual\.wallet_target = 'affiliate'`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "source_user_id", "source_order_id", "frozen_until", "sofr_rev", "adm_rev"}).
				AddRow(int64(101), "6.00000000", int64(201), int64(501), f1, nil, nil).
				AddRow(int64(102), "4.00000000", int64(202), nil, f2, "0.00000000", nil))
		mock.ExpectQuery(`(?s)SELECT source_order_id, COALESCE\(SUM\(ABS\(amount\)\), 0\)::text\s+FROM user_affiliate_ledger\s+WHERE user_id = \$1\s+AND action = 'refund_reversal'\s+AND wallet_target = 'affiliate'`).
			WithArgs(int64(10), pq.Array([]int64{501})).
			WillReturnRows(sqlmock.NewRows([]string{"source_order_id", "rev"}).AddRow(int64(501), "1.00000000"))
		// L4: ensure & lock subsite_wallets(7) with debt=2.00
		mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
			WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, debt_balance::text, total_earned::text\s+FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"f", "a", "d", "e"}).AddRow("1.00000000", "5.00000000", "2.00000000", "10.00000000"))
		// Insert 2 frozen SCL rows preserving EXACT f1 and f2, then update ual wallet_target='subsite'
		mock.ExpectQuery(`(?s)INSERT INTO subsite_commission_ledger.*ON CONFLICT \(source_type, source_ref_id\) DO NOTHING\s+RETURNING id`).
			WithArgs(int64(7), service.SubsiteLedgerSourceAffiliateWalletMerge, "aff:merge:frozen:101", int64(201), int64(501), service.SubsiteCommissionFundingScopeAffiliate, "5.00000000", service.SubsiteLedgerStatusFrozen, f1, sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(4001)))
		mock.ExpectExec(`UPDATE user_affiliate_ledger\s+SET wallet_target = 'subsite', wallet_subsite_id = \$1, updated_at = NOW\(\)\s+WHERE id = \$2`).
			WithArgs(int64(7), int64(101)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_commission_ledger.*ON CONFLICT \(source_type, source_ref_id\) DO NOTHING\s+RETURNING id`).
			WithArgs(int64(7), service.SubsiteLedgerSourceAffiliateWalletMerge, "aff:merge:frozen:102", int64(202), nil, service.SubsiteCommissionFundingScopeAffiliate, "4.00000000", service.SubsiteLedgerStatusFrozen, f2, sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(4002)))
		mock.ExpectExec(`UPDATE user_affiliate_ledger\s+SET wallet_target = 'subsite', wallet_subsite_id = \$1, updated_at = NOW\(\)\s+WHERE id = \$2`).
			WithArgs(int64(7), int64(102)).WillReturnResult(sqlmock.NewResult(0, 1))
		// Audit merge_to_subsite row in ual (-21.00 = -(12 avail + 9 frozen)), preserving history=30
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*RETURNING id`).
			WithArgs(int64(10), service.AffiliateLedgerActionMergeToSubsite, "-21.00000000", "30.00000000", int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9900)))
		// Available merge row in SCL
		mock.ExpectExec(`(?s)INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(7), service.SubsiteLedgerSourceAffiliateWalletMerge, "aff:merge:avail:10:7:9900", int64(10), service.SubsiteCommissionFundingScopeAffiliate, "12.00000000", service.SubsiteLedgerStatusThawed, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		// Wallet update: frozen=1+9=10, debt 2->0, avail=5+(12-2)=15, earned=10+21=31
		mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET frozen_commission = \$1,\s+available_commission = \$2,\s+debt_balance = \$3,\s+total_earned = \$4`).
			WithArgs("10.00000000", "15.00000000", "0.00000000", "31.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Zero user_affiliates balances (preserving aff_history_quota)
		mock.ExpectExec(`(?s)UPDATE user_affiliates\s+SET aff_quota = 0,\s+aff_frozen_quota = 0`).
			WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		res, err := repo.MergeOwnerAffiliateWalletIntoSubsiteAtomic(ctx, 10)
		require.NoError(t, err)
		require.True(t, res.Merged)
		require.Equal(t, int64(7), res.SubsiteID)
		require.InDelta(t, 12.0, res.MergedAvailable, 1e-9)
		require.InDelta(t, 9.0, res.MergedFrozen, 1e-9)
		require.Equal(t, 2, res.MigratedFrozenRows)
		require.InDelta(t, 2.0, res.DebtOffset, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("second idempotent run with zero residual balance is a clean no-op", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(7), "active"))
		mock.ExpectQuery(`SELECT aff_quota::text, aff_frozen_quota::text, aff_history_quota::text\s+FROM user_affiliates\s+WHERE user_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"q", "f", "h"}).AddRow("0.00000000", "0.00000000", "30.00000000"))
		mock.ExpectCommit()

		res, err := repo.MergeOwnerAffiliateWalletIntoSubsiteAtomic(ctx, 10)
		require.NoError(t, err)
		require.False(t, res.Merged)
		require.Equal(t, int64(7), res.SubsiteID)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestUnifiedLedger_TransferQuotaToBalance_BlockedForActiveSubsiteOwner(t *testing.T) {
	ctx := context.Background()
	repo, mock := newMockAffiliateRepo(t)

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended'\)\s+LIMIT 1\s+FOR SHARE`).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(7), "active"))
	mock.ExpectRollback()

	_, _, err := repo.TransferQuotaToBalance(ctx, 10)
	require.ErrorIs(t, err, service.ErrAffiliateWalletUnifiedToSubsite)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUnifiedLedger_ThawDueCommissionsForSubsiteAtomic_OffsetsDebtFirst(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT id, spread_amount::text, reversed_amount::text\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1 AND status = 'frozen' AND thaw_at IS NOT NULL AND thaw_at <= \$2\s+ORDER BY thaw_at ASC, id ASC\s+LIMIT \$3\s+FOR UPDATE SKIP LOCKED`).
		WithArgs(int64(7), now, 200).
		WillReturnRows(sqlmock.NewRows([]string{"id", "spread", "reversed"}).
			AddRow(int64(101), "10.00000000", "2.00000000").
			AddRow(int64(102), "5.00000000", "0.00000000"))
	mock.ExpectExec(`(?s)UPDATE subsite_commission_ledger\s+SET status = 'thawed', thawed_at = \$1\s+WHERE id = ANY\(\$2\)`).
		WithArgs(now, pq.Array([]int64{101, 102})).
		WillReturnResult(sqlmock.NewResult(0, 2))
	// Net thawed = 8 + 5 = 13; debt = 4 -> offset 4, remaining 9 + prior avail 1 = 10
	mock.ExpectQuery(`(?s)SELECT frozen_commission::text, available_commission::text, debt_balance::text\s+FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"f", "a", "d"}).AddRow("20.00000000", "1.00000000", "4.00000000"))
	mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET frozen_commission = \$1, available_commission = \$2, debt_balance = \$3`).
		WithArgs("7.00000000", "10.00000000", "0.00000000", int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	res, err := repo.ThawDueCommissionsForSubsiteAtomic(context.Background(), 7, now, 200)
	require.NoError(t, err)
	require.Equal(t, 2, res.ThawedCount)
	require.Equal(t, "13.00000000", res.ThawedAmount.StringFixed(8))
	require.Equal(t, "4.00000000", res.DebtOffset.StringFixed(8))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUnifiedLedger_ListCommissionLedger_MasksMainSiteAndCrossSubsiteEmails(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
	now := time.Now().UTC()

	// Owner view (subsiteID=7):
	//  - Row 1: main_site_invite_rebate (main-site invitee) -> MUST be masked!
	//  - Row 2: affiliate_rebate_reversal for another subsite user (u.subsite_id=99) -> MUST be masked!
	//  - Row 3: subsite_invite_rebate for own subsite member (u.subsite_id=7) -> unmasked!
	//  - Row 4: affiliate_wallet_merge for owner self (u.id == s.owner_user_id == 10, u.subsite_id=NULL) -> unmasked!
	mock.ExpectQuery(`(?s)SELECT COUNT\(\*\) FROM subsite_commission_ledger l.*l\.source_type <> 'main_site_invite_rebate'`).
		WithArgs(int64(7), "%alice%").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(4)))
	mock.ExpectQuery(`(?s)SELECT l\.id, l\.subsite_id.*u\.subsite_id, s\.owner_user_id`).
		WithArgs(int64(7), "%alice%", 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "subsite_id", "site_name", "source_type", "source_ref_id",
			"user_id", "user_email", "user_subsite_id", "owner_user_id", "group_id", "group_name", "order_id",
			"billed", "cost", "spread", "status", "thaw_at", "thawed_at", "reversed", "note", "created_at",
		}).
			AddRow(int64(1), int64(7), "S7", service.SubsiteLedgerSourceMainSiteInviteRebate, "aff:accrue:1", int64(50), "secretmain@example.com", nil, int64(10), nil, "", nil, 0.0, 0.0, 5.0, "frozen", nil, nil, 0.0, "main", now).
			AddRow(int64(2), int64(7), "S7", service.SubsiteLedgerSourceAffiliateRebateReversal, "aff:rev:2", int64(51), "crosssub@example.com", int64(99), int64(10), nil, "", nil, 0.0, 0.0, -2.0, "reversed", nil, nil, 2.0, "rev", now).
			AddRow(int64(3), int64(7), "S7", service.SubsiteLedgerSourceSubsiteInviteRebate, "aff:accrue:3", int64(52), "member@sub7.com", int64(7), int64(10), nil, "", nil, 0.0, 0.0, 3.0, "frozen", nil, nil, 0.0, "sub", now).
			AddRow(int64(4), int64(7), "S7", service.SubsiteLedgerSourceAffiliateWalletMerge, "aff:merge:avail:10:7:1", int64(10), "owner@sub7.com", nil, int64(10), nil, "", nil, 0.0, 0.0, 12.0, "thawed", nil, nil, 0.0, "merge", now))

	entries, _, err := repo.ListCommissionLedger(context.Background(), 7, service.SubsiteLedgerFilter{
		Search:           "alice",
		PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
	})
	require.NoError(t, err)
	require.Len(t, entries, 4)
	require.Equal(t, service.MaskEmail("secretmain@example.com"), entries[0].UserEmail)
	require.NotContains(t, entries[0].UserEmail, "secretmain")
	require.Equal(t, service.MaskEmail("crosssub@example.com"), entries[1].UserEmail)
	require.NotContains(t, entries[1].UserEmail, "crosssub")
	require.Equal(t, "member@sub7.com", entries[2].UserEmail)
	require.Equal(t, "owner@sub7.com", entries[3].UserEmail)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUnifiedLedger_BlueGreenWithdrawalScanAndPayoutDualWrite(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	t.Run("ListWithdrawalRequests safely scans nullable subsite_id and source_type=affiliate", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		mock.ExpectQuery(`(?s)SELECT COUNT\(\*\)\s+FROM subsite_withdrawal_requests w.*COALESCE\(w\.source_type, 'subsite'\) = \$1`).
			WithArgs("affiliate").
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))
		mock.ExpectQuery(`(?s)SELECT w\.id,\s+w\.request_no,\s+COALESCE\(w\.source_type, 'subsite'\),\s+w\.subsite_id`).
			WithArgs("affiliate", 20, 0).
			WillReturnRows(sqlmock.NewRows(withdrawalRowColumns).AddRow(
				int64(501), "AW202612180001", "affiliate", nil, "", int64(42),
				"affuser@example.test", "affuser", 30.0, "usdt",
				"trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Aff",
				"", false, "", "",
				"affiliate cashout", "pending", nil, "", nil,
				nil, "", nil, "",
				"", "", now, now,
			))

		items, page, err := repo.ListWithdrawalRequests(ctx, nil, service.SubsiteWithdrawalFilter{
			SourceType: "affiliate",
		})
		require.NoError(t, err)
		require.Equal(t, int64(1), page.Total)
		require.Len(t, items, 1)
		require.Equal(t, int64(0), items[0].SubsiteID)
		require.Equal(t, service.SubsiteWithdrawalSourceAffiliate, items[0].SourceType)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("MarkWithdrawalRequestPaidAtomic safely returns ErrSubsiteWithdrawalNotFound on NULL subsite_id", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT subsite_id FROM subsite_withdrawal_requests WHERE id = $1`)).
			WithArgs(int64(501)).
			WillReturnRows(sqlmock.NewRows([]string{"subsite_id"}).AddRow(nil))
		mock.ExpectRollback()

		_, err = repo.MarkWithdrawalRequestPaidAtomic(ctx, 501, 1, "tx-1", "note")
		require.ErrorIs(t, err, service.ErrSubsiteWithdrawalNotFound)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetPayoutAccount reads user_payout_accounts first and falls back to subsite_payout_accounts", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		payoutCols := []string{
			"id", "usdt_network", "usdt_address", "usdt_label",
			"alipay_account_name", "alipay_qr_mime", "alipay_qr_sha256",
			"alipay_qr_size_bytes", "alipay_qr_width", "alipay_qr_height",
			"alipay_qr_updated_at", "last_verified_method", "last_verified_at",
			"created_at", "updated_at",
		}
		mock.ExpectQuery(`(?s)FROM subsites s\s+JOIN user_payout_accounts upa ON upa\.user_id = s\.owner_user_id\s+WHERE s\.id = \$1`).
			WithArgs(int64(10)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM subsite_payout_accounts\s+WHERE subsite_id = \$1`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows(payoutCols).AddRow(
				int64(10), "trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Legacy",
				"", "", "", 0, 0, 0, nil, "totp", now, now, now,
			))

		acc, err := repo.GetPayoutAccount(ctx, 10)
		require.NoError(t, err)
		require.Equal(t, "Legacy", acc.USDTLabel)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("UpsertPayoutAccount dual-writes both user_payout_accounts and subsite_payout_accounts", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		payoutCols := []string{
			"id", "usdt_network", "usdt_address", "usdt_label",
			"alipay_account_name", "alipay_qr_mime", "alipay_qr_sha256",
			"alipay_qr_size_bytes", "alipay_qr_width", "alipay_qr_height",
			"alipay_qr_updated_at", "last_verified_method", "last_verified_at",
			"created_at", "updated_at",
		}
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT owner_user_id FROM subsites WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"owner_user_id"}).AddRow(int64(7)))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO user_payout_accounts (user_id) VALUES ($1) ON CONFLICT (user_id) DO NOTHING`)).
			WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)FROM user_payout_accounts\s+WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows(payoutCols).AddRow(int64(7), "", "", "", "", "", "", 0, 0, 0, nil, "", nil, now, now))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_payout_accounts (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)FROM subsite_payout_accounts\s+WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows(payoutCols).AddRow(int64(10), "", "", "", "", "", "", 0, 0, 0, nil, "", nil, now, now))
		mock.ExpectQuery(`(?s)UPDATE user_payout_accounts`).
			WithArgs("trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Unified", "", "totp", now, int64(7)).
			WillReturnRows(sqlmock.NewRows(payoutCols).AddRow(int64(7), "trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Unified", "", "", "", 0, 0, 0, nil, "totp", now, now, now))
		mock.ExpectQuery(`(?s)UPDATE subsite_payout_accounts`).
			WithArgs("trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Unified", "", "totp", now, int64(10)).
			WillReturnRows(sqlmock.NewRows(payoutCols).AddRow(int64(10), "trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Unified", "", "", "", 0, 0, 0, nil, "totp", now, now, now))
		mock.ExpectCommit()

		updated, err := repo.UpsertPayoutAccount(ctx, 10, service.SubsitePayoutAccountPatch{
			SetUSDT:        true,
			USDTNetwork:    "trc20",
			USDTAddress:    "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",
			SetUSDTLabel:   true,
			USDTLabel:      "Unified",
			VerifiedMethod: "totp",
			VerifiedAt:     now,
		})
		require.NoError(t, err)
		require.Equal(t, int64(10), updated.SubsiteID)
		require.Equal(t, "Unified", updated.USDTLabel)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestUnifiedLedger_SQLGuards_WalletTargetAndSpreadSourceTypes(t *testing.T) {
	overview := strings.Join(strings.Fields(affiliateUserOverviewSQL), " ")
	require.Contains(t, overview, "wallet_target = 'affiliate'")

	userSummary := strings.Join(strings.Fields(userAffiliateRecordSummarySQL), " ")
	require.Contains(t, userSummary, "wallet_target = 'affiliate'")

	require.Contains(t, affiliateLedgerSourceTypeExpr, "merge_to_subsite")
	require.Contains(t, affiliateLedgerSourceTypeExpr, "withdrawal_request")
	require.Contains(t, affiliateUserSignedAmountExpr, "-ABS(ual.amount)")
	require.Contains(t, affiliateUserSignedAmountExpr, "merge_to_subsite")
}
