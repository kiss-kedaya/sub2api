//go:build unit

package service

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestRetryFulfillmentRejectsCryptoOrdersForEveryRetryableOrTerminalState(t *testing.T) {
	for _, status := range []string{OrderStatusPaid, OrderStatusFailed, OrderStatusRecharging, OrderStatusCompleted} {
		t.Run(status, func(t *testing.T) {
			ctx := context.Background()
			client := newPaymentConfigServiceTestClient(t)
			order := createCryptoRetryGuardOrder(t, ctx, client, status, payment.TypeCrypto, payment.TypeCrypto, map[string]any{
				"chain": "bsc", "token": "0x" + strings.Repeat("ab", 20), "raw_amount": "1000000",
				"decimals": 6, "block": uint64(100), "log_index": 7,
				"tx":   "0x" + strings.Repeat("cd", 32),
				"from": "0x" + strings.Repeat("ef", 20), "to": "0x" + strings.Repeat("12", 20),
			})
			service := &PaymentService{entClient: client}

			err := service.RetryFulfillment(ctx, order.ID)
			require.Equal(t, "CRYPTO_RETRY_REQUIRES_LEDGER", infraerrors.Reason(err))
			require.Equal(t, http.StatusForbidden, infraerrors.Code(err))

			unchanged, loadErr := GetPaymentOrderByID(ctx, client, order.ID)
			require.NoError(t, loadErr)
			require.Equal(t, status, unchanged.Status, "generic retry must not claim or mutate the order")
			auditCount, auditErr := paymentQueryCount(ctx, client, `SELECT COUNT(*) FROM payment_audit_logs`)
			require.NoError(t, auditErr)
			require.Zero(t, auditCount, "rejected retry must not write a retry audit event")
			rows, rcErr := client.QueryContext(ctx, `SELECT COUNT(*) FROM redeem_codes`)
			require.NoError(t, rcErr)
			require.True(t, rows.Next())
			var redeemCount int
			require.NoError(t, rows.Scan(&redeemCount))
			require.NoError(t, rows.Close())
			require.Zero(t, redeemCount, "rejected retry must not create/consume a credit code")
			reloadedUser, uErr := GetUserByIDSQL(ctx, client, order.UserID)
			require.NoError(t, uErr)
			require.Zero(t, reloadedUser.Balance, "rejected retry must not credit balance")
		})
	}
}

