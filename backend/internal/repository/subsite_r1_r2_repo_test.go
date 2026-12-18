//go:build unit

package repository

import (
	"context"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestAffiliateRepository_BindInviter_AntiAbuseCyclesAndBoundary(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	t.Run("self_invite_rejected_before_tx", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		bound, err := repo.BindInviter(ctx, 10, 10, "CODE10")
		require.False(t, bound)
		require.ErrorIs(t, err, service.ErrSubsiteAffiliateCycle)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("three_hop_cycle_rejected", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		// ensureUserAffiliateWithClient(10)
		mock.ExpectQuery(`SELECT user_id, aff_code`).WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "aff_code", "aff_code_custom", "aff_rebate_rate_percent", "inviter_id", "aff_count", "aff_quota", "aff_frozen_quota", "aff_history_quota", "aff_pending_withdrawal", "aff_total_withdrawn", "created_at", "updated_at"}).
				AddRow(int64(10), "CODE000010", false, nil, nil, 0, 0.0, 0.0, 0.0, 0.0, 0.0, now, now))
		// ensureUserAffiliateWithClient(20)
		mock.ExpectQuery(`SELECT user_id, aff_code`).WithArgs(int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "aff_code", "aff_code_custom", "aff_rebate_rate_percent", "inviter_id", "aff_count", "aff_quota", "aff_frozen_quota", "aff_history_quota", "aff_pending_withdrawal", "aff_total_withdrawn", "created_at", "updated_at"}).
				AddRow(int64(20), "CODE000020", false, nil, int64(30), 0, 0.0, 0.0, 0.0, 0.0, 0.0, now, now))
		// lock invitee
		mock.ExpectQuery(`SELECT inviter_id FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"inviter_id"}).AddRow(nil))
		// validateInviterSubsiteBoundaryTx -> both main-site
		mock.ExpectQuery(`SELECT id, subsite_id FROM users WHERE id IN \(\$1, \$2\)`).
			WithArgs(int64(10), int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id"}).AddRow(int64(10), nil).AddRow(int64(20), nil))
		// hop 0: 20 -> 30
		mock.ExpectQuery(`SELECT inviter_id FROM user_affiliates WHERE user_id = \$1 FOR SHARE`).
			WithArgs(int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{"inviter_id"}).AddRow(int64(30)))
		// hop 1: 30 -> 10 (cycle back to invitee 10!)
		mock.ExpectQuery(`SELECT inviter_id FROM user_affiliates WHERE user_id = \$1 FOR SHARE`).
			WithArgs(int64(30)).
			WillReturnRows(sqlmock.NewRows([]string{"inviter_id"}).AddRow(int64(10)))
		mock.ExpectRollback()

		bound, err := repo.BindInviter(ctx, 10, 20, "CODE000020")
		require.False(t, bound)
		require.ErrorIs(t, err, service.ErrSubsiteAffiliateCycle)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("cross_subsite_binding_rejected", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT user_id, aff_code`).WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "aff_code", "aff_code_custom", "aff_rebate_rate_percent", "inviter_id", "aff_count", "aff_quota", "aff_frozen_quota", "aff_history_quota", "aff_pending_withdrawal", "aff_total_withdrawn", "created_at", "updated_at"}).
				AddRow(int64(11), "CODE000011", false, nil, nil, 0, 0.0, 0.0, 0.0, 0.0, 0.0, now, now))
		mock.ExpectQuery(`SELECT user_id, aff_code`).WithArgs(int64(22)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "aff_code", "aff_code_custom", "aff_rebate_rate_percent", "inviter_id", "aff_count", "aff_quota", "aff_frozen_quota", "aff_history_quota", "aff_pending_withdrawal", "aff_total_withdrawn", "created_at", "updated_at"}).
				AddRow(int64(22), "CODE000022", false, nil, nil, 0, 0.0, 0.0, 0.0, 0.0, 0.0, now, now))
		mock.ExpectQuery(`SELECT inviter_id FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"inviter_id"}).AddRow(nil))
		mock.ExpectQuery(`SELECT id, subsite_id FROM users WHERE id IN \(\$1, \$2\)`).
			WithArgs(int64(11), int64(22)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id"}).AddRow(int64(11), int64(100)).AddRow(int64(22), int64(200)))
		mock.ExpectQuery(`SELECT status, owner_user_id FROM subsites WHERE id = \$1`).
			WithArgs(int64(100)).
			WillReturnRows(sqlmock.NewRows([]string{"status", "owner_user_id"}).AddRow("active", int64(999)))
		mock.ExpectRollback()

		bound, err := repo.BindInviter(ctx, 11, 22, "CODE000022")
		require.False(t, bound)
		require.ErrorIs(t, err, service.ErrSubsiteUserNotMember)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestAffiliateRepository_AccrueSubsiteSplitQuotaWithCap_ExactSQL(t *testing.T) {
	ctx := context.Background()
	orderID := int64(501)

	t.Run("mixed_commission_first_then_owner_balance", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
		mock.ExpectQuery(`SELECT user_id FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(7)))
		mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"available_commission", "total_withdrawn", "debt_balance"}).AddRow("5.00000000", "0.00000000", "0.00000000"))
		mock.ExpectQuery(`SELECT balance::text, frozen_balance::text FROM users WHERE id = \$1 AND deleted_at IS NULL FOR UPDATE`).
			WithArgs(int64(900)).
			WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance"}).AddRow("10.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1\s+AND s\.team_id IS NULL`).
			WithArgs(int64(900)).
			WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		// Excess = 9.0 -> commission takes 5.0, owner balance takes 4.0
		mock.ExpectExec(`UPDATE subsite_wallets SET available_commission = \$1, total_withdrawn = \$2, updated_at = NOW\(\) WHERE subsite_id = \$3`).
			WithArgs("0.00000000", "5.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE users SET balance = balance - \$1, updated_at = NOW\(\) WHERE id = \$2 AND deleted_at IS NULL`).
			WithArgs("4.00000000", int64(900)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Total = platform 3.0 + excess 9.0 = 12.0
		mock.ExpectExec(`UPDATE user_affiliates SET aff_quota = aff_quota \+ \$1, aff_history_quota = aff_history_quota \+ \$1`).
			WithArgs("12.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*RETURNING id`).
			WithArgs(int64(7), "12.00000000", int64(8), int64(501), "3.00000000", "9.00000000", int64(10), "5.00000000", "4.00000000").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(77)))
		mock.ExpectExec(`(?s)INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(10), service.SubsiteLedgerSourceInviteRebateExcess, "aff:ledger:77", int64(7), int64(501), "-5.00000000", service.SubsiteLedgerStatusSettled, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteSplitQuotaWithCap(ctx, service.AffiliateSubsiteSplitAccrualInput{
			InviterID:            7,
			InviteeUserID:        8,
			SubsiteID:            10,
			OwnerUserID:          900,
			PlatformAmount:       decimal.NewFromInt(3),
			OwnerExcessAmount:    decimal.NewFromInt(9),
			EffectiveRatePercent: 12,
			BaselineRatePercent:  3,
			SourceOrderID:        &orderID,
		})
		require.NoError(t, err)
		require.InDelta(t, 12.0, res.TotalAccrued, 1e-9)
		require.InDelta(t, 5.0, res.OwnerCommissionDeducted, 1e-9)
		require.InDelta(t, 4.0, res.OwnerBalanceDeducted, 1e-9)
		require.False(t, res.OwnerInsufficientFunds)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("insufficient_owner_funds_accrues_only_platform_and_audits", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
		mock.ExpectQuery(`SELECT user_id FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(7)))
		mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"available_commission", "total_withdrawn", "debt_balance"}).AddRow("1.00000000", "0.00000000", "0.00000000"))
		mock.ExpectQuery(`SELECT balance::text, frozen_balance::text FROM users WHERE id = \$1 AND deleted_at IS NULL FOR UPDATE`).
			WithArgs(int64(900)).
			WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance"}).AddRow("2.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1\s+AND s\.team_id IS NULL`).
			WithArgs(int64(900)).
			WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		// Available 1 + 2 = 3 < 9 excess -> insufficient! Audits and keeps only platform 3.0.
		mock.ExpectExec(`(?s)INSERT INTO subsite_audit_logs`).
			WithArgs(int64(10), int64(900), "order", "502", sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(`UPDATE user_affiliates SET aff_quota = aff_quota \+ \$1, aff_history_quota = aff_history_quota \+ \$1`).
			WithArgs("3.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*RETURNING id`).
			WithArgs(int64(7), "3.00000000", int64(8), int64(502), "3.00000000", "0.00000000", int64(10), "0.00000000", "0.00000000").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(78)))
		mock.ExpectCommit()

		oid2 := int64(502)
		res, err := repo.AccrueSubsiteSplitQuotaWithCap(ctx, service.AffiliateSubsiteSplitAccrualInput{
			InviterID:            7,
			InviteeUserID:        8,
			SubsiteID:            10,
			OwnerUserID:          900,
			PlatformAmount:       decimal.NewFromInt(3),
			OwnerExcessAmount:    decimal.NewFromInt(9),
			EffectiveRatePercent: 12,
			BaselineRatePercent:  3,
			SourceOrderID:        &oid2,
		})
		require.NoError(t, err)
		require.InDelta(t, 3.0, res.TotalAccrued, 1e-9)
		require.Zero(t, res.OwnerCommissionDeducted)
		require.Zero(t, res.OwnerBalanceDeducted)
		require.True(t, res.OwnerInsufficientFunds)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("unsettled_personal_settlements_blocks_owner_balance_overdraft", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
		mock.ExpectQuery(`SELECT user_id FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(7)))
		mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"available_commission", "total_withdrawn", "debt_balance"}).AddRow("0.00000000", "0.00000000", "0.00000000"))
		// PG balance is 100.00, but 100.00 is queued in unsettled billing_balance_settlements -> spendable = 0.
		mock.ExpectQuery(`SELECT balance::text, frozen_balance::text FROM users WHERE id = \$1 AND deleted_at IS NULL FOR UPDATE`).
			WithArgs(int64(900)).
			WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance"}).AddRow("100.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1\s+AND s\.team_id IS NULL`).
			WithArgs(int64(900)).
			WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("100.00000000"))
		mock.ExpectExec(`(?s)INSERT INTO subsite_audit_logs`).
			WithArgs(int64(10), int64(900), "order", "503", sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(`UPDATE user_affiliates SET aff_quota = aff_quota \+ \$1, aff_history_quota = aff_history_quota \+ \$1`).
			WithArgs("3.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*RETURNING id`).
			WithArgs(int64(7), "3.00000000", int64(8), int64(503), "3.00000000", "0.00000000", int64(10), "0.00000000", "0.00000000").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(80)))
		mock.ExpectCommit()

		oid3 := int64(503)
		res, err := repo.AccrueSubsiteSplitQuotaWithCap(ctx, service.AffiliateSubsiteSplitAccrualInput{
			InviterID:            7,
			InviteeUserID:        8,
			SubsiteID:            10,
			OwnerUserID:          900,
			PlatformAmount:       decimal.NewFromInt(3),
			OwnerExcessAmount:    decimal.NewFromInt(9),
			EffectiveRatePercent: 12,
			BaselineRatePercent:  3,
			SourceOrderID:        &oid3,
		})
		require.NoError(t, err)
		require.InDelta(t, 3.0, res.TotalAccrued, 1e-9)
		require.Zero(t, res.OwnerCommissionDeducted)
		require.Zero(t, res.OwnerBalanceDeducted)
		require.True(t, res.OwnerInsufficientFunds)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestAffiliateRepository_ReverseQuotaForOrderDetailed_SubsiteSplitRefund(t *testing.T) {
	ctx := context.Background()
	repo, mock := newMockAffiliateRepo(t)

	// Order #601 accrued 12.0 (3.0 platform, 5.0 owner commission, 4.0 owner balance); 50% partial refund.
	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT user_id, COALESCE\(source_user_id, 0\)`).
		WithArgs(int64(601)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "source_user_id"}).AddRow(int64(7), int64(8)))
	mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
	mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(12.0, 0.0, 12.0))
	mock.ExpectQuery(`(?s)WITH matured_rows AS`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
	mock.ExpectQuery(`(?s)SELECT id, amount::double precision, \(frozen_until IS NOT NULL\)`).
		WithArgs(int64(601), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "is_frozen", "subsite_id", "wallet_target", "wallet_subsite_id", "owner_commission_deducted", "owner_balance_deducted"}).
			AddRow(int64(6001), 12.0, false, int64(10), "affiliate", nil, "5.00000000", "4.00000000"))
	mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(ABS\(amount\)\), 0\)::double precision`).
		WithArgs(int64(601), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"already_reversed", "already_comm", "already_bal"}).AddRow(0.0, "0", "0"))
	mock.ExpectQuery(`SELECT owner_user_id FROM subsites WHERE id = \$1`).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"owner_user_id"}).AddRow(int64(900)))
	mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
		WithArgs(int64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"available_commission", "total_withdrawn", "debt_balance"}).AddRow("0.00000000", "5.00000000", "1.00000000"))
	mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 FOR UPDATE`).
		WithArgs(int64(900)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(20.0))
	// Comm refund = 2.50: offsets 1.00 debt first -> 1.50 available_commission, total_withdrawn 5.00 -> 2.50!
	mock.ExpectExec(`(?s)UPDATE subsite_wallets.*SET available_commission = \$1, total_withdrawn = \$2, debt_balance = \$3`).
		WithArgs("1.50000000", "2.50000000", "0.00000000", int64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	// Owner balance refund = 2.00
	mock.ExpectQuery(`(?s)UPDATE users.*SET balance = balance \+ \$1.*WHERE id = \$2.*RETURNING balance::double precision`).
		WithArgs("2.00000000", int64(900)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(22.0))
	mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 LIMIT 1`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(5.0))
	mock.ExpectExec(`(?s)UPDATE user_affiliates`).
		WithArgs(int64(7), 6.0, 0.0, 6.0).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*RETURNING id`).
		WithArgs(int64(7), -6.0, int64(8), int64(601), 5.0, 6.0, 0.0, 6.0, int64(10), "-2.50000000", "-2.00000000").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(88)))
	mock.ExpectExec(`(?s)INSERT INTO subsite_commission_ledger`).
		WithArgs(int64(10), service.SubsiteLedgerSourceInviteRebateReversal, "aff:rev:order:601:ledger:88", int64(7), int64(601), "2.50000000", service.SubsiteLedgerStatusSettled, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	detail, err := repo.ReverseQuotaForOrderDetailed(ctx, 601, 0.5)
	require.NoError(t, err)
	require.InDelta(t, 6.0, detail.TotalReversed, 1e-9)
	require.InDelta(t, 2.5, detail.OwnerCommissionRefunded, 1e-9)
	require.InDelta(t, 2.0, detail.OwnerBalanceRefunded, 1e-9)
	require.Equal(t, int64(900), detail.OwnerUserID)
	require.NotNil(t, detail.SubsiteID)
	require.Equal(t, int64(10), *detail.SubsiteID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAccountAndGroupRepo_SelfOperatedTenantIsolation(t *testing.T) {
	ctx := context.Background()

	t.Run("BindGroups_rejects_mismatched_subsite", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		t.Cleanup(func() { _ = client.Close() })

		accRepo := &accountRepository{client: client, sql: db}
		// loadAccountGroupIDs
		mock.ExpectQuery(`SELECT group_id FROM account_groups WHERE account_id = \$1`).
			WithArgs(int64(1)).
			WillReturnRows(sqlmock.NewRows([]string{"group_id"}))
		mock.ExpectBegin()
		// lockLiveGroups
		mock.ExpectQuery(`SELECT id FROM groups`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(20)))
		// account subsite_id (NULL = main-site)
		mock.ExpectQuery(`SELECT id, subsite_id FROM accounts WHERE id = \$1 AND deleted_at IS NULL`).
			WithArgs(int64(1)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id"}).AddRow(int64(1), nil))
		// group subsite_id (10 = subsite 10)
		mock.ExpectQuery(`SELECT id, subsite_id FROM groups WHERE id IN \(\$1\) AND deleted_at IS NULL`).
			WithArgs(int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id"}).AddRow(int64(20), int64(10)))
		mock.ExpectRollback()

		err = accRepo.BindGroups(ctx, 1, []int64{20})
		require.ErrorIs(t, err, service.ErrSubsiteSelfOperatedIsolation)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("BindAccountsToGroup_rejects_mismatched_subsite", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		t.Cleanup(func() { _ = client.Close() })

		grpRepo := &groupRepository{client: client, sql: db}
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id FROM groups`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(20)))
		mock.ExpectQuery(`SELECT id, subsite_id FROM groups WHERE id = \$1 AND deleted_at IS NULL`).
			WithArgs(int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id"}).AddRow(int64(20), int64(10)))
		mock.ExpectQuery(`SELECT id, subsite_id FROM accounts WHERE id IN \(\$1\) AND deleted_at IS NULL`).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id"}).AddRow(int64(5), int64(99)))
		mock.ExpectRollback()

		err = grpRepo.BindAccountsToGroup(ctx, 20, []int64{5})
		require.ErrorIs(t, err, service.ErrSubsiteSelfOperatedIsolation)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestAffiliateRepository_AccrueSubsiteSplitQuotaWithCap_IgnoresFrozenBalanceAndGuardsSQL(t *testing.T) {
	ctx := context.Background()
	orderID := int64(509)
	repo, mock := newMockAffiliateRepo(t)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
	mock.ExpectQuery(`SELECT user_id FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(7)))
	mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
		WithArgs(int64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"available_commission", "total_withdrawn", "debt_balance"}).AddRow("0.00000000", "0.00000000", "0.00000000"))
	// Owner has balance=5.00 and frozen_balance=4.00; because balance is already net of frozen_balance,
	// spendable is 5.00 (enough for 4.50 excess!) and UPDATE enforces AND balance >= $1.
	mock.ExpectQuery(`SELECT balance::text, frozen_balance::text FROM users WHERE id = \$1 AND deleted_at IS NULL FOR UPDATE`).
		WithArgs(int64(900)).
		WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance"}).AddRow("5.00000000", "4.00000000"))
	mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1\s+AND s\.team_id IS NULL`).
		WithArgs(int64(900)).
		WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
	mock.ExpectExec(`UPDATE users SET balance = balance - \$1, updated_at = NOW\(\) WHERE id = \$2 AND deleted_at IS NULL AND balance >= \$1`).
		WithArgs("4.50000000", int64(900)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE user_affiliates SET aff_quota = aff_quota \+ \$1, aff_history_quota = aff_history_quota \+ \$1`).
		WithArgs("7.50000000", int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*RETURNING id`).
		WithArgs(int64(7), "7.50000000", int64(8), int64(509), "3.00000000", "4.50000000", int64(10), "0.00000000", "4.50000000").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(79)))
	mock.ExpectCommit()

	res, err := repo.AccrueSubsiteSplitQuotaWithCap(ctx, service.AffiliateSubsiteSplitAccrualInput{
		InviterID:            7,
		InviteeUserID:        8,
		SubsiteID:            10,
		OwnerUserID:          900,
		PlatformAmount:       decimal.NewFromInt(3),
		OwnerExcessAmount:    decimal.NewFromFloat(4.5),
		EffectiveRatePercent: 12,
		BaselineRatePercent:  3,
		SourceOrderID:        &orderID,
	})
	require.NoError(t, err)
	require.False(t, res.OwnerInsufficientFunds)
	require.InDelta(t, 4.5, res.OwnerBalanceDeducted, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}
