//go:build unit

package service

import (
	"context"
	stdsql "database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service/invoice"
	"github.com/stretchr/testify/require"
)

type refundHoldTestHarness struct {
	client          *dbent.Client
	userRepo        *m3AvailableBalanceUserRepo
	billingCache    *liveBalanceAdjustmentCacheStub
	authInvalidator *fakeAuthCacheInvalidator
	svc             *PaymentService
	inst            *PaymentProviderInstance
}

func newRefundHoldTestHarness(t *testing.T) *refundHoldTestHarness {
	t.Helper()
	return newRefundHoldTestHarnessWithClient(t, newPaymentConfigServiceTestClient(t))
}

func newSerializedRefundHoldTestHarness(t *testing.T) *refundHoldTestHarness {
	t.Helper()
	// SQLite lacks SELECT ... FOR UPDATE row locks; serializing pool connections
	// mirrors PostgreSQL's users FOR UPDATE row serialization without triggering
	// SQLite's deferred SHARED->RESERVED upgrade deadlock (SQLITE_LOCKED).
	dbName := fmt.Sprintf(
		"file:%s?mode=memory&cache=shared",
		strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()),
	)
	db, err := stdsql.Open("sqlite", dbName)
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)
	drv := dbent.OpenDB(dbent.DialectSQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, EnsurePaymentSQLiteTables(context.Background(), db))
	return newRefundHoldTestHarnessWithClient(t, client)
}

func newRefundHoldTestHarnessWithClient(t *testing.T, client *dbent.Client) *refundHoldTestHarness {
	t.Helper()
	ctx := context.Background()
	_, err := client.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action)")
	require.NoError(t, err)
	_, err = client.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS billing_balance_settlements (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			team_id INTEGER NULL,
			status INTEGER NOT NULL,
			hold_usd REAL NOT NULL DEFAULT 0,
			amount_usd REAL NOT NULL DEFAULT 0,
			request_fingerprint TEXT NULL,
			expires_at TIMESTAMP NULL
		)
	`)
	require.NoError(t, err)
	_, err = client.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS invoice_request_orders (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			payment_order_id INTEGER NOT NULL,
			active BOOLEAN NOT NULL DEFAULT TRUE
		)
	`)
	require.NoError(t, err)

	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:     payment.TypeStripe,
		Name:            "stripe-refund-hold-test",
		Config:          "{}",
		SupportedTypes:  "stripe",
		Enabled:         true,
		AllowUserRefund: true,
		RefundEnabled:   true,
	})
	require.NoError(t, err)

	cacheStub := &liveBalanceAdjustmentCacheStub{}
	billingCfg := &config.Config{Billing: config.BillingConfig{BalanceMergeSettlementEnabled: true}}
	billingCacheSvc := &BillingCacheService{cache: cacheStub, cfg: billingCfg}
	authInvalidator := &fakeAuthCacheInvalidator{}
	userRepo := &m3AvailableBalanceUserRepo{
		transactionalBalanceUserRepo: &transactionalBalanceUserRepo{client: client},
	}

	svc := &PaymentService{
		entClient:    client,
		userRepo:     userRepo,
		loadBalancer: &captureLoadBalancer{},
		redeemService: &RedeemService{
			billingCacheService:  billingCacheSvc,
			authCacheInvalidator: authInvalidator,
		},
	}

	return &refundHoldTestHarness{
		client:          client,
		userRepo:        userRepo,
		billingCache:    cacheStub,
		authInvalidator: authInvalidator,
		svc:             svc,
		inst:            inst,
	}
}

func (h *refundHoldTestHarness) createUser(t *testing.T, email string, balance float64, subsiteID *int64) *User {
	t.Helper()
	u, err := CreateUserSQL(context.Background(), h.client, &User{
		Email:        email,
		PasswordHash: "hash",
		Username:     email,
		Role:         RoleUser,
		Balance:      balance,
		SubsiteID:    subsiteID,
	})
	require.NoError(t, err)
	return u
}

func (h *refundHoldTestHarness) createOrder(t *testing.T, u *User, orderType, outTradeNo string, amount float64, subsiteID *int64) *PaymentOrder {
	t.Helper()
	now := time.Now().UTC()
	o, err := CreatePaymentOrder(context.Background(), h.client, &PaymentOrder{
		UserID:             u.ID,
		UserEmail:          u.Email,
		UserName:           u.Username,
		SubsiteID:          subsiteID,
		Amount:             amount,
		PayAmount:          amount,
		FeeRate:            0,
		RechargeCode:       "RC-" + outTradeNo,
		OutTradeNo:         outTradeNo,
		PaymentType:        payment.TypeStripe,
		PaymentTradeNo:     "pi_" + outTradeNo,
		OrderType:          orderType,
		Status:             OrderStatusCompleted,
		ExpiresAt:          now.Add(time.Hour),
		PaidAt:             &now,
		CompletedAt:        &now,
		ClientIP:           "127.0.0.1",
		SrcHost:            "api.example.com",
		ProviderInstanceID: testPtr(strconv.FormatInt(h.inst.ID, 10)),
		ProviderKey:        testPtr(payment.TypeStripe),
	})
	require.NoError(t, err)
	return o
}

type staticInvoiceOrderChecker struct {
	hasActive bool
}

func (c staticInvoiceOrderChecker) HasActiveInvoiceForOrder(context.Context, int64) (bool, error) {
	return c.hasActive, nil
}

func TestRefundHold_UserRequestFreezeUnsettledBlockAndCacheSync(t *testing.T) {
	ctx := context.Background()
	h := newRefundHoldTestHarness(t)
	user := h.createUser(t, "hold-user-1@example.com", 100, nil)
	order1 := h.createOrder(t, user, payment.OrderTypeBalance, "ord_hold_u1_1", 80, nil)
	order2 := h.createOrder(t, user, payment.OrderTypeBalance, "ord_hold_u1_2", 50, nil)

	// 1. Active unsettled personal settlement of $30 leaves available=$70 < $80 -> blocked!
	_, err := h.client.ExecContext(ctx, `
		INSERT INTO billing_balance_settlements (user_id, team_id, status, hold_usd, amount_usd, expires_at)
		VALUES ($1, NULL, 1, 30, 0, $2)
	`, user.ID, time.Now().UTC().Add(10*time.Minute))
	require.NoError(t, err)

	err = h.svc.RequestRefund(ctx, order1.ID, user.ID, "need refund")
	require.Error(t, err)
	require.Equal(t, "BALANCE_NOT_ENOUGH", infraerrors.Reason(err))

	uAfterBlocked, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 100.0, uAfterBlocked.Balance, 1e-9)
	require.InDelta(t, 0.0, uAfterBlocked.FrozenBalance, 1e-9)

	// 2. Once settlement completes (status=4), RequestRefund succeeds and atomically freezes $80.
	_, err = h.client.ExecContext(ctx, `UPDATE billing_balance_settlements SET status = 4 WHERE user_id = $1`, user.ID)
	require.NoError(t, err)

	require.NoError(t, h.svc.RequestRefund(ctx, order1.ID, user.ID, "need refund"))

	uAfterFreeze, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 20.0, uAfterFreeze.Balance, 1e-9)
	require.InDelta(t, 80.0, uAfterFreeze.FrozenBalance, 1e-9)

	// Live Redis balance cache deducted by 80 and API key auth cache invalidated.
	require.Equal(t, 1, h.billingCache.deductCalls)
	require.Contains(t, h.authInvalidator.invalidatedUserIDs, user.ID)

	activeReq, err := latestActiveRefundRequestAuditWithClient(ctx, h.client, order1.ID)
	require.NoError(t, err)
	require.NotNil(t, activeReq)
	require.InDelta(t, 80.0, activeReq.HeldBalanceAmount, 1e-9)

	// 3. Frozen $80 cannot be reused to submit a second $50 refund request (only $20 remains).
	err = h.svc.RequestRefund(ctx, order2.ID, user.ID, "second refund")
	require.Error(t, err)
	require.Equal(t, "BALANCE_NOT_ENOUGH", infraerrors.Reason(err))

	// 4. Rejecting order1 atomically unfreezes $80 back to balance and syncs caches.
	rej, err := h.svc.RejectRefundRequest(ctx, order1.ID, "rejected by admin", 99)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, rej.RestoredStatus)
	require.InDelta(t, 80.0, rej.ReleasedHeldBalance, 1e-9)

	uAfterReject, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 100.0, uAfterReject.Balance, 1e-9)
	require.InDelta(t, 0.0, uAfterReject.FrozenBalance, 1e-9)
	require.Equal(t, 1, h.billingCache.invalidateCalls, "positive unfreeze delta must invalidate balance cache")

	rejAudits, err := testListPaymentAuditLogsByAction(ctx, h.client, order1.ID, "REFUND_REJECTED")
	require.NoError(t, err)
	require.Len(t, rejAudits, 1)
	require.Contains(t, rejAudits[0].Detail, `"releasedHeldBalance":80`)
}

