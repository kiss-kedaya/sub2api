//go:build unit

package service

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"strconv"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/stretchr/testify/require"
)

const webhookProviderTestEncryptionKey = "0123456789abcdef0123456789abcdef"

type webhookProviderTestDouble struct {
	key   string
	types []payment.PaymentType
}

func (p webhookProviderTestDouble) Name() string                          { return p.key }
func (p webhookProviderTestDouble) ProviderKey() string                   { return p.key }
func (p webhookProviderTestDouble) SupportedTypes() []payment.PaymentType { return p.types }
func (p webhookProviderTestDouble) CreatePayment(context.Context, payment.CreatePaymentRequest) (*payment.CreatePaymentResponse, error) {
	panic("unexpected call")
}
func (p webhookProviderTestDouble) QueryOrder(context.Context, string) (*payment.QueryOrderResponse, error) {
	panic("unexpected call")
}
func (p webhookProviderTestDouble) VerifyNotification(context.Context, string, map[string]string) (*payment.PaymentNotification, error) {
	panic("unexpected call")
}
func (p webhookProviderTestDouble) Refund(context.Context, payment.RefundRequest) (*payment.RefundResponse, error) {
	panic("unexpected call")
}

func encryptWebhookProviderConfig(t *testing.T, config map[string]string) string {
	t.Helper()

	data, err := json.Marshal(config)
	require.NoError(t, err)

	encrypted, err := payment.Encrypt(string(data), []byte(webhookProviderTestEncryptionKey))
	require.NoError(t, err)
	return encrypted
}

func newWebhookProviderTestLoadBalancer(client *dbent.Client) payment.LoadBalancer {
	return payment.NewDefaultLoadBalancer(client, []byte(webhookProviderTestEncryptionKey))
}

func encryptValidWebhookWxpayConfig(t *testing.T, suffix string) string {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	privDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)

	return encryptWebhookProviderConfig(t, map[string]string{
		"appId":       "wx-app-" + suffix,
		"mchId":       "mch-" + suffix,
		"privateKey":  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER})),
		"apiV3Key":    webhookProviderTestEncryptionKey,
		"publicKey":   string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})),
		"publicKeyId": "public-key-id-" + suffix,
		"certSerial":  "cert-serial-" + suffix,
	})
}

func TestGetOrderProviderInstanceResolvesUniqueLegacyProviderKey(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeStripe,
		Name:           "stripe-a",
		Config:         encryptWebhookProviderConfig(t, map[string]string{"secretKey": "sk_test_legacy_provider_key"}),
		SupportedTypes: "stripe",
		Enabled:        true,
	})
	require.NoError(t, err)

	providerKey := payment.TypeStripe
	order := &PaymentOrder{
		PaymentType: payment.TypeStripe,
		ProviderKey: &providerKey,
	}

	svc := &PaymentService{
		entClient:    client,
		loadBalancer: newWebhookProviderTestLoadBalancer(client),
	}

	got, err := svc.getOrderProviderInstance(ctx, order)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, inst.ID, got.ID)
}

func TestGetOrderProviderInstanceResolvesUniqueLegacyPaymentType(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeWxpay,
		Name:           "wxpay-a",
		Config:         "{}",
		SupportedTypes: "wxpay",
		Enabled:        true,
	})
	require.NoError(t, err)

	order := &PaymentOrder{
		PaymentType: payment.TypeWxpayDirect,
	}

	svc := &PaymentService{
		entClient:    client,
		loadBalancer: newWebhookProviderTestLoadBalancer(client),
	}

	got, err := svc.getOrderProviderInstance(ctx, order)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, inst.ID, got.ID)
}

func TestGetOrderProviderInstanceLeavesAmbiguousLegacyOrderUnresolved(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeEasyPay,
		Name:           "easypay-a",
		Config:         "{}",
		SupportedTypes: "wxpay",
		Enabled:        true,
	})
	require.NoError(t, err)
	_, err = CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeWxpay,
		Name:           "wxpay-a",
		Config:         "{}",
		SupportedTypes: "wxpay",
		Enabled:        true,
	})
	require.NoError(t, err)

	order := &PaymentOrder{
		PaymentType: payment.TypeWxpay,
	}

	svc := &PaymentService{
		entClient:    client,
		loadBalancer: newWebhookProviderTestLoadBalancer(client),
	}

	got, err := svc.getOrderProviderInstance(ctx, order)
	require.NoError(t, err)
	require.Nil(t, got)
}

