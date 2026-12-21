//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func attachAutoRefundConfig(h *refundHoldTestHarness, enabled bool, maxAmount float64) *paymentConfigSettingRepoStub {
	vals := map[string]string{
		SettingAutoRefundEnabled: strconv.FormatBool(enabled),
	}
	if maxAmount > 0 {
		vals[SettingAutoRefundMaxAmount] = strconv.FormatFloat(maxAmount, 'f', -1, 64)
	}
	repo := &paymentConfigSettingRepoStub{values: vals}
	h.svc.configService = NewPaymentConfigService(h.client, repo, nil)
	return repo
}

func TestAutoRefund_ConfigDefaultsValidationAndPolicy(t *testing.T) {
	ctx := context.Background()
	repo := &paymentConfigSettingRepoStub{values: map[string]string{}}
	cfgSvc := NewPaymentConfigService(nil, repo, nil)

	// 1. Default OFF and cap 0.
	cfg, err := cfgSvc.GetPaymentConfig(ctx)
	require.NoError(t, err)
	require.False(t, cfg.AutoRefundEnabled)
	require.Zero(t, cfg.AutoRefundMaxAmount)

	enabled, maxAmt, err := cfgSvc.GetAutoRefundPolicy(ctx)
	require.NoError(t, err)
	require.False(t, enabled)
	require.Zero(t, maxAmt)

	// 2. Invalid max_amount values fail closed with 400 INVALID_AUTO_REFUND_MAX_AMOUNT.
	for _, bad := range []float64{-0.01, -100, math.NaN(), math.Inf(1), math.Inf(-1)} {
		v := bad
		err := cfgSvc.UpdatePaymentConfig(ctx, UpdatePaymentConfigRequest{
			AutoRefundMaxAmount: &v,
		})
		require.Error(t, err)
		require.Equal(t, "INVALID_AUTO_REFUND_MAX_AMOUNT", infraerrors.Reason(err))
	}

	// 3. Valid update persists both fields and reads back identically.
	on := true
	cap125 := 125.5
	require.NoError(t, cfgSvc.UpdatePaymentConfig(ctx, UpdatePaymentConfigRequest{
		AutoRefundEnabled:   &on,
		AutoRefundMaxAmount: &cap125,
	}))
	cfg, err = cfgSvc.GetPaymentConfig(ctx)
	require.NoError(t, err)
	require.True(t, cfg.AutoRefundEnabled)
	require.InDelta(t, 125.5, cfg.AutoRefundMaxAmount, 1e-9)

	enabled, maxAmt, err = cfgSvc.GetAutoRefundPolicy(ctx)
	require.NoError(t, err)
	require.True(t, enabled)
	require.InDelta(t, 125.5, maxAmt, 1e-9)

	// 4. User-facing stripping hides admin auto-refund policy fields without mutating admin cfg.
	userCopy := *cfg
	StripUserPaymentConfigAdminFields(&userCopy)
	require.False(t, userCopy.AutoRefundEnabled)
	require.Zero(t, userCopy.AutoRefundMaxAmount)
	require.True(t, cfg.AutoRefundEnabled)
	require.InDelta(t, 125.5, cfg.AutoRefundMaxAmount, 1e-9)

	// 5. Resetting cap to 0 removes the per-order cap while keeping switch enabled.
	zero := 0.0
	require.NoError(t, cfgSvc.UpdatePaymentConfig(ctx, UpdatePaymentConfigRequest{
		AutoRefundMaxAmount: &zero,
	}))
	enabled, maxAmt, err = cfgSvc.GetAutoRefundPolicy(ctx)
	require.NoError(t, err)
	require.True(t, enabled)
	require.Zero(t, maxAmt)
}

