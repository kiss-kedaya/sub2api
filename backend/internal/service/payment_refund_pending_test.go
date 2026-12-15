//go:build unit

package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestPendingRefundRetainsReservedFundsUntilSuccess(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	order := createPendingRefundOrderForTest(t, ctx, client, "pending-reservation")
	_, err := client.ExecContext(ctx, `UPDATE payment_orders SET status = $1 WHERE id = $2`, OrderStatusRefunding, order.ID)
	require.NoError(t, err)
	order, err = GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)

	available := 0.0
	rollbackCalls := 0
	finalDeductionCalls := 0
	userRepo := &mockUserRepo{}
	userRepo.updateBalanceFn = func(_ context.Context, _ int64, amount float64) error {
		rollbackCalls++
		available += amount
		return nil
	}
	userRepo.deductAvailableBalanceFn = func(_ context.Context, _ int64, amount float64) (float64, error) {
		finalDeductionCalls++
		deducted := math.Min(available, amount)
		available -= deducted
		return deducted, nil
	}
	svc := &PaymentService{entClient: client, userRepo: userRepo, loadBalancer: &captureLoadBalancer{}}
	plan := &RefundPlan{
		OrderID: order.ID, Order: order, RefundAmount: 100, GatewayAmount: 100,
		Reason: "pending reservation", Force: false, DeductBalance: true,
		DeductionType: payment.DeductionTypeBalance, BalanceToDeduct: 100,
	}

	result, err := svc.finishRefund(ctx, plan, &payment.RefundResponse{
		Status: payment.ProviderStatusPending, RefundID: "refund-retained",
	})
	require.NoError(t, err)
	require.False(t, result.Success)
	require.Zero(t, available)
	require.Zero(t, rollbackCalls)

	restore := replacePaymentProviderFactoryForTest(t, &refundQueryProviderTestDouble{
		refundResponse: &payment.RefundResponse{Status: payment.ProviderStatusSuccess, RefundID: "refund-retained"},
	})
	defer restore()
	result, err = svc.QueryAndFinalizeRefund(ctx, order.ID)
	require.NoError(t, err)
	require.True(t, result.Success)
	require.Equal(t, 100.0, result.BalanceDeducted)
	require.Zero(t, available)
	require.Zero(t, rollbackCalls)
	require.Zero(t, finalDeductionCalls)
}

func TestRollbackRefundRecordsSourceAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	user := newTransactionalBalanceUser(t, client, 10)
	plan := &RefundPlan{
		OrderID:      77,
		Order:        &PaymentOrder{ID: 77, UserID: user.ID, UpdatedAt: time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)},
		RefundAmount: 5, GatewayAmount: 5, Reason: "gateway rejected", Force: true,
		DeductionType: payment.DeductionTypeBalance, BalanceToDeduct: 5,
	}
	svc := &PaymentService{entClient: client, userRepo: &transactionalBalanceUserRepo{client: client}}

	require.True(t, svc.RollbackRefund(ctx, plan, fmt.Errorf("provider unavailable")))
	require.True(t, svc.RollbackRefund(ctx, plan, fmt.Errorf("provider unavailable")))

	updated, err := GetUserByIDSQL(ctx, client, user.ID)
	require.NoError(t, err)
	require.Equal(t, 15.0, updated.Balance, "replaying the same refund rollback must not credit twice")
	action := refundBalanceRollbackAction(plan)
	audits, err := testListPaymentAuditLogsByAction(ctx, client, plan.OrderID, action)
	require.NoError(t, err)
	require.Len(t, audits, 1)
	audit := audits[0]
	require.Contains(t, audit.Detail, `"balanceReturned":5`)
	require.Contains(t, audit.Detail, `"source":"refund_gateway_failure"`)
}

func TestPendingRefundFailureReleasesRetainedFundsOnce(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	order := createPendingRefundOrderForTest(t, ctx, client, "pending-failure-release")
	_, err := client.ExecContext(ctx, `UPDATE payment_orders SET status = $1 WHERE id = $2`, OrderStatusRefunding, order.ID)
	require.NoError(t, err)
	order, err = GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)

	available := 0.0
	releaseCalls := 0
	svc := &PaymentService{
		entClient: client, loadBalancer: &captureLoadBalancer{},
		userRepo: &refundUserRepo{mockUserRepo: &mockUserRepo{}, adjustBalanceFn: func(txCtx context.Context, _ int64, amount float64) (BalanceChange, error) {
			require.NotNil(t, dbent.TxFromContext(txCtx))
			releaseCalls++
			available += amount
			return BalanceChange{Old: available - amount, New: available}, nil
		}},
	}
	plan := &RefundPlan{
		OrderID: order.ID, Order: order, RefundAmount: 100, GatewayAmount: 100,
		Reason: "provider eventually failed", DeductBalance: true,
		DeductionType: payment.DeductionTypeBalance, BalanceToDeduct: 100,
	}
	result, err := svc.finishRefund(ctx, plan, &payment.RefundResponse{
		Status: payment.ProviderStatusPending, RefundID: "refund-failed",
	})
	require.NoError(t, err)
	require.False(t, result.Success)
	require.Zero(t, releaseCalls)

	restore := replacePaymentProviderFactoryForTest(t, &refundQueryProviderTestDouble{
		refundResponse: &payment.RefundResponse{Status: payment.ProviderStatusFailed, RefundID: "refund-failed"},
	})
	defer restore()
	result, err = svc.QueryAndFinalizeRefund(ctx, order.ID)
	require.NoError(t, err)
	require.False(t, result.Success)
	require.Equal(t, 1, releaseCalls)
	require.Equal(t, 100.0, available)

	result, err = svc.QueryAndFinalizeRefund(ctx, order.ID)
	require.Nil(t, result)
	require.Equal(t, "INVALID_STATUS", infraerrors.Reason(err))
	require.Equal(t, 1, releaseCalls)
}

