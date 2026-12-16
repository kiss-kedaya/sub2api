//go:build unit

package service

import (
	"context"
	"database/sql"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func newRefundSummaryTestSQLite(t *testing.T) (*dbent.Client, *sql.DB) {
	t.Helper()
	db, err := sql.Open("sqlite", fmt.Sprintf("file:%s?mode=memory&cache=shared&_fk=1&_pragma=foreign_keys(1)", t.Name()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(4)

	drv := dbent.OpenDB(dbent.DialectSQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })

	ctx := context.Background()
	require.NoError(t, EnsureCoreHubSQLiteTables(ctx, db))
	require.NoError(t, EnsurePaymentSQLiteTables(ctx, db))
	return client, db
}

var testPaymentOrderSeq atomic.Int64

func insertTestPaymentOrder(
	t *testing.T,
	db *sql.DB,
	userID int64,
	orderType, status string,
	amount, refundAmount float64,
) int64 {
	t.Helper()
	now := time.Now().UTC()
	seq := testPaymentOrderSeq.Add(1)
	res, err := db.Exec(
		`INSERT INTO payment_orders (
			user_id, user_email, user_name, amount, pay_amount, fee_rate,
			recharge_code, out_trade_no, payment_type, payment_trade_no,
			order_type, status, refund_amount, expires_at, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $4, 0, $5, $6, 'alipay', '', $7, $8, $9, $10, $11, $11)`,
		userID,
		fmt.Sprintf("u%d@example.com", userID),
		fmt.Sprintf("u%d", userID),
		amount,
		fmt.Sprintf("RC-%d-%d", userID, seq),
		fmt.Sprintf("ord_%d_%d", userID, seq),
		orderType,
		status,
		refundAmount,
		now.Add(time.Hour),
		now,
	)
	require.NoError(t, err)
	id, err := res.LastInsertId()
	require.NoError(t, err)
	return id
}

func TestQuerySettledBalanceRefundTotalsByUserIDs(t *testing.T) {
	client, db := newRefundSummaryTestSQLite(t)
	ctx := context.Background()

	uFull, err := CreateUserSQL(ctx, client, &User{Email: "full@example.com", PasswordHash: "h", TotalRecharged: 100})
	require.NoError(t, err)
	uPartial, err := CreateUserSQL(ctx, client, &User{Email: "partial@example.com", PasswordHash: "h", TotalRecharged: 200})
	require.NoError(t, err)
	uTransient, err := CreateUserSQL(ctx, client, &User{Email: "transient@example.com", PasswordHash: "h", TotalRecharged: 150})
	require.NoError(t, err)
	uNonRefunded, err := CreateUserSQL(ctx, client, &User{Email: "clean@example.com", PasswordHash: "h", TotalRecharged: 90})
	require.NoError(t, err)

	// uFull: one full refund (100) + one legacy full refund with refund_amount=0 (25) + subscription refund (50, must be ignored)
	insertTestPaymentOrder(t, db, uFull.ID, "balance", OrderStatusRefunded, 100, 100)
	insertTestPaymentOrder(t, db, uFull.ID, "balance", OrderStatusRefunded, 25, 0)
	insertTestPaymentOrder(t, db, uFull.ID, "subscription", OrderStatusRefunded, 50, 50)

	// uPartial: multi-partial cumulative refund (65 out of 100) + another partial refund over-clamped (120 > 50 -> cap 50)
	insertTestPaymentOrder(t, db, uPartial.ID, "balance", OrderStatusPartiallyRefunded, 100, 65)
	insertTestPaymentOrder(t, db, uPartial.ID, "balance", OrderStatusPartiallyRefunded, 50, 120)

	// uTransient:
	//  - order 1: already had 2 partial refunds settled (20 + 15 = 35), now has a 3rd REFUND_REQUESTED for 30
	//  - order 2: first-time REFUND_REQUESTED for 50 (priorRefundedAmount=0, no REFUND_SUCCESS -> must contribute 0!)
	//  - order 3: legacy PARTIALLY_REFUNDED order without REFUND_SUCCESS audit row, now in REFUND_PENDING with priorRefundedAmount=25
	ordMulti := insertTestPaymentOrder(t, db, uTransient.ID, "balance", OrderStatusRefundRequested, 100, 30)
	ordFirst := insertTestPaymentOrder(t, db, uTransient.ID, "balance", OrderStatusRefundRequested, 50, 50)
	ordLegacyPending := insertTestPaymentOrder(t, db, uTransient.ID, "balance", OrderStatusRefundPending, 60, 15)
	_, err = CreatePaymentAuditLog(ctx, client, &PaymentAuditLog{
		OrderID: fmt.Sprintf("%d", ordMulti),
		Action:  "REFUND_SUCCESS",
		Detail:  `{"refundAmount":20}`,
	})
	require.NoError(t, err)
	_, err = CreatePaymentAuditLog(ctx, client, &PaymentAuditLog{
		OrderID: fmt.Sprintf("%d", ordMulti),
		Action:  "REFUND_SUCCESS_2",
		Detail:  `{"refundAmount":15,"cumulativeRefundAmount":35}`,
	})
	require.NoError(t, err)
	_, err = CreatePaymentAuditLog(ctx, client, &PaymentAuditLog{
		OrderID: fmt.Sprintf("%d", ordFirst),
		Action:  "REFUND_REQUESTED",
		Detail:  `{"refundAmount":50,"priorRefundedAmount":0}`,
	})
	require.NoError(t, err)
	_, err = CreatePaymentAuditLog(ctx, client, &PaymentAuditLog{
		OrderID: fmt.Sprintf("%d", ordLegacyPending),
		Action:  "REFUND_PENDING_1",
		Detail:  `{"refundAmount":15,"priorRefundedAmount":25}`,
	})
	require.NoError(t, err)

	// uNonRefunded: completed order (90) + failed/pending orders -> must contribute 0
	insertTestPaymentOrder(t, db, uNonRefunded.ID, "balance", OrderStatusCompleted, 90, 0)
	insertTestPaymentOrder(t, db, uNonRefunded.ID, "balance", OrderStatusPending, 40, 0)

	totals, err := QuerySettledBalanceRefundTotalsByUserIDs(ctx, client, []int64{uFull.ID, uPartial.ID, uTransient.ID, uNonRefunded.ID, uFull.ID})
	require.NoError(t, err)

	require.True(t, decimal.NewFromInt(125).Equal(totals[uFull.ID]), "got %s", totals[uFull.ID])
	require.True(t, decimal.NewFromInt(115).Equal(totals[uPartial.ID]), "got %s", totals[uPartial.ID])
	require.True(t, decimal.NewFromInt(60).Equal(totals[uTransient.ID]), "got %s", totals[uTransient.ID])
	require.True(t, totals[uNonRefunded.ID].IsZero(), "got %s", totals[uNonRefunded.ID])

	// Verify NetRechargedAmount clamps over-refunds to 0.
	netFull, refFull := NetRechargedAmount(uFull.TotalRecharged, totals[uFull.ID])
	require.InDelta(t, 0.0, netFull, 1e-9)
	require.InDelta(t, 125.0, refFull, 1e-9)

	netPartial, refPartial := NetRechargedAmount(uPartial.TotalRecharged, totals[uPartial.ID])
	require.InDelta(t, 85.0, netPartial, 1e-9)
	require.InDelta(t, 115.0, refPartial, 1e-9)
}

type refundTestUserRepoStub struct {
	UserRepository
	users map[int64]*User
}

func (r *refundTestUserRepoStub) ListWithFilters(_ context.Context, params pagination.PaginationParams, _ UserListFilters) ([]User, *pagination.PaginationResult, error) {
	out := make([]User, 0, len(r.users))
	for _, u := range r.users {
		out = append(out, *u)
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.PageSize}, nil
}

func (r *refundTestUserRepoStub) GetByID(_ context.Context, id int64) (*User, error) {
	u, ok := r.users[id]
	if !ok {
		return nil, ErrUserNotFound
	}
	cp := *u
	return &cp, nil
}

func (r *refundTestUserRepoStub) GetByIDIncludeDeleted(ctx context.Context, id int64) (*User, error) {
	return r.GetByID(ctx, id)
}

func (r *refundTestUserRepoStub) GetLatestUsedAtByUserID(_ context.Context, _ int64) (*time.Time, error) {
	return nil, nil
}

func (r *refundTestUserRepoStub) GetLatestUsedAtByUserIDs(_ context.Context, _ []int64) (map[int64]*time.Time, error) {
	return map[int64]*time.Time{}, nil
}

func (r *refundTestUserRepoStub) Update(_ context.Context, user *User, _ UserUpdateFields) error {
	cp := *user
	r.users[user.ID] = &cp
	return nil
}

func (r *refundTestUserRepoStub) SetBalance(_ context.Context, id int64, balance float64) (BalanceChange, error) {
	u, ok := r.users[id]
	if !ok {
		return BalanceChange{}, ErrUserNotFound
	}
	old := u.Balance
	u.Balance = balance
	return BalanceChange{Old: old, New: balance}, nil
}

type refundTestRedeemRepoStub struct {
	RedeemCodeRepository
	grossByUser map[int64]float64
}

func (r *refundTestRedeemRepoStub) Create(_ context.Context, _ *RedeemCode) error {
	return nil
}

func (r *refundTestRedeemRepoStub) ListByUserPaginated(_ context.Context, _ int64, params pagination.PaginationParams, _ string) ([]RedeemCode, *pagination.PaginationResult, error) {
	return []RedeemCode{}, &pagination.PaginationResult{Total: 0, Page: params.Page, PageSize: params.PageSize}, nil
}

func (r *refundTestRedeemRepoStub) SumPositiveBalanceByUser(_ context.Context, userID int64) (float64, error) {
	return r.grossByUser[userID], nil
}

func TestAdminServiceDeductsRefundsFromUserAndBalanceHistoryDisplays(t *testing.T) {
	client, db := newRefundSummaryTestSQLite(t)
	ctx := context.Background()

	uFull, err := CreateUserSQL(ctx, client, &User{Email: "admin-full@example.com", PasswordHash: "h", TotalRecharged: 100})
	require.NoError(t, err)
	uPartial, err := CreateUserSQL(ctx, client, &User{Email: "admin-partial@example.com", PasswordHash: "h", TotalRecharged: 120})
	require.NoError(t, err)
	uClean, err := CreateUserSQL(ctx, client, &User{Email: "admin-clean@example.com", PasswordHash: "h", TotalRecharged: 80})
	require.NoError(t, err)

	insertTestPaymentOrder(t, db, uFull.ID, "balance", OrderStatusRefunded, 100, 100)
	insertTestPaymentOrder(t, db, uPartial.ID, "balance", OrderStatusPartiallyRefunded, 100, 40)
	insertTestPaymentOrder(t, db, uClean.ID, "balance", OrderStatusCompleted, 80, 0)

	svc := &adminServiceImpl{
		entClient: client,
		userRepo: &refundTestUserRepoStub{
			users: map[int64]*User{
				uFull.ID:    uFull,
				uPartial.ID: uPartial,
				uClean.ID:   uClean,
			},
		},
		redeemCodeRepo: &refundTestRedeemRepoStub{
			grossByUser: map[int64]float64{
				uFull.ID:    100,
				uPartial.ID: 120,
				uClean.ID:   80,
			},
		},
	}

	// 1. ListUsers deducts settled balance refunds in batch
	users, total, err := svc.ListUsers(ctx, 1, 20, UserListFilters{}, "created_at", "desc")
	require.NoError(t, err)
	require.Equal(t, int64(3), total)
	byID := make(map[int64]User, len(users))
	for _, u := range users {
		byID[u.ID] = u
	}
	require.InDelta(t, 0.0, byID[uFull.ID].TotalRecharged, 1e-9)
	require.InDelta(t, 100.0, byID[uFull.ID].RefundedAmount, 1e-9)
	require.InDelta(t, 80.0, byID[uPartial.ID].TotalRecharged, 1e-9)
	require.InDelta(t, 40.0, byID[uPartial.ID].RefundedAmount, 1e-9)
	require.InDelta(t, 80.0, byID[uClean.ID].TotalRecharged, 1e-9)
	require.InDelta(t, 0.0, byID[uClean.ID].RefundedAmount, 1e-9)

	// 2. GetUser and GetUserIncludeDeleted deduct settled refunds
	gotPartial, err := svc.GetUser(ctx, uPartial.ID)
	require.NoError(t, err)
	require.InDelta(t, 80.0, gotPartial.TotalRecharged, 1e-9)
	require.InDelta(t, 40.0, gotPartial.RefundedAmount, 1e-9)

	gotDeleted, err := svc.GetUserIncludeDeleted(ctx, uFull.ID)
	require.NoError(t, err)
	require.InDelta(t, 0.0, gotDeleted.TotalRecharged, 1e-9)
	require.InDelta(t, 100.0, gotDeleted.RefundedAmount, 1e-9)

	// 3. GetUserBalanceHistory & GetUserBalanceHistoryWithRefund deduct settled refunds
	_, _, netHistPartial, refundedPartial, err := svc.GetUserBalanceHistoryWithRefund(ctx, uPartial.ID, 1, 15, RedeemTypeBalance)
	require.NoError(t, err)
	require.InDelta(t, 80.0, netHistPartial, 1e-9)
	require.InDelta(t, 40.0, refundedPartial, 1e-9)

	_, _, netHistFull, err := svc.GetUserBalanceHistory(ctx, uFull.ID, 1, 15, RedeemTypePaymentBalance)
	require.NoError(t, err)
	require.InDelta(t, 0.0, netHistFull, 1e-9)

	_, _, netHistClean, refundedClean, err := svc.GetUserBalanceHistoryWithRefund(ctx, uClean.ID, 1, 15, RedeemTypeBalance)
	require.NoError(t, err)
	require.InDelta(t, 80.0, netHistClean, 1e-9)
	require.InDelta(t, 0.0, refundedClean, 1e-9)

	// 4. UpdateUser and UpdateUserBalance return net TotalRecharged & RefundedAmount consistently
	newName := "UpdatedPartial"
	updatedUser, err := svc.UpdateUser(ctx, uPartial.ID, &UpdateUserInput{Username: &newName})
	require.NoError(t, err)
	require.InDelta(t, 80.0, updatedUser.TotalRecharged, 1e-9)
	require.InDelta(t, 40.0, updatedUser.RefundedAmount, 1e-9)

	balUpdatedUser, err := svc.UpdateUserBalance(ctx, uPartial.ID, 55, "set", "audit set")
	require.NoError(t, err)
	require.InDelta(t, 55.0, balUpdatedUser.Balance, 1e-9)
	require.InDelta(t, 80.0, balUpdatedUser.TotalRecharged, 1e-9)
	require.InDelta(t, 40.0, balUpdatedUser.RefundedAmount, 1e-9)
}