func TestRefundHold_ConcurrentDoubleRequestPreventsOverFreeze(t *testing.T) {
	ctx := context.Background()

	t.Run("two orders exceeding available balance", func(t *testing.T) {
		h := newSerializedRefundHoldTestHarness(t)
		user := h.createUser(t, "hold-race@example.com", 100, nil)
		order1 := h.createOrder(t, user, payment.OrderTypeBalance, "ord_hold_race_1", 80, nil)
		order2 := h.createOrder(t, user, payment.OrderTypeBalance, "ord_hold_race_2", 80, nil)

		errs := make([]error, 2)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for idx, oid := range []int64{order1.ID, order2.ID} {
			wg.Add(1)
			go func(i int, targetID int64) {
				defer wg.Done()
				<-start
				errs[i] = h.svc.RequestRefund(ctx, targetID, user.ID, "concurrent refund")
			}(idx, oid)
		}
		close(start)
		wg.Wait()

		var okCount, insufficientCount int
		for _, err := range errs {
			if err == nil {
				okCount++
			} else if infraerrors.Reason(err) == "BALANCE_NOT_ENOUGH" {
				insufficientCount++
			} else {
				t.Fatalf("unexpected error in concurrent refund hold race: %v", err)
			}
		}
		require.Equal(t, 1, okCount)
		require.Equal(t, 1, insufficientCount)

		uFinal, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 20.0, uFinal.Balance, 1e-9)
		require.InDelta(t, 80.0, uFinal.FrozenBalance, 1e-9)
	})

	t.Run("same order submitted concurrently twice freezes only once", func(t *testing.T) {
		h := newSerializedRefundHoldTestHarness(t)
		user := h.createUser(t, "hold-same-race@example.com", 200, nil)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_hold_same_race", 80, nil)

		errs := make([]error, 2)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for idx := 0; idx < 2; idx++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				errs[i] = h.svc.RequestRefund(ctx, order.ID, user.ID, "duplicate concurrent refund")
			}(idx)
		}
		close(start)
		wg.Wait()

		var okCount, statusErrCount int
		for _, err := range errs {
			if err == nil {
				okCount++
			} else if reason := infraerrors.Reason(err); reason == "CONFLICT" || reason == "INVALID_STATUS" {
				statusErrCount++
			} else {
				t.Fatalf("unexpected error in duplicate order refund race: %v", err)
			}
		}
		require.Equal(t, 1, okCount)
		require.Equal(t, 1, statusErrCount)

		uFinal, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 120.0, uFinal.Balance, 1e-9)
		require.InDelta(t, 80.0, uFinal.FrozenBalance, 1e-9)
	})
}

func TestRefundHold_ApproveFullPartialHigherAndNoDeductConservation(t *testing.T) {
	ctx := context.Background()

	t.Run("full approval consumes held without double deduction even when balance is 0", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		user := h.createUser(t, "hold-full@example.com", 100, nil)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_hold_full", 100, nil)
		require.NoError(t, h.svc.RequestRefund(ctx, order.ID, user.ID, "full refund"))

		uMid, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 0.0, uMid.Balance, 1e-9)
		require.InDelta(t, 100.0, uMid.FrozenBalance, 1e-9)

		restore := replacePaymentProviderFactoryForTest(t, &multiPartialRefundProvider{
			responses: []*payment.RefundResponse{{Status: payment.ProviderStatusSuccess, RefundID: "rf_full"}},
		})
		defer restore()

		plan, early, err := h.svc.PrepareRefund(ctx, order.ID, 100, "approve full", false, true)
		require.NoError(t, err)
		require.Nil(t, early, "must NOT require force when held covers full refund and balance==0")
		require.InDelta(t, 100.0, plan.HeldBalanceAmount, 1e-9)
		require.InDelta(t, 100.0, plan.HeldBalanceToConsume, 1e-9)
		require.InDelta(t, 0.0, plan.HeldBalanceToRelease, 1e-9)
		require.InDelta(t, 0.0, plan.BalanceToDeduct, 1e-9)

		res, err := h.svc.ExecuteRefund(ctx, plan)
		require.NoError(t, err)
		require.True(t, res.Success)
		require.InDelta(t, 100.0, res.BalanceDeducted, 1e-9)

		uFinal, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 0.0, uFinal.Balance, 1e-9)
		require.InDelta(t, 0.0, uFinal.FrozenBalance, 1e-9)

		audits, err := testListPaymentAuditLogsByAction(ctx, h.client, order.ID, "REFUND_SUCCESS")
		require.NoError(t, err)
		require.Len(t, audits, 1)
		require.Contains(t, audits[0].Detail, `"balanceDeducted":100`)
		require.Contains(t, audits[0].Detail, `"heldBalanceConsumed":100`)
	})

	t.Run("partial approval consumes approved amount and releases excess held back to balance", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		user := h.createUser(t, "hold-partial@example.com", 100, nil)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_hold_partial", 100, nil)
		require.NoError(t, h.svc.RequestRefund(ctx, order.ID, user.ID, "partial approve"))

		restore := replacePaymentProviderFactoryForTest(t, &multiPartialRefundProvider{
			responses: []*payment.RefundResponse{{Status: payment.ProviderStatusSuccess, RefundID: "rf_part"}},
		})
		defer restore()

		plan, early, err := h.svc.PrepareRefund(ctx, order.ID, 60, "approve 60", false, true)
		require.NoError(t, err)
		require.Nil(t, early)
		require.InDelta(t, 100.0, plan.HeldBalanceAmount, 1e-9)
		require.InDelta(t, 60.0, plan.HeldBalanceToConsume, 1e-9)
		require.InDelta(t, 40.0, plan.HeldBalanceToRelease, 1e-9)
		require.InDelta(t, 0.0, plan.BalanceToDeduct, 1e-9)

		res, err := h.svc.ExecuteRefund(ctx, plan)
		require.NoError(t, err)
		require.True(t, res.Success)
		require.InDelta(t, 60.0, res.BalanceDeducted, 1e-9)

		uFinal, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 40.0, uFinal.Balance, 1e-9)
		require.InDelta(t, 0.0, uFinal.FrozenBalance, 1e-9)
		require.GreaterOrEqual(t, h.billingCache.invalidateCalls, 1, "excess release +40 must invalidate balance cache")
	})

	t.Run("higher approval consumes held plus only delta from balance", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		subID := int64(7)
		user := h.createUser(t, "hold-higher@example.com", 100, &subID)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_hold_higher", 100, &subID)

		_, err := h.svc.SubmitSubsiteRefundRequest(ctx, subID, 10, order.ID, 40, "req 40", "key-higher-1")
		require.NoError(t, err)

		// Now balance=60, frozen=40. Admin approves 70 -> consume 40 held + deduct 30 delta -> balance=30, frozen=0!
		restore := replacePaymentProviderFactoryForTest(t, &multiPartialRefundProvider{
			responses: []*payment.RefundResponse{{Status: payment.ProviderStatusSuccess, RefundID: "rf_higher"}},
		})
		defer restore()

		plan, early, err := h.svc.PrepareRefund(ctx, order.ID, 70, "approve 70", false, true)
		require.NoError(t, err)
		require.Nil(t, early)
		require.InDelta(t, 40.0, plan.HeldBalanceToConsume, 1e-9)
		require.InDelta(t, 30.0, plan.BalanceToDeduct, 1e-9)

		res, err := h.svc.ExecuteRefund(ctx, plan)
		require.NoError(t, err)
		require.True(t, res.Success)
		require.InDelta(t, 70.0, res.BalanceDeducted, 1e-9)

		uFinal, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 30.0, uFinal.Balance, 1e-9)
		require.InDelta(t, 0.0, uFinal.FrozenBalance, 1e-9)
	})

	t.Run("deduct=false releases full held back to balance on approval", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		user := h.createUser(t, "hold-nodeduct@example.com", 100, nil)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_hold_nodeduct", 50, nil)
		require.NoError(t, h.svc.RequestRefund(ctx, order.ID, user.ID, "no deduct"))

		restore := replacePaymentProviderFactoryForTest(t, &multiPartialRefundProvider{
			responses: []*payment.RefundResponse{{Status: payment.ProviderStatusSuccess, RefundID: "rf_nodeduct"}},
		})
		defer restore()

		plan, early, err := h.svc.PrepareRefund(ctx, order.ID, 50, "waive deduction", false, false)
		require.NoError(t, err)
		require.Nil(t, early)
		require.InDelta(t, 50.0, plan.HeldBalanceAmount, 1e-9)
		require.InDelta(t, 0.0, plan.HeldBalanceToConsume, 1e-9)
		require.InDelta(t, 50.0, plan.HeldBalanceToRelease, 1e-9)

		res, err := h.svc.ExecuteRefund(ctx, plan)
		require.NoError(t, err)
		require.True(t, res.Success)
		require.InDelta(t, 0.0, res.BalanceDeducted, 1e-9)

		uFinal, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 100.0, uFinal.Balance, 1e-9)
		require.InDelta(t, 0.0, uFinal.FrozenBalance, 1e-9)
	})
}