func TestAutoRefund_DisabledPreservesLegacyManualReview(t *testing.T) {
	ctx := context.Background()
	h := newRefundHoldTestHarness(t)
	attachAutoRefundConfig(h, false, 0)

	prov := &multiPartialRefundProvider{
		responses: []*payment.RefundResponse{{Status: payment.ProviderStatusSuccess, RefundID: "should_not_run"}},
	}
	restore := replacePaymentProviderFactoryForTest(t, prov)
	defer restore()

	user := h.createUser(t, "auto-off@example.com", 100, nil)
	order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_auto_off", 60, nil)

	out, err := h.svc.RequestRefundWithOutcome(ctx, order.ID, user.ID, "manual review please")
	require.NoError(t, err)
	require.Equal(t, AutoRefundStatusManualReview, out.AutoRefundStatus)
	require.Equal(t, OrderStatusRefundRequested, out.OrderStatus)
	require.InDelta(t, 60.0, out.RefundAmount, 1e-9)
	require.Empty(t, prov.requests, "provider must never be called when auto_refund_enabled=false")

	uAfter, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 40.0, uAfter.Balance, 1e-9)
	require.InDelta(t, 60.0, uAfter.FrozenBalance, 1e-9)
}

func TestAutoRefund_InsufficientBalanceFailsLoudlyBeforeHoldAndGateway(t *testing.T) {
	ctx := context.Background()
	h := newRefundHoldTestHarness(t)
	attachAutoRefundConfig(h, true, 0)

	prov := &multiPartialRefundProvider{
		responses: []*payment.RefundResponse{{Status: payment.ProviderStatusSuccess, RefundID: "should_not_run"}},
	}
	restore := replacePaymentProviderFactoryForTest(t, prov)
	defer restore()

	user := h.createUser(t, "auto-lowbal@example.com", 40, nil)
	order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_auto_lowbal", 80, nil)

	out, err := h.svc.RequestRefundWithOutcome(ctx, order.ID, user.ID, "need refund")
	require.Nil(t, out)
	require.Error(t, err)
	require.Equal(t, "BALANCE_NOT_ENOUGH", infraerrors.Reason(err))
	require.True(t, infraerrors.IsBadRequest(err))
	require.Contains(t, err.Error(), "余额不足，无法申请退款")
	require.Empty(t, prov.requests, "insufficient balance must fail before any gateway call")

	uAfter, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 40.0, uAfter.Balance, 1e-9, "zero partial hold allowed")
	require.Zero(t, uAfter.FrozenBalance, "zero partial hold allowed")

	reloaded, err := GetPaymentOrderByID(ctx, h.client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, reloaded.Status)
}

