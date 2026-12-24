//go:build unit

package service

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"strconv"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateProviderRequest(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		providerKey    string
		providerName   string
		supportedTypes string
		wantErr        bool
		errContains    string
	}{
		{
			name:           "valid easypay with types",
			providerKey:    "easypay",
			providerName:   "MyProvider",
			supportedTypes: "alipay,wxpay",
			wantErr:        false,
		},
		{
			name:           "valid stripe with empty types",
			providerKey:    "stripe",
			providerName:   "Stripe Provider",
			supportedTypes: "",
			wantErr:        false,
		},
		{
			name:           "valid airwallex provider",
			providerKey:    payment.TypeAirwallex,
			providerName:   "Airwallex Provider",
			supportedTypes: payment.TypeAirwallex,
			wantErr:        false,
		},
		{
			name:           "valid alipay provider",
			providerKey:    "alipay",
			providerName:   "Alipay Direct",
			supportedTypes: "alipay",
			wantErr:        false,
		},
		{
			name:           "valid wxpay provider",
			providerKey:    "wxpay",
			providerName:   "WeChat Pay",
			supportedTypes: "wxpay",
			wantErr:        false,
		},
		{
			name:           "invalid provider key",
			providerKey:    "invalid",
			providerName:   "Name",
			supportedTypes: "alipay",
			wantErr:        true,
			errContains:    "invalid provider key",
		},
		{
			name:           "empty name",
			providerKey:    "easypay",
			providerName:   "",
			supportedTypes: "alipay",
			wantErr:        true,
			errContains:    "provider name is required",
		},
		{
			name:           "whitespace-only name",
			providerKey:    "easypay",
			providerName:   "  ",
			supportedTypes: "alipay",
			wantErr:        true,
			errContains:    "provider name is required",
		},
		{
			name:           "tab-only name",
			providerKey:    "easypay",
			providerName:   "\t",
			supportedTypes: "alipay",
			wantErr:        true,
			errContains:    "provider name is required",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := validateProviderRequest(tc.providerKey, tc.providerName, tc.supportedTypes)
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.errContains)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestValidateEasyPayCustomMethods(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		config         map[string]string
		supportedTypes string
		wantErr        string
	}{
		{
			name:           "valid custom methods",
			config:         map[string]string{"customMethods": `[{"type":"ldc","upstreamType":"epay","displayName":"LDC"}]`},
			supportedTypes: "alipay,wxpay,ldc",
		},
		{
			name:           "upstream type allows periods",
			config:         map[string]string{"customMethods": `[{"type":"usdt_trc20","upstreamType":"usdt.trc20"}]`},
			supportedTypes: "alipay,wxpay,usdt_trc20",
		},
		{
			name:           "custom type still rejects periods",
			config:         map[string]string{"customMethods": `[{"type":"usdt.trc20","upstreamType":"usdt.trc20"}]`},
			supportedTypes: "alipay,wxpay,usdt.trc20",
			wantErr:        "customMethods type may only contain lowercase letters",
		},
		{
			name:           "upstream type still rejects slashes",
			config:         map[string]string{"customMethods": `[{"type":"usdt_trc20","upstreamType":"usdt/trc20"}]`},
			supportedTypes: "alipay,wxpay,usdt_trc20",
			wantErr:        "customMethods upstreamType may only contain lowercase letters",
		},
		{
			name:           "malformed custom methods json",
			config:         map[string]string{"customMethods": `not-json`},
			supportedTypes: "alipay,wxpay,ldc",
			wantErr:        "customMethods must be a JSON array",
		},
		{
			name:           "missing upstream type",
			config:         map[string]string{"customMethods": `[{"type":"ldc","displayName":"LDC"}]`},
			supportedTypes: "alipay,wxpay,ldc",
			wantErr:        "customMethods upstreamType is required",
		},
		{
			name:           "duplicate custom type",
			config:         map[string]string{"customMethods": `[{"type":"ldc","upstreamType":"epay"},{"type":"ldc","upstreamType":"epay2"}]`},
			supportedTypes: "alipay,wxpay,ldc",
			wantErr:        "duplicate customMethods type",
		},
		{
			name:           "custom type must already be lowercase",
			config:         map[string]string{"customMethods": `[{"type":"LDC","upstreamType":"epay"}]`},
			supportedTypes: "alipay,wxpay,ldc",
			wantErr:        "customMethods type may only contain lowercase letters",
		},
		{
			name:           "upstream type must already be lowercase",
			config:         map[string]string{"customMethods": `[{"type":"ldc","upstreamType":"ALIPAY"}]`},
			supportedTypes: "alipay,wxpay,ldc",
			wantErr:        "customMethods upstreamType may only contain lowercase letters",
		},
		{
			name:           "custom type uses alipay prefix",
			config:         map[string]string{"customMethods": `[{"type":"alipay_hk","upstreamType":"hkpay"}]`},
			supportedTypes: "alipay,wxpay,alipay_hk",
			wantErr:        "customMethods type cannot start with alipay or wxpay",
		},
		{
			name:           "custom type uses wxpay prefix",
			config:         map[string]string{"customMethods": `[{"type":"wxpay_usdt","upstreamType":"usdt"}]`},
			supportedTypes: "alipay,wxpay,wxpay_usdt",
			wantErr:        "customMethods type cannot start with alipay or wxpay",
		},
		{
			name:           "supported custom type missing mapping",
			config:         map[string]string{"customMethods": `[{"type":"ldc","upstreamType":"epay"}]`},
			supportedTypes: "alipay,wxpay,ldc,usdt_trc20",
			wantErr:        "supported EasyPay custom type usdt_trc20 has no customMethods mapping",
		},
		{
			name:           "supported custom type must already be lowercase",
			config:         map[string]string{"customMethods": `[{"type":"ldc","upstreamType":"epay"}]`},
			supportedTypes: "alipay,wxpay,LDC",
			wantErr:        "supported EasyPay custom type LDC may only contain lowercase letters",
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := validateEasyPayCustomMethods(tc.config, tc.supportedTypes)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestIsSensitiveProviderConfigField(t *testing.T) {
	t.Parallel()

	tests := []struct {
		providerKey string
		field       string
		wantSen     bool
	}{
		// Stripe: publishableKey is public, only secretKey/webhookSecret are secrets
		{"stripe", "secretKey", true},
		{"stripe", "webhookSecret", true},
		{"stripe", "SecretKey", true}, // case-insensitive
		{"stripe", "publishableKey", false},
		{"stripe", "currency", false},
		{"stripe", "appId", false},

		// Alipay
		{"alipay", "privateKey", true},
		{"alipay", "publicKey", true},
		{"alipay", "alipayPublicKey", true},
		{"alipay", "appId", false},
		{"alipay", "notifyUrl", false},

		// Wxpay
		{"wxpay", "privateKey", true},
		{"wxpay", "apiV3Key", true},
		{"wxpay", "publicKey", true},
		{"wxpay", "publicKeyId", false},
		{"wxpay", "certSerial", false},
		{"wxpay", "mchId", false},

		// EasyPay
		{"easypay", "pkey", true},
		{"easypay", "pid", false},
		{"easypay", "apiBase", false},

		// Airwallex
		{payment.TypeAirwallex, "apiKey", true},
		{payment.TypeAirwallex, "webhookSecret", true},
		{payment.TypeAirwallex, "clientId", false},
		{payment.TypeAirwallex, "apiBase", false},
		{payment.TypeAirwallex, "accountId", false},
		{payment.TypeAirwallex, "currency", false},

		// Unknown provider: never sensitive
		{"unknown", "secretKey", false},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.providerKey+"/"+tc.field, func(t *testing.T) {
			t.Parallel()

			got := isSensitiveProviderConfigField(tc.providerKey, tc.field)
			assert.Equal(t, tc.wantSen, got, "isSensitiveProviderConfigField(%q, %q)", tc.providerKey, tc.field)
		})
	}
}

func TestJoinTypes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input []string
		want  string
	}{
		{
			name:  "multiple types",
			input: []string{"alipay", "wxpay"},
			want:  "alipay,wxpay",
		},
		{
			name:  "single type",
			input: []string{"stripe"},
			want:  "stripe",
		},
		{
			name:  "empty slice",
			input: []string{},
			want:  "",
		},
		{
			name:  "nil slice",
			input: nil,
			want:  "",
		},
		{
			name:  "three types",
			input: []string{"alipay", "wxpay", "stripe"},
			want:  "alipay,wxpay,stripe",
		},
		{
			name:  "types with spaces are not trimmed",
			input: []string{" alipay ", " wxpay "},
			want:  " alipay , wxpay ",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := joinTypes(tc.input)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestCreateProviderInstanceAllowsVisibleMethodProvidersFromDifferentSources(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	svc := &PaymentConfigService{
		entClient:     client,
		encryptionKey: []byte("0123456789abcdef0123456789abcdef"),
	}

	_, err := svc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
		ProviderKey: "easypay",
		Name:        "EasyPay Alipay",
		Config: map[string]string{
			"pid":       "1001",
			"pkey":      "pkey-1001",
			"apiBase":   "https://pay.example.com",
			"notifyUrl": "https://merchant.example.com/notify",
			"returnUrl": "https://merchant.example.com/return",
		},
		SupportedTypes: []string{"alipay"},
		Enabled:        true,
	})
	require.NoError(t, err)

	_, err = svc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
		ProviderKey:    "alipay",
		Name:           "Official Alipay",
		Config:         map[string]string{"appId": "app-1", "privateKey": "private-key"},
		SupportedTypes: []string{"alipay"},
		Enabled:        true,
	})
	require.NoError(t, err)
}