func TestRefundHold_AsyncPendingSettleAndFailureRelease(t *testing.T) {
	ctx := context.Background()

	t.Run("async REFUND_PENDING keeps hold frozen until QueryAndFinalizeRefund succeeds", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		user := h.createUser(t, "hold-pending-ok@example.com", 100, nil)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_hold_pend_ok", 100, nil)
		require.NoError(t, h.svc.RequestRefund(ctx, order.ID, user.ID, "async ok"))

		restorePend := replacePaymentProviderFactoryForTest(t, &multiPartialRefundProvider{
			responses: []*payment.RefundResponse{{Status: payment.ProviderStatusPending, RefundID: "rf_pend_ok"}},
		})
		plan, early, err := h.svc.PrepareRefund(ctx, order.ID, 60, "approve 60 async", false, true)
		require.NoError(t, err)
		require.Nil(t, early)

		pendRes, err := h.svc.ExecuteRefund(ctx, plan)
		restorePend()
		require.NoError(t, err)
		require.False(t, pendRes.Success)

		// Hold remains frozen while REFUND_PENDING.
		uPend, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 0.0, uPend.Balance, 1e-9)
		require.InDelta(t, 100.0, uPend.FrozenBalance, 1e-9)

		// Provider confirms SUCCESS -> consumes 60, releases 40 to balance.
		restoreDone := replacePaymentProviderFactoryForTest(t, &refundQueryProviderTestDouble{
			refundResponse: &payment.RefundResponse{Status: payment.ProviderStatusSuccess, RefundID: "rf_pend_ok"},
		})
		defer restoreDone()

		finalRes, err := h.svc.QueryAndFinalizeRefund(ctx, order.ID)
		require.NoError(t, err)
		require.True(t, finalRes.Success)
		require.InDelta(t, 60.0, finalRes.BalanceDeducted, 1e-9)

		uFinal, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 40.0, uFinal.Balance, 1e-9)
		require.InDelta(t, 0.0, uFinal.FrozenBalance, 1e-9)
	})

	t.Run("async REFUND_PENDING failure releases both extra deduction and held balance", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		subID := int64(7)
		user := h.createUser(t, "hold-pending-fail@example.com", 100, &subID)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_hold_pend_fail", 100, &subID)

		_, err := h.svc.SubmitSubsiteRefundRequest(ctx, subID, 10, order.ID, 40, "req 40", "key-pend-fail")
		require.NoError(t, err)

		restorePend := replacePaymentProviderFactoryForTest(t, &multiPartialRefundProvider{
			responses: []*payment.RefundResponse{{Status: payment.ProviderStatusPending, RefundID: "rf_pend_fail"}},
		})
		plan, early, err := h.svc.PrepareRefund(ctx, order.ID, 70, "approve 70 async fail", false, true)
		require.NoError(t, err)
		require.Nil(t, early)

		pendRes, err := h.svc.ExecuteRefund(ctx, plan)
		restorePend()
		require.NoError(t, err)
		require.False(t, pendRes.Success)

		// While pending: 40 frozen + 30 deducted from balance -> balance=30, frozen=40.
		uPend, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 30.0, uPend.Balance, 1e-9)
		require.InDelta(t, 40.0, uPend.FrozenBalance, 1e-9)

		// Provider confirms FAILED -> releases 30 extra + unfreezes 40 -> balance=100, frozen=0!
		restoreFail := replacePaymentProviderFactoryForTest(t, &refundQueryProviderTestDouble{
			refundResponse: &payment.RefundResponse{Status: payment.ProviderStatusFailed, RefundID: "rf_pend_fail"},
		})
		defer restoreFail()

		failRes, err := h.svc.QueryAndFinalizeRefund(ctx, order.ID)
		require.NoError(t, err)
		require.False(t, failRes.Success)

		uFinal, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 100.0, uFinal.Balance, 1e-9)
		require.InDelta(t, 0.0, uFinal.FrozenBalance, 1e-9)

		audits, err := testListPaymentAuditLogsByAction(ctx, h.client, order.ID, "REFUND_FAILED")
		require.NoError(t, err)
		require.Len(t, audits, 1)
		require.Contains(t, audits[0].Detail, `"balanceReleased":30`)
		require.Contains(t, audits[0].Detail, `"heldBalanceReleased":40`)
	})
}

func TestRefundHold_EarlyAbortGatewayFailureAndRollbackMarkerRecovery(t *testing.T) {
	ctx := context.Background()

	t.Run("pre-gateway early abort keeps hold frozen while order stays REFUND_REQUESTED", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		user := h.createUser(t, "hold-early-abort@example.com", 100, nil)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_hold_early", 50, nil)
		require.NoError(t, h.svc.RequestRefund(ctx, order.ID, user.ID, "early abort"))

		// Wipe payment_trade_no to force pre-gateway abort + restoreStatus.
		_, err := h.client.ExecContext(ctx, `UPDATE payment_orders SET payment_trade_no = '' WHERE id = $1`, order.ID)
		require.NoError(t, err)

		plan, early, err := h.svc.PrepareRefund(ctx, order.ID, 50, "approve missing trade no", false, true)
		require.NoError(t, err)
		require.Nil(t, early)

		_, err = h.svc.ExecuteRefund(ctx, plan)
		require.Error(t, err)

		reloaded, err := GetPaymentOrderByID(ctx, h.client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusRefundRequested, reloaded.Status)

		uMid, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 50.0, uMid.Balance, 1e-9)
		require.InDelta(t, 50.0, uMid.FrozenBalance, 1e-9)

		// Subsequent rejection releases the preserved hold cleanly.
		_, err = h.svc.RejectRefundRequest(ctx, order.ID, "reject after missing trade no", 1)
		require.NoError(t, err)
		uFinal, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 100.0, uFinal.Balance, 1e-9)
		require.InDelta(t, 0.0, uFinal.FrozenBalance, 1e-9)
	})

	t.Run("gateway failure on PARTIALLY_REFUNDED follow-up request releases hold when leaving REFUND_REQUESTED", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		subID := int64(7)
		user := h.createUser(t, "hold-part-gwfail@example.com", 100, &subID)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_hold_part_gwfail", 100, &subID)

		// First partial refund $40 succeeds -> balance=60, frozen=0, status=PARTIALLY_REFUNDED(40).
		restore1 := replacePaymentProviderFactoryForTest(t, &multiPartialRefundProvider{
			responses: []*payment.RefundResponse{{Status: payment.ProviderStatusSuccess, RefundID: "rf_p1"}},
		})
		p1, early, err := h.svc.PrepareRefund(ctx, order.ID, 40, "part 1", false, true)
		require.NoError(t, err)
		require.Nil(t, early)
		res1, err := h.svc.ExecuteRefund(ctx, p1)
		restore1()
		require.NoError(t, err)
		require.True(t, res1.Success)

		// Second request $30 freezes $30 -> balance=30, frozen=30.
		_, err = h.svc.SubmitSubsiteRefundRequest(ctx, subID, 10, order.ID, 30, "part 2", "key-part-gwfail")
		require.NoError(t, err)
		uHeld, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 30.0, uHeld.Balance, 1e-9)
		require.InDelta(t, 30.0, uHeld.FrozenBalance, 1e-9)

		// Gateway confirms FAILED -> order leaves REFUND_REQUESTED back to PARTIALLY_REFUNDED(40) and releases $30 hold!
		restoreFail := replacePaymentProviderFactoryForTest(t, &multiPartialRefundProvider{
			responses: []*payment.RefundResponse{{Status: payment.ProviderStatusFailed}},
		})
		defer restoreFail()
		p2, early, err := h.svc.PrepareRefund(ctx, order.ID, 30, "approve part 2", false, true)
		require.NoError(t, err)
		require.Nil(t, early)
		res2, err := h.svc.ExecuteRefund(ctx, p2)
		require.NoError(t, err)
		require.False(t, res2.Success)

		reloaded, err := GetPaymentOrderByID(ctx, h.client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusPartiallyRefunded, reloaded.Status)
		require.InDelta(t, 40.0, reloaded.RefundAmount, 1e-9)

		uFinal, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 60.0, uFinal.Balance, 1e-9)
		require.InDelta(t, 0.0, uFinal.FrozenBalance, 1e-9)
	})

	t.Run("rollback failure persists heldBalanceAmount marker and retry settles without double deduction", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		subID := int64(7)
		user := h.createUser(t, "hold-rb-fail@example.com", 100, &subID)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_hold_rb_fail", 100, &subID)

		_, err := h.svc.SubmitSubsiteRefundRequest(ctx, subID, 10, order.ID, 40, "req 40", "key-rb-fail")
		require.NoError(t, err)

		// Replace userRepo with failOnceUpdateBalanceUserRepo so rollback of the $30 extra debit fails.
		failRepo := &failOnceUpdateBalanceUserRepo{
			transactionalBalanceUserRepo: &transactionalBalanceUserRepo{client: h.client},
			failUpdateBalance:            true,
		}
		h.svc.userRepo = failRepo
		h.svc.SetLedgerService(nil)

		prov := &multiPartialRefundProvider{
			responses: []*payment.RefundResponse{
				nil,
				{Status: payment.ProviderStatusSuccess, RefundID: "rf_rb_retry_ok"},
			},
			errs: []error{
				errors.New("gateway timeout"),
				nil,
			},
		}
		restore := replacePaymentProviderFactoryForTest(t, prov)
		defer restore()

		// Attempt 1 (70 = 40 held + 30 extra): gateway fails, rollback fails -> REFUND_FAILED + rollback marker.
		p1, early, err := h.svc.PrepareRefund(ctx, order.ID, 70, "approve 70", false, true)
		require.NoError(t, err)
		require.Nil(t, early)
		_, err = h.svc.ExecuteRefund(ctx, p1)
		require.Error(t, err)

		reloadedFailed, err := GetPaymentOrderByID(ctx, h.client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusRefundFailed, reloadedFailed.Status)

		marker, hasMarker, err := h.svc.activeRefundRollbackMarker(ctx, order.ID)
		require.NoError(t, err)
		require.True(t, hasMarker)
		require.InDelta(t, 30.0, marker.BalanceDeducted, 1e-9)
		require.InDelta(t, 40.0, marker.HeldBalanceAmount, 1e-9)

		// Attempt 2 from REFUND_FAILED: succeeds, settles held $40 + retained $30 (no second debit!).
		failRepo.failUpdateBalance = false
		p2, early, err := h.svc.PrepareRefund(ctx, order.ID, 70, "retry 70", false, true)
		require.NoError(t, err)
		require.Nil(t, early)
		require.InDelta(t, 40.0, p2.HeldBalanceAmount, 1e-9)
		require.InDelta(t, 30.0, p2.BalanceToDeduct, 1e-9)

		res2, err := h.svc.ExecuteRefund(ctx, p2)
		require.NoError(t, err)
		require.True(t, res2.Success)
		require.InDelta(t, 70.0, res2.BalanceDeducted, 1e-9)

		uFinal, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 30.0, uFinal.Balance, 1e-9)
		require.InDelta(t, 0.0, uFinal.FrozenBalance, 1e-9)

		_, stillHasMarker, err := h.svc.activeRefundRollbackMarker(ctx, order.ID)
		require.NoError(t, err)
		require.False(t, stillHasMarker, "rollback marker must be consumed on successful retry")
	})
}