func TestAutoRefund_SuccessExecutesEngineReversesRebatesAndSyncsCaches(t *testing.T) {
	ctx := context.Background()
	h := newRefundHoldTestHarness(t)
	attachAutoRefundConfig(h, true, 0)

	affRepo := &cumulativeAffiliateReversalStub{
		paymentFulfillmentAffiliateRepoStub: &paymentFulfillmentAffiliateRepoStub{},
		inviterID:                           99,
		accrued:                             4.0,
	}
	affBillingCache := &recordingAffiliateBillingCache{}
	affAuthInvalidator := &fakeAuthCacheInvalidator{}
	h.svc.affiliateService = NewAffiliateService(affRepo, nil, affAuthInvalidator, &BillingCacheService{cache: affBillingCache})

	var notified []int64
	h.svc.SetOnUserBalanceChanged(func(uid int64) {
		notified = append(notified, uid)
	})

	prov := &multiPartialRefundProvider{
		responses: []*payment.RefundResponse{{Status: payment.ProviderStatusSuccess, RefundID: "rf_auto_ok_1"}},
	}
	restore := replacePaymentProviderFactoryForTest(t, prov)
	defer restore()

	user := h.createUser(t, "auto-ok@example.com", 100, nil)
	order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_auto_ok_1", 80, nil)

	out, err := h.svc.RequestRefundWithOutcome(ctx, order.ID, user.ID, "changed my mind")
	require.NoError(t, err)
	require.NotNil(t, out)
	require.Equal(t, AutoRefundStatusRefunded, out.AutoRefundStatus)
	require.Equal(t, OrderStatusRefunded, out.OrderStatus)
	require.InDelta(t, 80.0, out.RefundAmount, 1e-9)
	require.InDelta(t, 80.0, out.BalanceDeducted, 1e-9)
	require.Equal(t, "已自动发起原路退款", out.Message)

	require.Len(t, prov.requests, 1)
	require.NotEmpty(t, prov.requests[0].IdempotencyKey)

	uAfter, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 20.0, uAfter.Balance, 1e-9)
	require.Zero(t, uAfter.FrozenBalance)

	reloaded, err := GetPaymentOrderByID(ctx, h.client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusRefunded, reloaded.Status)
	require.InDelta(t, 80.0, reloaded.RefundAmount, 1e-9)

	// Verify audit attribution: operator="auto_refund" and metadata autoRefund=true.
	successAudits, err := testListPaymentAuditLogsByAction(ctx, h.client, order.ID, "REFUND_SUCCESS")
	require.NoError(t, err)
	require.Len(t, successAudits, 1)
	require.Equal(t, "auto_refund", successAudits[0].Operator)
	require.Contains(t, successAudits[0].Detail, `"autoRefund":true`)

	attemptAudits, err := testListPaymentAuditLogsByAction(ctx, h.client, order.ID, "REFUND_ATTEMPT")
	require.NoError(t, err)
	require.Len(t, attemptAudits, 1)
	require.Equal(t, "auto_refund", attemptAudits[0].Operator)
	require.Contains(t, attemptAudits[0].Detail, `"autoRefund":true`)

	// Verify rebate reversal, live balance sync, auth cache invalidation, and /auth/me callback.
	require.Len(t, affRepo.ratios, 1)
	require.InDelta(t, 1.0, affRepo.ratios[0], 1e-9)
	require.InDelta(t, 4.0, affRepo.alreadyReversed, 1e-9)
	require.Contains(t, h.authInvalidator.invalidatedUserIDs, user.ID)
	require.Contains(t, notified, user.ID)
	require.Equal(t, 1, h.billingCache.deductCalls, "hold must sync live balance cache")
}

func TestAutoRefund_MaxAmountCapAndProviderRefundDisabledFallbackToManualReview(t *testing.T) {
	ctx := context.Background()

	t.Run("amount exceeding auto_refund_max_amount falls back safely to manual review", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		attachAutoRefundConfig(h, true, 50)

		prov := &multiPartialRefundProvider{
			responses: []*payment.RefundResponse{{Status: payment.ProviderStatusSuccess, RefundID: "should_not_run"}},
		}
		restore := replacePaymentProviderFactoryForTest(t, prov)
		defer restore()

		user := h.createUser(t, "auto-cap@example.com", 100, nil)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_auto_cap", 80, nil)

		out, err := h.svc.RequestRefundWithOutcome(ctx, order.ID, user.ID, "large refund")
		require.NoError(t, err)
		require.Equal(t, AutoRefundStatusManualReview, out.AutoRefundStatus)
		require.Equal(t, AutoRefundFallbackAmountExceedsLimit, out.AutoRefundFallbackReason)
		require.Equal(t, OrderStatusRefundRequested, out.OrderStatus)
		require.Empty(t, prov.requests)

		uAfter, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 20.0, uAfter.Balance, 1e-9)
		require.InDelta(t, 80.0, uAfter.FrozenBalance, 1e-9)
	})

	t.Run("provider with AllowUserRefund=true and RefundEnabled=false falls back to manual review", func(t *testing.T) {
		h := newRefundHoldTestHarness(t)
		attachAutoRefundConfig(h, true, 0)
		_, err := h.client.ExecContext(ctx, `UPDATE payment_provider_instances SET refund_enabled = 0 WHERE id = $1`, h.inst.ID)
		require.NoError(t, err)

		prov := &multiPartialRefundProvider{
			responses: []*payment.RefundResponse{{Status: payment.ProviderStatusSuccess, RefundID: "should_not_run"}},
		}
		restore := replacePaymentProviderFactoryForTest(t, prov)
		defer restore()

		user := h.createUser(t, "auto-noref@example.com", 100, nil)
		order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_auto_noref", 30, nil)

		out, err := h.svc.RequestRefundWithOutcome(ctx, order.ID, user.ID, "manual fallback")
		require.NoError(t, err)
		require.Equal(t, AutoRefundStatusManualReview, out.AutoRefundStatus)
		require.Equal(t, AutoRefundFallbackProviderRefundDisabled, out.AutoRefundFallbackReason)
		require.Equal(t, OrderStatusRefundRequested, out.OrderStatus)
		require.Empty(t, prov.requests)

		uAfter, err := GetUserByIDSQL(ctx, h.client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 70.0, uAfter.Balance, 1e-9)
		require.InDelta(t, 30.0, uAfter.FrozenBalance, 1e-9)
	})
}