func TestPendingRefundIndeterminateQueryKeepsRetainedFunds(t *testing.T) {
	for _, tc := range []struct {
		name     string
		response *payment.RefundResponse
	}{
		{name: "missing response"},
		{name: "unknown status", response: &payment.RefundResponse{Status: "processing-unknown", RefundID: "refund-indeterminate"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			client := newPaymentConfigServiceTestClient(t)
			order := createPendingRefundOrderForTest(t, ctx, client, "pending-indeterminate-"+strconv.Itoa(len(tc.name)))
			_, err := client.ExecContext(ctx, `UPDATE payment_orders SET status = $1 WHERE id = $2`, OrderStatusRefunding, order.ID)
			require.NoError(t, err)
			order, err = GetPaymentOrderByID(ctx, client, order.ID)
			require.NoError(t, err)

			releaseCalls := 0
			svc := &PaymentService{
				entClient: client, loadBalancer: &captureLoadBalancer{},
				userRepo: &refundUserRepo{mockUserRepo: &mockUserRepo{}, adjustBalanceFn: func(context.Context, int64, float64) (BalanceChange, error) {
					releaseCalls++
					return BalanceChange{}, nil
				}},
			}
			plan := &RefundPlan{
				OrderID: order.ID, Order: order, RefundAmount: 100, GatewayAmount: 100,
				Reason: "indeterminate provider status", DeductBalance: true,
				DeductionType: payment.DeductionTypeBalance, BalanceToDeduct: 100,
			}
			_, err = svc.finishRefund(ctx, plan, &payment.RefundResponse{
				Status: payment.ProviderStatusPending, RefundID: "refund-indeterminate",
			})
			require.NoError(t, err)

			restore := replacePaymentProviderFactoryForTest(t, &refundQueryProviderTestDouble{refundResponse: tc.response})
			defer restore()
			result, err := svc.QueryAndFinalizeRefund(ctx, order.ID)
			require.Nil(t, result)
			require.Error(t, err)
			require.Zero(t, releaseCalls)
			reloaded, getErr := GetPaymentOrderByID(ctx, client, order.ID)
			require.NoError(t, getErr)
			require.Equal(t, OrderStatusRefundPending, reloaded.Status)
		})
	}
}

func TestPendingForcedRefundRetainsOnlyActualDeduction(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	order := createPendingRefundOrderForTest(t, ctx, client, "pending-force-partial")
	_, err := client.ExecContext(ctx, `UPDATE payment_orders SET status = $1 WHERE id = $2`, OrderStatusRefunding, order.ID)
	require.NoError(t, err)
	order, err = GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)

	finalDeductionCalls := 0
	svc := &PaymentService{
		entClient: client, loadBalancer: &captureLoadBalancer{},
		userRepo: &mockUserRepo{deductAvailableBalanceFn: func(context.Context, int64, float64) (float64, error) {
			finalDeductionCalls++
			return 0, nil
		}},
	}
	plan := &RefundPlan{
		OrderID: order.ID, Order: order, RefundAmount: 100, GatewayAmount: 100,
		Reason: "forced partial deduction", Force: true, DeductBalance: true,
		DeductionType: payment.DeductionTypeBalance, BalanceToDeduct: 35,
	}
	_, err = svc.finishRefund(ctx, plan, &payment.RefundResponse{
		Status: payment.ProviderStatusPending, RefundID: "refund-force-partial",
	})
	require.NoError(t, err)

	restore := replacePaymentProviderFactoryForTest(t, &refundQueryProviderTestDouble{
		refundResponse: &payment.RefundResponse{Status: payment.ProviderStatusSuccess, RefundID: "refund-force-partial"},
	})
	defer restore()
	result, err := svc.QueryAndFinalizeRefund(ctx, order.ID)
	require.NoError(t, err)
	require.True(t, result.Success)
	require.Equal(t, 35.0, result.BalanceDeducted)
	require.Zero(t, finalDeductionCalls)
}

func TestLegacyPendingRefundAlreadyRolledBackDeductsAtMostOnce(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	order := createPendingRefundOrderForTest(t, ctx, client, "legacy-pending-rolled-back")

	deductionCalls := 0
	svc := &PaymentService{
		entClient: client, loadBalancer: &captureLoadBalancer{},
		userRepo: &mockUserRepo{deductAvailableBalanceFn: func(_ context.Context, _ int64, amount float64) (float64, error) {
			deductionCalls++
			return amount, nil
		}},
	}
	restore := replacePaymentProviderFactoryForTest(t, &refundQueryProviderTestDouble{
		refundResponse: &payment.RefundResponse{Status: payment.ProviderStatusSuccess, RefundID: "rf_test"},
	})
	defer restore()

	result, err := svc.QueryAndFinalizeRefund(ctx, order.ID)
	require.NoError(t, err)
	require.True(t, result.Success)
	require.Equal(t, 100.0, result.BalanceDeducted)
	require.Equal(t, 1, deductionCalls)

	result, err = svc.QueryAndFinalizeRefund(ctx, order.ID)
	require.Nil(t, result)
	require.Equal(t, "INVALID_STATUS", infraerrors.Reason(err))
	require.Equal(t, 1, deductionCalls)
}

func TestLegacyPendingRefundUsesRecordedRollbackAmount(t *testing.T) {
	for _, tc := range []struct {
		name          string
		rolledBack    float64
		wantRequested float64
		wantCalls     int
	}{
		{name: "forced partial rollback", rolledBack: 35, wantRequested: 35, wantCalls: 1},
		{name: "deduction disabled", rolledBack: 0, wantCalls: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			client := newPaymentConfigServiceTestClient(t)
			order := createPendingRefundOrderForTest(t, ctx, client, "legacy-rollback-amount-"+strconv.Itoa(tc.wantCalls))
			_, err := client.ExecContext(ctx,
				`UPDATE payment_audit_logs SET detail = $1 WHERE order_id = $2 AND action = $3`,
				fmt.Sprintf(`{"refundID":"rf_test","deductionRollbackOK":true,"balanceRolledBack":%v}`, tc.rolledBack),
				strconv.FormatInt(order.ID, 10),
				"REFUND_PENDING",
			)
			require.NoError(t, err)

			calls := 0
			requested := 0.0
			svc := &PaymentService{
				entClient: client, loadBalancer: &captureLoadBalancer{},
				userRepo: &mockUserRepo{deductAvailableBalanceFn: func(_ context.Context, _ int64, amount float64) (float64, error) {
					calls++
					requested = amount
					return amount, nil
				}},
			}
			restore := replacePaymentProviderFactoryForTest(t, &refundQueryProviderTestDouble{
				refundResponse: &payment.RefundResponse{Status: payment.ProviderStatusSuccess, RefundID: "rf_test"},
			})
			defer restore()

			result, err := svc.QueryAndFinalizeRefund(ctx, order.ID)
			require.NoError(t, err)
			require.True(t, result.Success)
			require.Equal(t, tc.wantCalls, calls)
			require.Equal(t, tc.wantRequested, requested)
			require.Equal(t, tc.wantRequested, result.BalanceDeducted)
		})
	}
}

