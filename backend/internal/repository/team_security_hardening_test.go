//go:build unit

package repository

import (
	"context"
	"database/sql"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/lib/pq"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func teamRowColumns() []string {
	return []string{
		"id", "name", "description", "owner_user_id", "subsite_id", "status",
		"balance", "frozen_balance", "max_members", "max_api_keys", "allow_member_key_creation",
		"daily_limit_usd", "daily_usage_usd", "daily_window_start",
		"monthly_limit_usd", "monthly_usage_usd", "monthly_window_start",
		"created_at", "updated_at", "deleted_at",
	}
}

func TestTeamRepo_DissolveTeamAtomic_NegativeBalanceUnsettledBillingAndOwnerErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("negative_balance_rejected", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := NewTeamRepository(db)
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock($1::bigint)`)).
			WithArgs(teamBalanceWithdrawLockKey(8)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT owner_user_id, balance::text, frozen_balance::text`)).
			WithArgs(int64(8)).
			WillReturnRows(sqlmock.NewRows([]string{"owner_user_id", "balance", "frozen_balance"}).AddRow(int64(11), "-12.50000000", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM billing_balance_settlements`)).
			WithArgs(int64(8)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM media_billing_jobs`)).
			WithArgs(int64(8)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM gemini_cached_contents`)).
			WithArgs(int64(8)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM batch_image_jobs`)).
			WithArgs(int64(8)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectRollback()

		_, err = repo.DissolveTeamAtomic(ctx, 8, 11, "dissolve:8:neg", nil)
		require.ErrorIs(t, err, service.ErrTeamNegativeBalance)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("unsettled_gemini_cached_contents_blocks_dissolve", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := NewTeamRepository(db)
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock($1::bigint)`)).
			WithArgs(teamBalanceWithdrawLockKey(8)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT owner_user_id, balance::text, frozen_balance::text`)).
			WithArgs(int64(8)).
			WillReturnRows(sqlmock.NewRows([]string{"owner_user_id", "balance", "frozen_balance"}).AddRow(int64(11), "0.00000000", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM billing_balance_settlements`)).
			WithArgs(int64(8)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM media_billing_jobs`)).
			WithArgs(int64(8)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(`(?s)SELECT 1.*FROM gemini_cached_contents c.*INNER JOIN api_keys k ON k\.id = c\.api_key_id.*c\.charge_intent IS NOT NULL OR NOT c\.billing_ready`).
			WithArgs(int64(8)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}).AddRow(1))
		mock.ExpectRollback()

		_, err = repo.DissolveTeamAtomic(ctx, 8, 11, "dissolve:8:cache", nil)
		require.ErrorIs(t, err, service.ErrTeamFrozenBalanceNonZero)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("unsettled_batch_image_jobs_blocks_dissolve", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := NewTeamRepository(db)
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock($1::bigint)`)).
			WithArgs(teamBalanceWithdrawLockKey(8)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT owner_user_id, balance::text, frozen_balance::text`)).
			WithArgs(int64(8)).
			WillReturnRows(sqlmock.NewRows([]string{"owner_user_id", "balance", "frozen_balance"}).AddRow(int64(11), "0.00000000", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM billing_balance_settlements`)).
			WithArgs(int64(8)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM media_billing_jobs`)).
			WithArgs(int64(8)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM gemini_cached_contents`)).
			WithArgs(int64(8)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(`(?s)SELECT 1.*FROM batch_image_jobs.*WHERE team_id = \$1.*status IN \('created', 'uploading', 'submitted', 'running', 'indexing', 'settling'\)`).
			WithArgs(int64(8)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}).AddRow(1))
		mock.ExpectRollback()

		_, err = repo.DissolveTeamAtomic(ctx, 8, 11, "dissolve:8:batch", nil)
		require.ErrorIs(t, err, service.ErrTeamFrozenBalanceNonZero)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("zero_balance_missing_owner_returns_not_found", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := NewTeamRepository(db)
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock($1::bigint)`)).
			WithArgs(teamBalanceWithdrawLockKey(8)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT owner_user_id, balance::text, frozen_balance::text`)).
			WithArgs(int64(8)).
			WillReturnRows(sqlmock.NewRows([]string{"owner_user_id", "balance", "frozen_balance"}).AddRow(int64(11), "0.00000000", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM billing_balance_settlements`)).
			WithArgs(int64(8)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM media_billing_jobs`)).
			WithArgs(int64(8)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM gemini_cached_contents`)).
			WithArgs(int64(8)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM batch_image_jobs`)).
			WithArgs(int64(8)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 AND deleted_at IS NULL`)).
			WithArgs(int64(11)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectRollback()

		_, err = repo.DissolveTeamAtomic(ctx, 8, 11, "dissolve:8:zero", nil)
		require.ErrorIs(t, err, service.ErrUserNotFound)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestTeamRepo_AdminDissolveAndAdjust_LocksNegativeBalanceAndUniqueConflict(t *testing.T) {
	ctx := context.Background()

	t.Run("admin_dissolve_acquires_lock_and_rejects_negative_balance", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := &teamRepository{db: db}
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock($1::bigint)`)).
			WithArgs(teamBalanceWithdrawLockKey(19)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT owner_user_id, balance::text, frozen_balance::text`)).
			WithArgs(int64(19)).
			WillReturnRows(sqlmock.NewRows([]string{"owner_user_id", "balance", "frozen_balance"}).AddRow(int64(7), "-3.25000000", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM billing_balance_settlements`)).
			WithArgs(int64(19)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM media_billing_jobs`)).
			WithArgs(int64(19)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM gemini_cached_contents`)).
			WithArgs(int64(19)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM batch_image_jobs`)).
			WithArgs(int64(19)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectRollback()

		_, err = repo.AdminDissolveTeamAtomic(ctx, 19, "admin-dissolve:19", nil)
		require.ErrorIs(t, err, service.ErrTeamNegativeBalance)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("admin_dissolve_zero_balance_missing_owner_not_swallowed", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := &teamRepository{db: db}
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock($1::bigint)`)).
			WithArgs(teamBalanceWithdrawLockKey(19)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT owner_user_id, balance::text, frozen_balance::text`)).
			WithArgs(int64(19)).
			WillReturnRows(sqlmock.NewRows([]string{"owner_user_id", "balance", "frozen_balance"}).AddRow(int64(7), "0.00000000", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM billing_balance_settlements`)).
			WithArgs(int64(19)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM media_billing_jobs`)).
			WithArgs(int64(19)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM gemini_cached_contents`)).
			WithArgs(int64(19)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM batch_image_jobs`)).
			WithArgs(int64(19)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM users WHERE id = $1 AND deleted_at IS NULL`)).
			WithArgs(int64(7)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectRollback()

		_, err = repo.AdminDissolveTeamAtomic(ctx, 19, "admin-dissolve:19:zero", nil)
		require.ErrorIs(t, err, service.ErrUserNotFound)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("admin_adjust_negative_uses_unsettled_and_maps_unique_violation", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := &teamRepository{db: db}

		// 1. Unsettled settlements block negative adjust
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock($1::bigint)`)).
			WithArgs(teamBalanceWithdrawLockKey(19)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(19)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("30.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, team_id, actor_user_id, action`)).
			WithArgs(int64(19), "adm-1").
			WillReturnRows(sqlmock.NewRows([]string{"id", "team_id", "actor_user_id", "action", "amount", "team_balance_after", "user_balance_after", "ref_id", "note", "created_at"}))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s.*s\.team_id = \$1.*s\.status IN \(0, 1, 2, 3\)`).
			WithArgs(int64(19)).
			WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow("12.00000000"))
		mock.ExpectRollback()

		_, err = repo.AdminAdjustTeamBalanceAtomic(ctx, 19, 1, decimal.NewFromInt(-20), "adm-1", "deduct")
		require.ErrorIs(t, err, service.ErrTeamInsufficientBalance)
		require.NoError(t, mock.ExpectationsWereMet())

		// 2. Concurrent unique violation on team_wallet_ledger maps to ErrTeamRefIDConflict
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock($1::bigint)`)).
			WithArgs(teamBalanceWithdrawLockKey(19)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(19)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("30.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, team_id, actor_user_id, action`)).
			WithArgs(int64(19), "adm-dup").
			WillReturnRows(sqlmock.NewRows([]string{"id", "team_id", "actor_user_id", "action", "amount", "team_balance_after", "user_balance_after", "ref_id", "note", "created_at"}))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s.*s\.team_id = \$1.*s\.status IN \(0, 1, 2, 3\)`).
			WithArgs(int64(19)).
			WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow("0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`UPDATE teams`)).
			WithArgs("-10.00000000", int64(19)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("20.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO team_wallet_ledger`)).
			WithArgs(int64(19), int64(1), service.TeamWalletActionAdminAdjust, "-10.00000000", "20.00000000", "adm-dup", "deduct").
			WillReturnError(&pq.Error{Code: "23505"})
		mock.ExpectRollback()

		_, err = repo.AdminAdjustTeamBalanceAtomic(ctx, 19, 1, decimal.NewFromInt(-10), "adm-dup", "deduct")
		require.ErrorIs(t, err, service.ErrTeamRefIDConflict)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestTeamRepo_DepositToTeamAtomic_DisabledDebtRepaymentAndPersonalUnsettled(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	t.Run("disabled_indebted_team_allows_owner_exact_repayment_and_rejects_overpay_or_admin", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewTeamRepository(db)

		// Admin rejected on disabled indebted team
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, balance::text FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"status", "balance"}).AddRow(service.TeamStatusDisabled, "-15.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5), int64(22)).
			WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(service.TeamRoleAdmin, service.TeamMemberStatusActive))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, team_id, actor_user_id, action`)).
			WithArgs(int64(5), "repay-admin").
			WillReturnRows(sqlmock.NewRows([]string{"id", "team_id", "actor_user_id", "action", "amount", "team_balance_after", "user_balance_after", "ref_id", "note", "created_at"}))
		mock.ExpectRollback()

		_, err = repo.DepositToTeamAtomic(ctx, 5, 22, decimal.NewFromInt(10), "repay-admin", "")
		require.ErrorIs(t, err, service.ErrTeamDisabled)
		require.NoError(t, mock.ExpectationsWereMet())

		// Owner overpaying beyond abs(balance) rejected
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, balance::text FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"status", "balance"}).AddRow(service.TeamStatusDisabled, "-15.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5), int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(service.TeamRoleOwner, service.TeamMemberStatusActive))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, team_id, actor_user_id, action`)).
			WithArgs(int64(5), "repay-over").
			WillReturnRows(sqlmock.NewRows([]string{"id", "team_id", "actor_user_id", "action", "amount", "team_balance_after", "user_balance_after", "ref_id", "note", "created_at"}))
		mock.ExpectRollback()

		_, err = repo.DepositToTeamAtomic(ctx, 5, 11, decimal.NewFromInt(20), "repay-over", "")
		require.ErrorIs(t, err, service.ErrTeamInvalidAmount)
		require.NoError(t, mock.ExpectationsWereMet())

		// Disabled non-indebted team rejected even for Owner
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, balance::text FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"status", "balance"}).AddRow(service.TeamStatusDisabled, "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5), int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(service.TeamRoleOwner, service.TeamMemberStatusActive))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, team_id, actor_user_id, action`)).
			WithArgs(int64(5), "repay-zero").
			WillReturnRows(sqlmock.NewRows([]string{"id", "team_id", "actor_user_id", "action", "amount", "team_balance_after", "user_balance_after", "ref_id", "note", "created_at"}))
		mock.ExpectRollback()

		_, err = repo.DepositToTeamAtomic(ctx, 5, 11, decimal.NewFromInt(5), "repay-zero", "")
		require.ErrorIs(t, err, service.ErrTeamDisabled)
		require.NoError(t, mock.ExpectationsWereMet())

		// Owner exact debt repayment succeeds using action='deposit'
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, balance::text FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"status", "balance"}).AddRow(service.TeamStatusDisabled, "-15.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5), int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(service.TeamRoleOwner, service.TeamMemberStatusActive))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, team_id, actor_user_id, action`)).
			WithArgs(int64(5), "repay-ok").
			WillReturnRows(sqlmock.NewRows([]string{"id", "team_id", "actor_user_id", "action", "amount", "team_balance_after", "user_balance_after", "ref_id", "note", "created_at"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text, status, balance_disabled FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"balance", "status", "balance_disabled"}).AddRow("50.00000000", service.StatusActive, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s.*s\.user_id = \$1.*s\.team_id IS NULL`).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow("0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM media_billing_jobs j`)).
			WithArgs(int64(11)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`FROM gemini_cached_contents c`)).
			WithArgs(int64(11)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`FROM batch_image_jobs`)).
			WithArgs(int64(11)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`FROM deposit_transactions d`)).
			WithArgs(int64(11)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`UPDATE users`)).
			WithArgs("15.00000000", int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("35.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`UPDATE teams`)).
			WithArgs("15.00000000", int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO team_wallet_ledger`)).
			WithArgs(int64(5), int64(11), service.TeamWalletActionDeposit, "15.00000000", "0.00000000", "35.00000000", "repay-ok", "repay debt").
			WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(99), now))
		mock.ExpectCommit()

		res, err := repo.DepositToTeamAtomic(ctx, 5, 11, decimal.NewFromInt(15), "repay-ok", "repay debt")
		require.NoError(t, err)
		require.InDelta(t, 0.0, res.TeamBalance, 1e-6)
		require.InDelta(t, 35.0, res.UserBalance, 1e-6)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("unsettled_personal_settlements_block_over_deposit", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewTeamRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, balance::text FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"status", "balance"}).AddRow(service.TeamStatusActive, "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5), int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(service.TeamRoleOwner, service.TeamMemberStatusActive))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, team_id, actor_user_id, action`)).
			WithArgs(int64(5), "dep-unsettled").
			WillReturnRows(sqlmock.NewRows([]string{"id", "team_id", "actor_user_id", "action", "amount", "team_balance_after", "user_balance_after", "ref_id", "note", "created_at"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text, status, balance_disabled FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"balance", "status", "balance_disabled"}).AddRow("50.00000000", service.StatusActive, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s.*s\.user_id = \$1.*s\.team_id IS NULL`).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow("35.00000000"))
		mock.ExpectRollback()

		_, err = repo.DepositToTeamAtomic(ctx, 5, 11, decimal.NewFromInt(20), "dep-unsettled", "")
		require.ErrorIs(t, err, service.ErrTeamUserInsufficientFunds)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestTeamRepo_CreateAndRevokeInvitation_RBACAntiEnumAndPendingCap(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	exp := now.Add(24 * time.Hour)

	t.Run("admin_cannot_create_admin_invitation", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewTeamRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT `)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows(teamRowColumns()).AddRow(
				int64(5), "T", "", int64(10), nil, service.TeamStatusActive,
				0.0, 0.0, 20, 50, true, nil, 0.0, nil, nil, 0.0, nil, now, now, nil,
			))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5), int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(service.TeamRoleAdmin, service.TeamMemberStatusActive))
		mock.ExpectRollback()

		_, err = repo.CreateInvitationAtomic(ctx, service.TeamCreateInvitationInput{
			TeamID:        5,
			InviterUserID: 20,
			InviteType:    service.TeamInviteTypeLink,
			Role:          service.TeamRoleAdmin,
			TokenHash:     "hash",
			TokenPrefix:   "tinv_123",
			MaxUses:       1,
			ExpiresAt:     exp,
		})
		require.ErrorIs(t, err, service.ErrTeamForbidden)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("pending_invitation_cap_enforced", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewTeamRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT `)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows(teamRowColumns()).AddRow(
				int64(5), "T", "", int64(10), nil, service.TeamStatusActive,
				0.0, 0.0, 20, 50, true, nil, 0.0, nil, nil, 0.0, nil, now, now, nil,
			))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5), int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(service.TeamRoleOwner, service.TeamMemberStatusActive))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT COUNT(*)`)).
			WithArgs(int64(5), service.TeamInviteStatusPending).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(service.TeamMaxPendingInvitations))
		mock.ExpectRollback()

		_, err = repo.CreateInvitationAtomic(ctx, service.TeamCreateInvitationInput{
			TeamID:        5,
			InviterUserID: 10,
			InviteType:    service.TeamInviteTypeLink,
			Role:          service.TeamRoleMember,
			TokenHash:     "hash",
			TokenPrefix:   "tinv_123",
			MaxUses:       1,
			ExpiresAt:     exp,
		})
		require.ErrorIs(t, err, service.ErrTeamPendingInvitationsLimit)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("direct_uid_never_echoes_email_and_uniform_error_on_missing_inactive_cross_subsite", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			setup  func(mock sqlmock.Sqlmock)
			uid    int64
			wantOK bool
		}{
			{
				name: "missing_user",
				uid:  999,
				setup: func(mock sqlmock.Sqlmock) {
					mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, subsite_id FROM users WHERE id = $1 AND deleted_at IS NULL`)).
						WithArgs(int64(999)).
						WillReturnError(sql.ErrNoRows)
					mock.ExpectRollback()
				},
			},
			{
				name: "disabled_user",
				uid:  888,
				setup: func(mock sqlmock.Sqlmock) {
					mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, subsite_id FROM users WHERE id = $1 AND deleted_at IS NULL`)).
						WithArgs(int64(888)).
						WillReturnRows(sqlmock.NewRows([]string{"status", "subsite_id"}).AddRow(service.StatusDisabled, nil))
					mock.ExpectRollback()
				},
			},
			{
				name: "cross_subsite_user",
				uid:  777,
				setup: func(mock sqlmock.Sqlmock) {
					mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, subsite_id FROM users WHERE id = $1 AND deleted_at IS NULL`)).
						WithArgs(int64(777)).
						WillReturnRows(sqlmock.NewRows([]string{"status", "subsite_id"}).AddRow(service.StatusActive, int64(9)))
					mock.ExpectRollback()
				},
			},
			{
				name:   "active_same_subsite_does_not_echo_email",
				uid:    33,
				wantOK: true,
				setup: func(mock sqlmock.Sqlmock) {
					mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, subsite_id FROM users WHERE id = $1 AND deleted_at IS NULL`)).
						WithArgs(int64(33)).
						WillReturnRows(sqlmock.NewRows([]string{"status", "subsite_id"}).AddRow(service.StatusActive, nil))
					mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL`)).
						WithArgs(int64(5), int64(33)).
						WillReturnError(sql.ErrNoRows)
					mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO team_invitations`)).
						WithArgs(int64(5), int64(10), sql.NullInt64{Int64: 33, Valid: true}, "", service.TeamInviteTypeDirect, service.TeamRoleMember, "hash", "tinv_123", 1, service.TeamInviteStatusPending, exp).
						WillReturnRows(sqlmock.NewRows([]string{
							"id", "team_id", "inviter_user_id", "invitee_user_id", "invitee_email",
							"invite_type", "role", "token_prefix", "max_uses", "used_count", "status", "expires_at", "created_at", "updated_at",
						}).AddRow(int64(101), int64(5), int64(10), int64(33), "", service.TeamInviteTypeDirect, service.TeamRoleMember, "tinv_123", 1, 0, service.TeamInviteStatusPending, exp, now, now))
					mock.ExpectCommit()
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				db, mock, err := sqlmock.New()
				require.NoError(t, err)
				defer func() { _ = db.Close() }()
				repo := NewTeamRepository(db)

				mock.ExpectBegin()
				mock.ExpectQuery(regexp.QuoteMeta(`SELECT `)).
					WithArgs(int64(5)).
					WillReturnRows(sqlmock.NewRows(teamRowColumns()).AddRow(
						int64(5), "T", "", int64(10), nil, service.TeamStatusActive,
						0.0, 0.0, 20, 50, true, nil, 0.0, nil, nil, 0.0, nil, now, now, nil,
					))
				mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
					WithArgs(int64(5), int64(10)).
					WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(service.TeamRoleOwner, service.TeamMemberStatusActive))
				mock.ExpectQuery(regexp.QuoteMeta(`SELECT COUNT(*)`)).
					WithArgs(int64(5), service.TeamInviteStatusPending).
					WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
				tc.setup(mock)

				uid := tc.uid
				inv, err := repo.CreateInvitationAtomic(ctx, service.TeamCreateInvitationInput{
					TeamID:        5,
					InviterUserID: 10,
					InviteType:    service.TeamInviteTypeDirect,
					InviteeUserID: &uid,
					InviteeEmail:  "spoofed@example.com",
					Role:          service.TeamRoleMember,
					TokenHash:     "hash",
					TokenPrefix:   "tinv_123",
					MaxUses:       1,
					ExpiresAt:     exp,
				})
				if tc.wantOK {
					require.NoError(t, err)
					require.Empty(t, inv.InviteeEmail)
					require.NotNil(t, inv.InviteeUserID)
					require.Equal(t, tc.uid, *inv.InviteeUserID)
				} else {
					require.ErrorIs(t, err, service.ErrTeamInviteeUnavailable)
				}
				require.NoError(t, mock.ExpectationsWereMet())
			})
		}
	})

	t.Run("direct_email_only_checks_this_team_and_leaves_invitee_uid_null", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewTeamRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT `)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows(teamRowColumns()).AddRow(
				int64(5), "T", "", int64(10), nil, service.TeamStatusActive,
				0.0, 0.0, 20, 50, true, nil, 0.0, nil, nil, 0.0, nil, now, now, nil,
			))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5), int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(service.TeamRoleOwner, service.TeamMemberStatusActive))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT COUNT(*)`)).
			WithArgs(int64(5), service.TeamInviteStatusPending).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`(?s)SELECT tm\.id.*FROM team_members tm.*INNER JOIN users u ON u\.id = tm\.user_id.*WHERE tm\.team_id = \$1.*LOWER\(u\.email\) = LOWER\(\$2\)`).
			WithArgs(int64(5), "external@example.com").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO team_invitations`)).
			WithArgs(int64(5), int64(10), sql.NullInt64{}, "external@example.com", service.TeamInviteTypeDirect, service.TeamRoleMember, "hash2", "tinv_456", 1, service.TeamInviteStatusPending, exp).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "team_id", "inviter_user_id", "invitee_user_id", "invitee_email",
				"invite_type", "role", "token_prefix", "max_uses", "used_count", "status", "expires_at", "created_at", "updated_at",
			}).AddRow(int64(102), int64(5), int64(10), nil, "external@example.com", service.TeamInviteTypeDirect, service.TeamRoleMember, "tinv_456", 1, 0, service.TeamInviteStatusPending, exp, now, now))
		mock.ExpectCommit()

		inv, err := repo.CreateInvitationAtomic(ctx, service.TeamCreateInvitationInput{
			TeamID:        5,
			InviterUserID: 10,
			InviteType:    service.TeamInviteTypeDirect,
			InviteeEmail:  "external@example.com",
			Role:          service.TeamRoleMember,
			TokenHash:     "hash2",
			TokenPrefix:   "tinv_456",
			MaxUses:       1,
			ExpiresAt:     exp,
		})
		require.NoError(t, err)
		require.Nil(t, inv.InviteeUserID)
		require.Equal(t, "external@example.com", inv.InviteeEmail)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("admin_cannot_revoke_admin_invitation", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewTeamRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(5)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5), int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(service.TeamRoleAdmin, service.TeamMemberStatusActive))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_invitations WHERE id = $1 AND team_id = $2 FOR UPDATE`)).
			WithArgs(int64(77), int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(service.TeamRoleAdmin, service.TeamInviteStatusPending))
		mock.ExpectRollback()

		err = repo.RevokeInvitationAtomic(ctx, 5, 20, 77)
		require.ErrorIs(t, err, service.ErrTeamForbidden)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestTeamRepo_BackdoorInvitationRevocationAndAcceptInviterCheck(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	future := now.Add(24 * time.Hour)

	t.Run("remove_member_revokes_inviter_pending_invites", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewTeamRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(5)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5), int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(service.TeamRoleOwner, service.TeamMemberStatusActive))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, role FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5), int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "role"}).AddRow(int64(200), service.TeamRoleAdmin))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_members`)).
			WithArgs(service.TeamMemberStatusRemoved, int64(200)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_invitations`)).
			WithArgs(service.TeamInviteStatusRevoked, int64(5), int64(20), service.TeamInviteStatusPending).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectCommit()

		require.NoError(t, repo.RemoveMemberAtomic(ctx, 5, 10, 20, nil))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("admin_remove_member_revokes_inviter_pending_invites", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := &teamRepository{db: db}

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(5)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, role FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5), int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "role"}).AddRow(int64(200), service.TeamRoleAdmin))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_members`)).
			WithArgs(service.TeamMemberStatusRemoved, int64(200)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_invitations`)).
			WithArgs(service.TeamInviteStatusRevoked, int64(5), int64(20), service.TeamInviteStatusPending).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		require.NoError(t, repo.AdminRemoveMemberAtomic(ctx, 5, 20, nil))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("leave_team_rejects_suspended_and_revokes_active_leaver_invites", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewTeamRepository(db)

		// Suspended member cannot leave to self-clear suspension
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(5)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5), int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "role", "status"}).AddRow(int64(200), service.TeamRoleAdmin, service.TeamMemberStatusSuspended))
		mock.ExpectRollback()

		err = repo.LeaveTeamAtomic(ctx, 5, 20, nil)
		require.ErrorIs(t, err, service.ErrTeamNotMember)
		require.NoError(t, mock.ExpectationsWereMet())

		// Active admin leaving revokes their pending invites
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(5)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5), int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "role", "status"}).AddRow(int64(200), service.TeamRoleAdmin, service.TeamMemberStatusActive))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_members`)).
			WithArgs(service.TeamMemberStatusRemoved, int64(200)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_invitations`)).
			WithArgs(service.TeamInviteStatusRevoked, int64(5), int64(20), service.TeamInviteStatusPending).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		require.NoError(t, repo.LeaveTeamAtomic(ctx, 5, 20, nil))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("update_member_demotion_revokes_pending_invites", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewTeamRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT max_members FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"max_members"}).AddRow(20))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5), int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(service.TeamRoleOwner, service.TeamMemberStatusActive))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, team_id, user_id, role, status, quota_limit::double precision, quota_used::double precision,`)).
			WithArgs(int64(5), int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "team_id", "user_id", "role", "status", "quota_limit", "quota_used", "invited_by", "joined_at", "created_at", "updated_at",
			}).AddRow(int64(200), int64(5), int64(20), service.TeamRoleAdmin, service.TeamMemberStatusActive, 0.0, 0.0, nil, now, now, now))
		mock.ExpectQuery(regexp.QuoteMeta(`UPDATE team_members`)).
			WithArgs(service.TeamRoleMember, service.TeamMemberStatusActive, nil, int64(200)).
			WillReturnRows(sqlmock.NewRows([]string{
				"role", "status", "quota_limit", "quota_used", "updated_at",
			}).AddRow(service.TeamRoleMember, service.TeamMemberStatusActive, 0.0, 0.0, now))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_invitations`)).
			WithArgs(service.TeamInviteStatusRevoked, int64(5), int64(20), service.TeamInviteStatusPending).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		newRole := service.TeamRoleMember
		updated, deactivated, err := repo.UpdateMemberAtomic(ctx, 5, 10, 20, service.TeamMemberUpdateInput{Role: &newRole}, nil)
		require.NoError(t, err)
		require.False(t, deactivated)
		require.Equal(t, service.TeamRoleMember, updated.Role)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("accept_invitation_rechecks_inviter_live_authority", func(t *testing.T) {
		for _, tc := range []struct {
			name          string
			inviteRole    string
			inviterRole   string
			inviterStatus string
			inviterErr    error
		}{
			{"admin_invite_from_demoted_owner", service.TeamRoleAdmin, service.TeamRoleAdmin, service.TeamMemberStatusActive, nil},
			{"member_invite_from_demoted_admin", service.TeamRoleMember, service.TeamRoleMember, service.TeamMemberStatusActive, nil},
			{"member_invite_from_suspended_admin", service.TeamRoleMember, service.TeamRoleAdmin, service.TeamMemberStatusSuspended, nil},
			{"member_invite_from_removed_admin", service.TeamRoleMember, "", "", sql.ErrNoRows},
		} {
			t.Run(tc.name, func(t *testing.T) {
				db, mock, err := sqlmock.New()
				require.NoError(t, err)
				defer func() { _ = db.Close() }()
				repo := NewTeamRepository(db)

				mock.ExpectBegin()
				mock.ExpectQuery(regexp.QuoteMeta(`SELECT team_id FROM team_invitations WHERE token_hash = $1`)).
					WithArgs("hash-backdoor").
					WillReturnRows(sqlmock.NewRows([]string{"team_id"}).AddRow(int64(5)))
				mock.ExpectQuery(regexp.QuoteMeta(`SELECT `)).
					WithArgs(int64(5)).
					WillReturnRows(sqlmock.NewRows(teamRowColumns()).AddRow(
						int64(5), "T", "", int64(10), nil, service.TeamStatusActive,
						0.0, 0.0, 20, 50, true, nil, 0.0, nil, nil, 0.0, nil, now, now, nil,
					))
				mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, team_id, inviter_user_id, invitee_user_id, invitee_email`)).
					WithArgs("hash-backdoor").
					WillReturnRows(sqlmock.NewRows([]string{
						"id", "team_id", "inviter_user_id", "invitee_user_id", "invitee_email",
						"invite_type", "role", "max_uses", "used_count", "status", "expires_at",
					}).AddRow(int64(77), int64(5), int64(20), nil, "", service.TeamInviteTypeLink, tc.inviteRole, 5, 0, service.TeamInviteStatusPending, future))
				q := mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR SHARE`)).
					WithArgs(int64(5), int64(20))
				if tc.inviterErr != nil {
					q.WillReturnError(tc.inviterErr)
				} else {
					q.WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(tc.inviterRole, tc.inviterStatus))
				}
				mock.ExpectRollback()

				_, err = repo.AcceptInvitationByTokenHashAtomic(ctx, "hash-backdoor", 33)
				require.ErrorIs(t, err, service.ErrTeamInvitationInvalid)
				require.NoError(t, mock.ExpectationsWereMet())
			})
		}
	})
}