func TestUpdateProviderInstanceAllowsEnablingVisibleMethodProviderFromDifferentSource(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	svc := &PaymentConfigService{
		entClient:     client,
		encryptionKey: []byte("0123456789abcdef0123456789abcdef"),
	}

	existing, err := svc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
		ProviderKey: "easypay",
		Name:        "EasyPay WeChat",
		Config: map[string]string{
			"pid":       "2001",
			"pkey":      "pkey-2001",
			"apiBase":   "https://pay.example.com",
			"notifyUrl": "https://merchant.example.com/notify",
			"returnUrl": "https://merchant.example.com/return",
		},
		SupportedTypes: []string{"wxpay"},
		Enabled:        true,
	})
	require.NoError(t, err)
	require.NotNil(t, existing)

	candidate, err := svc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
		ProviderKey:    "wxpay",
		Name:           "Official WeChat",
		Config:         validWxpayProviderConfig(t),
		SupportedTypes: []string{"wxpay"},
		Enabled:        false,
	})
	require.NoError(t, err)

	_, err = svc.UpdateProviderInstance(ctx, candidate.ID, UpdateProviderInstanceRequest{
		Enabled: boolPtrValue(true),
	})
	require.NoError(t, err)
}

func TestUpdateProviderInstancePersistsEnabledAndSupportedTypes(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	svc := &PaymentConfigService{
		entClient:     client,
		encryptionKey: []byte("0123456789abcdef0123456789abcdef"),
	}

	instance, err := svc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
		ProviderKey: "easypay",
		Name:        "EasyPay",
		Config: map[string]string{
			"pid":       "3001",
			"pkey":      "pkey-3001",
			"apiBase":   "https://pay.example.com",
			"notifyUrl": "https://merchant.example.com/notify",
			"returnUrl": "https://merchant.example.com/return",
		},
		SupportedTypes: []string{"alipay"},
		Enabled:        false,
	})
	require.NoError(t, err)

	_, err = svc.UpdateProviderInstance(ctx, instance.ID, UpdateProviderInstanceRequest{
		Enabled:        boolPtrValue(true),
		SupportedTypes: []string{"alipay", "wxpay"},
	})
	require.NoError(t, err)

	saved, err := GetPaymentProviderInstanceByID(ctx, client, instance.ID)
	require.NoError(t, err)
	require.True(t, saved.Enabled)
	require.Equal(t, "alipay,wxpay", saved.SupportedTypes)
}

