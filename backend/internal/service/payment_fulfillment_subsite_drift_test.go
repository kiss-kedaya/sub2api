//go:build unit

package service

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/ent/paymentauditlog"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestToPaid_LateRecoveryBlocksMainSubscriptionAndAllowsAdminRefund(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	ensurePaymentAuditOrderActionUniqueIndex(t, ctx, client)

	// Configure a refund-enabled provider instance so PrepareRefund can proceed.
	inst, err := client.PaymentProviderInstance.Create().
		SetProviderKey(payment.TypeAlipay).
		SetName("Alipay Refundable").
		SetConfig("{}").
		SetSupportedTypes(payment.TypeAlipay).
		SetEnabled(true).
		SetRefundEnabled(true).
		Save(ctx)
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
	order, err := client.PaymentOrder.Create().
		SetUserID(user.ID).
		SetUserEmail(user.Email).
		SetUserName(user.Username).
		SetAmount(29).
		SetPayAmount(29).
		SetFeeRate(0).
		SetRechargeCode("PAY-SUB-DRIFT-1").
		SetOutTradeNo("OUT-SUB-DRIFT-1").
		SetPaymentType(payment.TypeAlipay).
		SetPaymentTradeNo("").
		SetProviderInstanceID(strconv.FormatInt(inst.ID, 10)).
		SetOrderType(payment.OrderTypeSubscription).
		SetSubscriptionGroupID(10).
		SetSubscriptionDays(30).
		SetStatus(OrderStatusExpired).
		SetExpiresAt(time.Now().Add(-time.Hour)).
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		Save(ctx)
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
	reloaded, err := client.PaymentOrder.Get(ctx, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusFailed, reloaded.Status)
	require.NotNil(t, reloaded.PaidAt)
	require.NotNil(t, reloaded.FailedReason)
	require.True(t, isSubsiteDriftBlockedReason(*reloaded.FailedReason))

	auditCount, err := client.PaymentAuditLog.Query().
		Where(
			paymentauditlog.OrderIDEQ(strconv.FormatInt(order.ID, 10)),
			paymentauditlog.ActionEQ("ORDER_SUBSITE_DRIFT_BLOCKED"),
		).Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, auditCount)

	// Duplicate webhook, manual RetryFulfillment, and background RecoverStuckFulfillments
	// must all refuse/skip re-issuing the forbidden subscription even if user is later rolled back.
	require.Error(t, svc.alreadyProcessed(ctx, reloaded))
	require.Error(t, svc.RetryFulfillment(ctx, order.ID))

	// Make order stale and verify RecoverStuckFulfillments skips it cleanly.
	_, err = client.PaymentOrder.UpdateOneID(order.ID).SetUpdatedAt(time.Now().Add(-time.Hour)).Save(ctx)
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
	order, err := client.PaymentOrder.Create().
		SetUserID(user.ID).
		SetUserEmail(user.Email).
		SetUserName(user.Username).
		SetSubsiteID(88).
		SetAmount(50).
		SetPayAmount(50).
		SetFeeRate(0).
		SetRechargeCode("PAY-BAL-REATTR-1").
		SetOutTradeNo("OUT-BAL-REATTR-1").
		SetPaymentType(payment.TypeAlipay).
		SetPaymentTradeNo("").
		SetOrderType(payment.OrderTypeBalance).
		SetStatus(OrderStatusCancelled).
		SetExpiresAt(time.Now().Add(-time.Hour)).
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		Save(ctx)
	require.NoError(t, err)

	redeemRepo := &paymentFulfillmentRedeemRepo{}
	svc, credited := newPaymentRecoveryTestService(t, client, user.ID, redeemRepo)

	err = svc.toPaid(ctx, order, "TRADE-BAL-1", 50, payment.TypeAlipay)
	require.NoError(t, err)
	require.InDelta(t, 50.0, *credited, 1e-6)

	// Order is reattributed to main site (subsite_id = NULL), completed, and audited.
	reloaded, err := client.PaymentOrder.Get(ctx, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, reloaded.Status)
	require.Nil(t, reloaded.SubsiteID, "reattributed order must no longer carry old subsite_id")

	reattrCount, err := client.PaymentAuditLog.Query().
		Where(
			paymentauditlog.OrderIDEQ(strconv.FormatInt(order.ID, 10)),
			paymentauditlog.ActionEQ("ORDER_SUBSITE_REATTRIBUTED"),
		).Count(ctx)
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
