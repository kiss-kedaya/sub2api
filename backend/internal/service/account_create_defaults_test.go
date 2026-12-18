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
