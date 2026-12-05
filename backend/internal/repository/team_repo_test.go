//go:build unit

package repository

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestMigration373_TeamsCoreTables_ValidModeAndLockTimeout(t *testing.T) {
	raw, err := migrations.FS.ReadFile("373_teams_core_tables.sql")
	require.NoError(t, err)
	content := string(raw)

	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	require.NotEmpty(t, lines)
	require.Equal(t, "SET LOCAL lock_timeout = '5s';", strings.TrimSpace(lines[0]))

	nonTx, err := validateMigrationExecutionMode("373_teams_core_tables.sql", content)
	require.NoError(t, err)
	require.False(t, nonTx)

	require.NotContains(t, strings.ToLower(content), "api_keys.")
	require.NotContains(t, strings.ToLower(content), "alter table api_keys")
	require.Contains(t, content, "trg_teams_subsite_id_immutable")
	require.Contains(t, content, "CREATE TABLE IF NOT EXISTS teams")
	require.Contains(t, content, "CREATE TABLE IF NOT EXISTS team_members")
	require.Contains(t, content, "CREATE TABLE IF NOT EXISTS team_invitations")
	require.Contains(t, content, "CREATE TABLE IF NOT EXISTS team_wallet_ledger")
	require.Contains(t, content, "CREATE TABLE IF NOT EXISTS team_usage_daily")
}

