//go:build unit

package service

import (
	"context"
	stdsql "database/sql"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestValidateRefundRequestRejectsLegacyGuessedProviderInstance(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)

	user, err := CreateUserSQL(ctx, client, &User{Email: "refund-legacy@example.com", PasswordHash: "hash", Username: "refund-legacy-user"})
	require.NoError(t, err)

	_, err = CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:     payment.TypeAlipay,
		Name:            "alipay-refund-instance",
		Config:          "{}",
		SupportedTypes:  "alipay",
		Enabled:         true,
		AllowUserRefund: true,
		RefundEnabled:   true,
	})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         88,
		PayAmount:      88,
		FeeRate:        0,
		RechargeCode:   "REFUND-LEGACY-ORDER",
		OutTradeNo:     "sub2_refund_legacy_order",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "trade-legacy-refund",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusCompleted,
		ExpiresAt:      time.Now().Add(time.Hour),
		PaidAt:         testPtr(time.Now()),
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	svc := &PaymentService{
		entClient: client,
	}

	_, err = svc.validateRefundRequest(ctx, order.ID, user.ID)
	require.Error(t, err)
	require.Equal(t, "USER_REFUND_DISABLED", infraerrors.Reason(err))
}

func TestPrepareRefundRejectsLegacyGuessedProviderInstance(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)

	user, err := CreateUserSQL(ctx, client, &User{Email: "refund-legacy-admin@example.com", PasswordHash: "hash", Username: "refund-legacy-admin-user"})
	require.NoError(t, err)

	_, err = CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:     payment.TypeAlipay,
		Name:            "alipay-refund-admin-instance",
		Config:          "{}",
		SupportedTypes:  "alipay",
		Enabled:         true,
		AllowUserRefund: true,
		RefundEnabled:   true,
	})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         188,
		PayAmount:      188,
		FeeRate:        0,
		RechargeCode:   "REFUND-LEGACY-ADMIN-ORDER",
		OutTradeNo:     "sub2_refund_legacy_admin_order",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "trade-legacy-admin-refund",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusCompleted,
		ExpiresAt:      time.Now().Add(time.Hour),
		PaidAt:         testPtr(time.Now()),
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	svc := &PaymentService{
		entClient: client,
	}

	plan, result, err := svc.PrepareRefund(ctx, order.ID, 0, "", false, false)
	require.Nil(t, plan)
	require.Nil(t, result)
	require.Error(t, err)
	require.Equal(t, "REFUND_DISABLED", infraerrors.Reason(err))
}

func TestPrepDeductBalanceRequiresForceWhenBalanceIsInsufficient(t *testing.T) {
	for _, tc := range []struct {
		name        string
		balance     float64
		force       bool
		wantDeduct  float64
		wantWarning bool
	}{
		{name: "insufficient balance", balance: 40, wantWarning: true},
		{name: "forced insufficient balance", balance: 40, force: true, wantDeduct: 40},
		{name: "equal balance", balance: 100, wantDeduct: 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := &RefundPlan{RefundAmount: 100}
			svc := &PaymentService{userRepo: &mockUserRepo{getByIDUser: &User{Balance: tc.balance}}}

			result, err := svc.prepDeduct(context.Background(), &PaymentOrder{
				UserID:    1,
				OrderType: payment.OrderTypeBalance,
			}, plan, tc.force)
			require.NoError(t, err)

			if tc.wantWarning {
				require.NotNil(t, result)
				require.False(t, result.Success)
				require.True(t, result.RequireForce)
				require.Equal(t, "user balance is insufficient for deduction, use force", result.Warning)
				require.Zero(t, plan.BalanceToDeduct)
				return
			}
			require.Nil(t, result)
			require.Equal(t, payment.DeductionTypeBalance, plan.DeductionType)
			require.Equal(t, tc.wantDeduct, plan.BalanceToDeduct)
		})
	}
}

func TestExecuteRefundUsesActualAvailableBalanceDeduction(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	user, err := CreateUserSQL(ctx, client, &User{Email: "refund-execute-clamp@example.com", PasswordHash: "hash", Username: "refund-execute-clamp"})
	require.NoError(t, err)
	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         100,
		PayAmount:      100,
		FeeRate:        0,
		RechargeCode:   "REFUND-EXECUTE-CLAMP",
		OutTradeNo:     "refund_execute_clamp",
		PaymentType:    payment.TypeStripe,
		PaymentTradeNo: "",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusCompleted,
		ExpiresAt:      time.Now().Add(time.Hour),
		PaidAt:         testPtr(time.Now()),
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	repo := &mockUserRepo{deductAvailableBalanceFn: func(_ context.Context, id int64, amount float64) (float64, error) {
		require.Equal(t, user.ID, id)
		require.Equal(t, 100.0, amount)
		return 25, nil
	}}
	plan := &RefundPlan{
		OrderID: order.ID, Order: order, RefundAmount: 100, GatewayAmount: 100,
		Reason: "concurrent spend", Force: true, DeductionType: payment.DeductionTypeBalance, BalanceToDeduct: 100,
	}

	result, err := (&PaymentService{entClient: client, userRepo: repo}).ExecuteRefund(ctx, plan)
	require.NoError(t, err)
	require.True(t, result.Success)
	require.Equal(t, 25.0, plan.BalanceToDeduct)
	require.Equal(t, 25.0, result.BalanceDeducted)
	audits, err := testListPaymentAuditLogsByAction(ctx, client, order.ID, "REFUND_SUCCESS")
	require.NoError(t, err)
	require.Len(t, audits, 1)
	audit := audits[0]
	require.Contains(t, audit.Detail, `"balanceDeducted":25`)
}

func TestGwRefundRejectsAlipayMerchantIdentitySnapshotMismatch(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)

	user, err := CreateUserSQL(ctx, client, &User{Email: "refund-snapshot-mismatch@example.com", PasswordHash: "hash", Username: "refund-snapshot-mismatch-user"})
	require.NoError(t, err)

	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey: payment.TypeAlipay,
		Name:        "alipay-refund-mismatch-instance",
		Config: encryptWebhookProviderConfig(t, map[string]string{
			"appId":      "runtime-alipay-app",
			"privateKey": "runtime-private-key",
		}),
		SupportedTypes: "alipay",
		Enabled:        true,
		RefundEnabled:  true,
	})
	require.NoError(t, err)

	instID := strconv.FormatInt(inst.ID, 10)
	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:             user.ID,
		UserEmail:          user.Email,
		UserName:           user.Username,
		Amount:             88,
		PayAmount:          88,
		FeeRate:            0,
		RechargeCode:       "REFUND-SNAPSHOT-MISMATCH-ORDER",
		OutTradeNo:         "sub2_refund_snapshot_mismatch_order",
		PaymentType:        payment.TypeAlipay,
		PaymentTradeNo:     "trade-refund-snapshot-mismatch",
		OrderType:          payment.OrderTypeBalance,
		Status:             OrderStatusCompleted,
		ExpiresAt:          time.Now().Add(time.Hour),
		PaidAt:             testPtr(time.Now()),
		ClientIP:           "127.0.0.1",
		SrcHost:            "api.example.com",
		ProviderInstanceID: testPtr(instID),
		ProviderKey:        testPtr(payment.TypeAlipay),
		ProviderSnapshot: map[string]any{
			"schema_version":       2,
			"provider_instance_id": instID,
			"provider_key":         payment.TypeAlipay,
			"merchant_app_id":      "expected-alipay-app",
		},
	})
	require.NoError(t, err)

	svc := &PaymentService{
		entClient:    client,
		loadBalancer: newWebhookProviderTestLoadBalancer(client),
	}

	_, err = svc.gwRefund(ctx, &RefundPlan{
		OrderID:       order.ID,
		Order:         order,
		RefundAmount:  order.Amount,
		GatewayAmount: order.Amount,
		Reason:        "snapshot mismatch",
	})
	require.ErrorContains(t, err, "alipay app_id mismatch")
}

func TestCalculateGatewayRefundAmountUsesCurrencyPrecision(t *testing.T) {
	require.InDelta(t, 6.173, calculateGatewayRefundAmount(100, 12.345, 50, "KWD"), 1e-12)
	require.InDelta(t, 12.345, calculateGatewayRefundAmount(100, 12.345, 100, "KWD"), 1e-12)
	require.InDelta(t, 52, calculateGatewayRefundAmount(100, 103, 50, "JPY"), 1e-12)
}

func TestFormatGatewayRefundAmountUsesOrderCurrency(t *testing.T) {
	order := &PaymentOrder{
		ProviderSnapshot: map[string]any{
			"currency": "KWD",
		},
	}

	require.Equal(t, "12.345", formatGatewayRefundAmount(12.345, order))
}

func TestValidateRefundProviderResponseAcceptsPending(t *testing.T) {
	require.NoError(t, validateRefundProviderResponse(&payment.RefundResponse{Status: payment.ProviderStatusPending}))
	require.NoError(t, validateRefundProviderResponse(&payment.RefundResponse{Status: payment.ProviderStatusSuccess}))
	require.Error(t, validateRefundProviderResponse(&payment.RefundResponse{Status: payment.ProviderStatusFailed}))
	require.Error(t, validateRefundProviderResponse(nil))
}

func TestFinishRefundPendingMarksOrderPendingAndRetainsDeduction(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)

	user, err := CreateUserSQL(ctx, client, &User{Email: "refund-pending@example.com", PasswordHash: "hash", Username: "refund-pending-user"})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         100,
		PayAmount:      100,
		FeeRate:        0,
		RechargeCode:   "REFUND-PENDING-ORDER",
		OutTradeNo:     "sub2_refund_pending_order",
		PaymentType:    payment.TypeStripe,
		PaymentTradeNo: "pi_refund_pending",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusRefunding,
		ExpiresAt:      time.Now().Add(time.Hour),
		PaidAt:         testPtr(time.Now()),
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	var rolledBack float64
	userRepo := &mockUserRepo{}
	userRepo.updateBalanceFn = func(ctx context.Context, id int64, amount float64) error {
		require.Equal(t, user.ID, id)
		rolledBack += amount
		return nil
	}
	svc := &PaymentService{
		entClient: client,
		userRepo:  userRepo,
	}
	plan := &RefundPlan{
		OrderID:         order.ID,
		Order:           order,
		RefundAmount:    40,
		GatewayAmount:   40,
		Reason:          "gateway accepted but not final",
		Force:           true,
		DeductionType:   payment.DeductionTypeBalance,
		BalanceToDeduct: 40,
	}

	result, err := svc.finishRefund(ctx, plan, &payment.RefundResponse{Status: payment.ProviderStatusPending})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.False(t, result.Success)
	require.Contains(t, result.Warning, "pending confirmation")
	require.Zero(t, rolledBack)
	require.Equal(t, 40.0, plan.BalanceToDeduct)

	reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusRefundPending, reloaded.Status)
	require.Equal(t, 40.0, reloaded.RefundAmount)
	require.NotNil(t, reloaded.RefundReason)
	require.Equal(t, "gateway accepted but not final", *reloaded.RefundReason)
	require.Nil(t, reloaded.RefundAt)

	pendingAudits, err := testCountPaymentAuditLogsByOrder(ctx, client, order.ID, "REFUND_PENDING")
	require.NoError(t, err)
	require.Equal(t, 1, pendingAudits)
	pendingAuditList, err := testListPaymentAuditLogsByAction(ctx, client, order.ID, "REFUND_PENDING")
	require.NoError(t, err)
	require.Len(t, pendingAuditList, 1)
	pendingAudit := pendingAuditList[0]
	require.Contains(t, pendingAudit.Detail, `"deductionState":"retained"`)
	require.Contains(t, pendingAudit.Detail, `"balanceDeducted":40`)
	successAudits, err := testCountPaymentAuditLogsByOrder(ctx, client, order.ID, "REFUND_SUCCESS")
	require.NoError(t, err)
	require.Zero(t, successAudits)
}

func TestFinishRefundSuccessStatusesFinalize(t *testing.T) {
	for _, status := range []string{payment.ProviderStatusSuccess, payment.ProviderStatusRefunded} {
		t.Run(status, func(t *testing.T) {
			ctx := context.Background()
			client := newPaymentConfigServiceTestClient(t)

			user, err := CreateUserSQL(ctx, client, &User{Email: "refund-success-" + status + "@example.com", PasswordHash: "hash", Username: "refund-success-" + status})
			require.NoError(t, err)

			order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
				UserID:         user.ID,
				UserEmail:      user.Email,
				UserName:       user.Username,
				Amount:         100,
				PayAmount:      100,
				FeeRate:        0,
				RechargeCode:   "REFUND-SUCCESS-" + status,
				OutTradeNo:     "sub2_refund_success_" + status,
				PaymentType:    payment.TypeStripe,
				PaymentTradeNo: "pi_refund_success_" + status,
				OrderType:      payment.OrderTypeBalance,
				Status:         OrderStatusRefunding,
				ExpiresAt:      time.Now().Add(time.Hour),
				PaidAt:         testPtr(time.Now()),
				ClientIP:       "127.0.0.1",
				SrcHost:        "api.example.com",
			})
			require.NoError(t, err)

			svc := &PaymentService{entClient: client}
			plan := &RefundPlan{
				OrderID:         order.ID,
				Order:           order,
				RefundAmount:    100,
				GatewayAmount:   100,
				Reason:          "final success",
				DeductionType:   payment.DeductionTypeBalance,
				BalanceToDeduct: 100,
			}

			result, err := svc.finishRefund(ctx, plan, &payment.RefundResponse{Status: status})
			require.NoError(t, err)
			require.NotNil(t, result)
			require.True(t, result.Success)
			require.Equal(t, 100.0, result.BalanceDeducted)

			reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
			require.NoError(t, err)
			require.Equal(t, OrderStatusRefunded, reloaded.Status)
			require.NotNil(t, reloaded.RefundAt)

			successAudits, err := testCountPaymentAuditLogsByOrder(ctx, client, order.ID, "REFUND_SUCCESS")
			require.NoError(t, err)
			require.Equal(t, 1, successAudits)
			pendingAudits, err := testCountPaymentAuditLogsByOrder(ctx, client, order.ID, "REFUND_PENDING")
			require.NoError(t, err)
			require.Zero(t, pendingAudits)
		})
	}
}