func TestRefundHold_SubsiteSubscriptionLegacyAndInvoiceTOCTOU(t *testing.T) {
	ctx := context.Background()
	h := newRefundHoldTestHarness(t)
	subID := int64(7)
	user := h.createUser(t, "hold-misc@example.com", 0, &subID)

	// 1. Subsite balance order with balance=0 is strictly rejected with 400 BALANCE_NOT_ENOUGH.
	balOrder := h.createOrder(t, user, payment.OrderTypeBalance, "ord_sub_bal_zero", 50, &subID)
	_, err := h.svc.SubmitSubsiteRefundRequest(ctx, subID, 10, balOrder.ID, 50, "too low", "key-sub-bal-0")
	require.Error(t, err)
	require.Equal(t, "BALANCE_NOT_ENOUGH", infraerrors.Reason(err))

	// 2. Subsite subscription order with balance=0 succeeds WITHOUT freezing balance.
	subOrder := h.createOrder(t, user, payment.OrderTypeSubscription, "ord_sub_plan_zero", 50, &subID)
	subOut, err := h.svc.SubmitSubsiteRefundRequest(ctx, subID, 10, subOrder.ID, 50, "sub refund", "key-sub-plan-0")
	require.NoError(t, err)
	require.Equal(t, OrderStatusRefundRequested, subOut.Order.Status)
	uSub, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 0.0, uSub.Balance, 1e-9)
	require.InDelta(t, 0.0, uSub.FrozenBalance, 1e-9)

	// 3. Legacy REFUND_REQUESTED order (heldBalanceAmount absent / 0) rejects and approves cleanly.
	_, err = h.client.ExecContext(ctx, `UPDATE users SET balance = 100, frozen_balance = 0 WHERE id = $1`, user.ID)
	require.NoError(t, err)
	legacyOrder := h.createOrder(t, user, payment.OrderTypeBalance, "ord_legacy_req", 40, &subID)
	_, err = h.client.ExecContext(ctx, `UPDATE payment_orders SET status = $1, refund_amount = 40 WHERE id = $2`, OrderStatusRefundRequested, legacyOrder.ID)
	require.NoError(t, err)
	_, err = CreatePaymentAuditLog(ctx, h.client, &PaymentAuditLog{
		OrderID:  strconv.FormatInt(legacyOrder.ID, 10),
		Action:   "REFUND_REQUESTED",
		Operator: fmt.Sprintf("user:%d", user.ID),
		Detail:   `{"amount":40,"requestedAmount":40,"priorRefundedAmount":0,"priorStatus":"COMPLETED","reason":"legacy"}`,
	})
	require.NoError(t, err)

	rejLegacy, err := h.svc.RejectRefundRequest(ctx, legacyOrder.ID, "reject legacy", 1)
	require.NoError(t, err)
	require.Zero(t, rejLegacy.ReleasedHeldBalance)
	uAfterLegacyRej, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 100.0, uAfterLegacyRej.Balance, 1e-9)
	require.InDelta(t, 0.0, uAfterLegacyRej.FrozenBalance, 1e-9)

	// 4. Active invoice TOCTOU check inside tx blocks RequestRefund and SubmitSubsiteRefundRequest without freezing.
	invOrder := h.createOrder(t, user, payment.OrderTypeBalance, "ord_inv_toctou", 30, &subID)
	h.svc.SetInvoiceChecker(staticInvoiceOrderChecker{hasActive: false})
	_, err = h.client.ExecContext(ctx, `INSERT INTO invoice_request_orders (payment_order_id, active) VALUES ($1, TRUE)`, invOrder.ID)
	require.NoError(t, err)

	err = h.svc.RequestRefund(ctx, invOrder.ID, user.ID, "race invoice")
	require.ErrorIs(t, err, invoice.ErrInvoiceOrderHasActive)
	_, err = h.svc.SubmitSubsiteRefundRequest(ctx, subID, 10, invOrder.ID, 30, "race invoice", "key-inv-toctou")
	require.ErrorIs(t, err, invoice.ErrInvoiceOrderHasActive)

	uAfterInv, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 100.0, uAfterInv.Balance, 1e-9)
	require.InDelta(t, 0.0, uAfterInv.FrozenBalance, 1e-9)

	// 5. Verify GetOrdersRefundMeta exposes held_balance_amount only while REFUND_REQUESTED.
	metaOrder := h.createOrder(t, user, payment.OrderTypeBalance, "ord_meta_held", 25, nil)
	require.NoError(t, h.svc.RequestRefund(ctx, metaOrder.ID, user.ID, "check meta"))
	reloadedMeta, err := GetPaymentOrderByID(ctx, h.client, metaOrder.ID)
	require.NoError(t, err)
	metaMap, err := h.svc.GetOrdersRefundMeta(ctx, []*PaymentOrder{reloadedMeta})
	require.NoError(t, err)
	require.InDelta(t, 25.0, metaMap[metaOrder.ID].HeldBalanceAmount, 1e-9)

	// Silence unused json/stdsql check in case of build permutations
	_ = json.Valid([]byte("{}"))
	_ = stdsql.ErrNoRows
	_ = strings.TrimSpace("")
}

type refundHoldFenceCacheStub struct {
	*liveBalanceAdjustmentCacheStub
	mu           sync.Mutex
	acquireOK    bool
	acquireErr   error
	events       []string
	activeByUser map[int64]bool
}

func (c *refundHoldFenceCacheStub) DeductUserBalance(ctx context.Context, userID int64, amount float64) error {
	c.mu.Lock()
	c.events = append(c.events, "sync_live_balance")
	c.mu.Unlock()
	return c.liveBalanceAdjustmentCacheStub.DeductUserBalance(ctx, userID, amount)
}

func (c *refundHoldFenceCacheStub) AdjustLiveBalance(ctx context.Context, userID int64, eventID string, delta float64) (LiveBalanceResult, error) {
	c.mu.Lock()
	c.events = append(c.events, "sync_live_balance")
	c.mu.Unlock()
	return c.liveBalanceAdjustmentCacheStub.AdjustLiveBalance(ctx, userID, eventID, delta)
}

func (c *refundHoldFenceCacheStub) AcquireInflightBalanceFence(_ context.Context, userID int64, _ string, _ time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, "acquire_fence")
	if c.acquireErr != nil {
		return false, c.acquireErr
	}
	if !c.acquireOK {
		return false, nil
	}
	if c.activeByUser == nil {
		c.activeByUser = make(map[int64]bool)
	}
	if c.activeByUser[userID] {
		return false, nil
	}
	c.activeByUser[userID] = true
	return true, nil
}

