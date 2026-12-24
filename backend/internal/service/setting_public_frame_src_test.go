//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestSettingService_GetFrameSrcOrigins_EnvAllowlist(t *testing.T) {
	ctx := context.Background()
	settingSvc := NewSettingService(&settingRepoStub{
		values: map[string]string{
			SettingKeyHomeContent:                 "https://home.example.com/embed",
			SettingKeyPurchaseSubscriptionEnabled: "true",
			SettingKeyPurchaseSubscriptionURL:     "https://pay.example.com:8443/checkout",
			SettingKeyCustomMenuItems:             `[{"label":"Docs","url":"https://docs.example.com/guide"},{"label":"Evil","url":"https://evil.example.net/frame"}]`,
		},
	}, &config.Config{})

	t.Run("unset_env_keeps_backward_compatible_db_origins", func(t *testing.T) {
		t.Setenv(CSPAllowedFrameOriginsEnv, "")
		origins, err := settingSvc.GetFrameSrcOrigins(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{
			"https://home.example.com",
			"https://pay.example.com:8443",
			"https://docs.example.com",
			"https://evil.example.net",
		}, origins)
	})

	t.Run("none_blocks_all_db_origins", func(t *testing.T) {
		for _, val := range []string{"none", "NONE", "'none'", " none ", "https://pay.example.com:8443,none"} {
			t.Run(val, func(t *testing.T) {
				t.Setenv(CSPAllowedFrameOriginsEnv, val)
				origins, err := settingSvc.GetFrameSrcOrigins(ctx)
				require.NoError(t, err)
				require.Empty(t, origins)
			})
		}
	})

	t.Run("explicit_allowlist_permits_only_matching_origins", func(t *testing.T) {
		t.Setenv(CSPAllowedFrameOriginsEnv, "https://PAY.EXAMPLE.COM:8443, https://docs.example.com:443")
		origins, err := settingSvc.GetFrameSrcOrigins(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{
			"https://pay.example.com:8443",
			"https://docs.example.com",
		}, origins)
	})

	t.Run("invalid_or_wildcard_only_env_fails_closed", func(t *testing.T) {
		for _, val := range []string{"*", "https://*.example.com", "javascript:alert(1)", ",,,"} {
			t.Run(val, func(t *testing.T) {
				t.Setenv(CSPAllowedFrameOriginsEnv, val)
				origins, err := settingSvc.GetFrameSrcOrigins(ctx)
				require.NoError(t, err)
				require.Empty(t, origins)
			})
		}
	})
}