func TestCryptoRetryGuardRecognizesLegacyAndCurrentOrderMarkers(t *testing.T) {
	legacyDepositPayload := map[string]any{
		"chain": "bsc", "token": "0x" + strings.Repeat("ab", 20), "raw_amount": "1000000",
		"decimals": 6, "block": uint64(100), "log_index": float64(7),
		"tx":   "0x" + strings.Repeat("cd", 32),
		"from": "0x" + strings.Repeat("ef", 20), "to": "0x" + strings.Repeat("12", 20),
	}
	tests := []struct {
		name         string
		paymentType  string
		providerKey  string
		providerData map[string]any
		wantCrypto   bool
	}{
		{name: "current explicit type", paymentType: payment.TypeCrypto, providerKey: payment.TypeCrypto, wantCrypto: true},
		{name: "legacy crypto payment type", paymentType: payment.TypeCrypto, providerKey: payment.TypeAlipay, wantCrypto: true},
		{name: "provider column marker", paymentType: payment.TypeAlipay, providerKey: payment.TypeCrypto, wantCrypto: true},
		{name: "provider snapshot marker", paymentType: payment.TypeAlipay, providerKey: payment.TypeAlipay, providerData: map[string]any{"provider_key": payment.TypeCrypto}, wantCrypto: true},
		{name: "legacy chain deposit payload", paymentType: payment.TypeAlipay, providerData: legacyDepositPayload, wantCrypto: true},
		{name: "legacy deposit payload without transfer endpoints", paymentType: payment.TypeAlipay, providerKey: payment.TypeAlipay, providerData: map[string]any{
			"chain": "bsc", "token": "0x" + strings.Repeat("ab", 20),
			"raw_amount": "1000000", "decimals": 6, "block": uint64(100), "log_index": 7,
			"tx": "0x" + strings.Repeat("cd", 32),
		}},
		{name: "legacy deposit payload without block metadata", paymentType: payment.TypeAlipay, providerKey: payment.TypeAlipay, providerData: map[string]any{
			"chain": "bsc", "token": "0x" + strings.Repeat("ab", 20), "raw_amount": "1000000",
			"decimals": 6, "log_index": 7, "tx": "0x" + strings.Repeat("cd", 32),
			"from": "0x" + strings.Repeat("ef", 20), "to": "0x" + strings.Repeat("12", 20),
		}},
		{name: "legacy payload with overflowed integer", paymentType: payment.TypeAlipay, providerKey: payment.TypeAlipay, providerData: map[string]any{
			"chain": "bsc", "token": "0x" + strings.Repeat("ab", 20), "raw_amount": "1000000",
			"decimals": uint64(6), "block": uint64(100), "log_index": float64(18446744073709551616),
			"tx":   "0x" + strings.Repeat("cd", 32),
			"from": "0x" + strings.Repeat("ef", 20), "to": "0x" + strings.Repeat("12", 20),
		}},
		{name: "legacy payload tied to another trade number", paymentType: payment.TypeAlipay, providerKey: payment.TypeAlipay, providerData: legacyDepositPayload},
		{name: "ordinary RPC transaction payload", paymentType: payment.TypeAlipay, providerKey: payment.TypeAlipay, providerData: map[string]any{
			"provider_key": payment.TypeAlipay, "currency": "USD", "request_id": "req-123", "trade_no": "trade-456",
		}},
		{name: "ordinary payload with partial chain metadata", paymentType: payment.TypeAlipay, providerData: map[string]any{"chain": "bsc", "tx": "0xtxhash", "request_id": "req-123"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			order := &PaymentOrder{
				PaymentType:      test.paymentType,
				OrderType:        payment.OrderTypeBalance,
				ProviderKey:      &test.providerKey,
				ProviderSnapshot: test.providerData,
			}
			if test.name == "legacy chain deposit payload" {
				order.PaymentTradeNo = mustType[string](t, legacyDepositPayload["tx"])
			}
			if test.providerKey == "" {
				order.ProviderKey = nil
			}
			if test.name == "legacy payload tied to another trade number" {
				order.PaymentTradeNo = "ordinary-rpc-trade"
			}
			require.Equal(t, test.wantCrypto, isCryptoDepositOrder(order))
		})
	}
}

func TestRetryFulfillmentKeepsNonCryptoOrderBehavior(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	completedOrder := createCryptoRetryGuardOrder(t, ctx, client, OrderStatusCompleted, payment.TypeAlipay, payment.TypeAlipay, map[string]any{
		"provider_key": payment.TypeAlipay, "schema_version": 2, "currency": "USD", "trade_no": "legacy-rpc-trade",
	})
	service := &PaymentService{entClient: client}

	err := service.RetryFulfillment(ctx, completedOrder.ID)
	require.Equal(t, "INVALID_STATUS", infraerrors.Reason(err), "ordinary completed payments retain the existing completion guard")
	require.NotEqual(t, "CRYPTO_RETRY_REQUIRES_LEDGER", infraerrors.Reason(err))
	reloaded, loadErr := GetPaymentOrderByID(ctx, client, completedOrder.ID)
	require.NoError(t, loadErr)
	require.Equal(t, OrderStatusCompleted, reloaded.Status)

	ensurePaymentAuditOrderActionUniqueIndex(t, ctx, client)
	failedOrder := createCryptoRetryGuardOrder(t, ctx, client, OrderStatusFailed, payment.TypeAlipay, payment.TypeAlipay, map[string]any{
		"provider_key": payment.TypeAlipay, "schema_version": 2, "currency": "USD", "trade_no": "legacy-rpc-failed-trade",
	})
	var credited float64
	userRepo := &mockUserRepo{getByIDUser: &User{ID: failedOrder.UserID}}
	userRepo.updateBalanceFn = func(_ context.Context, userID int64, amount float64) error {
		require.Equal(t, failedOrder.UserID, userID)
		credited += amount
		return nil
	}
	redeemRepo := &paymentFulfillmentRedeemRepo{}
	cache := &paymentFulfillmentRedeemCacheStub{}
	redeemService := NewRedeemService(redeemRepo, userRepo, nil, cache, nil, client, nil, nil)
	service = &PaymentService{entClient: client, redeemService: redeemService, userRepo: userRepo}

	require.NoError(t, service.RetryFulfillment(ctx, failedOrder.ID))
	require.Equal(t, failedOrder.Amount, credited, "ordinary FAILED checkout retries still follow the existing fulfillment path")
	completed, loadErr := GetPaymentOrderByID(ctx, client, failedOrder.ID)
	require.NoError(t, loadErr)
	require.Equal(t, OrderStatusCompleted, completed.Status)
	require.Equal(t, 1, redeemRepo.createCalls)
}