func TestLegacyPendingRefundWithoutProofOfRollbackDoesNotDeductAgain(t *testing.T) {
	for _, tc := range []struct {
		name   string
		detail *string
	}{
		{name: "rollback failed", detail: stringPointer(`{"refundID":"rf_test","deductionRollbackOK":false,"balanceDeducted":100}`)},
		{name: "missing audit"},
		{name: "malformed audit", detail: stringPointer(`{"refundID":`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			client := newPaymentConfigServiceTestClient(t)
			order := createPendingRefundOrderForTest(t, ctx, client, "legacy-no-rededuct-"+strconv.Itoa(len(tc.name)))
			_, err := client.ExecContext(ctx, `DELETE FROM payment_audit_logs WHERE order_id = $1`, strconv.FormatInt(order.ID, 10))
			require.NoError(t, err)
			if tc.detail != nil {
				_, err = CreatePaymentAuditLog(ctx, client, &PaymentAuditLog{
					OrderID:  strconv.FormatInt(order.ID, 10),
					Action:   "REFUND_PENDING",
					Operator: "admin",
					Detail:   *tc.detail,
				})
				require.NoError(t, err)
			}

			deductionCalls := 0
			svc := &PaymentService{
				entClient: client, loadBalancer: &captureLoadBalancer{},
				userRepo: &mockUserRepo{deductAvailableBalanceFn: func(context.Context, int64, float64) (float64, error) {
					deductionCalls++
					return 100, nil
				}},
			}
			restore := replacePaymentProviderFactoryForTest(t, &refundQueryProviderTestDouble{
				refundResponse: &payment.RefundResponse{Status: payment.ProviderStatusSuccess, RefundID: "rf_test"},
			})
			defer restore()

			result, err := svc.QueryAndFinalizeRefund(ctx, order.ID)
			require.NoError(t, err)
			require.True(t, result.Success)
			require.Zero(t, deductionCalls)
		})
	}
}

func TestConcurrentPendingFailureQueriesReleaseRetainedFundsOnce(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	order := createPendingRefundOrderForTest(t, ctx, client, "pending-failure-race")
	_, err := client.ExecContext(ctx, `UPDATE payment_orders SET status = $1 WHERE id = $2`, OrderStatusRefunding, order.ID)
	require.NoError(t, err)
	order, err = GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)

	var releaseCalls atomic.Int32
	svc := &PaymentService{
		entClient: client, loadBalancer: &captureLoadBalancer{},
		userRepo: &refundUserRepo{mockUserRepo: &mockUserRepo{}, adjustBalanceFn: func(context.Context, int64, float64) (BalanceChange, error) {
			releaseCalls.Add(1)
			return BalanceChange{}, nil
		}},
	}
	plan := &RefundPlan{
		OrderID: order.ID, Order: order, RefundAmount: 100, GatewayAmount: 100,
		Reason: "failed query race", DeductBalance: true,
		DeductionType: payment.DeductionTypeBalance, BalanceToDeduct: 100,
	}
	_, err = svc.finishRefund(ctx, plan, &payment.RefundResponse{
		Status: payment.ProviderStatusPending, RefundID: "refund-race",
	})
	require.NoError(t, err)

	provider := &blockingRefundQueryProvider{
		ready: make(chan struct{}, 2), release: make(chan struct{}),
		response: &payment.RefundResponse{Status: payment.ProviderStatusFailed, RefundID: "refund-race"},
	}
	restore := replacePaymentProviderFactoryForTest(t, provider)
	defer restore()

	var wg sync.WaitGroup
	wg.Add(2)
	for range 2 {
		go func() {
			defer wg.Done()
			_, _ = svc.QueryAndFinalizeRefund(ctx, order.ID)
		}()
	}
	<-provider.ready
	<-provider.ready
	close(provider.release)
	wg.Wait()

	require.Equal(t, int32(1), releaseCalls.Load())
	reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusRefundFailed, reloaded.Status)
}

func TestConcurrentLegacyPendingSuccessQueriesDeductOnce(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	order := createPendingRefundOrderForTest(t, ctx, client, "legacy-success-race")

	var deductionCalls atomic.Int32
	svc := &PaymentService{
		entClient: client, loadBalancer: &captureLoadBalancer{},
		userRepo: &mockUserRepo{deductAvailableBalanceFn: func(context.Context, int64, float64) (float64, error) {
			deductionCalls.Add(1)
			return 100, nil
		}},
	}
	provider := &blockingRefundQueryProvider{
		ready: make(chan struct{}, 2), release: make(chan struct{}),
		response: &payment.RefundResponse{Status: payment.ProviderStatusSuccess, RefundID: "rf_test"},
	}
	restore := replacePaymentProviderFactoryForTest(t, provider)
	defer restore()

	var wg sync.WaitGroup
	wg.Add(2)
	for range 2 {
		go func() {
			defer wg.Done()
			_, _ = svc.QueryAndFinalizeRefund(ctx, order.ID)
		}()
	}
	<-provider.ready
	<-provider.ready
	close(provider.release)
	wg.Wait()

	require.Equal(t, int32(1), deductionCalls.Load())
	successAudits, err := testCountPaymentAuditLogsByOrder(ctx, client, order.ID, "REFUND_SUCCESS")
	require.NoError(t, err)
	require.Equal(t, 1, successAudits)
}

