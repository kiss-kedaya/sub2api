package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseEasyPaySkipUpstreamVerify(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"true", true},
		{"1", true},
		{" YES ", true},
		{"On", true},
		{"false", false},
		{"", false},
		{"garbage", false},
	} {
		require.Equal(t, tc.want, parseEasyPaySkipUpstreamVerify(tc.raw), "raw=%q", tc.raw)
	}
}

func TestEasyPaySkipUpstreamVerifyWithoutConfigService(t *testing.T) {
	require.False(t, (&PaymentService{}).easyPaySkipUpstreamVerify(context.Background()))
}

func TestEasyPayForceUpstreamVerifyOverridesDBSetting(t *testing.T) {
	ctx := context.Background()
	svc := &PaymentService{
		configService: &PaymentConfigService{
			settingRepo: &paymentConfigSettingRepoStub{
				values: map[string]string{
					SettingKeyPaymentEasyPaySkipUpstreamVerify: "true",
				},
			},
		},
	}

	// Without env guard, DB setting is respected.
	require.True(t, svc.easyPaySkipUpstreamVerify(ctx))

	// Explicit false does not override DB setting.
	t.Run("explicit false allows DB setting", func(t *testing.T) {
		t.Setenv(EnvPaymentEasyPayForceUpstreamVerify, "false")
		require.True(t, svc.easyPaySkipUpstreamVerify(ctx))
	})

	// true / 1 / malformed non-empty all force upstream QueryOrder verification.
	for _, val := range []string{"true", "1", "YES", "on", "malformed-fail-closed"} {
		t.Run("env="+val, func(t *testing.T) {
			t.Setenv(EnvPaymentEasyPayForceUpstreamVerify, val)
			require.False(t, svc.easyPaySkipUpstreamVerify(ctx))
		})
	}
}