func TestAutoRefund_ConfirmedProviderRejectionThawsHoldRestoresOrderAndSanitizesError(t *testing.T) {
	ctx := context.Background()
	h := newRefundHoldTestHarness(t)
	attachAutoRefundConfig(h, true, 0)

	// Switch instance to EasyPay to exercise EasyPay confirmed rejection + retry.
	_, err := h.client.ExecContext(ctx, `UPDATE payment_provider_instances SET provider_key = $1, supported_types = 'alipay,wxpay' WHERE id = $2`, payment.TypeEasyPay, h.inst.ID)
	require.NoError(t, err)

	var notified []int64
	h.svc.SetOnUserBalanceChanged(func(uid int64) {
		notified = append(notified, uid)
	})

	prov := &multiPartialRefundProvider{
		responses: []*payment.RefundResponse{
			nil,
			{Status: payment.ProviderStatusSuccess, RefundID: "rf_retry_ok"},
		},
		errs: []error{
			fmt.Errorf("%w: easypay refund failed (HTTP 200): 商户余额不足", payment.ErrRefundConfirmedFailed),
			nil,
		},
	}
	restore := replacePaymentProviderFactoryForTest(t, prov)
	defer restore()

	user := h.createUser(t, "auto-confirm-fail@example.com", 100, nil)
	order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_auto_cfail", 60, nil)
	_, err = h.client.ExecContext(ctx, `UPDATE payment_orders SET provider_key = $1, payment_type = 'alipay' WHERE id = $2`, payment.TypeEasyPay, order.ID)
	require.NoError(t, err)

	// 1. Confirmed provider rejection releases hold, restores COMPLETED(refund_amount=0), logs providerFailed=true, returns AUTO_REFUND_FAILED.
	out, err := h.svc.RequestRefundWithOutcome(ctx, order.ID, user.ID, "try auto refund")
	require.Nil(t, out)
	require.Error(t, err)
	require.Equal(t, "AUTO_REFUND_FAILED", infraerrors.Reason(err))
	require.True(t, infraerrors.IsBadRequest(err))
	require.Contains(t, err.Error(), "退款发起失败：商户余额不足")

	uAfterFail, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 100.0, uAfterFail.Balance, 1e-9, "frozen balance must be released back to balance on confirmed provider rejection")
	require.Zero(t, uAfterFail.FrozenBalance)

	orderAfterFail, err := GetPaymentOrderByID(ctx, h.client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, orderAfterFail.Status)
	require.Zero(t, orderAfterFail.RefundAmount, "restored COMPLETED order must reset refund_amount to 0")

	failAudits, err := testListPaymentAuditLogsByAction(ctx, h.client, order.ID, "REFUND_GATEWAY_FAILED")
	require.NoError(t, err)
	require.Len(t, failAudits, 1)
	require.Equal(t, "auto_refund", failAudits[0].Operator)
	var failDetail map[string]any
	require.NoError(t, json.Unmarshal([]byte(failAudits[0].Detail), &failDetail))
	require.Equal(t, true, failDetail["providerFailed"])
	require.Equal(t, true, failDetail["autoRefund"])
	require.InDelta(t, 60.0, failDetail["heldBalanceReleased"], 1e-9)

	// Order refund meta must not keep stale pending decision.
	metaMap, err := h.svc.GetOrdersRefundMeta(ctx, []*PaymentOrder{orderAfterFail})
	require.NoError(t, err)
	require.Equal(t, "", metaMap[order.ID].RefundDecision)
	require.Zero(t, metaMap[order.ID].HeldBalanceAmount)

	// Balance/auth caches were invalidated after rollback release.
	require.GreaterOrEqual(t, len(h.authInvalidator.invalidatedUserIDs), 2)
	require.GreaterOrEqual(t, len(notified), 2)
	require.GreaterOrEqual(t, h.billingCache.invalidateCalls, 1, "confirmed provider rejection rollback must invalidate live balance cache")

	// 2. Subsequent retry by user succeeds cleanly after merchant balance is replenished.
	outRetry, err := h.svc.RequestRefundWithOutcome(ctx, order.ID, user.ID, "retry auto refund")
	require.NoError(t, err)
	require.Equal(t, AutoRefundStatusRefunded, outRetry.AutoRefundStatus)
	require.Equal(t, OrderStatusRefunded, outRetry.OrderStatus)

	uFinal, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 40.0, uFinal.Balance, 1e-9)
	require.Zero(t, uFinal.FrozenBalance)
}