func TestCryptoOrderStillUsesInternalBalanceFulfillmentForLedgerRecovery(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	ensurePaymentAuditOrderActionUniqueIndex(t, ctx, client)
	order := createCryptoRetryGuardOrder(t, ctx, client, OrderStatusPaid, payment.TypeCrypto, payment.TypeCrypto, nil)

	var credited float64
	userRepo := &mockUserRepo{getByIDUser: &User{ID: order.UserID}}
	userRepo.updateBalanceFn = func(_ context.Context, userID int64, amount float64) error {
		require.Equal(t, order.UserID, userID)
		credited += amount
		return nil
	}
	redeemRepo := &paymentFulfillmentRedeemRepo{}
	redeemService := NewRedeemService(redeemRepo, userRepo, nil, nil, nil, client, nil, nil)
	service := &PaymentService{entClient: client, redeemService: redeemService, userRepo: userRepo}

	require.NoError(t, service.ExecuteBalanceFulfillment(ctx, order.ID))
	require.Equal(t, order.Amount, credited)
	require.Equal(t, 1, redeemRepo.createCalls)
	reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, reloaded.Status)
}

var cryptoRetryGuardSequence atomic.Uint64

func createCryptoRetryGuardOrder(
	t *testing.T, ctx context.Context, client *dbent.Client, status, paymentType, providerKey string, snapshot map[string]any,
) *PaymentOrder {
	t.Helper()
	sequence := strconv.FormatUint(cryptoRetryGuardSequence.Add(1), 10)
	user, err := CreateUserSQL(ctx, client, &User{Email: "retry-guard-" + sequence + "@example.invalid", PasswordHash: "test-only", Username: "retry-guard-user"})
	require.NoError(t, err)

	reqOrder := &PaymentOrder{
		UserID:           user.ID,
		UserEmail:        user.Email,
		UserName:         user.Username,
		Amount:           10,
		PayAmount:        10,
		FeeRate:          0,
		RechargeCode:     "retry-guard-" + sequence,
		OutTradeNo:       "retry-guard-" + sequence,
		PaymentType:      paymentType,
		PaymentTradeNo:   "test-trade",
		OrderType:        payment.OrderTypeBalance,
		Status:           status,
		PaidAt:           testPtr(time.Now().Add(-time.Minute)),
		ExpiresAt:        time.Now().Add(time.Hour),
		ClientIP:         "crypto-test",
		SrcHost:          "crypto-test",
		ProviderSnapshot: snapshot,
	}
	if providerKey != "" {
		reqOrder.ProviderKey = testPtr(providerKey)
	}
	order, err := CreatePaymentOrder(ctx, client, reqOrder)
	require.NoError(t, err)
	return order
}
