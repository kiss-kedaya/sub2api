//go:build unit

package service

import (
	"context"
	"testing"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestCreateAccount_APIKeyDefaultsMatrixAndOptOuts(t *testing.T) {
	t.Run("probe-eligible API-key platforms enable pool/probe/rate-sync/alert and keep guards off", func(t *testing.T) {
		platforms := []string{
			PlatformOpenAI,
			PlatformAnthropic,
			PlatformGemini,
			PlatformAntigravity,
			PlatformGrok,
			PlatformKimi,
			PlatformZhipu,
			PlatformDeepseek,
			PlatformMiniMax,
		}
		for _, platform := range platforms {
			t.Run(platform, func(t *testing.T) {
				repo := &upstreamBillingProbeAccountRepo{}
				svc := &adminServiceImpl{accountRepo: repo}
				origCreds := map[string]any{"api_key": "local-test-val", "base_url": "https://relay.example.com/v1"}

				created, err := svc.CreateAccount(context.Background(), &CreateAccountInput{
					Name:                 platform + "-relay",
					Platform:             platform,
					Type:                 AccountTypeAPIKey,
					Credentials:          origCreds,
					SkipDefaultGroupBind: true,
				})
				require.NoError(t, err)
				require.True(t, created.IsPoolMode(), "pool_mode should default to true")
				require.Equal(t, true, created.Credentials["pool_mode"])
				require.NotContains(t, origCreds, "pool_mode", "caller credentials map must not be mutated")
				require.Equal(t, true, created.Extra[UpstreamBillingProbeEnabledExtraKey])
				require.Equal(t, true, created.Extra[UpstreamBillingRateSyncEnabledExtraKey])

				alertCfg, ok := UpstreamBalanceAlertConfigFromExtra(created.Extra)
				require.True(t, ok)
				require.True(t, alertCfg.Enabled)
				require.NotNil(t, alertCfg.Threshold)
				require.Equal(t, UpstreamBalanceAlertDefaultThreshold, *alertCfg.Threshold)
				require.Equal(t, upstreamBalanceAlertDefaultCooldownMinutes, alertCfg.CooldownMinutes)
				require.True(t, alertCfg.NotifyEmail)
				require.True(t, alertCfg.NotifyBark)
				require.False(t, alertCfg.AutoPauseEnabled, "low-balance auto-pause guard must stay off by default")
				require.Nil(t, alertCfg.AutoPauseThreshold)
				require.False(t, alertCfg.AutoResumeEnabled)

				guardCfg, hasGuard := UpstreamRateGuardConfigFromExtra(created.Extra)
				require.False(t, hasGuard, "cost rate guard must stay unset by default")
				require.False(t, guardCfg.Enabled)
			})
		}
	})

	t.Run("explicit false opt-outs are respected and never overridden", func(t *testing.T) {
		repo := &upstreamBillingProbeAccountRepo{}
		svc := &adminServiceImpl{accountRepo: repo}
		disabled := false

		// All switches explicitly disabled
		allOff, err := svc.CreateAccount(context.Background(), &CreateAccountInput{
			Name:     "all-off",
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":   "local-test-val",
				"base_url":  "https://relay.example.com/v1",
				"pool_mode": false,
			},
			Extra: map[string]any{
				UpstreamBalanceAlertExtraKey: map[string]any{
					"enabled": false,
				},
			},
			ProbeEnabled:         &disabled,
			RateSyncEnabled:      &disabled,
			SkipDefaultGroupBind: true,
		})
		require.NoError(t, err)
		require.False(t, allOff.IsPoolMode())
		require.Equal(t, false, allOff.Credentials["pool_mode"])
		require.Equal(t, false, allOff.Extra[UpstreamBillingProbeEnabledExtraKey])
		require.Equal(t, false, allOff.Extra[UpstreamBillingRateSyncEnabledExtraKey])
		alertCfg, ok := UpstreamBalanceAlertConfigFromExtra(allOff.Extra)
		require.True(t, ok)
		require.False(t, alertCfg.Enabled)
		require.False(t, alertCfg.AutoPauseEnabled)
		require.NotContains(t, allOff.Extra, UpstreamRateGuardExtraKey)

		// Turning off probe alone also disables rate_sync
		probeOffOnly, err := svc.CreateAccount(context.Background(), &CreateAccountInput{
			Name:                 "probe-off-only",
			Platform:             PlatformAnthropic,
			Type:                 AccountTypeAPIKey,
			Credentials:          map[string]any{"api_key": "local-test-val"},
			ProbeEnabled:         &disabled,
			SkipDefaultGroupBind: true,
		})
		require.NoError(t, err)
		require.Equal(t, false, probeOffOnly.Extra[UpstreamBillingProbeEnabledExtraKey])
		require.Equal(t, false, probeOffOnly.Extra[UpstreamBillingRateSyncEnabledExtraKey])

		// Turning off rate_sync alone keeps probe defaulted to true
		rateSyncOffOnly, err := svc.CreateAccount(context.Background(), &CreateAccountInput{
			Name:                 "rate-sync-off-only",
			Platform:             PlatformOpenAI,
			Type:                 AccountTypeAPIKey,
			Credentials:          map[string]any{"api_key": "local-test-val"},
			RateSyncEnabled:      &disabled,
			SkipDefaultGroupBind: true,
		})
		require.NoError(t, err)
		require.Equal(t, true, rateSyncOffOnly.Extra[UpstreamBillingProbeEnabledExtraKey])
		require.Equal(t, false, rateSyncOffOnly.Extra[UpstreamBillingRateSyncEnabledExtraKey])

		// Explicit nil upstream_balance_alert disables alert cleanly
		nilAlert, err := svc.CreateAccount(context.Background(), &CreateAccountInput{
			Name:                 "nil-alert",
			Platform:             PlatformOpenAI,
			Type:                 AccountTypeAPIKey,
			Credentials:          map[string]any{"api_key": "local-test-val"},
			Extra:                map[string]any{UpstreamBalanceAlertExtraKey: nil},
			SkipDefaultGroupBind: true,
		})
		require.NoError(t, err)
		nilAlertCfg, ok := UpstreamBalanceAlertConfigFromExtra(nilAlert.Extra)
		require.True(t, ok)
		require.False(t, nilAlertCfg.Enabled)

		// Conflicting probe=false + rate_sync=true is still rejected
		enabled := true
		_, err = svc.CreateAccount(context.Background(), &CreateAccountInput{
			Name:                 "conflict-flags",
			Platform:             PlatformOpenAI,
			Type:                 AccountTypeAPIKey,
			Credentials:          map[string]any{"api_key": "local-test-val"},
			ProbeEnabled:         &disabled,
			RateSyncEnabled:      &enabled,
			SkipDefaultGroupBind: true,
		})
		require.Error(t, err)
		require.Equal(t, "UPSTREAM_BILLING_RATE_SYNC_REQUIRES_PROBE", infraerrors.Reason(err))
	})

	t.Run("non-API-key types never receive API-key defaults", func(t *testing.T) {
		cases := []struct {
			name     string
			platform string
			accType  string
			creds    map[string]any
		}{
			{
				name:     "openai-oauth",
				platform: PlatformOpenAI,
				accType:  AccountTypeOAuth,
				creds:    map[string]any{"access_token": "tok"},
			},
			{
				name:     "anthropic-setup-token",
				platform: PlatformAnthropic,
				accType:  AccountTypeSetupToken,
				creds:    map[string]any{"access_token": "tok"},
			},
			{
				name:     "anthropic-bedrock",
				platform: PlatformAnthropic,
				accType:  AccountTypeBedrock,
				creds:    map[string]any{"auth_mode": "sigv4", "aws_region": "us-east-1", "aws_access_key_id": "AKIA", "aws_secret_access_key": "SEC"},
			},
			{
				name:     "gemini-service-account",
				platform: PlatformGemini,
				accType:  AccountTypeServiceAccount,
				creds:    map[string]any{"service_account_json": "{}", "project_id": "p", "client_email": "a@b.c", "location": "global"},
			},
			{
				name:     "openai-cloudflare",
				platform: PlatformOpenAI,
				accType:  AccountTypeCloudflare,
				creds:    map[string]any{"api_key": "cf-tok", "account_id": "acct_12345678"},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				repo := &upstreamBillingProbeAccountRepo{}
				svc := &adminServiceImpl{accountRepo: repo}
				created, err := svc.CreateAccount(context.Background(), &CreateAccountInput{
					Name:                 tc.name,
					Platform:             tc.platform,
					Type:                 tc.accType,
					Credentials:          tc.creds,
					SkipDefaultGroupBind: true,
				})
				require.NoError(t, err)
				require.False(t, created.IsPoolMode())
				require.NotContains(t, created.Credentials, "pool_mode")
				require.NotContains(t, created.Extra, UpstreamBillingProbeEnabledExtraKey)
				require.NotContains(t, created.Extra, UpstreamBillingRateSyncEnabledExtraKey)
				require.NotContains(t, created.Extra, UpstreamBalanceAlertExtraKey)
				require.NotContains(t, created.Extra, UpstreamRateGuardExtraKey)
			})
		}
	})

	t.Run("typesafe API-key gets pool_mode default without unsupported billing probe", func(t *testing.T) {
		repo := &upstreamBillingProbeAccountRepo{}
		svc := &adminServiceImpl{accountRepo: repo}

		created, err := svc.CreateAccount(context.Background(), &CreateAccountInput{
			Name:                 "typesafe-key",
			Platform:             PlatformTypeSafe,
			Type:                 AccountTypeAPIKey,
			Credentials:          map[string]any{"api_key": "ts-test-val", "base_url": "https://api.typesafe.ai"},
			SkipDefaultGroupBind: true,
		})
		require.NoError(t, err)
		require.True(t, created.IsPoolMode())
		require.NotContains(t, created.Extra, UpstreamBillingProbeEnabledExtraKey)
		require.NotContains(t, created.Extra, UpstreamBillingRateSyncEnabledExtraKey)
		require.NotContains(t, created.Extra, UpstreamBalanceAlertExtraKey)
		require.NotContains(t, created.Extra, UpstreamRateGuardExtraKey)
	})

	t.Run("non-probe account with explicit false probe flags does not pollute extra", func(t *testing.T) {
		repo := &upstreamBillingProbeAccountRepo{}
		svc := &adminServiceImpl{accountRepo: repo}
		disabled := false

		created, err := svc.CreateAccount(context.Background(), &CreateAccountInput{
			Name:                 "cloudflare-no-probe-extra",
			Platform:             PlatformOpenAI,
			Type:                 AccountTypeCloudflare,
			Credentials:          map[string]any{"api_key": "cf-tok", "account_id": "acct_12345678"},
			ProbeEnabled:         &disabled,
			RateSyncEnabled:      &disabled,
			SkipDefaultGroupBind: true,
		})
		require.NoError(t, err)
		require.NotContains(t, created.Extra, UpstreamBillingProbeEnabledExtraKey)
		require.NotContains(t, created.Extra, UpstreamBillingRateSyncEnabledExtraKey)

		enabled := true
		_, err = svc.CreateAccount(context.Background(), &CreateAccountInput{
			Name:                 "cloudflare-probe-rejected",
			Platform:             PlatformOpenAI,
			Type:                 AccountTypeCloudflare,
			Credentials:          map[string]any{"api_key": "cf-tok", "account_id": "acct_12345678"},
			ProbeEnabled:         &enabled,
			SkipDefaultGroupBind: true,
		})
		require.ErrorIs(t, err, ErrUpstreamBillingProbeAccountInvalid)
	})

	t.Run("SkipCreateDefaults preserves backup state without silently enabling switches", func(t *testing.T) {
		repo := &upstreamBillingProbeAccountRepo{}
		svc := &adminServiceImpl{accountRepo: repo}
		disabled := false
		manualRate := 1.75

		restored, err := svc.CreateAccount(context.Background(), &CreateAccountInput{
			Name:                 "restored-legacy-key",
			Platform:             PlatformOpenAI,
			Type:                 AccountTypeAPIKey,
			Credentials:          map[string]any{"api_key": "local-test-val"},
			RateMultiplier:       &manualRate,
			ProbeEnabled:         &disabled,
			RateSyncEnabled:      &disabled,
			SkipDefaultGroupBind: true,
			SkipCreateDefaults:   true,
		})
		require.NoError(t, err)
		require.False(t, restored.IsPoolMode())
		require.NotContains(t, restored.Credentials, "pool_mode")
		require.Equal(t, false, restored.Extra[UpstreamBillingProbeEnabledExtraKey])
		require.Equal(t, false, restored.Extra[UpstreamBillingRateSyncEnabledExtraKey])
		require.NotContains(t, restored.Extra, UpstreamBalanceAlertExtraKey)
		require.NotContains(t, restored.Extra, UpstreamRateGuardExtraKey)
		require.NotNil(t, restored.RateMultiplier)
		require.Equal(t, 1.75, *restored.RateMultiplier)
	})
}

