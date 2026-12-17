//go:build unit

package service

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestSubsiteOnlineClawbackRefundCap_BlocksDoubleRefundAcrossAllEntrypoints(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := client.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action)")
	require.NoError(t, err)

	user, err := CreateUserSQL(ctx, client, &User{
		Email:        "online-cap@example.test",
		PasswordHash: "hash",
		Username:     "online-cap-user",
		SubsiteID:    UserPtr[int64](7),
		Balance:      200,
	})
	require.NoError(t, err)

	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:     payment.TypeStripe,
		Name:            "stripe-online-cap",
		Config:          "{}",
		SupportedTypes:  "stripe",
		Enabled:         true,
		AllowUserRefund: true,
		RefundEnabled:   true,
	})
	require.NoError(t, err)

	createOrder := func(code, outTradeNo string, amount float64) *PaymentOrder {
		t.Helper()
		order, createErr := CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:             user.ID,
			UserEmail:          user.Email,
			UserName:           user.Username,
			SubsiteID:          testPtr(int64(7)),
			Amount:             amount,
			PayAmount:          amount,
			FeeRate:            0,
			RechargeCode:       code,
			OutTradeNo:         outTradeNo,
			PaymentType:        payment.TypeStripe,
			PaymentTradeNo:     "pi_" + outTradeNo,
			OrderType:          payment.OrderTypeBalance,
			Status:             OrderStatusCompleted,
			ExpiresAt:          time.Now().Add(time.Hour),
			PaidAt:             testPtr(time.Now()),
			ClientIP:           "127.0.0.1",
			SrcHost:            "sub7.example.test",
			ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
		})
		require.NoError(t, createErr)
		return order
	}

	insertOnlineClawback := func(orderID int64, amount float64) {
		t.Helper()
		_, insErr := client.ExecContext(ctx, `
			INSERT INTO subsite_online_order_clawbacks (
				subsite_id, clawback_id, user_id, source_type, source_id, amount, rebate_reversed
			) VALUES ($1, $2, $3, $4, $5, $6, 0)
		`, int64(7), int64(9001+orderID), user.ID, SubsiteOnlineClawbackSourcePaymentOrder, orderID, amount)
		require.NoError(t, insErr)
	}

	prov := &multiPartialRefundProvider{
		responses: []*payment.RefundResponse{
			{Status: payment.ProviderStatusSuccess, RefundID: "re_cap_ok_1"},
		},
	}
	restore := replacePaymentProviderFactoryForTest(t, prov)
	defer restore()

	svc := &PaymentService{
		entClient:    client,
		userRepo:     &m3AvailableBalanceUserRepo{transactionalBalanceUserRepo: &transactionalBalanceUserRepo{client: client}},
		loadBalancer: &captureLoadBalancer{},
	}

	// 1. Order A ($100) has $60 already clawed back to subsite owner -> remaining gateway-refundable is $40.
	orderA := createOrder("ONLINE-CAP-A", "sub2_online_cap_a", 100)
	insertOnlineClawback(orderA.ID, 60)

	// 1a. End-user RequestRefund (attempts full order remaining $100) MUST fail with white-label-safe REFUND_AMOUNT_EXCEEDS_REMAINING.
	err = svc.RequestRefund(ctx, orderA.ID, user.ID, "want full refund")
	require.Error(t, err)
	require.Equal(t, "REFUND_AMOUNT_EXCEEDS_REMAINING", infraerrors.Reason(err))
	require.NotContains(t, err.Error(), "subsite")

	// 1b. Subsite owner SubmitSubsiteRefundRequest for $50 (> $40 remaining) MUST fail.
	_, err = svc.SubmitSubsiteRefundRequest(ctx, 7, 10, orderA.ID, 50, "over cap", "idem-over-50")
	require.Error(t, err)
	require.Equal(t, "REFUND_AMOUNT_EXCEEDS_REMAINING", infraerrors.Reason(err))

	// 1c. Admin PrepareRefund for $50 (> $40 remaining) MUST fail.
	_, _, err = svc.PrepareRefund(ctx, orderA.ID, 50, "admin over cap", false, false)
	require.Error(t, err)
	require.Equal(t, "REFUND_AMOUNT_EXCEEDED", infraerrors.Reason(err))

	// 1d. Admin PrepareRefund with amount=0 (auto remaining) MUST cap RefundAmount to $40 (NOT $100!).
	planAuto, early, err := svc.PrepareRefund(ctx, orderA.ID, 0, "auto remaining", false, false)
	require.NoError(t, err)
	require.Nil(t, early)
	require.InDelta(t, 40.0, planAuto.RefundAmount, 1e-9)

	// 1e. Subsite owner SubmitSubsiteRefundRequest for exact remaining $40 succeeds!
	subReq, err := svc.SubmitSubsiteRefundRequest(ctx, 7, 10, orderA.ID, 40, "exact remaining", "idem-exact-40")
	require.NoError(t, err)
	require.Equal(t, OrderStatusRefundRequested, subReq.Order.Status)

	// 2. Order B ($100): PrepareRefund succeeds for $80 BEFORE concurrent online clawback inserts $60,
	//    then ExecuteRefund (claimRefundOrderForExecution) MUST reject with 409 REFUND_AMOUNT_EXCEEDS_REMAINING
	//    without ever calling the payment provider (TOCTOU defense)!
	orderB := createOrder("ONLINE-CAP-B", "sub2_online_cap_b", 100)
	planB, earlyB, err := svc.PrepareRefund(ctx, orderB.ID, 80, "before race", false, false)
	require.NoError(t, err)
	require.Nil(t, earlyB)
	require.InDelta(t, 80.0, planB.RefundAmount, 1e-9)

	// Concurrent online clawback lands between PrepareRefund and ExecuteRefund!
	insertOnlineClawback(orderB.ID, 60)

	_, err = svc.ExecuteRefund(ctx, planB)
	require.Error(t, err)
	require.Equal(t, "REFUND_AMOUNT_EXCEEDS_REMAINING", infraerrors.Reason(err))
	require.Empty(t, prov.requests, "payment provider MUST NOT be invoked when concurrent online clawback exhausted cap")

	// 3. Cumulative rebate reversal ratio combines settled online refunds + online clawbacks.
	ratio := cumulativeOrderRebateReversalRatio(ctx, client, orderA.ID, 100, 40)
	require.InDelta(t, 1.0, ratio, 1e-9, "$60 clawed back + $40 refunded on $100 order must yield 100% cumulative rebate reversal ratio")

	ratioPartial := cumulativeOrderRebateReversalRatio(ctx, client, orderA.ID, 100, 15)
	require.InDelta(t, 0.75, ratioPartial, 1e-9, "$60 clawed back + $15 refunded on $100 order must yield 75% cumulative ratio")
}

func TestSubsiteToTenant_WhiteLabelNeverExposesAllowOnlineBalanceClawback(t *testing.T) {
	sub := &Subsite{
		ID:                         12,
		OwnerUserID:                99,
		Status:                     SubsiteStatusActive,
		SiteName:                   "Partner Cloud",
		AllowOnlineBalanceClawback: true,
	}
	tenant := sub.ToTenant("partner.example.test", SubsiteDomainStatusActive)
	raw, err := json.Marshal(tenant)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "allow_online_balance_clawback")
	require.NotContains(t, string(raw), "clawback")
}
