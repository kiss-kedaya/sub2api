//go:build unit

package service

import (
	"context"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type settingPublicRepoStub struct {
	values map[string]string
	err    error
}

func (s *settingPublicRepoStub) Get(ctx context.Context, key string) (*Setting, error) {
	panic("unexpected Get call")
}

func (s *settingPublicRepoStub) GetValue(ctx context.Context, key string) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	return s.values[key], nil
}

func (s *settingPublicRepoStub) Set(ctx context.Context, key, value string) error {
	panic("unexpected Set call")
}

func (s *settingPublicRepoStub) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	if s.err != nil {
		return nil, s.err
	}
	out := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, ok := s.values[key]; ok {
			out[key] = value
		}
	}
	return out, nil
}

func (s *settingPublicRepoStub) SetMultiple(ctx context.Context, settings map[string]string) error {
	panic("unexpected SetMultiple call")
}

func (s *settingPublicRepoStub) GetAll(ctx context.Context) (map[string]string, error) {
	panic("unexpected GetAll call")
}

func (s *settingPublicRepoStub) Delete(ctx context.Context, key string) error {
	panic("unexpected Delete call")
}

func TestSettingService_GetPublicSettings_DoesNotExposeCustomEndpoints(t *testing.T) {
	repo := &settingPublicRepoStub{
		values: map[string]string{
			SettingKeyCustomEndpoints: `[{"name":"internal","endpoint":"https://internal.example/api","description":"private"}]`,
		},
	}
	svc := NewSettingService(repo, &config.Config{})

	settings, err := svc.GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, "[]", settings.CustomEndpoints)

	raw, err := svc.GetConfiguredCustomEndpoints(context.Background())
	require.NoError(t, err)
	require.JSONEq(t, repo.values[SettingKeyCustomEndpoints], raw)
}

func TestSettingService_GetPublicSettings_ExposesRegistrationEmailSuffixWhitelist(t *testing.T) {
	repo := &settingPublicRepoStub{
		values: map[string]string{
			SettingKeyRegistrationEnabled:              "true",
			SettingKeyEmailVerifyEnabled:               "true",
			SettingKeyRegistrationEmailSuffixWhitelist: `["@EXAMPLE.com"," @foo.bar ","*.EDU.CN","@invalid_domain",""]`,
		},
	}
	svc := NewSettingService(repo, &config.Config{})

	settings, err := svc.GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, []string{"@example.com", "@foo.bar", "*.edu.cn"}, settings.RegistrationEmailSuffixWhitelist)
}

func TestSettingService_GetPublicSettings_ExposesTablePreferences(t *testing.T) {
	repo := &settingPublicRepoStub{
		values: map[string]string{
			SettingKeyTableDefaultPageSize: "50",
			SettingKeyTablePageSizeOptions: "[20,50,100]",
		},
	}
	svc := NewSettingService(repo, &config.Config{})

	settings, err := svc.GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, 50, settings.TableDefaultPageSize)
	require.Equal(t, []int{20, 50, 100}, settings.TablePageSizeOptions)
}

func TestSettingService_GetPublicSettings_ExposesCompactHomeEnabled(t *testing.T) {
	repo := &settingPublicRepoStub{
		values: map[string]string{
			SettingKeyCompactHomeEnabled: "true",
		},
	}
	svc := NewSettingService(repo, &config.Config{})

	settings, err := svc.GetPublicSettings(context.Background())

	require.NoError(t, err)
	require.True(t, settings.CompactHomeEnabled)

	missingSettings, err := NewSettingService(&settingPublicRepoStub{values: map[string]string{}}, &config.Config{}).
		GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.False(t, missingSettings.CompactHomeEnabled)
}

func TestSettingService_ChannelMonitorHideThroughputDefaultsToPrivate(t *testing.T) {
	missing := NewSettingService(&settingPublicRepoStub{values: map[string]string{}}, &config.Config{}).GetChannelMonitorRuntime(context.Background())
	require.True(t, missing.HideThroughput)
	public, err := NewSettingService(&settingPublicRepoStub{values: map[string]string{}}, &config.Config{}).GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.True(t, public.ChannelMonitorHideThroughput)

	for _, value := range []string{"false", "0", "off", "disabled"} {
		runtime := NewSettingService(&settingPublicRepoStub{values: map[string]string{
			SettingKeyChannelMonitorHideThroughput: value,
		}}, &config.Config{}).GetChannelMonitorRuntime(context.Background())
		require.False(t, runtime.HideThroughput, "value=%q", value)
	}
}