func TestCreateOwnerSelfOperatedAccount_APIKeyDefaultsMatrixAndOptOuts(t *testing.T) {
	subID := int64(701)
	subsite := &Subsite{ID: subID, OwnerUserID: 7001, Status: SubsiteStatusActive}

	t.Run("default matrix enables pool/probe/rate-sync/alert and leaves guards off even with nil Extra", func(t *testing.T) {
		repo := newM2ProbeConsoleAccountRepo()
		consoleSvc := NewSubsiteConsoleService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		consoleSvc.SetSelfOperatedDeps(repo, nil, nil)

		created, err := consoleSvc.CreateOwnerSelfOperatedAccount(context.Background(), subsite, 7001, SubsiteSelfOperatedAccountCreateInput{
			Name:        "Subsite Relay",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "local-test-val", "base_url": "https://api.openai.com"},
		})
		require.NoError(t, err)
		require.True(t, created.IsPoolMode())
		require.Equal(t, true, created.Extra[UpstreamBillingProbeEnabledExtraKey])
		require.Equal(t, true, created.Extra[UpstreamBillingRateSyncEnabledExtraKey])
		alertCfg, ok := UpstreamBalanceAlertConfigFromExtra(created.Extra)
		require.True(t, ok)
		require.True(t, alertCfg.Enabled)
		require.NotNil(t, alertCfg.Threshold)
		require.Equal(t, UpstreamBalanceAlertDefaultThreshold, *alertCfg.Threshold)
		require.False(t, alertCfg.AutoPauseEnabled)
		require.False(t, alertCfg.AutoResumeEnabled)
		require.NotContains(t, created.Extra, UpstreamRateGuardExtraKey)
	})

	t.Run("explicit false opt-outs are preserved on subsite create", func(t *testing.T) {
		repo := newM2ProbeConsoleAccountRepo()
		consoleSvc := NewSubsiteConsoleService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		consoleSvc.SetSelfOperatedDeps(repo, nil, nil)
		disabled := false

		created, err := consoleSvc.CreateOwnerSelfOperatedAccount(context.Background(), subsite, 7001, SubsiteSelfOperatedAccountCreateInput{
			Name:     "Subsite OptOut",
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":   "local-test-val",
				"base_url":  "https://api.anthropic.com",
				"pool_mode": false,
			},
			Extra: map[string]any{
				UpstreamBalanceAlertExtraKey: map[string]any{"enabled": false},
			},
			ProbeEnabled:    &disabled,
			RateSyncEnabled: &disabled,
		})
		require.NoError(t, err)
		require.False(t, created.IsPoolMode())
		require.Equal(t, false, created.Credentials["pool_mode"])
		require.Equal(t, false, created.Extra[UpstreamBillingProbeEnabledExtraKey])
		require.Equal(t, false, created.Extra[UpstreamBillingRateSyncEnabledExtraKey])
		alertCfg, ok := UpstreamBalanceAlertConfigFromExtra(created.Extra)
		require.True(t, ok)
		require.False(t, alertCfg.Enabled)
		require.NotContains(t, created.Extra, UpstreamRateGuardExtraKey)
	})

	t.Run("non-API-key subsite account does not get API-key defaults", func(t *testing.T) {
		repo := newM2ProbeConsoleAccountRepo()
		consoleSvc := NewSubsiteConsoleService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		consoleSvc.SetSelfOperatedDeps(repo, nil, nil)

		created, err := consoleSvc.CreateOwnerSelfOperatedAccount(context.Background(), subsite, 7001, SubsiteSelfOperatedAccountCreateInput{
			Name:     "Subsite Bedrock",
			Platform: PlatformAnthropic,
			Type:     AccountTypeBedrock,
			Credentials: map[string]any{
				"auth_mode":             "sigv4",
				"aws_region":            "us-east-1",
				"aws_access_key_id":     "AKIA",
				"aws_secret_access_key": "SEC",
			},
		})
		require.NoError(t, err)
		require.False(t, created.IsPoolMode())
		require.NotContains(t, created.Credentials, "pool_mode")
		require.NotContains(t, created.Extra, UpstreamBillingProbeEnabledExtraKey)
		require.NotContains(t, created.Extra, UpstreamBillingRateSyncEnabledExtraKey)
		require.NotContains(t, created.Extra, UpstreamBalanceAlertExtraKey)
		require.NotContains(t, created.Extra, UpstreamRateGuardExtraKey)
	})

	t.Run("manual rate_multiplier with omitted rate_sync_enabled defaults rate_sync to false while keeping probe on", func(t *testing.T) {
		manualRate := 1.75
		// Main-site CreateAccount
		mainRepo := &upstreamBillingProbeAccountRepo{}
		adminSvc := &adminServiceImpl{accountRepo: mainRepo}
		mainCreated, err := adminSvc.CreateAccount(context.Background(), &CreateAccountInput{
			Name:                 "manual-rate-main",
			Platform:             PlatformOpenAI,
			Type:                 AccountTypeAPIKey,
			Credentials:          map[string]any{"api_key": "local-test-val"},
			RateMultiplier:       &manualRate,
			SkipDefaultGroupBind: true,
		})
		require.NoError(t, err)
		require.Equal(t, true, mainCreated.Extra[UpstreamBillingProbeEnabledExtraKey])
		require.Equal(t, false, mainCreated.Extra[UpstreamBillingRateSyncEnabledExtraKey])
		require.NotNil(t, mainCreated.RateMultiplier)
		require.Equal(t, 1.75, *mainCreated.RateMultiplier)

		// Explicit rate_sync_enabled=true is still respected even when rate_multiplier is provided.
		explicitTrue := true
		mainExplicit, err := adminSvc.CreateAccount(context.Background(), &CreateAccountInput{
			Name:                 "explicit-sync-main",
			Platform:             PlatformOpenAI,
			Type:                 AccountTypeAPIKey,
			Credentials:          map[string]any{"api_key": "local-test-val"},
			RateMultiplier:       &manualRate,
			RateSyncEnabled:      &explicitTrue,
			SkipDefaultGroupBind: true,
		})
		require.NoError(t, err)
		require.Equal(t, true, mainExplicit.Extra[UpstreamBillingProbeEnabledExtraKey])
		require.Equal(t, true, mainExplicit.Extra[UpstreamBillingRateSyncEnabledExtraKey])

		// Subsite CreateOwnerSelfOperatedAccount
		subRepo := newM2ProbeConsoleAccountRepo()
		consoleSvc := NewSubsiteConsoleService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		consoleSvc.SetSelfOperatedDeps(subRepo, nil, nil)
		subCreated, err := consoleSvc.CreateOwnerSelfOperatedAccount(context.Background(), subsite, 7001, SubsiteSelfOperatedAccountCreateInput{
			Name:           "manual-rate-subsite",
			Platform:       PlatformAnthropic,
			Type:           AccountTypeAPIKey,
			Credentials:    map[string]any{"api_key": "local-test-val", "base_url": "https://api.anthropic.com"},
			RateMultiplier: &manualRate,
		})
		require.NoError(t, err)
		require.Equal(t, true, subCreated.Extra[UpstreamBillingProbeEnabledExtraKey])
		require.Equal(t, false, subCreated.Extra[UpstreamBillingRateSyncEnabledExtraKey])
		require.NotNil(t, subCreated.RateMultiplier)
		require.Equal(t, 1.75, *subCreated.RateMultiplier)
	})
}