func (c *refundHoldFenceCacheStub) ReleaseInflightBalanceFence(_ context.Context, userID int64, _ string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, "release_fence")
	delete(c.activeByUser, userID)
	return nil
}

type refundHoldConcurrencyReaderStub struct {
	mu     sync.Mutex
	active int
	err    error
	events *[]string
}

func (r *refundHoldConcurrencyReaderStub) GetUserConcurrency(_ context.Context, _ int64) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.events != nil {
		*r.events = append(*r.events, "get_concurrency")
	}
	return r.active, r.err
}

func TestRefundHold_DekkerInflightBalanceFence(t *testing.T) {
	ctx := context.Background()
	subID := int64(7)

	t.Run("active gateway concurrency rejects and releases fence for user and subsite", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		user := h.createUser(t, "fence-active@example.com", 100, &subID)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_fence_active", 40, &subID)

		fenceCache := &refundHoldFenceCacheStub{
			liveBalanceAdjustmentCacheStub: h.billingCache,
			acquireOK:                      true,
		}
		h.svc.redeemService.billingCacheService = &BillingCacheService{
			cache: fenceCache,
			cfg:   &config.Config{Billing: config.BillingConfig{BalanceMergeSettlementEnabled: true}},
		}
		conc := &refundHoldConcurrencyReaderStub{active: 1, events: &fenceCache.events}
		h.svc.SetConcurrencyService(conc)

		err := h.svc.RequestRefund(ctx, order.ID, user.ID, "active request")
		require.ErrorIs(t, err, ErrUserInflightRequestsActive)
		_, err = h.svc.SubmitSubsiteRefundRequest(ctx, subID, 10, order.ID, 40, "active request", "key-fence-active")
		require.ErrorIs(t, err, ErrUserInflightRequestsActive)

		require.Empty(t, fenceCache.activeByUser, "fence must be released after concurrency rejection")
		uAfter, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 100.0, uAfter.Balance, 1e-9)
		require.InDelta(t, 0.0, uAfter.FrozenBalance, 1e-9)
	})

	t.Run("concurrency lookup error fails closed and releases fence", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		user := h.createUser(t, "fence-err@example.com", 100, nil)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_fence_err", 40, nil)

		fenceCache := &refundHoldFenceCacheStub{
			liveBalanceAdjustmentCacheStub: h.billingCache,
			acquireOK:                      true,
		}
		h.svc.redeemService.billingCacheService = &BillingCacheService{
			cache: fenceCache,
			cfg:   &config.Config{Billing: config.BillingConfig{BalanceMergeSettlementEnabled: true}},
		}
		h.svc.SetConcurrencyService(&refundHoldConcurrencyReaderStub{err: errors.New("redis timeout")})

		err := h.svc.RequestRefund(ctx, order.ID, user.ID, "redis down")
		require.ErrorIs(t, err, ErrServiceUnavailable)
		require.Empty(t, fenceCache.activeByUser)
	})

	t.Run("happy path releases fence strictly after post-commit live balance sync", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		user := h.createUser(t, "fence-order@example.com", 100, &subID)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_fence_order", 40, &subID)

		fenceCache := &refundHoldFenceCacheStub{
			liveBalanceAdjustmentCacheStub: h.billingCache,
			acquireOK:                      true,
		}
		h.svc.redeemService.billingCacheService = &BillingCacheService{
			cache: fenceCache,
			cfg:   &config.Config{Billing: config.BillingConfig{BalanceMergeSettlementEnabled: true}},
		}
		h.svc.SetConcurrencyService(&refundHoldConcurrencyReaderStub{active: 0, events: &fenceCache.events})

		_, err := h.svc.SubmitSubsiteRefundRequest(ctx, subID, 10, order.ID, 40, "clean request", "key-fence-ok")
		require.NoError(t, err)
		require.Equal(t, []string{"acquire_fence", "get_concurrency", "sync_live_balance", "release_fence"}, fenceCache.events)
	})
}

func TestRefundHold_PrepareRefundChecksNetEquityEvenWhenHeldCoversRefund(t *testing.T) {
	ctx := context.Background()

	t.Run("negative balance after hold requires force even when held == refundAmount", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		user := h.createUser(t, "equity-neg@example.com", 100, nil)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_equity_neg", 100, nil)
		require.NoError(t, h.svc.RequestRefund(ctx, order.ID, user.ID, "full hold"))

		// Simulate balance becoming negative (-$80) while refund request awaits approval.
		_, err := h.client.ExecContext(ctx, `UPDATE users SET balance = -80 WHERE id = $1`, user.ID)
		require.NoError(t, err)

		plan, early, err := h.svc.PrepareRefund(ctx, order.ID, 100, "approve", false, true)
		require.NoError(t, err)
		require.Nil(t, plan)
		require.NotNil(t, early)
		require.False(t, early.Success)
		require.True(t, early.RequireForce, "net equity -80 + 100 = 20 < 100 must require force")

		// With force=true, approval proceeds consuming held without extra balance debit.
		planForce, earlyForce, err := h.svc.PrepareRefund(ctx, order.ID, 100, "force approve", true, true)
		require.NoError(t, err)
		require.Nil(t, earlyForce)
		require.NotNil(t, planForce)
		require.InDelta(t, 0.0, planForce.BalanceToDeduct, 1e-9)
		require.InDelta(t, 100.0, planForce.HeldBalanceToConsume, 1e-9)
	})

	t.Run("unsettled personal settlement after hold requires force even when held == refundAmount", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		user := h.createUser(t, "equity-unsettled@example.com", 100, nil)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_equity_unsettled", 100, nil)
		require.NoError(t, h.svc.RequestRefund(ctx, order.ID, user.ID, "full hold"))

		// Insert $30 unsettled settlement -> net equity = 0 - 30 + 100 = 70 < 100.
		_, err := h.client.ExecContext(ctx, `
			INSERT INTO billing_balance_settlements (user_id, team_id, status, hold_usd, amount_usd, request_fingerprint, expires_at)
			VALUES ($1, NULL, 2, 0, 30, 'fp-equity', $2)
		`, user.ID, time.Now().UTC().Add(time.Hour))
		require.NoError(t, err)

		plan, early, err := h.svc.PrepareRefund(ctx, order.ID, 100, "approve", false, true)
		require.NoError(t, err)
		require.Nil(t, plan)
		require.NotNil(t, early)
		require.True(t, early.RequireForce)
	})
}