func TestPendingRefundQueryAndCallbackRaceFinalizesOnce(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	order := createPendingRefundOrderForTest(t, ctx, client, "pending-query-callback-race")
	_, err := client.ExecContext(ctx, `UPDATE payment_orders SET status = $1 WHERE id = $2`, OrderStatusRefunding, order.ID)
	require.NoError(t, err)
	order, err = GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)

	deductionCalls := 0
	svc := &PaymentService{
		entClient: client, loadBalancer: &captureLoadBalancer{},
		userRepo: &mockUserRepo{deductAvailableBalanceFn: func(context.Context, int64, float64) (float64, error) {
			deductionCalls++
			return 100, nil
		}},
	}
	plan := &RefundPlan{
		OrderID: order.ID, Order: order, RefundAmount: 100, GatewayAmount: 100,
		Reason: "query callback race", DeductBalance: true,
		DeductionType: payment.DeductionTypeBalance, BalanceToDeduct: 100,
	}
	_, err = svc.finishRefund(ctx, plan, &payment.RefundResponse{
		Status: payment.ProviderStatusPending, RefundID: "refund-query-callback-race",
	})
	require.NoError(t, err)

	provider := &blockingRefundQueryProvider{
		ready: make(chan struct{}, 1), release: make(chan struct{}),
		response: &payment.RefundResponse{Status: payment.ProviderStatusSuccess, RefundID: "refund-query-callback-race"},
	}
	restore := replacePaymentProviderFactoryForTest(t, provider)
	defer restore()
	queryDone := make(chan error, 1)
	go func() {
		_, queryErr := svc.QueryAndFinalizeRefund(ctx, order.ID)
		queryDone <- queryErr
	}()
	<-provider.ready

	callbackPlan := svc.refundFinalizePlan(order)
	callbackPlan.BalanceToDeduct = 100
	callbackResult, err := svc.finalizePendingRefundSuccessWithDeduction(ctx, callbackPlan, false)
	require.NoError(t, err)
	require.True(t, callbackResult.Success)
	close(provider.release)
	require.Equal(t, "CONFLICT", infraerrors.Reason(<-queryDone))

	require.Zero(t, deductionCalls)
	successAudits, err := testCountPaymentAuditLogsByOrder(ctx, client, order.ID, "REFUND_SUCCESS")
	require.NoError(t, err)
	require.Equal(t, 1, successAudits)
}

func TestPendingRefundFailureReleaseCanRetryAfterRepositoryError(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	order := createPendingRefundOrderForTest(t, ctx, client, "pending-failure-retry")
	_, err := client.ExecContext(ctx, `UPDATE payment_orders SET status = $1 WHERE id = $2`, OrderStatusRefunding, order.ID)
	require.NoError(t, err)
	order, err = GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)

	var attempts atomic.Int32
	svc := &PaymentService{
		entClient: client, loadBalancer: &captureLoadBalancer{},
		userRepo: &refundUserRepo{mockUserRepo: &mockUserRepo{}, adjustBalanceFn: func(context.Context, int64, float64) (BalanceChange, error) {
			if attempts.Add(1) == 1 {
				return BalanceChange{}, context.DeadlineExceeded
			}
			return BalanceChange{Old: 0, New: 100}, nil
		}},
	}
	plan := &RefundPlan{
		OrderID: order.ID, Order: order, RefundAmount: 100, GatewayAmount: 100,
		Reason: "failed release retry", DeductBalance: true,
		DeductionType: payment.DeductionTypeBalance, BalanceToDeduct: 100,
	}
	_, err = svc.finishRefund(ctx, plan, &payment.RefundResponse{
		Status: payment.ProviderStatusPending, RefundID: "refund-failure-retry",
	})
	require.NoError(t, err)
	restore := replacePaymentProviderFactoryForTest(t, &refundQueryProviderTestDouble{
		refundResponse: &payment.RefundResponse{Status: payment.ProviderStatusFailed, RefundID: "refund-failure-retry"},
	})
	defer restore()

	result, err := svc.QueryAndFinalizeRefund(ctx, order.ID)
	require.Nil(t, result)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusRefundPending, reloaded.Status)

	result, err = svc.QueryAndFinalizeRefund(ctx, order.ID)
	require.NoError(t, err)
	require.False(t, result.Success)
	require.Equal(t, int32(2), attempts.Load())
	reloaded, err = GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusRefundFailed, reloaded.Status)
}

func TestRefundFinalizePlanPreservesSubscriptionDeductionType(t *testing.T) {
	order := &PaymentOrder{
		ID: 7, OrderType: payment.OrderTypeSubscription, RefundAmount: 30,
	}
	plan := (&PaymentService{}).refundFinalizePlan(order)
	detail := refundPendingAuditDetail{
		DeductionState:  refundDeductionStateRetained,
		SubDaysDeducted: 30,
		SubscriptionID:  99,
	}

	require.False(t, detail.applyToFinalizationPlan(plan))
	require.Equal(t, payment.DeductionTypeSubscription, plan.DeductionType)
	require.Equal(t, 30, plan.SubDaysToDeduct)
	require.Equal(t, int64(99), plan.SubscriptionID)
}

func TestPendingSubscriptionRefundKeepsDaysUntilFinalOutcome(t *testing.T) {
	for _, tc := range []struct {
		name           string
		providerStatus string
		wantExtensions int
	}{
		{name: "success keeps original deduction", providerStatus: payment.ProviderStatusSuccess},
		{name: "failure restores original deduction", providerStatus: payment.ProviderStatusFailed, wantExtensions: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			client := newPaymentConfigServiceTestClient(t)
			order := createPendingRefundOrderForTest(t, ctx, client, "pending-subscription-"+strconv.Itoa(tc.wantExtensions))
			_, err := client.ExecContext(ctx,
				`UPDATE payment_orders SET order_type = $1, subscription_days = $2, status = $3 WHERE id = $4`,
				payment.OrderTypeSubscription, 30, OrderStatusRefunding, order.ID,
			)
			require.NoError(t, err)
			order, err = GetPaymentOrderByID(ctx, client, order.ID)
			require.NoError(t, err)

			subRepo := &refundSubscriptionRepo{sub: &UserSubscription{
				ID: 99, UserID: order.UserID, GroupID: 7,
				Status: SubscriptionStatusActive, ExpiresAt: time.Now().Add(60 * 24 * time.Hour),
			}}
			svc := &PaymentService{
				entClient: client, loadBalancer: &captureLoadBalancer{},
				subscriptionSvc: NewSubscriptionService(groupRepoNoop{}, subRepo, nil, nil, nil),
			}
			plan := &RefundPlan{
				OrderID: order.ID, Order: order, RefundAmount: 100, GatewayAmount: 100,
				Reason: "pending subscription", DeductBalance: true,
				DeductionType: payment.DeductionTypeSubscription, SubDaysToDeduct: 30, SubscriptionID: 99,
			}
			_, err = svc.finishRefund(ctx, plan, &payment.RefundResponse{
				Status: payment.ProviderStatusPending, RefundID: "refund-subscription",
			})
			require.NoError(t, err)
			require.Zero(t, subRepo.extendCalls)

			restore := replacePaymentProviderFactoryForTest(t, &refundQueryProviderTestDouble{
				refundResponse: &payment.RefundResponse{Status: tc.providerStatus, RefundID: "refund-subscription"},
			})
			defer restore()
			result, err := svc.QueryAndFinalizeRefund(ctx, order.ID)
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, tc.wantExtensions, subRepo.extendCalls)
			if tc.wantExtensions > 0 {
				require.NotNil(t, dbent.TxFromContext(subRepo.extendCtx))
				require.Equal(t, subRepo.originalExpiry.AddDate(0, 0, 30), subRepo.sub.ExpiresAt)
			}
		})
	}
}

