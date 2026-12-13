//go:build unit

package service

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestToPaid_LateRecoveryBlocksMainSubscriptionAndAllowsAdminRefund(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	ensurePaymentAuditOrderActionUniqueIndex(t, ctx, client)

	// Configure a refund-enabled provider instance so PrepareRefund can proceed.
	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeAlipay,
		Name:           "Alipay Refundable",
		Config:         "{}",
		SupportedTypes: payment.TypeAlipay,
		Enabled:        true,
		RefundEnabled:  true,
	})
	require.NoError(t, err)

	// User has already migrated to subsite 77.
	user, err := client.User.Create().
		SetEmail("migrated-sub@example.com").
		SetPasswordHash("hash").
		SetUsername("migrated-sub").
		SetSubsiteID(77).
		Save(ctx)
	require.NoError(t, err)

	// An expired main-site subscription order (subsite_id=NULL) receives a late payment webhook.
	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:              user.ID,
		UserEmail:           user.Email,
		UserName:            user.Username,
		Amount:              29,
		PayAmount:           29,
		FeeRate:             0,
		RechargeCode:        "PAY-SUB-DRIFT-1",
		OutTradeNo:          "OUT-SUB-DRIFT-1",
		PaymentType:         payment.TypeAlipay,
		PaymentTradeNo:      "",
		ProviderInstanceID:  testPtr(strconv.FormatInt(inst.ID, 10)),
		OrderType:           payment.OrderTypeSubscription,
		SubscriptionGroupID: testPtr(int64(10)),
		SubscriptionDays:    testPtr(30),
		Status:              OrderStatusExpired,
		ExpiresAt:           time.Now().Add(-time.Hour),
		ClientIP:            "127.0.0.1",
		SrcHost:             "api.example.com",
	})
	require.NoError(t, err)

	svc := &PaymentService{
		entClient:     client,
		configService: NewPaymentConfigService(client, nil, nil),
	}
	err = svc.toPaid(ctx, order, "TRADE-SUB-1", 29, payment.TypeAlipay)
	require.Error(t, err)
	require.Equal(t, http.StatusConflict, infraerrors.Code(err))
	require.Equal(t, "ORDER_SUBSITE_DRIFT_BLOCKED", infraerrors.Reason(err))

	// Order is persisted as FAILED with explicit failed_reason and audit log.
	reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusFailed, reloaded.Status)
	require.NotNil(t, reloaded.PaidAt)
	require.NotNil(t, reloaded.FailedReason)
	require.True(t, isSubsiteDriftBlockedReason(*reloaded.FailedReason))

	auditCount, err := testCountPaymentAuditLogsByOrder(ctx, client, order.ID, "ORDER_SUBSITE_DRIFT_BLOCKED")
	require.NoError(t, err)
	require.Equal(t, 1, auditCount)

	// Duplicate webhook, manual RetryFulfillment, and background RecoverStuckFulfillments
	// must all refuse/skip re-issuing the forbidden subscription even if user is later rolled back.
	require.Error(t, svc.alreadyProcessed(ctx, reloaded))
	require.Error(t, svc.RetryFulfillment(ctx, order.ID))

	// Make order stale and verify RecoverStuckFulfillments skips it cleanly.
	_, err = client.ExecContext(ctx, `UPDATE payment_orders SET updated_at = $1 WHERE id = $2`, time.Now().Add(-time.Hour).UTC(), order.ID)
	require.NoError(t, err)
	stats, err := svc.RecoverStuckFulfillments(ctx, 5*time.Minute, 3)
	require.NoError(t, err)
	require.Equal(t, 0, stats.Recovered)
	require.Equal(t, 0, stats.Failed)

	// Super-admin refund PrepareRefund succeeds with DeductBalance=false (no subscription was granted).
	plan, earlyRes, err := svc.PrepareRefund(ctx, order.ID, 29, "manual refund for drift-blocked sub", false, true)
	require.NoError(t, err)
	require.Nil(t, earlyRes)
	require.NotNil(t, plan)
	require.False(t, plan.DeductBalance)
	require.Equal(t, payment.DeductionTypeNone, plan.DeductionType)
	require.InDelta(t, 29.0, plan.GatewayAmount, 1e-6)

	// Gateway failure clean rollback with priorRefunded == 0 must restore FAILED (never COMPLETED)
	// and preserve the drift failed_reason.
	require.NoError(t, svc.claimRefundOrderForExecution(ctx, plan))
	res, err := svc.handleGwFail(ctx, plan, infraerrors.InternalServer("GW_ERR", "temporary gateway error"))
	require.NoError(t, err)
	require.NotNil(t, res)
	require.False(t, res.Success)

	afterRollback, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusFailed, afterRollback.Status, "clean rollback must restore FAILED, never COMPLETED")
	require.NotNil(t, afterRollback.FailedReason)
	require.True(t, isSubsiteDriftBlockedReason(*afterRollback.FailedReason))

	// Partial refund 10 -> PARTIALLY_REFUNDED -> second installment 19 with deduct=true must STILL skip deduction.
	partialPlan, earlyRes, err := svc.PrepareRefund(ctx, order.ID, 10, "partial refund 1", false, true)
	require.NoError(t, err)
	require.Nil(t, earlyRes)
	require.False(t, partialPlan.DeductBalance)
	require.Equal(t, payment.DeductionTypeNone, partialPlan.DeductionType)
	require.NoError(t, svc.claimRefundOrderForExecution(ctx, partialPlan))
	_, err = svc.markRefundOk(ctx, partialPlan)
	require.NoError(t, err)

	afterPartial, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPartiallyRefunded, afterPartial.Status)
	require.NotNil(t, afterPartial.FailedReason)
	require.True(t, isSubsiteDriftBlockedReason(*afterPartial.FailedReason))

	secondPlan, earlyRes, err := svc.PrepareRefund(ctx, order.ID, 19, "partial refund 2", false, true)
	require.NoError(t, err)
	require.Nil(t, earlyRes)
	require.NotNil(t, secondPlan)
	require.False(t, secondPlan.DeductBalance, "second installment on drift-blocked order must still skip balance/subscription deduction")
	require.Equal(t, payment.DeductionTypeNone, secondPlan.DeductionType)
	require.InDelta(t, 19.0, secondPlan.GatewayAmount, 1e-6)
}