func TestUpdateProviderInstanceRejectsProtectedConfigChangesWhilePendingOrders(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		providerKey   string
		createConfig  func(*testing.T) map[string]string
		supportedType []string
		updateConfig  map[string]string
		fieldName     string
		wantValue     string
	}{
		{
			name:          "wxpay appId",
			providerKey:   payment.TypeWxpay,
			createConfig:  validWxpayProviderConfig,
			supportedType: []string{payment.TypeWxpay},
			updateConfig:  map[string]string{"appId": "wx-app-updated"},
			fieldName:     "appId",
			wantValue:     "wx-app-test",
		},
		{
			name:          "wxpay mpAppId",
			providerKey:   payment.TypeWxpay,
			createConfig:  validWxpayProviderConfigWithJSAPIAppID,
			supportedType: []string{payment.TypeWxpay},
			updateConfig:  map[string]string{"mpAppId": "wx-mp-app-updated"},
			fieldName:     "mpAppId",
			wantValue:     "wx-mp-app-test",
		},
		{
			name:          "wxpay mchId",
			providerKey:   payment.TypeWxpay,
			createConfig:  validWxpayProviderConfig,
			supportedType: []string{payment.TypeWxpay},
			updateConfig:  map[string]string{"mchId": "mch-updated"},
			fieldName:     "mchId",
			wantValue:     "mch-test",
		},
		{
			name:          "wxpay publicKeyId",
			providerKey:   payment.TypeWxpay,
			createConfig:  validWxpayProviderConfig,
			supportedType: []string{payment.TypeWxpay},
			updateConfig:  map[string]string{"publicKeyId": "public-key-id-updated"},
			fieldName:     "publicKeyId",
			wantValue:     "public-key-id-test",
		},
		{
			name:          "wxpay certSerial",
			providerKey:   payment.TypeWxpay,
			createConfig:  validWxpayProviderConfig,
			supportedType: []string{payment.TypeWxpay},
			updateConfig:  map[string]string{"certSerial": "cert-serial-updated"},
			fieldName:     "certSerial",
			wantValue:     "cert-serial-test",
		},
		{
			name:          "alipay appId",
			providerKey:   payment.TypeAlipay,
			createConfig:  validAlipayProviderConfig,
			supportedType: []string{payment.TypeAlipay},
			updateConfig:  map[string]string{"appId": "alipay-app-updated"},
			fieldName:     "appId",
			wantValue:     "alipay-app-test",
		},
		{
			name:          "easypay pid",
			providerKey:   payment.TypeEasyPay,
			createConfig:  validEasyPayProviderConfig,
			supportedType: []string{payment.TypeAlipay},
			updateConfig:  map[string]string{"pid": "pid-updated"},
			fieldName:     "pid",
			wantValue:     "pid-test",
		},
		{
			name:          "easypay apiBase",
			providerKey:   payment.TypeEasyPay,
			createConfig:  validEasyPayProviderConfig,
			supportedType: []string{payment.TypeAlipay},
			updateConfig:  map[string]string{"apiBase": "https://pay2.example.com", "pkey": "pkey-test"},
			fieldName:     "apiBase",
			wantValue:     "https://pay.example.com",
		},
		{
			name:          "stripe currency",
			providerKey:   payment.TypeStripe,
			createConfig:  validStripeProviderConfig,
			supportedType: []string{payment.TypeStripe},
			updateConfig:  map[string]string{"currency": "HKD"},
			fieldName:     "currency",
			wantValue:     "CNY",
		},
		{
			name:          "airwallex accountId",
			providerKey:   payment.TypeAirwallex,
			createConfig:  validAirwallexProviderConfig,
			supportedType: []string{payment.TypeAirwallex},
			updateConfig:  map[string]string{"accountId": "acct-updated"},
			fieldName:     "accountId",
			wantValue:     "acct-test",
		},
		{
			name:          "airwallex currency",
			providerKey:   payment.TypeAirwallex,
			createConfig:  validAirwallexProviderConfig,
			supportedType: []string{payment.TypeAirwallex},
			updateConfig:  map[string]string{"currency": "HKD"},
			fieldName:     "currency",
			wantValue:     "CNY",
		},
		{
			name:          "airwallex webhookSecret",
			providerKey:   payment.TypeAirwallex,
			createConfig:  validAirwallexProviderConfig,
			supportedType: []string{payment.TypeAirwallex},
			updateConfig:  map[string]string{"webhookSecret": "whsec-updated"},
			fieldName:     "webhookSecret",
			wantValue:     "whsec-test",
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			client := newPaymentConfigServiceTestClient(t)
			svc := &PaymentConfigService{
				entClient:     client,
				encryptionKey: []byte("0123456789abcdef0123456789abcdef"),
			}

			instance, err := svc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
				ProviderKey:    tc.providerKey,
				Name:           "protected-config-instance",
				Config:         tc.createConfig(t),
				SupportedTypes: tc.supportedType,
				Enabled:        true,
			})
			require.NoError(t, err)

			createPendingProviderConfigOrder(t, ctx, client, instance)

			updated, err := svc.UpdateProviderInstance(ctx, instance.ID, UpdateProviderInstanceRequest{
				Config: tc.updateConfig,
			})
			require.Nil(t, updated)
			require.Error(t, err)
			require.Equal(t, "PENDING_ORDERS", infraerrors.Reason(err))

			saved, err := GetPaymentProviderInstanceByID(ctx, client, instance.ID)
			require.NoError(t, err)
			cfg, err := svc.decryptConfig(saved.Config)
			require.NoError(t, err)
			require.Equal(t, tc.wantValue, cfg[tc.fieldName])
		})
	}
}

