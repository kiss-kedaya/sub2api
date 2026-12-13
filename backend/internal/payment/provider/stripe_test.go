//go:build unit

package provider

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/stretchr/testify/require"
	stripe "github.com/stripe/stripe-go/v85"
)

type stripeRefundBackend struct {
	params []*stripe.RefundCreateParams
}

func (b *stripeRefundBackend) Call(_ string, _ string, _ string, params stripe.ParamsContainer, v stripe.LastResponseSetter) error {
	p, ok := params.(*stripe.RefundCreateParams)
	if !ok {
		return fmt.Errorf("unexpected params type %T", params)
	}
	b.params = append(b.params, p)
	refund, ok := v.(*stripe.Refund)
	if !ok {
		return fmt.Errorf("unexpected response type %T", v)
	}
	refund.ID = "re_123"
	refund.Status = stripe.RefundStatusSucceeded
	return nil
}

func (*stripeRefundBackend) CallStreaming(string, string, string, stripe.ParamsContainer, stripe.StreamingLastResponseSetter) error {
	return nil
}

func (*stripeRefundBackend) CallRaw(string, string, string, []byte, *stripe.Params, stripe.LastResponseSetter) error {
	return nil
}

func (*stripeRefundBackend) CallMultipart(string, string, string, string, *bytes.Buffer, *stripe.Params, stripe.LastResponseSetter) error {
	return nil
}

func (*stripeRefundBackend) SetMaxNetworkRetries(int64) {}

func TestStripeRefundUsesStableAmountSpecificIdempotencyKey(t *testing.T) {
	backend := &stripeRefundBackend{}
	client := stripe.NewClient("sk_test", stripe.WithBackends(&stripe.Backends{API: backend}))
	provider := &Stripe{
		config:      map[string]string{"currency": "CNY"},
		initialized: true,
		sc:          client,
	}

	refund := func(amount string) {
		_, err := provider.Refund(context.Background(), payment.RefundRequest{
			TradeNo: "pi_123",
			OrderID: "sub2_order_456",
			Amount:  amount,
		})
		require.NoError(t, err)
	}

	refund("12.34")
	refund("12.34")
	refund("12.35")

	require.Len(t, backend.params, 3)
	require.Equal(t, int64(1234), *backend.params[0].Amount)
	require.Equal(t, "re-sub2_order_456-1234", *backend.params[0].IdempotencyKey)
	require.Equal(t, backend.params[0].IdempotencyKey, backend.params[1].IdempotencyKey)
	require.Equal(t, int64(1235), *backend.params[2].Amount)
	require.Equal(t, "re-sub2_order_456-1235", *backend.params[2].IdempotencyKey)
	require.NotEqual(t, *backend.params[0].IdempotencyKey, *backend.params[2].IdempotencyKey)
}

func TestStripeRefundUsesCustomInstallmentIdempotencyKey(t *testing.T) {
	backend := &stripeRefundBackend{}
	client := stripe.NewClient("sk_test", stripe.WithBackends(&stripe.Backends{API: backend}))
	provider := &Stripe{
		config:      map[string]string{"currency": "CNY"},
		initialized: true,
		sc:          client,
	}

	// Same amount (50.00) with distinct persisted installment keys -> distinct Stripe idempotency keys.
	_, err := provider.Refund(context.Background(), payment.RefundRequest{
		TradeNo:        "pi_789",
		OrderID:        "sub2_order_789",
		Amount:         "50.00",
		IdempotencyKey: "rf-789-inst1",
	})
	require.NoError(t, err)
	// Retry of installment 1 -> identical Stripe idempotency key.
	_, err = provider.Refund(context.Background(), payment.RefundRequest{
		TradeNo:        "pi_789",
		OrderID:        "sub2_order_789",
		Amount:         "50.00",
		IdempotencyKey: "rf-789-inst1",
	})
	require.NoError(t, err)
	// Second 50.00 installment -> new Stripe idempotency key.
	_, err = provider.Refund(context.Background(), payment.RefundRequest{
		TradeNo:        "pi_789",
		OrderID:        "sub2_order_789",
		Amount:         "50.00",
		IdempotencyKey: "rf-789-inst2",
	})
	require.NoError(t, err)

	require.Len(t, backend.params, 3)
	require.Equal(t, "re-rf-789-inst1", *backend.params[0].IdempotencyKey)
	require.Equal(t, *backend.params[0].IdempotencyKey, *backend.params[1].IdempotencyKey)
	require.Equal(t, "re-rf-789-inst2", *backend.params[2].IdempotencyKey)
	require.NotEqual(t, *backend.params[0].IdempotencyKey, *backend.params[2].IdempotencyKey)
}

type stripeRefundStatusBackend struct {
	stripeRefundBackend
	status stripe.RefundStatus
}

func (b *stripeRefundStatusBackend) Call(method, path, key string, params stripe.ParamsContainer, v stripe.LastResponseSetter) error {
	p, ok := params.(*stripe.RefundCreateParams)
	if !ok {
		return fmt.Errorf("unexpected params type %T", params)
	}
	b.params = append(b.params, p)
	refund, ok := v.(*stripe.Refund)
	if !ok {
		return fmt.Errorf("unexpected response type %T", v)
	}
	refund.ID = "re_status"
	refund.Status = b.status
	return nil
}

func TestStripeRefundMapsProviderStatus(t *testing.T) {
	cases := []struct {
		name   string
		status stripe.RefundStatus
		want   string
	}{
		{name: "succeeded", status: stripe.RefundStatusSucceeded, want: payment.ProviderStatusSuccess},
		{name: "pending", status: stripe.RefundStatusPending, want: payment.ProviderStatusPending},
		{name: "failed", status: stripe.RefundStatusFailed, want: payment.ProviderStatusFailed},
		{name: "canceled", status: stripe.RefundStatusCanceled, want: payment.ProviderStatusFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := &stripeRefundStatusBackend{status: tc.status}
			client := stripe.NewClient("sk_test", stripe.WithBackends(&stripe.Backends{API: backend}))
			provider := &Stripe{
				config:      map[string]string{"currency": "CNY"},
				initialized: true,
				sc:          client,
			}
			resp, err := provider.Refund(context.Background(), payment.RefundRequest{
				TradeNo:        "pi_999",
				OrderID:        "sub2_ord_999",
				Amount:         "10.00",
				IdempotencyKey: "rf-" + tc.name,
			})
			require.NoError(t, err)
			require.Equal(t, tc.want, resp.Status)
		})
	}
}