func TestAutoRefund_AmbiguousTimeoutNeverThawsHoldAndBlocksLaundering(t *testing.T) {
	ctx := context.Background()
	h := newRefundHoldTestHarness(t)
	attachAutoRefundConfig(h, true, 0)
	_, err := h.client.ExecContext(ctx, `UPDATE payment_provider_instances SET provider_key = $1, supported_types = 'alipay' WHERE id = $2`, payment.TypeEasyPay, h.inst.ID)
	require.NoError(t, err)

	prov := &multiPartialRefundProvider{
		responses: []*payment.RefundResponse{
			nil,
			nil,
		},
		errs: []error{
			errors.New("easypay refund request: context deadline exceeded"),
			fmt.Errorf("%w: easypay refund failed (HTTP 200): 订单已退款", payment.ErrRefundConfirmedFailed),
		},
	}
	restore := replacePaymentProviderFactoryForTest(t, prov)
	defer restore()

	user := h.createUser(t, "auto-timeout@example.com", 100, nil)
	order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_auto_timeout", 60, nil)
	_, err = h.client.ExecContext(ctx, `UPDATE payment_orders SET provider_key = $1, payment_type = 'alipay' WHERE id = $2`, payment.TypeEasyPay, order.ID)
	require.NoError(t, err)

	// 1. Ambiguous network timeout MUST keep frozen_balance held and order in REFUND_REQUESTED.
	out, err := h.svc.RequestRefundWithOutcome(ctx, order.ID, user.ID, "auto refund timeout")
	require.NoError(t, err)
	require.Equal(t, AutoRefundStatusPendingReconciliation, out.AutoRefundStatus)
	require.Equal(t, OrderStatusRefundRequested, out.OrderStatus)
	require.Equal(t, "退款发起结果待确认，冻结余额暂保留待核对", out.Message)

	uHeld, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 40.0, uHeld.Balance, 1e-9, "balance MUST NOT be thawed on ambiguous timeout")
	require.InDelta(t, 60.0, uHeld.FrozenBalance, 1e-9, "frozen_balance MUST stay held on ambiguous timeout")

	orderHeld, err := GetPaymentOrderByID(ctx, h.client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusRefundRequested, orderHeld.Status)

	failAudits, err := testListPaymentAuditLogsByAction(ctx, h.client, order.ID, "REFUND_GATEWAY_FAILED")
	require.NoError(t, err)
	require.Len(t, failAudits, 1)
	require.Equal(t, "auto_refund", failAudits[0].Operator)
	var failDetail map[string]any
	require.NoError(t, json.Unmarshal([]byte(failAudits[0].Detail), &failDetail))
	require.Equal(t, false, failDetail["providerFailed"])
	require.Equal(t, true, failDetail["autoRefund"])

	// 2. User duplicate request is rejected; admin RejectRefundRequest is blocked by unresolved attempt.
	_, err = h.svc.RequestRefundWithOutcome(ctx, order.ID, user.ID, "retry while unresolved")
	require.Error(t, err)
	require.Equal(t, "INVALID_STATUS", infraerrors.Reason(err))

	_, err = h.svc.RejectRefundRequest(ctx, order.ID, "try reject unresolved", 1)
	require.Error(t, err)
	require.Equal(t, "REFUND_UNRESOLVED_GATEWAY_ATTEMPT", infraerrors.Reason(err))

	// 3. PR #1328 invariant: retrying on non-idempotent EasyPay after an ambiguous auto-refund timeout
	//    must NOT launder the prior timeout into providerFailed=true or thaw frozen_balance!
	pRetry, early, err := h.svc.PrepareRefund(ctx, order.ID, 60, "admin retry after timeout", false, true)
	require.NoError(t, err)
	require.Nil(t, early)
	resRetry, err := h.svc.ExecuteRefund(ctx, pRetry)
	require.NoError(t, err)
	require.False(t, resRetry.Success)
	require.False(t, resRetry.ConfirmedProviderFailed)

	uStillHeld, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 40.0, uStillHeld.Balance, 1e-9)
	require.InDelta(t, 60.0, uStillHeld.FrozenBalance, 1e-9)
}