func TestRecoverStuckFulfillments_DriftBlockedOrdersDoNotStarveRecoveryBatch(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	ensurePaymentAuditOrderActionUniqueIndex(t, ctx, client)

	user, err := client.User.Create().
		SetEmail("recovery-queue@example.com").
		SetPasswordHash("hash").
		SetUsername("recovery-queue").
		Save(ctx)
	require.NoError(t, err)

	// Seed 25 older drift-blocked FAILED orders (> batch limit 20).
	baseTime := time.Now().Add(-2 * time.Hour)
	for i := 0; i < paymentFulfillmentRecoveryBatchLimit+5; i++ {
		_, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:         user.ID,
			UserEmail:      user.Email,
			UserName:       user.Username,
			Amount:         10,
			PayAmount:      10,
			FeeRate:        0,
			RechargeCode:   "PAY-DRIFT-STARVE-" + strconv.Itoa(i),
			OutTradeNo:     "OUT-DRIFT-STARVE-" + strconv.Itoa(i),
			PaymentType:    payment.TypeAlipay,
			PaymentTradeNo: "TRADE-DRIFT-" + strconv.Itoa(i),
			OrderType:      payment.OrderTypeSubscription,
			Status:         OrderStatusFailed,
			PaidAt:         testPtr(baseTime),
			FailedReason:   testPtr(paymentOrderSubsiteDriftSubscriptionPrefix + " blocked"),
			ExpiresAt:      baseTime,
			UpdatedAt:      baseTime.Add(time.Duration(i) * time.Second),
			ClientIP:       "127.0.0.1",
			SrcHost:        "api.example.com",
		})
		require.NoError(t, err)
	}

	// Seed 1 newer normal stuck PAID balance order that MUST be picked up and recovered.
	normalStaleAt := time.Now().Add(-15 * time.Minute)
	normalOrder, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         30,
		PayAmount:      30,
		FeeRate:        0,
		RechargeCode:   "PAY-NORMAL-RECOVER-1",
		OutTradeNo:     "OUT-NORMAL-RECOVER-1",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "TRADE-NORMAL-1",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusPaid,
		PaidAt:         testPtr(normalStaleAt),
		ExpiresAt:      normalStaleAt,
		UpdatedAt:      normalStaleAt,
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	redeemRepo := &paymentFulfillmentRedeemRepo{}
	svc, credited := newPaymentRecoveryTestService(t, client, user.ID, redeemRepo)
	stats, err := svc.RecoverStuckFulfillments(ctx, 5*time.Minute, 3)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Scanned, "drift-blocked orders must be excluded in SQL before LIMIT")
	require.Equal(t, 1, stats.Recovered)
	require.Zero(t, stats.Failed)
	require.InDelta(t, 30.0, *credited, 1e-6)

	reloaded, err := GetPaymentOrderByID(ctx, client, normalOrder.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, reloaded.Status)
}

