//go:build unit

package repository

import (
	"context"
	"database/sql"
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
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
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
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE users SET balance = balance + $1, updated_at = $2 WHERE id = $3`)).
			WithArgs(15.0, sqlmock.AnyArg(), int64(42)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE subsite_withdrawal_requests\s+SET status = 'cancelled'`).
			WithArgs(int64(701)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Remaining 10 added to aff_quota (5 -> 15), pending 25 -> 0
		mock.ExpectQuery(`UPDATE user_affiliates\s+SET aff_quota = \$1,\s+aff_pending_withdrawal = \$2`).
			WithArgs("15.00000000", "0.00000000", int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(now))
		mock.ExpectExec(`INSERT INTO user_affiliate_ledger`).
			WithArgs(int64(42), service.AffiliateLedgerActionWithdrawalRefund, "25.00000000", "0.00000000", "15.00000000", "0.00000000", "100.00000000").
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
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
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
				"total_earned", "total_withdrawn", "debt_balance",
			}).AddRow("0.00000000", "0.00000000", "0.00000000", "50.00000000", "0.00000000", "8.00000000"))
		mock.ExpectQuery(`SELECT request_no, owner_user_id, amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1\s+AND source_type = 'affiliate'\s+AND subsite_id IS NULL\s+FOR UPDATE`).
			WithArgs(int64(701)).
			WillReturnRows(sqlmock.NewRows([]string{"request_no", "owner_user_id", "amount", "status", "reviewed_by"}).
				AddRow("AW202612180001", int64(42), "25.00000000", "pending", nil))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR UPDATE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("-5.00000000"))
		// Step 1: Offset 5 into users.balance -> remaining 20
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE users SET balance = balance + $1, updated_at = $2 WHERE id = $3`)).
			WithArgs(5.0, sqlmock.AnyArg(), int64(42)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE subsite_withdrawal_requests\s+SET status = 'cancelled'`).
			WithArgs(int64(701)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Step 2: Deduct aff_pending_withdrawal without crediting aff_quota
		mock.ExpectQuery(`UPDATE user_affiliates\s+SET aff_pending_withdrawal = \$1`).
			WithArgs("0.00000000", int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(now))
		// Step 3: Credit remaining 20 into subsite_wallets -> offsets 8 debt, +12 available, +20 total_earned (50->70)
		mock.ExpectQuery(`UPDATE subsite_wallets\s+SET available_commission = \$1,\s+debt_balance = \$2,\s+total_earned = \$3`).
			WithArgs("12.00000000", "0.00000000", "70.00000000", int64(55)).
			WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(now))
		mock.ExpectExec(`INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(55), service.SubsiteLedgerSourceAffiliateWalletMerge, "aff:withdrawal:AW202612180001:cancel", int64(42), service.SubsiteCommissionFundingScopeAffiliate, "20.00000000", service.SubsiteLedgerStatusThawed, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(`INSERT INTO user_affiliate_ledger`).
			WithArgs(int64(42), service.AffiliateLedgerActionWithdrawalRefundToSubsite, "25.00000000", "0.00000000", "0.00000000", "0.00000000", "100.00000000", int64(55)).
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
}

func TestPayoutRepo_TransferQuotaToBalance_BlocksPendingSubsiteOwner(t *testing.T) {
	ctx := context.Background()
	repo, mock := newMockAffiliateRepo(t)

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
		WithArgs(int64(19)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(88), service.SubsiteStatusPending))
	mock.ExpectRollback()

	_, _, err := repo.TransferQuotaToBalance(ctx, 19)
	require.ErrorIs(t, err, service.ErrAffiliateWalletUnifiedToSubsite)
	require.NoError(t, mock.ExpectationsWereMet())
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
	mock.ExpectQuery(`SELECT aff_pending_withdrawal::text, aff_total_withdrawn::text\s+FROM user_affiliates\s+WHERE user_id = \$1\s+FOR UPDATE`).
		WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"aff_pending_withdrawal", "aff_total_withdrawn"}).AddRow("35.00000000", "15.00000000"))
	mock.ExpectQuery(`SELECT amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1\s+AND source_type = 'affiliate'\s+AND subsite_id IS NULL\s+FOR UPDATE`).
		WithArgs(int64(701)).
		WillReturnRows(sqlmock.NewRows([]string{"amount", "status", "reviewed_by"}).AddRow("25.00000000", "approved", int64(1)))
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
