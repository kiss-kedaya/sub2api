package repository

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestSubsiteRepo_DebitSubsiteOwnerTx_RejectsBalanceDisabled(t *testing.T) {
	ctx := context.Background()

	t.Run("TransferFromOwnerToSubUserAtomic returns 403 ErrBalanceDisabled when owner balance is frozen", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		repo := NewSubsiteRepository(db)

		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT subsite_id FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"subsite_id"}).AddRow(int64(7)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT COALESCE(SUM(ABS(spread_amount)), 0)::text`)).
			WithArgs(int64(7), sqlmock.AnyArg()).WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow("0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM users WHERE id IN ($1, $2) AND deleted_at IS NULL ORDER BY id ASC FOR UPDATE`)).
			WithArgs(int64(100), int64(900)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(100)).AddRow(int64(900)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM users WHERE id = $1 AND subsite_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(100), int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(100)))
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
			WithArgs(int64(7), service.SubsiteLedgerSourceSubUserTransfer, "xfer:frozen", int64(100), "-10.00000000", service.SubsiteLedgerStatusSettled, "topup").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(705)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text, frozen_balance::text, balance_disabled FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(900)).WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance", "balance_disabled"}).AddRow("500.00000000", "0.00000000", true))
		mock.ExpectRollback()

		err = repo.TransferFromOwnerToSubUserAtomic(ctx, service.SubsiteOwnerTransferInput{
			SubsiteID:          7,
			OwnerUserID:        900,
			TargetUserID:       100,
			Amount:             decimal.NewFromInt(10),
			FundingSource:      "balance",
			DailyTransferLimit: decimal.NewFromInt(1000),
			Note:               "topup",
			RefID:              "xfer:frozen",
		})
		require.ErrorIs(t, err, service.ErrBalanceDisabled)
		require.Equal(t, http.StatusForbidden, infraerrors.Code(err))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("IssueSubsiteRedeemCodesAtomic returns 403 ErrBalanceDisabled when owner balance is frozen", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		repo := NewSubsiteRepository(db)

		code := service.RedeemCode{
			CodeHash:   "hash-frozen-1",
			CodePrefix: "SUBFRZN",
			Type:       service.RedeemTypeBalance,
			Value:      10,
			Status:     service.StatusUnused,
			Notes:      "subsite issued",
		}
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT subsite_id FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"subsite_id"}).AddRow(int64(7)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT COALESCE(SUM(ABS(spread_amount)), 0)::text`)).
			WithArgs(int64(7), sqlmock.AnyArg()).WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow("0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
			WithArgs(int64(7), service.SubsiteLedgerSourceRedeemCodeIssue, "issue:frozen", int64(50), "-10.00000000", service.SubsiteLedgerStatusSettled, "batch-frozen").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(805)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text, frozen_balance::text, balance_disabled FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(50)).WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance", "balance_disabled"}).AddRow("500.00000000", "0.00000000", true))
		mock.ExpectRollback()

		err = repo.IssueSubsiteRedeemCodesAtomic(ctx, service.SubsiteIssueRedeemCodesInput{
			SubsiteID:          7,
			OwnerUserID:        50,
			UnitValue:          decimal.NewFromInt(10),
			Codes:              []service.RedeemCode{code},
			FundingSource:      "balance",
			DailyTransferLimit: decimal.NewFromInt(1000),
			Note:               "batch-frozen",
			RefID:              "issue:frozen",
		})
		require.ErrorIs(t, err, service.ErrBalanceDisabled)
		require.Equal(t, http.StatusForbidden, infraerrors.Code(err))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepoClawback_RejectsReservedDisableReclaimKeyPrefixes(t *testing.T) {
	db, _, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
	require.True(t, ok)

	for _, key := range []string{"dr:b:abc", "dr:g:xyz", "DR:B:upper", "  dr:g:spaced  "} {
		_, bErr := repo.ClawbackUserBonusAtomic(context.Background(), service.SubsiteBonusClawbackAtomicInput{
			SubsiteID:      7,
			OwnerUserID:    10,
			ActorUserID:    10,
			TargetUserID:   101,
			Amount:         decimal.NewFromInt(5),
			Reason:         "audit",
			IdempotencyKey: key,
		})
		require.Equal(t, http.StatusBadRequest, infraerrors.Code(bErr), "bonus key=%q", key)
		require.Equal(t, "INVALID_REQUEST", infraerrors.Reason(bErr), "bonus key=%q", key)

		_, balErr := repo.ClawbackUserBalanceAtomic(context.Background(), service.SubsiteBalanceClawbackAtomicInput{
			SubsiteID:      7,
			OwnerUserID:    10,
			ActorUserID:    10,
			TargetUserID:   101,
			Amount:         decimal.NewFromInt(5),
			Reason:         "audit",
			IdempotencyKey: key,
		})
		require.Equal(t, http.StatusBadRequest, infraerrors.Code(balErr), "balance key=%q", key)
		require.Equal(t, "INVALID_REQUEST", infraerrors.Reason(balErr), "balance key=%q", key)
	}
}

func TestSubsiteRepoClawback_DisableAndReclaim_BoundsBonusHeldLookupDeadline(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
	require.True(t, ok)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
	mock.ExpectQuery(`SELECT id, balance::text, status, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users\s+WHERE id IN \(\$1, \$2\) AND deleted_at IS NULL\s+ORDER BY id ASC\s+FOR UPDATE`).
		WithArgs(int64(10), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "status", "subsite_id", "role", "pre_mig"}).
			AddRow(int64(10), "50.00000000", "active", nil, "user", "0.00000000").
			AddRow(int64(101), "0.00000000", "active", int64(7), "user", "0.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_disable_reclaims`).
		WithArgs(int64(7), "k-deadline-1").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectExec(`UPDATE users\s+SET status = \$1, updated_at = NOW\(\)`).
		WithArgs(service.StatusDisabled, int64(101), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1`).
		WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM redeem_codes`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"redeem"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
	mock.ExpectQuery(`(?s)SELECT balance::text\s+FROM subsite_bonus_wallets\s+WHERE subsite_id = \$1 AND user_id = \$2\s+FOR UPDATE`).
		WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("5.00000000"))
	mock.ExpectRollback()

	var sawDeadline bool
	var remaining time.Duration
	_, err = repo.DisableSubsiteUserAndReclaimAtomic(context.Background(), service.SubsiteDisableAndReclaimAtomicInput{
		SubsiteID:      7,
		OwnerUserID:    10,
		ActorUserID:    10,
		TargetUserID:   101,
		ReclaimMode:    service.SubsiteDisableReclaimModeAllAvailable,
		Reason:         "timeout check",
		IdempotencyKey: "k-deadline-1",
		BonusHeldLookup: func(lookupCtx context.Context) (decimal.Decimal, error) {
			dl, ok := lookupCtx.Deadline()
			sawDeadline = ok
			if ok {
				remaining = time.Until(dl)
			}
			return decimal.Zero, errors.New("stop tx after verifying deadline")
		},
	})
	require.Error(t, err)
	require.True(t, sawDeadline, "BonusHeldLookup inside PG row lock must have a bounded deadline")
	require.LessOrEqual(t, remaining, subsiteBonusHeldLookupTimeout+100*time.Millisecond)
	require.Greater(t, remaining, time.Duration(0))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFlushPendingBalanceSettlements_IsolatesPoisonUserViaSplitWithoutPenalizingInnocentUsers(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.MatchExpectationsInOrder(true)

	// Initial 2-user batch (user 42 healthy, user 99 poisoned) fails on UPDATE users.
	expectBalanceSettlementTransaction(mock)
	mock.ExpectQuery(`(?s)SELECT id, user_id, team_id, amount_usd::text.*WHERE status = 3 AND attempts < \$2 AND available_at <= NOW\(\).*FOR UPDATE SKIP LOCKED`).
		WithArgs(100, balanceSettlementStalledAttemptsThreshold).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "team_id", "amount", "wallet_preapplied"}).
			AddRow(1, 42, nil, "0.25000000", true).
			AddRow(2, 99, nil, "0.50000000", true))
	mock.ExpectExec(`SET LOCAL sub2api.skip_live_balance_outbox`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)WITH deltas\(user_id, amount_usd\).*UPDATE users`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnError(errors.New("lock timeout on user 99"))
	mock.ExpectRollback()

	// Binary split left half: user 42 (row 1) succeeds in isolated tx!
	expectBalanceSettlementTransaction(mock)
	mock.ExpectQuery(`(?s)SELECT id, user_id, team_id, amount_usd::text.*WHERE id = ANY\(\$1::bigint\[\]\) AND status = 3 AND attempts < \$2 AND available_at <= NOW\(\)`).
		WithArgs(sqlmock.AnyArg(), balanceSettlementStalledAttemptsThreshold).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "team_id", "amount", "wallet_preapplied"}).
			AddRow(1, 42, nil, "0.25000000", true))
	mock.ExpectExec(`SET LOCAL sub2api.skip_live_balance_outbox`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)WITH deltas\(user_id, amount_usd\).*UPDATE users`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(settledRow(sqlmock.NewRows(settlementReturningColumns), 42, 9.75))
	mock.ExpectExec(`(?s)UPDATE billing_balance_settlements.*applied_at = NOW`).
		WithArgs(sqlmock.AnyArg(), 4, 3).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	// Binary split right half: user 99 (row 2) fails again and ONLY row 2 is backed off!
	expectBalanceSettlementTransaction(mock)
	mock.ExpectQuery(`(?s)SELECT id, user_id, team_id, amount_usd::text.*WHERE id = ANY\(\$1::bigint\[\]\) AND status = 3 AND attempts < \$2 AND available_at <= NOW\(\)`).
		WithArgs(sqlmock.AnyArg(), balanceSettlementStalledAttemptsThreshold).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "team_id", "amount", "wallet_preapplied"}).
			AddRow(2, 99, nil, "0.50000000", true))
	mock.ExpectExec(`SET LOCAL sub2api.skip_live_balance_outbox`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)WITH deltas\(user_id, amount_usd\).*UPDATE users`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnError(errors.New("lock timeout on user 99"))
	mock.ExpectRollback()
	mock.ExpectQuery(`(?s)WITH updated AS \(.*UPDATE billing_balance_settlements.*WHERE id = ANY\(\$1::bigint\[\]\) AND status = 3`).
		WithArgs(sqlmock.AnyArg(), "lock timeout on user 99", balanceSettlementStalledAttemptsThreshold).
		WillReturnRows(sqlmock.NewRows([]string{"stalled"}).AddRow(int64(0)))

	repo := &usageBalanceSettlementRepository{db: db}
	results, err := repo.FlushPendingBalanceSettlements(context.Background(), 100)
	require.NoError(t, err, "healthy users settled via split must return success so 8-batch burst keeps draining")
	require.Len(t, results, 1)
	require.Equal(t, int64(42), results[0].UserID)
	require.InDelta(t, 9.75, results[0].NewBalance, 1e-12)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFlushStalledBalanceSettlements_RetriesIsolatedPerEntity(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.MatchExpectationsInOrder(true)

	// Probe finds two stalled rows across two users: 42 (heals) and 99 (still failing).
	mock.ExpectQuery(`(?s)SELECT id, user_id, team_id, amount_usd::text, wallet_preapplied\s+FROM billing_balance_settlements\s+WHERE status = 3 AND attempts >= \$2 AND available_at <= NOW\(\)\s+ORDER BY available_at, id\s+LIMIT \$1`).
		WithArgs(8, balanceSettlementStalledAttemptsThreshold).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "team_id", "amount", "wallet_preapplied"}).
			AddRow(101, 42, nil, "0.30000000", true).
			AddRow(102, 99, nil, "0.40000000", true))

	// Entity 1 (user 42) succeeds in its own isolated tx.
	expectBalanceSettlementTransaction(mock)
	mock.ExpectQuery(`(?s)SELECT id, user_id, team_id, amount_usd::text.*WHERE id = ANY\(\$1::bigint\[\]\) AND status = 3 AND attempts >= \$2 AND available_at <= NOW\(\)`).
		WithArgs(sqlmock.AnyArg(), balanceSettlementStalledAttemptsThreshold).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "team_id", "amount", "wallet_preapplied"}).
			AddRow(101, 42, nil, "0.30000000", true))
	mock.ExpectExec(`SET LOCAL sub2api.skip_live_balance_outbox`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)WITH deltas\(user_id, amount_usd\).*UPDATE users`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(settledRow(sqlmock.NewRows(settlementReturningColumns), 42, 4.70))
	mock.ExpectExec(`(?s)UPDATE billing_balance_settlements.*applied_at = NOW`).
		WithArgs(sqlmock.AnyArg(), 4, 3).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	// Entity 2 (user 99) fails in its own isolated tx and stays in status=3 with backoff.
	expectBalanceSettlementTransaction(mock)
	mock.ExpectQuery(`(?s)SELECT id, user_id, team_id, amount_usd::text.*WHERE id = ANY\(\$1::bigint\[\]\) AND status = 3 AND attempts >= \$2 AND available_at <= NOW\(\)`).
		WithArgs(sqlmock.AnyArg(), balanceSettlementStalledAttemptsThreshold).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "team_id", "amount", "wallet_preapplied"}).
			AddRow(102, 99, nil, "0.40000000", true))
	mock.ExpectExec(`SET LOCAL sub2api.skip_live_balance_outbox`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)WITH deltas\(user_id, amount_usd\).*UPDATE users`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnError(errors.New("persistent lock on user 99"))
	mock.ExpectRollback()
	mock.ExpectQuery(`(?s)WITH updated AS \(.*UPDATE billing_balance_settlements.*WHERE id = ANY\(\$1::bigint\[\]\) AND status = 3`).
		WithArgs(sqlmock.AnyArg(), "persistent lock on user 99", balanceSettlementStalledAttemptsThreshold).
		WillReturnRows(sqlmock.NewRows([]string{"stalled"}).AddRow(int64(1)))

	repo := &usageBalanceSettlementRepository{db: db}
	results, err := repo.FlushStalledBalanceSettlements(context.Background(), 0)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, int64(42), results[0].UserID)
	require.InDelta(t, 4.70, results[0].NewBalance, 1e-12)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFlushPendingBalanceSettlements_SplitBudgetExhaustionDoesNotBackOffUnvisitedGroups(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.MatchExpectationsInOrder(true)

	// Build 34 distinct entity groups: left half has 17 groups (binary tree needs
	// 2*17-1 = 33 sub-txs to exhaust all leaves), so the 32-subtx budget runs out
	// BEFORE ever touching the right half (groups 18..34). None of the unvisited
	// groups may receive recordBalanceSettlementFailure!
	groups := make([]settlementEntityGroup, 34)
	for i := range groups {
		id := int64(i + 1)
		groups[i] = settlementEntityGroup{entityID: 1000 + id, ids: []int64{id}}
	}

	// Simulate exactly 32 failed split attempts on the left half; only leaves
	// (len(slice)==1) record backoff, and once subTxCount reaches 32, every
	// unvisited slice (remaining left leaf + entire right half) must return
	// WITHOUT executing any failure UPDATE.
	var simulateExpectations func(slice []settlementEntityGroup, budget *int)
	simulateExpectations = func(slice []settlementEntityGroup, budget *int) {
		if len(slice) == 0 || *budget <= 0 {
			return
		}
		*budget--
		expectBalanceSettlementTransaction(mock)
		rows := sqlmock.NewRows([]string{"id", "user_id", "team_id", "amount", "wallet_preapplied"})
		for _, g := range slice {
			rows.AddRow(g.ids[0], g.entityID, nil, "0.10000000", true)
		}
		mock.ExpectQuery(`(?s)SELECT id, user_id, team_id, amount_usd::text.*WHERE id = ANY\(\$1::bigint\[\]\) AND status = 3 AND attempts < \$2 AND available_at <= NOW\(\)`).
			WithArgs(sqlmock.AnyArg(), balanceSettlementStalledAttemptsThreshold).
			WillReturnRows(rows)
		mock.ExpectExec(`SET LOCAL sub2api.skip_live_balance_outbox`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`(?s)WITH deltas\(user_id, amount_usd\).*UPDATE users`).
			WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnError(errors.New("lock timeout"))
		mock.ExpectRollback()
		if len(slice) == 1 {
			// Only the individually attempted single entity records backoff!
			mock.ExpectQuery(`(?s)WITH updated AS \(.*UPDATE billing_balance_settlements.*WHERE id = ANY\(\$1::bigint\[\]\) AND status = 3`).
				WithArgs(sqlmock.AnyArg(), "lock timeout", balanceSettlementStalledAttemptsThreshold).
				WillReturnRows(sqlmock.NewRows([]string{"stalled"}).AddRow(int64(0)))
			return
		}
		mid := len(slice) / 2
		simulateExpectations(slice[:mid], budget)
		simulateExpectations(slice[mid:], budget)
	}
	budget := balanceSettlementSplitMaxSubTxs
	mid := len(groups) / 2
	simulateExpectations(groups[:mid], &budget)
	simulateExpectations(groups[mid:], &budget)
	require.Zero(t, budget, "left half must exhaust the 32-subtx budget before right half")

	repo := &usageBalanceSettlementRepository{db: db}
	results, err := repo.flushIsolatedSettlementGroups(context.Background(), groups, errors.New("initial batch failure"))
	require.Error(t, err)
	require.Empty(t, results)
	// sqlmock strictly verifies zero extra UPDATE billing_balance_settlements queries were issued for unvisited groups!
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFlushPendingBalanceSettlements_SplitCtxCancelDoesNotBackOffRemainingGroups(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	groups := []settlementEntityGroup{
		{entityID: 101, ids: []int64{1}},
		{entityID: 102, ids: []int64{2}},
	}
	repo := &usageBalanceSettlementRepository{db: db}
	results, err := repo.flushIsolatedSettlementGroups(ctx, groups, errors.New("initial batch failure"))
	require.Error(t, err)
	require.Empty(t, results)
	// Zero SQL queries (and zero backoff updates) when ctx is already canceled.
	require.NoError(t, mock.ExpectationsWereMet())
}