func TestQueryAndFinalizeRefundFinalizesProviderStatuses(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     string
		wantStatus string
		wantDeduct float64
		available  float64
	}{
		{name: "success", status: payment.ProviderStatusSuccess, wantStatus: OrderStatusRefunded, wantDeduct: 100, available: 100},
		{name: "success clamps current balance", status: payment.ProviderStatusSuccess, wantStatus: OrderStatusRefunded, wantDeduct: 35, available: 35},
		{name: "failed", status: payment.ProviderStatusFailed, wantStatus: OrderStatusRefundFailed},
		{name: "pending", status: payment.ProviderStatusPending, wantStatus: OrderStatusRefundPending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			client := newPaymentConfigServiceTestClient(t)
			order := createPendingRefundOrderForTest(t, ctx, client, "query-finalize-"+tc.name)

			var deducted float64
			svc := &PaymentService{
				entClient:    client,
				loadBalancer: &captureLoadBalancer{},
				userRepo: &mockUserRepo{deductAvailableBalanceFn: func(ctx context.Context, id int64, amount float64) (float64, error) {
					deducted += tc.available
					return tc.available, nil
				}},
			}
			restore := replacePaymentProviderFactoryForTest(t, &refundQueryProviderTestDouble{
				refundResponse: &payment.RefundResponse{RefundID: "rf_test", Status: tc.status},
			})
			defer restore()

			result, err := svc.QueryAndFinalizeRefund(ctx, order.ID)
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, tc.status == payment.ProviderStatusSuccess, result.Success)
			require.Equal(t, tc.wantDeduct, deducted)
			switch tc.status {
			case payment.ProviderStatusSuccess:
				require.Equal(t, tc.wantDeduct, result.BalanceDeducted)
				audits, err := testListPaymentAuditLogsByAction(ctx, client, order.ID, "REFUND_SUCCESS")
				require.NoError(t, err)
				require.Len(t, audits, 1)
				audit := audits[0]
				require.Contains(t, audit.Detail, fmt.Sprintf(`"balanceDeducted":%v`, tc.wantDeduct))
			case payment.ProviderStatusFailed:
				audits, err := testListPaymentAuditLogsByAction(ctx, client, order.ID, "REFUND_FAILED")
				require.NoError(t, err)
				require.Len(t, audits, 1)
				audit := audits[0]
				require.Contains(t, audit.Detail, `"balanceReleased":0`)
			}

			reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
			require.NoError(t, err)
			require.Equal(t, tc.wantStatus, reloaded.Status)
		})
	}
}

func TestFinalizePendingRefundSuccessRejectsStaleCallerBeforeSecondDeduction(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	order := createPendingRefundOrderForTest(t, ctx, client, "finalize-stale")

	deductions := 0
	svc := &PaymentService{
		entClient: client,
		userRepo: &mockUserRepo{deductAvailableBalanceFn: func(ctx context.Context, id int64, amount float64) (float64, error) {
			require.NotNil(t, dbent.TxFromContext(ctx))
			deductions++
			return amount, nil
		}},
	}

	first, err := svc.finalizePendingRefundSuccessWithDeduction(ctx, svc.refundFinalizePlan(order), true)
	require.NoError(t, err)
	require.True(t, first.Success)

	second, err := svc.finalizePendingRefundSuccessWithDeduction(ctx, svc.refundFinalizePlan(order), true)
	require.Nil(t, second)
	require.Error(t, err)
	require.Equal(t, "CONFLICT", infraerrors.Reason(err))
	require.Equal(t, 1, deductions)

	successAudits, err := testCountPaymentAuditLogsByOrder(ctx, client, order.ID, "REFUND_SUCCESS")
	require.NoError(t, err)
	require.Equal(t, 1, successAudits)
}

func TestFinalizePendingRefundSuccessRollsBackPostDeductionFailure(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	order := createPendingRefundOrderForTest(t, ctx, client, "finalize-rollback")
	_, err := client.ExecContext(ctx, `UPDATE users SET balance = $1, updated_at = $2 WHERE id = $3`, 100, time.Now().UTC(), order.UserID)
	require.NoError(t, err)

	svc := &PaymentService{
		entClient: client,
		userRepo: &mockUserRepo{deductAvailableBalanceFn: func(ctx context.Context, id int64, amount float64) (float64, error) {
			tx := dbent.TxFromContext(ctx)
			require.NotNil(t, tx)
			if _, updateErr := AddUserBalanceSQL(ctx, tx.Client(), id, -amount, false); updateErr != nil {
				return 0, updateErr
			}
			return 0, errors.New("injected failure after deduction")
		}},
	}

	result, err := svc.finalizePendingRefundSuccessWithDeduction(ctx, svc.refundFinalizePlan(order), true)
	require.Nil(t, result)
	require.ErrorContains(t, err, "injected failure after deduction")

	user, err := GetUserByIDSQL(ctx, client, order.UserID)
	require.NoError(t, err)
	require.Equal(t, 100.0, user.Balance)
	reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusRefundPending, reloaded.Status)
	successAudits, err := testCountPaymentAuditLogsByOrder(ctx, client, order.ID, "REFUND_SUCCESS")
	require.NoError(t, err)
	require.Zero(t, successAudits)
}

func TestQueryAndFinalizeRefundUnsupportedProviderReturnsClearError(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	order := createPendingRefundOrderForTest(t, ctx, client, "query-finalize-unsupported")
	svc := &PaymentService{entClient: client, loadBalancer: &captureLoadBalancer{}}
	restore := replacePaymentProviderFactoryForTest(t, refundProviderTestDouble{})
	defer restore()

	result, err := svc.QueryAndFinalizeRefund(ctx, order.ID)
	require.Nil(t, result)
	require.Error(t, err)
	require.Equal(t, "REFUND_QUERY_UNSUPPORTED", infraerrors.Reason(err))
}

func createPendingRefundOrderForTest(t *testing.T, ctx context.Context, client *dbent.Client, suffix string) *PaymentOrder {
	t.Helper()

	user, err := CreateUserSQL(ctx, client, &User{Email: suffix + "@example.com", PasswordHash: "hash", Username: suffix})
	require.NoError(t, err)

	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeStripe,
		Name:           suffix + "-provider",
		Config:         "{}",
		SupportedTypes: "stripe",
		Enabled:        true,
		RefundEnabled:  true,
	})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:             user.ID,
		UserEmail:          user.Email,
		UserName:           user.Username,
		Amount:             100,
		PayAmount:          100,
		FeeRate:            0,
		RechargeCode:       "REFUND-" + suffix,
		OutTradeNo:         "sub2_" + suffix,
		PaymentType:        payment.TypeStripe,
		PaymentTradeNo:     "pi_" + suffix,
		OrderType:          payment.OrderTypeBalance,
		Status:             OrderStatusRefundPending,
		RefundAmount:       100,
		RefundReason:       testPtr("pending refund"),
		ExpiresAt:          time.Now().Add(time.Hour),
		PaidAt:             testPtr(time.Now()),
		ClientIP:           "127.0.0.1",
		SrcHost:            "api.example.com",
		ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
	})
	require.NoError(t, err)

	_, err = CreatePaymentAuditLog(ctx, client, &PaymentAuditLog{
		OrderID:  strconv.FormatInt(order.ID, 10),
		Action:   "REFUND_PENDING",
		Operator: "admin",
		Detail:   `{"refundID":"rf_test","deductionRollbackOK":true,"balanceRolledBack":100}`,
	})
	require.NoError(t, err)
	return order
}

func replacePaymentProviderFactoryForTest(t *testing.T, prov payment.Provider) func() {
	t.Helper()
	original := createPaymentProviderFromInstance
	createPaymentProviderFromInstance = func(providerKey, instanceID string, config map[string]string) (payment.Provider, error) {
		return prov, nil
	}
	return func() { createPaymentProviderFromInstance = original }
}

type refundProviderTestDouble struct{}

func (refundProviderTestDouble) Name() string { return "refund-test" }
func (refundProviderTestDouble) ProviderKey() string {
	return payment.TypeStripe
}
func (refundProviderTestDouble) SupportedTypes() []payment.PaymentType {
	return []payment.PaymentType{payment.TypeStripe}
}
func (refundProviderTestDouble) CreatePayment(context.Context, payment.CreatePaymentRequest) (*payment.CreatePaymentResponse, error) {
	return nil, nil
}
func (refundProviderTestDouble) QueryOrder(context.Context, string) (*payment.QueryOrderResponse, error) {
	return nil, nil
}
func (refundProviderTestDouble) VerifyNotification(context.Context, string, map[string]string) (*payment.PaymentNotification, error) {
	return nil, nil
}
func (refundProviderTestDouble) Refund(context.Context, payment.RefundRequest) (*payment.RefundResponse, error) {
	return nil, nil
}

type refundQueryProviderTestDouble struct {
	refundProviderTestDouble
	refundResponse *payment.RefundResponse
}

func (p *refundQueryProviderTestDouble) QueryRefund(context.Context, payment.RefundQueryRequest) (*payment.RefundResponse, error) {
	return p.refundResponse, nil
}

type cumulativeAffiliateReversalStub struct {
	*paymentFulfillmentAffiliateRepoStub
	inviterID       int64
	accrued         float64
	alreadyReversed float64
	ratios          []float64
	forceZero       bool
}

func (r *cumulativeAffiliateReversalStub) ReverseQuotaForOrderDetailed(_ context.Context, _ int64, ratio float64) (AffiliateRebateReversalDetail, error) {
	r.ratios = append(r.ratios, ratio)
	detail := AffiliateRebateReversalDetail{
		InviterID:       r.inviterID,
		Accrued:         r.accrued,
		AlreadyReversed: r.alreadyReversed,
	}
	if r.forceZero {
		return detail, nil
	}
	target := r.accrued * ratio
	if target > r.accrued {
		target = r.accrued
	}
	delta := roundTo(target-r.alreadyReversed, 8)
	if delta <= 0 {
		return detail, nil
	}
	r.alreadyReversed = roundTo(r.alreadyReversed+delta, 8)
	detail.TotalReversed = delta
	detail.BalanceDeducted = delta
	return detail, nil
}

func TestPaymentRefund_MultiPartialRefundsPassCumulativeAffiliateRatioAndAccumulateRefundAmount(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := client.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action)")
	require.NoError(t, err)

	u, err := CreateUserSQL(ctx, client, &User{Email: "partial-aff@example.com", PasswordHash: "hash", Username: "partial-aff"})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:         u.ID,
		UserEmail:      u.Email,
		UserName:       u.Username,
		Amount:         100,
		PayAmount:      100,
		FeeRate:        0,
		RechargeCode:   "PARTIAL-AFF-100",
		OutTradeNo:     "sub2_partial_aff_100",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "trade_partial_aff_100",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusRefunding,
		ExpiresAt:      time.Now().Add(time.Hour),
		PaidAt:         testPtr(time.Now()),
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	affRepo := &cumulativeAffiliateReversalStub{
		paymentFulfillmentAffiliateRepoStub: &paymentFulfillmentAffiliateRepoStub{},
		inviterID:                           99,
		accrued:                             2.0,
	}
	authInvalidator := &fakeAuthCacheInvalidator{}
	billingCacheStub := &recordingAffiliateBillingCache{}
	affSvc := NewAffiliateService(affRepo, nil, authInvalidator, &BillingCacheService{cache: billingCacheStub})
	svc := &PaymentService{entClient: client, affiliateService: affSvc}

	// Partial refund 1: 50 of 100 -> cumulative ratio = 0.5, status PARTIALLY_REFUNDED, refund_amount = 50.
	_, err = svc.markRefundOk(ctx, &RefundPlan{
		OrderID:             order.ID,
		Order:               order,
		RefundAmount:        50,
		PriorRefundedAmount: 0,
		Reason:              "partial 1",
	})
	require.NoError(t, err)
	reloaded1, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPartiallyRefunded, reloaded1.Status)
	require.InDelta(t, 50.0, reloaded1.RefundAmount, 1e-9)
	require.Len(t, affRepo.ratios, 1)
	require.InDelta(t, 0.5, affRepo.ratios[0], 1e-9)
	require.InDelta(t, 1.0, affRepo.alreadyReversed, 1e-9)

	// Partial refund 2: remaining 50 of 100 (using pre-update reloaded1 with Status=PARTIALLY_REFUNDED, RefundAmount=50)
	// -> cumulative ratio = 1.0, status REFUNDED, refund_amount = 100, total reversed = 2.0 (100%)!
	_, err = svc.markRefundOk(ctx, &RefundPlan{
		OrderID:      order.ID,
		Order:        reloaded1,
		RefundAmount: 50,
		Reason:       "partial 2",
	})
	require.NoError(t, err)
	reloaded2, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusRefunded, reloaded2.Status)
	require.InDelta(t, 100.0, reloaded2.RefundAmount, 1e-9)
	require.Len(t, affRepo.ratios, 2)
	require.InDelta(t, 1.0, affRepo.ratios[1], 1e-9)
	require.InDelta(t, 2.0, affRepo.alreadyReversed, 1e-9)
	require.Equal(t, []int64{99, 99}, authInvalidator.invalidatedUserIDs)
	require.Equal(t, []int64{99, 99}, billingCacheStub.invalidatedUsers)

	// Verify BOTH REFUND_SUCCESS and BOTH AFFILIATE_REBATE_REVERSED audit logs persisted cleanly under migration 131 unique index.
	refundSuccessAudits, err := queryPaymentAuditLogRows(
		ctx, client,
		`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id = $1 AND action LIKE $2 ESCAPE '\' ORDER BY id ASC`,
		strconv.FormatInt(order.ID, 10), escapePaymentLikePattern("REFUND_SUCCESS")+"%",
	)
	require.NoError(t, err)
	require.Len(t, refundSuccessAudits, 2)

	audits, err := queryPaymentAuditLogRows(
		ctx, client,
		`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id = $1 AND action LIKE $2 ESCAPE '\' ORDER BY id ASC`,
		strconv.FormatInt(order.ID, 10), escapePaymentLikePattern("AFFILIATE_REBATE_REVERSED")+"%",
	)
	require.NoError(t, err)
	require.Len(t, audits, 2)
	require.Equal(t, "AFFILIATE_REBATE_REVERSED", audits[0].Action)
	require.Contains(t, audits[0].Detail, `"balanceDeducted":1`)
	require.Contains(t, audits[0].Detail, `"inviterID":99`)
	require.LessOrEqual(t, len(audits[1].Action), maxPaymentAuditActionLen)
	require.Contains(t, audits[1].Detail, `"balanceDeducted":1`)

	// Repeat reversal when already 100% reversed writes AFFILIATE_REBATE_REVERSAL_SKIPPED (never silent).
	svc.reverseAffiliateRebateForRefund(ctx, &RefundPlan{
		OrderID:             order.ID,
		Order:               reloaded2,
		RefundAmount:        50,
		PriorRefundedAmount: 50,
	})
	skippedAudits, err := testListPaymentAuditLogsByAction(ctx, client, order.ID, "AFFILIATE_REBATE_REVERSAL_SKIPPED")
	require.NoError(t, err)
	require.Len(t, skippedAudits, 1)
	require.Contains(t, skippedAudits[0].Detail, `"reason":"already_reversed"`)
}

func TestPaymentRefund_4x25PartialRefundsReverse100PercentAffiliateRebate(t *testing.T) {
	ctx := context.Background()
	affRepo := &cumulativeAffiliateReversalStub{
		paymentFulfillmentAffiliateRepoStub: &paymentFulfillmentAffiliateRepoStub{},
		inviterID:                           55,
		accrued:                             4.0,
	}
	affSvc := NewAffiliateService(affRepo, nil, nil, nil)
	svc := &PaymentService{affiliateService: affSvc}

	for i := 0; i < 4; i++ {
		svc.reverseAffiliateRebateForRefund(ctx, &RefundPlan{
			OrderID:             7001,
			Order:               &PaymentOrder{ID: 7001, Amount: 200},
			RefundAmount:        50,
			PriorRefundedAmount: float64(i * 50),
		})
	}
	require.Equal(t, []float64{0.25, 0.5, 0.75, 1.0}, affRepo.ratios)
	require.InDelta(t, 4.0, affRepo.alreadyReversed, 1e-9)
}