func TestAutoRefund_ProviderPendingKeepsHoldForReconciliation(t *testing.T) {
	ctx := context.Background()
	h := newRefundHoldTestHarness(t)
	attachAutoRefundConfig(h, true, 0)

	prov := &multiPartialRefundProvider{
		responses: []*payment.RefundResponse{{Status: payment.ProviderStatusPending, RefundID: "rf_auto_pend_1"}},
	}
	restore := replacePaymentProviderFactoryForTest(t, prov)
	defer restore()

	user := h.createUser(t, "auto-pending@example.com", 100, nil)
	order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_auto_pend", 45, nil)

	out, err := h.svc.RequestRefundWithOutcome(ctx, order.ID, user.ID, "async pending")
	require.NoError(t, err)
	require.Equal(t, AutoRefundStatusPendingReconciliation, out.AutoRefundStatus)
	require.Equal(t, OrderStatusRefundPending, out.OrderStatus)
	require.Equal(t, "退款发起结果待确认，冻结余额暂保留待核对", out.Message)

	uHeld, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 55.0, uHeld.Balance, 1e-9)
	require.InDelta(t, 45.0, uHeld.FrozenBalance, 1e-9)

	pendAudits, err := testListPaymentAuditLogsByAction(ctx, h.client, order.ID, "REFUND_PENDING")
	require.NoError(t, err)
	require.Len(t, pendAudits, 1)
	require.Equal(t, "auto_refund", pendAudits[0].Operator)
	require.Contains(t, pendAudits[0].Detail, `"autoRefund":true`)
}

type countingSlowRefundProvider struct {
	calls atomic.Int32
}

func (p *countingSlowRefundProvider) Name() string        { return "CountingSlow" }
func (p *countingSlowRefundProvider) ProviderKey() string { return payment.TypeStripe }
func (p *countingSlowRefundProvider) SupportedTypes() []payment.PaymentType {
	return []payment.PaymentType{payment.TypeStripe}
}
func (p *countingSlowRefundProvider) CreatePayment(context.Context, payment.CreatePaymentRequest) (*payment.CreatePaymentResponse, error) {
	return nil, errors.New("unused")
}
func (p *countingSlowRefundProvider) QueryOrder(context.Context, string) (*payment.QueryOrderResponse, error) {
	return nil, errors.New("unused")
}
func (p *countingSlowRefundProvider) VerifyNotification(context.Context, string, map[string]string) (*payment.PaymentNotification, error) {
	return nil, errors.New("unused")
}
func (p *countingSlowRefundProvider) Refund(context.Context, payment.RefundRequest) (*payment.RefundResponse, error) {
	n := p.calls.Add(1)
	time.Sleep(15 * time.Millisecond)
	return &payment.RefundResponse{
		RefundID: fmt.Sprintf("rf_conc_%d", n),
		Status:   payment.ProviderStatusSuccess,
	}, nil
}
func (p *countingSlowRefundProvider) CancelPayment(context.Context, string) error { return nil }