func TestGetOrderProviderInstanceLeavesLegacyProviderKeyUnresolvedWhenHistoricalInstancesConflict(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeStripe,
		Name:           "stripe-disabled-legacy",
		Config:         "{}",
		SupportedTypes: "stripe",
		Enabled:        false,
	})
	require.NoError(t, err)
	_, err = CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeStripe,
		Name:           "stripe-enabled-current",
		Config:         "{}",
		SupportedTypes: "stripe",
		Enabled:        true,
	})
	require.NoError(t, err)

	providerKey := payment.TypeStripe
	order := &PaymentOrder{
		PaymentType: payment.TypeStripe,
		ProviderKey: &providerKey,
	}

	svc := &PaymentService{
		entClient:    client,
		loadBalancer: newWebhookProviderTestLoadBalancer(client),
	}

	got, err := svc.getOrderProviderInstance(ctx, order)
	require.NoError(t, err)
	require.Nil(t, got)
}

func TestGetOrderProviderInstanceLeavesProviderKeyMatchUnresolvedWhenTypeNotSupported(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeWxpay,
		Name:           "wxpay-only",
		Config:         "{}",
		SupportedTypes: "wxpay",
		Enabled:        true,
	})
	require.NoError(t, err)

	providerKey := payment.TypeWxpay
	order := &PaymentOrder{
		PaymentType: payment.TypeAlipayDirect,
		ProviderKey: &providerKey,
	}

	svc := &PaymentService{
		entClient:    client,
		loadBalancer: newWebhookProviderTestLoadBalancer(client),
	}

	got, err := svc.getOrderProviderInstance(ctx, order)
	require.NoError(t, err)
	require.Nil(t, got)
}

func TestGetOrderProviderInstanceUsesProviderSnapshotWhenPinnedColumnMissing(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeStripe,
		Name:           "stripe-snapshot",
		Config:         encryptWebhookProviderConfig(t, map[string]string{"secretKey": "sk_snapshot"}),
		SupportedTypes: "stripe",
		Enabled:        true,
	})
	require.NoError(t, err)

	order := &PaymentOrder{
		ID:          42,
		PaymentType: payment.TypeStripe,
		ProviderSnapshot: map[string]any{
			"schema_version":       1,
			"provider_instance_id": strconv.FormatInt(inst.ID, 10),
			"provider_key":         payment.TypeStripe,
		},
	}

	svc := &PaymentService{
		entClient:    client,
		loadBalancer: newWebhookProviderTestLoadBalancer(client),
	}

	got, err := svc.getOrderProviderInstance(ctx, order)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, inst.ID, got.ID)
}

func TestGetOrderProviderInstanceRejectsMissingSnapshotInstanceWithoutLegacyFallback(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeStripe,
		Name:           "stripe-legacy-fallback",
		Config:         encryptWebhookProviderConfig(t, map[string]string{"secretKey": "sk_legacy"}),
		SupportedTypes: "stripe",
		Enabled:        true,
	})
	require.NoError(t, err)

	order := &PaymentOrder{
		ID:          43,
		PaymentType: payment.TypeStripe,
		ProviderSnapshot: map[string]any{
			"schema_version":       1,
			"provider_instance_id": "999999",
			"provider_key":         payment.TypeStripe,
		},
	}

	svc := &PaymentService{
		entClient:    client,
		loadBalancer: newWebhookProviderTestLoadBalancer(client),
	}

	got, err := svc.getOrderProviderInstance(ctx, order)
	require.Nil(t, got)
	require.Error(t, err)
	require.Contains(t, err.Error(), "provider snapshot instance 999999 is missing")
}

func TestGetWebhookProviderRejectsAmbiguousRegistryFallback(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	wxpayConfigA := encryptValidWebhookWxpayConfig(t, "a")
	wxpayConfigB := encryptValidWebhookWxpayConfig(t, "b")
	_, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeWxpay,
		Name:           "wxpay-a",
		Config:         wxpayConfigA,
		SupportedTypes: "wxpay",
		Enabled:        true,
	})
	require.NoError(t, err)
	_, err = CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeWxpay,
		Name:           "wxpay-b",
		Config:         wxpayConfigB,
		SupportedTypes: "wxpay",
		Enabled:        true,
	})
	require.NoError(t, err)

	svc := &PaymentService{
		entClient:       client,
		loadBalancer:    newWebhookProviderTestLoadBalancer(client),
		registry:        payment.NewRegistry(),
		providersLoaded: true,
	}

	providers, err := svc.GetWebhookProviders(ctx, payment.TypeWxpay, "")
	require.NoError(t, err)
	require.Len(t, providers, 2)
}

func TestGetWebhookProvidersRejectAmbiguousFallbackForNonWxpay(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeAlipay,
		Name:           "alipay-a",
		Config:         "{}",
		SupportedTypes: "alipay",
		Enabled:        true,
	})
	require.NoError(t, err)
	_, err = CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeAlipay,
		Name:           "alipay-b",
		Config:         "{}",
		SupportedTypes: "alipay",
		Enabled:        true,
	})
	require.NoError(t, err)

	svc := &PaymentService{
		entClient:       client,
		registry:        payment.NewRegistry(),
		providersLoaded: true,
	}

	_, err = svc.GetWebhookProviders(ctx, payment.TypeAlipay, "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "ambiguous")
}