type multiPartialRefundProvider struct {
	refundProviderTestDouble
	responses []*payment.RefundResponse
	errs      []error
	requests  []payment.RefundRequest
	calls     int
}

func (p *multiPartialRefundProvider) Refund(_ context.Context, req payment.RefundRequest) (*payment.RefundResponse, error) {
	p.requests = append(p.requests, req)
	idx := p.calls
	p.calls++
	var resp *payment.RefundResponse
	var err error
	if idx < len(p.responses) {
		resp = p.responses[idx]
	}
	if idx < len(p.errs) {
		err = p.errs[idx]
	}
	return resp, err
}

func TestPaymentRefund_EndToEndMultiPartialPrepareExecuteGuardsAndPending(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := client.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action)")
	require.NoError(t, err)

	u, err := CreateUserSQL(ctx, client, &User{Email: "e2e-partial@example.com", PasswordHash: "hash", Username: "e2e-partial", Balance: 100})
	require.NoError(t, err)

	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeStripe,
		Name:           "stripe-partial-e2e",
		Config:         "{}",
		SupportedTypes: "stripe",
		Enabled:        true,
		RefundEnabled:  true,
	})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:             u.ID,
		UserEmail:          u.Email,
		UserName:           u.Username,
		Amount:             100,
		PayAmount:          100,
		FeeRate:            0,
		RechargeCode:       "E2E-PARTIAL-100",
		OutTradeNo:         "sub2_e2e_partial_100",
		PaymentType:        payment.TypeStripe,
		PaymentTradeNo:     "pi_e2e_partial_100",
		OrderType:          payment.OrderTypeBalance,
		Status:             OrderStatusCompleted,
		ExpiresAt:          time.Now().Add(time.Hour),
		PaidAt:             testPtr(time.Now()),
		ClientIP:           "127.0.0.1",
		SrcHost:            "api.example.com",
		ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
	})
	require.NoError(t, err)

	affRepo := &cumulativeAffiliateReversalStub{
		paymentFulfillmentAffiliateRepoStub: &paymentFulfillmentAffiliateRepoStub{},
		inviterID:                           88,
		accrued:                             2.0,
	}
	prov := &multiPartialRefundProvider{
		responses: []*payment.RefundResponse{
			{Status: payment.ProviderStatusSuccess, RefundID: "re_part_1"},
			nil,
			{Status: payment.ProviderStatusSuccess, RefundID: "re_part_2"},
		},
		errs: []error{
			nil,
			errors.New("transient gateway error"),
			nil,
		},
	}
	restore := replacePaymentProviderFactoryForTest(t, prov)
	defer restore()

	userRepo := &transactionalBalanceUserRepo{client: client}
	svc := &PaymentService{
		entClient:        client,
		userRepo:         userRepo,
		loadBalancer:     &captureLoadBalancer{},
		affiliateService: NewAffiliateService(affRepo, nil, nil, nil),
	}

	// 1. Prepare & Execute partial refund #1 (50 of 100).
	plan1, early, err := svc.PrepareRefund(ctx, order.ID, 50, "part 1", false, true)
	require.NoError(t, err)
	require.Nil(t, early)
	require.Zero(t, plan1.PriorRefundedAmount)
	res1, err := svc.ExecuteRefund(ctx, plan1)
	require.NoError(t, err)
	require.True(t, res1.Success)
	o1, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPartiallyRefunded, o1.Status)
	require.InDelta(t, 50.0, o1.RefundAmount, 1e-9)

	// 2. Over-refunding remaining amount (51 > 50) MUST be rejected.
	_, _, err = svc.PrepareRefund(ctx, order.ID, 51, "over-refund", false, true)
	require.Error(t, err)
	require.Equal(t, "REFUND_AMOUNT_EXCEEDED", infraerrors.Reason(err))

	// 3. Default amt=0 on PARTIALLY_REFUNDED defaults to remaining refundable (50), not full 100.
	plan2, early, err := svc.PrepareRefund(ctx, order.ID, 0, "part 2", false, true)
	require.NoError(t, err)
	require.Nil(t, early)
	require.InDelta(t, 50.0, plan2.RefundAmount, 1e-9)
	require.InDelta(t, 50.0, plan2.PriorRefundedAmount, 1e-9)

	// 4. Stale plan prepared before partial #1 (Status=COMPLETED) MUST be rejected by ExecuteRefund.
	_, err = svc.ExecuteRefund(ctx, plan1)
	require.Error(t, err)
	require.Equal(t, "CONFLICT", infraerrors.Reason(err))

	// 5. Gateway failure on partial #2 rolls back balance and restores PARTIALLY_REFUNDED (NOT COMPLETED).
	resFail, err := svc.ExecuteRefund(ctx, plan2)
	require.NoError(t, err)
	require.False(t, resFail.Success)
	oAfterFail, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPartiallyRefunded, oAfterFail.Status)
	require.InDelta(t, 50.0, oAfterFail.RefundAmount, 1e-9)

	// 6. Retry partial #2 succeeds -> REFUNDED, RefundAmount=100, affiliate 100% reversed, unique audit rows preserved.
	plan2Retry, early, err := svc.PrepareRefund(ctx, order.ID, 50, "part 2 retry", false, true)
	require.NoError(t, err)
	require.Nil(t, early)
	res2, err := svc.ExecuteRefund(ctx, plan2Retry)
	require.NoError(t, err)
	require.True(t, res2.Success)
	o2, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusRefunded, o2.Status)
	require.InDelta(t, 100.0, o2.RefundAmount, 1e-9)
	require.Equal(t, []float64{0.5, 1.0}, affRepo.ratios)
	require.InDelta(t, 2.0, affRepo.alreadyReversed, 1e-9)
	require.Len(t, prov.requests, 3)
	require.NotEmpty(t, prov.requests[0].IdempotencyKey)
	require.NotEmpty(t, prov.requests[1].IdempotencyKey)
	require.NotEqual(t, prov.requests[0].IdempotencyKey, prov.requests[1].IdempotencyKey, "equal-amount 2nd installment must get a new idempotency key")
	require.Equal(t, prov.requests[1].IdempotencyKey, prov.requests[2].IdempotencyKey, "retry of failed 2nd installment must reuse its persisted idempotency key")

	// 7. Pending 2nd partial refund preserves PriorRefundedAmount through QueryAndFinalizeRefund under unique audit index.
	orderPending, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:             u.ID,
		UserEmail:          u.Email,
		UserName:           u.Username,
		Amount:             100,
		PayAmount:          100,
		FeeRate:            0,
		RechargeCode:       "E2E-PARTIAL-PENDING",
		OutTradeNo:         "sub2_e2e_partial_pending",
		PaymentType:        payment.TypeStripe,
		PaymentTradeNo:     "pi_e2e_partial_pending",
		OrderType:          payment.OrderTypeBalance,
		Status:             OrderStatusPartiallyRefunded,
		RefundAmount:       40,
		ExpiresAt:          time.Now().Add(time.Hour),
		PaidAt:             testPtr(time.Now()),
		ClientIP:           "127.0.0.1",
		SrcHost:            "api.example.com",
		ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
	})
	require.NoError(t, err)
	// Seed first refund's canonical audit rows so the 2nd pending refund MUST handle unique-index collision cleanly.
	svc.writeAuditLog(ctx, orderPending.ID, "REFUND_PENDING", "admin", map[string]any{"refundID": "re_p1"})
	svc.writeAuditLog(ctx, orderPending.ID, "REFUND_SUCCESS", "admin", map[string]any{"refundAmount": 40})
	svc.writeAuditLog(ctx, orderPending.ID, "AFFILIATE_REBATE_REVERSED", "system", map[string]any{"amount": 0.8})

	affRepoPending := &cumulativeAffiliateReversalStub{
		paymentFulfillmentAffiliateRepoStub: &paymentFulfillmentAffiliateRepoStub{},
		inviterID:                           91,
		accrued:                             2.0,
		alreadyReversed:                     0.8,
	}
	svcPending := &PaymentService{
		entClient:        client,
		userRepo:         userRepo,
		loadBalancer:     &captureLoadBalancer{},
		affiliateService: NewAffiliateService(affRepoPending, nil, nil, nil),
	}
	_, err = svcPending.markRefundPending(ctx, &RefundPlan{
		OrderID:             orderPending.ID,
		Order:               orderPending,
		RefundAmount:        60,
		PriorRefundedAmount: 40,
		Reason:              "part 2 pending",
		DeductionType:       payment.DeductionTypeBalance,
		BalanceToDeduct:     0,
	}, &payment.RefundResponse{Status: payment.ProviderStatusPending, RefundID: "re_p2"})
	require.NoError(t, err)

	restoreQuery := replacePaymentProviderFactoryForTest(t, &refundQueryProviderTestDouble{
		refundResponse: &payment.RefundResponse{Status: payment.ProviderStatusSuccess, RefundID: "re_p2"},
	})
	defer restoreQuery()

	finalRes, err := svcPending.QueryAndFinalizeRefund(ctx, orderPending.ID)
	require.NoError(t, err)
	require.True(t, finalRes.Success)
	reloadedPending, err := GetPaymentOrderByID(ctx, client, orderPending.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusRefunded, reloadedPending.Status)
	require.InDelta(t, 100.0, reloadedPending.RefundAmount, 1e-9)
	require.Equal(t, []float64{1.0}, affRepoPending.ratios)
	require.InDelta(t, 2.0, affRepoPending.alreadyReversed, 1e-9)

	// 8. Pending 2nd partial refund that FAILS at gateway restores PARTIALLY_REFUNDED and PriorRefundedAmount.
	orderPendingFail, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:             u.ID,
		UserEmail:          u.Email,
		UserName:           u.Username,
		Amount:             100,
		PayAmount:          100,
		FeeRate:            0,
		RechargeCode:       "E2E-PARTIAL-PENDING-FAIL",
		OutTradeNo:         "sub2_e2e_partial_pending_fail",
		PaymentType:        payment.TypeStripe,
		PaymentTradeNo:     "pi_e2e_partial_pending_fail",
		OrderType:          payment.OrderTypeBalance,
		Status:             OrderStatusPartiallyRefunded,
		RefundAmount:       40,
		ExpiresAt:          time.Now().Add(time.Hour),
		PaidAt:             testPtr(time.Now()),
		ClientIP:           "127.0.0.1",
		SrcHost:            "api.example.com",
		ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
	})
	require.NoError(t, err)
	_, err = svcPending.markRefundPending(ctx, &RefundPlan{
		OrderID:             orderPendingFail.ID,
		Order:               orderPendingFail,
		RefundAmount:        60,
		PriorRefundedAmount: 40,
		Reason:              "part 2 pending fail",
		DeductionType:       payment.DeductionTypeBalance,
		BalanceToDeduct:     0,
	}, &payment.RefundResponse{Status: payment.ProviderStatusPending, RefundID: "re_p2_fail"})
	require.NoError(t, err)
	restoreFailQuery := replacePaymentProviderFactoryForTest(t, &refundQueryProviderTestDouble{
		refundResponse: &payment.RefundResponse{Status: payment.ProviderStatusFailed, RefundID: "re_p2_fail"},
	})
	defer restoreFailQuery()
	failRes, err := svcPending.QueryAndFinalizeRefund(ctx, orderPendingFail.ID)
	require.NoError(t, err)
	require.False(t, failRes.Success)
	reloadedFail, err := GetPaymentOrderByID(ctx, client, orderPendingFail.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPartiallyRefunded, reloadedFail.Status)
	require.InDelta(t, 40.0, reloadedFail.RefundAmount, 1e-9)
}

func TestPaymentRefund_ReverseAffiliateRebateSurvivesCanceledParentContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	client := newPaymentConfigServiceTestClient(t)
	affRepo := &cumulativeAffiliateReversalStub{
		paymentFulfillmentAffiliateRepoStub: &paymentFulfillmentAffiliateRepoStub{},
		inviterID:                           66,
		accrued:                             2.0,
	}
	svc := &PaymentService{
		entClient:        client,
		affiliateService: NewAffiliateService(affRepo, nil, nil, nil),
	}
	svc.reverseAffiliateRebateForRefund(ctx, &RefundPlan{
		OrderID:      8801,
		Order:        &PaymentOrder{ID: 8801, Amount: 100},
		RefundAmount: 100,
	})
	require.InDelta(t, 2.0, affRepo.alreadyReversed, 1e-9)
	audits, err := testListPaymentAuditLogsByAction(context.Background(), client, 8801, "AFFILIATE_REBATE_REVERSED")
	require.NoError(t, err)
	require.Len(t, audits, 1)
}

type failOnceUpdateBalanceUserRepo struct {
	*transactionalBalanceUserRepo
	failUpdateBalance bool
}

func (r *failOnceUpdateBalanceUserRepo) UpdateBalance(ctx context.Context, id int64, delta float64) error {
	if r.failUpdateBalance {
		return errors.New("simulated rollback db failure")
	}
	return r.transactionalBalanceUserRepo.UpdateBalance(ctx, id, delta)
}

func (r *failOnceUpdateBalanceUserRepo) AdjustBalance(ctx context.Context, id int64, delta float64) (BalanceChange, error) {
	if r.failUpdateBalance && delta > 0 {
		return BalanceChange{}, errors.New("simulated rollback db failure")
	}
	return r.transactionalBalanceUserRepo.AdjustBalance(ctx, id, delta)
}

func (r *failOnceUpdateBalanceUserRepo) DeductAvailableBalance(ctx context.Context, id int64, amount float64) (float64, error) {
	u, err := GetUserByIDSQL(ctx, r.client, id)
	if err != nil {
		return 0, err
	}
	deducted := math.Min(u.Balance, amount)
	if deducted <= 0 {
		return 0, nil
	}
	if _, err := r.client.ExecContext(ctx, `UPDATE users SET balance = $1, updated_at = $2 WHERE id = $3`, u.Balance-deducted, time.Now().UTC(), id); err != nil {
		return 0, err
	}
	return deducted, nil
}

type stubRefundSubscriptionRepo struct {
	UserSubscriptionRepository
	sub          *UserSubscription
	extendDeltas []int
}

func (r *stubRefundSubscriptionRepo) GetActiveByUserIDAndGroupID(_ context.Context, userID, groupID int64) (*UserSubscription, error) {
	if r.sub != nil && r.sub.UserID == userID && r.sub.GroupID == groupID {
		cp := *r.sub
		return &cp, nil
	}
	return nil, ErrSubscriptionNotFound
}

func (r *stubRefundSubscriptionRepo) GetByID(_ context.Context, id int64) (*UserSubscription, error) {
	if r.sub != nil && r.sub.ID == id {
		cp := *r.sub
		return &cp, nil
	}
	return nil, ErrSubscriptionNotFound
}

func (r *stubRefundSubscriptionRepo) ExtendExpiry(_ context.Context, id int64, newExpiresAt time.Time) error {
	if r.sub != nil && r.sub.ID == id {
		delta := int(math.Round(newExpiresAt.Sub(r.sub.ExpiresAt).Hours() / 24))
		r.extendDeltas = append(r.extendDeltas, delta)
		r.sub.ExpiresAt = newExpiresAt
	}
	return nil
}