func TestTeamRepo_CreateTeamAtomic_CopiesCreatorSubsiteAndEnforcesCap(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewTeamRepository(db)
	ctx := context.Background()
	now := time.Now().UTC()

	// 1. Success with subsite_id = 9
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, subsite_id FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
		WithArgs(int64(11)).
		WillReturnRows(sqlmock.NewRows([]string{"status", "subsite_id"}).AddRow(service.StatusActive, int64(9)))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT COUNT(*) FROM teams WHERE owner_user_id = $1 AND deleted_at IS NULL`)).
		WithArgs(int64(11)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO teams`)).
		WithArgs("Alpha", "Core team", int64(11), sql.NullInt64{Int64: 9, Valid: true}, service.TeamStatusActive, 20, 50, true, nil, nil).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "name", "description", "owner_user_id", "subsite_id", "status",
			"balance", "frozen_balance", "max_members", "max_api_keys", "allow_member_key_creation",
			"daily_limit_usd", "daily_usage_usd", "daily_window_start",
			"monthly_limit_usd", "monthly_usage_usd", "monthly_window_start",
			"created_at", "updated_at", "deleted_at",
		}).AddRow(
			int64(101), "Alpha", "Core team", int64(11), int64(9), service.TeamStatusActive,
			0.0, 0.0, 20, 50, true,
			nil, 0.0, nil,
			nil, 0.0, nil,
			now, now, nil,
		))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO team_members`)).
		WithArgs(int64(101), int64(11), service.TeamRoleOwner, service.TeamMemberStatusActive).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "team_id", "user_id", "role", "status", "quota_limit", "quota_used", "joined_at", "created_at", "updated_at",
		}).AddRow(int64(201), int64(101), int64(11), service.TeamRoleOwner, service.TeamMemberStatusActive, 0.0, 0.0, now, now, now))
	mock.ExpectCommit()

	team, member, err := repo.CreateTeamAtomic(ctx, service.TeamCreateInput{
		OwnerUserID:            11,
		Name:                   "Alpha",
		Description:            "Core team",
		MaxMembers:             20,
		MaxAPIKeys:             50,
		AllowMemberKeyCreation: true,
		MaxOwnedTeams:          10,
	})
	require.NoError(t, err)
	require.NotNil(t, team.SubsiteID)
	require.Equal(t, int64(9), *team.SubsiteID)
	require.Equal(t, service.TeamRoleOwner, member.Role)
	require.NoError(t, mock.ExpectationsWereMet())

	// 2. Cap reached
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, subsite_id FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
		WithArgs(int64(11)).
		WillReturnRows(sqlmock.NewRows([]string{"status", "subsite_id"}).AddRow(service.StatusActive, nil))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT COUNT(*) FROM teams WHERE owner_user_id = $1 AND deleted_at IS NULL`)).
		WithArgs(int64(11)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(10))
	mock.ExpectRollback()

	_, _, err = repo.CreateTeamAtomic(ctx, service.TeamCreateInput{
		OwnerUserID:   11,
		Name:          "Overflow",
		MaxMembers:    20,
		MaxAPIKeys:    50,
		MaxOwnedTeams: 10,
	})
	require.ErrorIs(t, err, service.ErrTeamLimitReached)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTeamRepo_DepositToTeamAtomic_TransfersAndIdempotentReplay(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewTeamRepository(db)
	ctx := context.Background()
	now := time.Now().UTC()

	// 1. Fresh deposit
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, balance::text FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
		WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"status", "balance"}).AddRow(service.TeamStatusActive, "10.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
		WithArgs(int64(5), int64(22)).
		WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(service.TeamRoleAdmin, service.TeamMemberStatusActive))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, team_id, actor_user_id, action, amount::text, team_balance_after::text, user_balance_after::text, ref_id, note, created_at`)).
		WithArgs(int64(5), "ref-dep-1").
		WillReturnRows(sqlmock.NewRows([]string{"id", "team_id", "actor_user_id", "action", "amount", "team_balance_after", "user_balance_after", "ref_id", "note", "created_at"}))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text, status, balance_disabled FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
		WithArgs(int64(22)).
		WillReturnRows(sqlmock.NewRows([]string{"balance", "status", "balance_disabled"}).AddRow("50.00000000", service.StatusActive, false))
	mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s.*s\.user_id = \$1.*s\.team_id IS NULL.*s\.status IN \(0, 1, 2, 3\)`).
		WithArgs(int64(22)).
		WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow("5.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`FROM media_billing_jobs j`)).
		WithArgs(int64(22)).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(regexp.QuoteMeta(`FROM gemini_cached_contents c`)).
		WithArgs(int64(22)).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(regexp.QuoteMeta(`FROM batch_image_jobs`)).
		WithArgs(int64(22)).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(regexp.QuoteMeta(`FROM deposit_transactions d`)).
		WithArgs(int64(22)).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(regexp.QuoteMeta(`UPDATE users`)).
		WithArgs("25.00000000", int64(22)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("25.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`UPDATE teams`)).
		WithArgs("25.00000000", int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("35.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO team_wallet_ledger`)).
		WithArgs(int64(5), int64(22), service.TeamWalletActionDeposit, "25.00000000", "35.00000000", "25.00000000", "ref-dep-1", "top up").
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(900), now))
	mock.ExpectCommit()

	res, err := repo.DepositToTeamAtomic(ctx, 5, 22, decimal.NewFromInt(25), "ref-dep-1", "top up")
	require.NoError(t, err)
	require.False(t, res.IdempotentReplay)
	require.InDelta(t, 35.0, res.TeamBalance, 1e-6)
	require.InDelta(t, 25.0, res.UserBalance, 1e-6)
	require.InDelta(t, -25.0, res.UserBalanceDelta, 1e-6)
	require.NoError(t, mock.ExpectationsWereMet())

	// 2. Idempotent replay with identical ref_id and amount
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT status, balance::text FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
		WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"status", "balance"}).AddRow(service.TeamStatusActive, "35.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
		WithArgs(int64(5), int64(22)).
		WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(service.TeamRoleAdmin, service.TeamMemberStatusActive))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, team_id, actor_user_id, action, amount::text, team_balance_after::text, user_balance_after::text, ref_id, note, created_at`)).
		WithArgs(int64(5), "ref-dep-1").
		WillReturnRows(sqlmock.NewRows([]string{"id", "team_id", "actor_user_id", "action", "amount", "team_balance_after", "user_balance_after", "ref_id", "note", "created_at"}).
			AddRow(int64(900), int64(5), int64(22), service.TeamWalletActionDeposit, "25.00000000", "35.00000000", "25.00000000", "ref-dep-1", "top up", now))
	mock.ExpectRollback()

	replay, err := repo.DepositToTeamAtomic(ctx, 5, 22, decimal.NewFromInt(25), "ref-dep-1", "top up")
	require.NoError(t, err)
	require.True(t, replay.IdempotentReplay)
	require.Equal(t, float64(0), replay.UserBalanceDelta)
	require.InDelta(t, 35.0, replay.TeamBalance, 1e-6)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTeamRepo_WithdrawFromTeamAtomic_RespectsUnsettledWithoutDoubleDeductingFrozen(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	mock.MatchExpectationsInOrder(true)

	repo := NewTeamRepository(db)
	ctx := context.Background()
	now := time.Now().UTC()

	// 1. teams.balance is already net of frozen_balance, so withdrawing 20 from balance=30
	// with 0 unsettled settlements MUST succeed (no frozen_balance double-deduction).
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock($1::bigint)`)).
		WithArgs(teamBalanceWithdrawLockKey(5)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT owner_user_id, balance::text`)).
		WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"owner_user_id", "balance"}).AddRow(int64(11), "30.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, team_id, actor_user_id, action`)).
		WithArgs(int64(5), "ref-wd-1").
		WillReturnRows(sqlmock.NewRows([]string{"id", "team_id", "actor_user_id", "action", "amount", "team_balance_after", "user_balance_after", "ref_id", "note", "created_at"}))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM batch_image_jobs`)).
		WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"1"}))
	mock.ExpectQuery(`(?s)NOT LIKE 'pg-direct-hold:%'.*FROM billing_balance_settlements AS s.*s\.status IN \(0, 1, 2, 3\)`).
		WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)WITH last_zero AS.*FROM team_wallet_ledger`).
		WithArgs(int64(5), int64(11)).
		WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow("30.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT status FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
		WithArgs(int64(11)).
		WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow(service.StatusActive))
	mock.ExpectQuery(regexp.QuoteMeta(`UPDATE teams`)).
		WithArgs("20.00000000", int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("10.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`UPDATE users`)).
		WithArgs("20.00000000", int64(11)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("120.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO team_wallet_ledger`)).
		WithArgs(int64(5), int64(11), service.TeamWalletActionWithdraw, "-20.00000000", "10.00000000", "120.00000000", "ref-wd-1", "").
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(901), now))
	mock.ExpectCommit()

	wdRes, err := repo.WithdrawFromTeamAtomic(ctx, 5, 11, decimal.NewFromInt(20), "ref-wd-1", "")
	require.NoError(t, err)
	require.InDelta(t, 10.0, wdRes.TeamBalance, 1e-6)
	require.InDelta(t, 120.0, wdRes.UserBalance, 1e-6)
	require.NoError(t, mock.ExpectationsWereMet())

	// 2. Unsettled team settlements (holds/deferred debits) reduce withdrawable balance.
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock($1::bigint)`)).
		WithArgs(teamBalanceWithdrawLockKey(5)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT owner_user_id, balance::text`)).
		WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"owner_user_id", "balance"}).AddRow(int64(11), "30.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, team_id, actor_user_id, action`)).
		WithArgs(int64(5), "ref-wd-2").
		WillReturnRows(sqlmock.NewRows([]string{"id", "team_id", "actor_user_id", "action", "amount", "team_balance_after", "user_balance_after", "ref_id", "note", "created_at"}))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM batch_image_jobs`)).
		WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"1"}))
	mock.ExpectQuery(`(?s)NOT LIKE 'pg-direct-hold:%'.*FROM billing_balance_settlements AS s.*s\.status IN \(0, 1, 2, 3\)`).
		WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow("15.00000000"))
	mock.ExpectRollback()

	_, err = repo.WithdrawFromTeamAtomic(ctx, 5, 11, decimal.NewFromInt(20), "ref-wd-2", "")
	require.ErrorIs(t, err, service.ErrTeamInsufficientBalance)
	require.NoError(t, mock.ExpectationsWereMet())

	// 3. Active refundable team batch-image job blocks withdrawal so restored holds stay withdrawable.
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock($1::bigint)`)).
		WithArgs(teamBalanceWithdrawLockKey(5)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT owner_user_id, balance::text`)).
		WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"owner_user_id", "balance"}).AddRow(int64(11), "20.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, team_id, actor_user_id, action`)).
		WithArgs(int64(5), "ref-wd-3").
		WillReturnRows(sqlmock.NewRows([]string{"id", "team_id", "actor_user_id", "action", "amount", "team_balance_after", "user_balance_after", "ref_id", "note", "created_at"}))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM batch_image_jobs`)).
		WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"1"}).AddRow(1))
	mock.ExpectRollback()

	_, err = repo.WithdrawFromTeamAtomic(ctx, 5, 11, decimal.NewFromInt(20), "ref-wd-3", "")
	require.ErrorIs(t, err, service.ErrTeamFrozenBalanceNonZero)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTeamRepo_DissolveTeamAtomic_ChecksFrozenAndRefundsOwner(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewTeamRepository(db)
	ctx := context.Background()

	// 1. Non-zero frozen_balance blocked
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock($1::bigint)`)).
		WithArgs(teamBalanceWithdrawLockKey(8)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT owner_user_id, balance::text, frozen_balance::text`)).
		WithArgs(int64(8)).
		WillReturnRows(sqlmock.NewRows([]string{"owner_user_id", "balance", "frozen_balance"}).AddRow(int64(11), "15.00000000", "2.50000000"))
	mock.ExpectRollback()

	_, err = repo.DissolveTeamAtomic(ctx, 8, 11, "dissolve:8:abc", nil)
	require.ErrorIs(t, err, service.ErrTeamFrozenBalanceNonZero)
	require.NoError(t, mock.ExpectationsWereMet())

	// 2. Zero frozen_balance and no unsettled billing refunds remaining balance + invokes txHook
	hookCalled := false
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock($1::bigint)`)).
		WithArgs(teamBalanceWithdrawLockKey(8)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT owner_user_id, balance::text, frozen_balance::text`)).
		WithArgs(int64(8)).
		WillReturnRows(sqlmock.NewRows([]string{"owner_user_id", "balance", "frozen_balance"}).AddRow(int64(11), "15.00000000", "0.00000000"))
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
	mock.ExpectQuery(`(?s)WITH last_zero AS.*FROM team_wallet_ledger`).
		WithArgs(int64(8), int64(11)).
		WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow("15.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
		WithArgs(int64(11)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(11)))
	mock.ExpectQuery(regexp.QuoteMeta(`UPDATE users`)).
		WithArgs("15.00000000", int64(11)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("115.00000000"))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO team_wallet_ledger`)).
		WithArgs(int64(8), int64(11), service.TeamWalletActionWithdraw, "-15.00000000", "0.00000000", "115.00000000", "dissolve:8:abc", "team dissolved refund").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE teams`)).
		WithArgs(service.TeamStatusDisabled, int64(8)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_members`)).
		WithArgs(service.TeamMemberStatusRemoved, int64(8)).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_invitations`)).
		WithArgs(service.TeamInviteStatusRevoked, int64(8), service.TeamInviteStatusPending).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	res, err := repo.DissolveTeamAtomic(ctx, 8, 11, "dissolve:8:abc", func(_ context.Context, _ *sql.Tx) error {
		hookCalled = true
		return nil
	})
	require.NoError(t, err)
	require.True(t, hookCalled)
	require.InDelta(t, 15.0, res.RefundedAmount, 1e-6)
	require.InDelta(t, 115.0, res.OwnerBalance, 1e-6)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTeamRepo_TransferOwnershipAtomic_DemotesFirstAndChecksSubsite(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewTeamRepository(db)
	ctx := context.Background()
	now := time.Now().UTC()

	// Subsite mismatch rejected
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock($1::bigint)`)).
		WithArgs(teamBalanceWithdrawLockKey(3)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT `)).
		WithArgs(int64(3)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "name", "description", "owner_user_id", "subsite_id", "status",
			"balance", "frozen_balance", "max_members", "max_api_keys", "allow_member_key_creation",
			"daily_limit_usd", "daily_usage_usd", "daily_window_start",
			"monthly_limit_usd", "monthly_usage_usd", "monthly_window_start",
			"created_at", "updated_at", "deleted_at",
		}).AddRow(
			int64(3), "SubTeam", "", int64(10), int64(4), service.TeamStatusActive,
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
		WillReturnRows(sqlmock.NewRows([]string{"status", "subsite_id"}).AddRow(service.StatusActive, int64(99)))
	mock.ExpectRollback()

	_, err = repo.TransferOwnershipAtomic(ctx, 3, 10, 20)
	require.ErrorIs(t, err, service.ErrTeamSubsiteMismatch)
	require.NoError(t, mock.ExpectationsWereMet())

	// Matching subsite demotes current owner before promoting target and revokes demoted owner's pending admin invites
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock($1::bigint)`)).
		WithArgs(teamBalanceWithdrawLockKey(3)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT `)).
		WithArgs(int64(3)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "name", "description", "owner_user_id", "subsite_id", "status",
			"balance", "frozen_balance", "max_members", "max_api_keys", "allow_member_key_creation",
			"daily_limit_usd", "daily_usage_usd", "daily_window_start",
			"monthly_limit_usd", "monthly_usage_usd", "monthly_window_start",
			"created_at", "updated_at", "deleted_at",
		}).AddRow(
			int64(3), "SubTeam", "", int64(10), int64(4), service.TeamStatusActive,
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
		WillReturnRows(sqlmock.NewRows([]string{"status", "subsite_id"}).AddRow(service.StatusActive, int64(4)))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT COUNT(*) FROM teams WHERE owner_user_id = $1 AND deleted_at IS NULL`)).
		WithArgs(int64(20)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_members SET role = $1, updated_at = NOW() WHERE id = $2`)).
		WithArgs(service.TeamRoleAdmin, int64(51)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_invitations`)).
		WithArgs(service.TeamInviteStatusRevoked, int64(3), int64(10), service.TeamRoleAdmin, service.TeamInviteStatusPending).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_members SET role = $1, updated_at = NOW() WHERE id = $2`)).
		WithArgs(service.TeamRoleOwner, int64(52)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`UPDATE teams SET owner_user_id = $1, updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL RETURNING`)).
		WithArgs(int64(20), int64(3)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "name", "description", "owner_user_id", "subsite_id", "status",
			"balance", "frozen_balance", "max_members", "max_api_keys", "allow_member_key_creation",
			"daily_limit_usd", "daily_usage_usd", "daily_window_start",
			"monthly_limit_usd", "monthly_usage_usd", "monthly_window_start",
			"created_at", "updated_at", "deleted_at",
		}).AddRow(
			int64(3), "SubTeam", "", int64(20), int64(4), service.TeamStatusActive,
			0.0, 0.0, 20, 50, true, nil, 0.0, nil, nil, 0.0, nil, now, now, nil,
		))
	mock.ExpectCommit()

	updated, err := repo.TransferOwnershipAtomic(ctx, 3, 10, 20)
	require.NoError(t, err)
	require.Equal(t, int64(20), updated.OwnerUserID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTeamRepo_AcceptInvitationByTokenHashAtomic_SuccessAndMemberCap(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewTeamRepository(db)
	ctx := context.Background()
	now := time.Now().UTC()
	future := now.Add(24 * time.Hour)

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT team_id FROM team_invitations WHERE token_hash = $1`)).
		WithArgs("hash-abc").
		WillReturnRows(sqlmock.NewRows([]string{"team_id"}).AddRow(int64(5)))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT `)).
		WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "name", "description", "owner_user_id", "subsite_id", "status",
			"balance", "frozen_balance", "max_members", "max_api_keys", "allow_member_key_creation",
			"daily_limit_usd", "daily_usage_usd", "daily_window_start",
			"monthly_limit_usd", "monthly_usage_usd", "monthly_window_start",
			"created_at", "updated_at", "deleted_at",
		}).AddRow(
			int64(5), "TeamA", "", int64(11), nil, service.TeamStatusActive,
			0.0, 0.0, 2, 50, true, nil, 0.0, nil, nil, 0.0, nil, now, now, nil,
		))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, team_id, inviter_user_id, invitee_user_id, invitee_email`)).
		WithArgs("hash-abc").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "team_id", "inviter_user_id", "invitee_user_id", "invitee_email",
			"invite_type", "role", "max_uses", "used_count", "status", "expires_at",
		}).AddRow(int64(77), int64(5), int64(11), nil, "", service.TeamInviteTypeLink, service.TeamRoleMember, 5, 1, service.TeamInviteStatusPending, future))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT role, status FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR SHARE`)).
		WithArgs(int64(5), int64(11)).
		WillReturnRows(sqlmock.NewRows([]string{"role", "status"}).AddRow(service.TeamRoleOwner, service.TeamMemberStatusActive))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
		WithArgs(int64(5), int64(33)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT email, username, status, subsite_id FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
		WithArgs(int64(33)).
		WillReturnRows(sqlmock.NewRows([]string{"email", "username", "status", "subsite_id"}).AddRow("u33@example.com", "u33", service.StatusActive, nil))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT COUNT(*) FROM team_members WHERE team_id = $1 AND status = $2 AND deleted_at IS NULL`)).
		WithArgs(int64(5), service.TeamMemberStatusActive).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	mock.ExpectRollback()

	_, err = repo.AcceptInvitationByTokenHashAtomic(ctx, "hash-abc", 33)
	require.ErrorIs(t, err, service.ErrTeamMemberLimitReached)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTeamRepo_GetTeamUsageSummary_Scoping(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewTeamRepository(db)
	ctx := context.Background()
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	uid := int64(44)

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT d.user_id`)).
		WithArgs(int64(5), "2026-11-01", "2026-11-30", int64(44)).
		WillReturnRows(sqlmock.NewRows([]string{
			"user_id", "username", "email", "role", "status",
			"requests", "input_tokens", "output_tokens", "cache_tokens", "total_cost", "actual_cost",
		}).AddRow(int64(44), "bob", "bob@example.com", service.TeamRoleMember, service.TeamMemberStatusActive,
			int64(12), int64(1000), int64(500), int64(100), 1.5, 1.25))

	summary, err := repo.GetTeamUsageSummary(ctx, 5, start, end, &uid)
	require.NoError(t, err)
	require.Equal(t, int64(12), summary.Requests)
	require.InDelta(t, 1.25, summary.ActualCost, 1e-6)
	require.Len(t, summary.Members, 1)
	require.Equal(t, int64(44), summary.Members[0].UserID)
	require.NoError(t, mock.ExpectationsWereMet())
}
