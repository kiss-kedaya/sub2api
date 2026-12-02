//go:build unit

package repository

import (
	"context"
	"database/sql"
	"regexp"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestSubsiteRepo_P0_1_RevokeUnusedRedeemCode_TypeAndSourceRefWhitelist(t *testing.T) {
	ctx := context.Background()

	t.Run("rejects subsite_bonus code via type=balance filter", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
		require.True(t, ok)

		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT value::text, COALESCE\(source_ref, ''\) FROM redeem_codes\s+WHERE id = \$1 AND subsite_id = \$2 AND type = 'balance' AND status = 'unused'\s+FOR UPDATE`).
			WithArgs(int64(801), int64(7)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectRollback()

		_, _, err = repo.RevokeUnusedSubsiteRedeemCodeWithTargetAtomic(ctx, 7, 50, 801, "rev:bonus-801")
		require.ErrorIs(t, err, service.ErrRedeemCodeNotFound)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rejects unknown, empty, bonus, wrong-subsite, and substring-injected source_ref without balance fallback", func(t *testing.T) {
		badSourceRefs := []string{
			"",
			"   ",
			"subsite:7:bonus:batch-1",
			"subsite:8:fund:balance:ref-1",
			"subsite:7:fund:unknown:ref-1",
			"evil:subsite:7:fund:balance:ref-1",
			"subsite:7:bonus:foo:fund:commission:bar",
			"subsite:7:fund:balance:",
			"subsite:7:fund:commission:   ",
		}
		for _, badRef := range badSourceRefs {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
			require.True(t, ok)

			mock.ExpectBegin()
			mock.ExpectQuery(`(?s)SELECT value::text, COALESCE\(source_ref, ''\) FROM redeem_codes\s+WHERE id = \$1 AND subsite_id = \$2 AND type = 'balance' AND status = 'unused'\s+FOR UPDATE`).
				WithArgs(int64(802), int64(7)).
				WillReturnRows(sqlmock.NewRows([]string{"value", "source_ref"}).AddRow("50.00000000", badRef))
			mock.ExpectRollback()

			refunded, target, err := repo.RevokeUnusedSubsiteRedeemCodeWithTargetAtomic(ctx, 7, 50, 802, "rev:bad")
			require.Error(t, err, "source_ref %q must be rejected", badRef)
			require.True(t, refunded.IsZero())
			require.Empty(t, target)
			require.NoError(t, mock.ExpectationsWereMet())
			_ = db.Close()
		}
	})

	t.Run("rejects caller target mismatch against authoritative source_ref", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewSubsiteRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT value::text, COALESCE\(source_ref, ''\) FROM redeem_codes\s+WHERE id = \$1 AND subsite_id = \$2 AND type = 'balance' AND status = 'unused'\s+FOR UPDATE`).
			WithArgs(int64(803), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"value", "source_ref"}).AddRow("25.00000000", "subsite:7:fund:commission:issue-803"))
		mock.ExpectRollback()

		refunded, err := repo.RevokeUnusedSubsiteRedeemCodeAtomic(ctx, 7, 50, 803, "balance", "rev:mismatch")
		require.Error(t, err)
		require.True(t, refunded.IsZero())
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("revokes balance-funded code atomically and returns actual balance target", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
		require.True(t, ok)

		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT value::text, COALESCE\(source_ref, ''\) FROM redeem_codes\s+WHERE id = \$1 AND subsite_id = \$2 AND type = 'balance' AND status = 'unused'\s+FOR UPDATE`).
			WithArgs(int64(804), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"value", "source_ref"}).AddRow("15.50000000", "subsite:7:fund:balance:issue-804"))
		mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM redeem_codes WHERE id = $1 AND subsite_id = $2 AND type = 'balance' AND status = 'unused'`)).
			WithArgs(int64(804), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE users SET balance = balance + $1, updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL`)).
			WithArgs("15.50000000", int64(50)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
			WithArgs(int64(7), service.SubsiteLedgerSourceRedeemCodeRevoke, "rev:bal-804", int64(50), "15.50000000", service.SubsiteLedgerStatusSettled, "revoke unused code #804").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		refunded, target, err := repo.RevokeUnusedSubsiteRedeemCodeWithTargetAtomic(ctx, 7, 50, 804, "rev:bal-804")
		require.NoError(t, err)
		require.Equal(t, "balance", target)
		require.True(t, refunded.Equal(decimal.RequireFromString("15.5")))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetSubsiteRedeemCodeFundingSource enforces type=balance and strict prefix whitelist", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewSubsiteRepository(db)

		// Bonus code -> not matched due to AND type = 'balance'
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT COALESCE(source_ref, '') FROM redeem_codes WHERE id = $1 AND subsite_id = $2 AND type = 'balance'`)).
			WithArgs(int64(901), int64(7)).
			WillReturnError(sql.ErrNoRows)
		src, err := repo.GetSubsiteRedeemCodeFundingSource(ctx, 7, 901)
		require.ErrorIs(t, err, service.ErrRedeemCodeNotFound)
		require.Empty(t, src)

		// Unknown / empty source_ref -> rejected (never defaults to "balance")
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT COALESCE(source_ref, '') FROM redeem_codes WHERE id = $1 AND subsite_id = $2 AND type = 'balance'`)).
			WithArgs(int64(902), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"source_ref"}).AddRow(""))
		src, err = repo.GetSubsiteRedeemCodeFundingSource(ctx, 7, 902)
		require.Error(t, err)
		require.Empty(t, src)

		// Valid commission prefix
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT COALESCE(source_ref, '') FROM redeem_codes WHERE id = $1 AND subsite_id = $2 AND type = 'balance'`)).
			WithArgs(int64(903), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"source_ref"}).AddRow("subsite:7:fund:commission:ref-903"))
		src, err = repo.GetSubsiteRedeemCodeFundingSource(ctx, 7, 903)
		require.NoError(t, err)
		require.Equal(t, "commission", src)

		// Valid balance prefix
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT COALESCE(source_ref, '') FROM redeem_codes WHERE id = $1 AND subsite_id = $2 AND type = 'balance'`)).
			WithArgs(int64(904), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"source_ref"}).AddRow("subsite:7:fund:balance:ref-904"))
		src, err = repo.GetSubsiteRedeemCodeFundingSource(ctx, 7, 904)
		require.NoError(t, err)
		require.Equal(t, "balance", src)

		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestUsageBilling_P0_5_CollectedAmountTracking(t *testing.T) {
	ctx := context.Background()

	t.Run("personal full balance collects full amount", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectBegin()
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		mock.ExpectQuery(conditionalBalanceDeductSQL).
			WithArgs(10.0, int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(90.0))
		mock.ExpectCommit()

		res := &service.UsageBillingApplyResult{Applied: true}
		err = (&usageBillingRepository{}).applyUsageBillingEffects(ctx, tx, &service.UsageBillingCommand{
			UserID:      42,
			BalanceCost: 10.0,
		}, res)
		require.NoError(t, err)
		require.NotNil(t, res.CollectedAmount)
		require.InDelta(t, 10.0, *res.CollectedAmount, 1e-9)
		require.False(t, res.BalanceOverdrafted)
		require.NoError(t, tx.Commit())
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("personal partial overdraft collects only positive pre-balance", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectBegin()
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		mock.ExpectQuery(conditionalBalanceDeductSQL).
			WithArgs(100.0, int64(42)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(overdraftBalanceDeductSQL).
			WithArgs(100.0, int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(-97.5))
		mock.ExpectCommit()

		res := &service.UsageBillingApplyResult{Applied: true}
		err = (&usageBillingRepository{}).applyUsageBillingEffects(ctx, tx, &service.UsageBillingCommand{
			UserID:      42,
			BalanceCost: 100.0,
		}, res)
		require.NoError(t, err)
		require.True(t, res.BalanceOverdrafted)
		require.NotNil(t, res.CollectedAmount)
		require.InDelta(t, 2.5, *res.CollectedAmount, 1e-9)
		require.NoError(t, tx.Commit())
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("personal already-negative balance collects zero", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectBegin()
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		mock.ExpectQuery(conditionalBalanceDeductSQL).
			WithArgs(100.0, int64(42)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(overdraftBalanceDeductSQL).
			WithArgs(100.0, int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(-105.0))
		mock.ExpectCommit()

		res := &service.UsageBillingApplyResult{Applied: true}
		err = (&usageBillingRepository{}).applyUsageBillingEffects(ctx, tx, &service.UsageBillingCommand{
			UserID:      42,
			BalanceCost: 100.0,
		}, res)
		require.NoError(t, err)
		require.True(t, res.BalanceOverdrafted)
		require.NotNil(t, res.CollectedAmount)
		require.InDelta(t, 0.0, *res.CollectedAmount, 1e-9)
		require.NoError(t, tx.Commit())
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestUsageBillingTeam_P0_5_DissolvedTeamFallsBackToOwnerBalance(t *testing.T) {
	ctx := context.Background()

	t.Run("dissolved team atomically charges owner personal balance and tracks CollectedAmount", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectBegin()
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		// Team was soft-deleted while request was in flight.
		mock.ExpectQuery(regexp.QuoteMeta("UPDATE teams")).
			WithArgs(12.0, int64(55)).
			WillReturnError(sql.ErrNoRows)
		// Fallback lookup ignores deleted_at to locate owner_user_id.
		mock.ExpectQuery(`(?s)SELECT owner_user_id\s+FROM teams\s+WHERE id = \$1`).
			WithArgs(int64(55)).
			WillReturnRows(sqlmock.NewRows([]string{"owner_user_id"}).AddRow(int64(777)))
		// Atomic charge against owner personal balance (sufficient).
		mock.ExpectQuery(conditionalBalanceDeductSQL).
			WithArgs(12.0, int64(777)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(38.0))
		mock.ExpectCommit()

		teamID := int64(55)
		res := &service.UsageBillingApplyResult{Applied: true}
		err = (&usageBillingRepository{}).applyUsageBillingEffects(ctx, tx, &service.UsageBillingCommand{
			UserID:      202,
			TeamID:      &teamID,
			BalanceCost: 12.0,
		}, res)
		require.NoError(t, err)
		require.Equal(t, int64(777), res.FallbackChargedUserID)
		require.NotNil(t, res.NewBalance)
		require.InDelta(t, 38.0, *res.NewBalance, 1e-9)
		require.False(t, res.BalanceOverdrafted)
		require.NotNil(t, res.CollectedAmount)
		require.InDelta(t, 12.0, *res.CollectedAmount, 1e-9)
		require.NoError(t, tx.Commit())
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("dissolved team owner overdraft caps CollectedAmount to positive pre-balance", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectBegin()
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		mock.ExpectQuery(regexp.QuoteMeta("UPDATE teams")).
			WithArgs(12.0, int64(56)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)SELECT owner_user_id\s+FROM teams\s+WHERE id = \$1`).
			WithArgs(int64(56)).
			WillReturnRows(sqlmock.NewRows([]string{"owner_user_id"}).AddRow(int64(778)))
		mock.ExpectQuery(conditionalBalanceDeductSQL).
			WithArgs(12.0, int64(778)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(overdraftBalanceDeductSQL).
			WithArgs(12.0, int64(778)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(-9.0))
		mock.ExpectCommit()

		teamID := int64(56)
		res := &service.UsageBillingApplyResult{Applied: true}
		err = (&usageBillingRepository{}).applyUsageBillingEffects(ctx, tx, &service.UsageBillingCommand{
			UserID:      202,
			TeamID:      &teamID,
			BalanceCost: 12.0,
		}, res)
		require.NoError(t, err)
		require.Equal(t, int64(778), res.FallbackChargedUserID)
		require.True(t, res.BalanceOverdrafted)
		require.NotNil(t, res.CollectedAmount)
		require.InDelta(t, 3.0, *res.CollectedAmount, 1e-9)
		require.NoError(t, tx.Commit())
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("nonexistent team still returns ErrTeamNotFound", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectBegin()
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		mock.ExpectQuery(regexp.QuoteMeta("UPDATE teams")).
			WithArgs(12.0, int64(999)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)SELECT owner_user_id\s+FROM teams\s+WHERE id = \$1`).
			WithArgs(int64(999)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectRollback()

		teamID := int64(999)
		err = (&usageBillingRepository{}).applyUsageBillingEffects(ctx, tx, &service.UsageBillingCommand{
			UserID:      202,
			TeamID:      &teamID,
			BalanceCost: 12.0,
		}, &service.UsageBillingApplyResult{Applied: true})
		require.ErrorIs(t, err, service.ErrTeamNotFound)
		require.NoError(t, tx.Rollback())
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepo_P0_1_DetachUserFromSubsiteTeamsRevokesPendingInvitations(t *testing.T) {
	ctx := context.Background()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	mock.MatchExpectationsInOrder(true)

	mock.ExpectBegin()
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM teams WHERE owner_user_id = $1 AND subsite_id IS NOT NULL AND deleted_at IS NULL LIMIT 1 FOR UPDATE`)).
		WithArgs(int64(44)).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_members tm`)).
		WithArgs(int64(44)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE api_keys k`)).
		WithArgs(int64(44)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`(?s)UPDATE team_invitations ti\s+SET status = 'revoked', updated_at = NOW\(\)\s+FROM teams t\s+WHERE ti\.team_id = t\.id\s+AND ti\.status = 'pending'\s+AND t\.subsite_id IS NOT NULL\s+AND t\.deleted_at IS NULL.*ti\.invitee_user_id IS NULL`).
		WithArgs(int64(44)).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	require.NoError(t, detachUserFromSubsiteTeamsTx(ctx, tx, 44))
	require.NoError(t, tx.Commit())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageBilling_P0_5_SyncBalanceForSubsiteSpreadBypassesMergeQueue(t *testing.T) {
	ctx := context.Background()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	// Simulate an active merge-settlement consumer so balanceMergeSettlementActive() would be true.
	startSettlementConsumerForTest(t)

	repo := &usageBillingRepository{
		db:                     db,
		mergeBalanceSettlement: true,
	}

	mock.ExpectBegin()
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	// Because SyncBalanceForSubsiteSpread=true, applyUsageBillingEffects must deduct users.balance
	// synchronously instead of enqueuing into billing_balance_settlements.
	mock.ExpectQuery(conditionalBalanceDeductSQL).
		WithArgs(50.0, int64(42)).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(overdraftBalanceDeductSQL).
		WithArgs(50.0, int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(-48.0))
	mock.ExpectCommit()

	res := &service.UsageBillingApplyResult{Applied: true}
	err = repo.applyUsageBillingEffects(ctx, tx, &service.UsageBillingCommand{
		UserID:                      42,
		BalanceCost:                 50.0,
		SyncBalanceForSubsiteSpread: true,
	}, res)
	require.NoError(t, err)
	require.False(t, res.BalanceSettlementDeferred)
	require.True(t, res.BalanceOverdrafted)
	require.NotNil(t, res.CollectedAmount)
	require.InDelta(t, 2.0, *res.CollectedAmount, 1e-9)
	require.NoError(t, tx.Commit())
	require.NoError(t, mock.ExpectationsWereMet())
}