func TestPaymentRefund_CodeRabbitMajorRegressions(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := client.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action)")
	require.NoError(t, err)

	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeStripe,
		Name:           "stripe-cr-reg",
		Config:         "{}",
		SupportedTypes: "stripe",
		Enabled:        true,
		RefundEnabled:  true,
	})
	require.NoError(t, err)

	t.Run("subscription partial refunds cap total deducted days to original grant", func(t *testing.T) {
		u, err := CreateUserSQL(ctx, client, &User{Email: "sub-partial@example.com", PasswordHash: "hash", Username: "sub-partial"})
		require.NoError(t, err)
		grpID := int64(9001)
		subDays := 30
		order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:              u.ID,
			UserEmail:           u.Email,
			UserName:            u.Username,
			Amount:              100,
			PayAmount:           100,
			FeeRate:             0,
			RechargeCode:        "SUB-PARTIAL-1",
			OutTradeNo:          "sub2_sub_partial_1",
			PaymentType:         payment.TypeStripe,
			PaymentTradeNo:      "pi_sub_partial_1",
			OrderType:           payment.OrderTypeSubscription,
			SubscriptionGroupID: testPtr(grpID),
			SubscriptionDays:    testPtr(subDays),
			Status:              OrderStatusCompleted,
			ExpiresAt:           time.Now().Add(time.Hour),
			PaidAt:              testPtr(time.Now()),
			ClientIP:            "127.0.0.1",
			SrcHost:             "api.example.com",
			ProviderInstanceID:  testPtr(strconv.FormatInt(inst.ID, 10)),
		})
		require.NoError(t, err)

		subRepo := &stubRefundSubscriptionRepo{
			sub: &UserSubscription{
				ID:        77,
				UserID:    u.ID,
				GroupID:   grpID,
				Status:    SubscriptionStatusActive,
				ExpiresAt: time.Now().Add(90 * 24 * time.Hour),
			},
		}
		subSvc := NewSubscriptionService(nil, subRepo, nil, nil, nil)
		prov := &multiPartialRefundProvider{
			responses: []*payment.RefundResponse{
				{Status: payment.ProviderStatusSuccess, RefundID: "re_sub_1"},
				{Status: payment.ProviderStatusSuccess, RefundID: "re_sub_2"},
			},
		}
		restore := replacePaymentProviderFactoryForTest(t, prov)
		defer restore()

		svc := &PaymentService{
			entClient:       client,
			subscriptionSvc: subSvc,
			loadBalancer:    &captureLoadBalancer{},
		}

		p1, early, err := svc.PrepareRefund(ctx, order.ID, 50, "sub part 1", false, true)
		require.NoError(t, err)
		require.Nil(t, early)
		require.Equal(t, 15, p1.SubDaysToDeduct)
		res1, err := svc.ExecuteRefund(ctx, p1)
		require.NoError(t, err)
		require.True(t, res1.Success)

		p2, early, err := svc.PrepareRefund(ctx, order.ID, 50, "sub part 2", false, true)
		require.NoError(t, err)
		require.Nil(t, early)
		require.Equal(t, 15, p2.SubDaysToDeduct)
		res2, err := svc.ExecuteRefund(ctx, p2)
		require.NoError(t, err)
		require.True(t, res2.Success)
		require.Equal(t, []int{-15, -15}, subRepo.extendDeltas, "two 50% refunds of a 30-day sub must deduct 30 days total, never 60")
	})

	t.Run("preserve settled total across rollback failure and consume rollback marker on retry", func(t *testing.T) {
		u, err := CreateUserSQL(ctx, client, &User{Email: "rb-marker@example.com", PasswordHash: "hash", Username: "rb-marker", Balance: 100})
		require.NoError(t, err)
		order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:             u.ID,
			UserEmail:          u.Email,
			UserName:           u.Username,
			Amount:             100,
			PayAmount:          100,
			FeeRate:            0,
			RechargeCode:       "RB-MARKER-1",
			OutTradeNo:         "sub2_rb_marker_1",
			PaymentType:        payment.TypeStripe,
			PaymentTradeNo:     "pi_rb_marker_1",
			OrderType:          payment.OrderTypeBalance,
			Status:             OrderStatusCompleted,
			ExpiresAt:          time.Now().Add(time.Hour),
			PaidAt:             testPtr(time.Now()),
			ClientIP:           "127.0.0.1",
			SrcHost:            "api.example.com",
			ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
		})
		require.NoError(t, err)

		userRepo := &failOnceUpdateBalanceUserRepo{
			transactionalBalanceUserRepo: &transactionalBalanceUserRepo{client: client},
		}
		prov := &multiPartialRefundProvider{
			responses: []*payment.RefundResponse{
				{Status: payment.ProviderStatusSuccess, RefundID: "re_rb_40"},
				nil,
				{Status: payment.ProviderStatusSuccess, RefundID: "re_rb_20"},
				{Status: payment.ProviderStatusSuccess, RefundID: "re_rb_20_next"},
				{Status: payment.ProviderStatusSuccess, RefundID: "re_rb_20_final"},
			},
			errs: []error{
				nil,
				errors.New("gw timeout"),
				nil,
				nil,
				nil,
			},
		}
		restore := replacePaymentProviderFactoryForTest(t, prov)
		defer restore()

		svc := &PaymentService{
			entClient:    client,
			userRepo:     userRepo,
			loadBalancer: &captureLoadBalancer{},
		}

		// 1. Settle 40 -> balance becomes 60, order PARTIALLY_REFUNDED(40).
		p1, _, err := svc.PrepareRefund(ctx, order.ID, 40, "part 40", false, true)
		require.NoError(t, err)
		res1, err := svc.ExecuteRefund(ctx, p1)
		require.NoError(t, err)
		require.True(t, res1.Success)

		// 2. Attempt 20 with gateway failure AND rollback failure -> balance becomes 40, order REFUND_FAILED.
		userRepo.failUpdateBalance = true
		p2, _, err := svc.PrepareRefund(ctx, order.ID, 20, "part 20 fail", false, true)
		require.NoError(t, err)
		_, err = svc.ExecuteRefund(ctx, p2)
		require.Error(t, err)
		oFailed, err := GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusRefundFailed, oFailed.Status)

		// 3. Retry 20 on REFUND_FAILED MUST preserve prior settled 40, reuse retained 20 deduction,
		// reuse installment key, and settle cumulative 60 (NOT 20).
		userRepo.failUpdateBalance = false
		p2Retry, early, err := svc.PrepareRefund(ctx, order.ID, 20, "part 20 retry", false, true)
		require.NoError(t, err)
		require.Nil(t, early)
		require.InDelta(t, 40.0, p2Retry.PriorRefundedAmount, 1e-9)
		res2, err := svc.ExecuteRefund(ctx, p2Retry)
		require.NoError(t, err)
		require.True(t, res2.Success)
		require.Equal(t, prov.requests[1].IdempotencyKey, prov.requests[2].IdempotencyKey)
		o60, err := GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusPartiallyRefunded, o60.Status)
		require.InDelta(t, 60.0, o60.RefundAmount, 1e-9)
		uAfter60, err := GetUserByIDSQL(ctx, client, u.ID)
		require.NoError(t, err)
		require.InDelta(t, 40.0, uAfter60.Balance, 1e-9, "retry must not double-deduct retained 20")

		// 4. Subsequent 20 installment MUST NOT reuse consumed rollback marker -> MUST deduct its own 20 (balance 40 -> 20).
		p3, _, err := svc.PrepareRefund(ctx, order.ID, 20, "part 20 next", false, true)
		require.NoError(t, err)
		res3, err := svc.ExecuteRefund(ctx, p3)
		require.NoError(t, err)
		require.True(t, res3.Success)
		uAfter80, err := GetUserByIDSQL(ctx, client, u.ID)
		require.NoError(t, err)
		require.InDelta(t, 20.0, uAfter80.Balance, 1e-9, "next equal-amount installment must deduct its own balance")

		// 5. Subsequent different-amount installment (remaining 20 -> or test 15 + 5) is NOT rejected by stale marker.
		p4, _, err := svc.PrepareRefund(ctx, order.ID, 15, "part 15 diff", false, true)
		require.NoError(t, err)
		res4, err := svc.ExecuteRefund(ctx, p4)
		require.NoError(t, err)
		require.True(t, res4.Success)
		uAfter95, err := GetUserByIDSQL(ctx, client, u.ID)
		require.NoError(t, err)
		require.InDelta(t, 5.0, uAfter95.Balance, 1e-9)
	})

	t.Run("failed first pending refund does not count attempted amount as prior settled", func(t *testing.T) {
		u, err := CreateUserSQL(ctx, client, &User{Email: "first-pending-fail@example.com", PasswordHash: "hash", Username: "first-pending-fail", Balance: 100})
		require.NoError(t, err)
		order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:             u.ID,
			UserEmail:          u.Email,
			UserName:           u.Username,
			Amount:             100,
			PayAmount:          100,
			FeeRate:            0,
			RechargeCode:       "FIRST-PEND-FAIL",
			OutTradeNo:         "sub2_first_pend_fail",
			PaymentType:        payment.TypeStripe,
			PaymentTradeNo:     "pi_first_pend_fail",
			OrderType:          payment.OrderTypeBalance,
			Status:             OrderStatusRefundFailed,
			RefundAmount:       50, // legacy stale attempted amount with zero REFUND_SUCCESS
			ExpiresAt:          time.Now().Add(time.Hour),
			PaidAt:             testPtr(time.Now()),
			ClientIP:           "127.0.0.1",
			SrcHost:            "api.example.com",
			ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
		})
		require.NoError(t, err)

		svc := &PaymentService{
			entClient: client,
			userRepo:  &transactionalBalanceUserRepo{client: client},
		}
		plan, early, err := svc.PrepareRefund(ctx, order.ID, 0, "retry full", false, true)
		require.NoError(t, err)
		require.Nil(t, early)
		require.Zero(t, plan.PriorRefundedAmount)
		require.InDelta(t, 100.0, plan.RefundAmount, 1e-9)
	})

	t.Run("QueryAndFinalizeRefund fails closed when pending audit read fails", func(t *testing.T) {
		isolatedClient := newPaymentConfigServiceTestClient(t)
		order := createPendingRefundOrderForTest(t, ctx, isolatedClient, "audit-read-err")
		// Drop payment_audit_logs in this isolated test SQLite DB so the audit lookup fails
		// while PaymentOrder and PaymentProviderInstance reads still succeed.
		_, err := isolatedClient.ExecContext(ctx, "DROP TABLE payment_audit_logs")
		require.NoError(t, err)

		called := false
		restoreCheck := replacePaymentProviderFactoryForTest(t, &queryCallDetectorProvider{
			onQuery: func() { called = true },
		})
		defer restoreCheck()

		svc := &PaymentService{
			entClient:    isolatedClient,
			loadBalancer: &captureLoadBalancer{},
		}
		res, err := svc.QueryAndFinalizeRefund(ctx, order.ID)
		require.Error(t, err)
		require.Nil(t, res)
		require.False(t, called, "must not query provider or finalize when pending audit lookup fails")
		stillPending, err := GetPaymentOrderByID(ctx, isolatedClient, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusRefundPending, stillPending.Status)
	})

	t.Run("forced partial-balance retry matches original refund amount and deduct=false is rejected", func(t *testing.T) {
		u, err := CreateUserSQL(ctx, client, &User{
			Email:        "forced-rb@example.com",
			PasswordHash: "hash",
			Username:     "forced-rb",
			Balance:      10, // only 10 available for a 20 forced refund
		})
		require.NoError(t, err)
		order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:             u.ID,
			UserEmail:          u.Email,
			UserName:           u.Username,
			Amount:             100,
			PayAmount:          100,
			FeeRate:            0,
			RechargeCode:       "FORCED-RB-1",
			OutTradeNo:         "sub2_forced_rb_1",
			PaymentType:        payment.TypeStripe,
			PaymentTradeNo:     "pi_forced_rb_1",
			OrderType:          payment.OrderTypeBalance,
			Status:             OrderStatusCompleted,
			ExpiresAt:          time.Now().Add(time.Hour),
			PaidAt:             testPtr(time.Now()),
			ClientIP:           "127.0.0.1",
			SrcHost:            "api.example.com",
			ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
		})
		require.NoError(t, err)

		userRepo := &failOnceUpdateBalanceUserRepo{
			transactionalBalanceUserRepo: &transactionalBalanceUserRepo{client: client},
			failUpdateBalance:            true,
		}
		prov := &multiPartialRefundProvider{
			responses: []*payment.RefundResponse{
				nil,
				{Status: payment.ProviderStatusSuccess, RefundID: "re_forced_20"},
			},
			errs: []error{
				errors.New("gw timeout"),
				nil,
			},
		}
		restore := replacePaymentProviderFactoryForTest(t, prov)
		defer restore()

		svc := &PaymentService{
			entClient:    client,
			userRepo:     userRepo,
			loadBalancer: &captureLoadBalancer{},
		}

		// Forced 20 deducts 10 -> gateway fails + rollback fails -> REFUND_FAILED with retained 10.
		p1, early, err := svc.PrepareRefund(ctx, order.ID, 20, "forced 20", true, true)
		require.NoError(t, err)
		require.Nil(t, early)
		_, err = svc.ExecuteRefund(ctx, p1)
		require.Error(t, err)

		// Retry with deduct=false MUST be rejected while retained 10 is still held.
		_, _, err = svc.PrepareRefund(ctx, order.ID, 20, "forced 20 no deduct", true, false)
		require.Error(t, err)
		require.Equal(t, "REFUND_RETRY_DEDUCTION_REQUIRED", infraerrors.Reason(err))

		// Retry with a different amount (15) MUST still be rejected.
		_, _, err = svc.PrepareRefund(ctx, order.ID, 15, "forced 15 diff", true, true)
		require.Error(t, err)
		require.Equal(t, "REFUND_RETRY_AMOUNT_MISMATCH", infraerrors.Reason(err))

		// Exact forced retry (20, deduct=true) MUST succeed, reuse retained 10, and report 10 deducted.
		userRepo.failUpdateBalance = false
		pRetry, early, err := svc.PrepareRefund(ctx, order.ID, 20, "forced 20 retry", true, true)
		require.NoError(t, err)
		require.Nil(t, early)
		res, err := svc.ExecuteRefund(ctx, pRetry)
		require.NoError(t, err)
		require.True(t, res.Success)
		require.InDelta(t, 10.0, res.BalanceDeducted, 1e-9)
	})

	t.Run("unresolved gateway timeout blocks different-amount refund before calling provider", func(t *testing.T) {
		u, err := CreateUserSQL(ctx, client, &User{Email: "unresolved-attempt@example.com", PasswordHash: "hash", Username: "unresolved-attempt", Balance: 100})
		require.NoError(t, err)
		order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:             u.ID,
			UserEmail:          u.Email,
			UserName:           u.Username,
			Amount:             100,
			PayAmount:          100,
			FeeRate:            0,
			RechargeCode:       "UNRES-ATTEMPT-1",
			OutTradeNo:         "sub2_unres_attempt_1",
			PaymentType:        payment.TypeStripe,
			PaymentTradeNo:     "pi_unres_attempt_1",
			OrderType:          payment.OrderTypeBalance,
			Status:             OrderStatusCompleted,
			ExpiresAt:          time.Now().Add(time.Hour),
			PaidAt:             testPtr(time.Now()),
			ClientIP:           "127.0.0.1",
			SrcHost:            "api.example.com",
			ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
		})
		require.NoError(t, err)

		prov := &multiPartialRefundProvider{
			responses: []*payment.RefundResponse{
				nil,
				{Status: payment.ProviderStatusSuccess, RefundID: "re_unres_40"},
			},
			errs: []error{
				errors.New("network timeout after send"),
				nil,
			},
		}
		restore := replacePaymentProviderFactoryForTest(t, prov)
		defer restore()

		svc := &PaymentService{
			entClient:    client,
			userRepo:     &transactionalBalanceUserRepo{client: client},
			loadBalancer: &captureLoadBalancer{},
		}

		// 1. 40 times out and rolls back locally -> attempt remains unresolved.
		p40, _, err := svc.PrepareRefund(ctx, order.ID, 40, "part 40", false, true)
		require.NoError(t, err)
		resFail, err := svc.ExecuteRefund(ctx, p40)
		require.NoError(t, err)
		require.False(t, resFail.Success)
		require.Len(t, prov.requests, 1)

		// 2. Different amount (30) MUST be rejected before touching gateway or user balance.
		p30, _, err := svc.PrepareRefund(ctx, order.ID, 30, "part 30 diff", false, true)
		require.NoError(t, err)
		_, err = svc.ExecuteRefund(ctx, p30)
		require.Error(t, err)
		require.Equal(t, "REFUND_UNRESOLVED_ATTEMPT_MISMATCH", infraerrors.Reason(err))
		require.Len(t, prov.requests, 1, "must not call provider with a fresh key while prior attempt is unresolved")
		uStill100, err := GetUserByIDSQL(ctx, client, u.ID)
		require.NoError(t, err)
		require.InDelta(t, 100.0, uStill100.Balance, 1e-9)

		// 3. Replaying the original 40 reuses the exact same installment key and succeeds.
		p40Retry, _, err := svc.PrepareRefund(ctx, order.ID, 40, "part 40 retry", false, true)
		require.NoError(t, err)
		resOK, err := svc.ExecuteRefund(ctx, p40Retry)
		require.NoError(t, err)
		require.True(t, resOK.Success)
		require.Len(t, prov.requests, 2)
		require.Equal(t, prov.requests[0].IdempotencyKey, prov.requests[1].IdempotencyKey)
	})

	t.Run("pending-refund finalization rejects stale claim after installment replacement", func(t *testing.T) {
		u, err := CreateUserSQL(ctx, client, &User{Email: "stale-pending-claim@example.com", PasswordHash: "hash", Username: "stale-pending-claim", Balance: 100})
		require.NoError(t, err)
		order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:             u.ID,
			UserEmail:          u.Email,
			UserName:           u.Username,
			Amount:             100,
			PayAmount:          100,
			FeeRate:            0,
			RechargeCode:       "STALE-PEND-CLAIM",
			OutTradeNo:         "sub2_stale_pend_claim",
			PaymentType:        payment.TypeStripe,
			PaymentTradeNo:     "pi_stale_pend_claim",
			OrderType:          payment.OrderTypeBalance,
			Status:             OrderStatusCompleted,
			ExpiresAt:          time.Now().Add(time.Hour),
			PaidAt:             testPtr(time.Now()),
			ClientIP:           "127.0.0.1",
			SrcHost:            "api.example.com",
			ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
		})
		require.NoError(t, err)

		svc := &PaymentService{
			entClient:    client,
			userRepo:     &transactionalBalanceUserRepo{client: client},
			loadBalancer: &captureLoadBalancer{},
		}
		// Create pending installment A (30).
		_, err = svc.markRefundPending(ctx, &RefundPlan{
			OrderID:         order.ID,
			Order:           order,
			RefundAmount:    30,
			InstallmentID:   "inst-A",
			Reason:          "pending A",
			DeductionType:   payment.DeductionTypeBalance,
			BalanceToDeduct: 0,
		}, &payment.RefundResponse{Status: payment.ProviderStatusPending, RefundID: "re_A"})
		require.NoError(t, err)

		// Capture installment A's pending detail and order snapshot, then replace it with pending installment B (also 30!).
		orderA, err := GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)
		detailA, err := svc.latestRefundPendingDetail(ctx, order.ID)
		require.NoError(t, err)
		require.Positive(t, detailA.AuditID)

		_, err = svc.markRefundPending(ctx, &RefundPlan{
			OrderID:             order.ID,
			Order:               orderA,
			RefundAmount:        30,
			PriorRefundedAmount: 30,
			InstallmentID:       "inst-B",
			Reason:              "pending B",
			DeductionType:       payment.DeductionTypeBalance,
			BalanceToDeduct:     0,
		}, &payment.RefundResponse{Status: payment.ProviderStatusPending, RefundID: "re_B"})
		require.NoError(t, err)

		// Stale success finalizer for A MUST fail with CONFLICT even though B has the same amount and status!
		planA := svc.refundFinalizePlan(orderA)
		planA.PendingAuditID = detailA.AuditID
		planA.RequirePendingAuditMatch = true
		planA.InstallmentID = detailA.AttemptID
		_, err = svc.finalizePendingRefundSuccessWithDeduction(ctx, planA, false)
		require.Error(t, err)
		require.Equal(t, "CONFLICT", infraerrors.Reason(err))

		// Stale failure finalizer for A MUST ALSO fail with CONFLICT and leave B pending!
		_, err = svc.finalizeRefundFailed(ctx, orderA, detailA, errors.New("stale A failed"))
		require.Error(t, err)
		require.Equal(t, "CONFLICT", infraerrors.Reason(err))

		stillB, err := GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusRefundPending, stillB.Status)
	})
}