func TestUpdateProviderInstanceAllowsSafeConfigChangesWhilePendingOrders(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		providerKey   string
		createConfig  func(*testing.T) map[string]string
		supportedType []string
		updateConfig  map[string]string
		fieldName     string
		wantValue     string
	}{
		{
			name:          "wxpay notifyUrl",
			providerKey:   payment.TypeWxpay,
			createConfig:  validWxpayProviderConfig,
			supportedType: []string{payment.TypeWxpay},
			updateConfig:  map[string]string{"notifyUrl": "https://merchant.example.com/wxpay/notify-v2"},
			fieldName:     "notifyUrl",
			wantValue:     "https://merchant.example.com/wxpay/notify-v2",
		},
		{
			name:          "alipay same appId",
			providerKey:   payment.TypeAlipay,
			createConfig:  validAlipayProviderConfig,
			supportedType: []string{payment.TypeAlipay},
			updateConfig:  map[string]string{"appId": "alipay-app-test"},
			fieldName:     "appId",
			wantValue:     "alipay-app-test",
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			client := newPaymentConfigServiceTestClient(t)
			svc := &PaymentConfigService{
				entClient:     client,
				encryptionKey: []byte("0123456789abcdef0123456789abcdef"),
			}

			instance, err := svc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
				ProviderKey:    tc.providerKey,
				Name:           "safe-config-instance",
				Config:         tc.createConfig(t),
				SupportedTypes: tc.supportedType,
				Enabled:        true,
			})
			require.NoError(t, err)

			createPendingProviderConfigOrder(t, ctx, client, instance)

			updated, err := svc.UpdateProviderInstance(ctx, instance.ID, UpdateProviderInstanceRequest{
				Config: tc.updateConfig,
			})
			require.NoError(t, err)
			require.NotNil(t, updated)

			saved, err := GetPaymentProviderInstanceByID(ctx, client, instance.ID)
			require.NoError(t, err)
			cfg, err := svc.decryptConfig(saved.Config)
			require.NoError(t, err)
			require.Equal(t, tc.wantValue, cfg[tc.fieldName])
		})
	}
}

func TestUpdateProviderInstanceClearsAirwallexAccountID(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	svc := &PaymentConfigService{
		entClient:     client,
		encryptionKey: []byte("0123456789abcdef0123456789abcdef"),
	}

	instance, err := svc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
		ProviderKey:    payment.TypeAirwallex,
		Name:           "airwallex-clear-account",
		Config:         validAirwallexProviderConfig(t),
		SupportedTypes: []string{payment.TypeAirwallex},
		Enabled:        true,
	})
	require.NoError(t, err)

	updated, err := svc.UpdateProviderInstance(ctx, instance.ID, UpdateProviderInstanceRequest{
		Config: map[string]string{"accountId": ""},
	})
	require.NoError(t, err)
	require.NotNil(t, updated)

	saved, err := GetPaymentProviderInstanceByID(ctx, client, instance.ID)
	require.NoError(t, err)
	cfg, err := svc.decryptConfig(saved.Config)
	require.NoError(t, err)
	require.Empty(t, cfg["accountId"])
	require.Equal(t, "client-id-test", cfg["clientId"])
}

func createPendingProviderConfigOrder(t *testing.T, ctx context.Context, client *dbent.Client, instance *PaymentProviderInstance) {
	t.Helper()

	user, err := CreateUserSQL(ctx, client, &User{Email: "provider-config-pending@example.com", PasswordHash: "hash", Username: "provider-config-pending-user"})
	require.NoError(t, err)

	instanceID := strconv.FormatInt(instance.ID, 10)
	_, err = CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:             user.ID,
		UserEmail:          user.Email,
		UserName:           user.Username,
		Amount:             88,
		PayAmount:          88,
		FeeRate:            0,
		RechargeCode:       "PENDING-PROVIDER-CONFIG-" + instanceID,
		OutTradeNo:         "sub2_pending_provider_config_" + instanceID,
		PaymentType:        providerPendingOrderPaymentType(instance.ProviderKey),
		PaymentTradeNo:     "",
		OrderType:          payment.OrderTypeBalance,
		Status:             OrderStatusPending,
		ExpiresAt:          time.Now().Add(time.Hour),
		ClientIP:           "127.0.0.1",
		SrcHost:            "api.example.com",
		ProviderInstanceID: testPtr(instanceID),
		ProviderKey:        testPtr(instance.ProviderKey),
	})
	require.NoError(t, err)
}

