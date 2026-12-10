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

func TestToPaid_LateRecoveryBlocksMainSubscriptionAfterSubsiteMigration(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	ensurePaymentAuditOrderActionUniqueIndex(t, ctx, client)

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
		SetOrderType(payment.OrderTypeSubscription).
		SetSubscriptionGroupID(10).
		SetSubscriptionDays(30).
		SetStatus(OrderStatusExpired).
		SetExpiresAt(time.Now().Add(-time.Hour)).
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		Save(ctx)
	require.NoError(t, err)

	svc := &PaymentService{entClient: client}
	err = svc.toPaid(ctx, order, "TRADE-SUB-1", 29, payment.TypeAlipay)
	require.Error(t, err)
	require.Equal(t, http.StatusConflict, infraerrors.Code(err))
	require.Equal(t, "ORDER_SUBSITE_DRIFT_BLOCKED", infraerrors.Reason(err))

	// Order is persisted as FAILED with explicit failed_reason and audit log for manual refund.
	reloaded, err := client.PaymentOrder.Get(ctx, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusFailed, reloaded.Status)
	require.NotNil(t, reloaded.FailedReason)
	require.Contains(t, *reloaded.FailedReason, paymentOrderSubsiteDriftSubscriptionPrefix)

	auditCount, err := client.PaymentAuditLog.Query().
		Where(
			paymentauditlog.OrderIDEQ(strconv.FormatInt(order.ID, 10)),
			paymentauditlog.ActionEQ("ORDER_SUBSITE_DRIFT_BLOCKED"),
		).Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, auditCount)

	// Duplicate webhook hitting alreadyProcessed must stay blocked and never re-trigger fulfillment.
	retryErr := svc.alreadyProcessed(ctx, reloaded)
	require.Error(t, retryErr)
	require.Equal(t, "ORDER_SUBSITE_DRIFT_BLOCKED", infraerrors.Reason(retryErr))
}

func TestToPaid_LateRecoveryBlocksSubsiteOrderAfterUserRollbackToMainSite(t *testing.T) {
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

	// A cancelled order originally created under subsite 88 receives a late webhook.
	order, err := client.PaymentOrder.Create().
		SetUserID(user.ID).
		SetUserEmail(user.Email).
		SetUserName(user.Username).
		SetSubsiteID(88).
		SetAmount(50).
		SetPayAmount(50).
		SetFeeRate(0).
		SetRechargeCode("PAY-BAL-DRIFT-1").
		SetOutTradeNo("OUT-BAL-DRIFT-1").
		SetPaymentType(payment.TypeAlipay).
		SetPaymentTradeNo("").
		SetOrderType(payment.OrderTypeBalance).
		SetStatus(OrderStatusCancelled).
		SetExpiresAt(time.Now().Add(-time.Hour)).
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		Save(ctx)
	require.NoError(t, err)

	svc := &PaymentService{entClient: client}
	err = svc.toPaid(ctx, order, "TRADE-BAL-1", 50, payment.TypeAlipay)
	require.Error(t, err)
	require.Equal(t, http.StatusConflict, infraerrors.Code(err))
	require.Equal(t, "ORDER_SUBSITE_DRIFT_BLOCKED", infraerrors.Reason(err))

	reloaded, err := client.PaymentOrder.Get(ctx, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusFailed, reloaded.Status)
	require.NotNil(t, reloaded.FailedReason)
	require.Contains(t, *reloaded.FailedReason, paymentOrderSubsiteDriftOwnerPrefix)

	auditCount, err := client.PaymentAuditLog.Query().
		Where(
			paymentauditlog.OrderIDEQ(strconv.FormatInt(order.ID, 10)),
			paymentauditlog.ActionEQ("ORDER_SUBSITE_DRIFT_BLOCKED"),
		).Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, auditCount)
}