func TestToPaid_LateRecoveryReattributesSubsiteBalanceOrderAfterRollbackToMainSite(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	ensurePaymentAuditOrderActionUniqueIndex(t, ctx, client)

	// User has been rolled back to main site (subsite_id = NULL).
	user, err := client.User.Create().
		SetEmail("rolledback-user@example.com").
		SetPasswordHash("hash").
		SetUsername("rolledback-user").
		Save(ctx)
	require.NoError(t, err)

	// A cancelled balance order originally created under subsite 88 receives a late webhook.
	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		SubsiteID:      testPtr(int64(88)),
		Amount:         50,
		PayAmount:      50,
		FeeRate:        0,
		RechargeCode:   "PAY-BAL-REATTR-1",
		OutTradeNo:     "OUT-BAL-REATTR-1",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusCancelled,
		ExpiresAt:      time.Now().Add(-time.Hour),
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	redeemRepo := &paymentFulfillmentRedeemRepo{}
	svc, credited := newPaymentRecoveryTestService(t, client, user.ID, redeemRepo)

	err = svc.toPaid(ctx, order, "TRADE-BAL-1", 50, payment.TypeAlipay)
	require.NoError(t, err)
	require.InDelta(t, 50.0, *credited, 1e-6)

	// Order is reattributed to main site (subsite_id = NULL), completed, and audited.
	reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, reloaded.Status)
	require.Nil(t, reloaded.SubsiteID, "reattributed order must no longer carry old subsite_id")

	reattrCount, err := testCountPaymentAuditLogsByOrder(ctx, client, order.ID, "ORDER_SUBSITE_REATTRIBUTED")
	require.NoError(t, err)
	require.Equal(t, 1, reattrCount)
}

func TestRedeemService_SubsiteCodeRejectsWhenLiveUserSubsiteChangedInTx(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)

	// Live DB user has subsite_id = NULL (already rolled back), even though stale userRepo cache still reports 77.
	user, err := client.User.Create().
		SetEmail("redeem-race@example.com").
		SetPasswordHash("hash").
		SetUsername("redeem-race").
		Save(ctx)
	require.NoError(t, err)

	subID := int64(77)
	redeemCode := &RedeemCode{
		ID:        1,
		Code:      "SUBSITE-BONUS-RACE",
		Type:      RedeemTypeBalance,
		Value:     10,
		Status:    StatusUnused,
		SubsiteID: &subID,
	}
	redeemRepo := &paymentOrderLifecycleRedeemRepo{
		codesByCode: map[string]*RedeemCode{
			"SUBSITE-BONUS-RACE": redeemCode,
		},
	}
	staleUserRepo := &mockUserRepo{
		getByIDUser: &User{
			ID:        user.ID,
			Email:     user.Email,
			SubsiteID: &subID,
		},
	}

	svc := NewRedeemService(redeemRepo, staleUserRepo, nil, nil, nil, client, nil, nil)
	_, err = svc.Redeem(ctx, user.ID, "SUBSITE-BONUS-RACE")
	require.ErrorIs(t, err, ErrRedeemCodeSubsiteMismatch)
	require.Empty(t, redeemRepo.useCalls, "redeem code must NOT be consumed when live subsite check fails")
	require.Equal(t, StatusUnused, redeemCode.Status, "redeem code must remain unused")
}

func TestRedeemService_MainSiteCodeRejectsWhenLiveUserMigratedToSubsiteInTx(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)

	// Live DB user has already been migrated to subsite 77, while stale userRepo cache
	// still reports SubsiteID = nil (concurrent race with admin bulk migration).
	subID := int64(77)
	user, err := client.User.Create().
		SetEmail("main-redeem-race@example.com").
		SetPasswordHash("hash").
		SetUsername("main-redeem-race").
		SetSubsiteID(subID).
		Save(ctx)
	require.NoError(t, err)

	redeemCode := &RedeemCode{
		ID:        2,
		Code:      "MAIN-BALANCE-RACE",
		Type:      RedeemTypeBalance,
		Value:     25,
		Status:    StatusUnused,
		SubsiteID: nil,
	}
	redeemRepo := &paymentOrderLifecycleRedeemRepo{
		codesByCode: map[string]*RedeemCode{
			"MAIN-BALANCE-RACE": redeemCode,
		},
	}
	staleUserRepo := &mockUserRepo{
		getByIDUser: &User{
			ID:        user.ID,
			Email:     user.Email,
			SubsiteID: nil,
		},
	}

	svc := NewRedeemService(redeemRepo, staleUserRepo, nil, nil, nil, client, nil, nil)
	_, err = svc.Redeem(ctx, user.ID, "MAIN-BALANCE-RACE")
	require.ErrorIs(t, err, ErrRedeemCodeSubsiteMismatch)
	require.Empty(t, redeemRepo.useCalls, "main-site redeem code must NOT be consumed after live user migrated to subsite")
	require.Equal(t, StatusUnused, redeemCode.Status, "main-site redeem code must remain unused")
}