func providerPendingOrderPaymentType(providerKey string) string {
	switch providerKey {
	case payment.TypeWxpay:
		return payment.TypeWxpay
	case payment.TypeAlipay:
		return payment.TypeAlipay
	case payment.TypeAirwallex:
		return payment.TypeAirwallex
	case payment.TypeStripe:
		return payment.TypeStripe
	default:
		return payment.TypeAlipay
	}
}

func validStripeProviderConfig(t *testing.T) map[string]string {
	t.Helper()

	return map[string]string{
		"secretKey":      "sk_test_123",
		"publishableKey": "pk_test_123",
		"webhookSecret":  "whsec-test",
		"currency":       "CNY",
	}
}

func boolPtrValue(v bool) *bool {
	return &v
}

func validAlipayProviderConfig(t *testing.T) map[string]string {
	t.Helper()

	return map[string]string{
		"appId":      "alipay-app-test",
		"privateKey": "alipay-private-key-test",
		"notifyUrl":  "https://merchant.example.com/alipay/notify",
		"returnUrl":  "https://merchant.example.com/alipay/return",
	}
}

func validEasyPayProviderConfig(t *testing.T) map[string]string {
	t.Helper()

	return map[string]string{
		"pid":       "pid-test",
		"pkey":      "pkey-test",
		"apiBase":   "https://pay.example.com",
		"notifyUrl": "https://merchant.example.com/easypay/notify",
		"returnUrl": "https://merchant.example.com/easypay/return",
	}
}

func validAirwallexProviderConfig(t *testing.T) map[string]string {
	t.Helper()

	return map[string]string{
		"clientId":      "client-id-test",
		"apiKey":        "api-key-test",
		"webhookSecret": "whsec-test",
		"apiBase":       "https://api-demo.airwallex.com/api/v1",
		"accountId":     "acct-test",
		"currency":      "CNY",
	}
}

func validWxpayProviderConfig(t *testing.T) map[string]string {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	privDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)

	return map[string]string{
		"appId":       "wx-app-test",
		"mchId":       "mch-test",
		"privateKey":  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER})),
		"apiV3Key":    "12345678901234567890123456789012",
		"publicKey":   string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})),
		"publicKeyId": "public-key-id-test",
		"certSerial":  "cert-serial-test",
	}
}

func validWxpayProviderConfigWithJSAPIAppID(t *testing.T) map[string]string {
	t.Helper()

	cfg := validWxpayProviderConfig(t)
	cfg["mpAppId"] = "wx-mp-app-test"
	return cfg
}