func TestExecuteRefundNonForceRequiresFullAtomicDeduction(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	order := createPendingRefundOrderForTest(t, ctx, client, "non-force-concurrent-spend")
	_, err := client.ExecContext(ctx, `UPDATE payment_orders SET status = $1 WHERE id = $2`, OrderStatusCompleted, order.ID)
	require.NoError(t, err)
	order, err = GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)

	provider := &countingRefundProvider{response: &payment.RefundResponse{Status: payment.ProviderStatusPending}}
	restore := replacePaymentProviderFactoryForTest(t, provider)
	defer restore()
	svc := &PaymentService{
		entClient: client, loadBalancer: &captureLoadBalancer{},
		userRepo: &refundUserRepo{
			mockUserRepo: &mockUserRepo{deductAvailableBalanceFn: func(context.Context, int64, float64) (float64, error) {
				return 35, nil
			}},
			adjustBalanceFn: func(context.Context, int64, float64) (BalanceChange, error) {
				return BalanceChange{Old: 35, New: 35}, ErrBalanceNegative
			},
		},
	}
	plan := &RefundPlan{
		OrderID: order.ID, Order: order, RefundAmount: 100, GatewayAmount: 100,
		Reason: "non-force concurrent spend", Force: false, DeductBalance: true,
		DeductionType: payment.DeductionTypeBalance, BalanceToDeduct: 100,
	}

	result, err := svc.ExecuteRefund(ctx, plan)
	require.NoError(t, err)
	require.False(t, result.Success)
	require.True(t, result.RequireForce)
	require.Zero(t, provider.refundCalls.Load())
	reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, reloaded.Status)
}

func TestPrepareRefundRejectsPendingResubmission(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	order := createPendingRefundOrderForTest(t, ctx, client, "pending-resubmission")
	svc := &PaymentService{entClient: client}

	plan, result, err := svc.PrepareRefund(ctx, order.ID, order.RefundAmount, "retry pending", true, true)
	require.Nil(t, plan)
	require.Nil(t, result)
	require.Equal(t, "INVALID_STATUS", infraerrors.Reason(err))
}

func TestExecuteRefundRejectsStalePlanAfterOrderBecomesPending(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	order := createPendingRefundOrderForTest(t, ctx, client, "pending-stale-plan")
	staleOrder := *order
	staleOrder.Status = OrderStatusCompleted

	provider := &countingRefundProvider{response: &payment.RefundResponse{Status: payment.ProviderStatusPending}}
	restore := replacePaymentProviderFactoryForTest(t, provider)
	defer restore()
	deductions := 0
	svc := &PaymentService{
		entClient: client, loadBalancer: &captureLoadBalancer{},
		userRepo: &mockUserRepo{deductAvailableBalanceFn: func(context.Context, int64, float64) (float64, error) {
			deductions++
			return 100, nil
		}},
	}
	plan := &RefundPlan{
		OrderID: order.ID, Order: &staleOrder, RefundAmount: 100, GatewayAmount: 100,
		Reason: "stale duplicate", Force: true, DeductBalance: true,
		DeductionType: payment.DeductionTypeBalance, BalanceToDeduct: 100,
	}

	result, err := svc.ExecuteRefund(ctx, plan)
	require.Nil(t, result)
	require.Equal(t, "CONFLICT", infraerrors.Reason(err))
	require.Zero(t, deductions)
	require.Zero(t, provider.refundCalls.Load())
}

func stringPointer(value string) *string { return &value }

type blockingRefundQueryProvider struct {
	refundProviderTestDouble
	ready    chan struct{}
	release  chan struct{}
	response *payment.RefundResponse
}

type refundUserRepo struct {
	*mockUserRepo
	adjustBalanceFn func(context.Context, int64, float64) (BalanceChange, error)
}

func (r *refundUserRepo) AdjustBalance(ctx context.Context, id int64, delta float64) (BalanceChange, error) {
	return r.adjustBalanceFn(ctx, id, delta)
}

func (p *blockingRefundQueryProvider) QueryRefund(context.Context, payment.RefundQueryRequest) (*payment.RefundResponse, error) {
	p.ready <- struct{}{}
	<-p.release
	return p.response, nil
}

type countingRefundProvider struct {
	refundProviderTestDouble
	refundCalls atomic.Int32
	response    *payment.RefundResponse
}

type refundSubscriptionRepo struct {
	userSubRepoNoop
	sub            *UserSubscription
	originalExpiry time.Time
	extendCalls    int
	extendCtx      context.Context
}

func (r *refundSubscriptionRepo) GetByID(context.Context, int64) (*UserSubscription, error) {
	if r.originalExpiry.IsZero() {
		r.originalExpiry = r.sub.ExpiresAt
	}
	copy := *r.sub
	return &copy, nil
}

func (r *refundSubscriptionRepo) ExtendExpiry(ctx context.Context, _ int64, expiresAt time.Time) error {
	r.extendCalls++
	r.extendCtx = ctx
	r.sub.ExpiresAt = expiresAt
	return nil
}

func (p *countingRefundProvider) Refund(context.Context, payment.RefundRequest) (*payment.RefundResponse, error) {
	p.refundCalls.Add(1)
	return p.response, nil
}

func (p *countingRefundProvider) QueryRefund(context.Context, payment.RefundQueryRequest) (*payment.RefundResponse, error) {
	return p.response, nil
}

type revokableRefundSubscriptionRepo struct {
	userSubRepoNoop
	sub          *UserSubscription
	deleteCalls  int
	restoreCalls int
	extendCalls  int
	restoreCtx   context.Context
}

func (r *revokableRefundSubscriptionRepo) GetByID(context.Context, int64) (*UserSubscription, error) {
	if r.sub == nil || r.sub.DeletedAt != nil {
		return nil, ErrSubscriptionNotFound
	}
	cp := *r.sub
	return &cp, nil
}