func TestTeamRepo_UpdateTeamAtomic_AdminQuotaRestrictionAndDisabledReenableBlocked(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	curLimit := 100.0

	t.Run("admin_cannot_modify_limits_caps_or_status", func(t *testing.T) {
		newMax := 50
		newKeys := 99
		newStatus := service.TeamStatusDisabled
		newDaily := decimal.NewFromInt(200)
		newMonthly := decimal.NewFromInt(500)

		cases := []struct {
			name string
			in   service.TeamUpdateInput
		}{
			{"status", service.TeamUpdateInput{Status: &newStatus}},
			{"max_members", service.TeamUpdateInput{MaxMembers: &newMax}},
			{"max_api_keys", service.TeamUpdateInput{MaxAPIKeys: &newKeys}},
			{"daily_limit", service.TeamUpdateInput{DailyLimitUSD: &newDaily}},
			{"clear_daily_limit", service.TeamUpdateInput{ClearDailyLimit: true}},
			{"monthly_limit", service.TeamUpdateInput{MonthlyLimitUSD: &newMonthly}},
			{"clear_monthly_limit", service.TeamUpdateInput{ClearMonthlyLimit: true}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				db, mock, err := sqlmock.New()
				require.NoError(t, err)
				defer func() { _ = db.Close() }()
				repo := NewTeamRepository(db)

				mock.ExpectBegin()
				mock.ExpectQuery(regexp.QuoteMeta(`SELECT `)).
					WithArgs(int64(5)).
					WillReturnRows(sqlmock.NewRows(teamRowColumns()).AddRow(
						int64(5), "T", "", int64(10), nil, service.TeamStatusActive,
						0.0, 0.0, 20, 50, true, curLimit, 0.0, nil, curLimit, 0.0, nil, now, now, nil,
					))
				mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
					WithArgs(int64(5), int64(20)).
					WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(service.TeamRoleAdmin, service.TeamMemberStatusActive))
				mock.ExpectRollback()

				_, _, err = repo.UpdateTeamAtomic(ctx, 5, 20, tc.in)
				require.ErrorIs(t, err, service.ErrTeamForbidden)
				require.NoError(t, mock.ExpectationsWereMet())
			})
		}
	})

	t.Run("owner_cannot_reenable_disabled_team", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewTeamRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT `)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows(teamRowColumns()).AddRow(
				int64(5), "T", "", int64(10), nil, service.TeamStatusDisabled,
				0.0, 0.0, 20, 50, true, nil, 0.0, nil, nil, 0.0, nil, now, now, nil,
			))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5), int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(service.TeamRoleOwner, service.TeamMemberStatusActive))
		mock.ExpectRollback()

		active := service.TeamStatusActive
		_, _, err = repo.UpdateTeamAtomic(ctx, 5, 10, service.TeamUpdateInput{Status: &active})
		require.ErrorIs(t, err, service.ErrTeamForbidden)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestTeamRepo_TransferOwnershipAtomic_SecurityGates(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	for _, tc := range []struct {
		name    string
		status  string
		balance float64
		frozen  float64
		wantErr error
	}{
		{"disabled_team", service.TeamStatusDisabled, 0, 0, service.ErrTeamDisabled},
		{"positive_balance_laundering", service.TeamStatusActive, 15.0, 0, service.ErrTeamTransferRequiresZeroBalance},
		{"negative_balance_debt_dump", service.TeamStatusActive, -5.0, 0, service.ErrTeamTransferRequiresZeroBalance},
		{"nonzero_frozen_balance", service.TeamStatusActive, 0, 2.0, service.ErrTeamFrozenBalanceNonZero},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()
			repo := NewTeamRepository(db)

			mock.ExpectBegin()
			mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock($1::bigint)`)).
				WithArgs(teamBalanceWithdrawLockKey(3)).
				WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery(regexp.QuoteMeta(`SELECT `)).
				WithArgs(int64(3)).
				WillReturnRows(sqlmock.NewRows(teamRowColumns()).AddRow(
					int64(3), "T", "", int64(10), nil, tc.status,
					tc.balance, tc.frozen, 20, 50, true, nil, 0.0, nil, nil, 0.0, nil, now, now, nil,
				))
			mock.ExpectRollback()

			_, err = repo.TransferOwnershipAtomic(ctx, 3, 10, 20)
			require.ErrorIs(t, err, tc.wantErr)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}

	t.Run("target_owned_team_cap_rejected", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewTeamRepository(db)

		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock($1::bigint)`)).
			WithArgs(teamBalanceWithdrawLockKey(3)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT `)).
			WithArgs(int64(3)).
			WillReturnRows(sqlmock.NewRows(teamRowColumns()).AddRow(
				int64(3), "T", "", int64(10), nil, service.TeamStatusActive,
				0.0, 0.0, 20, 50, true, nil, 0.0, nil, nil, 0.0, nil, now, now, nil,
			))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM billing_balance_settlements`)).
			WithArgs(int64(3)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM media_billing_jobs`)).
			WithArgs(int64(3)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM gemini_cached_contents`)).
			WithArgs(int64(3)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM batch_image_jobs`)).
			WithArgs(int64(3)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM team_members WHERE team_id = $1 AND user_id = $2 AND role = $3`)).
			WithArgs(int64(3), int64(10), service.TeamRoleOwner, service.TeamMemberStatusActive).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(51)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(3), int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(52), service.TeamMemberStatusActive))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, subsite_id FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{"status", "subsite_id"}).AddRow(service.StatusActive, nil))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT COUNT(*) FROM teams WHERE owner_user_id = $1 AND deleted_at IS NULL`)).
			WithArgs(int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(service.TeamDefaultMaxOwnedTeams))
		mock.ExpectRollback()

		_, err = repo.TransferOwnershipAtomic(ctx, 3, 10, 20)
		require.ErrorIs(t, err, service.ErrTeamLimitReached)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestMediaBillingJobRepo_CreateTeamJobWithoutIntentAcquiresSharedLock(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	mock.MatchExpectationsInOrder(true)

	teamID := int64(42)
	repo := &usageBillingRepository{db: db}

	// Grok video job carries TeamID on job (Intent == nil): must still acquire shared lock and reject missing team.
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock_shared($1::bigint)`)).
		WithArgs(teamBalanceWithdrawLockKey(teamID)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT 1 FROM teams WHERE id = \$1 AND deleted_at IS NULL`).
		WithArgs(teamID).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectRollback()

	_, err = repo.CreateMediaBillingJob(context.Background(), &service.MediaBillingJob{
		ID:        "grok-video-job-1",
		Kind:      service.MediaBillingKindGrokVideo,
		UserID:    7,
		APIKeyID:  9,
		AccountID: 12,
		GroupID:   15,
		TeamID:    &teamID,
		Status:    service.MediaBillingCreating,
	})
	require.ErrorIs(t, err, service.ErrTeamNotFound)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBillingInflightCache_HasActiveUserAndTeamInflightBalance(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &billingCache{rdb: rdb}
	ctx := context.Background()

	// Empty initially
	active, err := cache.HasActiveTeamInflightBalance(ctx, 55)
	require.NoError(t, err)
	require.False(t, active)

	active, err = cache.HasActiveInflightBalance(ctx, 77)
	require.NoError(t, err)
	require.False(t, active)

	// Active reservation -> true
	allowed, _, err := cache.ReserveTeamInflightBalance(ctx, 55, "req-team-1", 1.0, 10.0, time.Minute)
	require.NoError(t, err)
	require.True(t, allowed)
	active, err = cache.HasActiveTeamInflightBalance(ctx, 55)
	require.NoError(t, err)
	require.True(t, active)

	allowed, _, err = cache.ReserveInflightBalance(ctx, 77, "req-user-1", 1.0, 10.0, time.Minute)
	require.NoError(t, err)
	require.True(t, allowed)
	active, err = cache.HasActiveInflightBalance(ctx, 77)
	require.NoError(t, err)
	require.True(t, active)

	// Release -> false
	require.NoError(t, cache.ReleaseTeamInflightBalance(ctx, 55, "req-team-1"))
	active, err = cache.HasActiveTeamInflightBalance(ctx, 55)
	require.NoError(t, err)
	require.False(t, active)

	require.NoError(t, cache.ReleaseInflightBalance(ctx, 77, "req-user-1"))
	active, err = cache.HasActiveInflightBalance(ctx, 77)
	require.NoError(t, err)
	require.False(t, active)

	// Expired member -> lazily pruned and returns false
	zkey, hkey := billingTeamInflightKeys(55)
	require.NoError(t, rdb.ZAdd(ctx, zkey, redis.Z{Score: float64(time.Now().UnixMilli() - 1000), Member: "stale"}).Err())
	require.NoError(t, rdb.HSet(ctx, hkey, "stale", "2.0").Err())
	active, err = cache.HasActiveTeamInflightBalance(ctx, 55)
	require.NoError(t, err)
	require.False(t, active)
	exists, err := rdb.HExists(ctx, hkey, "stale").Result()
	require.NoError(t, err)
	require.False(t, exists)
}