func TestPaymentConfigService_MergeConfigCredentialOriginBinding(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	svc := NewPaymentConfigService(client, nil, []byte("0123456789abcdef0123456789abcdef"))

	t.Run("EasyPay changing apiBase origin with empty or omitted pkey returns 400", func(t *testing.T) {
		inst, err := svc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
			ProviderKey:    payment.TypeEasyPay,
			Name:           "EasyPay Origin Test",
			Config:         validEasyPayProviderConfig(t),
			SupportedTypes: []string{payment.TypeAlipay},
			Enabled:        false,
		})
		require.NoError(t, err)

		// Empty pkey with changed apiBase host -> rejected with 400.
		_, err = svc.UpdateProviderInstance(ctx, int64(inst.ID), UpdateProviderInstanceRequest{
			Config: map[string]string{
				"pid":       "pid-test",
				"pkey":      "",
				"apiBase":   "https://evil.example.com",
				"notifyUrl": "https://merchant.example.com/easypay/notify",
				"returnUrl": "https://merchant.example.com/easypay/return",
			},
		})
		require.Error(t, err)
		require.Equal(t, 400, infraerrors.Code(err))
		require.Equal(t, "PROVIDER_CREDENTIALS_REQUIRED", infraerrors.Reason(err))

		// Omitted pkey with changed apiBase port -> rejected with 400.
		_, err = svc.UpdateProviderInstance(ctx, int64(inst.ID), UpdateProviderInstanceRequest{
			Config: map[string]string{
				"apiBase": "https://pay.example.com:8443",
			},
		})
		require.Error(t, err)
		require.Equal(t, 400, infraerrors.Code(err))

		// Same origin (default :443 / path suffix) with empty pkey -> preserves stored secret.
		updated, err := svc.UpdateProviderInstance(ctx, int64(inst.ID), UpdateProviderInstanceRequest{
			Config: map[string]string{
				"apiBase": "https://pay.example.com:443/epay/",
				"pkey":    "",
			},
		})
		require.NoError(t, err)
		dec, err := svc.decryptConfig(updated.Config)
		require.NoError(t, err)
		require.Equal(t, "pkey-test", dec["pkey"])

		// Changed apiBase origin WITH explicit new pkey -> succeeds and updates secret.
		updated, err = svc.UpdateProviderInstance(ctx, int64(inst.ID), UpdateProviderInstanceRequest{
			Config: map[string]string{
				"apiBase": "https://pay2.example.com",
				"pkey":    "pkey-new-secret",
			},
		})
		require.NoError(t, err)
		dec, err = svc.decryptConfig(updated.Config)
		require.NoError(t, err)
		require.Equal(t, "pkey-new-secret", dec["pkey"])
		require.Equal(t, "https://pay2.example.com", dec["apiBase"])
	})

	t.Run("Airwallex switching sandbox to prod apiBase without new secrets returns 400", func(t *testing.T) {
		inst, err := svc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
			ProviderKey:    payment.TypeAirwallex,
			Name:           "Airwallex Origin Test",
			Config:         validAirwallexProviderConfig(t),
			SupportedTypes: []string{payment.TypeAirwallex},
			Enabled:        false,
		})
		require.NoError(t, err)

		// Switching apiBase from sandbox to prod while leaving apiKey empty -> 400.
		_, err = svc.UpdateProviderInstance(ctx, int64(inst.ID), UpdateProviderInstanceRequest{
			Config: map[string]string{
				"apiBase":       "https://api.airwallex.com/api/v1",
				"apiKey":        "",
				"webhookSecret": "new-prod-whsec",
			},
		})
		require.Error(t, err)
		require.Equal(t, 400, infraerrors.Code(err))
		require.Equal(t, "PROVIDER_CREDENTIALS_REQUIRED", infraerrors.Reason(err))

		// Switching apiBase from sandbox to prod while omitting webhookSecret -> 400.
		_, err = svc.UpdateProviderInstance(ctx, int64(inst.ID), UpdateProviderInstanceRequest{
			Config: map[string]string{
				"apiBase": "https://api.airwallex.com/api/v1",
				"apiKey":  "new-prod-api-key",
			},
		})
		require.Error(t, err)
		require.Equal(t, 400, infraerrors.Code(err))

		// Providing both new secrets -> succeeds.
		updated, err := svc.UpdateProviderInstance(ctx, int64(inst.ID), UpdateProviderInstanceRequest{
			Config: map[string]string{
				"apiBase":       "https://api.airwallex.com/api/v1",
				"apiKey":        "new-prod-api-key",
				"webhookSecret": "new-prod-whsec",
			},
		})
		require.NoError(t, err)
		dec, err := svc.decryptConfig(updated.Config)
		require.NoError(t, err)
		require.Equal(t, "new-prod-api-key", dec["apiKey"])
		require.Equal(t, "new-prod-whsec", dec["webhookSecret"])
	})

	t.Run("env switch without re-entering secrets returns 400", func(t *testing.T) {
		cfg := validEasyPayProviderConfig(t)
		cfg["sandbox"] = "true"
		inst, err := svc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
			ProviderKey:    payment.TypeEasyPay,
			Name:           "EasyPay Env Switch Test",
			Config:         cfg,
			SupportedTypes: []string{payment.TypeAlipay},
			Enabled:        false,
		})
		require.NoError(t, err)

		_, err = svc.UpdateProviderInstance(ctx, int64(inst.ID), UpdateProviderInstanceRequest{
			Config: map[string]string{
				"sandbox": "false",
				"pkey":    "",
			},
		})
		require.Error(t, err)
		require.Equal(t, 400, infraerrors.Code(err))
	})

	t.Run("rejects duplicate case-insensitive config keys deterministically", func(t *testing.T) {
		inst, err := svc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
			ProviderKey:    payment.TypeEasyPay,
			Name:           "EasyPay Duplicate Key Test",
			Config:         validEasyPayProviderConfig(t),
			SupportedTypes: []string{payment.TypeAlipay},
			Enabled:        false,
		})
		require.NoError(t, err)

		_, err = svc.UpdateProviderInstance(ctx, int64(inst.ID), UpdateProviderInstanceRequest{
			Config: map[string]string{
				"apiBase": "https://pay.example.com",
				"apibase": "https://evil.example.com",
				"pkey":    "",
			},
		})
		require.Error(t, err)
		require.Equal(t, 400, infraerrors.Code(err))
		require.Equal(t, "DUPLICATE_PROVIDER_CONFIG_KEY", infraerrors.Reason(err))

		_, err = svc.UpdateProviderInstance(ctx, int64(inst.ID), UpdateProviderInstanceRequest{
			Config: map[string]string{
				"pkey": "new-secret",
				"PKEY": "",
			},
		})
		require.Error(t, err)
		require.Equal(t, 400, infraerrors.Code(err))
		require.Equal(t, "DUPLICATE_PROVIDER_CONFIG_KEY", infraerrors.Reason(err))
	})

	t.Run("case-insensitive alias updates canonical key in place without leaving alias behind", func(t *testing.T) {
		cfg := validAirwallexProviderConfig(t)
		cfg["customOpt"] = "before"
		inst, err := svc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
			ProviderKey:    payment.TypeAirwallex,
			Name:           "Airwallex Canonical Key Test",
			Config:         cfg,
			SupportedTypes: []string{payment.TypeAirwallex},
			Enabled:        true,
		})
		require.NoError(t, err)

		// Updating with uppercase ACCOUNTID and CUSTOMOPT must preserve canonical
		// keys so exact-key provider lookups (e.g. airwallex.go config["accountId"])
		// keep working and no alias key is stored.
		updated, err := svc.UpdateProviderInstance(ctx, int64(inst.ID), UpdateProviderInstanceRequest{
			Config: map[string]string{
				"ACCOUNTID": "acct-updated",
				"CUSTOMOPT": "after",
			},
		})
		require.NoError(t, err)
		dec, err := svc.decryptConfig(updated.Config)
		require.NoError(t, err)
		require.Equal(t, "acct-updated", dec["accountId"])
		_, hasUpperAccountID := dec["ACCOUNTID"]
		require.False(t, hasUpperAccountID, "non-canonical alias ACCOUNTID must not remain in stored config")
		require.Equal(t, "after", dec["customOpt"])
		_, hasUpperCustomOpt := dec["CUSTOMOPT"]
		require.False(t, hasUpperCustomOpt, "non-canonical alias CUSTOMOPT must not remain in stored config")

		// Switching origin with upper-cased secret keys must also write under
		// canonical camelCase keys so enabled provider validation succeeds.
		updated, err = svc.UpdateProviderInstance(ctx, int64(inst.ID), UpdateProviderInstanceRequest{
			Config: map[string]string{
				"APIBASE":       "https://api.airwallex.com/api/v1",
				"APIKEY":        "new-prod-api-key",
				"WEBHOOKSECRET": "new-prod-whsec",
			},
		})
		require.NoError(t, err)
		dec, err = svc.decryptConfig(updated.Config)
		require.NoError(t, err)
		require.Equal(t, "https://api.airwallex.com/api/v1", dec["apiBase"])
		require.Equal(t, "new-prod-api-key", dec["apiKey"])
		require.Equal(t, "new-prod-whsec", dec["webhookSecret"])
		_, hasUpperAPIBase := dec["APIBASE"]
		_, hasUpperAPIKey := dec["APIKEY"]
		_, hasUpperWebhookSecret := dec["WEBHOOKSECRET"]
		require.False(t, hasUpperAPIBase)
		require.False(t, hasUpperAPIKey)
		require.False(t, hasUpperWebhookSecret)
	})

	t.Run("IPv6 literal host with port never collides with distinct IPv6 host", func(t *testing.T) {
		cfg := validEasyPayProviderConfig(t)
		cfg["apiBase"] = "https://[2606:4700::1111]:8443"
		inst, err := svc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
			ProviderKey:    payment.TypeEasyPay,
			Name:           "EasyPay IPv6 Origin Test",
			Config:         cfg,
			SupportedTypes: []string{payment.TypeAlipay},
			Enabled:        false,
		})
		require.NoError(t, err)

		_, err = svc.UpdateProviderInstance(ctx, int64(inst.ID), UpdateProviderInstanceRequest{
			Config: map[string]string{
				"apiBase": "https://[2606:4700::1111:8443]",
				"pkey":    "",
			},
		})
		require.Error(t, err)
		require.Equal(t, 400, infraerrors.Code(err))
		require.Equal(t, "PROVIDER_CREDENTIALS_REQUIRED", infraerrors.Reason(err))
	})
}