func TestRefundHold_BlocksProvisionalDepositAsyncBillingAndSubsiteCryptoOrDisabledProvider(t *testing.T) {
	ctx := context.Background()
	subID := int64(7)

	t.Run("provisional credited deposit blocks both user and subsite refund freeze", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		_, err := h.client.ExecContext(ctx, `
			CREATE TABLE IF NOT EXISTS deposit_transactions (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				order_id INTEGER NULL,
				chain TEXT NOT NULL DEFAULT 'bsc',
				to_address TEXT NOT NULL DEFAULT '',
				provisional BOOLEAN NOT NULL DEFAULT FALSE,
				status TEXT NOT NULL DEFAULT 'credited',
				revoked_at TIMESTAMP NULL
			);
			CREATE TABLE IF NOT EXISTS deposit_addresses (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				user_id INTEGER NOT NULL,
				chain TEXT NOT NULL,
				address TEXT NOT NULL
			);
		`)
		require.NoError(t, err)

		user := h.createUser(t, "prov-block@example.com", 100, &subID)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_prov_block", 40, &subID)
		_, err = h.client.ExecContext(ctx, `
			INSERT INTO deposit_transactions (order_id, chain, to_address, provisional, status, revoked_at)
			VALUES ($1, 'bsc', '0xabc', TRUE, 'credited', NULL)
		`, order.ID)
		require.NoError(t, err)

		err = h.svc.RequestRefund(ctx, order.ID, user.ID, "provisional check")
		require.ErrorIs(t, err, ErrSubsiteProvisionalDepositPending)
		_, err = h.svc.SubmitSubsiteRefundRequest(ctx, subID, 10, order.ID, 40, "provisional check", "key-prov-block")
		require.ErrorIs(t, err, ErrSubsiteProvisionalDepositPending)

		uAfter, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 100.0, uAfter.Balance, 1e-9)
		require.InDelta(t, 0.0, uAfter.FrozenBalance, 1e-9)
	})

	t.Run("provisional deposit with NULL order_id blocks via family-aware EVM case-insensitive and Solana exact-case deposit_addresses join", func(t *testing.T) {
		createDepositTables := func(t *testing.T, h *refundHoldTestHarness) {
			t.Helper()
			_, err := h.client.ExecContext(ctx, `
				CREATE TABLE IF NOT EXISTS deposit_transactions (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					order_id INTEGER NULL,
					chain TEXT NOT NULL DEFAULT 'bsc',
					to_address TEXT NOT NULL DEFAULT '',
					provisional BOOLEAN NOT NULL DEFAULT FALSE,
					status TEXT NOT NULL DEFAULT 'credited',
					revoked_at TIMESTAMP NULL
				);
				CREATE TABLE IF NOT EXISTS deposit_addresses (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					user_id INTEGER NOT NULL,
					chain TEXT NOT NULL,
					address TEXT NOT NULL
				);
			`)
			require.NoError(t, err)
		}

		const (
			evmChecksum = "0xAbCdEf0123456789aBcDeF0123456789AbCdEf01"
			evmLower    = "0xabcdef0123456789abcdef0123456789abcdef01"
			solExact    = "7xKXtg2CW87d97TXJSDpbD5jBkheTqA83TZRuJosgAsU"
			solWrong    = "7xkxtg2cw87d97txjsdpbd5jbkhetqa83tzrujosgasu"
		)

		for _, evmChain := range []string{"bsc", "ethereum", "plasma"} {
			t.Run("evm_"+evmChain+"_eip55_vs_lowercase", func(t *testing.T) {
				h := newRefundHoldTestHarness(t)
				createDepositTables(t, h)
				user := h.createUser(t, "prov-evm-"+evmChain+"@example.com", 100, &subID)
				order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_prov_evm_"+evmChain, 40, &subID)

				_, err := h.client.ExecContext(ctx, `
					INSERT INTO deposit_addresses (user_id, chain, address)
					VALUES ($1, 'evm', $2)
				`, user.ID, evmChecksum)
				require.NoError(t, err)
				_, err = h.client.ExecContext(ctx, `
					INSERT INTO deposit_transactions (order_id, chain, to_address, provisional, status, revoked_at)
					VALUES (NULL, $1, $2, TRUE, 'credited', NULL)
				`, evmChain, evmLower)
				require.NoError(t, err)

				err = h.svc.RequestRefund(ctx, order.ID, user.ID, "evm null order provisional")
				require.ErrorIs(t, err, ErrSubsiteProvisionalDepositPending)
				_, err = h.svc.SubmitSubsiteRefundRequest(ctx, subID, 10, order.ID, 40, "evm null order provisional", "key-prov-evm-"+evmChain)
				require.ErrorIs(t, err, ErrSubsiteProvisionalDepositPending)
			})
		}

		t.Run("solana_exact_case_blocks", func(t *testing.T) {
			h := newRefundHoldTestHarness(t)
			createDepositTables(t, h)
			userBlocked := h.createUser(t, "prov-sol-exact@example.com", 100, &subID)
			orderBlocked := h.createOrder(t, userBlocked, payment.OrderTypeBalance, "ord_prov_sol_exact", 40, &subID)

			_, err := h.client.ExecContext(ctx, `
				INSERT INTO deposit_addresses (user_id, chain, address)
				VALUES ($1, 'solana', $2)
			`, userBlocked.ID, solExact)
			require.NoError(t, err)
			_, err = h.client.ExecContext(ctx, `
				INSERT INTO deposit_transactions (order_id, chain, to_address, provisional, status, revoked_at)
				VALUES (NULL, 'solana', $1, TRUE, 'credited', NULL)
			`, solExact)
			require.NoError(t, err)

			err = h.svc.RequestRefund(ctx, orderBlocked.ID, userBlocked.ID, "sol exact match")
			require.ErrorIs(t, err, ErrSubsiteProvisionalDepositPending)
		})

		t.Run("solana_wrong_case_and_evm_chain_do_not_match", func(t *testing.T) {
			// Wrong case on Solana must NOT falsely match (Base58 is case-sensitive),
			// and an EVM deposit_addresses row must NOT match a Solana deposit.
			hMismatch := newRefundHoldTestHarness(t)
			createDepositTables(t, hMismatch)
			userAllowed := hMismatch.createUser(t, "prov-sol-mismatch@example.com", 100, &subID)
			orderAllowed := hMismatch.createOrder(t, userAllowed, payment.OrderTypeBalance, "ord_prov_sol_mismatch", 40, &subID)
			_, err := hMismatch.client.ExecContext(ctx, `
				INSERT INTO deposit_addresses (user_id, chain, address)
				VALUES ($1, 'solana', $2), ($1, 'evm', $3)
			`, userAllowed.ID, solExact, solWrong)
			require.NoError(t, err)
			_, err = hMismatch.client.ExecContext(ctx, `
				INSERT INTO deposit_transactions (order_id, chain, to_address, provisional, status, revoked_at)
				VALUES (NULL, 'solana', $1, TRUE, 'credited', NULL)
			`, solWrong)
			require.NoError(t, err)

			err = hMismatch.svc.RequestRefund(ctx, orderAllowed.ID, userAllowed.ID, "sol case mismatch allowed")
			require.NoError(t, err)
		})
	})

	t.Run("unsettled batch_image_jobs blocks refund freeze", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		_, err := h.client.ExecContext(ctx, `
			CREATE TABLE IF NOT EXISTS batch_image_jobs (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				user_id INTEGER NOT NULL,
				team_id INTEGER NULL,
				status TEXT NOT NULL
			);
		`)
		require.NoError(t, err)

		user := h.createUser(t, "async-block@example.com", 100, &subID)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_async_block", 40, &subID)
		_, err = h.client.ExecContext(ctx, `
			INSERT INTO batch_image_jobs (user_id, team_id, status) VALUES ($1, NULL, 'running')
		`, user.ID)
		require.NoError(t, err)

		err = h.svc.RequestRefund(ctx, order.ID, user.ID, "async job check")
		require.ErrorIs(t, err, ErrSubsiteUnsettledPersonalBilling)
		_, err = h.svc.SubmitSubsiteRefundRequest(ctx, subID, 10, order.ID, 40, "async job check", "key-async-block")
		require.ErrorIs(t, err, ErrSubsiteUnsettledPersonalBilling)
	})

	t.Run("SubmitSubsiteRefundRequest rejects crypto orders and disabled or missing provider instances", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		user := h.createUser(t, "subsite-crypto-reject@example.com", 100, &subID)
		now := time.Now().UTC()

		cryptoOrder, err := CreatePaymentOrder(ctx, h.client, &PaymentOrder{
			UserID:             user.ID,
			UserEmail:          user.Email,
			UserName:           user.Username,
			SubsiteID:          &subID,
			Amount:             50,
			PayAmount:          50,
			RechargeCode:       "RC-CRYPTO-1",
			OutTradeNo:         "ord_sub_crypto_1",
			PaymentType:        payment.TypeCrypto,
			OrderType:          payment.OrderTypeBalance,
			Status:             OrderStatusCompleted,
			ExpiresAt:          now.Add(time.Hour),
			PaidAt:             &now,
			ClientIP:           "127.0.0.1",
			ProviderInstanceID: testPtr(strconv.FormatInt(h.inst.ID, 10)),
		})
		require.NoError(t, err)

		_, err = h.svc.SubmitSubsiteRefundRequest(ctx, subID, 10, cryptoOrder.ID, 50, "crypto refund", "key-crypto-1")
		require.Error(t, err)
		require.Equal(t, "REFUND_DISABLED", infraerrors.Reason(err))

		disabledInst, err := CreatePaymentProviderInstance(ctx, h.client, &PaymentProviderInstance{
			ProviderKey:    payment.TypeStripe,
			Name:           "stripe-no-refund",
			Config:         "{}",
			SupportedTypes: "stripe",
			Enabled:        true,
			RefundEnabled:  false,
		})
		require.NoError(t, err)

		disabledOrder, err := CreatePaymentOrder(ctx, h.client, &PaymentOrder{
			UserID:             user.ID,
			UserEmail:          user.Email,
			UserName:           user.Username,
			SubsiteID:          &subID,
			Amount:             50,
			PayAmount:          50,
			RechargeCode:       "RC-NOREF-1",
			OutTradeNo:         "ord_sub_noref_1",
			PaymentType:        payment.TypeStripe,
			PaymentTradeNo:     "pi_noref_1",
			OrderType:          payment.OrderTypeBalance,
			Status:             OrderStatusCompleted,
			ExpiresAt:          now.Add(time.Hour),
			PaidAt:             &now,
			ClientIP:           "127.0.0.1",
			ProviderInstanceID: testPtr(strconv.FormatInt(disabledInst.ID, 10)),
		})
		require.NoError(t, err)

		_, err = h.svc.SubmitSubsiteRefundRequest(ctx, subID, 10, disabledOrder.ID, 50, "disabled provider", "key-noref-1")
		require.Error(t, err)
		require.Equal(t, "REFUND_DISABLED", infraerrors.Reason(err))

		uAfter, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 100.0, uAfter.Balance, 1e-9)
		require.InDelta(t, 0.0, uAfter.FrozenBalance, 1e-9)
	})
}