func (r *revokableRefundSubscriptionRepo) GetByIDIncludeDeleted(context.Context, int64) (*UserSubscription, error) {
	if r.sub == nil {
		return nil, ErrSubscriptionNotFound
	}
	cp := *r.sub
	return &cp, nil
}

func (r *revokableRefundSubscriptionRepo) Delete(_ context.Context, _ int64) error {
	r.deleteCalls++
	now := time.Now()
	r.sub.DeletedAt = &now
	return nil
}

func (r *revokableRefundSubscriptionRepo) ExistsActiveByUserIDAndGroupID(context.Context, int64, int64) (bool, error) {
	return r.sub != nil && r.sub.DeletedAt == nil && r.sub.Status == SubscriptionStatusActive, nil
}

func (r *revokableRefundSubscriptionRepo) Restore(ctx context.Context, _ int64, restoredStatus string) (*UserSubscription, error) {
	r.restoreCalls++
	r.restoreCtx = ctx
	r.sub.DeletedAt = nil
	r.sub.Status = restoredStatus
	cp := *r.sub
	return &cp, nil
}

func (r *revokableRefundSubscriptionRepo) ExtendExpiry(_ context.Context, _ int64, expiresAt time.Time) error {
	r.extendCalls++
	r.sub.ExpiresAt = expiresAt
	return nil
}

type failingRefundProvider struct {
	refundProviderTestDouble
	refundErr error
}

func (p *failingRefundProvider) Refund(context.Context, payment.RefundRequest) (*payment.RefundResponse, error) {
	return nil, p.refundErr
}

type capturingWxpayRefundQueryProvider struct {
	refundProviderTestDouble
	metadata       map[string]string
	queryResponse  *payment.RefundResponse
	queryCalls     int
	lastQueryInput payment.RefundQueryRequest
}

func (p *capturingWxpayRefundQueryProvider) ProviderKey() string { return payment.TypeWxpay }

func (p *capturingWxpayRefundQueryProvider) SupportedTypes() []payment.PaymentType {
	return []payment.PaymentType{payment.TypeWxpay}
}

func (p *capturingWxpayRefundQueryProvider) MerchantIdentityMetadata() map[string]string {
	return p.metadata
}

func (p *capturingWxpayRefundQueryProvider) QueryRefund(_ context.Context, req payment.RefundQueryRequest) (*payment.RefundResponse, error) {
	p.queryCalls++
	p.lastQueryInput = req
	return p.queryResponse, nil
}