func TestSettingService_ChannelMonitorHideUserRankingDefaultsToVisible(t *testing.T) {
	missing := NewSettingService(&settingPublicRepoStub{values: map[string]string{}}, &config.Config{}).GetChannelMonitorRuntime(context.Background())
	require.False(t, missing.HideUserRanking)
	public, err := NewSettingService(&settingPublicRepoStub{values: map[string]string{}}, &config.Config{}).GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.False(t, public.ChannelMonitorHideUserRanking)

	for _, value := range []string{"true", "1", "on", "enabled"} {
		runtime := NewSettingService(&settingPublicRepoStub{values: map[string]string{
			SettingKeyChannelMonitorHideUserRanking: value,
		}}, &config.Config{}).GetChannelMonitorRuntime(context.Background())
		require.True(t, runtime.HideUserRanking, "value=%q", value)
	}
}

func TestSettingService_GetPublicSettings_ExposesForceEmailOnThirdPartySignup(t *testing.T) {
	repo := &settingPublicRepoStub{
		values: map[string]string{
			SettingKeyForceEmailOnThirdPartySignup: "true",
		},
	}
	svc := NewSettingService(repo, &config.Config{})

	settings, err := svc.GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.True(t, settings.ForceEmailOnThirdPartySignup)
}

func TestSettingService_GetPublicSettings_ExposesAllowUserViewErrorRequests(t *testing.T) {
	repo := &settingPublicRepoStub{
		values: map[string]string{
			SettingKeyAllowUserViewErrorRequests: "true",
		},
	}
	svc := NewSettingService(repo, &config.Config{})

	settings, err := svc.GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.True(t, settings.AllowUserViewErrorRequests)
}

func TestSettingService_GetPublicSettings_ExposesWeChatOAuthModeCapabilities(t *testing.T) {
	svc := NewSettingService(&settingPublicRepoStub{
		values: map[string]string{
			SettingKeyWeChatConnectEnabled:             "true",
			SettingKeyWeChatConnectAppID:               "wx-mp-app",
			SettingKeyWeChatConnectAppSecret:           "wx-mp-secret",
			SettingKeyWeChatConnectMode:                "mp",
			SettingKeyWeChatConnectScopes:              "snsapi_base",
			SettingKeyWeChatConnectOpenEnabled:         "true",
			SettingKeyWeChatConnectMPEnabled:           "true",
			SettingKeyWeChatConnectRedirectURL:         "https://api.example.com/api/v1/auth/oauth/wechat/callback",
			SettingKeyWeChatConnectFrontendRedirectURL: "/auth/wechat/callback",
		},
	}, &config.Config{})

	settings, err := svc.GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.True(t, settings.WeChatOAuthEnabled)
	require.True(t, settings.WeChatOAuthOpenEnabled)
	require.True(t, settings.WeChatOAuthMPEnabled)
}

func TestSettingService_GetPublicSettings_DoesNotExposeMobileOnlyWeChatAsWebOAuthAvailable(t *testing.T) {
	svc := NewSettingService(&settingPublicRepoStub{
		values: map[string]string{
			SettingKeyWeChatConnectEnabled:             "true",
			SettingKeyWeChatConnectMobileEnabled:       "true",
			SettingKeyWeChatConnectMode:                "mobile",
			SettingKeyWeChatConnectMobileAppID:         "wx-mobile-app",
			SettingKeyWeChatConnectMobileAppSecret:     "wx-mobile-secret",
			SettingKeyWeChatConnectFrontendRedirectURL: "/auth/wechat/callback",
		},
	}, &config.Config{})

	settings, err := svc.GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.False(t, settings.WeChatOAuthEnabled)
	require.False(t, settings.WeChatOAuthOpenEnabled)
	require.False(t, settings.WeChatOAuthMPEnabled)
	require.True(t, settings.WeChatOAuthMobileEnabled)
}

func TestSettingService_GetPublicSettings_FallsBackToConfigForWeChatOAuthCapabilities(t *testing.T) {
	svc := NewSettingService(&settingPublicRepoStub{values: map[string]string{}}, &config.Config{
		WeChat: config.WeChatConnectConfig{
			Enabled:             true,
			OpenEnabled:         true,
			OpenAppID:           "wx-open-config",
			OpenAppSecret:       "wx-open-secret",
			FrontendRedirectURL: "/auth/wechat/config-callback",
		},
	})

	settings, err := svc.GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.True(t, settings.WeChatOAuthEnabled)
	require.True(t, settings.WeChatOAuthOpenEnabled)
	require.False(t, settings.WeChatOAuthMPEnabled)
	require.False(t, settings.WeChatOAuthMobileEnabled)
}

func TestSettingService_GetPublicSettings_ExternalPaymentsHideLocalEntries(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	repo := &settingPublicRepoStub{values: map[string]string{
		SettingKeyCryptoConfig: `{"enabled":true}`,
		SettingPaymentEnabled:  "true",
	}}
	for _, delegated := range []bool{false, true} {
		cfg := &config.Config{
			Server: config.ServerConfig{DelegatePayments: delegated},
			Totp:   config.TotpConfig{EncryptionKeyConfigured: true},
		}
		public, err := NewSettingService(repo, cfg).GetPublicSettings(context.Background())
		require.NoError(t, err)
		require.Equal(t, !delegated, public.CryptoEnabled)
		require.Equal(t, !delegated, public.PaymentEnabled)
	}
}