type queryCallDetectorProvider struct {
	refundProviderTestDouble
	onQuery func()
}

func (p *queryCallDetectorProvider) QueryRefund(context.Context, payment.RefundQueryRequest) (*payment.RefundResponse, error) {
	if p.onQuery != nil {
		p.onQuery()
	}
	return &payment.RefundResponse{Status: payment.ProviderStatusSuccess}, nil
}

func TestPaymentRefund_SubsiteRequestApproveAndRejectPartialLifecycle(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := client.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action)")
	require.NoError(t, err)

	user, err := CreateUserSQL(ctx, client, &User{Email: "req-reject-lifecycle@example.com", PasswordHash: "hash", Username: "req-reject-lifecycle", SubsiteID: UserPtr[int64](7), Balance: 100})
	require.NoError(t, err)

	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeStripe,
		Name:           "stripe-req-reject",
		Config:         "{}",
		SupportedTypes: "stripe",
		Enabled:        true,
		RefundEnabled:  true,
	})
	require.NoError(t, err)

	prov := &multiPartialRefundProvider{
		responses: []*payment.RefundResponse{
			{Status: payment.ProviderStatusSuccess, RefundID: "re_req_1"},
			{Status: payment.ProviderStatusSuccess, RefundID: "re_req_2"},
		},
	}
	restore := replacePaymentProviderFactoryForTest(t, prov)
	defer restore()

	svc := &PaymentService{
		entClient:    client,
		userRepo:     &transactionalBalanceUserRepo{client: client},
		loadBalancer: &captureLoadBalancer{},
	}

	t.Run("RejectRefundRequest validation and COMPLETED restoration", func(t *testing.T) {
		order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:             user.ID,
			UserEmail:          user.Email,
			UserName:           user.Username,
			SubsiteID:          testPtr(int64(7)),
			Amount:             100,
			PayAmount:          100,
			FeeRate:            0,
			RechargeCode:       "REQ-REJ-1",
			OutTradeNo:         "sub2_req_rej_1",
			PaymentType:        payment.TypeStripe,
			PaymentTradeNo:     "pi_req_rej_1",
			OrderType:          payment.OrderTypeBalance,
			Status:             OrderStatusCompleted,
			ExpiresAt:          time.Now().Add(time.Hour),
			PaidAt:             testPtr(time.Now()),
			ClientIP:           "127.0.0.1",
			SrcHost:            "sub7.example.com",
			ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
		})
		require.NoError(t, err)

		// Non-REFUND_REQUESTED cannot be rejected.
		_, err = svc.RejectRefundRequest(ctx, order.ID, "nope", 1)
		require.Error(t, err)
		require.Equal(t, "CONFLICT", infraerrors.Reason(err))

		// Submit request for 30.
		out, err := svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 30, "first request", "key-c-1")
		require.NoError(t, err)
		require.False(t, out.IdempotentReplay)
		require.Equal(t, OrderStatusRefundRequested, out.Order.Status)
		require.InDelta(t, 30.0, out.Order.RefundAmount, 1e-9)

		// Blank reason fails 400.
		_, err = svc.RejectRefundRequest(ctx, order.ID, "   \x00  ", 1)
		require.Error(t, err)
		require.Equal(t, "INVALID_REQUEST", infraerrors.Reason(err))

		// Reject restores COMPLETED + 0 refund_amount.
		rejRes, err := svc.RejectRefundRequest(ctx, order.ID, "insufficient evidence", 1)
		require.NoError(t, err)
		require.Equal(t, OrderStatusCompleted, rejRes.RestoredStatus)
		require.InDelta(t, 0.0, rejRes.RestoredRefundAmount, 1e-9)

		reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusCompleted, reloaded.Status)
		require.InDelta(t, 0.0, reloaded.RefundAmount, 1e-9)
	})

	t.Run("PARTIALLY_REFUNDED -> REFUND_REQUESTED -> Reject & Approve accumulate settled correctly", func(t *testing.T) {
		order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:             user.ID,
			UserEmail:          user.Email,
			UserName:           user.Username,
			SubsiteID:          testPtr(int64(7)),
			Amount:             100,
			PayAmount:          100,
			FeeRate:            0,
			RechargeCode:       "REQ-PART-1",
			OutTradeNo:         "sub2_req_part_1",
			PaymentType:        payment.TypeStripe,
			PaymentTradeNo:     "pi_req_part_1",
			OrderType:          payment.OrderTypeBalance,
			Status:             OrderStatusCompleted,
			ExpiresAt:          time.Now().Add(time.Hour),
			PaidAt:             testPtr(time.Now()),
			ClientIP:           "127.0.0.1",
			SrcHost:            "sub7.example.com",
			ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
		})
		require.NoError(t, err)

		// 1. Subsite requests 40 -> Admin approves 40 -> PARTIALLY_REFUNDED(40).
		_, err = svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 40, "part 40", "key-part-1")
		require.NoError(t, err)
		p1, early, err := svc.PrepareRefund(ctx, order.ID, 40, "approve 40", false, true)
		require.NoError(t, err)
		require.Nil(t, early)
		require.InDelta(t, 0.0, p1.PriorRefundedAmount, 1e-9)
		res1, err := svc.ExecuteRefund(ctx, p1)
		require.NoError(t, err)
		require.True(t, res1.Success)

		mid, err := GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusPartiallyRefunded, mid.Status)
		require.InDelta(t, 40.0, mid.RefundAmount, 1e-9)

		// 2. Subsite requests 70 (exceeds remaining 60) -> 400 REFUND_AMOUNT_EXCEEDS_REMAINING.
		_, err = svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 70, "too much", "key-part-bad")
		require.Error(t, err)
		require.Equal(t, "REFUND_AMOUNT_EXCEEDS_REMAINING", infraerrors.Reason(err))

		// 3. Subsite requests 30 -> Admin rejects -> restores PARTIALLY_REFUNDED(40).
		_, err = svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 30, "part 30", "key-part-2")
		require.NoError(t, err)
		rej2, err := svc.RejectRefundRequest(ctx, order.ID, "rejected second", 99)
		require.NoError(t, err)
		require.Equal(t, OrderStatusPartiallyRefunded, rej2.RestoredStatus)
		require.InDelta(t, 40.0, rej2.RestoredRefundAmount, 1e-9)

		afterRej2, err := GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusPartiallyRefunded, afterRej2.Status)
		require.InDelta(t, 40.0, afterRej2.RefundAmount, 1e-9)

		// 4. Subsite requests remaining 60 -> Admin approves 60 -> PrepareRefund reads prior=40 -> REFUNDED(100)!
		_, err = svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 60, "final 60", "key-part-3")
		require.NoError(t, err)
		p2, early, err := svc.PrepareRefund(ctx, order.ID, 60, "approve final 60", false, true)
		require.NoError(t, err)
		require.Nil(t, early)
		require.InDelta(t, 40.0, p2.PriorRefundedAmount, 1e-9)
		res2, err := svc.ExecuteRefund(ctx, p2)
		require.NoError(t, err)
		require.True(t, res2.Success)

		done, err := GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusRefunded, done.Status)
		require.InDelta(t, 100.0, done.RefundAmount, 1e-9)

		// Repeatable REFUND_REJECTED* entries recorded without unique index collision.
		rejCount, err := paymentQueryCount(
			ctx, client,
			`SELECT COUNT(*) FROM payment_audit_logs WHERE order_id = $1 AND action LIKE $2 ESCAPE '\'`,
			strconv.FormatInt(order.ID, 10), escapePaymentLikePattern("REFUND_REJECTED")+"%",
		)
		require.NoError(t, err)
		require.Equal(t, 1, rejCount)
	})

	t.Run("Finding 1: stale rejected key A cannot replay active request B", func(t *testing.T) {
		_, err = client.ExecContext(ctx, `UPDATE users SET balance = $1, frozen_balance = 0, updated_at = $2 WHERE id = $3`, 100, time.Now().UTC(), user.ID)
		require.NoError(t, err)
		order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:             user.ID,
			UserEmail:          user.Email,
			UserName:           user.Username,
			SubsiteID:          testPtr(int64(7)),
			Amount:             100,
			PayAmount:          100,
			FeeRate:            0,
			RechargeCode:       "REQ-STALE-KEY-1",
			OutTradeNo:         "sub2_req_stale_key_1",
			PaymentType:        payment.TypeStripe,
			PaymentTradeNo:     "pi_req_stale_key_1",
			OrderType:          payment.OrderTypeBalance,
			Status:             OrderStatusCompleted,
			ExpiresAt:          time.Now().Add(time.Hour),
			PaidAt:             testPtr(time.Now()),
			ClientIP:           "127.0.0.1",
			SrcHost:            "sub7.example.com",
			ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
		})
		require.NoError(t, err)

		// Submit A -> Reject A -> Submit B
		outA, err := svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 30, "req A", "key-A")
		require.NoError(t, err)
		require.False(t, outA.IdempotentReplay)

		_, err = svc.RejectRefundRequest(ctx, order.ID, "reject A", 1)
		require.NoError(t, err)

		outB, err := svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 40, "req B", "key-B")
		require.NoError(t, err)
		require.False(t, outB.IdempotentReplay)
		require.InDelta(t, 40.0, outB.Order.RefundAmount, 1e-9)

		// Retrying A while B owns REFUND_REQUESTED MUST return conflict (NOT replay B!).
		_, err = svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 30, "req A", "key-A")
		require.Error(t, err)
		require.Equal(t, "REFUND_REQUEST_IDEMPOTENCY_CONFLICT", infraerrors.Reason(err))

		// Retrying active key B still succeeds as idempotent replay.
		replayB, err := svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 40, "req B", "key-B")
		require.NoError(t, err)
		require.True(t, replayB.IdempotentReplay)
		require.InDelta(t, 40.0, replayB.Order.RefundAmount, 1e-9)
	})

	t.Run("Finding 2: preserve legacy PARTIALLY_REFUNDED baseline across reject and approve without REFUND_SUCCESS audit", func(t *testing.T) {
		_, err = client.ExecContext(ctx, `UPDATE users SET balance = $1, frozen_balance = 0, updated_at = $2 WHERE id = $3`, 100, time.Now().UTC(), user.ID)
		require.NoError(t, err)
		order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:             user.ID,
			UserEmail:          user.Email,
			UserName:           user.Username,
			SubsiteID:          testPtr(int64(7)),
			Amount:             100,
			PayAmount:          100,
			FeeRate:            0,
			RechargeCode:       "REQ-LEGACY-PART-1",
			OutTradeNo:         "sub2_req_legacy_part_1",
			PaymentType:        payment.TypeStripe,
			PaymentTradeNo:     "pi_req_legacy_part_1",
			OrderType:          payment.OrderTypeBalance,
			Status:             OrderStatusPartiallyRefunded,
			RefundAmount:       40,
			ExpiresAt:          time.Now().Add(time.Hour),
			PaidAt:             testPtr(time.Now()),
			ClientIP:           "127.0.0.1",
			SrcHost:            "sub7.example.com",
			ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
		})
		require.NoError(t, err)

		// Submit request for $30 (order row refund_amount becomes 30, audit records priorRefundedAmount=40).
		req1, err := svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 30, "need 30 more", "key-legacy-1")
		require.NoError(t, err)
		require.Equal(t, OrderStatusRefundRequested, req1.Order.Status)
		require.InDelta(t, 30.0, req1.Order.RefundAmount, 1e-9)

		// BuildOrderRefundMetaFromAuditLogs reflects baseline 40 while pending.
		metaMap, err := svc.GetOrdersRefundMeta(ctx, []*PaymentOrder{req1.Order})
		require.NoError(t, err)
		require.InDelta(t, 40.0, metaMap[order.ID].SettledRefundAmount, 1e-9)

		// Reject restores PARTIALLY_REFUNDED with $40 (NOT COMPLETED with $0).
		rej, err := svc.RejectRefundRequest(ctx, order.ID, "reject first", 1)
		require.NoError(t, err)
		require.Equal(t, OrderStatusPartiallyRefunded, rej.RestoredStatus)
		require.InDelta(t, 40.0, rej.RestoredRefundAmount, 1e-9)

		reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusPartiallyRefunded, reloaded.Status)
		require.InDelta(t, 40.0, reloaded.RefundAmount, 1e-9)

		// Resubmit $30 and approve -> cumulative refunded MUST be $70 ($40 + $30), NOT $30.
		_, err = svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 30, "retry 30 more", "key-legacy-2")
		require.NoError(t, err)
		prov.responses = append(prov.responses, &payment.RefundResponse{Status: payment.ProviderStatusSuccess, RefundID: "re_legacy_70"})
		plan, early, err := svc.PrepareRefund(ctx, order.ID, 30, "approve 30", false, false)
		require.NoError(t, err)
		require.Nil(t, early)
		require.InDelta(t, 40.0, plan.PriorRefundedAmount, 1e-9)

		execRes, err := svc.ExecuteRefund(ctx, plan)
		require.NoError(t, err)
		require.True(t, execRes.Success)

		afterApprove, err := GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusPartiallyRefunded, afterApprove.Status)
		require.InDelta(t, 70.0, afterApprove.RefundAmount, 1e-9)
	})

	t.Run("Finding 3: stale RefundPlan for rejected request A cannot claim replacement request B of same amount", func(t *testing.T) {
		_, err = client.ExecContext(ctx, `UPDATE users SET balance = $1, updated_at = $2 WHERE id = $3`, 100, time.Now().UTC(), user.ID)
		require.NoError(t, err)
		order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:             user.ID,
			UserEmail:          user.Email,
			UserName:           user.Username,
			SubsiteID:          testPtr(int64(7)),
			Amount:             100,
			PayAmount:          100,
			FeeRate:            0,
			RechargeCode:       "REQ-STALE-PLAN-1",
			OutTradeNo:         "sub2_req_stale_plan_1",
			PaymentType:        payment.TypeStripe,
			PaymentTradeNo:     "pi_req_stale_plan_1",
			OrderType:          payment.OrderTypeBalance,
			Status:             OrderStatusCompleted,
			ExpiresAt:          time.Now().Add(time.Hour),
			PaidAt:             testPtr(time.Now()),
			ClientIP:           "127.0.0.1",
			SrcHost:            "sub7.example.com",
			ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
		})
		require.NoError(t, err)

		// Submit A ($30) and prepare plan A.
		_, err = svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 30, "same reason", "key-plan-A")
		require.NoError(t, err)
		planA, early, err := svc.PrepareRefund(ctx, order.ID, 30, "approve A", false, true)
		require.NoError(t, err)
		require.Nil(t, early)
		require.True(t, planA.RequireRequestAuditMatch)
		require.Greater(t, planA.ActiveRequestAuditID, int64(0))

		// While plan A waits: reject A and submit B with the SAME amount ($30) and reason!
		_, err = svc.RejectRefundRequest(ctx, order.ID, "reject A before exec", 1)
		require.NoError(t, err)
		_, err = svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 30, "same reason", "key-plan-B")
		require.NoError(t, err)

		balBefore, err := GetUserByIDSQL(ctx, client, user.ID)
		require.NoError(t, err)
		callsBefore := len(prov.requests)

		// Executing stale plan A MUST fail with CONFLICT and cause ZERO side effects!
		_, err = svc.ExecuteRefund(ctx, planA)
		require.Error(t, err)
		require.Equal(t, "CONFLICT", infraerrors.Reason(err))
		require.Equal(t, callsBefore, len(prov.requests), "stale plan must not call payment gateway")

		balAfterStale, err := GetUserByIDSQL(ctx, client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, balBefore.Balance, balAfterStale.Balance, 1e-9, "stale plan must not deduct balance")

		stillB, err := GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusRefundRequested, stillB.Status)

		// Fresh plan for B succeeds cleanly.
		prov.responses = append(prov.responses, &payment.RefundResponse{Status: payment.ProviderStatusSuccess, RefundID: "re_plan_B"})
		planB, early, err := svc.PrepareRefund(ctx, order.ID, 30, "approve B", false, false)
		require.NoError(t, err)
		require.Nil(t, early)
		require.Greater(t, planB.ActiveRequestAuditID, planA.ActiveRequestAuditID)

		resB, err := svc.ExecuteRefund(ctx, planB)
		require.NoError(t, err)
		require.True(t, resB.Success)
	})
}