func TestSubscriptionRevokedRefundRollbackAndAsyncFailureRestoresSubscription(t *testing.T) {
	t.Run("sync gateway failure after RevokeSubscription restores subscription without adding days", func(t *testing.T) {
		ctx := context.Background()
		client := newPaymentConfigServiceTestClient(t)
		order := createPendingRefundOrderForTest(t, ctx, client, "sync-revoke-rollback")
		_, err := client.ExecContext(ctx,
			`UPDATE payment_orders SET order_type = $1, status = $2, refund_amount = $3 WHERE id = $4`,
			payment.OrderTypeSubscription, OrderStatusCompleted, 0, order.ID,
		)
		require.NoError(t, err)
		order, err = GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)

		origExpiry := time.Now().Add(5 * 24 * time.Hour).UTC().Truncate(time.Second)
		subRepo := &revokableRefundSubscriptionRepo{
			sub: &UserSubscription{
				ID:        701,
				UserID:    order.UserID,
				GroupID:   9,
				Status:    SubscriptionStatusActive,
				ExpiresAt: origExpiry,
			},
		}
		restore := replacePaymentProviderFactoryForTest(t, &failingRefundProvider{
			refundErr: errors.New("gateway rejected"),
		})
		defer restore()

		svc := &PaymentService{
			entClient:       client,
			loadBalancer:    &captureLoadBalancer{},
			subscriptionSvc: NewSubscriptionService(groupRepoNoop{}, subRepo, nil, nil, nil),
		}
		plan := &RefundPlan{
			OrderID:         order.ID,
			Order:           order,
			RefundAmount:    100,
			GatewayAmount:   100,
			Reason:          "full sub refund",
			DeductBalance:   true,
			DeductionType:   payment.DeductionTypeSubscription,
			SubDaysToDeduct: 30, // > 5 days remaining -> triggers ErrAdjustWouldExpire -> RevokeSubscription
			SubscriptionID:  701,
		}

		res, err := svc.ExecuteRefund(ctx, plan)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.False(t, res.Success)
		require.Contains(t, res.Warning, "rolled back")

		require.Equal(t, 1, subRepo.deleteCalls)
		require.Equal(t, 1, subRepo.restoreCalls, "revoked subscription must be restored via RestoreSubscription")
		require.Zero(t, subRepo.extendCalls, "must not call ExtendSubscription(+30) after restoring revoked sub")
		require.Nil(t, subRepo.sub.DeletedAt)
		require.Equal(t, origExpiry, subRepo.sub.ExpiresAt, "restored subscription must retain exact original ExpiresAt")

		reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusCompleted, reloaded.Status)

		rollbackFailedCount, err := paymentQueryCount(
			ctx, client,
			`SELECT COUNT(*) FROM payment_audit_logs WHERE order_id = $1 AND action LIKE $2 ESCAPE '\'`,
			strconv.FormatInt(order.ID, 10),
			escapePaymentLikePattern("REFUND_ROLLBACK_FAILED")+"%",
		)
		require.NoError(t, err)
		require.Zero(t, rollbackFailedCount)
	})

	t.Run("async REFUND_PENDING failure after RevokeSubscription restores subscription and marks REFUND_FAILED", func(t *testing.T) {
		ctx := context.Background()
		client := newPaymentConfigServiceTestClient(t)
		order := createPendingRefundOrderForTest(t, ctx, client, "async-revoke-failed")
		_, err := client.ExecContext(ctx,
			`UPDATE payment_orders SET order_type = $1, status = $2, refund_amount = $3 WHERE id = $4`,
			payment.OrderTypeSubscription, OrderStatusCompleted, 0, order.ID,
		)
		require.NoError(t, err)
		order, err = GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)

		origExpiry := time.Now().Add(5 * 24 * time.Hour).UTC().Truncate(time.Second)
		subRepo := &revokableRefundSubscriptionRepo{
			sub: &UserSubscription{
				ID:        702,
				UserID:    order.UserID,
				GroupID:   9,
				Status:    SubscriptionStatusActive,
				ExpiresAt: origExpiry,
			},
		}
		restorePending := replacePaymentProviderFactoryForTest(t, &countingRefundProvider{
			response: &payment.RefundResponse{Status: payment.ProviderStatusPending, RefundID: "rf-sub-pending"},
		})
		svc := &PaymentService{
			entClient:       client,
			loadBalancer:    &captureLoadBalancer{},
			subscriptionSvc: NewSubscriptionService(groupRepoNoop{}, subRepo, nil, nil, nil),
		}
		plan := &RefundPlan{
			OrderID:         order.ID,
			Order:           order,
			RefundAmount:    100,
			GatewayAmount:   100,
			Reason:          "async full sub refund",
			DeductBalance:   true,
			DeductionType:   payment.DeductionTypeSubscription,
			SubDaysToDeduct: 30,
			SubscriptionID:  702,
		}

		pendingRes, err := svc.ExecuteRefund(ctx, plan)
		restorePending()
		require.NoError(t, err)
		require.False(t, pendingRes.Success)
		require.Equal(t, 1, subRepo.deleteCalls)
		require.NotNil(t, subRepo.sub.DeletedAt)

		// Verify subscriptionRevoked was persisted into REFUND_PENDING audit detail.
		pendingDetail, err := svc.latestRefundPendingDetail(ctx, order.ID)
		require.NoError(t, err)
		require.True(t, pendingDetail.SubscriptionRevoked)

		// Now provider reports refund FAILED asynchronously.
		restoreFailed := replacePaymentProviderFactoryForTest(t, &refundQueryProviderTestDouble{
			refundResponse: &payment.RefundResponse{Status: payment.ProviderStatusFailed, RefundID: "rf-sub-pending"},
		})
		defer restoreFailed()

		finalRes, err := svc.QueryAndFinalizeRefund(ctx, order.ID)
		require.NoError(t, err)
		require.NotNil(t, finalRes)
		require.False(t, finalRes.Success)
		require.Equal(t, 1, subRepo.restoreCalls)
		require.Zero(t, subRepo.extendCalls)
		require.NotNil(t, dbent.TxFromContext(subRepo.restoreCtx), "RestoreSubscription must run inside finalizeRefundFailed tx")
		require.Nil(t, subRepo.sub.DeletedAt)
		require.Equal(t, origExpiry, subRepo.sub.ExpiresAt)

		reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusRefundFailed, reloaded.Status)
		require.Zero(t, reloaded.RefundAmount)
	})

	t.Run("already-restored subscription (ErrSubscriptionNotRevoked) completes rollback and async failure cleanly", func(t *testing.T) {
		ctx := context.Background()
		client := newPaymentConfigServiceTestClient(t)
		order := createPendingRefundOrderForTest(t, ctx, client, "already-restored-rollback")
		_, err := client.ExecContext(ctx,
			`UPDATE payment_orders SET order_type = $1, status = $2, refund_amount = $3 WHERE id = $4`,
			payment.OrderTypeSubscription, OrderStatusRefundPending, 100, order.ID,
		)
		require.NoError(t, err)
		order, err = GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)

		// Replace REFUND_PENDING audit with subscriptionRevoked=true while DB row
		// already has DeletedAt=nil (simulating an earlier Restore commit followed
		// by a post-commit cache invalidation error).
		_, err = client.ExecContext(ctx, `DELETE FROM payment_audit_logs WHERE order_id = $1`, strconv.FormatInt(order.ID, 10))
		require.NoError(t, err)
		_, err = CreatePaymentAuditLog(ctx, client, &PaymentAuditLog{
			OrderID:  strconv.FormatInt(order.ID, 10),
			Action:   "REFUND_PENDING",
			Operator: "admin",
			Detail:   `{"refundID":"rf-already-restored","deductionState":"retained","subDaysDeducted":30,"subscriptionID":703,"subscriptionRevoked":true}`,
		})
		require.NoError(t, err)

		origExpiry := time.Now().Add(5 * 24 * time.Hour).UTC().Truncate(time.Second)
		subRepo := &revokableRefundSubscriptionRepo{
			sub: &UserSubscription{
				ID:        703,
				UserID:    order.UserID,
				GroupID:   9,
				Status:    SubscriptionStatusActive,
				ExpiresAt: origExpiry,
				DeletedAt: nil, // already restored in DB -> RestoreSubscription returns ErrSubscriptionNotRevoked
			},
		}
		svc := &PaymentService{
			entClient:       client,
			loadBalancer:    &captureLoadBalancer{},
			subscriptionSvc: NewSubscriptionService(groupRepoNoop{}, subRepo, nil, nil, nil),
		}

		// 1. Sync RollbackRefund treats ErrSubscriptionNotRevoked as already restored.
		plan := &RefundPlan{
			OrderID:             order.ID,
			Order:               order,
			RefundAmount:        100,
			GatewayAmount:       100,
			DeductionType:       payment.DeductionTypeSubscription,
			SubDaysToDeduct:     30,
			SubscriptionID:      703,
			SubscriptionRevoked: true,
		}
		require.True(t, svc.RollbackRefund(ctx, plan, errors.New("retry rollback")))
		require.Zero(t, subRepo.extendCalls)
		require.Equal(t, origExpiry, subRepo.sub.ExpiresAt)

		// 2. Async finalizeRefundFailed via QueryAndFinalizeRefund also succeeds cleanly instead of looping.
		restoreFailed := replacePaymentProviderFactoryForTest(t, &refundQueryProviderTestDouble{
			refundResponse: &payment.RefundResponse{Status: payment.ProviderStatusFailed, RefundID: "rf-already-restored"},
		})
		defer restoreFailed()

		res, err := svc.QueryAndFinalizeRefund(ctx, order.ID)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.False(t, res.Success)

		reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusRefundFailed, reloaded.Status)
		require.Zero(t, subRepo.extendCalls)
	})
}