func TestBillingInflightCache_FenceBlocksConcurrentReservationsAndUsesTokenCAS(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &billingCache{rdb: rdb}
	ctx := context.Background()

	// 1. Active team reservation blocks fence acquisition
	allowed, _, err := cache.ReserveTeamInflightBalance(ctx, 55, "req-team-active", 1.0, 10.0, time.Minute)
	require.NoError(t, err)
	require.True(t, allowed)

	acquired, err := cache.AcquireTeamInflightBalanceFence(ctx, 55, "tok-1", 10*time.Second)
	require.NoError(t, err)
	require.False(t, acquired, "fence must fail while an active team reservation exists")

	require.NoError(t, cache.ReleaseTeamInflightBalance(ctx, 55, "req-team-active"))

	// Expired reservation is pruned lazily so fence acquisition succeeds
	zkey, hkey := billingTeamInflightKeys(55)
	require.NoError(t, rdb.ZAdd(ctx, zkey, redis.Z{Score: float64(time.Now().UnixMilli() - 500), Member: "expired-req"}).Err())
	require.NoError(t, rdb.HSet(ctx, hkey, "expired-req", "5.0").Err())

	acquired, err = cache.AcquireTeamInflightBalanceFence(ctx, 55, "tok-1", 10*time.Second)
	require.NoError(t, err)
	require.True(t, acquired)

	// 2. While fence is held, concurrent ReserveTeamInflightBalance and competing fence are rejected
	allowed, _, err = cache.ReserveTeamInflightBalance(ctx, 55, "req-during-fence", 1.0, 100.0, time.Minute)
	require.NoError(t, err)
	require.False(t, allowed, "team inflight reservation must be blocked while fence is held")

	acquired2, err := cache.AcquireTeamInflightBalanceFence(ctx, 55, "tok-2", 10*time.Second)
	require.NoError(t, err)
	require.False(t, acquired2, "competing team fence must be rejected")

	// 3. Wrong token release does not clear the fence
	require.NoError(t, cache.ReleaseTeamInflightBalanceFence(ctx, 55, "wrong-token"))
	allowed, _, err = cache.ReserveTeamInflightBalance(ctx, 55, "req-still-fenced", 1.0, 100.0, time.Minute)
	require.NoError(t, err)
	require.False(t, allowed)

	// 4. Matching token release unblocks new reservations
	require.NoError(t, cache.ReleaseTeamInflightBalanceFence(ctx, 55, "tok-1"))
	allowed, _, err = cache.ReserveTeamInflightBalance(ctx, 55, "req-after-release", 1.0, 100.0, time.Minute)
	require.NoError(t, err)
	require.True(t, allowed)
	require.NoError(t, cache.ReleaseTeamInflightBalance(ctx, 55, "req-after-release"))

	// 5. Same invariants for personal user fence (used by DepositToTeam)
	acquired, err = cache.AcquireInflightBalanceFence(ctx, 77, "utok-1", 10*time.Second)
	require.NoError(t, err)
	require.True(t, acquired)

	allowed, _, err = cache.ReserveInflightBalance(ctx, 77, "ureq-fenced", 1.0, 100.0, time.Minute)
	require.NoError(t, err)
	require.False(t, allowed, "user inflight reservation must be blocked while fence is held")

	require.NoError(t, cache.ReleaseInflightBalanceFence(ctx, 77, "utok-wrong"))
	allowed, _, err = cache.ReserveInflightBalance(ctx, 77, "ureq-still-fenced", 1.0, 100.0, time.Minute)
	require.NoError(t, err)
	require.False(t, allowed)

	require.NoError(t, cache.ReleaseInflightBalanceFence(ctx, 77, "utok-1"))
	allowed, _, err = cache.ReserveInflightBalance(ctx, 77, "ureq-after-release", 1.0, 100.0, time.Minute)
	require.NoError(t, err)
	require.True(t, allowed)
}