func TestPaymentRefund_RequestRefundAtomicWithAudit(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := client.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action)")
	require.NoError(t, err)

	user, err := CreateUserSQL(ctx, client, &User{Email: "cust-req-atomic@example.com", PasswordHash: "hash", Username: "cust-req-atomic", Balance: 100})
	require.NoError(t, err)

	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:     payment.TypeStripe,
		Name:            "stripe-cust-req",
		Config:          "{}",
		SupportedTypes:  "stripe",
		Enabled:         true,
		AllowUserRefund: true,
		RefundEnabled:   true,
	})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:             user.ID,
		UserEmail:          user.Email,
		UserName:           user.Username,
		Amount:             50,
		PayAmount:          50,
		FeeRate:            0,
		RechargeCode:       "CUST-ATOMIC-1",
		OutTradeNo:         "sub2_cust_atomic_1",
		PaymentType:        payment.TypeStripe,
		PaymentTradeNo:     "pi_cust_atomic_1",
		OrderType:          payment.OrderTypeBalance,
		Status:             OrderStatusCompleted,
		ExpiresAt:          time.Now().Add(time.Hour),
		PaidAt:             testPtr(time.Now()),
		ClientIP:           "127.0.0.1",
		SrcHost:            "api.example.com",
		ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
	})
	require.NoError(t, err)

	svc := &PaymentService{
		entClient:    client,
		userRepo:     &m3AvailableBalanceUserRepo{transactionalBalanceUserRepo: &transactionalBalanceUserRepo{client: client}},
		loadBalancer: &captureLoadBalancer{},
	}

	// 1. If audit insert fails, the PaymentOrder transition MUST roll back cleanly.
	_, err = client.ExecContext(ctx, `
		CREATE TRIGGER trg_fail_refund_request_audit
		BEFORE INSERT ON payment_audit_logs
		WHEN NEW.action LIKE 'REFUND_REQUESTED%'
		BEGIN
			SELECT RAISE(ABORT, 'simulated audit insert failure');
		END;
	`)
	require.NoError(t, err)

	err = svc.RequestRefund(ctx, order.ID, user.ID, "please refund")
	require.Error(t, err)
	require.Contains(t, err.Error(), "simulated audit insert failure")

	reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, reloaded.Status, "order status must roll back when audit insert fails")
	require.InDelta(t, 0.0, reloaded.RefundAmount, 1e-9)

	_, err = client.ExecContext(ctx, `DROP TRIGGER trg_fail_refund_request_audit;`)
	require.NoError(t, err)

	// 2. When commit succeeds, order and REFUND_REQUESTED audit commit together with monotonic audit ordering.
	require.NoError(t, svc.RequestRefund(ctx, order.ID, user.ID, "first customer request"))
	req1, err := latestActiveRefundRequestAuditWithClient(ctx, client, order.ID)
	require.NoError(t, err)
	require.NotNil(t, req1)
	require.InDelta(t, 50.0, req1.RequestedAmount, 1e-9)

	_, err = svc.RejectRefundRequest(ctx, order.ID, "reject customer request", 1)
	require.NoError(t, err)

	require.NoError(t, svc.RequestRefund(ctx, order.ID, user.ID, "second customer request"))
	req2, err := latestActiveRefundRequestAuditWithClient(ctx, client, order.ID)
	require.NoError(t, err)
	require.NotNil(t, req2)
	require.Greater(t, req2.AuditID, req1.AuditID)
}

type recordedBeginTx struct {
	opts    *stdsql.TxOptions
	queries []string
}

type txAuditSpyDriver struct {
	dbent.SQLDriver
	mu  sync.Mutex
	txs []*recordedBeginTx
}

func (d *txAuditSpyDriver) BeginTx(ctx context.Context, opts *stdsql.TxOptions) (dbent.SQLTx, error) {
	tx, err := d.SQLDriver.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	rec := &recordedBeginTx{}
	if opts != nil {
		cp := *opts
		rec.opts = &cp
	}
	d.mu.Lock()
	d.txs = append(d.txs, rec)
	d.mu.Unlock()
	return &txAuditSpyTx{SQLTx: tx, mu: &d.mu, rec: rec}, nil
}

type txAuditSpyTx struct {
	dbent.SQLTx
	mu  *sync.Mutex
	rec *recordedBeginTx
}

func (t *txAuditSpyTx) QueryContext(ctx context.Context, query string, args ...any) (*stdsql.Rows, error) {
	t.mu.Lock()
	t.rec.queries = append(t.rec.queries, query)
	t.mu.Unlock()
	return t.SQLTx.QueryContext(ctx, query, args...)
}

func TestPaymentRefund_PrepareRefundUsesSingleRepeatableReadSnapshot(t *testing.T) {
	ctx := context.Background()
	dbName := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()))
	sqlDB, err := stdsql.Open("sqlite", dbName)
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	_, err = sqlDB.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	spyDrv := &txAuditSpyDriver{SQLDriver: dbent.OpenDB(dbent.DialectSQLite, sqlDB)}
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(spyDrv)))
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, EnsurePaymentSQLiteTables(ctx, sqlDB))
	_, err = sqlDB.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action)")
	require.NoError(t, err)

	user, err := CreateUserSQL(ctx, client, &User{Email: "snap-prep@example.com", PasswordHash: "hash", Username: "snap-prep", SubsiteID: UserPtr[int64](7), Balance: 100})
	require.NoError(t, err)

	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeStripe,
		Name:           "stripe-snap-prep",
		Config:         "{}",
		SupportedTypes: "stripe",
		Enabled:        true,
		RefundEnabled:  true,
	})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:             user.ID,
		UserEmail:          user.Email,
		UserName:           user.Username,
		SubsiteID:          testPtr(int64(7)),
		Amount:             100,
		PayAmount:          100,
		FeeRate:            0,
		RechargeCode:       "SNAP-PREP-1",
		OutTradeNo:         "sub2_snap_prep_1",
		PaymentType:        payment.TypeStripe,
		PaymentTradeNo:     "pi_snap_prep_1",
		OrderType:          payment.OrderTypeBalance,
		Status:             OrderStatusCompleted,
		ExpiresAt:          time.Now().Add(time.Hour),
		PaidAt:             testPtr(time.Now()),
		ClientIP:           "127.0.0.1",
		SrcHost:            "sub7.example.com",
		ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
	})
	require.NoError(t, err)

	svc := &PaymentService{
		entClient:    client,
		userRepo:     &m3AvailableBalanceUserRepo{transactionalBalanceUserRepo: &transactionalBalanceUserRepo{client: client}},
		loadBalancer: &captureLoadBalancer{},
	}

	_, err = svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 40, "need 40", "snap-key-1")
	require.NoError(t, err)

	spyDrv.mu.Lock()
	spyDrv.txs = nil
	spyDrv.mu.Unlock()

	plan, early, err := svc.PrepareRefund(ctx, order.ID, 40, "approve 40", false, true)
	require.NoError(t, err)
	require.Nil(t, early)
	require.True(t, plan.RequireRequestAuditMatch)
	require.Greater(t, plan.ActiveRequestAuditID, int64(0))

	spyDrv.mu.Lock()
	defer spyDrv.mu.Unlock()
	require.Len(t, spyDrv.txs, 1, "PrepareRefund must read order + audits in a single snapshot transaction")
	require.NotNil(t, spyDrv.txs[0].opts)
	require.Equal(t, stdsql.LevelRepeatableRead, spyDrv.txs[0].opts.Isolation)
	require.True(t, spyDrv.txs[0].opts.ReadOnly)

	var sawOrderQuery int
	var sawAuditQueries int
	for _, q := range spyDrv.txs[0].queries {
		if strings.Contains(q, "payment_orders") {
			sawOrderQuery++
		}
		if strings.Contains(q, "payment_audit_logs") {
			sawAuditQueries++
		}
	}
	require.Equal(t, 1, sawOrderQuery)
	require.GreaterOrEqual(t, sawAuditQueries, 2, "settled history and active request audit must both run inside the same REPEATABLE READ snapshot")
}

var errStopAfterLockProbe = errors.New("stop after capturing lock query")

type postgresLockSpyDriver struct {
	mu      sync.Mutex
	queries []string
}

func (d *postgresLockSpyDriver) ExecContext(context.Context, string, ...any) (stdsql.Result, error) {
	return nil, errStopAfterLockProbe
}

func (d *postgresLockSpyDriver) QueryContext(_ context.Context, query string, _ ...any) (*stdsql.Rows, error) {
	d.mu.Lock()
	d.queries = append(d.queries, query)
	d.mu.Unlock()
	return nil, errStopAfterLockProbe
}

func (d *postgresLockSpyDriver) Tx(context.Context) (dbent.SQLTx, error) {
	return &postgresLockSpyTx{drv: d}, nil
}