func TestQueryAndFinalizeRefundUsesGatewayCurrencyAmountAndValidatesSnapshot(t *testing.T) {
	setupWxpayPendingOrder := func(t *testing.T, suffix string) (*dbent.Client, *PaymentOrder) {
		t.Helper()
		ctx := context.Background()
		client := newPaymentConfigServiceTestClient(t)
		order := createPendingRefundOrderForTest(t, ctx, client, suffix)
		instID, err := strconv.ParseInt(psStringValue(order.ProviderInstanceID), 10, 64)
		require.NoError(t, err)
		_, err = client.ExecContext(ctx,
			`UPDATE payment_provider_instances SET provider_key = $1, supported_types = $2 WHERE id = $3`,
			payment.TypeWxpay, payment.TypeWxpay, instID,
		)
		require.NoError(t, err)
		snapJSON := fmt.Sprintf(
			`{"provider_key":%q,"provider_instance_id":%q,"currency":"CNY","merchant_app_id":"wx-app-1","merchant_id":"mch-1"}`,
			payment.TypeWxpay, psStringValue(order.ProviderInstanceID),
		)

		// Balance amount is $10, gateway paid CNY is 71.50, RefundAmount stores balance unit $10.
		_, err = client.ExecContext(ctx,
			`UPDATE payment_orders SET payment_type = $1, amount = $2, pay_amount = $3, refund_amount = $4, provider_snapshot = $5 WHERE id = $6`,
			payment.TypeWxpay, 10.0, 71.50, 10.0, snapJSON, order.ID,
		)
		require.NoError(t, err)
		order, err = GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)

		// Replace REFUND_PENDING audit with empty RefundID (so WxPay derives out_refund_no from Amount).
		_, err = client.ExecContext(ctx, `DELETE FROM payment_audit_logs WHERE order_id = $1`, strconv.FormatInt(order.ID, 10))
		require.NoError(t, err)
		_, err = CreatePaymentAuditLog(ctx, client, &PaymentAuditLog{
			OrderID:  strconv.FormatInt(order.ID, 10),
			Action:   "REFUND_PENDING",
			Operator: "admin",
			Detail:   `{"refundID":"","deductionState":"retained","balanceDeducted":10,"refundAmount":10}`,
		})
		require.NoError(t, err)
		return client, order
	}

	t.Run("passes gateway currency amount 71.50 instead of balance amount 10.00", func(t *testing.T) {
		ctx := context.Background()
		client, order := setupWxpayPendingOrder(t, "wxpay-query-amount")
		prov := &capturingWxpayRefundQueryProvider{
			metadata: map[string]string{
				"appid":    "wx-app-1",
				"mchid":    "mch-1",
				"currency": "CNY",
			},
			queryResponse: &payment.RefundResponse{
				Status:   payment.ProviderStatusSuccess,
				RefundID: "wx-rf-7150",
			},
		}
		restore := replacePaymentProviderFactoryForTest(t, prov)
		defer restore()

		svc := &PaymentService{entClient: client, loadBalancer: &captureLoadBalancer{}}
		res, err := svc.QueryAndFinalizeRefund(ctx, order.ID)
		require.NoError(t, err)
		require.True(t, res.Success)
		require.Equal(t, 1, prov.queryCalls)
		require.Equal(t, "", prov.lastQueryInput.RefundID)
		require.Equal(t, "71.50", prov.lastQueryInput.Amount, "QueryRefund must receive gateway CNY amount (71.50), not balance amount (10.00)")
	})

	t.Run("rejects mismatched provider snapshot metadata before calling QueryRefund", func(t *testing.T) {
		ctx := context.Background()
		client, order := setupWxpayPendingOrder(t, "wxpay-query-mismatch")
		prov := &capturingWxpayRefundQueryProvider{
			metadata: map[string]string{
				"appid":    "wx-app-1",
				"mchid":    "mch-other",
				"currency": "CNY",
			},
			queryResponse: &payment.RefundResponse{
				Status:   payment.ProviderStatusSuccess,
				RefundID: "wx-rf-should-not-run",
			},
		}
		restore := replacePaymentProviderFactoryForTest(t, prov)
		defer restore()

		svc := &PaymentService{entClient: client, loadBalancer: &captureLoadBalancer{}}
		res, err := svc.QueryAndFinalizeRefund(ctx, order.ID)
		require.Nil(t, res)
		require.ErrorContains(t, err, "mchid mismatch")
		require.Zero(t, prov.queryCalls, "QueryRefund must not be called when snapshot metadata mismatches")

		mismatchAuditCount, err := testCountPaymentAuditLogsByOrder(ctx, client, order.ID, "REFUND_PROVIDER_METADATA_MISMATCH")
		require.NoError(t, err)
		require.Equal(t, 1, mismatchAuditCount)
	})
}

// M7 回归：退款完结事务在 Postgres 下必须先锁 users(id) FOR NO KEY UPDATE，
// 再更新 payment_orders，与 CreateInvoiceRequestAtomic 保持全局一致的
// users -> payment_orders 锁序，消除并发 AB-BA 死锁。
func TestRefundFinalizersLockUserBeforePaymentOrderOnPostgres(t *testing.T) {
	ctx := context.Background()

	t.Run("finalizePendingRefundSuccessWithDeduction locks users before payment_orders", func(t *testing.T) {
		drv := &postgresLockSpyDriver{}
		svc := &PaymentService{entClient: dbent.NewClient(dbent.Driver(drv))}
		plan := &RefundPlan{
			OrderID: 501,
			Order: &PaymentOrder{
				ID:           501,
				UserID:       77,
				Status:       OrderStatusRefundPending,
				RefundAmount: 50,
			},
			RefundAmount: 50,
		}
		_, err := svc.finalizePendingRefundSuccessWithDeduction(ctx, plan, true)
		require.ErrorIs(t, err, errStopAfterLockProbe)
		require.Len(t, drv.queries, 1)
		require.Contains(t, drv.queries[0], "SELECT id FROM users WHERE id = $1 FOR NO KEY UPDATE")
	})

	t.Run("finalizeRefundFailed locks users before payment_orders", func(t *testing.T) {
		drv := &postgresLockSpyDriver{}
		svc := &PaymentService{entClient: dbent.NewClient(dbent.Driver(drv))}
		order := &PaymentOrder{
			ID:           502,
			UserID:       88,
			Status:       OrderStatusRefundPending,
			RefundAmount: 50,
		}
		_, err := svc.finalizeRefundFailed(ctx, order, refundPendingAuditDetail{AuditID: 1}, errors.New("provider failed"))
		require.ErrorIs(t, err, errStopAfterLockProbe)
		require.Len(t, drv.queries, 1)
		require.Contains(t, drv.queries[0], "SELECT id FROM users WHERE id = $1 FOR NO KEY UPDATE")
	})
}
