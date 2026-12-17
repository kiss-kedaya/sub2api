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

		balance, frozen := readBalances(t, h.client, user.ID)
		require.InDelta(t, 50.0, balance, 1e-9)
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
