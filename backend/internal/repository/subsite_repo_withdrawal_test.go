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
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

var withdrawalRowColumns = []string{
	"id", "request_no", "source_type", "subsite_id", "site_name", "owner_user_id",
	"owner_email", "owner_username", "owner_debt_balance", "amount", "payout_method",
	"snapshot_usdt_network", "snapshot_usdt_address", "snapshot_usdt_label",
	"snapshot_alipay_account_name", "has_snapshot_alipay_qr",
	"snapshot_alipay_qr_mime", "snapshot_alipay_qr_sha256",
	"owner_note", "status", "reviewed_by", "reviewed_by_email", "reviewed_at",
	"paid_by", "paid_by_email", "paid_at", "payout_reference",
	"admin_note", "reject_reason", "created_at", "updated_at",
}

func mockWithdrawalRow(now time.Time, status string) *sqlmock.Rows {
	return sqlmock.NewRows(withdrawalRowColumns).AddRow(
		int64(99), "SW202612080001", "subsite", int64(10), "Demo Site", int64(7),
		"owner@example.test", "owner", 0.0, 25.0, "usdt",
		"trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Main",
		"", false, "", "",
		"please pay", status, nil, "", nil,
		nil, "", nil, "",
		"", "", now, now,
	)
}

func TestSubsiteRepo_CreateWithdrawalRequestAtomic_CanonicalLockOrderAndSnapshot(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &subsiteRepository{db: db}
	now := time.Now().UTC()

	mock.ExpectBegin()
	// Lock 1: subsites FOR SHARE
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, owner_user_id FROM subsites WHERE id = $1 FOR SHARE`)).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"status", "owner_user_id"}).AddRow("active", int64(7)))
	// Lock 2: subsite_wallets FOR UPDATE
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, pending_withdrawal::text,\s+total_earned::text, total_withdrawn::text, debt_balance::text, updated_at\s+FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{
			"frozen_commission", "available_commission", "pending_withdrawal",
			"total_earned", "total_withdrawn", "debt_balance", "updated_at",
		}).AddRow("5.00000000", "100.00000000", "10.00000000", "200.00000000", "85.00000000", "0.00000000", now))
	// Lock 3a: idempotency lookup
	mock.ExpectQuery(`SELECT id, amount::text, payout_method\s+FROM subsite_withdrawal_requests\s+WHERE subsite_id = \$1 AND idempotency_key = \$2\s+FOR UPDATE`).
		WithArgs(int64(10), "idem-key-1").
		WillReturnError(sql.ErrNoRows)
	// Lock 3b (L5a -> L5b): user_payout_accounts FOR SHARE then subsite_payout_accounts FOR SHARE
	mock.ExpectQuery(`SELECT usdt_network, usdt_address, usdt_label,\s+alipay_account_name, alipay_qr_data, alipay_qr_mime, alipay_qr_sha256,\s+alipay_qr_size_bytes, alipay_qr_width, alipay_qr_height, updated_at\s+FROM user_payout_accounts\s+WHERE user_id = \$1\s+FOR SHARE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{
			"usdt_network", "usdt_address", "usdt_label",
			"alipay_account_name", "alipay_qr_data", "alipay_qr_mime", "alipay_qr_sha256",
			"alipay_qr_size_bytes", "alipay_qr_width", "alipay_qr_height", "updated_at",
		}).AddRow("trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Main", "", nil, "", "", 0, 0, 0, now))
	mock.ExpectQuery(`SELECT usdt_network, usdt_address, usdt_label,\s+alipay_account_name, alipay_qr_data, alipay_qr_mime, alipay_qr_sha256,\s+alipay_qr_size_bytes, alipay_qr_width, alipay_qr_height, updated_at\s+FROM subsite_payout_accounts\s+WHERE subsite_id = \$1\s+FOR SHARE`).
		WithArgs(int64(10)).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`)).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("10.00000000"))
	// Insert withdrawal request with snapshot
	mock.ExpectQuery(`INSERT INTO subsite_withdrawal_requests`).
		WithArgs(
			"SW202612080001", int64(10), int64(7), "idem-key-1", "25.00000000", "usdt",
			"trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Main",
			"", nil, "", "", 0, 0, "please pay",
		).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(99)))
	// Update wallet: avail 100->75, pending 10->35
	mock.ExpectQuery(`UPDATE subsite_wallets\s+SET available_commission = \$1,\s+pending_withdrawal = \$2,\s+updated_at = NOW\(\)\s+WHERE subsite_id = \$3\s+RETURNING updated_at`).
		WithArgs("75.00000000", "35.00000000", int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(now))
	// Insert negative withdrawal_request ledger entry
	mock.ExpectExec(`INSERT INTO subsite_commission_ledger`).
		WithArgs(int64(10), service.SubsiteLedgerSourceWithdrawalRequest, "SW202612080001", int64(7), "-25.00000000", service.SubsiteLedgerStatusSettled, "commission withdrawal request (usdt)").
		WillReturnResult(sqlmock.NewResult(1, 1))
	// Re-read joined withdrawal row
	mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
		WithArgs(int64(99)).
		WillReturnRows(mockWithdrawalRow(now, "pending"))
	mock.ExpectCommit()

	res, err := repo.CreateWithdrawalRequestAtomic(context.Background(), service.CreateSubsiteWithdrawalAtomicInput{
		SubsiteID:      10,
		OwnerUserID:    7,
		RequestNo:      "SW202612080001",
		IdempotencyKey: "idem-key-1",
		Amount:         decimal.NewFromInt(25),
		MinAmount:      decimal.NewFromInt(10),
		PayoutMethod:   service.SubsitePayoutMethodUSDT,
		OwnerNote:      "please pay",
	})
	require.NoError(t, err)
	require.False(t, res.IdempotentReplay)
	require.Equal(t, int64(99), res.Withdrawal.ID)
	require.InDelta(t, 75.0, res.Wallet.AvailableCommission, 1e-9)
	require.InDelta(t, 35.0, res.Wallet.PendingWithdrawal, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_CreateWithdrawalRequestAtomic_IdempotencyReplayAndConflict(t *testing.T) {
	t.Run("exact_replay_returns_existing_without_rededucting", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := &subsiteRepository{db: db}
		now := time.Now().UTC()

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, owner_user_id FROM subsites WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"status", "owner_user_id"}).AddRow("active", int64(7)))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{
				"frozen_commission", "available_commission", "pending_withdrawal",
				"total_earned", "total_withdrawn", "debt_balance", "updated_at",
			}).AddRow("0", "75.00000000", "25.00000000", "100", "0", "0", now))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests\s+WHERE subsite_id = \$1 AND idempotency_key = \$2\s+FOR UPDATE`).
			WithArgs(int64(10), "idem-1").
			WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "payout_method"}).AddRow(int64(99), "25.00000000", "usdt"))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
			WithArgs(int64(99)).
			WillReturnRows(mockWithdrawalRow(now, "pending"))
		mock.ExpectCommit()

		res, err := repo.CreateWithdrawalRequestAtomic(context.Background(), service.CreateSubsiteWithdrawalAtomicInput{
			SubsiteID:      10,
			OwnerUserID:    7,
			RequestNo:      "SW-NEW",
			IdempotencyKey: "idem-1",
			Amount:         decimal.NewFromInt(25),
			MinAmount:      decimal.NewFromInt(100), // Raised above original 25 after submission; keyed replay must still succeed
			PayoutMethod:   service.SubsitePayoutMethodUSDT,
		})
		require.NoError(t, err)
		require.True(t, res.IdempotentReplay)
		require.Equal(t, int64(99), res.Withdrawal.ID)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("legacy_decimal_keyed_replay_succeeds_while_new_keyed_decimal_is_rejected", func(t *testing.T) {
		// 1. Exact replay of pre-release decimal row (19.21) succeeds
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := &subsiteRepository{db: db}
		now := time.Now().UTC()

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, owner_user_id FROM subsites WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"status", "owner_user_id"}).AddRow("active", int64(7)))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{
				"frozen_commission", "available_commission", "pending_withdrawal",
				"total_earned", "total_withdrawn", "debt_balance", "updated_at",
			}).AddRow("0", "80.79000000", "19.21000000", "100", "0", "0", now))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests\s+WHERE subsite_id = \$1 AND idempotency_key = \$2\s+FOR UPDATE`).
			WithArgs(int64(10), "idem-legacy-1921").
			WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "payout_method"}).AddRow(int64(99), "19.21000000", "usdt"))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
			WithArgs(int64(99)).
			WillReturnRows(mockWithdrawalRow(now, "pending"))
		mock.ExpectCommit()

		res, err := repo.CreateWithdrawalRequestAtomic(context.Background(), service.CreateSubsiteWithdrawalAtomicInput{
			SubsiteID:      10,
			OwnerUserID:    7,
			RequestNo:      "SW-REPLAY",
			IdempotencyKey: "idem-legacy-1921",
			Amount:         decimal.RequireFromString("19.21"),
			MinAmount:      decimal.NewFromInt(10),
			PayoutMethod:   service.SubsitePayoutMethodUSDT,
		})
		require.NoError(t, err)
		require.True(t, res.IdempotentReplay)
		require.NoError(t, mock.ExpectationsWereMet())

		// 2. Miss on idempotency lookup for a decimal amount rejects with ErrSubsiteWithdrawalAmountPrecision
		db2, mock2, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db2.Close() }()
		repo2 := &subsiteRepository{db: db2}

		mock2.ExpectBegin()
		mock2.ExpectQuery(regexp.QuoteMeta(`SELECT status, owner_user_id FROM subsites WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"status", "owner_user_id"}).AddRow("active", int64(7)))
		mock2.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock2.ExpectQuery(`FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{
				"frozen_commission", "available_commission", "pending_withdrawal",
				"total_earned", "total_withdrawn", "debt_balance", "updated_at",
			}).AddRow("0", "100.00000000", "0.00000000", "100", "0", "0", now))
		mock2.ExpectQuery(`FROM subsite_withdrawal_requests\s+WHERE subsite_id = \$1 AND idempotency_key = \$2\s+FOR UPDATE`).
			WithArgs(int64(10), "idem-new-miss").
			WillReturnError(sql.ErrNoRows)
		mock2.ExpectRollback()

		_, err = repo2.CreateWithdrawalRequestAtomic(context.Background(), service.CreateSubsiteWithdrawalAtomicInput{
			SubsiteID:      10,
			OwnerUserID:    7,
			RequestNo:      "SW-NEW-DEC",
			IdempotencyKey: "idem-new-miss",
			Amount:         decimal.RequireFromString("19.21"),
			MinAmount:      decimal.NewFromInt(10),
			PayoutMethod:   service.SubsitePayoutMethodUSDT,
		})
		require.ErrorIs(t, err, service.ErrSubsiteWithdrawalAmountPrecision)
		require.NoError(t, mock2.ExpectationsWereMet())
	})

	t.Run("mismatched_payout_version_returns_conflict", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := &subsiteRepository{db: db}
		now := time.Now().UTC()

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, owner_user_id FROM subsites WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"status", "owner_user_id"}).AddRow("active", int64(7)))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{
				"frozen_commission", "available_commission", "pending_withdrawal",
				"total_earned", "total_withdrawn", "debt_balance", "updated_at",
			}).AddRow("0", "100.00000000", "0.00000000", "100", "0", "0", now))
		mock.ExpectQuery(`FROM user_payout_accounts\s+WHERE user_id = \$1\s+FOR SHARE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{
				"usdt_network", "usdt_address", "usdt_label",
				"alipay_account_name", "alipay_qr_data", "alipay_qr_mime", "alipay_qr_sha256",
				"alipay_qr_size_bytes", "alipay_qr_width", "alipay_qr_height", "updated_at",
			}).AddRow("trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Updated Label", "", nil, "", "", 0, 0, 0, now))
		mock.ExpectQuery(`FROM subsite_payout_accounts\s+WHERE subsite_id = \$1\s+FOR SHARE`).
			WithArgs(int64(10)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("10.00000000"))
		mock.ExpectRollback()

		_, err = repo.CreateWithdrawalRequestAtomic(context.Background(), service.CreateSubsiteWithdrawalAtomicInput{
			SubsiteID:             10,
			OwnerUserID:           7,
			RequestNo:             "SW-VER",
			Amount:                decimal.NewFromInt(25),
			MinAmount:             decimal.NewFromInt(10),
			PayoutMethod:          service.SubsitePayoutMethodUSDT,
			ExpectedPayoutVersion: "stale-version-hash",
		})
		require.ErrorIs(t, err, service.ErrSubsitePayoutAccountChanged)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("mismatched_amount_returns_conflict", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := &subsiteRepository{db: db}
		now := time.Now().UTC()

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, owner_user_id FROM subsites WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"status", "owner_user_id"}).AddRow("active", int64(7)))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{
				"frozen_commission", "available_commission", "pending_withdrawal",
				"total_earned", "total_withdrawn", "debt_balance", "updated_at",
			}).AddRow("0", "75.00000000", "25.00000000", "100", "0", "0", now))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests\s+WHERE subsite_id = \$1 AND idempotency_key = \$2\s+FOR UPDATE`).
			WithArgs(int64(10), "idem-1").
			WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "payout_method"}).AddRow(int64(99), "25.00000000", "usdt"))
		mock.ExpectRollback()

		_, err = repo.CreateWithdrawalRequestAtomic(context.Background(), service.CreateSubsiteWithdrawalAtomicInput{
			SubsiteID:      10,
			OwnerUserID:    7,
			RequestNo:      "SW-NEW",
			IdempotencyKey: "idem-1",
			Amount:         decimal.NewFromInt(30),
			MinAmount:      decimal.NewFromInt(10),
			PayoutMethod:   service.SubsitePayoutMethodUSDT,
		})
		require.ErrorIs(t, err, service.ErrSubsiteWithdrawalIdempotencyConflict)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepo_CancelWithdrawalRequestAtomic_OffsetsDebtFirst(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &subsiteRepository{db: db}
	now := time.Now().UTC()

	// Wallet has available=0, pending=25, debt=7 -> refund 25 offsets 7 debt first, credits 18 available!
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT status FROM subsites WHERE id = $1 FOR SHARE`)).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow("active"))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{
			"frozen_commission", "available_commission", "pending_withdrawal",
			"total_earned", "total_withdrawn", "debt_balance",
		}).AddRow("0", "0.00000000", "25.00000000", "100", "0", "7.00000000"))
	mock.ExpectQuery(`SELECT request_no, owner_user_id, amount::text, status\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1 AND subsite_id = \$2\s+FOR UPDATE`).
		WithArgs(int64(99), int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"request_no", "owner_user_id", "amount", "status"}).
			AddRow("SW202612080001", int64(7), "25.00000000", "pending"))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR UPDATE`)).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("0.00000000"))
	mock.ExpectExec(`UPDATE subsite_withdrawal_requests\s+SET status = 'cancelled'`).
		WithArgs(int64(99)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`UPDATE subsite_wallets\s+SET available_commission = \$1,\s+pending_withdrawal = \$2,\s+debt_balance = \$3`).
		WithArgs("18.00000000", "0.00000000", "0.00000000", int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(now))
	mock.ExpectExec(`INSERT INTO subsite_commission_ledger`).
		WithArgs(int64(10), service.SubsiteLedgerSourceWithdrawalRefund, "SW202612080001:cancel", int64(7), "25.00000000", service.SubsiteLedgerStatusSettled, "commission withdrawal cancelled by owner").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
		WithArgs(int64(99)).
		WillReturnRows(mockWithdrawalRow(now, "cancelled"))
	mock.ExpectCommit()

	res, err := repo.CancelWithdrawalRequestAtomic(context.Background(), 10, 7, 99)
	require.NoError(t, err)
	require.Equal(t, "cancelled", res.Withdrawal.Status)
	require.InDelta(t, 18.0, res.Wallet.AvailableCommission, 1e-9)
	require.InDelta(t, 0.0, res.Wallet.PendingWithdrawal, 1e-9)
	require.InDelta(t, 0.0, res.Wallet.DebtBalance, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_AdminStateMachine_ApproveMarkPaidReject(t *testing.T) {
	t.Run("approve_mark_paid_true_rejected_requires_claim_first", func(t *testing.T) {
		db, _, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := &subsiteRepository{db: db}
		_, err = repo.ApproveWithdrawalRequestAtomic(context.Background(), 99, 1, true, "tx-hash-001", "fast track")
		require.ErrorIs(t, err, service.ErrSubsiteWithdrawalApproveFirstRequired)
	})

	t.Run("mark_paid_requires_approved_and_claiming_admin_then_moves_pending_to_total_withdrawn", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := &subsiteRepository{db: db}
		now := time.Now().UTC()

		// Non-claiming admin (adminID=2 while reviewed_by=1) must be rejected.
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT COALESCE\(source_type, 'subsite'\), subsite_id, owner_user_id\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1`).
			WithArgs(int64(99)).
			WillReturnRows(sqlmock.NewRows([]string{"source_type", "subsite_id", "owner_user_id"}).AddRow("subsite", int64(10), int64(7)))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT pending_withdrawal::text, total_withdrawn::text, debt_balance::text\s+FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"pending_withdrawal", "total_withdrawn", "debt_balance"}).AddRow("40.00000000", "60.00000000", "0.00000000"))
		mock.ExpectQuery(`SELECT amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1 AND subsite_id = \$2\s+FOR UPDATE`).
			WithArgs(int64(99), int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"amount", "status", "reviewed_by"}).AddRow("25.00000000", "approved", int64(1)))
		mock.ExpectRollback()

		_, err = repo.MarkWithdrawalRequestPaidAtomic(context.Background(), 99, 2, "tx-hash-001", "other admin")
		require.ErrorIs(t, err, service.ErrSubsiteWithdrawalClaimedByOther)

		// Claiming admin (adminID=1) succeeds and moves pending_withdrawal -> total_withdrawn in canonical order.
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT COALESCE\(source_type, 'subsite'\), subsite_id, owner_user_id\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1`).
			WithArgs(int64(99)).
			WillReturnRows(sqlmock.NewRows([]string{"source_type", "subsite_id", "owner_user_id"}).AddRow("subsite", int64(10), int64(7)))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT pending_withdrawal::text, total_withdrawn::text, debt_balance::text\s+FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"pending_withdrawal", "total_withdrawn", "debt_balance"}).AddRow("40.00000000", "60.00000000", "0.00000000"))
		mock.ExpectQuery(`SELECT amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1 AND subsite_id = \$2\s+FOR UPDATE`).
			WithArgs(int64(99), int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"amount", "status", "reviewed_by"}).AddRow("25.00000000", "approved", int64(1)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("0.00000000"))
		mock.ExpectExec(`UPDATE subsite_withdrawal_requests\s+SET status = 'paid'`).
			WithArgs(int64(1), "tx-hash-001", "manual payout", int64(99)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE subsite_wallets\s+SET pending_withdrawal = \$1,\s+total_withdrawn = \$2`).
			WithArgs("15.00000000", "85.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
			WithArgs(int64(99)).
			WillReturnRows(mockWithdrawalRow(now, "paid"))
		mock.ExpectCommit()

		item, err := repo.MarkWithdrawalRequestPaidAtomic(context.Background(), 99, 1, "tx-hash-001", "manual payout")
		require.NoError(t, err)
		require.Equal(t, "paid", item.Status)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("reject_pending_refunds_debt_then_available_and_reject_approved_conflicts", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := &subsiteRepository{db: db}
		now := time.Now().UTC()

		// Approved (claimed) request cannot be rejected/refunded.
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT COALESCE\(source_type, 'subsite'\), subsite_id, owner_user_id\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1`).
			WithArgs(int64(99)).
			WillReturnRows(sqlmock.NewRows([]string{"source_type", "subsite_id", "owner_user_id"}).AddRow("subsite", int64(10), int64(7)))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT available_commission::text, pending_withdrawal::text, debt_balance::text\s+FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"available_commission", "pending_withdrawal", "debt_balance"}).AddRow("5.00000000", "25.00000000", "10.00000000"))
		// Another admin cannot reject an already-approved (claimed) withdrawal.
		mock.ExpectQuery(`SELECT request_no, owner_user_id, amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1 AND subsite_id = \$2\s+FOR UPDATE`).
			WithArgs(int64(99), int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"request_no", "owner_user_id", "amount", "status", "reviewed_by"}).AddRow("SW202612080001", int64(7), "25.00000000", "approved", int64(2)))
		mock.ExpectRollback()

		_, err = repo.RejectWithdrawalRequestAtomic(context.Background(), 99, 1, "invalid qr", "manual check")
		require.ErrorIs(t, err, service.ErrSubsiteWithdrawalClaimedByOther)

		// Claiming admin CAN reject a confirmed-unpaid approved withdrawal and release funds via debt-first refund.
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT COALESCE\(source_type, 'subsite'\), subsite_id, owner_user_id\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1`).
			WithArgs(int64(99)).
			WillReturnRows(sqlmock.NewRows([]string{"source_type", "subsite_id", "owner_user_id"}).AddRow("subsite", int64(10), int64(7)))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT available_commission::text, pending_withdrawal::text, debt_balance::text\s+FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"available_commission", "pending_withdrawal", "debt_balance"}).AddRow("5.00000000", "25.00000000", "10.00000000"))
		mock.ExpectQuery(`SELECT request_no, owner_user_id, amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1 AND subsite_id = \$2\s+FOR UPDATE`).
			WithArgs(int64(99), int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"request_no", "owner_user_id", "amount", "status", "reviewed_by"}).AddRow("SW202612080001", int64(7), "25.00000000", "approved", int64(1)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("0.00000000"))
		mock.ExpectExec(`UPDATE subsite_withdrawal_requests\s+SET status = 'rejected'`).
			WithArgs(int64(1), "transfer bounced unpaid", "confirmed unpaid", int64(99)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE subsite_wallets\s+SET available_commission = \$1,\s+pending_withdrawal = \$2,\s+debt_balance = \$3`).
			WithArgs("20.00000000", "0.00000000", "0.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(10), service.SubsiteLedgerSourceWithdrawalRefund, "SW202612080001:reject", int64(7), "25.00000000", service.SubsiteLedgerStatusSettled, "commission withdrawal rejected: transfer bounced unpaid").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
			WithArgs(int64(99)).
			WillReturnRows(mockWithdrawalRow(now, "rejected"))
		mock.ExpectCommit()

		recovered, err := repo.RejectWithdrawalRequestAtomic(context.Background(), 99, 1, "transfer bounced unpaid", "confirmed unpaid")
		require.NoError(t, err)
		require.Equal(t, "rejected", recovered.Status)

		// Pending request can be rejected: refund 25 -> offsets 10 debt -> remaining 15 adds to 5 avail = 20.00000000.
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT COALESCE\(source_type, 'subsite'\), subsite_id, owner_user_id\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1`).
			WithArgs(int64(99)).
			WillReturnRows(sqlmock.NewRows([]string{"source_type", "subsite_id", "owner_user_id"}).AddRow("subsite", int64(10), int64(7)))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT available_commission::text, pending_withdrawal::text, debt_balance::text\s+FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"available_commission", "pending_withdrawal", "debt_balance"}).AddRow("5.00000000", "25.00000000", "10.00000000"))
		mock.ExpectQuery(`SELECT request_no, owner_user_id, amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1 AND subsite_id = \$2\s+FOR UPDATE`).
			WithArgs(int64(99), int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"request_no", "owner_user_id", "amount", "status", "reviewed_by"}).AddRow("SW202612080001", int64(7), "25.00000000", "pending", nil))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("0.00000000"))
		mock.ExpectExec(`UPDATE subsite_withdrawal_requests\s+SET status = 'rejected'`).
			WithArgs(int64(1), "invalid qr", "manual check", int64(99)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE subsite_wallets\s+SET available_commission = \$1,\s+pending_withdrawal = \$2,\s+debt_balance = \$3`).
			WithArgs("20.00000000", "0.00000000", "0.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(10), service.SubsiteLedgerSourceWithdrawalRefund, "SW202612080001:reject", int64(7), "25.00000000", service.SubsiteLedgerStatusSettled, "commission withdrawal rejected: invalid qr").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
			WithArgs(int64(99)).
			WillReturnRows(mockWithdrawalRow(now, "rejected"))
		mock.ExpectCommit()

		item, err := repo.RejectWithdrawalRequestAtomic(context.Background(), 99, 1, "invalid qr", "manual check")
		require.NoError(t, err)
		require.Equal(t, "rejected", item.Status)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepo_AutoApproveAndSecondGateLifecycle_Subsite(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	t.Run("auto_approve_inserts_approved_with_null_reviewer_and_keeps_commission_frozen", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := &subsiteRepository{db: db}

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, owner_user_id FROM subsites WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"status", "owner_user_id"}).AddRow("active", int64(7)))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, pending_withdrawal::text,\s+total_earned::text, total_withdrawn::text, debt_balance::text, updated_at\s+FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{
				"frozen_commission", "available_commission", "pending_withdrawal",
				"total_earned", "total_withdrawn", "debt_balance", "updated_at",
			}).AddRow("5.00000000", "100.00000000", "10.00000000", "200.00000000", "85.00000000", "0.00000000", now))
		mock.ExpectQuery(`SELECT id, amount::text, payout_method\s+FROM subsite_withdrawal_requests\s+WHERE subsite_id = \$1 AND idempotency_key = \$2\s+FOR UPDATE`).
			WithArgs(int64(10), "idem-sub-auto").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`SELECT usdt_network, usdt_address, usdt_label,\s+alipay_account_name, alipay_qr_data, alipay_qr_mime, alipay_qr_sha256,\s+alipay_qr_size_bytes, alipay_qr_width, alipay_qr_height, updated_at\s+FROM user_payout_accounts\s+WHERE user_id = \$1\s+FOR SHARE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{
				"usdt_network", "usdt_address", "usdt_label",
				"alipay_account_name", "alipay_qr_data", "alipay_qr_mime", "alipay_qr_sha256",
				"alipay_qr_size_bytes", "alipay_qr_width", "alipay_qr_height", "updated_at",
			}).AddRow("trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Main", "", nil, "", "", 0, 0, 0, now))
		mock.ExpectQuery(`SELECT usdt_network, usdt_address, usdt_label,\s+alipay_account_name, alipay_qr_data, alipay_qr_mime, alipay_qr_sha256,\s+alipay_qr_size_bytes, alipay_qr_width, alipay_qr_height, updated_at\s+FROM subsite_payout_accounts\s+WHERE subsite_id = \$1\s+FOR SHARE`).
			WithArgs(int64(10)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("10.00000000"))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_withdrawal_requests .*owner_note, status, reviewed_by, reviewed_at.*'approved', NULL, NOW\(\)`).
			WithArgs(
				"SW202612230001", int64(10), int64(7), "idem-sub-auto", "25.00000000", "usdt",
				"trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Main",
				"", nil, "", "", 0, 0, "auto approve subsite",
			).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(199)))
		mock.ExpectQuery(`UPDATE subsite_wallets\s+SET available_commission = \$1,\s+pending_withdrawal = \$2,\s+updated_at = NOW\(\)\s+WHERE subsite_id = \$3\s+RETURNING updated_at`).
			WithArgs("75.00000000", "35.00000000", int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(now))
		mock.ExpectExec(`INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(10), service.SubsiteLedgerSourceWithdrawalRequest, "SW202612230001", int64(7), "-25.00000000", service.SubsiteLedgerStatusSettled, "commission withdrawal request (usdt)").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
			WithArgs(int64(199)).
			WillReturnRows(sqlmock.NewRows(withdrawalRowColumns).AddRow(
				int64(199), "SW202612230001", "subsite", int64(10), "Demo Site", int64(7),
				"owner@example.test", "owner", 0.0, 25.0, "usdt",
				"trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Main",
				"", false, "", "",
				"auto approve subsite", "approved", nil, "", now,
				nil, "", nil, "",
				"", "", now, now,
			))
		mock.ExpectCommit()

		res, err := repo.CreateWithdrawalRequestAtomic(ctx, service.CreateSubsiteWithdrawalAtomicInput{
			SubsiteID:      10,
			OwnerUserID:    7,
			RequestNo:      "SW202612230001",
			IdempotencyKey: "idem-sub-auto",
			Amount:         decimal.NewFromInt(25),
			MinAmount:      decimal.NewFromInt(10),
			PayoutMethod:   service.SubsitePayoutMethodUSDT,
			OwnerNote:      "auto approve subsite",
			AutoApprove:    true,
		})
		require.NoError(t, err)
		require.Equal(t, service.SubsiteWithdrawalStatusApproved, res.Withdrawal.Status)
		require.Nil(t, res.Withdrawal.ReviewedBy)
		require.NotNil(t, res.Withdrawal.ReviewedAt)
		require.Nil(t, res.Withdrawal.PaidBy)
		require.InDelta(t, 75.0, res.Wallet.AvailableCommission, 1e-9)
		require.InDelta(t, 35.0, res.Wallet.PendingWithdrawal, 1e-9)
		require.InDelta(t, 85.0, res.Wallet.TotalWithdrawn, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("mark_paid_allows_null_reviewed_by_and_records_admin_and_moves_frozen", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := &subsiteRepository{db: db}

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT COALESCE\(source_type, 'subsite'\), subsite_id, owner_user_id\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1`).
			WithArgs(int64(199)).
			WillReturnRows(sqlmock.NewRows([]string{"source_type", "subsite_id", "owner_user_id"}).AddRow("subsite", int64(10), int64(7)))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT pending_withdrawal::text, total_withdrawn::text, debt_balance::text\s+FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"pending_withdrawal", "total_withdrawn", "debt_balance"}).AddRow("35.00000000", "85.00000000", "0.00000000"))
		mock.ExpectQuery(`SELECT amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1 AND subsite_id = \$2\s+FOR UPDATE`).
			WithArgs(int64(199), int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"amount", "status", "reviewed_by"}).AddRow("25.00000000", "approved", nil))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("0.00000000"))
		mock.ExpectExec(`(?s)UPDATE subsite_withdrawal_requests\s+SET status = 'paid',\s+reviewed_by = COALESCE\(reviewed_by, \$1\)`).
			WithArgs(int64(8), "tx-sub-auto", "paid by boss", int64(199)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE subsite_wallets\s+SET pending_withdrawal = \$1,\s+total_withdrawn = \$2`).
			WithArgs("10.00000000", "110.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
			WithArgs(int64(199)).
			WillReturnRows(sqlmock.NewRows(withdrawalRowColumns).AddRow(
				int64(199), "SW202612230001", "subsite", int64(10), "Demo Site", int64(7),
				"owner@example.test", "owner", 0.0, 25.0, "usdt",
				"trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Main",
				"", false, "", "",
				"auto approve subsite", "paid", int64(8), "boss@example.test", now,
				int64(8), "boss@example.test", now, "tx-sub-auto",
				"paid by boss", "", now, now,
			))
		mock.ExpectCommit()

		item, err := repo.MarkWithdrawalRequestPaidAtomic(ctx, 199, 8, "tx-sub-auto", "paid by boss")
		require.NoError(t, err)
		require.Equal(t, service.SubsiteWithdrawalStatusPaid, item.Status)
		require.NotNil(t, item.ReviewedBy)
		require.Equal(t, int64(8), *item.ReviewedBy)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("mark_paid_gate_b_blocks_subsite_debt_and_negative_balance_then_reject_null_reviewer_offsets_debt", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := &subsiteRepository{db: db}

		// Step 1a: subsite debt_balance > 0 accrued after auto-approve -> MarkPaid blocked with 409 WITHDRAWAL_DEBT_EXISTS
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT COALESCE\(source_type, 'subsite'\), subsite_id, owner_user_id\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1`).
			WithArgs(int64(199)).
			WillReturnRows(sqlmock.NewRows([]string{"source_type", "subsite_id", "owner_user_id"}).AddRow("subsite", int64(10), int64(7)))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT pending_withdrawal::text, total_withdrawn::text, debt_balance::text\s+FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"pending_withdrawal", "total_withdrawn", "debt_balance"}).AddRow("25.00000000", "85.00000000", "8.00000000"))
		mock.ExpectQuery(`SELECT amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1 AND subsite_id = \$2\s+FOR UPDATE`).
			WithArgs(int64(199), int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"amount", "status", "reviewed_by"}).AddRow("25.00000000", "approved", nil))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("10.00000000"))
		mock.ExpectRollback()

		_, err = repo.MarkWithdrawalRequestPaidAtomic(ctx, 199, 8, "tx-blocked", "subsite debt")
		require.ErrorIs(t, err, service.ErrWithdrawalApproveDebtExists)

		// Step 1b: owner users.balance < 0 accrued after auto-approve -> MarkPaid blocked with 409 WITHDRAWAL_DEBT_EXISTS
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT COALESCE\(source_type, 'subsite'\), subsite_id, owner_user_id\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1`).
			WithArgs(int64(199)).
			WillReturnRows(sqlmock.NewRows([]string{"source_type", "subsite_id", "owner_user_id"}).AddRow("subsite", int64(10), int64(7)))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT pending_withdrawal::text, total_withdrawn::text, debt_balance::text\s+FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"pending_withdrawal", "total_withdrawn", "debt_balance"}).AddRow("25.00000000", "85.00000000", "0.00000000"))
		mock.ExpectQuery(`SELECT amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1 AND subsite_id = \$2\s+FOR UPDATE`).
			WithArgs(int64(199), int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"amount", "status", "reviewed_by"}).AddRow("25.00000000", "approved", nil))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("-5.00000000"))
		mock.ExpectRollback()

		_, err = repo.MarkWithdrawalRequestPaidAtomic(ctx, 199, 8, "tx-blocked-neg", "negative owner balance")
		require.ErrorIs(t, err, service.ErrWithdrawalApproveDebtExists)

		// Step 2: Reject auto-approved (reviewed_by IS NULL) request ->
		// unfreezes 25, offsets 8 subsite debt + 5 negative user balance, credits 12 to available_commission, records reviewed_by=8.
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT COALESCE\(source_type, 'subsite'\), subsite_id, owner_user_id\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1`).
			WithArgs(int64(199)).
			WillReturnRows(sqlmock.NewRows([]string{"source_type", "subsite_id", "owner_user_id"}).AddRow("subsite", int64(10), int64(7)))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT available_commission::text, pending_withdrawal::text, debt_balance::text\s+FROM subsite_wallets\s+WHERE subsite_id = \$1\s+FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"available_commission", "pending_withdrawal", "debt_balance"}).AddRow("3.00000000", "25.00000000", "8.00000000"))
		mock.ExpectQuery(`SELECT request_no, owner_user_id, amount::text, status, reviewed_by\s+FROM subsite_withdrawal_requests\s+WHERE id = \$1 AND subsite_id = \$2\s+FOR UPDATE`).
			WithArgs(int64(199), int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"request_no", "owner_user_id", "amount", "status", "reviewed_by"}).AddRow("SW202612230001", int64(7), "25.00000000", "approved", nil))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("-5.00000000"))
		mock.ExpectExec(`UPDATE users SET balance = balance \+ CAST\(\$1 AS numeric\), updated_at = \$2 WHERE id = \$3`).
			WithArgs("5.00000000", sqlmock.AnyArg(), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE subsite_withdrawal_requests\s+SET status = 'rejected',\s+reviewed_by = \$1`).
			WithArgs(int64(8), "debt accrued before payout", "reject to offset", int64(199)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE subsite_wallets\s+SET available_commission = \$1,\s+pending_withdrawal = \$2,\s+debt_balance = \$3`).
			WithArgs("15.00000000", "0.00000000", "0.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(10), service.SubsiteLedgerSourceWithdrawalRefund, "SW202612230001:reject", int64(7), "25.00000000", service.SubsiteLedgerStatusSettled, "commission withdrawal rejected: debt accrued before payout").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(`INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(10), service.SubsiteLedgerSourceTransferToBalance, "SW202612230001:reject:debt_offset", int64(7), "-5.00000000", service.SubsiteLedgerStatusSettled, "auto-offset negative owner balance on withdrawal reject").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`FROM subsite_withdrawal_requests w`).
			WithArgs(int64(199)).
			WillReturnRows(sqlmock.NewRows(withdrawalRowColumns).AddRow(
				int64(199), "SW202612230001", "subsite", int64(10), "Demo Site", int64(7),
				"owner@example.test", "owner", 0.0, 25.0, "usdt",
				"trc20", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Main",
				"", false, "", "",
				"auto approve subsite", "rejected", int64(8), "boss@example.test", now,
				nil, "", nil, "",
				"reject to offset", "debt accrued before payout", now, now,
			))
		mock.ExpectCommit()

		rejRes, err := repo.RejectWithdrawalRequestAtomicWithEffect(ctx, 199, 8, "debt accrued before payout", "reject to offset")
		require.NoError(t, err)
		require.Equal(t, service.SubsiteWithdrawalStatusRejected, rejRes.Withdrawal.Status)
		require.InDelta(t, 5.0, rejRes.BalanceOffset, 1e-9)
		require.NotNil(t, rejRes.Withdrawal.ReviewedBy)
		require.Equal(t, int64(8), *rejRes.Withdrawal.ReviewedBy)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
