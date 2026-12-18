package repository

import (
	"context"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"os"
	"strings"
	"testing"
)

func newMockAffiliateRepo(t *testing.T) (*affiliateRepository, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	return &affiliateRepository{client: client}, mock
}

func TestAffiliateUserOverviewSQLIncludesMaturedFrozenQuota(t *testing.T) {
	query := strings.Join(strings.Fields(affiliateUserOverviewSQL), " ")

	require.Contains(t, query, "ua.aff_quota + COALESCE(matured.matured_frozen_quota, 0)")
	require.Contains(t, query, "frozen_until <= NOW()")
	require.Contains(t, query, "frozen_until > NOW()")
	require.Contains(t, query, "action = 'refund_reversal'")
	require.Contains(t, query, "ua_cap.aff_frozen_quota - COALESCE(locked.still_locked_net, 0)")
}

func TestAffiliateRecordQueriesUseLedgerAuditFields(t *testing.T) {
	source, err := os.ReadFile("affiliate_repo.go")
	require.NoError(t, err)
	content := string(source)

	require.Contains(t, content, "JOIN payment_orders po ON po.id = ual.source_order_id")
	require.Contains(t, content, "ual.amount::double precision")
	require.Contains(t, content, "ual.balance_after::double precision")
	require.NotContains(t, content, "parseAffiliateRebateAmount")
	require.NotContains(t, content, `"current_balance": "u.balance"`)
}