func TestTeamRepository_DeclineInvitationAtomic_EnforcesSubsiteAndExpiry(t *testing.T) {
	ctx := context.Background()
	subsiteA := int64(10)
	subsiteB := int64(20)
	future := time.Now().Add(time.Hour)
	past := time.Now().Add(-time.Hour)

	t.Run("cross_subsite_user_cannot_decline_foreign_invite", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewTeamRepository(db)
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT team_id FROM team_invitations WHERE id = $1`)).
			WithArgs(int64(700)).
			WillReturnRows(sqlmock.NewRows([]string{"team_id"}).AddRow(int64(11)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT subsite_id FROM teams WHERE id = $1 AND deleted_at IS NULL FOR SHARE`)).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"subsite_id"}).AddRow(subsiteA))
		mock.ExpectQuery(`SELECT team_id, invitee_user_id, invitee_email, invite_type, status, expires_at`).
			WithArgs(int64(700)).
			WillReturnRows(sqlmock.NewRows([]string{"team_id", "invitee_user_id", "invitee_email", "invite_type", "status", "expires_at"}).
				AddRow(int64(11), nil, "shared@example.com", service.TeamInviteTypeDirect, service.TeamInviteStatusPending, future))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT email, subsite_id FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"email", "subsite_id"}).AddRow("shared@example.com", subsiteB))
		mock.ExpectRollback()

		err = repo.DeclineInvitationAtomic(ctx, 700, 42)
		require.ErrorIs(t, err, service.ErrTeamInvitationWrongTarget)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("expired_invite_rejected", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewTeamRepository(db)
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT team_id FROM team_invitations WHERE id = $1`)).
			WithArgs(int64(701)).
			WillReturnRows(sqlmock.NewRows([]string{"team_id"}).AddRow(int64(11)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT subsite_id FROM teams WHERE id = $1 AND deleted_at IS NULL FOR SHARE`)).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"subsite_id"}).AddRow(nil))
		mock.ExpectQuery(`SELECT team_id, invitee_user_id, invitee_email, invite_type, status, expires_at`).
			WithArgs(int64(701)).
			WillReturnRows(sqlmock.NewRows([]string{"team_id", "invitee_user_id", "invitee_email", "invite_type", "status", "expires_at"}).
				AddRow(int64(11), int64(42), "", service.TeamInviteTypeDirect, service.TeamInviteStatusPending, past))
		mock.ExpectRollback()

		err = repo.DeclineInvitationAtomic(ctx, 701, 42)
		require.ErrorIs(t, err, service.ErrTeamInvitationInvalid)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestTeamRepository_GetInvitationPreview_DemotedInviterInvalid(t *testing.T) {
	ctx := context.Background()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewTeamRepository(db)
	future := time.Now().Add(time.Hour)

	mock.ExpectQuery(`(?s)FROM team_invitations i.*LEFT JOIN team_members invm`).
		WithArgs("tokhash").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "name", "description", "status", "deleted_at", "subsite_id",
			"role", "invite_type", "inviter_name",
			"expires_at", "inv_status", "max_uses", "used_count", "invitee_user_id", "invitee_email",
			"invm_role", "invm_status",
		}).AddRow(
			int64(11), "Team Alpha", "desc", service.TeamStatusActive, nil, nil,
			service.TeamRoleAdmin, service.TeamInviteTypeLink, "former-owner",
			future, service.TeamInviteStatusPending, 5, 0, nil, "",
			service.TeamRoleAdmin, service.TeamMemberStatusActive,
		))

	preview, err := repo.GetInvitationPreviewByTokenHash(ctx, "tokhash", 0)
	require.NoError(t, err)
	require.False(t, preview.Valid)
	require.Equal(t, "INVITATION_REVOKED", preview.InvalidReason)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAPIKeyRepository_ListAllByUserIDIncludingTeamsVsPersonalOnly(t *testing.T) {
	repo, client := newAPIKeyRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "rotation-gate@test.com")

	// Seed active, disabled, deleted, inactive-membership, and allow_member_key_creation=false teams in SQLite.
	_, err := repo.sql.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS teams (
		id INTEGER PRIMARY KEY,
		name TEXT NOT NULL DEFAULT '',
		owner_user_id INTEGER NOT NULL DEFAULT 0,
		subsite_id INTEGER NULL,
		status TEXT NOT NULL DEFAULT 'active',
		allow_member_key_creation BOOLEAN NOT NULL DEFAULT 1,
		daily_limit_usd REAL NULL,
		daily_usage_usd REAL NOT NULL DEFAULT 0,
		daily_window_start TIMESTAMP NULL,
		monthly_limit_usd REAL NULL,
		monthly_usage_usd REAL NOT NULL DEFAULT 0,
		monthly_window_start TIMESTAMP NULL,
		deleted_at TIMESTAMP NULL
	)`)
	require.NoError(t, err)
	_, err = repo.sql.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS team_members (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		team_id INTEGER NOT NULL,
		user_id INTEGER NOT NULL,
		role TEXT NOT NULL DEFAULT 'member',
		status TEXT NOT NULL DEFAULT 'active',
		quota_limit REAL NULL,
		quota_used REAL NULL,
		deleted_at TIMESTAMP NULL
	)`)
	require.NoError(t, err)
	_, err = repo.sql.ExecContext(ctx, `
		INSERT INTO teams (id, name, owner_user_id, status, allow_member_key_creation, deleted_at) VALUES
			(88, 't88', ?, 'active', 1, NULL),
			(89, 't89', ?, 'disabled', 1, NULL),
			(90, 't90', ?, 'active', 1, '2026-12-01 00:00:00'),
			(91, 't91', ?, 'active', 1, NULL),
			(92, 't92', ?, 'active', 1, NULL),
			(93, 't93', ?, 'active', 0, NULL),
			(94, 't94', ?, 'active', 0, NULL),
			(95, 't95', ?, 'active', 0, NULL)
	`, user.ID, user.ID, user.ID, user.ID, user.ID, user.ID, user.ID, user.ID)
	require.NoError(t, err)
	_, err = repo.sql.ExecContext(ctx, `
		INSERT INTO team_members (team_id, user_id, role, status, deleted_at) VALUES
			(88, ?, 'member', 'active', NULL),
			(89, ?, 'owner', 'active', NULL),
			(90, ?, 'owner', 'active', NULL),
			(91, ?, 'member', 'suspended', NULL),
			(92, ?, 'member', 'active', '2026-12-01 00:00:00'),
			(93, ?, 'member', 'active', NULL),
			(94, ?, 'admin', 'active', NULL),
			(95, ?, 'owner', 'active', NULL)
	`, user.ID, user.ID, user.ID, user.ID, user.ID, user.ID, user.ID, user.ID)
	require.NoError(t, err)

	personalKey := &service.APIKey{
		UserID: user.ID,
		Key:    "test-key-must-not-leak-personal-001",
		Name:   "personal-key",
		Status: service.StatusActive,
	}
	require.NoError(t, repo.Create(ctx, personalKey))

	makeTeamKey := func(tid int64, suffix string) *service.APIKey {
		teamID := tid
		k := &service.APIKey{
			UserID: user.ID,
			TeamID: &teamID,
			Key:    "test-key-must-not-leak-team-" + suffix,
			Name:   "team-key-" + suffix,
			Status: service.StatusActive,
		}
		require.NoError(t, repo.Create(ctx, k))
		return k
	}
	activeTeamKey := makeTeamKey(88, "active-088")
	_ = makeTeamKey(89, "disabled-089")
	_ = makeTeamKey(90, "deleted-090")
	_ = makeTeamKey(91, "suspended-mem-091")
	_ = makeTeamKey(92, "removed-mem-092")
	_ = makeTeamKey(93, "member-no-create-093")
	adminNoCreateKey := makeTeamKey(94, "admin-no-create-094")
	ownerNoCreateKey := makeTeamKey(95, "owner-no-create-095")

	// ListAllByUserID MUST preserve personal-only semantics (TeamIDIsNil).
	personalOnly, err := repo.ListAllByUserID(ctx, user.ID, service.APIKeyListFilters{Status: service.StatusActive})
	require.NoError(t, err)
	require.Len(t, personalOnly, 1)
	require.Equal(t, personalKey.ID, personalOnly[0].ID)

	// ListAllByUserIDIncludingTeams MUST return personal keys + remediable active team keys
	// (active team, active membership, and owner/admin role OR allow_member_key_creation=true),
	// excluding disabled/deleted teams, suspended/removed memberships, and regular member keys
	// in teams where allow_member_key_creation=false.
	allKeys, err := repo.ListAllByUserIDIncludingTeams(ctx, user.ID, service.APIKeyListFilters{Status: service.StatusActive})
	require.NoError(t, err)
	require.Len(t, allKeys, 4)
	ids := map[int64]bool{}
	for i := range allKeys {
		ids[allKeys[i].ID] = true
	}
	require.True(t, ids[personalKey.ID])
	require.True(t, ids[activeTeamKey.ID])
	require.True(t, ids[adminNoCreateKey.ID])
	require.True(t, ids[ownerNoCreateKey.ID])
}

