package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/payment"
)

func TestUsesOfficialWxpayVisibleMethodDerivesFromEnabledProviderInstance(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)

	_, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeWxpay,
		Name:           "Official WeChat",
		Config:         "{}",
		SupportedTypes: "wxpay",
		Enabled:        true,
		SortOrder:      1,
	})
	if err != nil {
		t.Fatalf("create official wxpay instance: %v", err)
	}

	svc := &PaymentService{
		configService: &PaymentConfigService{entClient: client},
	}

	if !svc.usesOfficialWxpayVisibleMethod(ctx) {
		t.Fatal("expected official wxpay visible method to be detected from enabled provider instance")
	}
}

func TestUsesOfficialWxpayVisibleMethodRespectsConfiguredSourceWhenMultipleProvidersEnabled(t *testing.T) {
	tests := []struct {
		name         string
		source       string
		wantOfficial bool
	}{
		{
			name:         "official source selected",
			source:       VisibleMethodSourceOfficialWechat,
			wantOfficial: true,
		},
		{
			name:         "easypay source selected",
			source:       VisibleMethodSourceEasyPayWechat,
			wantOfficial: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			client := newPaymentConfigServiceTestClient(t)

			_, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
				ProviderKey:    payment.TypeWxpay,
				Name:           "Official WeChat",
				Config:         "{}",
				SupportedTypes: "wxpay",
				Enabled:        true,
				SortOrder:      1,
			})
			if err != nil {
				t.Fatalf("create official wxpay instance: %v", err)
			}

			_, err = CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
				ProviderKey:    payment.TypeEasyPay,
				Name:           "EasyPay WeChat",
				Config:         "{}",
				SupportedTypes: "wxpay",
				Enabled:        true,
				SortOrder:      2,
			})
			if err != nil {
				t.Fatalf("create easypay wxpay instance: %v", err)
			}

			svc := &PaymentService{
				configService: &PaymentConfigService{
					entClient: client,
					settingRepo: &paymentConfigSettingRepoStub{
						values: map[string]string{
							SettingPaymentVisibleMethodWxpaySource: tt.source,
						},
					},
				},
			}

			if got := svc.usesOfficialWxpayVisibleMethod(ctx); got != tt.wantOfficial {
				t.Fatalf("usesOfficialWxpayVisibleMethod() = %v, want %v", got, tt.wantOfficial)
			}
		})
	}
}