// TestAffiliateRepository_ReverseQuotaForOrder_FullFrozenRefundClearsFrozenUntilAndNeverResurrects
// verifies that refunding a frozen accrual deducts from aff_frozen_quota, clears
// frozen_until on the accrue row, and a subsequent ThawFrozenQuota after maturity
// adds 0 resurrected quota.
func TestAffiliateRepository_ReverseQuotaForOrder_FullFrozenRefundClearsFrozenUntilAndNeverResurrects(t *testing.T) {
	repo, mock := newMockAffiliateRepo(t)
	ctx := context.Background()

	// 1. ReverseQuotaForOrder(orderID=100, ratio=1.0) on a 10.0 frozen accrual.
	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT user_id, COALESCE\(source_user_id, 0\).*FROM user_affiliate_ledger.*source_order_id = \$1 AND action = 'accrue'`).
		WithArgs(int64(100)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "source_user_id"}).AddRow(int64(7), int64(8)))
	mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
	mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(0.0, 10.0, 10.0))
	// Pre-reversal thaw of already-matured rows returns 0.
	mock.ExpectQuery(`(?s)WITH matured_rows AS.*action = 'accrue'.*frozen_until <= NOW\(\)`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
	// Lock this order's accrue rows (10.0, still frozen).
	mock.ExpectQuery(`(?s)SELECT id, amount::double precision, \(frozen_until IS NOT NULL\).*FROM user_affiliate_ledger.*FOR UPDATE`).
		WithArgs(int64(100), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "is_frozen", "subsite_id", "wallet_target", "wallet_subsite_id", "owner_commission_deducted", "owner_balance_deducted"}).AddRow(int64(1001), 10.0, true, nil, "affiliate", nil, "0", "0"))
	// Prior reversals = 0.
	mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(ABS\(amount\)\), 0\)::double precision.*action = 'refund_reversal'`).
		WithArgs(int64(100), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"already_reversed", "already_comm", "already_bal"}).AddRow(0.0, "0", "0"))
	// Snapshot inviter's current balance for audit columns (no balance deduction needed).
	mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 LIMIT 1`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(50.0))
	// Deduct 10.0 from aff_frozen_quota (available stays 0, frozen becomes 0, history -10).
	mock.ExpectExec(`(?s)UPDATE user_affiliates.*SET aff_quota = \$2, aff_frozen_quota = \$3`).
		WithArgs(int64(7), 0.0, 0.0, 10.0).
		WillReturnResult(sqlmock.NewResult(0, 1))
	// Insert refund_reversal ledger entry (-10.0) with full snapshots.
	mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*RETURNING id`).
		WithArgs(int64(7), -10.0, int64(8), int64(100), 50.0, 0.0, 0.0, 0.0, nil, "0.00000000", "0.00000000").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))
	// Full frozen accrual reversed -> clear frozen_until immediately.
	mock.ExpectExec(`(?s)UPDATE user_affiliate_ledger.*SET frozen_until = NULL.*source_order_id = \$1 AND user_id = \$2 AND action = 'accrue' AND frozen_until IS NOT NULL`).
		WithArgs(int64(100), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	reversed, err := repo.ReverseQuotaForOrder(ctx, 100, 1.0)
	require.NoError(t, err)
	require.InDelta(t, 10.0, reversed, 1e-9)

	// 2. Fast-forward past frozen_until: ThawFrozenQuota runs. Even if a legacy
	// row still had frozen_until set, netMatured subtracts refund_reversal and
	// currentFrozenQuota is 0 -> 0 resurrected quota, NO UPDATE user_affiliates.
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT aff_frozen_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"aff_frozen_quota"}).AddRow(0.0))
	mock.ExpectQuery(`(?s)WITH matured_rows AS.*action = 'accrue'.*refund_reversal`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
	mock.ExpectCommit()

	thawed, err := repo.ThawFrozenQuota(ctx, 7)
	require.NoError(t, err)
	require.Zero(t, thawed)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestAffiliateRepository_ReverseQuotaForOrder_TwoPartialRefundsAndIdempotentRetry
// verifies cumulative partial refund reversal:
//   - Refund 1 (40% of 10.0 -> 4.0) deducts 4.0, keeps frozen_until for remaining 6.0.
//   - Retry of Refund 1 (40%) is idempotent and deducts 0.
//   - Refund 2 (cumulative 70% -> target 7.0, delta 3.0) deducts exactly 3.0 (total 7.0).
//   - ThawFrozenQuota after maturity moves only the net remaining 3.0 to aff_quota.
func TestAffiliateRepository_ReverseQuotaForOrder_TwoPartialRefundsAndIdempotentRetry(t *testing.T) {
	repo, mock := newMockAffiliateRepo(t)
	ctx := context.Background()

	// Partial refund 1: ratio=0.4 (target 4.0, prior 0 -> delta 4.0).
	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT user_id, COALESCE\(source_user_id, 0\)`).
		WithArgs(int64(200)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "source_user_id"}).AddRow(int64(7), int64(8)))
	mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
	mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(0.0, 10.0, 10.0))
	mock.ExpectQuery(`(?s)WITH matured_rows AS`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
	mock.ExpectQuery(`(?s)SELECT id, amount::double precision, \(frozen_until IS NOT NULL\)`).
		WithArgs(int64(200), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "is_frozen", "subsite_id", "wallet_target", "wallet_subsite_id", "owner_commission_deducted", "owner_balance_deducted"}).AddRow(int64(2001), 10.0, true, nil, "affiliate", nil, "0", "0"))
	mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(ABS\(amount\)\), 0\)::double precision`).
		WithArgs(int64(200), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"already_reversed", "already_comm", "already_bal"}).AddRow(0.0, "0", "0"))
	mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 LIMIT 1`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(20.0))
	mock.ExpectExec(`(?s)UPDATE user_affiliates`).
		WithArgs(int64(7), 0.0, 6.0, 4.0).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*RETURNING id`).
		WithArgs(int64(7), -4.0, int64(8), int64(200), 20.0, 0.0, 6.0, 6.0, nil, "0.00000000", "0.00000000").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))
	mock.ExpectCommit()

	rev1, err := repo.ReverseQuotaForOrder(ctx, 200, 0.4)
	require.NoError(t, err)
	require.InDelta(t, 4.0, rev1, 1e-9)

	// Idempotent retry of ratio=0.4 (target 4.0, prior 4.0 -> delta 0).
	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT user_id, COALESCE\(source_user_id, 0\)`).
		WithArgs(int64(200)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "source_user_id"}).AddRow(int64(7), int64(8)))
	mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
	mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(0.0, 6.0, 6.0))
	mock.ExpectQuery(`(?s)WITH matured_rows AS`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
	mock.ExpectQuery(`(?s)SELECT id, amount::double precision, \(frozen_until IS NOT NULL\)`).
		WithArgs(int64(200), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "is_frozen", "subsite_id", "wallet_target", "wallet_subsite_id", "owner_commission_deducted", "owner_balance_deducted"}).AddRow(int64(2001), 10.0, true, nil, "affiliate", nil, "0", "0"))
	mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(ABS\(amount\)\), 0\)::double precision`).
		WithArgs(int64(200), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"already_reversed", "already_comm", "already_bal"}).AddRow(4.0, "0", "0"))
	mock.ExpectCommit()

	retry1, err := repo.ReverseQuotaForOrder(ctx, 200, 0.4)
	require.NoError(t, err)
	require.Zero(t, retry1)

	// Partial refund 2: cumulative ratio=0.7 (target 7.0, prior 4.0 -> delta 3.0).
	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT user_id, COALESCE\(source_user_id, 0\)`).
		WithArgs(int64(200)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "source_user_id"}).AddRow(int64(7), int64(8)))
	mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
	mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(0.0, 6.0, 6.0))
	mock.ExpectQuery(`(?s)WITH matured_rows AS`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
	mock.ExpectQuery(`(?s)SELECT id, amount::double precision, \(frozen_until IS NOT NULL\)`).
		WithArgs(int64(200), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "is_frozen", "subsite_id", "wallet_target", "wallet_subsite_id", "owner_commission_deducted", "owner_balance_deducted"}).AddRow(int64(2001), 10.0, true, nil, "affiliate", nil, "0", "0"))
	mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(ABS\(amount\)\), 0\)::double precision`).
		WithArgs(int64(200), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"already_reversed", "already_comm", "already_bal"}).AddRow(4.0, "0", "0"))
	mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 LIMIT 1`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(20.0))
	mock.ExpectExec(`(?s)UPDATE user_affiliates`).
		WithArgs(int64(7), 0.0, 3.0, 3.0).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*RETURNING id`).
		WithArgs(int64(7), -3.0, int64(8), int64(200), 20.0, 0.0, 3.0, 3.0, nil, "0.00000000", "0.00000000").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(2)))
	mock.ExpectCommit()

	rev2, err := repo.ReverseQuotaForOrder(ctx, 200, 0.7)
	require.NoError(t, err)
	require.InDelta(t, 3.0, rev2, 1e-9)

	// After maturity, only the remaining net 3.0 thaws into aff_quota.
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT aff_frozen_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"aff_frozen_quota"}).AddRow(3.0))
	mock.ExpectQuery(`(?s)WITH matured_rows AS`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(3.0))
	mock.ExpectQuery(`(?s)WITH locked_rows AS`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"still_locked"}).AddRow(0.0))
	mock.ExpectExec(`(?s)UPDATE user_affiliates.*SET aff_quota = aff_quota \+ \$1`).
		WithArgs(3.0, int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	thawed, err := repo.ThawFrozenQuota(ctx, 7)
	require.NoError(t, err)
	require.InDelta(t, 3.0, thawed, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestAffiliateRepository_ThawFrozenQuota_CrossOrderClawbackCapsAtUnencumberedFrozen
// verifies that when a prior refund on Order A confiscated Order B's frozen quota
// while Order C is still locked, maturing Order B thaws 0 instead of resurrecting
// money or releasing Order C early.
func TestAffiliateRepository_ThawFrozenQuota_CrossOrderClawbackCapsAtUnencumberedFrozen(t *testing.T) {
	repo, mock := newMockAffiliateRepo(t)
	ctx := context.Background()

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT aff_frozen_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"aff_frozen_quota"}).AddRow(10.0))
	mock.ExpectQuery(`(?s)WITH matured_rows AS`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(10.0))
	mock.ExpectQuery(`(?s)WITH locked_rows AS`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"still_locked"}).AddRow(10.0))
	mock.ExpectCommit()

	thawed, err := repo.ThawFrozenQuota(ctx, 7)
	require.NoError(t, err)
	require.Zero(t, thawed)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestAffiliateRepository_AccrueQuotaWithCap_LocksInviterAndClampsInsideTx verifies