func TestTeamRepository_GetWalletLedgerByRef(t *testing.T) {
	ctx := context.Background()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo, ok := NewTeamRepository(db).(service.TeamWalletReplayReader)
	require.True(t, ok)
	now := time.Now().UTC()

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, team_id, actor_user_id, action, amount::text, team_balance_after::text, user_balance_after::text, ref_id, note, created_at
		   FROM team_wallet_ledger
		  WHERE team_id = $1 AND ref_id = $2`)).
		WithArgs(int64(7), "dep-replay-1").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "team_id", "actor_user_id", "action", "amount", "team_balance_after", "user_balance_after", "ref_id", "note", "created_at",
		}).AddRow(int64(101), int64(7), int64(3), service.TeamWalletActionDeposit, "25.50000000", "125.50000000", "74.50000000", "dep-replay-1", "ok", now))

	entry, amtDec, err := repo.GetWalletLedgerByRef(ctx, 7, "dep-replay-1")
	require.NoError(t, err)
	require.NotNil(t, entry)
	require.Equal(t, int64(101), entry.ID)
	require.Equal(t, service.TeamWalletActionDeposit, entry.Action)
	require.True(t, amtDec.Equal(decimal.RequireFromString("25.5")))
	require.InDelta(t, 125.5, entry.TeamBalanceAfter, 1e-9)
	require.NotNil(t, entry.UserBalanceAfter)
	require.InDelta(t, 74.5, *entry.UserBalanceAfter, 1e-9)

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, team_id, actor_user_id, action, amount::text, team_balance_after::text, user_balance_after::text, ref_id, note, created_at
		   FROM team_wallet_ledger
		  WHERE team_id = $1 AND ref_id = $2`)).
		WithArgs(int64(7), "missing-ref").
		WillReturnError(sql.ErrNoRows)

	entry, amtDec, err = repo.GetWalletLedgerByRef(ctx, 7, "missing-ref")
	require.NoError(t, err)
	require.Nil(t, entry)
	require.True(t, amtDec.IsZero())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTeamRepo_P1_1_DepositAsyncProvisionalGuardsAndOwnerWithdrawCap(t *testing.T) {
	ctx := context.Background()

	t.Run("deposit_blocked_by_unsettled_personal_media_job", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewTeamRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, balance::text FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"status", "balance"}).AddRow(service.TeamStatusActive, "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5), int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(service.TeamRoleOwner, service.TeamMemberStatusActive))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, team_id, actor_user_id, action`)).
			WithArgs(int64(5), "dep-media").
			WillReturnRows(sqlmock.NewRows([]string{"id", "team_id", "actor_user_id", "action", "amount", "team_balance_after", "user_balance_after", "ref_id", "note", "created_at"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text, status, balance_disabled FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"balance", "status", "balance_disabled"}).AddRow("50.00000000", service.StatusActive, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s.*s\.user_id = \$1.*s\.team_id IS NULL`).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow("0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM media_billing_jobs j`)).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}).AddRow(1))
		mock.ExpectRollback()

		_, err = repo.DepositToTeamAtomic(ctx, 5, 11, decimal.NewFromInt(10), "dep-media", "")
		require.ErrorIs(t, err, service.ErrTeamUnsettledPersonalBilling)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("deposit_blocked_by_provisional_zero_conf_deposit", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewTeamRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, balance::text FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"status", "balance"}).AddRow(service.TeamStatusActive, "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(5), int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(service.TeamRoleOwner, service.TeamMemberStatusActive))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, team_id, actor_user_id, action`)).
			WithArgs(int64(5), "dep-prov").
			WillReturnRows(sqlmock.NewRows([]string{"id", "team_id", "actor_user_id", "action", "amount", "team_balance_after", "user_balance_after", "ref_id", "note", "created_at"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text, status, balance_disabled FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"balance", "status", "balance_disabled"}).AddRow("50.00000000", service.StatusActive, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s.*s\.user_id = \$1.*s\.team_id IS NULL`).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow("0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM media_billing_jobs j`)).
			WithArgs(int64(11)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`FROM gemini_cached_contents c`)).
			WithArgs(int64(11)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`FROM batch_image_jobs`)).
			WithArgs(int64(11)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`FROM deposit_transactions d`)).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}).AddRow(1))
		mock.ExpectRollback()

		_, err = repo.DepositToTeamAtomic(ctx, 5, 11, decimal.NewFromInt(10), "dep-prov", "")
		require.ErrorIs(t, err, service.ErrTeamProvisionalDepositPending)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("withdraw_and_dissolve_capped_by_owner_net_deposits_blocking_admin_launder", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewTeamRepository(db)

		// Withdraw 25 when team.balance=100 (10 from owner, 90 from admin) -> ErrTeamInsufficientBalance
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock($1::bigint)`)).
			WithArgs(teamBalanceWithdrawLockKey(5)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT owner_user_id, balance::text`)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"owner_user_id", "balance"}).AddRow(int64(11), "100.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, team_id, actor_user_id, action`)).
			WithArgs(int64(5), "wd-launder").
			WillReturnRows(sqlmock.NewRows([]string{"id", "team_id", "actor_user_id", "action", "amount", "team_balance_after", "user_balance_after", "ref_id", "note", "created_at"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM batch_image_jobs`)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(`(?s)NOT LIKE 'pg-direct-hold:%'.*FROM billing_balance_settlements AS s`).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)WITH last_zero AS.*FROM team_wallet_ledger`).
			WithArgs(int64(5), int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow("10.00000000"))
		mock.ExpectRollback()

		_, err = repo.WithdrawFromTeamAtomic(ctx, 5, 11, decimal.NewFromInt(25), "wd-launder", "")
		require.ErrorIs(t, err, service.ErrTeamInsufficientBalance)
		require.NoError(t, mock.ExpectationsWereMet())

		// Dissolve when ownerCap=10 < team.balance=100 -> ErrTeamNonOwnerBalanceRemaining
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock($1::bigint)`)).
			WithArgs(teamBalanceWithdrawLockKey(5)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT owner_user_id, balance::text, frozen_balance::text`)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"owner_user_id", "balance", "frozen_balance"}).AddRow(int64(11), "100.00000000", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM billing_balance_settlements`)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM media_billing_jobs`)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM gemini_cached_contents`)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM batch_image_jobs`)).
			WithArgs(int64(5)).
			WillReturnRows(sqlmock.NewRows([]string{"1"}))
		mock.ExpectQuery(`(?s)WITH last_zero AS.*FROM team_wallet_ledger`).
			WithArgs(int64(5), int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow("10.00000000"))
		mock.ExpectRollback()

		_, err = repo.DissolveTeamAtomic(ctx, 5, 11, "dissolve:5:launder", nil)
		require.ErrorIs(t, err, service.ErrTeamNonOwnerBalanceRemaining)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