func TestAutoRefund_ConcurrentRequestsSingleExecutionNoDoubleRefund(t *testing.T) {
	ctx := context.Background()
	h := newSerializedRefundHoldTestHarness(t)
	attachAutoRefundConfig(h, true, 0)

	prov := &countingSlowRefundProvider{}
	restore := replacePaymentProviderFactoryForTest(t, prov)
	defer restore()

	user := h.createUser(t, "auto-conc@example.com", 200, nil)
	order := h.createOrder(t, user, payment.OrderTypeBalance, "ord_auto_conc", 50, nil)

	const workers = 5
	outcomes := make([]*UserRefundRequestOutcome, workers)
	errs := make([]error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			outcomes[idx], errs[idx] = h.svc.RequestRefundWithOutcome(ctx, order.ID, user.ID, "concurrent auto refund")
		}(i)
	}
	close(start)
	wg.Wait()

	var okCount int
	for i := 0; i < workers; i++ {
		if errs[i] == nil {
			okCount++
			require.NotNil(t, outcomes[i])
			require.Equal(t, AutoRefundStatusRefunded, outcomes[i].AutoRefundStatus)
		}
	}
	require.Equal(t, 1, okCount, "strictly one concurrent request may succeed")
	require.Equal(t, int32(1), prov.calls.Load(), "gateway refund MUST execute strictly once")

	uFinal, err := GetUserByIDSQL(ctx, h.client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 150.0, uFinal.Balance, 1e-9)
	require.Zero(t, uFinal.FrozenBalance)
}

func TestAutoRefund_SanitizeFailureReason(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		err            error
		wantExact      string
		mustNotContain []string
	}{
		{
			name:      "clean chinese business reason preserved",
			err:       fmt.Errorf("%w: easypay refund failed (HTTP 200): 商户余额不足", payment.ErrRefundConfirmedFailed),
			wantExact: "商户余额不足",
		},
		{
			name:           "URL and credential query params never leaked",
			err:            fmt.Errorf("%w: easypay refund failed (HTTP 200): failed calling https://pay.internal.example/api.php?pid=1001&key=mysecretval99", payment.ErrRefundConfirmedFailed),
			wantExact:      autoRefundDefaultFailureReason,
			mustNotContain: []string{"https://", "pay.internal.example", "mysecretval99", "pid="},
		},
		{
			name:           "status failed maps to localized fallback",
			err:            fmt.Errorf("%w: status failed", payment.ErrRefundConfirmedFailed),
			wantExact:      autoRefundDefaultFailureReason,
			mustNotContain: []string{"status failed"},
		},
		{
			name:           "bearer token and IP stripped",
			err:            fmt.Errorf("%w: upstream 10.254.0.1:8080 rejected Bearer tok1234567890", payment.ErrRefundConfirmedFailed),
			wantExact:      autoRefundDefaultFailureReason,
			mustNotContain: []string{"10.254.0.1", "tok1234567890", "Bearer"},
		},
		{
			name:           "HTML body falls back safely",
			err:            fmt.Errorf("%w: <html><body>502 Bad Gateway</body></html>", payment.ErrRefundConfirmedFailed),
			wantExact:      autoRefundDefaultFailureReason,
			mustNotContain: []string{"<html>"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := sanitizeAutoRefundFailureReason(tc.err)
			require.NotEmpty(t, got)
			if tc.wantExact != "" {
				require.Equal(t, tc.wantExact, got)
			}
			for _, forbidden := range tc.mustNotContain {
				require.False(t, strings.Contains(got, forbidden), "sanitized reason %q must not contain %q", got, forbidden)
			}
		})
	}
}