// that perInviteeCap enforcement runs inside the accrual transaction under FOR UPDATE.
func TestAffiliateRepository_AccrueQuotaWithCap_LocksInviterAndClampsInsideTx(t *testing.T) {
	repo, mock := newMockAffiliateRepo(t)
	ctx := context.Background()
	orderID := int64(300)

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
	mock.ExpectQuery(`SELECT user_id FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(7)))
	mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(amount\), 0\)::double precision FROM user_affiliate_ledger WHERE user_id = \$1 AND source_user_id = \$2 AND action = 'accrue'`).
		WithArgs(int64(7), int64(8)).
		WillReturnRows(sqlmock.NewRows([]string{"existing"}).AddRow(8.5))
	// Cap is 10.0, existing is 8.5, requested is 5.0 -> clamped to 1.5.
	mock.ExpectExec(`UPDATE user_affiliates SET aff_frozen_quota = aff_frozen_quota \+ \$1, aff_history_quota = aff_history_quota \+ \$1, updated_at = NOW\(\) WHERE user_id = \$2`).
		WithArgs(1.5, int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`(?s)INSERT INTO user_affiliate_ledger.*'accrue'.*make_interval`).
		WithArgs(int64(7), 1.5, int64(8), int64(300), 24).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	applied, err := repo.AccrueQuotaWithCap(ctx, 7, 8, 5.0, 24, &orderID, 10.0)
	require.NoError(t, err)
	require.InDelta(t, 1.5, applied, 1e-9)

	// Already at cap -> no UPDATE or INSERT executed.
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
	mock.ExpectQuery(`SELECT user_id FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(7)))
	mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(amount\), 0\)::double precision FROM user_affiliate_ledger WHERE user_id = \$1 AND source_user_id = \$2 AND action = 'accrue'`).
		WithArgs(int64(7), int64(8)).
		WillReturnRows(sqlmock.NewRows([]string{"existing"}).AddRow(10.0))
	mock.ExpectCommit()

	applied, err = repo.AccrueQuotaWithCap(ctx, 7, 8, 5.0, 24, &orderID, 10.0)
	require.NoError(t, err)
	require.Zero(t, applied)

	// Sub-precision remainder (0.000000006) must round DOWN to 0, never UP above cap.
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
	mock.ExpectQuery(`SELECT user_id FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(7)))
	mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(amount\), 0\)::double precision FROM user_affiliate_ledger WHERE user_id = \$1 AND source_user_id = \$2 AND action = 'accrue'`).
		WithArgs(int64(7), int64(8)).
		WillReturnRows(sqlmock.NewRows([]string{"existing"}).AddRow(1.0))
	mock.ExpectCommit()

	applied, err = repo.AccrueQuotaWithCap(ctx, 7, 8, 1.0, 24, &orderID, 1.000000006)
	require.NoError(t, err)
	require.Zero(t, applied, "cap remainder must truncate downward so total never exceeds cap")

	// Exact decimal subtraction (10.0 - 3.3 = 6.7) must not lose a unit to float64 representation noise.
	require.InDelta(t, 6.7, floorAffiliateQuotaRemaining(10.0, 3.3), 1e-12)
	require.Zero(t, floorAffiliateQuotaRemaining(1.000000006, 1.0))
	require.InDelta(t, 0.00000001, floorAffiliateQuotaRemaining(1.000000019, 1.0), 1e-12)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestAffiliateRepository_ReverseQuotaForOrderDetailed_ClawsBackFromUsersBalanceAfterTransfer
// verifies the core vulnerability fix: once an inviter transfers rebate quota
// to users.balance (so aff_quota == 0 && aff_frozen_quota == 0), refunding the
// order MUST lock users FOR UPDATE and deduct from users.balance (recording
// negative debt when already spent), decrement aff_history_quota, and write a
// full snapshot refund_reversal ledger row.
func TestAffiliateRepository_ReverseQuotaForOrderDetailed_ClawsBackFromUsersBalanceAfterTransfer(t *testing.T) {
	ctx := context.Background()

	t.Run("full_clawback_from_positive_balance", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT user_id, COALESCE\(source_user_id, 0\)`).
			WithArgs(int64(401)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "source_user_id"}).AddRow(int64(7), int64(8)))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(0.0, 0.0, 2.0))
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		mock.ExpectQuery(`(?s)SELECT id, amount::double precision, \(frozen_until IS NOT NULL\)`).
			WithArgs(int64(401), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "is_frozen", "subsite_id", "wallet_target", "wallet_subsite_id", "owner_commission_deducted", "owner_balance_deducted"}).AddRow(int64(4011), 2.0, false, nil, "affiliate", nil, "0", "0"))
		mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(ABS\(amount\)\), 0\)::double precision`).
			WithArgs(int64(401), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"already_reversed", "already_comm", "already_bal"}).AddRow(0.0, "0", "0"))
		// aff_quota=0, aff_frozen_quota=0 -> lock users FOR UPDATE & deduct 2.0 from balance (12.0 -> 10.0).
		mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(12.0))
		mock.ExpectQuery(`(?s)UPDATE users.*SET balance = balance - \$1.*WHERE id = \$2.*RETURNING balance::double precision`).
			WithArgs(2.0, int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(10.0))
		mock.ExpectExec(`(?s)UPDATE user_affiliates`).
			WithArgs(int64(7), 0.0, 0.0, 2.0).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*RETURNING id`).
			WithArgs(int64(7), -2.0, int64(8), int64(401), 10.0, 0.0, 0.0, 0.0, nil, "0.00000000", "0.00000000").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))
		mock.ExpectCommit()

		detail, err := repo.ReverseQuotaForOrderDetailed(ctx, 401, 1.0)
		require.NoError(t, err)
		require.Equal(t, int64(7), detail.InviterID)
		require.InDelta(t, 2.0, detail.Accrued, 1e-9)
		require.InDelta(t, 2.0, detail.TotalReversed, 1e-9)
		require.Zero(t, detail.QuotaDeducted)
		require.Zero(t, detail.FrozenDeducted)
		require.InDelta(t, 2.0, detail.BalanceDeducted, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("already_spent_balance_records_negative_debt_and_partial_mixed_clawback", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT user_id, COALESCE\(source_user_id, 0\)`).
			WithArgs(int64(402)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "source_user_id"}).AddRow(int64(7), int64(8)))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
		// Inviter has 1.5 in aff_quota, 0.5 in aff_frozen_quota, history 5.0; delta is 5.0 -> 3.0 must hit users.balance (0.5 -> -2.5).
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(1.5, 0.5, 5.0))
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		mock.ExpectQuery(`(?s)SELECT id, amount::double precision, \(frozen_until IS NOT NULL\)`).
			WithArgs(int64(402), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "is_frozen", "subsite_id", "wallet_target", "wallet_subsite_id", "owner_commission_deducted", "owner_balance_deducted"}).AddRow(int64(4021), 5.0, false, nil, "affiliate", nil, "0", "0"))
		mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(ABS\(amount\)\), 0\)::double precision`).
			WithArgs(int64(402), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"already_reversed", "already_comm", "already_bal"}).AddRow(0.0, "0", "0"))
		mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(0.5))
		mock.ExpectQuery(`(?s)UPDATE users.*SET balance = balance - \$1.*WHERE id = \$2.*RETURNING balance::double precision`).
			WithArgs(3.0, int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(-2.5))
		mock.ExpectExec(`(?s)UPDATE user_affiliates`).
			WithArgs(int64(7), 0.0, 0.0, 5.0).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*RETURNING id`).
			WithArgs(int64(7), -5.0, int64(8), int64(402), -2.5, 0.0, 0.0, 0.0, nil, "0.00000000", "0.00000000").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(2)))
		mock.ExpectCommit()

		detail, err := repo.ReverseQuotaForOrderDetailed(ctx, 402, 1.0)
		require.NoError(t, err)
		require.InDelta(t, 5.0, detail.TotalReversed, 1e-9)
		require.InDelta(t, 1.5, detail.QuotaDeducted, 1e-9)
		require.InDelta(t, 0.5, detail.FrozenDeducted, 1e-9)
		require.InDelta(t, 3.0, detail.BalanceDeducted, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("subsite_split_reversal_tracks_inviter_negative_debt_and_scales_owner_refund_to_cash_recovery", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT user_id, COALESCE\(source_user_id, 0\)`).
			WithArgs(int64(403)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "source_user_id"}).AddRow(int64(7), int64(8)))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(0.0, 0.0, 10.0))
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		mock.ExpectQuery(`(?s)SELECT id, amount::double precision, \(frozen_until IS NOT NULL\)`).
			WithArgs(int64(403), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "is_frozen", "subsite_id", "wallet_target", "wallet_subsite_id", "owner_commission_deducted", "owner_balance_deducted"}).
				AddRow(int64(4031), 10.0, false, int64(10), "affiliate", nil, "5.00000000", "5.00000000"))
		mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(ABS\(amount\)\), 0\)::double precision`).
			WithArgs(int64(403), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"already_reversed", "already_comm", "already_bal"}).AddRow(0.0, "0", "0"))
		mock.ExpectQuery(`SELECT owner_user_id FROM subsites WHERE id = \$1`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"owner_user_id"}).AddRow(int64(900)))
		mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"available_commission", "total_withdrawn", "debt_balance"}).AddRow("0.00000000", "5.00000000", "0.00000000"))
		// Inviter has only 2.00 in users.balance; Owner has 20.00.
		mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(2.0))
		mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 FOR UPDATE`).
			WithArgs(int64(900)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(20.0))
		// M-07: Full 10.00 debit tracks -8.00 inviter debt (no GREATEST(..., 0) debt forgiveness),
		// while actualCashRecovered = 2.00 -> scale = 0.2 -> commRefund = 1.00, balRefund = 1.00.
		mock.ExpectQuery(`(?s)UPDATE users.*SET balance = balance - \$1.*WHERE id = \$2.*RETURNING balance::double precision`).
			WithArgs(10.0, int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(-8.0))
		mock.ExpectExec(`(?s)UPDATE subsite_wallets.*SET available_commission = \$1, total_withdrawn = \$2, debt_balance = \$3`).
			WithArgs("1.00000000", "4.00000000", "0.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)UPDATE users.*SET balance = balance \+ \$1.*WHERE id = \$2 AND deleted_at IS NULL.*RETURNING balance::double precision`).
			WithArgs("1.00000000", int64(900)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(21.0))
		mock.ExpectExec(`(?s)UPDATE user_affiliates`).
			WithArgs(int64(7), 0.0, 0.0, 10.0).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*RETURNING id`).
			WithArgs(int64(7), -10.0, int64(8), int64(403), -8.0, 0.0, 0.0, 0.0, int64(10), "-1.00000000", "-1.00000000").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(89)))
		mock.ExpectExec(`(?s)INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(10), service.SubsiteLedgerSourceInviteRebateReversal, "aff:rev:order:403:ledger:89", int64(7), int64(403), "1.00000000", service.SubsiteLedgerStatusSettled, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		detail, err := repo.ReverseQuotaForOrderDetailed(ctx, 403, 1.0)
		require.NoError(t, err)
		require.InDelta(t, 10.0, detail.TotalReversed, 1e-9)
		require.InDelta(t, 10.0, detail.BalanceDeducted, 1e-9)
		require.InDelta(t, 1.0, detail.OwnerCommissionRefunded, 1e-9)
		require.InDelta(t, 1.0, detail.OwnerBalanceRefunded, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("subsite_split_zero_balance_tracks_full_inviter_debt_and_refunds_zero_to_owner", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT user_id, COALESCE\(source_user_id, 0\)`).
			WithArgs(int64(404)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "source_user_id"}).AddRow(int64(7), int64(8)))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(0.0, 0.0, 10.0))
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		// Inviter already spent/withdrew all balance (0.0); 50% refund must debit -5.0 debt
		// on inviter while refunding 0 to subsite owner (zero cash recovered).
		mock.ExpectQuery(`(?s)SELECT id, amount::double precision, \(frozen_until IS NOT NULL\)`).
			WithArgs(int64(404), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "is_frozen", "subsite_id", "wallet_target", "wallet_subsite_id", "owner_commission_deducted", "owner_balance_deducted"}).
				AddRow(int64(4041), 10.0, false, int64(10), "affiliate", nil, "5.00000000", "5.00000000"))
		mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(ABS\(amount\)\), 0\)::double precision`).
			WithArgs(int64(404), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"already_reversed", "already_comm", "already_bal"}).AddRow(0.0, "0", "0"))
		mock.ExpectQuery(`SELECT owner_user_id FROM subsites WHERE id = \$1`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"owner_user_id"}).AddRow(int64(900)))
		mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"available_commission", "total_withdrawn", "debt_balance"}).AddRow("0.00000000", "5.00000000", "0.00000000"))
		mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(0.0))
		mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 FOR UPDATE`).
			WithArgs(int64(900)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(20.0))
		mock.ExpectQuery(`(?s)UPDATE users.*SET balance = balance - \$1.*WHERE id = \$2.*RETURNING balance::double precision`).
			WithArgs(5.0, int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(-5.0))
		// No UPDATE subsite_wallets, no owner UPDATE users, no subsite_commission_ledger insert!
		mock.ExpectExec(`(?s)UPDATE user_affiliates`).
			WithArgs(int64(7), 0.0, 0.0, 5.0).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*RETURNING id`).
			WithArgs(int64(7), -5.0, int64(8), int64(404), -5.0, 0.0, 0.0, 5.0, int64(10), "0.00000000", "0.00000000").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(90)))
		mock.ExpectCommit()

		detail, err := repo.ReverseQuotaForOrderDetailed(ctx, 404, 0.5)
		require.NoError(t, err)
		require.InDelta(t, 5.0, detail.TotalReversed, 1e-9)
		require.InDelta(t, 5.0, detail.BalanceDeducted, 1e-9)
		require.Zero(t, detail.OwnerCommissionRefunded)
		require.Zero(t, detail.OwnerBalanceRefunded)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("subsite_split_second_partial_refund_never_overrefunds_prior_unrecovered_debt", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT user_id, COALESCE\(source_user_id, 0\)`).
			WithArgs(int64(405)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "source_user_id"}).AddRow(int64(7), int64(8)))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
		// Stage 1 already reversed 5.0 via negative balance debt with 0 owner refund.
		// In Stage 2 (cumulative 100%, delta=5.0), inviter has 5.0 in aff_quota (cash recovery = 5.0).
		// Owner must receive ONLY Stage 2's proportional 2.5 comm + 2.5 bal (not 5.0 + 5.0).
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(5.0, 0.0, 5.0))
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		mock.ExpectQuery(`(?s)SELECT id, amount::double precision, \(frozen_until IS NOT NULL\)`).
			WithArgs(int64(405), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "is_frozen", "subsite_id", "wallet_target", "wallet_subsite_id", "owner_commission_deducted", "owner_balance_deducted"}).
				AddRow(int64(4051), 10.0, false, int64(10), "affiliate", nil, "5.00000000", "5.00000000"))
		mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(ABS\(amount\)\), 0\)::double precision`).
			WithArgs(int64(405), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"already_reversed", "already_comm", "already_bal"}).AddRow(5.0, "0.00000000", "0.00000000"))
		mock.ExpectQuery(`SELECT owner_user_id FROM subsites WHERE id = \$1`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"owner_user_id"}).AddRow(int64(900)))
		mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"available_commission", "total_withdrawn", "debt_balance"}).AddRow("0.00000000", "5.00000000", "0.00000000"))
		mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 FOR UPDATE`).
			WithArgs(int64(900)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(20.0))
		mock.ExpectExec(`(?s)UPDATE subsite_wallets.*SET available_commission = \$1, total_withdrawn = \$2, debt_balance = \$3`).
			WithArgs("2.50000000", "2.50000000", "0.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)UPDATE users.*SET balance = balance \+ \$1.*WHERE id = \$2 AND deleted_at IS NULL.*RETURNING balance::double precision`).
			WithArgs("2.50000000", int64(900)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(22.5))
		mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 LIMIT 1`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(-5.0))
		mock.ExpectExec(`(?s)UPDATE user_affiliates`).
			WithArgs(int64(7), 0.0, 0.0, 5.0).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*RETURNING id`).
			WithArgs(int64(7), -5.0, int64(8), int64(405), -5.0, 0.0, 0.0, 0.0, int64(10), "-2.50000000", "-2.50000000").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(91)))
		mock.ExpectExec(`(?s)INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(10), service.SubsiteLedgerSourceInviteRebateReversal, "aff:rev:order:405:ledger:91", int64(7), int64(405), "2.50000000", service.SubsiteLedgerStatusSettled, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		detail, err := repo.ReverseQuotaForOrderDetailed(ctx, 405, 1.0)
		require.NoError(t, err)
		require.InDelta(t, 5.0, detail.TotalReversed, 1e-9)
		require.InDelta(t, 5.0, detail.QuotaDeducted, 1e-9)
		require.Zero(t, detail.BalanceDeducted)
		require.InDelta(t, 2.5, detail.OwnerCommissionRefunded, 1e-9)
		require.InDelta(t, 2.5, detail.OwnerBalanceRefunded, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("subsite_split_cumulative_20_30_then_1_recovers_full_1_5_without_truncation_drift", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)

		// Stage 1: accrued=3.0, owner_commission=1.5, cumulative ratio=20/30 (targetTotal=2.0).
		// Must refund exact 1.00000000 (not 0.99999999).
		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT user_id, COALESCE\(source_user_id, 0\)`).
			WithArgs(int64(406)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "source_user_id"}).AddRow(int64(7), int64(8)))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(3.0, 0.0, 3.0))
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		mock.ExpectQuery(`(?s)SELECT id, amount::double precision, \(frozen_until IS NOT NULL\)`).
			WithArgs(int64(406), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "is_frozen", "subsite_id", "wallet_target", "wallet_subsite_id", "owner_commission_deducted", "owner_balance_deducted"}).
				AddRow(int64(4061), 3.0, false, int64(10), "affiliate", nil, "1.50000000", "0.00000000"))
		mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(ABS\(amount\)\), 0\)::double precision`).
			WithArgs(int64(406), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"already_reversed", "already_comm", "already_bal"}).AddRow(0.0, "0.00000000", "0.00000000"))
		mock.ExpectQuery(`SELECT owner_user_id FROM subsites WHERE id = \$1`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"owner_user_id"}).AddRow(int64(900)))
		mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"available_commission", "total_withdrawn", "debt_balance"}).AddRow("0.00000000", "1.50000000", "0.00000000"))
		mock.ExpectExec(`(?s)UPDATE subsite_wallets.*SET available_commission = \$1, total_withdrawn = \$2, debt_balance = \$3`).
			WithArgs("1.00000000", "0.50000000", "0.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 LIMIT 1`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(10.0))
		mock.ExpectExec(`(?s)UPDATE user_affiliates`).
			WithArgs(int64(7), 1.0, 0.0, 2.0).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*RETURNING id`).
			WithArgs(int64(7), -2.0, int64(8), int64(406), 10.0, 1.0, 0.0, 1.0, int64(10), "-1.00000000", "0.00000000").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(92)))
		mock.ExpectExec(`(?s)INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(10), service.SubsiteLedgerSourceInviteRebateReversal, "aff:rev:order:406:ledger:92", int64(7), int64(406), "1.00000000", service.SubsiteLedgerStatusSettled, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		d1, err := repo.ReverseQuotaForOrderDetailed(ctx, 406, 20.0/30.0)
		require.NoError(t, err)
		require.InDelta(t, 2.0, d1.TotalReversed, 1e-9)
		require.InDelta(t, 1.0, d1.OwnerCommissionRefunded, 1e-12)

		// Stage 2: cumulative ratio=1.0 (delta=1.0, prior alreadyReversed=2.0, alreadyComm=1.0).
		// Must refund exact 0.50000000 so cumulative owner commission refund is exact 1.50000000!
		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT user_id, COALESCE\(source_user_id, 0\)`).
			WithArgs(int64(406)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "source_user_id"}).AddRow(int64(7), int64(8)))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(1.0, 0.0, 1.0))
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		mock.ExpectQuery(`(?s)SELECT id, amount::double precision, \(frozen_until IS NOT NULL\)`).
			WithArgs(int64(406), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "amount", "is_frozen", "subsite_id", "wallet_target", "wallet_subsite_id", "owner_commission_deducted", "owner_balance_deducted"}).
				AddRow(int64(4061), 3.0, false, int64(10), "affiliate", nil, "1.50000000", "0.00000000"))
		mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(ABS\(amount\)\), 0\)::double precision`).
			WithArgs(int64(406), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"already_reversed", "already_comm", "already_bal"}).AddRow(2.0, "1.00000000", "0.00000000"))
		mock.ExpectQuery(`SELECT owner_user_id FROM subsites WHERE id = \$1`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"owner_user_id"}).AddRow(int64(900)))
		mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"available_commission", "total_withdrawn", "debt_balance"}).AddRow("1.00000000", "0.50000000", "0.00000000"))
		mock.ExpectExec(`(?s)UPDATE subsite_wallets.*SET available_commission = \$1, total_withdrawn = \$2, debt_balance = \$3`).
			WithArgs("1.50000000", "0.00000000", "0.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 LIMIT 1`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(10.0))
		mock.ExpectExec(`(?s)UPDATE user_affiliates`).
			WithArgs(int64(7), 0.0, 0.0, 1.0).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*RETURNING id`).
			WithArgs(int64(7), -1.0, int64(8), int64(406), 10.0, 0.0, 0.0, 0.0, int64(10), "-0.50000000", "0.00000000").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(93)))
		mock.ExpectExec(`(?s)INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(10), service.SubsiteLedgerSourceInviteRebateReversal, "aff:rev:order:406:ledger:93", int64(7), int64(406), "0.50000000", service.SubsiteLedgerStatusSettled, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		d2, err := repo.ReverseQuotaForOrderDetailed(ctx, 406, 1.0)
		require.NoError(t, err)
		require.InDelta(t, 1.0, d2.TotalReversed, 1e-9)
		require.InDelta(t, 0.5, d2.OwnerCommissionRefunded, 1e-12)
		require.InDelta(t, 1.5, d1.OwnerCommissionRefunded+d2.OwnerCommissionRefunded, 1e-12)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