func TestGetWebhookProviderAllowsSingleInstanceRegistryFallback(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeStripe,
		Name:           "stripe-a",
		Config:         "{}",
		SupportedTypes: "stripe",
		Enabled:        true,
	})
	require.NoError(t, err)

	registry := payment.NewRegistry()
	registry.Register(webhookProviderTestDouble{
		key:   payment.TypeStripe,
		types: []payment.PaymentType{payment.TypeStripe},
	})

	svc := &PaymentService{
		entClient:       client,
		registry:        registry,
		providersLoaded: true,
	}

	providers, err := svc.GetWebhookProviders(ctx, payment.TypeStripe, "")
	require.NoError(t, err)
	require.Len(t, providers, 1)
	prov := providers[0]
	require.Equal(t, payment.TypeStripe, prov.ProviderKey())
}

func TestGetWebhookProviderRejectsRegistryFallbackForPinnedOrder(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	user, err := client.User.Create().
		SetEmail("webhook@example.com").
		SetPasswordHash("hash").
		SetUsername("webhook").
		Save(ctx)
	require.NoError(t, err)

	pinnedInstanceID := "999"
	_, err = CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:             user.ID,
		UserEmail:          user.Email,
		UserName:           user.Username,
		Amount:             88,
		PayAmount:          88,
		FeeRate:            0,
		RechargeCode:       "TEST-RECHARGE",
		OutTradeNo:         "sub2_test_pinned_order",
		PaymentType:        payment.TypeWxpay,
		PaymentTradeNo:     "",
		OrderType:          payment.OrderTypeBalance,
		Status:             OrderStatusPending,
		ExpiresAt:          time.Now().Add(time.Hour),
		ClientIP:           "127.0.0.1",
		SrcHost:            "api.example.com",
		ProviderInstanceID: testPtr(pinnedInstanceID),
	})
	require.NoError(t, err)

	registry := payment.NewRegistry()
	registry.Register(webhookProviderTestDouble{
		key:   payment.TypeWxpay,
		types: []payment.PaymentType{payment.TypeWxpay},
	})

	svc := &PaymentService{
		entClient:       client,
		registry:        registry,
		providersLoaded: true,
	}

	_, err = svc.GetWebhookProviders(ctx, payment.TypeWxpay, "sub2_test_pinned_order")
	require.Error(t, err)
	require.Contains(t, err.Error(), "provider instance")
}

func TestGetWebhookProviderUsesProviderSnapshotBeforeWxpayFallback(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	user, err := client.User.Create().
		SetEmail("snapshot-webhook@example.com").
		SetPasswordHash("hash").
		SetUsername("snapshot-webhook").
		Save(ctx)
	require.NoError(t, err)

	wxpayConfigA := encryptValidWebhookWxpayConfig(t, "snapshot-a")
	wxpayConfigB := encryptValidWebhookWxpayConfig(t, "snapshot-b")
	instA, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeWxpay,
		Name:           "wxpay-snapshot-a",
		Config:         wxpayConfigA,
		SupportedTypes: "wxpay",
		Enabled:        true,
	})
	require.NoError(t, err)
	_, err = CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeWxpay,
		Name:           "wxpay-snapshot-b",
		Config:         wxpayConfigB,
		SupportedTypes: "wxpay",
		Enabled:        true,
	})
	require.NoError(t, err)

	_, err = CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         66,
		PayAmount:      66,
		FeeRate:        0,
		RechargeCode:   "SNAPSHOT-WEBHOOK",
		OutTradeNo:     "sub2_test_snapshot_webhook_order",
		PaymentType:    payment.TypeWxpay,
		PaymentTradeNo: "",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusPending,
		ExpiresAt:      time.Now().Add(time.Hour),
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
		ProviderSnapshot: map[string]any{
			"schema_version":       1,
			"provider_instance_id": strconv.FormatInt(instA.ID, 10),
			"provider_key":         payment.TypeWxpay,
			"payment_mode":         "native",
		},
	})
	require.NoError(t, err)

	svc := &PaymentService{
		entClient:       client,
		loadBalancer:    newWebhookProviderTestLoadBalancer(client),
		registry:        payment.NewRegistry(),
		providersLoaded: true,
	}

	providers, err := svc.GetWebhookProviders(ctx, payment.TypeWxpay, "sub2_test_snapshot_webhook_order")
	require.NoError(t, err)
	require.Len(t, providers, 1)
	require.Equal(t, payment.TypeWxpay, providers[0].ProviderKey())
}
