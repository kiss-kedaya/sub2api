//go:build unit

package repository

import (
	"context"
	"database/sql"
	"regexp"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestSubsiteRepoClawback_PreviewAndOwnership(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
	require.True(t, ok)
	ctx := context.Background()

	t.Run("cross-tenant or admin user returns ErrSubsiteUserNotMember", func(t *testing.T) {
		mock.ExpectQuery(`SELECT email, COALESCE\(username, ''\), role, subsite_id, balance::text\s+FROM users`).
			WithArgs(int64(202)).
			WillReturnRows(sqlmock.NewRows([]string{"email", "username", "role", "subsite_id", "balance"}).
				AddRow("other@sub99.test", "other", "user", int64(99), "50.00000000"))

		got, err := repo.GetSubsiteUserClawbackPreview(ctx, 7, 10, 202)
		require.Nil(t, got)
		require.ErrorIs(t, err, service.ErrSubsiteUserNotMember)

		mock.ExpectQuery(`SELECT email, COALESCE\(username, ''\), role, subsite_id, balance::text\s+FROM users`).
			WithArgs(int64(203)).
			WillReturnRows(sqlmock.NewRows([]string{"email", "username", "role", "subsite_id", "balance"}).
				AddRow("admin@sub7.test", "adm", "admin", int64(7), "50.00000000"))

		got, err = repo.GetSubsiteUserClawbackPreview(ctx, 7, 10, 203)
		require.Nil(t, got)
		require.ErrorIs(t, err, service.ErrSubsiteUserNotMember)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("owned customer computes unsettled without frozen_balance and ownerNetFunded", func(t *testing.T) {
		mock.ExpectQuery(`SELECT email, COALESCE\(username, ''\), role, subsite_id, balance::text\s+FROM users`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"email", "username", "role", "subsite_id", "balance"}).
				AddRow("alice@sub7.test", "alice", "user", int64(7), "60.00000000"))
		mock.ExpectQuery(`SELECT balance::text\s+FROM subsite_bonus_wallets`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("25.50000000"))
		// Unsettled personal settlements SQL must NOT reference frozen_balance.
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1\s+AND s\.team_id IS NULL`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("15.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND user_id = \$2\s+AND source_type = 'sub_user_transfer'`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("20.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes\s+WHERE subsite_id = \$1\s+AND used_by = \$2\s+AND status = 'used'\s+AND type = 'balance'`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"redeem"}).AddRow("30.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks\s+WHERE subsite_id = \$1\s+AND user_id = \$2\s+AND channel = 'balance'`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("10.00000000"))
		mock.ExpectQuery(`SELECT debt_balance::text\s+FROM subsite_wallets`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("5.00000000"))

		got, err := repo.GetSubsiteUserClawbackPreview(ctx, 7, 10, 101)
		require.NoError(t, err)
		require.Equal(t, int64(101), got.UserID)
		require.InDelta(t, 25.5, got.BonusBalance, 1e-9)
		require.InDelta(t, 60.0, got.UserBalance, 1e-9)
		require.InDelta(t, 15.0, got.UnsettledBalance, 1e-9)
		require.InDelta(t, 45.0, got.AvailableBalance, 1e-9)
		// ownerNetFunded = 20 + 30 - 10 = 40; max = min(45, 40) = 40
		require.InDelta(t, 40.0, got.OwnerNetFunded, 1e-9)
		require.InDelta(t, 40.0, got.MaxBalanceClawback, 1e-9)
		require.InDelta(t, 5.0, got.OwnerDebtBalance, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepoClawback_BonusAtomic(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
	require.True(t, ok)
	ctx := context.Background()

	t.Run("exact bonus deduction updates balance without altering total_consumed", func(t *testing.T) {
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id, subsite_id, role\s+FROM users\s+WHERE id = \$1 AND deleted_at IS NULL\s+FOR UPDATE`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id", "role"}).AddRow(int64(101), int64(7), "user"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
			WithArgs(int64(7), "k-bonus-1").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM subsite_bonus_wallets`)).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("25.00000000"))
		mock.ExpectExec(`UPDATE subsite_bonus_wallets\s+SET balance = balance - \$3,\s+updated_at = NOW\(\)\s+WHERE subsite_id = \$1 AND user_id = \$2`).
			WithArgs(int64(7), int64(101), "10.00000000").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_bonus_ledger`)).
			WithArgs(int64(7), int64(101), service.SubsiteBonusActionAdjust, "-10.00000000", "25.00000000", "15.00000000", "clawback:k-bonus-1", "bonus clawback").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_offline_clawbacks`)).
			WithArgs(int64(7), int64(101), int64(10), int64(10), "k-bonus-1", false, "10.00000000", "10.00000000", "bonus clawback").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		res, err := repo.ClawbackUserBonusAtomic(ctx, service.SubsiteBonusClawbackAtomicInput{
			SubsiteID:      7,
			OwnerUserID:    10,
			ActorUserID:    10,
			TargetUserID:   101,
			Amount:         decimal.NewFromInt(10),
			ZeroOut:        false,
			Reason:         "bonus clawback",
			IdempotencyKey: "k-bonus-1",
		})
		require.NoError(t, err)
		require.False(t, res.IdempotentReplay)
		require.InDelta(t, 10.0, res.DeductedAmount, 1e-9)
		require.InDelta(t, 25.0, res.BeforeBalance, 1e-9)
		require.InDelta(t, 15.0, res.AfterBalance, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("idempotency conflict returns 409 CLAWBACK_IDEMPOTENCY_CONFLICT", func(t *testing.T) {
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id, subsite_id, role\s+FROM users\s+WHERE id = \$1 AND deleted_at IS NULL\s+FOR UPDATE`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id", "role"}).AddRow(int64(101), int64(7), "user"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
			WithArgs(int64(7), "k-bonus-1").
			WillReturnRows(sqlmock.NewRows([]string{"channel", "user_id", "zero_out", "requested_amount", "amount", "reason"}).
				AddRow("bonus", int64(101), false, "10.00000000", "10.00000000", "bonus clawback"))
		mock.ExpectRollback()

		_, err := repo.ClawbackUserBonusAtomic(ctx, service.SubsiteBonusClawbackAtomicInput{
			SubsiteID:      7,
			OwnerUserID:    10,
			ActorUserID:    10,
			TargetUserID:   101,
			Amount:         decimal.NewFromInt(15),
			ZeroOut:        false,
			Reason:         "bonus clawback",
			IdempotencyKey: "k-bonus-1",
		})
		require.Error(t, err)
		require.Equal(t, "CLAWBACK_IDEMPOTENCY_CONFLICT", infraerrors.Reason(err))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepoClawback_BalanceAtomic_LockOrderAndDebtFirst(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
	require.True(t, ok)
	ctx := context.Background()

	// Owner=10, Target=101 -> ascending IDs (10, 101); subsite_wallets locked BEFORE users ORDER BY id ASC FOR UPDATE.
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("5.00000000"))
	mock.ExpectQuery(`SELECT id, balance::text, subsite_id, role\s+FROM users\s+WHERE id IN \(\$1, \$2\) AND deleted_at IS NULL\s+ORDER BY id ASC\s+FOR UPDATE`).
		WithArgs(int64(10), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role"}).
			AddRow(int64(10), "100.00000000", nil, "user").
			AddRow(int64(101), "50.00000000", int64(7), "user"))
	mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
		WithArgs(int64(7), "k-bal-1").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1`).
		WithArgs(int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("10.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("30.00000000"))
	mock.ExpectQuery(`(?s)FROM redeem_codes`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"redeem"}).AddRow("5.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
	// Deduct 15 -> debt_offset = 5, owner_refunded = 10
	mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1, updated_at = NOW\(\)\s+WHERE id = \$2 AND subsite_id = \$3 AND deleted_at IS NULL`).
		WithArgs("15.00000000", int64(101), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE subsite_wallets\s+SET debt_balance = debt_balance - \$1, updated_at = NOW\(\)\s+WHERE subsite_id = \$2`).
		WithArgs("5.00000000", int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1, updated_at = NOW\(\)\s+WHERE id = \$2 AND deleted_at IS NULL`).
		WithArgs("10.00000000", int64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_offline_clawbacks`)).
		WithArgs(int64(7), int64(101), int64(10), int64(10), "k-bal-1", "15.00000000", "15.00000000", "5.00000000", "10.00000000", "offline clawback").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	res, err := repo.ClawbackUserBalanceAtomic(ctx, service.SubsiteBalanceClawbackAtomicInput{
		SubsiteID:      7,
		OwnerUserID:    10,
		ActorUserID:    10,
		TargetUserID:   101,
		Amount:         decimal.NewFromInt(15),
		Reason:         "offline clawback",
		IdempotencyKey: "k-bal-1",
	})
	require.NoError(t, err)
	require.False(t, res.IdempotentReplay)
	require.InDelta(t, 15.0, res.DeductedAmount, 1e-9)
	require.InDelta(t, 50.0, res.BeforeBalance, 1e-9)
	require.InDelta(t, 35.0, res.AfterBalance, 1e-9)
	// Target spendable after clawback = max(0, afterBal(35) - unsettled(10)) = 25.
	require.InDelta(t, 25.0, res.TargetSpendableBalance, 1e-9)
	require.InDelta(t, 5.0, res.DebtOffset, 1e-9)
	require.InDelta(t, 10.0, res.OwnerRefunded, 1e-9)
	// ownerNetFunded = 35 - 15 = 20; withdrawable = 40; min = 20
	require.InDelta(t, 20.0, res.OwnerNetFundedRemaining, 1e-9)
	require.InDelta(t, 20.0, res.MaxDeductibleRemaining, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepoClawback_BalanceAtomic_ReplayReturnsCurrentTargetSpendableBalance(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
	require.True(t, ok)
	ctx := context.Background()

	// Replay 48h later after target user topped up +$100 (users.balance = $135, unsettled = $10):
	// TargetSpendableBalance MUST reflect current spendable balance ($125), never stale post-clawback $25!
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
	mock.ExpectQuery(`SELECT id, balance::text, subsite_id, role\s+FROM users\s+WHERE id IN \(\$1, \$2\) AND deleted_at IS NULL\s+ORDER BY id ASC\s+FOR UPDATE`).
		WithArgs(int64(10), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role"}).
			AddRow(int64(10), "210.00000000", nil, "user").
			AddRow(int64(101), "135.00000000", int64(7), "user"))
	mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
		WithArgs(int64(7), "k-bal-1").
		WillReturnRows(sqlmock.NewRows([]string{
			"channel", "user_id", "zero_out", "requested_amount", "amount", "debt_offset", "owner_refunded", "reason",
		}).AddRow("balance", int64(101), false, "15.00000000", "15.00000000", "5.00000000", "10.00000000", "offline clawback"))
	mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1`).
		WithArgs(int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("10.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("30.00000000"))
	mock.ExpectQuery(`(?s)FROM redeem_codes`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"redeem"}).AddRow("5.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("15.00000000"))
	mock.ExpectRollback()

	res, err := repo.ClawbackUserBalanceAtomic(ctx, service.SubsiteBalanceClawbackAtomicInput{
		SubsiteID:      7,
		OwnerUserID:    10,
		ActorUserID:    10,
		TargetUserID:   101,
		Amount:         decimal.NewFromInt(15),
		Reason:         "offline clawback",
		IdempotencyKey: "k-bal-1",
	})
	require.NoError(t, err)
	require.True(t, res.IdempotentReplay)
	require.InDelta(t, 15.0, res.DeductedAmount, 1e-9)
	require.InDelta(t, 135.0, res.AfterBalance, 1e-9)
	require.InDelta(t, 125.0, res.TargetSpendableBalance, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}
