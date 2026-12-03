//go:build unit

package repository

import (
	"context"
	"database/sql"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestSubsiteBonusRepository_GetWalletAndBalance(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteBonusRepository(db)
	ctx := context.Background()

	mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_bonus_wallets`)).
		WithArgs(int64(7), int64(88)).
		WillReturnError(sql.ErrNoRows)

	w, err := repo.GetWallet(ctx, 7, 88)
	require.NoError(t, err)
	require.True(t, w.Balance.IsZero())
	require.True(t, w.TotalRedeemed.IsZero())
	require.True(t, w.TotalConsumed.IsZero())

	now := time.Now().UTC()
	mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_bonus_wallets`)).
		WithArgs(int64(7), int64(88)).
		WillReturnRows(sqlmock.NewRows([]string{"balance", "total_redeemed", "total_consumed", "created_at", "updated_at"}).
			AddRow("12.50000000", "20.00000000", "7.50000000", now, now))

	w2, err := repo.GetWallet(ctx, 7, 88)
	require.NoError(t, err)
	require.Equal(t, "12.50000000", w2.Balance.StringFixed(8))
	require.Equal(t, "20.00000000", w2.TotalRedeemed.StringFixed(8))
	require.Equal(t, "7.50000000", w2.TotalConsumed.StringFixed(8))

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text`)).
		WithArgs(int64(7), int64(88)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("12.50000000"))

	bal, err := repo.GetBalance(ctx, 7, 88)
	require.NoError(t, err)
	require.Equal(t, "12.50000000", bal.StringFixed(8))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteBonusRepository_CreditFromRedeemAtomic_AndIdempotency(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteBonusRepository(db)
	ctx := context.Background()

	// First redeem applies credit and updates wallet
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_bonus_wallets`)).
		WithArgs(int64(5), int64(101)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text`)).
		WithArgs(int64(5), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("2.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_bonus_ledger`)).
		WithArgs(int64(900)).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_bonus_ledger`)).
		WithArgs(int64(5), int64(101), service.SubsiteBonusActionRedeem, "10.00000000", "2.00000000", "12.00000000", int64(900), "bonus redeem").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(31)))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_bonus_wallets`)).
		WithArgs(int64(5), int64(101), "10.00000000").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	res, err := repo.CreditFromRedeemAtomic(ctx, service.SubsiteBonusCreditInput{
		SubsiteID:    5,
		UserID:       101,
		Amount:       decimal.NewFromInt(10),
		RedeemCodeID: 900,
		Remark:       "bonus redeem",
	})
	require.NoError(t, err)
	require.True(t, res.Applied)
	require.Equal(t, "10.00000000", res.Deducted.StringFixed(8))
	require.Equal(t, "2.00000000", res.BalanceBefore.StringFixed(8))
	require.Equal(t, "12.00000000", res.BalanceAfter.StringFixed(8))
	require.Equal(t, int64(31), res.LedgerID)

	// Duplicate redeem_code_id returns Applied=false without touching wallet
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_bonus_wallets`)).
		WithArgs(int64(5), int64(101)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text`)).
		WithArgs(int64(5), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("12.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_bonus_ledger`)).
		WithArgs(int64(900)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "balance_before", "balance_after"}).
			AddRow(int64(31), "10.00000000", "2.00000000", "12.00000000"))
	mock.ExpectCommit()

	dup, err := repo.CreditFromRedeemAtomic(ctx, service.SubsiteBonusCreditInput{
		SubsiteID:    5,
		UserID:       101,
		Amount:       decimal.NewFromInt(10),
		RedeemCodeID: 900,
	})
	require.NoError(t, err)
	require.False(t, dup.Applied)
	require.Equal(t, int64(31), dup.LedgerID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteBonusRepository_DebitForConsumptionAtomic(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteBonusRepository(db)
	ctx := context.Background()
	gid := int64(12)

	t.Run("insufficient without clamp rolls back with ErrSubsiteBonusInsufficient", func(t *testing.T) {
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_bonus_wallets`)).
			WithArgs(int64(5), int64(101)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text`)).
			WithArgs(int64(5), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("1.50000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_bonus_ledger`)).
			WithArgs(int64(5), int64(101), "req-1", service.SubsiteBonusActionConsume, service.SubsiteBonusActionClampConsume).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectRollback()

		_, err := repo.DebitForConsumptionAtomic(ctx, service.SubsiteBonusDebitInput{
			SubsiteID: 5,
			UserID:    101,
			Amount:    decimal.NewFromInt(3),
			RequestID: "req-1",
			GroupID:   &gid,
		})
		require.ErrorIs(t, err, service.ErrSubsiteBonusInsufficient)
	})

	t.Run("allow partial clamp debits remaining wallet balance to zero", func(t *testing.T) {
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_bonus_wallets`)).
			WithArgs(int64(5), int64(101)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text`)).
			WithArgs(int64(5), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("1.50000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_bonus_ledger`)).
			WithArgs(int64(5), int64(101), "req-2", service.SubsiteBonusActionConsume, service.SubsiteBonusActionClampConsume).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_bonus_ledger`)).
			WithArgs(int64(5), int64(101), service.SubsiteBonusActionClampConsume, "-1.50000000", "1.50000000", "0.00000000", "req-2", (*int64)(nil), &gid, "usage settle").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(44)))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_bonus_wallets`)).
			WithArgs(int64(5), int64(101), "1.50000000").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		res, err := repo.DebitForConsumptionAtomic(ctx, service.SubsiteBonusDebitInput{
			SubsiteID:         5,
			UserID:            101,
			Amount:            decimal.NewFromInt(3),
			RequestID:         "req-2",
			GroupID:           &gid,
			Remark:            "usage settle",
			AllowPartialClamp: true,
		})
		require.NoError(t, err)
		require.True(t, res.Applied)
		require.Equal(t, "1.50000000", res.Deducted.StringFixed(8))
		require.Equal(t, "0.00000000", res.BalanceAfter.StringFixed(8))
	})

	t.Run("list ledger pagination", func(t *testing.T) {
		now := time.Now().UTC()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT COUNT(*) FROM subsite_bonus_ledger WHERE subsite_id = $1 AND user_id = $2`)).
			WithArgs(int64(5), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_bonus_ledger`)).
			WithArgs(int64(5), int64(101), 20, 0).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "subsite_id", "user_id", "action", "amount", "balance_before", "balance_after",
				"redeem_code_id", "request_id", "usage_log_id", "group_id", "remark", "created_at",
			}).AddRow(int64(44), int64(5), int64(101), service.SubsiteBonusActionClampConsume, "-1.50000000", "1.50000000", "0.00000000", nil, "req-2", nil, int64(12), "usage settle", now))

		entries, pageRes, err := repo.ListLedger(ctx, service.SubsiteBonusLedgerFilter{
			SubsiteID: 5,
			UserID:    101,
			Params:    pagination.PaginationParams{Page: 1, PageSize: 20},
		})
		require.NoError(t, err)
		require.Len(t, entries, 1)
		require.Equal(t, int64(1), pageRes.Total)
		require.Equal(t, "-1.50000000", entries[0].Amount.StringFixed(8))
		require.NotNil(t, entries[0].GroupID)
		require.Equal(t, int64(12), *entries[0].GroupID)
	})

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteBonusRepository_DebitClampConsumeIdempotentReplay(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteBonusRepository(db)
	ctx := context.Background()
	gid := int64(12)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_bonus_wallets`)).
		WithArgs(int64(5), int64(101)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text`)).
		WithArgs(int64(5), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("0.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_bonus_ledger`)).
		WithArgs(int64(5), int64(101), "req-clamp-replay", service.SubsiteBonusActionConsume, service.SubsiteBonusActionClampConsume).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "amount", "balance_before", "balance_after",
		}).AddRow(int64(77), "-1.50000000", "1.50000000", "0.00000000"))
	mock.ExpectCommit()

	res, err := repo.DebitForConsumptionAtomic(ctx, service.SubsiteBonusDebitInput{
		SubsiteID:         5,
		UserID:            101,
		Amount:            decimal.NewFromInt(3),
		RequestID:         "req-clamp-replay",
		GroupID:           &gid,
		AllowPartialClamp: true,
	})
	require.NoError(t, err)
	require.False(t, res.Applied)
	require.Equal(t, int64(77), res.LedgerID)
	require.Equal(t, "1.50000000", res.Deducted.StringFixed(8))
	require.Equal(t, "0.00000000", res.BalanceAfter.StringFixed(8))
	require.NoError(t, mock.ExpectationsWereMet())
}