func (d *postgresLockSpyDriver) BeginTx(context.Context, *stdsql.TxOptions) (dbent.SQLTx, error) {
	return &postgresLockSpyTx{drv: d}, nil
}

func (d *postgresLockSpyDriver) Close() error { return nil }

func (d *postgresLockSpyDriver) Dialect() string { return dbent.DialectPostgres }

type postgresLockSpyTx struct {
	drv *postgresLockSpyDriver
}

func (t *postgresLockSpyTx) ExecContext(context.Context, string, ...any) (stdsql.Result, error) {
	return nil, errStopAfterLockProbe
}

func (t *postgresLockSpyTx) QueryContext(_ context.Context, query string, _ ...any) (*stdsql.Rows, error) {
	t.drv.mu.Lock()
	t.drv.queries = append(t.drv.queries, query)
	t.drv.mu.Unlock()
	return nil, errStopAfterLockProbe
}

func (t *postgresLockSpyTx) Commit() error   { return nil }
func (t *postgresLockSpyTx) Rollback() error { return nil }

func TestPaymentRefund_RejectAndSubsiteRequestLockOrderForUpdateOnPostgres(t *testing.T) {
	ctx := context.Background()

	newPostgresLockOrderClient := func(t *testing.T, orderID, userID, subsiteID int64, status string) (*dbent.Client, *[]string) {
		t.Helper()
		var (
			mu        sync.Mutex
			txQueries []string
		)
		// Use a real in-memory SQLite DB to answer the pre-transaction read-only
		// order lookup while presenting a PostgreSQL dialect and intercepting
		// transaction-scoped queries to verify exact users -> payment_orders lock order.
		dbName := fmt.Sprintf("file:%s_%d?mode=memory&cache=shared", strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()), time.Now().UnixNano())
		sqlDB, err := stdsql.Open("sqlite", dbName)
		require.NoError(t, err)
		sqlDB.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = sqlDB.Close() })
		sqliteClient := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(dbent.OpenDB(dbent.DialectSQLite, sqlDB))))
		t.Cleanup(func() { _ = sqliteClient.Close() })
		require.NoError(t, EnsurePaymentSQLiteTables(ctx, sqlDB))

		_, err = CreateUserSQL(ctx, sqliteClient, &User{
			Email:        fmt.Sprintf("pg-lock-%d@example.com", orderID),
			PasswordHash: "hash",
			Username:     "pg-lock",
			SubsiteID:    UserPtr[int64](subsiteID),
			Balance:      100,
		})
		require.NoError(t, err)
		var actualUID int64
		rows, err := sqlDB.QueryContext(ctx, `SELECT id FROM users ORDER BY id DESC LIMIT 1`)
		require.NoError(t, err)
		require.True(t, rows.Next())
		require.NoError(t, rows.Scan(&actualUID))
		require.NoError(t, rows.Close())
		_ = userID

		inst, err := CreatePaymentProviderInstance(ctx, sqliteClient, &PaymentProviderInstance{
			ProviderKey:     payment.TypeStripe,
			Name:            "stripe-pg-lock",
			Config:          "{}",
			SupportedTypes:  "stripe",
			Enabled:         true,
			AllowUserRefund: true,
			RefundEnabled:   true,
		})
		require.NoError(t, err)
		now := time.Now().UTC()
		createdOrder, err := CreatePaymentOrder(ctx, sqliteClient, &PaymentOrder{
			UserID:             actualUID,
			UserEmail:          fmt.Sprintf("pg-lock-%d@example.com", orderID),
			UserName:           "pg-lock",
			SubsiteID:          testPtr(subsiteID),
			Amount:             50,
			PayAmount:          50,
			FeeRate:            0,
			RechargeCode:       fmt.Sprintf("PG-LOCK-%d", orderID),
			OutTradeNo:         fmt.Sprintf("sub2_pg_lock_%d", orderID),
			PaymentType:        payment.TypeStripe,
			PaymentTradeNo:     fmt.Sprintf("pi_pg_lock_%d", orderID),
			OrderType:          payment.OrderTypeBalance,
			Status:             status,
			RefundAmount:       0,
			ExpiresAt:          now.Add(time.Hour),
			PaidAt:             &now,
			ClientIP:           "127.0.0.1",
			SrcHost:            "sub7.example.com",
			ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
		})
		require.NoError(t, err)
		require.Equal(t, orderID, createdOrder.ID)

		drv := &postgresTxOrderSpyDriver{
			readDriver: dbent.OpenDB(dbent.DialectSQLite, sqlDB),
			onTxQuery: func(q string) error {
				mu.Lock()
				txQueries = append(txQueries, q)
				n := len(txQueries)
				mu.Unlock()
				// Allow Lock 1 (users FOR UPDATE) to return a synthetic row from SQLite
				// and stop right after capturing Lock 2 (payment_orders FOR UPDATE).
				if n >= 2 {
					return errStopAfterLockProbe
				}
				return nil
			},
		}
		return dbent.NewClient(dbent.Driver(drv)), &txQueries
	}

	t.Run("RequestRefund locks users FOR UPDATE then payment_orders FOR UPDATE", func(t *testing.T) {
		client, txQueries := newPostgresLockOrderClient(t, 1, 1, 7, OrderStatusCompleted)
		svc := &PaymentService{entClient: client}
		err := svc.RequestRefund(ctx, 1, 1, "reason")
		require.ErrorIs(t, err, errStopAfterLockProbe)
		require.Len(t, *txQueries, 2)
		require.Contains(t, (*txQueries)[0], "FROM users")
		require.Contains(t, strings.ToUpper((*txQueries)[0]), "FOR UPDATE")
		require.Contains(t, (*txQueries)[1], "payment_orders")
		require.Contains(t, strings.ToUpper((*txQueries)[1]), "FOR UPDATE")
	})

	t.Run("SubmitSubsiteRefundRequest locks users FOR UPDATE then payment_orders FOR UPDATE", func(t *testing.T) {
		client, txQueries := newPostgresLockOrderClient(t, 1, 1, 7, OrderStatusCompleted)
		svc := &PaymentService{entClient: client}
		_, err := svc.SubmitSubsiteRefundRequest(ctx, 7, 10, 1, 20, "reason", "key-lock-1")
		require.ErrorIs(t, err, errStopAfterLockProbe)
		require.Len(t, *txQueries, 2)
		require.Contains(t, (*txQueries)[0], "FROM users")
		require.Contains(t, strings.ToUpper((*txQueries)[0]), "FOR UPDATE")
		require.Contains(t, (*txQueries)[1], "payment_orders")
		require.Contains(t, strings.ToUpper((*txQueries)[1]), "FOR UPDATE")
	})

	t.Run("RejectRefundRequest locks users FOR UPDATE then payment_orders FOR UPDATE", func(t *testing.T) {
		client, txQueries := newPostgresLockOrderClient(t, 1, 1, 7, OrderStatusRefundRequested)
		svc := &PaymentService{entClient: client}
		_, err := svc.RejectRefundRequest(ctx, 1, "reject reason", 1)
		require.ErrorIs(t, err, errStopAfterLockProbe)
		require.Len(t, *txQueries, 2)
		require.Contains(t, (*txQueries)[0], "FROM users")
		require.Contains(t, strings.ToUpper((*txQueries)[0]), "FOR UPDATE")
		require.Contains(t, (*txQueries)[1], "payment_orders")
		require.Contains(t, strings.ToUpper((*txQueries)[1]), "FOR UPDATE")
	})
}

type postgresTxOrderSpyDriver struct {
	readDriver dbent.SQLDriver
	onTxQuery  func(query string) error
}

func (d *postgresTxOrderSpyDriver) ExecContext(ctx context.Context, query string, args ...any) (stdsql.Result, error) {
	return d.readDriver.ExecContext(ctx, query, args...)
}

func (d *postgresTxOrderSpyDriver) QueryContext(ctx context.Context, query string, args ...any) (*stdsql.Rows, error) {
	return d.readDriver.QueryContext(ctx, query, args...)
}

func (d *postgresTxOrderSpyDriver) Tx(ctx context.Context) (dbent.SQLTx, error) {
	return &postgresTxOrderSpyTx{drv: d}, nil
}

func (d *postgresTxOrderSpyDriver) BeginTx(ctx context.Context, opts *stdsql.TxOptions) (dbent.SQLTx, error) {
	return &postgresTxOrderSpyTx{drv: d}, nil
}

func (d *postgresTxOrderSpyDriver) Close() error    { return nil }
func (d *postgresTxOrderSpyDriver) Dialect() string { return dbent.DialectPostgres }

type postgresTxOrderSpyTx struct {
	drv *postgresTxOrderSpyDriver
}

func (t *postgresTxOrderSpyTx) ExecContext(context.Context, string, ...any) (stdsql.Result, error) {
	return nil, errStopAfterLockProbe
}

func (t *postgresTxOrderSpyTx) QueryContext(ctx context.Context, query string, args ...any) (*stdsql.Rows, error) {
	if err := t.drv.onTxQuery(query); err != nil {
		return nil, err
	}
	// Rewrite Postgres-specific cast/lock syntax on the intercepted Lock 1 query so
	// SQLite returns the real row and execution proceeds to Lock 2.
	sqliteQ := strings.ReplaceAll(query, "::text", "")
	sqliteQ = strings.ReplaceAll(sqliteQ, " FOR UPDATE", "")
	sqliteQ = strings.ReplaceAll(sqliteQ, " FOR NO KEY UPDATE", "")
	return t.drv.readDriver.QueryContext(ctx, sqliteQ, args...)
}

func (t *postgresTxOrderSpyTx) Commit() error   { return nil }
func (t *postgresTxOrderSpyTx) Rollback() error { return nil }

func TestPaymentRefund_RejectRefundRequestBindsToActiveRequestAudit(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := client.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action)")
	require.NoError(t, err)

	user, err := CreateUserSQL(ctx, client, &User{Email: "rej-bind@example.com", PasswordHash: "hash", Username: "rej-bind", SubsiteID: UserPtr[int64](7), Balance: 100})
	require.NoError(t, err)

	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeStripe,
		Name:           "stripe-rej-bind",
		Config:         "{}",
		SupportedTypes: "stripe",
		Enabled:        true,
		RefundEnabled:  true,
	})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:             user.ID,
		UserEmail:          user.Email,
		UserName:           user.Username,
		SubsiteID:          testPtr(int64(7)),
		Amount:             100,
		PayAmount:          100,
		FeeRate:            0,
		RechargeCode:       "REJ-BIND-1",
		OutTradeNo:         "sub2_rej_bind_1",
		PaymentType:        payment.TypeStripe,
		PaymentTradeNo:     "pi_rej_bind_1",
		OrderType:          payment.OrderTypeBalance,
		Status:             OrderStatusCompleted,
		ExpiresAt:          time.Now().Add(time.Hour),
		PaidAt:             testPtr(time.Now()),
		ClientIP:           "127.0.0.1",
		SrcHost:            "sub7.example.com",
		ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
	})
	require.NoError(t, err)

	svc := &PaymentService{
		entClient:    client,
		userRepo:     &transactionalBalanceUserRepo{client: client},
		loadBalancer: &captureLoadBalancer{},
	}

	_, err = svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 30, "req A", "key-bind-A")
	require.NoError(t, err)

	// Simulate a replacement request B arriving before RejectRefundRequest's update commits.
	_, err = client.ExecContext(ctx, fmt.Sprintf(`
		CREATE TRIGGER trg_inject_replacement_request_on_reject
		AFTER UPDATE ON payment_orders
		WHEN NEW.id = %d AND OLD.status = 'REFUND_REQUESTED' AND NEW.status = 'COMPLETED'
		BEGIN
			INSERT INTO payment_audit_logs (order_id, action, detail, operator, created_at)
			VALUES ('%d', 'REFUND_REQUESTED_raceB', '{"requestedAmount":30,"priorRefundedAmount":30,"reason":"req B","idempotencyKey":"key-bind-B","subsiteId":7}', 'subsite_owner:10', CURRENT_TIMESTAMP);
		END;
	`, order.ID, order.ID))
	require.NoError(t, err)

	_, err = svc.RejectRefundRequest(ctx, order.ID, "stale reject A", 1)
	require.Error(t, err)
	require.Equal(t, "CONFLICT", infraerrors.Reason(err))

	// Transaction must have rolled back completely: order stays REFUND_REQUESTED and no REFUND_REJECTED exists.
	reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusRefundRequested, reloaded.Status)
	require.InDelta(t, 30.0, reloaded.RefundAmount, 1e-9)

	rejCount, err := paymentQueryCount(
		ctx, client,
		`SELECT COUNT(*) FROM payment_audit_logs WHERE order_id = $1 AND action LIKE $2 ESCAPE '\'`,
		strconv.FormatInt(order.ID, 10), escapePaymentLikePattern("REFUND_REJECTED")+"%",
	)
	require.NoError(t, err)
	require.Zero(t, rejCount)
}