type stubCreateDefaultsInvalidationBus struct {
	published int
}

func (b *stubCreateDefaultsInvalidationBus) PublishSettingsChanged(_ context.Context) error {
	b.published++
	return nil
}

func (b *stubCreateDefaultsInvalidationBus) SubscribeSettingsChanged(_ context.Context, _ func()) error {
	return nil
}

func TestAPIKeyAccountCreateDefaults_SettingsPersistenceValidationAndAutoApply(t *testing.T) {
	settingRepo := &stubModelWhitelistAutoSyncSettingRepo{values: map[string]string{}}
	bus := &stubCreateDefaultsInvalidationBus{}
	settingSvc := NewSettingService(settingRepo, nil)
	settingSvc.SetSettingsCacheInvalidationBus(bus)

	// Absent setting returns #1257-compatible defaults.
	loaded, err := settingSvc.GetAPIKeyAccountCreateDefaults(context.Background())
	require.NoError(t, err)
	require.True(t, loaded.PoolModeEnabled)
	require.Equal(t, 3, loaded.PoolModeRetryCount)
	require.True(t, loaded.UpstreamBillingProbeEnabled)
	require.True(t, loaded.UpstreamBillingRateSyncEnabled)
	require.True(t, loaded.UpstreamBalanceAlertEnabled)
	require.Equal(t, 10.0, loaded.UpstreamBalanceAlertThreshold)
	require.False(t, loaded.UpstreamRateGuardEnabled)

	// Boundary validation rejects invalid configurations.
	badCases := []*APIKeyAccountCreateDefaults{
		func() *APIKeyAccountCreateDefaults {
			d := DefaultAPIKeyAccountCreateDefaults()
			d.PoolModeRetryCount = 11
			return d
		}(),
		func() *APIKeyAccountCreateDefaults {
			d := DefaultAPIKeyAccountCreateDefaults()
			d.PoolModeRetryCount = -1
			return d
		}(),
		func() *APIKeyAccountCreateDefaults {
			d := DefaultAPIKeyAccountCreateDefaults()
			d.UpstreamBillingProbeEnabled = false
			d.UpstreamBillingRateSyncEnabled = true
			return d
		}(),
		func() *APIKeyAccountCreateDefaults {
			d := DefaultAPIKeyAccountCreateDefaults()
			d.UpstreamBalanceAlertThreshold = -1
			return d
		}(),
		func() *APIKeyAccountCreateDefaults {
			d := DefaultAPIKeyAccountCreateDefaults()
			d.UpstreamBalanceAlertNotifyEmail = false
			d.UpstreamBalanceAlertNotifyBark = false
			return d
		}(),
		func() *APIKeyAccountCreateDefaults {
			d := DefaultAPIKeyAccountCreateDefaults()
			d.UpstreamBalanceAutoPauseEnabled = true
			d.UpstreamBalanceAutoPauseThreshold = nil
			return d
		}(),
		func() *APIKeyAccountCreateDefaults {
			d := DefaultAPIKeyAccountCreateDefaults()
			d.UpstreamRateGuardEnabled = true
			d.UpstreamRateGuardMode = UpstreamRateGuardModeCustom
			d.UpstreamRateGuardMaxRateMultiplier = nil
			return d
		}(),
	}
	for i, tc := range badCases {
		_, vErr := settingSvc.SetAPIKeyAccountCreateDefaults(context.Background(), tc)
		require.Error(t, vErr, "validation case %d must fail", i)
	}
	require.Equal(t, 0, bus.published)

	// Persist customized global defaults and verify Redis settings:changed broadcast.
	autoPauseThreshold := 5.0
	maxGuardRate := 1.6
	custom := &APIKeyAccountCreateDefaults{
		PoolModeEnabled:                      true,
		PoolModeRetryCount:                   5,
		UpstreamBillingProbeEnabled:          true,
		UpstreamBillingRateSyncEnabled:       false,
		UpstreamBalanceAlertEnabled:          true,
		UpstreamBalanceAlertThreshold:        25.5,
		UpstreamBalanceAlertCooldownMinutes:  120,
		UpstreamBalanceAlertNotifyEmail:      true,
		UpstreamBalanceAlertNotifyBark:       false,
		UpstreamBalanceAutoPauseEnabled:      true,
		UpstreamBalanceAutoPauseThreshold:    &autoPauseThreshold,
		UpstreamBalanceAutoPauseConfirmCount: 3,
		UpstreamBalanceAutoResumeEnabled:     true,
		UpstreamRateGuardEnabled:             true,
		UpstreamRateGuardMode:                UpstreamRateGuardModeBoth,
		UpstreamRateGuardMaxRateMultiplier:   &maxGuardRate,
		UpstreamRateGuardAutoResume:          true,
	}
	saved, err := settingSvc.SetAPIKeyAccountCreateDefaults(context.Background(), custom)
	require.NoError(t, err)
	require.Equal(t, 1, bus.published, "SetAPIKeyAccountCreateDefaults must broadcast settings:changed")
	require.Equal(t, 5, saved.PoolModeRetryCount)
	require.Equal(t, 25.5, saved.UpstreamBalanceAlertThreshold)

	// CreateAccount automatically inherits global defaults from SettingService.
	accRepo := &upstreamBillingProbeAccountRepo{}
	adminSvc := &adminServiceImpl{accountRepo: accRepo, settingService: settingSvc}
	created, err := adminSvc.CreateAccount(context.Background(), &CreateAccountInput{
		Name:                 "custom-global-inherit",
		Platform:             PlatformOpenAI,
		Type:                 AccountTypeAPIKey,
		Credentials:          map[string]any{"api_key": "local-test-val", "base_url": "https://relay.example.com/v1"},
		SkipDefaultGroupBind: true,
	})
	require.NoError(t, err)
	require.Equal(t, true, created.Credentials["pool_mode"])
	require.Equal(t, 5, created.Credentials["pool_mode_retry_count"])
	require.Equal(t, true, created.Extra[UpstreamBillingProbeEnabledExtraKey])
	require.Equal(t, false, created.Extra[UpstreamBillingRateSyncEnabledExtraKey])

	alertCfg, ok := UpstreamBalanceAlertConfigFromExtra(created.Extra)
	require.True(t, ok)
	require.True(t, alertCfg.Enabled)
	require.NotNil(t, alertCfg.Threshold)
	require.Equal(t, 25.5, *alertCfg.Threshold)
	require.Equal(t, 120, alertCfg.CooldownMinutes)
	require.True(t, alertCfg.NotifyEmail)
	require.False(t, alertCfg.NotifyBark)
	require.True(t, alertCfg.AutoPauseEnabled)
	require.NotNil(t, alertCfg.AutoPauseThreshold)
	require.Equal(t, 5.0, *alertCfg.AutoPauseThreshold)
	require.Equal(t, 3, alertCfg.AutoPauseConfirmCount)
	require.True(t, alertCfg.AutoResumeEnabled)

	guardCfg, ok := UpstreamRateGuardConfigFromExtra(created.Extra)
	require.True(t, ok)
	require.True(t, guardCfg.Enabled)
	require.Equal(t, UpstreamRateGuardModeBoth, guardCfg.Mode)
	require.NotNil(t, guardCfg.MaxRateMultiplier)
	require.Equal(t, 1.6, *guardCfg.MaxRateMultiplier)

	// Explicit caller overrides still win over global defaults.
	explicitRateSync := true
	overridden, err := adminSvc.CreateAccount(context.Background(), &CreateAccountInput{
		Name:                 "custom-global-override",
		Platform:             PlatformOpenAI,
		Type:                 AccountTypeAPIKey,
		Credentials:          map[string]any{"api_key": "local-test-val", "pool_mode": false},
		RateSyncEnabled:      &explicitRateSync,
		Extra:                map[string]any{UpstreamRateGuardExtraKey: map[string]any{"enabled": false}},
		SkipDefaultGroupBind: true,
	})
	require.NoError(t, err)
	require.Equal(t, false, overridden.Credentials["pool_mode"])
	require.Equal(t, true, overridden.Extra[UpstreamBillingRateSyncEnabledExtraKey])
	overriddenGuard, ok := UpstreamRateGuardConfigFromExtra(overridden.Extra)
	require.True(t, ok)
	require.False(t, overriddenGuard.Enabled)
}
