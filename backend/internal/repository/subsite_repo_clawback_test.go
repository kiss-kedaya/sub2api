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
		mock.ExpectQuery(`SELECT email, COALESCE\(username, ''\), role, status, balance_disabled, subsite_id, balance::text, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users`).
			WithArgs(int64(202)).
			WillReturnRows(sqlmock.NewRows([]string{"email", "username", "role", "status", "balance_disabled", "subsite_id", "balance", "pre_mig"}).
				AddRow("other@sub99.test", "other", "user", "active", false, int64(99), "50.00000000", "0.00000000"))

		got, err := repo.GetSubsiteUserClawbackPreview(ctx, 7, 10, 202)
		require.Nil(t, got)
		require.ErrorIs(t, err, service.ErrSubsiteUserNotMember)

		mock.ExpectQuery(`SELECT email, COALESCE\(username, ''\), role, status, balance_disabled, subsite_id, balance::text, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users`).
			WithArgs(int64(203)).
			WillReturnRows(sqlmock.NewRows([]string{"email", "username", "role", "status", "balance_disabled", "subsite_id", "balance", "pre_mig"}).
				AddRow("admin@sub7.test", "adm", "admin", "active", false, int64(7), "50.00000000", "0.00000000"))

		got, err = repo.GetSubsiteUserClawbackPreview(ctx, 7, 10, 203)
		require.Nil(t, got)
		require.ErrorIs(t, err, service.ErrSubsiteUserNotMember)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("owned customer computes two-tier preview without subtracting frozen_balance", func(t *testing.T) {
		mock.ExpectQuery(`SELECT email, COALESCE\(username, ''\), role, status, balance_disabled, subsite_id, balance::text, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"email", "username", "role", "status", "balance_disabled", "subsite_id", "balance", "pre_mig"}).
				AddRow("alice@sub7.test", "alice", "user", "active", true, int64(7), "60.00000000", "0.00000000"))
		mock.ExpectQuery(`SELECT balance::text\s+FROM subsite_bonus_wallets`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("25.50000000"))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1\s+AND s\.team_id IS NULL`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("15.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND user_id = \$2\s+AND source_type = 'sub_user_transfer'`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("20.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes rc.*WHERE rc\.subsite_id = \$1\s+AND rc\.used_by = \$2\s+AND rc\.status = 'used'\s+AND rc\.type = 'balance'`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"uninvoiced", "invoiced"}).AddRow("30.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks c\s+WHERE c\.subsite_id = \$1\s+AND c\.user_id = \$2\s+AND c\.channel = 'balance'`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("10.00000000"))
		mock.ExpectQuery(`SELECT debt_balance::text\s+FROM subsite_wallets`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("5.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"allow_online_balance_clawback"}).AddRow(false))

		got, err := repo.GetSubsiteUserClawbackPreview(ctx, 7, 10, 101)
		require.NoError(t, err)
		require.Equal(t, int64(101), got.UserID)
		require.Equal(t, "active", got.Status)
		require.True(t, got.BalanceDisabled)
		require.InDelta(t, 25.5, got.BonusBalance, 1e-9)
		require.InDelta(t, 60.0, got.UserBalance, 1e-9)
		require.InDelta(t, 15.0, got.UnsettledBalance, 1e-9)
		require.InDelta(t, 45.0, got.AvailableBalance, 1e-9)
		// ownerNetFunded = 20 + 30 - 10 = 40; maxRefundable = min(45, 40) = 40; forfeitable = 45 - 40 = 5; maxBalanceClawback = 45.
		require.InDelta(t, 40.0, got.OwnerNetFunded, 1e-9)
		require.InDelta(t, 40.0, got.MaxRefundableClawback, 1e-9)
		require.InDelta(t, 5.0, got.ForfeitableBalance, 1e-9)
		require.InDelta(t, 45.0, got.MaxBalanceClawback, 1e-9)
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

	t.Run("deducts inflight Redis bonus holds from reclaimable cap on exact and zero-out clawbacks", func(t *testing.T) {
		// Balance=25, inflight held=10 => reclaimable=15.
		// 1) Requesting 16 (>15) fails with INSUFFICIENT_BONUS_BALANCE.
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id, subsite_id, role\s+FROM users\s+WHERE id = \$1 AND deleted_at IS NULL\s+FOR UPDATE`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id", "role"}).AddRow(int64(101), int64(7), "user"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
			WithArgs(int64(7), "k-bonus-held-over").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM subsite_bonus_wallets`)).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("25.00000000"))
		mock.ExpectRollback()

		var sawDeadline bool
		_, err := repo.ClawbackUserBonusAtomic(ctx, service.SubsiteBonusClawbackAtomicInput{
			SubsiteID:      7,
			OwnerUserID:    10,
			ActorUserID:    10,
			TargetUserID:   101,
			Amount:         decimal.NewFromInt(16),
			ZeroOut:        false,
			Reason:         "over held cap",
			IdempotencyKey: "k-bonus-held-over",
			BonusHeldLookup: func(lookupCtx context.Context) (decimal.Decimal, error) {
				_, sawDeadline = lookupCtx.Deadline()
				return decimal.NewFromInt(10), nil
			},
		})
		require.True(t, sawDeadline, "BonusHeldLookup must receive bounded timeout context")
		require.Equal(t, "INSUFFICIENT_BONUS_BALANCE", infraerrors.Reason(err))
		require.NoError(t, mock.ExpectationsWereMet())

		// 2) ZeroOut=true with balance=25, held=10 only deducts 15 (leaves 10 reserved for inflight hold).
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id, subsite_id, role\s+FROM users\s+WHERE id = \$1 AND deleted_at IS NULL\s+FOR UPDATE`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id", "role"}).AddRow(int64(101), int64(7), "user"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
			WithArgs(int64(7), "k-bonus-held-zero").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM subsite_bonus_wallets`)).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("25.00000000"))
		mock.ExpectExec(`UPDATE subsite_bonus_wallets\s+SET balance = balance - \$3,\s+updated_at = NOW\(\)\s+WHERE subsite_id = \$1 AND user_id = \$2`).
			WithArgs(int64(7), int64(101), "15.00000000").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_bonus_ledger`)).
			WithArgs(int64(7), int64(101), service.SubsiteBonusActionAdjust, "-15.00000000", "25.00000000", "10.00000000", "clawback:k-bonus-held-zero", "zero out available").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_offline_clawbacks`)).
			WithArgs(int64(7), int64(101), int64(10), int64(10), "k-bonus-held-zero", true, "0.00000000", "15.00000000", "zero out available").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		res, err := repo.ClawbackUserBonusAtomic(ctx, service.SubsiteBonusClawbackAtomicInput{
			SubsiteID:      7,
			OwnerUserID:    10,
			ActorUserID:    10,
			TargetUserID:   101,
			ZeroOut:        true,
			Reason:         "zero out available",
			IdempotencyKey: "k-bonus-held-zero",
			BonusHeldLookup: func(context.Context) (decimal.Decimal, error) {
				return decimal.NewFromInt(10), nil
			},
		})
		require.NoError(t, err)
		require.InDelta(t, 15.0, res.DeductedAmount, 1e-9)
		require.InDelta(t, 25.0, res.BeforeBalance, 1e-9)
		require.InDelta(t, 10.0, res.AfterBalance, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())

		// 3) Lookup failure fails closed and rolls back transaction.
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id, subsite_id, role\s+FROM users\s+WHERE id = \$1 AND deleted_at IS NULL\s+FOR UPDATE`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id", "role"}).AddRow(int64(101), int64(7), "user"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
			WithArgs(int64(7), "k-bonus-held-err").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM subsite_bonus_wallets`)).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("25.00000000"))
		mock.ExpectRollback()

		_, err = repo.ClawbackUserBonusAtomic(ctx, service.SubsiteBonusClawbackAtomicInput{
			SubsiteID:      7,
			OwnerUserID:    10,
			ActorUserID:    10,
			TargetUserID:   101,
			Amount:         decimal.NewFromInt(5),
			Reason:         "redis down",
			IdempotencyKey: "k-bonus-held-err",
			BonusHeldLookup: func(context.Context) (decimal.Decimal, error) {
				return decimal.Zero, service.ErrServiceUnavailable
			},
		})
		require.ErrorIs(t, err, service.ErrServiceUnavailable)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepoClawback_BalanceAtomic_TwoTierSovereignty(t *testing.T) {
	t.Run("within ownerNetFunded offsets debt first then refunds owner with zero forfeited", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
		ctx := context.Background()

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"allow_online_balance_clawback"}).AddRow(false))
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(7), "active"))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("5.00000000"))
		mock.ExpectQuery(`SELECT id, balance::text, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users\s+WHERE id IN \(\$1, \$2\) AND deleted_at IS NULL\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig"}).
				AddRow(int64(10), "100.00000000", nil, "user", "0.00000000").
				AddRow(int64(101), "50.00000000", int64(7), "user", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
			WithArgs(int64(7), "k-bal-1").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("10.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("30.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"uninvoiced", "invoiced"}).AddRow("5.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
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
			WithArgs(int64(7), int64(101), int64(10), int64(10), "k-bal-1", false, "15.00000000", "15.00000000", "5.00000000", "10.00000000", "0.00000000", "offline clawback").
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
		require.InDelta(t, 25.0, res.TargetSpendableBalance, 1e-9)
		require.InDelta(t, 5.0, res.DebtOffset, 1e-9)
		require.InDelta(t, 10.0, res.OwnerRefunded, 1e-9)
		require.InDelta(t, 0.0, res.ForfeitedAmount, 1e-9)
		require.InDelta(t, 20.0, res.OwnerNetFundedRemaining, 1e-9)
		require.InDelta(t, 20.0, res.MaxRefundableRemaining, 1e-9)
		require.InDelta(t, 25.0, res.MaxDeductibleRemaining, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("amount exceeding ownerNetFunded splits cleanly and NEVER returns online recharge to owner", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
		ctx := context.Background()

		// User has balance=100, unsettled=0, ownerNetFunded=20, owner debt=5.
		// Clawback 60 -> refundable=20 (debt_offset=5, owner_refunded=15), forfeited=40 (NEVER sent to owner or debt).
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"allow_online_balance_clawback"}).AddRow(false))
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(7), "active"))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("5.00000000"))
		mock.ExpectQuery(`SELECT id, balance::text, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users\s+WHERE id IN \(\$1, \$2\) AND deleted_at IS NULL\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig"}).
				AddRow(int64(10), "100.00000000", nil, "user", "0.00000000").
				AddRow(int64(101), "100.00000000", int64(7), "user", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
			WithArgs(int64(7), "k-split-1").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"uninvoiced", "invoiced"}).AddRow("20.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1, updated_at = NOW\(\)\s+WHERE id = \$2 AND subsite_id = \$3 AND deleted_at IS NULL`).
			WithArgs("60.00000000", int64(101), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE subsite_wallets\s+SET debt_balance = debt_balance - \$1, updated_at = NOW\(\)\s+WHERE subsite_id = \$2`).
			WithArgs("5.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1, updated_at = NOW\(\)\s+WHERE id = \$2 AND deleted_at IS NULL`).
			WithArgs("15.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_offline_clawbacks`)).
			WithArgs(int64(7), int64(101), int64(10), int64(10), "k-split-1", false, "60.00000000", "60.00000000", "5.00000000", "15.00000000", "40.00000000", "abuse clawback").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		res, err := repo.ClawbackUserBalanceAtomic(ctx, service.SubsiteBalanceClawbackAtomicInput{
			SubsiteID:      7,
			OwnerUserID:    10,
			ActorUserID:    10,
			TargetUserID:   101,
			Amount:         decimal.NewFromInt(60),
			Reason:         "abuse clawback",
			IdempotencyKey: "k-split-1",
		})
		require.NoError(t, err)
		require.InDelta(t, 60.0, res.DeductedAmount, 1e-9)
		require.InDelta(t, 5.0, res.DebtOffset, 1e-9)
		require.InDelta(t, 15.0, res.OwnerRefunded, 1e-9)
		require.InDelta(t, 40.0, res.ForfeitedAmount, 1e-9)
		require.InDelta(t, 0.0, res.OwnerNetFundedRemaining, 1e-9)
		require.InDelta(t, 0.0, res.MaxRefundableRemaining, 1e-9)
		require.InDelta(t, 40.0, res.MaxDeductibleRemaining, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("pure online self-recharge with zeroOut deducts balance with zero owner refund and zero debt offset", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
		ctx := context.Background()

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"allow_online_balance_clawback"}).AddRow(false))
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(7), "active"))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("50.00000000"))
		mock.ExpectQuery(`SELECT id, balance::text, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users\s+WHERE id IN \(\$1, \$2\) AND deleted_at IS NULL\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig"}).
				AddRow(int64(10), "10.00000000", nil, "user", "0.00000000").
				AddRow(int64(101), "66.50000000", int64(7), "user", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
			WithArgs(int64(7), "k-forfeit-only").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("6.50000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"uninvoiced", "invoiced"}).AddRow("0.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
		// Only target user UPDATE runs — NO subsite_wallets debt_balance update and NO owner credit!
		mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1, updated_at = NOW\(\)\s+WHERE id = \$2 AND subsite_id = \$3 AND deleted_at IS NULL`).
			WithArgs("60.00000000", int64(101), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_offline_clawbacks`)).
			WithArgs(int64(7), int64(101), int64(10), int64(10), "k-forfeit-only", true, "0.00000000", "60.00000000", "0.00000000", "0.00000000", "60.00000000", "zero out online balance").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		res, err := repo.ClawbackUserBalanceAtomic(ctx, service.SubsiteBalanceClawbackAtomicInput{
			SubsiteID:      7,
			OwnerUserID:    10,
			ActorUserID:    10,
			TargetUserID:   101,
			ZeroOut:        true,
			Reason:         "zero out online balance",
			IdempotencyKey: "k-forfeit-only",
		})
		require.NoError(t, err)
		require.True(t, res.ZeroOut)
		require.InDelta(t, 60.0, res.DeductedAmount, 1e-9)
		require.InDelta(t, 0.0, res.DebtOffset, 1e-9)
		require.InDelta(t, 0.0, res.OwnerRefunded, 1e-9)
		require.InDelta(t, 60.0, res.ForfeitedAmount, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepoClawback_BalanceAtomic_ReplayReturnsCurrentTargetSpendableBalance(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
	require.True(t, ok)
	ctx := context.Background()

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"allow_online_balance_clawback"}).AddRow(false))
	mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
		WithArgs(int64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(7), "active"))
	mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
		WithArgs(int64(10)).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'\s+ORDER BY id ASC\s+FOR UPDATE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
	mock.ExpectQuery(`SELECT id, balance::text, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users\s+WHERE id IN \(\$1, \$2\) AND deleted_at IS NULL\s+ORDER BY id ASC\s+FOR UPDATE`).
		WithArgs(int64(10), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig"}).
			AddRow(int64(10), "210.00000000", nil, "user", "0.00000000").
			AddRow(int64(101), "135.00000000", int64(7), "user", "0.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
		WithArgs(int64(7), "k-bal-1").
		WillReturnRows(sqlmock.NewRows([]string{
			"channel", "user_id", "zero_out", "requested_amount", "amount", "debt_offset", "owner_refunded", "forfeited_amount", "reason",
		}).AddRow("balance", int64(101), false, "15.00000000", "15.00000000", "5.00000000", "10.00000000", "0.00000000", "offline clawback"))
	mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1`).
		WithArgs(int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("10.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("30.00000000"))
	mock.ExpectQuery(`(?s)FROM redeem_codes`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"uninvoiced", "invoiced"}).AddRow("5.00000000", "0.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
		WithArgs(int64(7), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("15.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_online_order_clawbacks oc\s+JOIN subsite_offline_clawbacks c ON c\.id = oc\.clawback_id`).
		WithArgs(int64(7), "k-bal-1").
		WillReturnRows(sqlmock.NewRows([]string{"online_sum", "rebate_sum"}).AddRow("0.00000000", "0.00000000"))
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

func TestSubsiteRepoClawback_DisableAndReclaimAtomic(t *testing.T) {
	t.Run("all_available disables user and atomically reclaims two-tier balance plus bonus in single tx", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
		ctx := context.Background()

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"allow_online_balance_clawback"}).AddRow(false))
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(7), "active"))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("2.00000000"))
		mock.ExpectQuery(`SELECT id, balance::text, status, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users\s+WHERE id IN \(\$1, \$2\) AND deleted_at IS NULL\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "status", "subsite_id", "role", "pre_mig"}).
				AddRow(int64(10), "50.00000000", "active", nil, "user", "0.00000000").
				AddRow(int64(101), "30.00000000", "active", int64(7), "user", "0.00000000"))
		// Dedicated disable-reclaim idempotency lookup
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_disable_reclaims`)).
			WithArgs(int64(7), "k-dis-1").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		// Step 1: disable user
		mock.ExpectExec(`UPDATE users\s+SET status = \$1, updated_at = NOW\(\)\s+WHERE id = \$2 AND subsite_id = \$3`).
			WithArgs(service.StatusDisabled, int64(101), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Step 2: balance reclaim (unsettled=0, ownerNetFunded=10 -> debt=2, refund=8, forfeited=20)
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"uninvoiced", "invoiced"}).AddRow("10.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1, updated_at = NOW\(\)`).
			WithArgs("30.00000000", int64(101), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE subsite_wallets\s+SET debt_balance = debt_balance - \$1, updated_at = NOW\(\)`).
			WithArgs("2.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1, updated_at = NOW\(\)`).
			WithArgs("8.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_offline_clawbacks`)).
			WithArgs(int64(7), int64(101), int64(10), int64(10), "dr:b:k-dis-1", true, "0.00000000", "30.00000000", "2.00000000", "8.00000000", "20.00000000", "refund and ban").
			WillReturnResult(sqlmock.NewResult(1, 1))
		// Step 3: bonus reclaim excludes active bonus hold ($5 of $12 -> deducts $7, leaves $5)
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM subsite_bonus_wallets`)).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("12.00000000"))
		mock.ExpectExec(`UPDATE subsite_bonus_wallets\s+SET balance = balance - \$3`).
			WithArgs(int64(7), int64(101), "7.00000000").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_bonus_ledger`)).
			WithArgs(int64(7), int64(101), service.SubsiteBonusActionAdjust, "-7.00000000", "12.00000000", "5.00000000", "clawback:dr:g:k-dis-1", "refund and ban").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_offline_clawbacks`)).
			WithArgs(int64(7), int64(101), int64(10), int64(10), "dr:g:k-dis-1", false, "7.00000000", "7.00000000", "refund and ban").
			WillReturnResult(sqlmock.NewResult(1, 1))
		// Step 4: durable combined completion record
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_disable_reclaims`)).
			WithArgs(int64(7), int64(101), int64(10), int64(10), "k-dis-1", service.SubsiteDisableReclaimModeAllAvailable, "refund and ban", "30.00000000", "30.00000000", "0.00000000", "7.00000000", "12.00000000", "5.00000000", "2.00000000", "8.00000000", "20.00000000").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		res, err := repo.DisableSubsiteUserAndReclaimAtomic(ctx, service.SubsiteDisableAndReclaimAtomicInput{
			SubsiteID:       7,
			OwnerUserID:     10,
			ActorUserID:     10,
			TargetUserID:    101,
			ReclaimMode:     service.SubsiteDisableReclaimModeAllAvailable,
			Reason:          "refund and ban",
			IdempotencyKey:  "k-dis-1",
			BonusHeldAmount: decimal.NewFromInt(5),
		})
		require.NoError(t, err)
		require.Equal(t, service.StatusDisabled, res.Status)
		require.InDelta(t, 30.0, res.BalanceDeducted, 1e-9)
		require.InDelta(t, 7.0, res.BonusDeducted, 1e-9)
		require.InDelta(t, 5.0, res.AfterBonusBalance, 1e-9)
		require.InDelta(t, 2.0, res.DebtOffset, 1e-9)
		require.InDelta(t, 8.0, res.OwnerRefunded, 1e-9)
		require.InDelta(t, 20.0, res.ForfeitedAmount, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("replay on a re-enabled account returns stored result without re-disabling user", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
		ctx := context.Background()

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"allow_online_balance_clawback"}).AddRow(false))
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(7), "active"))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
		// Account has since been re-enabled to active by owner!
		mock.ExpectQuery(`SELECT id, balance::text, status, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users\s+WHERE id IN \(\$1, \$2\) AND deleted_at IS NULL\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "status", "subsite_id", "role", "pre_mig"}).
				AddRow(int64(10), "58.00000000", "active", nil, "user", "0.00000000").
				AddRow(int64(101), "0.00000000", "active", int64(7), "user", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_disable_reclaims`)).
			WithArgs(int64(7), "k-dis-1").
			WillReturnRows(sqlmock.NewRows([]string{
				"user_id", "reclaim_mode", "reason",
				"balance_deducted", "before_balance", "after_balance",
				"bonus_deducted", "before_bonus_balance", "after_bonus_balance",
				"debt_offset", "owner_refunded", "forfeited_amount",
			}).AddRow(int64(101), service.SubsiteDisableReclaimModeAllAvailable, "refund and ban", "30.00000000", "30.00000000", "0.00000000", "12.00000000", "12.00000000", "0.00000000", "2.00000000", "8.00000000", "20.00000000"))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_online_order_clawbacks oc\s+JOIN subsite_offline_clawbacks c ON c\.id = oc\.clawback_id`).
			WithArgs(int64(7), "dr:b:k-dis-1").
			WillReturnRows(sqlmock.NewRows([]string{"online_sum", "rebate_sum"}).AddRow("0.00000000", "0.00000000"))
		// No UPDATE users SET status = 'disabled' on replay!
		mock.ExpectRollback()

		res, err := repo.DisableSubsiteUserAndReclaimAtomic(ctx, service.SubsiteDisableAndReclaimAtomicInput{
			SubsiteID:      7,
			OwnerUserID:    10,
			ActorUserID:    10,
			TargetUserID:   101,
			ReclaimMode:    service.SubsiteDisableReclaimModeAllAvailable,
			Reason:         "refund and ban",
			IdempotencyKey: "k-dis-1",
		})
		require.NoError(t, err)
		require.True(t, res.IdempotentReplay)
		require.Equal(t, service.StatusActive, res.Status)
		require.InDelta(t, 30.0, res.BalanceDeducted, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("zero-deduction reclaim still writes durable subsite_disable_reclaims row", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
		ctx := context.Background()

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"allow_online_balance_clawback"}).AddRow(false))
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(7), "active"))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
		mock.ExpectQuery(`SELECT id, balance::text, status, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users\s+WHERE id IN \(\$1, \$2\) AND deleted_at IS NULL\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "status", "subsite_id", "role", "pre_mig"}).
				AddRow(int64(10), "50.00000000", "active", nil, "user", "0.00000000").
				AddRow(int64(101), "10.00000000", "active", int64(7), "user", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_disable_reclaims`)).
			WithArgs(int64(7), "k-zero-1").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		mock.ExpectExec(`UPDATE users\s+SET status = \$1, updated_at = NOW\(\)\s+WHERE id = \$2 AND subsite_id = \$3`).
			WithArgs(service.StatusDisabled, int64(101), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Entire $10 is held -> withdrawable = 0; bonus wallet empty -> 0
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("10.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("10.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"uninvoiced", "invoiced"}).AddRow("0.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM subsite_bonus_wallets`)).
			WithArgs(int64(7), int64(101)).
			WillReturnError(sql.ErrNoRows)
		// Durable zero-deduction record MUST still be inserted
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_disable_reclaims`)).
			WithArgs(int64(7), int64(101), int64(10), int64(10), "k-zero-1", service.SubsiteDisableReclaimModeAllAvailable, "all held", "0.00000000", "10.00000000", "10.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		res, err := repo.DisableSubsiteUserAndReclaimAtomic(ctx, service.SubsiteDisableAndReclaimAtomicInput{
			SubsiteID:      7,
			OwnerUserID:    10,
			ActorUserID:    10,
			TargetUserID:   101,
			ReclaimMode:    service.SubsiteDisableReclaimModeAllAvailable,
			Reason:         "all held",
			IdempotencyKey: "k-zero-1",
		})
		require.NoError(t, err)
		require.InDelta(t, 0.0, res.BalanceDeducted, 1e-9)
		require.InDelta(t, 0.0, res.BonusDeducted, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("UpdateSubsiteUserBalanceDisabled scopes to subsite and rejects non-members", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
		ctx := context.Background()

		mock.ExpectExec(`UPDATE users SET balance_disabled = \$1, updated_at = NOW\(\)\s+WHERE id = \$2 AND subsite_id = \$3 AND deleted_at IS NULL AND role <> 'admin'`).
			WithArgs(true, int64(101), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, repo.UpdateSubsiteUserBalanceDisabled(ctx, 7, 101, true))

		mock.ExpectExec(`UPDATE users SET balance_disabled = \$1, updated_at = NOW\(\)\s+WHERE id = \$2 AND subsite_id = \$3 AND deleted_at IS NULL AND role <> 'admin'`).
			WithArgs(true, int64(999), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		require.ErrorIs(t, repo.UpdateSubsiteUserBalanceDisabled(ctx, 7, 999, true), service.ErrSubsiteUserNotMember)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
