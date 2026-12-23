//go:build unit

package repository

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func mockAffiliateWithdrawalRow(now time.Time, status string) *sqlmock.Rows {
	return sqlmock.NewRows(withdrawalRowColumns).AddRow(
		int64(701), "AW202612180001", "affiliate", nil, "", int64(42),
		"aff@example.test", "affuser", 0.0, 25.0, "usdt",
		"trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Main",
		"", false, "", "",
		"affiliate cashout", status, nil, "", nil,
		nil, "", nil, "",
		"", "", now, now,
	)
}

func TestPayoutRepo_GateA_CreateAffiliateWithdrawal_BlocksNonClosedSubsiteAndDebt(t *testing.T) {
	ctx := context.Background()

	for _, status := range []string{service.SubsiteStatusActive, service.SubsiteStatusPending, service.SubsiteStatusSuspended} {
		t.Run("blocks_"+status+"_subsite_owner_with_409_unified", func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()
			repo := &subsiteRepository{db: db}

			mock.ExpectBegin()
			mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR SHARE`)).
				WithArgs(int64(42)).
				WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(9), status))
			mock.ExpectRollback()

			_, err = repo.CreateAffiliateWithdrawalRequestAtomic(ctx, service.CreateAffiliateWithdrawalAtomicInput{
				OwnerUserID:  42,
				RequestNo:    "AW202612180001",
				Amount:       decimal.NewFromInt(25),
				MinAmount:    decimal.NewFromInt(10),
				PayoutMethod: service.PayoutMethodUSDT,
			})
			require.ErrorIs(t, err, service.ErrAffiliateWalletUnifiedToSubsite)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}

	t.Run("blocks_negative_user_balance_with_400_WITHDRAWAL_DEBT_EXISTS", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := &subsiteRepository{db: db}
		now := time.Now().UTC()

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
		mock.ExpectQuery(`FROM user_affiliates\s+WHERE user_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{
				"aff_quota", "aff_frozen_quota", "aff_history_quota",
				"aff_pending_withdrawal", "aff_total_withdrawn", "updated_at",
			}).AddRow("80.00000000", "0.00000000", "100.00000000", "0.00000000", "20.00000000", now))
		mock.ExpectQuery(`FROM user_payout_accounts\s+WHERE user_id = \$1\s+FOR SHARE`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{
				"usdt_network", "usdt_address", "usdt_label",
				"alipay_account_name", "alipay_qr_data", "alipay_qr_mime", "alipay_qr_sha256",
				"alipay_qr_size_bytes", "alipay_qr_width", "alipay_qr_height",
			}).AddRow("trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Main", "", nil, "", "", 0, 0, 0))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("-3.50000000"))
		mock.ExpectRollback()

		_, err = repo.CreateAffiliateWithdrawalRequestAtomic(ctx, service.CreateAffiliateWithdrawalAtomicInput{
			OwnerUserID:  42,
			RequestNo:    "AW202612180001",
			Amount:       decimal.NewFromInt(25),
			MinAmount:    decimal.NewFromInt(10),
			PayoutMethod: service.PayoutMethodUSDT,
		})
		require.ErrorIs(t, err, service.ErrWithdrawalDebtExists)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("blocks_closed_subsite_debt_balance_with_400_WITHDRAWAL_DEBT_EXISTS", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := &subsiteRepository{db: db}
		now := time.Now().UTC()

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(12), service.SubsiteStatusClosed))
		mock.ExpectQuery(`FROM user_affiliates\s+WHERE user_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{
				"aff_quota", "aff_frozen_quota", "aff_history_quota",
				"aff_pending_withdrawal", "aff_total_withdrawn", "updated_at",
			}).AddRow("80.00000000", "0.00000000", "100.00000000", "0.00000000", "20.00000000", now))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = ANY($1) ORDER BY subsite_id ASC FOR SHARE`)).
			WithArgs(pq.Array([]int64{12})).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("7.25000000"))
		mock.ExpectQuery(`FROM user_payout_accounts\s+WHERE user_id = \$1\s+FOR SHARE`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{
				"usdt_network", "usdt_address", "usdt_label",
				"alipay_account_name", "alipay_qr_data", "alipay_qr_mime", "alipay_qr_sha256",
				"alipay_qr_size_bytes", "alipay_qr_width", "alipay_qr_height",
			}).AddRow("trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Main", "", nil, "", "", 0, 0, 0))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("10.00000000"))
		mock.ExpectRollback()

		_, err = repo.CreateAffiliateWithdrawalRequestAtomic(ctx, service.CreateAffiliateWithdrawalAtomicInput{
			OwnerUserID:  42,
			RequestNo:    "AW202612180001",
			Amount:       decimal.NewFromInt(25),
			MinAmount:    decimal.NewFromInt(10),
			PayoutMethod: service.PayoutMethodUSDT,
		})
		require.ErrorIs(t, err, service.ErrWithdrawalDebtExists)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("succeeds_deducts_aff_quota_adds_pending_and_writes_ledger_hold", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := &subsiteRepository{db: db}
		now := time.Now().UTC()

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
		mock.ExpectQuery(`FROM user_affiliates\s+WHERE user_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{
				"aff_quota", "aff_frozen_quota", "aff_history_quota",
				"aff_pending_withdrawal", "aff_total_withdrawn", "updated_at",
			}).AddRow("80.00000000", "0.00000000", "100.00000000", "5.00000000", "15.00000000", now))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests\s+WHERE owner_user_id = \$1\s+AND source_type = 'affiliate'\s+AND idempotency_key = \$2\s+FOR UPDATE`).
			WithArgs(int64(42), "idem-aff-ok").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`FROM user_payout_accounts\s+WHERE user_id = \$1\s+FOR SHARE`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{
				"usdt_network", "usdt_address", "usdt_label",
				"alipay_account_name", "alipay_qr_data", "alipay_qr_mime", "alipay_qr_sha256",
				"alipay_qr_size_bytes", "alipay_qr_width", "alipay_qr_height",
			}).AddRow("trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Main", "", nil, "", "", 0, 0, 0))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("12.00000000"))
		mock.ExpectQuery(`INSERT INTO subsite_withdrawal_requests`).
			WithArgs(
				"AW202612180001", int64(42), "idem-aff-ok", "25.00000000", "usdt",
				"trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Main",
				"", nil, "", "", 0, 0, "affiliate cashout",
			).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(701)))
		mock.ExpectQuery(`UPDATE user_affiliates\s+SET aff_quota = \$1,\s+aff_pending_withdrawal = \$2`).
			WithArgs("55.00000000", "30.00000000", int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(now))
		mock.ExpectExec(`INSERT INTO user_affiliate_ledger`).
			WithArgs(int64(42), service.AffiliateLedgerActionWithdrawalRequest, "25.00000000", "12.00000000", "55.00000000", "0.00000000", "100.00000000").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
			WithArgs(int64(701)).
			WillReturnRows(mockAffiliateWithdrawalRow(now, "pending"))
		mock.ExpectCommit()

		res, err := repo.CreateAffiliateWithdrawalRequestAtomic(ctx, service.CreateAffiliateWithdrawalAtomicInput{
			OwnerUserID:    42,
			RequestNo:      "AW202612180001",
			IdempotencyKey: "idem-aff-ok",
			Amount:         decimal.NewFromInt(25),
			MinAmount:      decimal.NewFromInt(10),
			PayoutMethod:   service.PayoutMethodUSDT,
			OwnerNote:      "affiliate cashout",
		})
		require.NoError(t, err)
		require.Equal(t, int64(701), res.Withdrawal.ID)
		require.InDelta(t, 55.0, res.Wallet.AvailableCommission, 1e-9)
		require.InDelta(t, 30.0, res.Wallet.PendingWithdrawal, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestPayoutRepo_GateB_ApproveBlocksOnDebtForBothSubsiteAndAffiliate(t *testing.T) {
	ctx := context.Background()

	t.Run("subsite_approve_locks_wallet_before_request_and_blocks_409_on_debt", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := &subsiteRepository{db: db}

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT COALESCE\(source_type, 'subsite'\), subsite_id, owner_user_id\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1`).
			WithArgs(int64(99)).
			WillReturnRows(sqlmock.NewRows([]string{"source_type", "subsite_id", "owner_user_id"}).AddRow("subsite", int64(10), int64(7)))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT debt_balance::text\s+FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("4.20000000"))
		mock.ExpectQuery(`SELECT status\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1\s+AND source_type = 'subsite'\s+AND subsite_id = \$2\s+FOR UPDATE`).
			WithArgs(int64(99), int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow("pending"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("0.00000000"))
		mock.ExpectRollback()

		_, err = repo.ApproveWithdrawalRequestAtomic(ctx, 99, 1, false, "", "ok")
		require.ErrorIs(t, err, service.ErrWithdrawalApproveDebtExists)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("affiliate_approve_locks_wallets_first_and_blocks_409_on_negative_user_balance", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := &subsiteRepository{db: db}

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT COALESCE\(source_type, 'subsite'\), subsite_id, owner_user_id\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1`).
			WithArgs(int64(701)).
			WillReturnRows(sqlmock.NewRows([]string{"source_type", "subsite_id", "owner_user_id"}).AddRow("affiliate", nil, int64(42)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(`SELECT aff_pending_withdrawal::text\s+FROM user_affiliates\s+WHERE user_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_pending_withdrawal"}).AddRow("25.00000000"))
		mock.ExpectQuery(`SELECT status\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1\s+AND source_type = 'affiliate'\s+AND subsite_id IS NULL\s+FOR UPDATE`).
			WithArgs(int64(701)).
			WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow("pending"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("-1.00000000"))
		mock.ExpectRollback()

		_, err = repo.ApproveWithdrawalRequestAtomic(ctx, 701, 1, false, "", "ok")
		require.ErrorIs(t, err, service.ErrWithdrawalApproveDebtExists)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestPayoutRepo_GateC_CancelAndRejectAffiliate_AutoOffsetsDebtAndRoutesToSubsiteWallet(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	t.Run("regular_user_cancel_offsets_negative_balance_then_refunds_aff_quota", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := &subsiteRepository{db: db}

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
		mock.ExpectQuery(`FROM user_affiliates\s+WHERE user_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{
				"aff_quota", "aff_frozen_quota", "aff_history_quota",
				"aff_pending_withdrawal", "aff_total_withdrawn", "updated_at",
			}).AddRow("5.00000000", "0.00000000", "100.00000000", "25.00000000", "0.00000000", now))
		mock.ExpectQuery(`SELECT request_no, owner_user_id, amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1\s+AND source_type = 'affiliate'\s+AND subsite_id IS NULL\s+FOR UPDATE`).
			WithArgs(int64(701)).
			WillReturnRows(sqlmock.NewRows([]string{"request_no", "owner_user_id", "amount", "status", "reviewed_by"}).
				AddRow("AW202612180001", int64(42), "25.00000000", "pending", nil))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR UPDATE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("-15.00000000"))
		// Offset 15 into users.balance (addTotalRecharged = false!)
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE users SET balance = balance + CAST($1 AS numeric), updated_at = $2 WHERE id = $3`)).
			WithArgs("15.00000000", sqlmock.AnyArg(), int64(42)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE subsite_withdrawal_requests\s+SET status = 'cancelled'`).
			WithArgs(int64(701)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Remaining 10 added to aff_quota (5 -> 15), pending 25 -> 0
		mock.ExpectQuery(`UPDATE user_affiliates\s+SET aff_quota = \$1,\s+aff_pending_withdrawal = \$2`).
			WithArgs("15.00000000", "0.00000000", int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(now))
		// P1-3 exact split: 15 debt offset + 10 refund = 25 total
		mock.ExpectExec(`INSERT INTO user_affiliate_ledger`).
			WithArgs(int64(42), service.AffiliateLedgerActionWithdrawalDebtOffset, "15.00000000", "0.00000000", "5.00000000", "0.00000000", "100.00000000").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(`INSERT INTO user_affiliate_ledger`).
			WithArgs(int64(42), service.AffiliateLedgerActionWithdrawalRefund, "10.00000000", "0.00000000", "15.00000000", "0.00000000", "100.00000000").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
			WithArgs(int64(701)).
			WillReturnRows(mockAffiliateWithdrawalRow(now, "cancelled"))
		mock.ExpectCommit()

		res, err := repo.CancelAffiliateWithdrawalRequestAtomic(ctx, 42, 701)
		require.NoError(t, err)
		require.InDelta(t, 15.0, res.BalanceOffset, 1e-9)
		require.InDelta(t, 0.0, res.OwnerBalance, 1e-9)
		require.InDelta(t, 15.0, res.Wallet.AvailableCommission, 1e-9)
		require.Equal(t, int64(0), res.RoutedToSubsiteID)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("legacy_pending_cancel_after_becoming_active_subsite_owner_routes_to_subsite_wallet", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := &subsiteRepository{db: db}

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(55), service.SubsiteStatusActive))
		mock.ExpectQuery(`FROM user_affiliates\s+WHERE user_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{
				"aff_quota", "aff_frozen_quota", "aff_history_quota",
				"aff_pending_withdrawal", "aff_total_withdrawn", "updated_at",
			}).AddRow("0.00000000", "0.00000000", "100.00000000", "25.00000000", "0.00000000", now))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(55)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(55)).
			WillReturnRows(sqlmock.NewRows([]string{
				"frozen_commission", "available_commission", "pending_withdrawal",
				"total_earned", "total_withdrawn", "debt_balance", "updated_at",
			}).AddRow("0.00000000", "0.00000000", "0.00000000", "50.00000000", "0.00000000", "8.00000000", now))
		mock.ExpectQuery(`SELECT request_no, owner_user_id, amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1\s+AND source_type = 'affiliate'\s+AND subsite_id IS NULL\s+FOR UPDATE`).
			WithArgs(int64(701)).
			WillReturnRows(sqlmock.NewRows([]string{"request_no", "owner_user_id", "amount", "status", "reviewed_by"}).
				AddRow("AW202612180001", int64(42), "25.00000000", "pending", nil))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR UPDATE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("-5.00000000"))
		// Step 1: Offset 5 into users.balance -> remaining 20
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE users SET balance = balance + CAST($1 AS numeric), updated_at = $2 WHERE id = $3`)).
			WithArgs("5.00000000", sqlmock.AnyArg(), int64(42)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE subsite_withdrawal_requests\s+SET status = 'cancelled'`).
			WithArgs(int64(701)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Step 2: Deduct aff_pending_withdrawal without crediting aff_quota
		mock.ExpectQuery(`UPDATE user_affiliates\s+SET aff_pending_withdrawal = \$1`).
			WithArgs("0.00000000", int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(now))
		// P1-3: Explicit debt offset ledger row for the $5 balance offset (wallet_target='affiliate')
		mock.ExpectExec(`INSERT INTO user_affiliate_ledger`).
			WithArgs(int64(42), service.AffiliateLedgerActionWithdrawalDebtOffset, "5.00000000", "0.00000000", "0.00000000", "0.00000000", "100.00000000").
			WillReturnResult(sqlmock.NewResult(1, 1))
		// Step 3: Credit remaining 20 into subsite_wallets -> offsets 8 debt, +12 available, +20 total_earned (50->70)
		mock.ExpectQuery(`UPDATE subsite_wallets\s+SET available_commission = \$1,\s+debt_balance = \$2,\s+total_earned = \$3`).
			WithArgs("12.00000000", "0.00000000", "70.00000000", int64(55)).
			WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(now))
		mock.ExpectExec(`INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(55), service.SubsiteLedgerSourceAffiliateWalletMerge, "aff:withdrawal:AW202612180001:cancel", int64(42), service.SubsiteCommissionFundingScopeAffiliate, "20.00000000", service.SubsiteLedgerStatusThawed, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(`INSERT INTO user_affiliate_ledger`).
			WithArgs(int64(42), service.AffiliateLedgerActionWithdrawalRefundToSubsite, "20.00000000", "0.00000000", "0.00000000", "0.00000000", "100.00000000", int64(55)).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
			WithArgs(int64(701)).
			WillReturnRows(mockAffiliateWithdrawalRow(now, "cancelled"))
		mock.ExpectCommit()

		res, err := repo.CancelAffiliateWithdrawalRequestAtomic(ctx, 42, 701)
		require.NoError(t, err)
		require.Equal(t, int64(55), res.RoutedToSubsiteID)
		require.InDelta(t, 5.0, res.BalanceOffset, 1e-9)
		require.InDelta(t, 12.0, res.Wallet.AvailableCommission, 1e-9)
		require.InDelta(t, 0.0, res.Wallet.DebtBalance, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("P0-1_closed_subsite_debt_offset_before_aff_quota_refund", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := &subsiteRepository{db: db}

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(8), service.SubsiteStatusClosed))
		mock.ExpectQuery(`FROM user_affiliates\s+WHERE user_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{
				"aff_quota", "aff_frozen_quota", "aff_history_quota",
				"aff_pending_withdrawal", "aff_total_withdrawn", "updated_at",
			}).AddRow("0.00000000", "0.00000000", "100.00000000", "20.00000000", "0.00000000", now))
		// L4 closed subsite wallet lock ASC (debt = 30.00)
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT subsite_id, debt_balance::text FROM subsite_wallets WHERE subsite_id = ANY($1) ORDER BY subsite_id ASC FOR UPDATE`)).
			WithArgs(pq.Array([]int64{8})).
			WillReturnRows(sqlmock.NewRows([]string{"subsite_id", "debt_balance"}).AddRow(int64(8), "30.00000000"))
		mock.ExpectQuery(`SELECT request_no, owner_user_id, amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1\s+AND source_type = 'affiliate'\s+AND subsite_id IS NULL\s+FOR UPDATE`).
			WithArgs(int64(701)).
			WillReturnRows(sqlmock.NewRows([]string{"request_no", "owner_user_id", "amount", "status", "reviewed_by"}).
				AddRow("AW202612180001", int64(42), "20.00000000", "pending", nil))
		// L6 users balance = -3 -> $3 offsets balance, remaining $17 offsets closed subsite debt (30 -> 13), $0 goes to aff_quota
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR UPDATE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("-3.00000000"))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE users SET balance = balance + CAST($1 AS numeric), updated_at = $2 WHERE id = $3`)).
			WithArgs("3.00000000", sqlmock.AnyArg(), int64(42)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE subsite_withdrawal_requests\s+SET status = 'cancelled'`).
			WithArgs(int64(701)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE subsite_wallets\s+SET debt_balance = \$1`).
			WithArgs("13.00000000", int64(8)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(8), service.SubsiteLedgerSourceAffiliateWalletMerge, "aff:withdrawal:AW202612180001:cancel:closed_debt:8", int64(42), service.SubsiteCommissionFundingScopeAffiliate, "17.00000000", service.SubsiteLedgerStatusSettled, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`UPDATE user_affiliates\s+SET aff_quota = \$1,\s+aff_pending_withdrawal = \$2`).
			WithArgs("0.00000000", "0.00000000", int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(now))
		mock.ExpectExec(`INSERT INTO user_affiliate_ledger`).
			WithArgs(int64(42), service.AffiliateLedgerActionWithdrawalDebtOffset, "3.00000000", "0.00000000", "0.00000000", "0.00000000", "100.00000000").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(`INSERT INTO user_affiliate_ledger`).
			WithArgs(int64(42), service.AffiliateLedgerActionWithdrawalDebtOffset, "17.00000000", "0.00000000", "0.00000000", "0.00000000", "100.00000000").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
			WithArgs(int64(701)).
			WillReturnRows(mockAffiliateWithdrawalRow(now, "cancelled"))
		mock.ExpectCommit()

		res, err := repo.CancelAffiliateWithdrawalRequestAtomic(ctx, 42, 701)
		require.NoError(t, err)
		require.InDelta(t, 3.0, res.BalanceOffset, 1e-9)
		require.InDelta(t, 0.0, res.Wallet.AvailableCommission, 1e-9)
		require.InDelta(t, 13.0, res.Wallet.DebtBalance, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("P1-3_full_balance_offset_with_active_subsite_preserves_walletUpdatedAt_and_skips_subsite_ledger_row", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := &subsiteRepository{db: db}
		walletTS := now.Add(-10 * time.Minute)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(55), service.SubsiteStatusActive))
		mock.ExpectQuery(`FROM user_affiliates\s+WHERE user_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{
				"aff_quota", "aff_frozen_quota", "aff_history_quota",
				"aff_pending_withdrawal", "aff_total_withdrawn", "updated_at",
			}).AddRow("0.00000000", "0.00000000", "100.00000000", "25.00000000", "0.00000000", now))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(55)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(55)).
			WillReturnRows(sqlmock.NewRows([]string{
				"frozen_commission", "available_commission", "pending_withdrawal",
				"total_earned", "total_withdrawn", "debt_balance", "updated_at",
			}).AddRow("0.00000000", "10.00000000", "0.00000000", "50.00000000", "0.00000000", "0.00000000", walletTS))
		mock.ExpectQuery(`SELECT request_no, owner_user_id, amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1\s+AND source_type = 'affiliate'\s+AND subsite_id IS NULL\s+FOR UPDATE`).
			WithArgs(int64(701)).
			WillReturnRows(sqlmock.NewRows([]string{"request_no", "owner_user_id", "amount", "status", "reviewed_by"}).
				AddRow("AW202612180001", int64(42), "25.00000000", "pending", nil))
		// User balance = -40 -> entire $25 offsets negative balance, remaining = 0 -> ZERO wallet_target='subsite' row!
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR UPDATE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("-40.00000000"))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE users SET balance = balance + CAST($1 AS numeric), updated_at = $2 WHERE id = $3`)).
			WithArgs("25.00000000", sqlmock.AnyArg(), int64(42)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE subsite_withdrawal_requests\s+SET status = 'cancelled'`).
			WithArgs(int64(701)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`UPDATE user_affiliates\s+SET aff_pending_withdrawal = \$1`).
			WithArgs("0.00000000", int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(now))
		// ONLY withdrawal_debt_offset (wallet_target='affiliate'), NO subsite_wallets UPDATE, NO withdrawal_refund_to_subsite!
		mock.ExpectExec(`INSERT INTO user_affiliate_ledger`).
			WithArgs(int64(42), service.AffiliateLedgerActionWithdrawalDebtOffset, "25.00000000", "-15.00000000", "0.00000000", "0.00000000", "100.00000000").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
			WithArgs(int64(701)).
			WillReturnRows(mockAffiliateWithdrawalRow(now, "cancelled"))
		mock.ExpectCommit()

		res, err := repo.CancelAffiliateWithdrawalRequestAtomic(ctx, 42, 701)
		require.NoError(t, err)
		require.InDelta(t, 25.0, res.BalanceOffset, 1e-9)
		require.Equal(t, int64(0), res.RoutedToSubsiteID)
		require.False(t, res.Wallet.UpdatedAt.IsZero(), "walletUpdatedAt must come from upfront L4 read")
		require.Equal(t, walletTS, res.Wallet.UpdatedAt)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestPayoutRepo_TransferQuotaToBalance_BlocksPendingSubsiteOwner(t *testing.T) {
	ctx := context.Background()
	repo, mock := newMockAffiliateRepo(t)

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+ORDER BY id ASC\s+FOR SHARE`).
		WithArgs(int64(19)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(88), service.SubsiteStatusPending))
	mock.ExpectRollback()

	_, _, err := repo.TransferQuotaToBalance(ctx, 19)
	require.ErrorIs(t, err, service.ErrAffiliateWalletUnifiedToSubsite)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPayoutRepo_P0P1P2_AuditHardeningRegressions(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	t.Run("P0-1_TransferQuotaToBalance_offsets_closed_subsite_debt_before_crediting_balance", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+ORDER BY id ASC\s+FOR SHARE`).
			WithArgs(int64(33)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(7), service.SubsiteStatusClosed))
		// ensureUserAffiliateWithClient
		mock.ExpectQuery(`SELECT user_id, aff_code, aff_code_custom, aff_rebate_rate_percent, inviter_id, aff_count`).
			WithArgs(int64(33)).
			WillReturnRows(sqlmock.NewRows([]string{
				"user_id", "aff_code", "aff_code_custom", "aff_rebate_rate_percent", "inviter_id",
				"aff_count", "aff_quota", "aff_frozen_quota", "aff_history_quota",
				"aff_pending_withdrawal", "aff_total_withdrawn", "created_at", "updated_at",
			}).AddRow(int64(33), "CODE33", false, nil, nil, 1, 30.0, 0.0, 30.0, 0.0, 0.0, now, now))
		// thawFrozenQuotaTx (frozen = 0, matured = 0)
		mock.ExpectQuery(`SELECT aff_frozen_quota::double precision\s+FROM user_affiliates\s+WHERE user_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(33)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_frozen_quota"}).AddRow(0.0))
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(33)).
			WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		// Claim $30 aff_quota
		mock.ExpectQuery(`(?s)WITH claimed AS`).
			WithArgs(int64(33)).
			WillReturnRows(sqlmock.NewRows([]string{"amount"}).AddRow(30.0))
		// L4 closed subsite wallet has $12 debt -> offset $12 first, credit only $18 to users.balance!
		mock.ExpectQuery(`(?s)SELECT subsite_id, debt_balance::text\s+FROM subsite_wallets\s+WHERE subsite_id = ANY\(\$1\)\s+ORDER BY subsite_id ASC\s+FOR UPDATE`).
			WithArgs(pq.Array([]int64{7})).
			WillReturnRows(sqlmock.NewRows([]string{"subsite_id", "debt_balance"}).AddRow(int64(7), "12.00000000"))
		mock.ExpectExec(`UPDATE subsite_wallets\s+SET debt_balance = \$1`).
			WithArgs("0.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(7), service.SubsiteLedgerSourceAffiliateWalletMerge, sqlmock.AnyArg(), int64(33), service.SubsiteCommissionFundingScopeAffiliate, "12.00000000", service.SubsiteLedgerStatusSettled, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		// Credit remaining $18 (NOT $30!) into users.balance
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE users SET balance = balance + $1, total_recharged = total_recharged + $2, updated_at = $3 WHERE id = $4`)).
			WithArgs(18.0, 18.0, sqlmock.AnyArg(), int64(33)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 LIMIT 1`).
			WithArgs(int64(33)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(18.0))
		mock.ExpectQuery(`(?s)SELECT u\.balance::double precision,\s+ua\.aff_quota::double precision,\s+ua\.aff_frozen_quota::double precision,\s+ua\.aff_history_quota::double precision`).
			WithArgs(int64(33)).
			WillReturnRows(sqlmock.NewRows([]string{"b", "q", "f", "h"}).AddRow(18.0, 0.0, 0.0, 30.0))
		mock.ExpectExec(`INSERT INTO user_affiliate_ledger`).
			WithArgs(int64(33), service.AffiliateLedgerActionWithdrawalDebtOffset, "12.00000000", 18.0, 0.0, 0.0, 30.0).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(`INSERT INTO user_affiliate_ledger`).
			WithArgs(int64(33), 18.0, 18.0, 0.0, 0.0, 30.0).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		transferred, newBal, err := repo.TransferQuotaToBalance(ctx, 33)
		require.NoError(t, err)
		require.InDelta(t, 18.0, transferred, 1e-9)
		require.InDelta(t, 18.0, newBal, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("P0-2_subsite_Create_and_Approve_block_on_negative_user_balance", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := &subsiteRepository{db: db}

		// Create blocks when users.balance < 0 even with subsite debt_balance == 0
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, owner_user_id FROM subsites WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"status", "owner_user_id"}).AddRow("active", int64(7)))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"f", "a", "p", "e", "w", "d", "u"}).AddRow("0", "50.00000000", "0", "50", "0", "0", now))
		mock.ExpectQuery(`FROM user_payout_accounts\s+WHERE user_id = \$1\s+FOR SHARE`).
			WithArgs(int64(7)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`FROM subsite_payout_accounts\s+WHERE subsite_id = \$1\s+FOR SHARE`).
			WithArgs(int64(10)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("-1.50000000"))
		mock.ExpectRollback()

		_, err = repo.CreateWithdrawalRequestAtomic(ctx, service.CreateSubsiteWithdrawalAtomicInput{
			SubsiteID:    10,
			OwnerUserID:  7,
			RequestNo:    "SW-NEG-BAL",
			Amount:       decimal.NewFromInt(20),
			MinAmount:    decimal.NewFromInt(10),
			PayoutMethod: service.SubsitePayoutMethodUSDT,
		})
		require.ErrorIs(t, err, service.ErrSubsiteWithdrawalDebtExists)

		// Approve blocks when users.balance < 0 even with subsite debt_balance == 0
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT COALESCE\(source_type, 'subsite'\), subsite_id, owner_user_id\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1`).
			WithArgs(int64(99)).
			WillReturnRows(sqlmock.NewRows([]string{"source_type", "subsite_id", "owner_user_id"}).AddRow("subsite", int64(10), int64(7)))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT debt_balance::text\s+FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
		mock.ExpectQuery(`SELECT status\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1\s+AND source_type = 'subsite'\s+AND subsite_id = \$2\s+FOR UPDATE`).
			WithArgs(int64(99), int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow("pending"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("-2.00000000"))
		mock.ExpectRollback()

		_, err = repo.ApproveWithdrawalRequestAtomic(ctx, 99, 1, false, "", "ok")
		require.ErrorIs(t, err, service.ErrWithdrawalApproveDebtExists)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("P0-2_subsite_Cancel_auto_offsets_negative_user_balance_after_subsite_debt", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := &subsiteRepository{db: db}

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT status FROM subsites WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow("active"))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"f", "a", "p", "e", "w", "d"}).AddRow("0", "0.00000000", "25.00000000", "100", "0", "4.00000000"))
		mock.ExpectQuery(`SELECT request_no, owner_user_id, amount::text, status\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1 AND subsite_id = \$2\s+FOR UPDATE`).
			WithArgs(int64(99), int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"request_no", "owner_user_id", "amount", "status"}).AddRow("SW202612080001", int64(7), "25.00000000", "pending"))
		// L6 users balance = -6 -> $4 offsets subsite debt, $6 offsets users.balance, $15 goes to available_commission
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("-6.00000000"))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE users SET balance = balance + CAST($1 AS numeric), updated_at = $2 WHERE id = $3`)).
			WithArgs("6.00000000", sqlmock.AnyArg(), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE subsite_withdrawal_requests\s+SET status = 'cancelled'`).
			WithArgs(int64(99)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`UPDATE subsite_wallets\s+SET available_commission = \$1,\s+pending_withdrawal = \$2,\s+debt_balance = \$3`).
			WithArgs("15.00000000", "0.00000000", "0.00000000", int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(now))
		mock.ExpectExec(`INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(10), service.SubsiteLedgerSourceWithdrawalRefund, "SW202612080001:cancel", int64(7), "25.00000000", service.SubsiteLedgerStatusSettled, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(`INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(10), service.SubsiteLedgerSourceTransferToBalance, "SW202612080001:cancel:debt_offset", int64(7), "-6.00000000", service.SubsiteLedgerStatusSettled, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
			WithArgs(int64(99)).
			WillReturnRows(mockWithdrawalRow(now, "cancelled"))
		mock.ExpectCommit()

		res, err := repo.CancelWithdrawalRequestAtomic(ctx, 10, 7, 99)
		require.NoError(t, err)
		require.InDelta(t, 6.0, res.BalanceOffset, 1e-9)
		require.InDelta(t, 15.0, res.Wallet.AvailableCommission, 1e-9)
		require.InDelta(t, 0.0, res.Wallet.DebtBalance, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("P1-1_UpsertUserPayoutAccount_and_AlipayQR_block_non_closed_subsite_owner", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := &subsiteRepository{db: db}

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsites WHERE owner_user_id = $1 AND status <> 'closed' ORDER BY id ASC FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(55)))
		mock.ExpectRollback()
		_, err = repo.UpsertUserPayoutAccount(ctx, 42, service.SubsitePayoutAccountPatch{ClearUSDT: true})
		require.ErrorIs(t, err, service.ErrAffiliateWalletUnifiedToSubsite)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsites WHERE owner_user_id = $1 AND status <> 'closed' ORDER BY id ASC FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(55)))
		mock.ExpectRollback()
		_, err = repo.UpsertUserPayoutAlipayQR(ctx, 42, service.SubsitePayoutAlipayQRUpdate{})
		require.ErrorIs(t, err, service.ErrAffiliateWalletUnifiedToSubsite)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("P2-3_MarkPaid_fail_closed_on_non_positive_admin_id_and_other_claimant", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := &subsiteRepository{db: db}

		// Approve, MarkPaid & Reject immediately fail closed when adminUserID <= 0
		_, err = repo.ApproveWithdrawalRequestAtomic(ctx, 701, 0, false, "", "no admin")
		require.ErrorIs(t, err, service.ErrSubsiteWithdrawalClaimedByOther)
		_, err = repo.MarkWithdrawalRequestPaidAtomic(ctx, 701, 0, "tx-zero", "no admin")
		require.ErrorIs(t, err, service.ErrSubsiteWithdrawalClaimedByOther)
		_, err = repo.RejectWithdrawalRequestAtomicWithEffect(ctx, 701, 0, "reason", "no admin")
		require.ErrorIs(t, err, service.ErrSubsiteWithdrawalClaimedByOther)

		// MarkPaid still rejects non-claiming admin when reviewed_by is set to another admin
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT COALESCE\(source_type, 'subsite'\), subsite_id, owner_user_id\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1`).
			WithArgs(int64(701)).
			WillReturnRows(sqlmock.NewRows([]string{"source_type", "subsite_id", "owner_user_id"}).AddRow("affiliate", nil, int64(42)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(`SELECT aff_pending_withdrawal::text, aff_total_withdrawn::text\s+FROM user_affiliates\s+WHERE user_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_pending_withdrawal", "aff_total_withdrawn"}).AddRow("25.00000000", "0.00000000"))
		mock.ExpectQuery(`SELECT amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1\s+AND source_type = 'affiliate'\s+AND subsite_id IS NULL\s+FOR UPDATE`).
			WithArgs(int64(701)).
			WillReturnRows(sqlmock.NewRows([]string{"amount", "status", "reviewed_by"}).AddRow("25.00000000", "approved", int64(2)))
		mock.ExpectRollback()

		_, err = repo.MarkWithdrawalRequestPaidAtomic(ctx, 701, 1, "tx-other", "claimed by other")
		require.ErrorIs(t, err, service.ErrSubsiteWithdrawalClaimedByOther)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestPayoutRepo_MarkPaidAffiliate_MovesPendingToTotalWithdrawn(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := &subsiteRepository{db: db}

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT COALESCE\(source_type, 'subsite'\), subsite_id, owner_user_id\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1`).
		WithArgs(int64(701)).
		WillReturnRows(sqlmock.NewRows([]string{"source_type", "subsite_id", "owner_user_id"}).AddRow("affiliate", nil, int64(42)))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR SHARE`)).
		WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`SELECT aff_pending_withdrawal::text, aff_total_withdrawn::text\s+FROM user_affiliates\s+WHERE user_id = \$1\s+FOR UPDATE`).
		WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"aff_pending_withdrawal", "aff_total_withdrawn"}).AddRow("35.00000000", "15.00000000"))
	mock.ExpectQuery(`SELECT amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1\s+AND source_type = 'affiliate'\s+AND subsite_id IS NULL\s+FOR UPDATE`).
		WithArgs(int64(701)).
		WillReturnRows(sqlmock.NewRows([]string{"amount", "status", "reviewed_by"}).AddRow("25.00000000", "approved", int64(1)))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`)).
		WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("10.00000000"))
	mock.ExpectExec(`UPDATE subsite_withdrawal_requests\s+SET status = 'paid'`).
		WithArgs(int64(1), "tx-aff-001", "paid ok", int64(701)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE user_affiliates\s+SET aff_pending_withdrawal = \$1,\s+aff_total_withdrawn = \$2`).
		WithArgs("10.00000000", "40.00000000", int64(42)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
		WithArgs(int64(701)).
		WillReturnRows(mockAffiliateWithdrawalRow(now, "paid"))
	mock.ExpectCommit()

	item, err := repo.MarkWithdrawalRequestPaidAtomic(ctx, 701, 1, "tx-aff-001", "paid ok")
	require.NoError(t, err)
	require.Equal(t, "paid", item.Status)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPayoutRepo_AutoApproveAndSecondGateLifecycle_Affiliate(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	t.Run("auto_approve_submits_approved_with_null_reviewer_and_keeps_funds_frozen", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := &subsiteRepository{db: db}

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
		mock.ExpectQuery(`FROM user_affiliates\s+WHERE user_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{
				"aff_quota", "aff_frozen_quota", "aff_history_quota",
				"aff_pending_withdrawal", "aff_total_withdrawn", "updated_at",
			}).AddRow("80.00000000", "0.00000000", "100.00000000", "5.00000000", "15.00000000", now))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests\s+WHERE owner_user_id = \$1\s+AND source_type = 'affiliate'\s+AND idempotency_key = \$2\s+FOR UPDATE`).
			WithArgs(int64(42), "idem-aff-auto").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`FROM user_payout_accounts\s+WHERE user_id = \$1\s+FOR SHARE`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{
				"usdt_network", "usdt_address", "usdt_label",
				"alipay_account_name", "alipay_qr_data", "alipay_qr_mime", "alipay_qr_sha256",
				"alipay_qr_size_bytes", "alipay_qr_width", "alipay_qr_height",
			}).AddRow("trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Main", "", nil, "", "", 0, 0, 0))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("12.00000000"))
		// Must insert status='approved', reviewed_by=NULL, reviewed_at=NOW() without touching paid fields.
		mock.ExpectQuery(`(?s)INSERT INTO subsite_withdrawal_requests .*owner_note, status, reviewed_by, reviewed_at.*'approved', NULL, NOW\(\)`).
			WithArgs(
				"AW202612230001", int64(42), "idem-aff-auto", "25.00000000", "usdt",
				"trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Main",
				"", nil, "", "", 0, 0, "auto approve cashout",
			).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(702)))
		// Funds must STILL be frozen in aff_pending_withdrawal (never released or marked withdrawn).
		mock.ExpectQuery(`UPDATE user_affiliates\s+SET aff_quota = \$1,\s+aff_pending_withdrawal = \$2`).
			WithArgs("55.00000000", "30.00000000", int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(now))
		mock.ExpectExec(`INSERT INTO user_affiliate_ledger`).
			WithArgs(int64(42), service.AffiliateLedgerActionWithdrawalRequest, "25.00000000", "12.00000000", "55.00000000", "0.00000000", "100.00000000").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
			WithArgs(int64(702)).
			WillReturnRows(sqlmock.NewRows(withdrawalRowColumns).AddRow(
				int64(702), "AW202612230001", "affiliate", nil, "", int64(42),
				"aff@example.test", "affuser", 0.0, 25.0, "usdt",
				"trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Main",
				"", false, "", "",
				"auto approve cashout", "approved", nil, "", now,
				nil, "", nil, "",
				"", "", now, now,
			))
		mock.ExpectCommit()

		res, err := repo.CreateAffiliateWithdrawalRequestAtomic(ctx, service.CreateAffiliateWithdrawalAtomicInput{
			OwnerUserID:    42,
			RequestNo:      "AW202612230001",
			IdempotencyKey: "idem-aff-auto",
			Amount:         decimal.NewFromInt(25),
			MinAmount:      decimal.NewFromInt(10),
			PayoutMethod:   service.PayoutMethodUSDT,
			OwnerNote:      "auto approve cashout",
			AutoApprove:    true,
		})
		require.NoError(t, err)
		require.Equal(t, service.WithdrawalStatusApproved, res.Withdrawal.Status)
		require.Nil(t, res.Withdrawal.ReviewedBy)
		require.NotNil(t, res.Withdrawal.ReviewedAt)
		require.Nil(t, res.Withdrawal.PaidBy)
		require.Nil(t, res.Withdrawal.PaidAt)
		require.InDelta(t, 55.0, res.Wallet.AvailableCommission, 1e-9)
		require.InDelta(t, 30.0, res.Wallet.PendingWithdrawal, 1e-9)
		require.InDelta(t, 15.0, res.Wallet.TotalWithdrawn, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("mark_paid_allows_null_reviewed_by_and_records_superadmin_and_settles_frozen", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := &subsiteRepository{db: db}

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT COALESCE\(source_type, 'subsite'\), subsite_id, owner_user_id\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1`).
			WithArgs(int64(702)).
			WillReturnRows(sqlmock.NewRows([]string{"source_type", "subsite_id", "owner_user_id"}).AddRow("affiliate", nil, int64(42)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(`SELECT aff_pending_withdrawal::text, aff_total_withdrawn::text\s+FROM user_affiliates\s+WHERE user_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_pending_withdrawal", "aff_total_withdrawn"}).AddRow("30.00000000", "15.00000000"))
		mock.ExpectQuery(`SELECT amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1\s+AND source_type = 'affiliate'\s+AND subsite_id IS NULL\s+FOR UPDATE`).
			WithArgs(int64(702)).
			WillReturnRows(sqlmock.NewRows([]string{"amount", "status", "reviewed_by"}).AddRow("25.00000000", "approved", nil))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("0.00000000"))
		mock.ExpectExec(`(?s)UPDATE subsite_withdrawal_requests\s+SET status = 'paid',\s+reviewed_by = COALESCE\(reviewed_by, \$1\)`).
			WithArgs(int64(9), "tx-auto-paid", "paid auto", int64(702)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE user_affiliates\s+SET aff_pending_withdrawal = \$1,\s+aff_total_withdrawn = \$2`).
			WithArgs("5.00000000", "40.00000000", int64(42)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
			WithArgs(int64(702)).
			WillReturnRows(sqlmock.NewRows(withdrawalRowColumns).AddRow(
				int64(702), "AW202612230001", "affiliate", nil, "", int64(42),
				"aff@example.test", "affuser", 0.0, 25.0, "usdt",
				"trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Main",
				"", false, "", "",
				"auto approve cashout", "paid", int64(9), "boss@example.test", now,
				int64(9), "boss@example.test", now, "tx-auto-paid",
				"paid auto", "", now, now,
			))
		mock.ExpectCommit()

		item, err := repo.MarkWithdrawalRequestPaidAtomic(ctx, 702, 9, "tx-auto-paid", "paid auto")
		require.NoError(t, err)
		require.Equal(t, service.WithdrawalStatusPaid, item.Status)
		require.NotNil(t, item.ReviewedBy)
		require.Equal(t, int64(9), *item.ReviewedBy)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("mark_paid_gate_b_blocks_on_post_approval_debt_then_reject_null_reviewer_offsets_debt", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := &subsiteRepository{db: db}

		// Step 1a: Negative users.balance accrued after auto-approve -> MarkPaid blocked with 409 WITHDRAWAL_DEBT_EXISTS
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT COALESCE\(source_type, 'subsite'\), subsite_id, owner_user_id\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1`).
			WithArgs(int64(702)).
			WillReturnRows(sqlmock.NewRows([]string{"source_type", "subsite_id", "owner_user_id"}).AddRow("affiliate", nil, int64(42)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(`SELECT aff_pending_withdrawal::text, aff_total_withdrawn::text\s+FROM user_affiliates\s+WHERE user_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_pending_withdrawal", "aff_total_withdrawn"}).AddRow("25.00000000", "0.00000000"))
		mock.ExpectQuery(`SELECT amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1\s+AND source_type = 'affiliate'\s+AND subsite_id IS NULL\s+FOR UPDATE`).
			WithArgs(int64(702)).
			WillReturnRows(sqlmock.NewRows([]string{"amount", "status", "reviewed_by"}).AddRow("25.00000000", "approved", nil))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("-10.00000000"))
		mock.ExpectRollback()

		_, err = repo.MarkWithdrawalRequestPaidAtomic(ctx, 702, 9, "tx-blocked", "should block")
		require.ErrorIs(t, err, service.ErrWithdrawalApproveDebtExists)

		// Step 1b: Closed subsite debt_balance > 0 accrued after auto-approve -> MarkPaid blocked with 409 WITHDRAWAL_DEBT_EXISTS
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT COALESCE\(source_type, 'subsite'\), subsite_id, owner_user_id\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1`).
			WithArgs(int64(702)).
			WillReturnRows(sqlmock.NewRows([]string{"source_type", "subsite_id", "owner_user_id"}).AddRow("affiliate", nil, int64(42)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(18)))
		mock.ExpectQuery(`SELECT aff_pending_withdrawal::text, aff_total_withdrawn::text\s+FROM user_affiliates\s+WHERE user_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_pending_withdrawal", "aff_total_withdrawn"}).AddRow("25.00000000", "0.00000000"))
		mock.ExpectQuery(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = ANY\(\$1\) ORDER BY subsite_id ASC FOR SHARE`).
			WithArgs(pq.Array([]int64{18})).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("6.50000000"))
		mock.ExpectQuery(`SELECT amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1\s+AND source_type = 'affiliate'\s+AND subsite_id IS NULL\s+FOR UPDATE`).
			WithArgs(int64(702)).
			WillReturnRows(sqlmock.NewRows([]string{"amount", "status", "reviewed_by"}).AddRow("25.00000000", "approved", nil))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("0.00000000"))
		mock.ExpectRollback()

		_, err = repo.MarkWithdrawalRequestPaidAtomic(ctx, 702, 9, "tx-blocked-closed", "should block closed debt")
		require.ErrorIs(t, err, service.ErrWithdrawalApproveDebtExists)

		// Step 2: Super-admin rejects the auto-approved (reviewed_by IS NULL) request ->
		// unfreezes 25, offsets -10 negative users.balance, credits 15 remainder to aff_quota, records reviewed_by=9.
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT COALESCE\(source_type, 'subsite'\), subsite_id, owner_user_id\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1`).
			WithArgs(int64(702)).
			WillReturnRows(sqlmock.NewRows([]string{"source_type", "subsite_id", "owner_user_id"}).AddRow("affiliate", nil, int64(42)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR SHARE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
		mock.ExpectQuery(`FROM user_affiliates\s+WHERE user_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{
				"aff_quota", "aff_frozen_quota", "aff_history_quota",
				"aff_pending_withdrawal", "aff_total_withdrawn", "updated_at",
			}).AddRow("5.00000000", "0.00000000", "100.00000000", "25.00000000", "0.00000000", now))
		mock.ExpectQuery(`SELECT request_no, owner_user_id, amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1\s+AND source_type = 'affiliate'\s+AND subsite_id IS NULL\s+FOR UPDATE`).
			WithArgs(int64(702)).
			WillReturnRows(sqlmock.NewRows([]string{"request_no", "owner_user_id", "amount", "status", "reviewed_by"}).AddRow("AW202612230001", int64(42), "25.00000000", "approved", nil))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR UPDATE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("-10.00000000"))
		mock.ExpectExec(`UPDATE users SET balance = balance \+ CAST\(\$1 AS numeric\), updated_at = \$2 WHERE id = \$3`).
			WithArgs("10.00000000", sqlmock.AnyArg(), int64(42)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE subsite_withdrawal_requests\s+SET status = 'rejected',\s+reviewed_by = \$1`).
			WithArgs(int64(9), "offset debt", "debt accrued", int64(702)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`UPDATE user_affiliates\s+SET aff_quota = \$1,\s+aff_pending_withdrawal = \$2`).
			WithArgs("20.00000000", "0.00000000", int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(now))
		mock.ExpectExec(`INSERT INTO user_affiliate_ledger`).
			WithArgs(int64(42), service.AffiliateLedgerActionWithdrawalDebtOffset, "10.00000000", "0.00000000", "5.00000000", "0.00000000", "100.00000000").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(`INSERT INTO user_affiliate_ledger`).
			WithArgs(int64(42), service.AffiliateLedgerActionWithdrawalRefund, "15.00000000", "0.00000000", "20.00000000", "0.00000000", "100.00000000").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
			WithArgs(int64(702)).
			WillReturnRows(sqlmock.NewRows(withdrawalRowColumns).AddRow(
				int64(702), "AW202612230001", "affiliate", nil, "", int64(42),
				"aff@example.test", "affuser", 0.0, 25.0, "usdt",
				"trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Main",
				"", false, "", "",
				"auto approve cashout", "rejected", int64(9), "boss@example.test", now,
				nil, "", nil, "",
				"debt accrued", "offset debt", now, now,
			))
		mock.ExpectCommit()

		rejRes, err := repo.RejectWithdrawalRequestAtomicWithEffect(ctx, 702, 9, "offset debt", "debt accrued")
		require.NoError(t, err)
		require.Equal(t, service.WithdrawalStatusRejected, rejRes.Withdrawal.Status)
		require.InDelta(t, 10.0, rejRes.BalanceOffset, 1e-9)
		require.NotNil(t, rejRes.Withdrawal.ReviewedBy)
		require.Equal(t, int64(9), *rejRes.Withdrawal.ReviewedBy)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestPayoutRepo_GateA_CreateAffiliateWithdrawal_IdempotentReplaySurfacesBalanceQueryError(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := &subsiteRepository{db: db}

	balErr := errors.New("balance query timeout")

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR SHARE`)).
		WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
	mock.ExpectQuery(`FROM user_affiliates\s+WHERE user_id = \$1\s+FOR UPDATE`).
		WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{
			"aff_quota", "aff_frozen_quota", "aff_history_quota",
			"aff_pending_withdrawal", "aff_total_withdrawn", "updated_at",
		}).AddRow("80.00000000", "0.00000000", "100.00000000", "0.00000000", "20.00000000", now))
	mock.ExpectQuery(`FROM subsite_withdrawal_requests\s+WHERE owner_user_id = \$1\s+AND source_type = 'affiliate'\s+AND idempotency_key = \$2\s+FOR UPDATE`).
		WithArgs(int64(42), "idem-aff-replay").
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "payout_method"}).AddRow(int64(701), "25.00000000", service.PayoutMethodUSDT))
	mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
		WithArgs(int64(701)).
		WillReturnRows(mockAffiliateWithdrawalRow(now, "pending"))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`)).
		WithArgs(int64(42)).
		WillReturnError(balErr)
	mock.ExpectRollback()

	res, err := repo.CreateAffiliateWithdrawalRequestAtomic(ctx, service.CreateAffiliateWithdrawalAtomicInput{
		OwnerUserID:    42,
		RequestNo:      "AW202612180001",
		IdempotencyKey: "idem-aff-replay",
		Amount:         decimal.NewFromInt(25),
		MinAmount:      decimal.NewFromInt(10),
		PayoutMethod:   service.PayoutMethodUSDT,
	})
	require.Nil(t, res)
	require.ErrorIs(t, err, balErr)
	require.NoError(t, mock.ExpectationsWereMet())
}