func TestRefundHold_BalanceDisabledBlocksUserSelfServiceButAllowsSubsiteOwner(t *testing.T) {
	ctx := context.Background()
	h := newRefundHoldTestHarness(t)
	subID := int64(7)
	user := h.createUser(t, "bal-disabled@example.com", 100, &subID)
	_, err := h.client.ExecContext(ctx, `UPDATE users SET balance_disabled = TRUE WHERE id = $1`, user.ID)
	require.NoError(t, err)

	order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_bal_disabled", 40, &subID)

	// User self-service must be rejected with ErrBalanceDisabled.
	err = h.svc.RequestRefund(ctx, order.ID, user.ID, "self refund while disabled")
	require.ErrorIs(t, err, ErrBalanceDisabled)
	uMid, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 100.0, uMid.Balance, 1e-9)
	require.InDelta(t, 0.0, uMid.FrozenBalance, 1e-9)

	// Subsite owner acting on behalf of a balance_disabled customer succeeds and freezes $40.
	out, err := h.svc.SubmitSubsiteRefundRequest(ctx, subID, 10, order.ID, 40, "owner refund after freeze", "key-bd-owner")
	require.NoError(t, err)
	require.Equal(t, OrderStatusRefundRequested, out.Order.Status)
	uAfter, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 60.0, uAfter.Balance, 1e-9)
	require.InDelta(t, 40.0, uAfter.FrozenBalance, 1e-9)
}

func TestRefundHold_SoftDeletedUserLifecycle(t *testing.T) {
	ctx := context.Background()
	readBalances := func(t *testing.T, client *dbent.Client, userID int64) (float64, float64) {
		t.Helper()
		rows, err := client.QueryContext(ctx, `SELECT balance, frozen_balance FROM users WHERE id = $1`, userID)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		require.True(t, rows.Next())
		var balance, frozen float64
		require.NoError(t, rows.Scan(&balance, &frozen))
		require.NoError(t, rows.Err())
		return balance, frozen
	}

	t.Run("reject still releases frozen refund hold for soft-deleted user", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		user := h.createUser(t, "hold-deleted-reject@example.com", 100, nil)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_hold_deleted_reject", 50, nil)
		require.NoError(t, h.svc.RequestRefund(ctx, order.ID, user.ID, "delete before reject"))

		_, err := h.client.ExecContext(ctx, `UPDATE users SET deleted_at = CURRENT_TIMESTAMP WHERE id = $1`, user.ID)
		require.NoError(t, err)

		rej, err := h.svc.RejectRefundRequest(ctx, order.ID, "reject deleted user", 1)
		require.NoError(t, err)
		require.InDelta(t, 50.0, rej.ReleasedHeldBalance, 1e-9)

		balance, frozen := readBalances(t, h.client, user.ID)
		require.InDelta(t, 100.0, balance, 1e-9)
		require.InDelta(t, 0.0, frozen, 1e-9)
	})

	t.Run("approved refund still settles frozen hold for soft-deleted user", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		user := h.createUser(t, "hold-deleted-approve@example.com", 100, nil)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_hold_deleted_approve", 50, nil)
		require.NoError(t, h.svc.RequestRefund(ctx, order.ID, user.ID, "delete before approve"))

		_, err := h.client.ExecContext(ctx, `UPDATE users SET deleted_at = CURRENT_TIMESTAMP WHERE id = $1`, user.ID)
		require.NoError(t, err)

		restore := replacePaymentProviderFactoryForTest(t, &multiPartialRefundProvider{
			responses: []*payment.RefundResponse{{Status: payment.ProviderStatusSuccess, RefundID: "rf_deleted_ok"}},
		})
		defer restore()

		plan, early, err := h.svc.PrepareRefund(ctx, order.ID, 50, "approve deleted user", false, true)
		require.NoError(t, err)
		require.Nil(t, early)
		res, err := h.svc.ExecuteRefund(ctx, plan)
		require.NoError(t, err)
		require.True(t, res.Success)

		reloaded, err := GetPaymentOrderByID(ctx, h.client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusRefunded, reloaded.Status)

		balance, frozen := readBalances(t, h.client, user.ID)
		require.InDelta(t, 50.0, balance, 1e-9)
		require.InDelta(t, 0.0, frozen, 1e-9)
	})

	t.Run("markRefundOk settles held balance when user is soft-deleted after PrepareRefund", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		user := h.createUser(t, "softdel-ok@example.com", 100, nil)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_softdel_ok", 60, nil)
		require.NoError(t, h.svc.RequestRefund(ctx, order.ID, user.ID, "before delete"))

		plan, early, err := h.svc.PrepareRefund(ctx, order.ID, 60, "approve", false, true)
		require.NoError(t, err)
		require.Nil(t, early)

		_, err = h.client.ExecContext(ctx, `UPDATE users SET deleted_at = CURRENT_TIMESTAMP WHERE id = $1`, user.ID)
		require.NoError(t, err)

		restore := replacePaymentProviderFactoryForTest(t, &multiPartialRefundProvider{
			responses: []*payment.RefundResponse{{Status: payment.ProviderStatusSuccess, RefundID: "rf_softdel_ok"}},
		})
		defer restore()

		res, err := h.svc.ExecuteRefund(ctx, plan)
		require.NoError(t, err)
		require.True(t, res.Success)

		reloaded, err := GetPaymentOrderByID(ctx, h.client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusRefunded, reloaded.Status)

		balance, frozen := readBalances(t, h.client, user.ID)
		require.InDelta(t, 40.0, balance, 1e-9)
		require.InDelta(t, 0.0, frozen, 1e-9)
	})

	t.Run("async pending failure releases retained debit and hold for soft-deleted user", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		subID := int64(7)
		user := h.createUser(t, "hold-deleted-pending-fail@example.com", 100, &subID)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_hold_deleted_pending_fail", 100, &subID)

		_, err := h.svc.SubmitSubsiteRefundRequest(ctx, subID, 10, order.ID, 40, "req 40", "key-deleted-pending-fail")
		require.NoError(t, err)

		restorePend := replacePaymentProviderFactoryForTest(t, &multiPartialRefundProvider{
			responses: []*payment.RefundResponse{{Status: payment.ProviderStatusPending, RefundID: "rf_deleted_pending_fail"}},
		})
		plan, early, err := h.svc.PrepareRefund(ctx, order.ID, 70, "approve 70 async fail", false, true)
		require.NoError(t, err)
		require.Nil(t, early)
		pendRes, err := h.svc.ExecuteRefund(ctx, plan)
		restorePend()
		require.NoError(t, err)
		require.False(t, pendRes.Success)

		_, err = h.client.ExecContext(ctx, `UPDATE users SET deleted_at = CURRENT_TIMESTAMP WHERE id = $1`, user.ID)
		require.NoError(t, err)

		restoreFail := replacePaymentProviderFactoryForTest(t, &refundQueryProviderTestDouble{
			refundResponse: &payment.RefundResponse{Status: payment.ProviderStatusFailed, RefundID: "rf_deleted_pending_fail"},
		})
		defer restoreFail()

		failRes, err := h.svc.QueryAndFinalizeRefund(ctx, order.ID)
		require.NoError(t, err)
		require.False(t, failRes.Success)

		balance, frozen := readBalances(t, h.client, user.ID)
		require.InDelta(t, 100.0, balance, 1e-9)
		require.InDelta(t, 0.0, frozen, 1e-9)
	})

	t.Run("rollback restores deducted balance for soft-deleted user", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		user := h.createUser(t, "hold-deleted-rollback@example.com", 100, nil)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_hold_deleted_rollback", 50, nil)
		require.NoError(t, h.svc.RequestRefund(ctx, order.ID, user.ID, "delete before rollback"))

		_, err := h.client.ExecContext(ctx, `UPDATE users SET deleted_at = CURRENT_TIMESTAMP WHERE id = $1`, user.ID)
		require.NoError(t, err)

		plan := &RefundPlan{
			OrderID:         order.ID,
			Order:           order,
			RefundAmount:    50,
			Reason:          "rollback deleted user",
			BalanceToDeduct: 20,
		}
		res, err := h.svc.restoreRefundBalanceAndHoldWithAudit(ctx, plan, 20, 50)
		require.NoError(t, err)
		require.InDelta(t, 70.0, res.AppliedDelta, 1e-9)

		balance, frozen := readBalances(t, h.client, user.ID)
		require.InDelta(t, 120.0, balance, 1e-9)
		require.InDelta(t, 0.0, frozen, 1e-9)
	})
}