func TestSettingService_GetPublicSettings_CryptoEntryFollowsAdminSwitchNotScanGate(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "")
	t.Setenv("CRYPTO_ADMIN_TEST_WRITE_ENABLED", "")
	t.Setenv("CRYPTO_INSTANCE_ENABLED", "false")

	ready := &config.Config{Totp: config.TotpConfig{
		EncryptionKey:           strings.Repeat("a", 64),
		EncryptionKeyConfigured: true,
	}}
	enabledRepo := &settingPublicRepoStub{values: map[string]string{
		SettingKeyCryptoConfig: `{"enabled":true}`,
	}}

	settings, err := NewSettingService(enabledRepo, ready).GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.True(t, settings.CryptoEnabled,
		"delegating scans to another host must not hide an enabled customer channel")

	settings, err = NewSettingService(&settingPublicRepoStub{values: map[string]string{
		SettingKeyCryptoConfig: `{"enabled":false}`,
	}}, ready).GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.False(t, settings.CryptoEnabled, "the admin switch still turns the entry off")

	settings, err = NewSettingService(enabledRepo, &config.Config{}).GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.False(t, settings.CryptoEnabled,
		"a host without the persistent key cannot derive deposit addresses and must not advertise the channel")

	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "true")
	t.Setenv("CRYPTO_ADMIN_TEST_WRITE_ENABLED", "false")
	settings, err = NewSettingService(enabledRepo, ready).GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.False(t, settings.CryptoEnabled,
		"a read-only review instance closes the customer routes and must hide the entry")
}

func TestSettingService_GetPublicSettings_CryptoEnabledForSharedAddressOnly(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "")
	t.Setenv("CRYPTO_ADMIN_TEST_WRITE_ENABLED", "")
	t.Setenv("CRYPTO_INSTANCE_ENABLED", "false")

	ready := &config.Config{Totp: config.TotpConfig{
		EncryptionKey:           strings.Repeat("b", 64),
		EncryptionKeyConfigured: true,
	}}
	sharedOnlyRepo := &settingPublicRepoStub{values: map[string]string{
		SettingKeyCryptoConfig: `{"enabled":false,"shared_address":{"enabled":true}}`,
	}}

	settings, err := NewSettingService(sharedOnlyRepo, ready).GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.True(t, settings.CryptoEnabled, "shared-address-only deployment must expose /deposit via crypto_enabled")

	sharedDisabledRepo := &settingPublicRepoStub{values: map[string]string{
		SettingKeyCryptoConfig: `{"enabled":false,"shared_address":{"enabled":false}}`,
	}}
	settings, err = NewSettingService(sharedDisabledRepo, ready).GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.False(t, settings.CryptoEnabled)

	settings, err = NewSettingService(sharedOnlyRepo, &config.Config{
		Server: config.ServerConfig{DelegatePayments: true},
		Totp:   config.TotpConfig{EncryptionKeyConfigured: true},
	}).GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.False(t, settings.CryptoEnabled, "delegated payment nodes must still keep crypto_enabled=false")
}

func TestSettingService_GetPublicSettings_CryptoEnabledHonorsSharedAddressEnvDisable(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "")
	t.Setenv("CRYPTO_ADMIN_TEST_WRITE_ENABLED", "")
	t.Setenv("CRYPTO_INSTANCE_ENABLED", "false")

	ready := &config.Config{Totp: config.TotpConfig{
		EncryptionKey:           strings.Repeat("c", 64),
		EncryptionKeyConfigured: true,
	}}
	sharedOnlyRepo := &settingPublicRepoStub{values: map[string]string{
		SettingKeyCryptoConfig: `{"enabled":false,"shared_address":{"enabled":true}}`,
	}}

	settings, err := NewSettingService(sharedOnlyRepo, ready).GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.True(t, settings.CryptoEnabled)

	t.Setenv("CRYPTO_SHARED_ADDRESS_DISABLED", "true")
	settings, err = NewSettingService(sharedOnlyRepo, ready).GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.False(t, settings.CryptoEnabled,
		"the env switch disables shared-address deposits, so the public entry must follow it")

	hdRepo := &settingPublicRepoStub{values: map[string]string{
		SettingKeyCryptoConfig: `{"enabled":true,"shared_address":{"enabled":true}}`,
	}}
	settings, err = NewSettingService(hdRepo, ready).GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.True(t, settings.CryptoEnabled, "HD mode stays available under the shared-address env switch")
}