func TestPaymentRefund_RejectBlockedByUnresolvedAmbiguousGatewayAttempt(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := client.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action)")
	require.NoError(t, err)

	user, err := CreateUserSQL(ctx, client, &User{Email: "rej-ambig@example.com", PasswordHash: "hash", Username: "rej-ambig", SubsiteID: UserPtr[int64](7), Balance: 100})
	require.NoError(t, err)

	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeStripe,
		Name:           "stripe-rej-ambig",
		Config:         "{}",
		SupportedTypes: "stripe",
		Enabled:        true,
		RefundEnabled:  true,
	})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:             user.ID,
		UserEmail:          user.Email,
		UserName:           user.Username,
		SubsiteID:          testPtr(int64(7)),
		Amount:             100,
		PayAmount:          100,
		FeeRate:            0,
		RechargeCode:       "REJ-AMBIG-1",
		OutTradeNo:         "sub2_rej_ambig_1",
		PaymentType:        payment.TypeStripe,
		PaymentTradeNo:     "pi_rej_ambig_1",
		OrderType:          payment.OrderTypeBalance,
		Status:             OrderStatusCompleted,
		ExpiresAt:          time.Now().Add(time.Hour),
		PaidAt:             testPtr(time.Now()),
		ClientIP:           "127.0.0.1",
		SrcHost:            "sub7.example.com",
		ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
	})
	require.NoError(t, err)

	prov := &multiPartialRefundProvider{
		responses: []*payment.RefundResponse{
			nil,
			{Status: payment.ProviderStatusFailed},
			{Status: payment.ProviderStatusPending, RefundID: "re_pend_guard"},
		},
		errs: []error{
			errors.New("context deadline exceeded after send"),
			nil,
			nil,
		},
	}
	restore := replacePaymentProviderFactoryForTest(t, prov)
	defer restore()

	svc := &PaymentService{
		entClient:    client,
		userRepo:     &m3AvailableBalanceUserRepo{transactionalBalanceUserRepo: &transactionalBalanceUserRepo{client: client}},
		loadBalancer: &captureLoadBalancer{},
	}

	// 1. Subsite submits refund request for 40 -> REFUND_REQUESTED.
	_, err = svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 40, "ambiguous test", "key-ambig-1")
	require.NoError(t, err)

	// 2. Admin approves -> provider returns ambiguous transport error; local compensation succeeds
	//    and restores order back to REFUND_REQUESTED, leaving an unresolved REFUND_ATTEMPT.
	p1, early, err := svc.PrepareRefund(ctx, order.ID, 40, "approve 40", false, true)
	require.NoError(t, err)
	require.Nil(t, early)
	res1, err := svc.ExecuteRefund(ctx, p1)
	require.NoError(t, err)
	require.False(t, res1.Success)

	afterAmbig, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusRefundRequested, afterAmbig.Status)

	// 3. RejectRefundRequest MUST refuse rejection until the unresolved gateway attempt is reconciled!
	_, err = svc.RejectRefundRequest(ctx, order.ID, "trying to reject unresolved attempt", 1)
	require.Error(t, err)
	require.Equal(t, "REFUND_UNRESOLVED_GATEWAY_ATTEMPT", infraerrors.Reason(err))

	stillPending, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusRefundRequested, stillPending.Status)
	rejCount, err := paymentQueryCount(
		ctx, client,
		`SELECT COUNT(*) FROM payment_audit_logs WHERE order_id = $1 AND action LIKE $2 ESCAPE '\'`,
		strconv.FormatInt(order.ID, 10), escapePaymentLikePattern("REFUND_REJECTED")+"%",
	)
	require.NoError(t, err)
	require.Zero(t, rejCount)

	// 4. Retrying with the same amount reuses the installment idempotency key; once provider
	//    confirms FAILED (providerFailed=true), RejectRefundRequest is allowed again!
	p2, early, err := svc.PrepareRefund(ctx, order.ID, 40, "retry 40", false, true)
	require.NoError(t, err)
	require.Nil(t, early)
	res2, err := svc.ExecuteRefund(ctx, p2)
	require.NoError(t, err)
	require.False(t, res2.Success)
	require.Len(t, prov.requests, 2)
	require.Equal(t, prov.requests[0].IdempotencyKey, prov.requests[1].IdempotencyKey)

	rejOK, err := svc.RejectRefundRequest(ctx, order.ID, "provider confirmed failure, reject now", 1)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, rejOK.RestoredStatus)
	require.InDelta(t, 0.0, rejOK.RestoredRefundAmount, 1e-9)

	// 5. Explicitly PENDING response keeps order in REFUND_PENDING and remains protected from RejectRefundRequest.
	_, err = svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 40, "pending guard", "key-ambig-2")
	require.NoError(t, err)
	p3, early, err := svc.PrepareRefund(ctx, order.ID, 40, "approve pending", false, true)
	require.NoError(t, err)
	require.Nil(t, early)
	res3, err := svc.ExecuteRefund(ctx, p3)
	require.NoError(t, err)
	require.False(t, res3.Success)

	_, err = svc.RejectRefundRequest(ctx, order.ID, "cannot reject pending", 1)
	require.Error(t, err)
	require.Equal(t, "CONFLICT", infraerrors.Reason(err))
}

func TestPaymentRefund_SubmitSubsiteRefundRequestBlockedByUnresolvedGatewayAttempt(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := client.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action)")
	require.NoError(t, err)

	user, err := CreateUserSQL(ctx, client, &User{Email: "sub-req-ambig@example.com", PasswordHash: "hash", Username: "sub-req-ambig", SubsiteID: UserPtr[int64](7), Balance: 100})
	require.NoError(t, err)

	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeStripe,
		Name:           "stripe-sub-req-ambig",
		Config:         "{}",
		SupportedTypes: "stripe",
		Enabled:        true,
		RefundEnabled:  true,
	})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:             user.ID,
		UserEmail:          user.Email,
		UserName:           user.Username,
		SubsiteID:          testPtr(int64(7)),
		Amount:             100,
		PayAmount:          100,
		FeeRate:            0,
		RechargeCode:       "SUB-REQ-AMBIG-1",
		OutTradeNo:         "sub2_sub_req_ambig_1",
		PaymentType:        payment.TypeStripe,
		PaymentTradeNo:     "pi_sub_req_ambig_1",
		OrderType:          payment.OrderTypeBalance,
		Status:             OrderStatusCompleted,
		ExpiresAt:          time.Now().Add(time.Hour),
		PaidAt:             testPtr(time.Now()),
		ClientIP:           "127.0.0.1",
		SrcHost:            "sub7.example.com",
		ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
	})
	require.NoError(t, err)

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
	restore := replacePaymentProviderFactoryForTest(t, prov)
	defer restore()

	svc := &PaymentService{
		entClient:    client,
		userRepo:     &m3AvailableBalanceUserRepo{transactionalBalanceUserRepo: &transactionalBalanceUserRepo{client: client}},
		loadBalancer: &captureLoadBalancer{},
	}

	// 1. Standalone admin refund hits an ambiguous transport error; local rollback
	//    restores COMPLETED, leaving an unresolved REFUND_ATTEMPT audit row.
	p1, early, err := svc.PrepareRefund(ctx, order.ID, 40, "standalone ambig", false, true)
	require.NoError(t, err)
	require.Nil(t, early)
	res1, err := svc.ExecuteRefund(ctx, p1)
	require.NoError(t, err)
	require.False(t, res1.Success)

	afterAmbig, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, afterAmbig.Status)

	// 2. Replacement subsite refund request MUST be blocked with 409 REFUND_UNRESOLVED_GATEWAY_ATTEMPT!
	_, err = svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 40, "replacement request", "key-ambig-rep-1")
	require.Error(t, err)
	require.Equal(t, "REFUND_UNRESOLVED_GATEWAY_ATTEMPT", infraerrors.Reason(err))

	stillCompleted, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, stillCompleted.Status)
	reqCount, err := paymentQueryCount(
		ctx, client,
		`SELECT COUNT(*) FROM payment_audit_logs WHERE order_id = $1 AND action LIKE $2 ESCAPE '\'`,
		strconv.FormatInt(order.ID, 10), escapePaymentLikePattern("REFUND_REQUESTED")+"%",
	)
	require.NoError(t, err)
	require.Zero(t, reqCount)

	// 3. Reconcile the unresolved attempt: provider confirms FAILED (providerFailed=true).
	p2, early, err := svc.PrepareRefund(ctx, order.ID, 40, "retry ambig", false, true)
	require.NoError(t, err)
	require.Nil(t, early)
	res2, err := svc.ExecuteRefund(ctx, p2)
	require.NoError(t, err)
	require.False(t, res2.Success)
	require.Len(t, prov.requests, 2)
	require.Equal(t, prov.requests[0].IdempotencyKey, prov.requests[1].IdempotencyKey)

	// 4. Clean rollback with confirmed provider failure MUST allow a new subsite refund request!
	outOK, err := svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 40, "fresh request after confirmed failure", "key-ambig-rep-2")
	require.NoError(t, err)
	require.False(t, outOK.IdempotentReplay)
	require.Equal(t, OrderStatusRefundRequested, outOK.Order.Status)
	require.Greater(t, outOK.RequestAuditID, int64(0))

	// 5. Unconsumed REFUND_ROLLBACK_FAILED marker on a COMPLETED order also blocks new requests.
	order2, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:             user.ID,
		UserEmail:          user.Email,
		UserName:           user.Username,
		SubsiteID:          testPtr(int64(7)),
		Amount:             80,
		PayAmount:          80,
		FeeRate:            0,
		RechargeCode:       "SUB-REQ-RB-1",
		OutTradeNo:         "sub2_sub_req_rb_1",
		PaymentType:        payment.TypeStripe,
		PaymentTradeNo:     "pi_sub_req_rb_1",
		OrderType:          payment.OrderTypeBalance,
		Status:             OrderStatusCompleted,
		ExpiresAt:          time.Now().Add(time.Hour),
		PaidAt:             testPtr(time.Now()),
		ClientIP:           "127.0.0.1",
		SrcHost:            "sub7.example.com",
		ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
	})
	require.NoError(t, err)
	_, err = CreatePaymentAuditLog(ctx, client, &PaymentAuditLog{
		OrderID:  strconv.FormatInt(order2.ID, 10),
		Action:   "REFUND_ROLLBACK_FAILED_1",
		Detail:   `{"attemptID":"rf-rb-1","refundAmount":20,"gatewayAmount":20,"balanceDeducted":20}`,
		Operator: "admin",
	})
	require.NoError(t, err)

	_, err = svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order2.ID, 20, "blocked by rollback marker", "key-rb-1")
	require.Error(t, err)
	require.Equal(t, "REFUND_UNRESOLVED_GATEWAY_ATTEMPT", infraerrors.Reason(err))
}

func TestPaymentRefund_ExpectedRequestAuditIDBinding(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := client.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action)")
	require.NoError(t, err)

	user, err := CreateUserSQL(ctx, client, &User{Email: "exp-audit-bind@example.com", PasswordHash: "hash", Username: "exp-audit-bind", SubsiteID: UserPtr[int64](7), Balance: 200})
	require.NoError(t, err)

	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeStripe,
		Name:           "stripe-exp-audit",
		Config:         "{}",
		SupportedTypes: "stripe",
		Enabled:        true,
		RefundEnabled:  true,
	})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:             user.ID,
		UserEmail:          user.Email,
		UserName:           user.Username,
		SubsiteID:          testPtr(int64(7)),
		Amount:             100,
		PayAmount:          100,
		FeeRate:            0,
		RechargeCode:       "EXP-AUDIT-1",
		OutTradeNo:         "sub2_exp_audit_1",
		PaymentType:        payment.TypeStripe,
		PaymentTradeNo:     "pi_exp_audit_1",
		OrderType:          payment.OrderTypeBalance,
		Status:             OrderStatusCompleted,
		ExpiresAt:          time.Now().Add(time.Hour),
		PaidAt:             testPtr(time.Now()),
		ClientIP:           "127.0.0.1",
		SrcHost:            "sub7.example.com",
		ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
	})
	require.NoError(t, err)

	prov := &multiPartialRefundProvider{
		responses: []*payment.RefundResponse{
			{Status: payment.ProviderStatusSuccess, RefundID: "re_exp_B"},
			{Status: payment.ProviderStatusSuccess, RefundID: "re_exp_standalone"},
		},
	}
	restore := replacePaymentProviderFactoryForTest(t, prov)
	defer restore()

	svc := &PaymentService{
		entClient:    client,
		userRepo:     &m3AvailableBalanceUserRepo{transactionalBalanceUserRepo: &transactionalBalanceUserRepo{client: client}},
		loadBalancer: &captureLoadBalancer{},
	}

	// 1. Submit request A ($30) and verify OrderRefundMeta exposes active_refund_request_audit_id == auditA.
	outA, err := svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 30, "same reason", "key-exp-A")
	require.NoError(t, err)
	require.Greater(t, outA.RequestAuditID, int64(0))
	auditA := outA.RequestAuditID

	metaMapA, err := svc.GetOrdersRefundMeta(ctx, []*PaymentOrder{outA.Order})
	require.NoError(t, err)
	require.Equal(t, auditA, metaMapA[order.ID].ActiveRequestAuditID)

	// 2. Reject request A using its exact audit ID, then submit replacement request B with identical amount & reason.
	_, err = svc.RejectRefundRequest(ctx, order.ID, "reject A cleanly", 1, auditA)
	require.NoError(t, err)

	afterRejA, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	metaMapAfterRej, err := svc.GetOrdersRefundMeta(ctx, []*PaymentOrder{afterRejA})
	require.NoError(t, err)
	require.Zero(t, metaMapAfterRej[order.ID].ActiveRequestAuditID, "non-pending order must not expose active_refund_request_audit_id")

	// Stale expected_request_audit_id when order is COMPLETED (no longer REFUND_REQUESTED) -> 409 REFUND_REQUEST_CHANGED.
	_, _, err = svc.PrepareRefund(ctx, order.ID, 30, "stale approve on completed", false, true, auditA)
	require.Error(t, err)
	require.Equal(t, "REFUND_REQUEST_CHANGED", infraerrors.Reason(err))
	_, err = svc.RejectRefundRequest(ctx, order.ID, "stale reject on completed", 1, auditA)
	require.Error(t, err)
	require.Equal(t, "REFUND_REQUEST_CHANGED", infraerrors.Reason(err))

	outB, err := svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 30, "same reason", "key-exp-B")
	require.NoError(t, err)
	auditB := outB.RequestAuditID
	require.Greater(t, auditB, auditA)

	// 3. Stale approval & rejection dialogs targeting replaced request A MUST fail with 409 REFUND_REQUEST_CHANGED!
	_, _, err = svc.PrepareRefund(ctx, order.ID, 30, "stale approve A", false, true, auditA)
	require.Error(t, err)
	require.Equal(t, "REFUND_REQUEST_CHANGED", infraerrors.Reason(err))

	_, err = svc.RejectRefundRequest(ctx, order.ID, "stale reject A", 1, auditA)
	require.Error(t, err)
	require.Equal(t, "REFUND_REQUEST_CHANGED", infraerrors.Reason(err))

	// Negative expected audit ID is rejected with 400 INVALID_REQUEST.
	_, _, err = svc.PrepareRefund(ctx, order.ID, 30, "negative audit", false, true, -1)
	require.Error(t, err)
	require.Equal(t, "INVALID_REQUEST", infraerrors.Reason(err))
	_, err = svc.RejectRefundRequest(ctx, order.ID, "negative audit", 1, -1)
	require.Error(t, err)
	require.Equal(t, "INVALID_REQUEST", infraerrors.Reason(err))

	// 4. Targeting active request B succeeds end-to-end!
	planB, early, err := svc.PrepareRefund(ctx, order.ID, 30, "approve active B", false, true, auditB)
	require.NoError(t, err)
	require.Nil(t, early)
	require.Equal(t, auditB, planB.ActiveRequestAuditID)
	require.Equal(t, auditB, planB.ExpectedRequestAuditID)
	require.True(t, planB.RequireRequestAuditMatch)

	execB, err := svc.ExecuteRefund(ctx, planB)
	require.NoError(t, err)
	require.True(t, execB.Success)

	// 5. Standalone admin refund on PARTIALLY_REFUNDED with expected_request_audit_id == 0 still works!
	planStandalone, early, err := svc.PrepareRefund(ctx, order.ID, 20, "standalone partial", false, true, 0)
	require.NoError(t, err)
	require.Nil(t, early)
	execStandalone, err := svc.ExecuteRefund(ctx, planStandalone)
	require.NoError(t, err)
	require.True(t, execStandalone.Success)

	// 6. Mid-flight replacement between PrepareRefund(..., auditC) and ExecuteRefund returns 409 REFUND_REQUEST_CHANGED.
	outC, err := svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 20, "req C", "key-exp-C")
	require.NoError(t, err)
	planC, early, err := svc.PrepareRefund(ctx, order.ID, 20, "approve C", false, false, outC.RequestAuditID)
	require.NoError(t, err)
	require.Nil(t, early)
	_, err = svc.RejectRefundRequest(ctx, order.ID, "reject C before exec", 1, outC.RequestAuditID)
	require.NoError(t, err)
	_, err = svc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 20, "req C", "key-exp-D")
	require.NoError(t, err)

	_, err = svc.ExecuteRefund(ctx, planC)
	require.Error(t, err)
	require.Equal(t, "REFUND_REQUEST_CHANGED", infraerrors.Reason(err))
}