func TestRefundHold_MetaHydratesHeldBalanceOnRefundFailedAndDefensiveFallbackPreventsDoubleDeduct(t *testing.T) {
	ctx := context.Background()
	h := newRefundHoldTestHarness(t)
	user := h.createUser(t, "meta-rb@example.com", 100, nil)
	order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_meta_rb", 60, nil)

	var notified []int64
	h.svc.SetOnUserBalanceChanged(func(uid int64) {
		notified = append(notified, uid)
	})

	// Hold $40 manually via simulated REFUND_FAILED + unconsumed REFUND_ROLLBACK_FAILED marker.
	_, err := h.client.ExecContext(ctx, `UPDATE users SET balance = 60, frozen_balance = 40 WHERE id = $1`, user.ID)
	require.NoError(t, err)
	_, err = h.client.ExecContext(ctx, `UPDATE payment_orders SET status = $1, refund_amount = 0 WHERE id = $2`, OrderStatusRefundFailed, order.ID)
	require.NoError(t, err)
	_, err = CreatePaymentAuditLog(ctx, h.client, &PaymentAuditLog{
		OrderID:  strconv.FormatInt(order.ID, 10),
		Action:   "REFUND_ROLLBACK_FAILED_test1",
		Operator: "admin",
		Detail:   `{"attemptID":"rf-meta-1","refundAmount":60,"gatewayAmount":60,"balanceDeducted":0,"heldBalanceAmount":40}`,
	})
	require.NoError(t, err)

	// 1. GetOrdersRefundMeta must hydrate HeldBalanceAmount=40 on REFUND_FAILED with active rollback marker.
	failedOrder, err := GetPaymentOrderByID(ctx, h.client, order.ID)
	require.NoError(t, err)
	metaMap, err := h.svc.GetOrdersRefundMeta(ctx, []*PaymentOrder{failedOrder})
	require.NoError(t, err)
	require.InDelta(t, 40.0, metaMap[order.ID].HeldBalanceAmount, 1e-9)

	// 2. Defensive fallback in ExecuteRefund: manual plan with HeldBalanceAmount=0, BalanceToDeduct=60
	// must deduct only the delta ($20) from balance and consume $40 from frozen_balance (total $60, NOT $100).
	restore := replacePaymentProviderFactoryForTest(t, &multiPartialRefundProvider{
		responses: []*payment.RefundResponse{{Status: payment.ProviderStatusSuccess, RefundID: "rf_def_1"}},
	})
	defer restore()

	manualPlan := &RefundPlan{
		OrderID:         order.ID,
		Order:           failedOrder,
		RefundAmount:    60,
		GatewayAmount:   60,
		Reason:          "defensive retry",
		DeductBalance:   true,
		DeductionType:   payment.DeductionTypeBalance,
		BalanceToDeduct: 60,
	}
	res, err := h.svc.ExecuteRefund(ctx, manualPlan)
	require.NoError(t, err)
	require.True(t, res.Success)
	require.InDelta(t, 60.0, res.BalanceDeducted, 1e-9)
	require.Equal(t, user.ID, res.UserID)

	uFinal, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 40.0, uFinal.Balance, 1e-9, "only $20 delta deducted from balance (60 -> 40)")
	require.InDelta(t, 0.0, uFinal.FrozenBalance, 1e-9, "$40 held consumed cleanly")
	require.Contains(t, notified, user.ID, "onUserBalanceChanged must fire on refund completion")

	// 3. After marker is consumed by REFUND_SUCCESS, GetOrdersRefundMeta returns HeldBalanceAmount=0.
	settledOrder, err := GetPaymentOrderByID(ctx, h.client, order.ID)
	require.NoError(t, err)
	metaAfter, err := h.svc.GetOrdersRefundMeta(ctx, []*PaymentOrder{settledOrder})
	require.NoError(t, err)
	require.Zero(t, metaAfter[order.ID].HeldBalanceAmount)
}

func TestRefundHold_PartialRefundTimeoutKeepsFrozenHoldUntilConfirmedProviderFailed(t *testing.T) {
	ctx := context.Background()
	h := newRefundHoldTestHarness(t)
	subID := int64(7)
	user := h.createUser(t, "hold-part-timeout@example.com", 100, &subID)
	order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_hold_part_timeout", 100, &subID)

	// 1. First partial refund $40 succeeds -> balance=60, frozen=0, PARTIALLY_REFUNDED(40).
	restore1 := replacePaymentProviderFactoryForTest(t, &multiPartialRefundProvider{
		responses: []*payment.RefundResponse{{Status: payment.ProviderStatusSuccess, RefundID: "rf_pt_1"}},
	})
	p1, early, err := h.svc.PrepareRefund(ctx, order.ID, 40, "part 1", false, true)
	require.NoError(t, err)
	require.Nil(t, early)
	res1, err := h.svc.ExecuteRefund(ctx, p1)
	restore1()
	require.NoError(t, err)
	require.True(t, res1.Success)

	// 2. Second request $30 freezes $30 -> balance=30, frozen=30, REFUND_REQUESTED(30).
	_, err = h.svc.SubmitSubsiteRefundRequest(ctx, subID, 10, order.ID, 30, "part 2", "key-part-timeout")
	require.NoError(t, err)
	uHeld, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 30.0, uHeld.Balance, 1e-9)
	require.InDelta(t, 30.0, uHeld.FrozenBalance, 1e-9)

	// 3. Attempt 1 hits ambiguous transport timeout (!confirmedProviderFailed):
	//    MUST stay REFUND_REQUESTED with frozen_balance=$30 still held (no double-spend release!).
	prov := &multiPartialRefundProvider{
		responses: []*payment.RefundResponse{
			nil,
			{Status: payment.ProviderStatusFailed},
		},
		errs: []error{
			errors.New("context deadline exceeded after send"),
			nil,
		},
	}
	restore2 := replacePaymentProviderFactoryForTest(t, prov)
	defer restore2()

	p2, early, err := h.svc.PrepareRefund(ctx, order.ID, 30, "approve part 2 timeout", false, true)
	require.NoError(t, err)
	require.Nil(t, early)
	res2, err := h.svc.ExecuteRefund(ctx, p2)
	require.NoError(t, err)
	require.False(t, res2.Success)

	afterTimeout, err := GetPaymentOrderByID(ctx, h.client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusRefundRequested, afterTimeout.Status, "ambiguous timeout must NOT roll back to PARTIALLY_REFUNDED")
	require.InDelta(t, 30.0, afterTimeout.RefundAmount, 1e-9, "requested installment amount must be preserved")

	uAfterTimeout, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 30.0, uAfterTimeout.Balance, 1e-9, "balance must stay reduced while gateway outcome is unknown")
	require.InDelta(t, 30.0, uAfterTimeout.FrozenBalance, 1e-9, "frozen_balance must stay held while gateway outcome is unknown")

	// Rejecting while unresolved must still be blocked.
	_, err = h.svc.RejectRefundRequest(ctx, order.ID, "cannot reject unresolved", 1)
	require.Error(t, err)
	require.Equal(t, "REFUND_UNRESOLVED_GATEWAY_ATTEMPT", infraerrors.Reason(err))

	// 4. Retry reuses the same installment idempotency key; provider confirms FAILED (confirmedProviderFailed=true):
	//    NOW rollback restores PARTIALLY_REFUNDED(40), releases $30 hold, and ends stale RefundDecision="pending".
	p3, early, err := h.svc.PrepareRefund(ctx, order.ID, 30, "retry part 2", false, true)
	require.NoError(t, err)
	require.Nil(t, early)
	res3, err := h.svc.ExecuteRefund(ctx, p3)
	require.NoError(t, err)
	require.False(t, res3.Success)
	require.Len(t, prov.requests, 2)
	require.Equal(t, prov.requests[0].IdempotencyKey, prov.requests[1].IdempotencyKey)

	afterConfirmedFail, err := GetPaymentOrderByID(ctx, h.client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPartiallyRefunded, afterConfirmedFail.Status)
	require.InDelta(t, 40.0, afterConfirmedFail.RefundAmount, 1e-9)

	uFinal, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 60.0, uFinal.Balance, 1e-9)
	require.InDelta(t, 0.0, uFinal.FrozenBalance, 1e-9)

	metaMap, err := h.svc.GetOrdersRefundMeta(ctx, []*PaymentOrder{afterConfirmedFail})
	require.NoError(t, err)
	meta := metaMap[order.ID]
	require.InDelta(t, 40.0, meta.SettledRefundAmount, 1e-9)
	require.Equal(t, "approved", meta.RefundDecision, "confirmed provider failure rollback must not leave stale RefundDecision=pending")
	require.Zero(t, meta.ActiveRequestAuditID)
	require.Zero(t, meta.HeldBalanceAmount)

	// 5. Direct BuildOrderRefundMetaFromAuditLogs check for COMPLETED order after confirmed providerFailed.
	completedOrder := &PaymentOrder{ID: 999, Status: OrderStatusCompleted, OrderType: payment.OrderTypeBalance, Amount: 100}
	now := time.Now().UTC()
	completedMeta := BuildOrderRefundMetaFromAuditLogs(completedOrder, []*PaymentAuditLog{
		{ID: 1, OrderID: "999", Action: "REFUND_REQUESTED_1", Detail: `{"amount":40,"heldBalanceAmount":40}`, CreatedAt: now.Add(-time.Minute)},
		{ID: 2, OrderID: "999", Action: "REFUND_GATEWAY_FAILED_1", Detail: `{"providerFailed":true,"heldBalanceReleased":40}`, CreatedAt: now},
	})
	require.Equal(t, "", completedMeta.RefundDecision, "confirmed provider failure on COMPLETED order must clear pending decision")
	require.Zero(t, completedMeta.HeldBalanceAmount)
	require.Zero(t, completedMeta.ActiveRequestAuditID)
}