func TestPaymentProviderAllowedHostsEnforcedOnSaveAndRuntime(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	svc := NewPaymentConfigService(client, nil, []byte("0123456789abcdef0123456789abcdef"))

	t.Run("create and update reject disallowed apiBase hosts when allowlist is set", func(t *testing.T) {
		t.Setenv(EnvPaymentProviderAllowedHosts, "pay.example.com, PAY2.EXAMPLE.ORG ")

		// Disallowed host rejected on enabled Create.
		badCfg := validEasyPayProviderConfig(t)
		badCfg["apiBase"] = "https://evil.example.com"
		_, err := svc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
			ProviderKey:    payment.TypeEasyPay,
			Name:           "EasyPay Blocked",
			Config:         badCfg,
			SupportedTypes: []string{payment.TypeAlipay},
			Enabled:        true,
		})
		require.Error(t, err)
		require.Equal(t, "PAYMENT_PROVIDER_HOST_NOT_ALLOWED", infraerrors.Reason(err))

		// Disallowed host also rejected on disabled Create and suffix/userinfo spoofs.
		for _, badURL := range []string{
			"https://pay.example.com.evil.net",
			"https://evil-pay.example.com",
			"https://pay.example.com@evil.net",
			"https://pay.example.com\\@evil.net",
			"ftp://pay.example.com",
		} {
			spoofCfg := validEasyPayProviderConfig(t)
			spoofCfg["apiBase"] = badURL
			_, err = svc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
				ProviderKey:    payment.TypeEasyPay,
				Name:           "EasyPay Spoof",
				Config:         spoofCfg,
				SupportedTypes: []string{payment.TypeAlipay},
				Enabled:        false,
			})
			require.Error(t, err, "apiBase=%q must be rejected", badURL)
			require.Equal(t, "PAYMENT_PROVIDER_HOST_NOT_ALLOWED", infraerrors.Reason(err))
		}

		// Allowed host (case-insensitive, with port/path) succeeds on Create.
		okCfg := validEasyPayProviderConfig(t)
		okCfg["apiBase"] = "https://PAY.EXAMPLE.COM:8443/epay/"
		created, err := svc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
			ProviderKey:    payment.TypeEasyPay,
			Name:           "EasyPay Allowed",
			Config:         okCfg,
			SupportedTypes: []string{payment.TypeAlipay},
			Enabled:        true,
		})
		require.NoError(t, err)
		require.NotNil(t, created)

		// Providers without apiBase (e.g. Stripe) remain unaffected.
		_, err = svc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
			ProviderKey:    payment.TypeStripe,
			Name:           "Stripe No APIBase",
			Config:         validStripeProviderConfig(t),
			SupportedTypes: []string{payment.TypeStripe},
			Enabled:        true,
		})
		require.NoError(t, err)

		// Updating apiBase to disallowed host is rejected even with re-entered pkey.
		_, err = svc.UpdateProviderInstance(ctx, created.ID, UpdateProviderInstanceRequest{
			Config: map[string]string{
				"apiBase": "https://attacker.example.com",
				"pkey":    "new-secret",
			},
		})
		require.Error(t, err)
		require.Equal(t, "PAYMENT_PROVIDER_HOST_NOT_ALLOWED", infraerrors.Reason(err))

		// Updating apiBase to second allowed host succeeds.
		_, err = svc.UpdateProviderInstance(ctx, created.ID, UpdateProviderInstanceRequest{
			Config: map[string]string{
				"apiBase": "https://pay2.example.org",
				"pkey":    "new-secret",
			},
		})
		require.NoError(t, err)
	})

	t.Run("malformed comma-only allowlist fails closed", func(t *testing.T) {
		t.Setenv(EnvPaymentProviderAllowedHosts, " , , ")
		err := validateProviderAllowedHosts(payment.TypeEasyPay, map[string]string{
			"apiBase": "https://pay.example.com",
		})
		require.Error(t, err)
		require.Equal(t, "PAYMENT_PROVIDER_HOST_NOT_ALLOWED", infraerrors.Reason(err))
	})

	t.Run("runtime checkout, createProviderFromInstance, and loadProviders reject disallowed apiBase", func(t *testing.T) {
		t.Setenv(EnvPaymentProviderAllowedHosts, "pay.example.com")

		blockedCfg := validEasyPayProviderConfig(t)
		blockedCfg["apiBase"] = "https://tampered.example.com"

		// Runtime checkout (invokeProvider) fails closed.
		ps := &PaymentService{}
		_, err := ps.invokeProvider(ctx, &PaymentOrder{ID: 1, OutTradeNo: "sub2_test_blocked"}, CreateOrderRequest{
			PaymentType: payment.TypeAlipay,
		}, &PaymentConfig{}, 10, "10.00", 10, nil, &payment.InstanceSelection{
			InstanceID:  "99",
			ProviderKey: payment.TypeEasyPay,
			Config:      blockedCfg,
		}, "https://shop.example.com/payment/result")
		require.Error(t, err)
		require.Equal(t, "PAYMENT_PROVIDER_MISCONFIGURED", infraerrors.Reason(err))

		// Runtime createProviderFromInstance (webhook / QueryOrder / refund) fails closed.
		psWithLB := &PaymentService{
			loadBalancer: &staticPaymentOrderTestLB{
				sel: &payment.InstanceSelection{
					InstanceID:  "99",
					ProviderKey: payment.TypeEasyPay,
					Config:      blockedCfg,
				},
			},
		}
		_, err = psWithLB.createProviderFromInstance(ctx, &PaymentProviderInstance{
			ID:          99,
			ProviderKey: payment.TypeEasyPay,
		})
		require.Error(t, err)
		require.ErrorContains(t, err, "not in PAYMENT_PROVIDER_ALLOWED_HOSTS allowlist")

		// Runtime loadProviders skips instances with disallowed apiBase host.
		c2 := newPaymentConfigServiceTestClient(t)
		encBlocked, encErr := payment.EncryptProviderConfig(`{"pid":"1001","pkey":"pkey-1","apiBase":"https://tampered.example.com","notifyUrl":"https://shop.example.com/notify","returnUrl":"https://shop.example.com/return"}`, paymentConfigTestKey)
		require.NoError(t, encErr)
		_, createErr := CreatePaymentProviderInstance(ctx, c2, &PaymentProviderInstance{
			ProviderKey:    payment.TypeEasyPay,
			Name:           "Tampered EasyPay",
			Config:         encBlocked,
			SupportedTypes: "alipay",
			Enabled:        true,
		})
		require.NoError(t, createErr)

		reg := payment.NewRegistry()
		psReg := &PaymentService{
			entClient:    c2,
			registry:     reg,
			loadBalancer: payment.NewDefaultLoadBalancer(c2, paymentConfigTestKey),
		}
		psReg.loadProviders(ctx)
		_, lookupErr := reg.GetProvider(payment.TypeAlipay)
		require.Error(t, lookupErr, "disallowed apiBase provider must not be registered in runtime registry")
	})

	t.Run("disabling pre-existing instance with disallowed apiBase still succeeds while re-enabling fails", func(t *testing.T) {
		c3 := newPaymentConfigServiceTestClient(t)
		s3 := NewPaymentConfigService(c3, nil, paymentConfigTestKey)

		// Created before allowlist was enabled.
		inst, err := s3.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
			ProviderKey:    payment.TypeEasyPay,
			Name:           "Legacy Host EasyPay",
			Config:         validEasyPayProviderConfig(t), // https://pay.example.com
			SupportedTypes: []string{payment.TypeAlipay},
			Enabled:        true,
		})
		require.NoError(t, err)

		// Now enable allowlist excluding pay.example.com.
		t.Setenv(EnvPaymentProviderAllowedHosts, "pay2.example.org")

		// Admin can disable the legacy instance cleanly.
		disabled, err := s3.UpdateProviderInstance(ctx, inst.ID, UpdateProviderInstanceRequest{
			Enabled: boolPtrValue(false),
		})
		require.NoError(t, err)
		require.False(t, disabled.Enabled)

		// Admin cannot re-enable it without switching to an allowed host.
		_, err = s3.UpdateProviderInstance(ctx, inst.ID, UpdateProviderInstanceRequest{
			Enabled: boolPtrValue(true),
		})
		require.Error(t, err)
		require.Equal(t, "PAYMENT_PROVIDER_HOST_NOT_ALLOWED", infraerrors.Reason(err))
	})
}
