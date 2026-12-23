//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type stubModelWhitelistAutoSyncSettingRepo struct {
	SettingRepository
	values map[string]string
}

func (r *stubModelWhitelistAutoSyncSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", ErrSettingNotFound
}

func (r *stubModelWhitelistAutoSyncSettingRepo) Set(_ context.Context, key, value string) error {
	if r.values == nil {
		r.values = map[string]string{}
	}
	r.values[key] = value
	return nil
}

type stubDueAutoSyncRepo struct {
	AccountRepository
	listCalled bool
}

func (r *stubDueAutoSyncRepo) ListDueModelWhitelistAutoSyncAccounts(_ context.Context, _ time.Time, _ int) ([]Account, error) {
	r.listCalled = true
	return nil, nil
}

func TestModelWhitelistAutoSyncSettingsDefaultsAndValidation(t *testing.T) {
	repo := &stubModelWhitelistAutoSyncSettingRepo{values: map[string]string{}}
	settingSvc := &SettingService{settingRepo: repo}

	settings, err := settingSvc.GetModelWhitelistAutoSyncSettings(context.Background())
	require.NoError(t, err)
	require.True(t, settings.Enabled)
	require.Equal(t, 1, settings.DefaultIntervalHours)

	require.Error(t, settingSvc.SetModelWhitelistAutoSyncSettings(context.Background(), &ModelWhitelistAutoSyncSettings{
		Enabled:              true,
		DefaultIntervalHours: 0,
	}))
	require.Error(t, settingSvc.SetModelWhitelistAutoSyncSettings(context.Background(), &ModelWhitelistAutoSyncSettings{
		Enabled:              true,
		DefaultIntervalHours: 721,
	}))

	require.NoError(t, settingSvc.SetModelWhitelistAutoSyncSettings(context.Background(), &ModelWhitelistAutoSyncSettings{
		Enabled:              false,
		DefaultIntervalHours: 12,
	}))
	loaded, err := settingSvc.GetModelWhitelistAutoSyncSettings(context.Background())
	require.NoError(t, err)
	require.False(t, loaded.Enabled)
	require.Equal(t, 12, loaded.DefaultIntervalHours)
}

func TestModelWhitelistAutoSyncRunDueRespectsGlobalToggle(t *testing.T) {
	settingRepo := &stubModelWhitelistAutoSyncSettingRepo{
		values: map[string]string{
			SettingKeyModelWhitelistAutoSyncSettings: `{"enabled":false,"default_interval_hours":6}`,
		},
	}
	settingSvc := &SettingService{settingRepo: settingRepo}
	accRepo := &stubDueAutoSyncRepo{}

	svc := NewModelWhitelistAutoSyncService(accRepo, nil)
	svc.SetSettingService(settingSvc)

	require.NoError(t, svc.RunDue(context.Background()))
	require.False(t, accRepo.listCalled, "RunDue must skip scanning when global toggle is disabled")
}

func TestModelWhitelistAutoSyncConfigUsesGlobalDefaultInterval(t *testing.T) {
	enabled, interval, ok := modelWhitelistAutoSyncConfigWithDefault(nil, 24)
	require.True(t, ok)
	require.True(t, enabled)
	require.Equal(t, 24*time.Hour, interval)

	// Per-account explicit interval_hours still takes precedence over global default.
	enabled, interval, ok = modelWhitelistAutoSyncConfigWithDefault(map[string]any{
		ModelWhitelistAutoSyncExtraKey: map[string]any{
			"enabled":        true,
			"interval_hours": 6,
		},
	}, 24)
	require.True(t, ok)
	require.True(t, enabled)
	require.Equal(t, 6*time.Hour, interval)
}

type stubAutoSyncEndToEndRepo struct {
	AccountRepository
	account       *Account
	appliedNext   map[string]string
	updatedExtras []map[string]any
}

func (r *stubAutoSyncEndToEndRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	if r.account == nil || r.account.ID != id {
		return nil, ErrAccountNotFound
	}
	cp := *r.account
	cp.Credentials = cloneMap(r.account.Credentials)
	cp.Extra = cloneMap(r.account.Extra)
	return &cp, nil
}

func (r *stubAutoSyncEndToEndRepo) UpdateAccountModelMappingCAS(_ context.Context, _ *Account, _, next map[string]string, _ map[string]any) (bool, error) {
	r.appliedNext = next
	return true, nil
}

func (r *stubAutoSyncEndToEndRepo) UpdateExtra(_ context.Context, _ int64, updates map[string]any) error {
	r.updatedExtras = append(r.updatedExtras, updates)
	return nil
}

type stubAutoSyncFetcher struct {
	models []string
}

func (f *stubAutoSyncFetcher) FetchUpstreamSupportedModels(context.Context, *Account) ([]string, error) {
	return f.models, nil
}

func TestModelWhitelistAutoSyncRunNowAppliesWithNonOneHourGlobalDefault(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	settingRepo := &stubModelWhitelistAutoSyncSettingRepo{
		values: map[string]string{
			SettingKeyModelWhitelistAutoSyncSettings: `{"enabled":true,"default_interval_hours":24}`,
		},
	}
	settingSvc := &SettingService{settingRepo: settingRepo}
	accRepo := &stubAutoSyncEndToEndRepo{
		account: &Account{
			ID:     55,
			Type:   AccountTypeAPIKey,
			Status: StatusActive,
			Credentials: map[string]any{
				"base_url": "https://upstream.example.test",
			},
			Extra: map[string]any{},
		},
	}
	svc := NewModelWhitelistAutoSyncService(accRepo, &stubAutoSyncFetcher{models: []string{"gpt-5", "claude-sonnet-4-5"}})
	svc.SetSettingService(settingSvc)
	svc.now = func() time.Time { return now }

	res, err := svc.RunNow(context.Background(), 55)
	require.NoError(t, err)
	require.True(t, res.Applied, "unconfigured account with 24h global default must apply without false concurrent_edit")
	require.Empty(t, res.SkippedReason)
	require.Equal(t, map[string]string{"claude-sonnet-4-5": "claude-sonnet-4-5", "gpt-5": "gpt-5"}, accRepo.appliedNext)
	require.NotNil(t, res.State)
	require.NotNil(t, res.State.NextRunAt)
	require.Equal(t, now.Add(24*time.Hour), *res.State.NextRunAt)
}

type stubAutoSyncDefaultsApplierRepo struct {
	stubAutoSyncEndToEndRepo
	applyCalls        int
	lastDefaultHours  int
	lastResetOverride bool
	returnAffected    int64
}

func (r *stubAutoSyncDefaultsApplierRepo) ApplyModelWhitelistAutoSyncGlobalDefaults(_ context.Context, _ time.Time, defaultHours int, resetOverrides bool) (int64, error) {
	r.applyCalls++
	r.lastDefaultHours = defaultHours
	r.lastResetOverride = resetOverrides
	return r.returnAffected, nil
}

type stubProbeDefaultsApplierRepo struct {
	AccountRepository
	applyCalls        int
	lastRateMinutes   int
	lastBalMinutes    int
	lastResetOverride bool
	returnAffected    int64
}

func (r *stubProbeDefaultsApplierRepo) ApplyUpstreamBillingProbeGlobalIntervals(_ context.Context, _ time.Time, rateMinutes, balanceMinutes int, resetOverrides bool) (int64, error) {
	r.applyCalls++
	r.lastRateMinutes = rateMinutes
	r.lastBalMinutes = balanceMinutes
	r.lastResetOverride = resetOverrides
	return r.returnAffected, nil
}

func TestModelWhitelistAutoSyncDefaultEnabledAndGlobalIntervalFollow(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	bus := &stubCreateDefaultsInvalidationBus{}
	settingRepo := &stubModelWhitelistAutoSyncSettingRepo{values: map[string]string{}}
	settingSvc := NewSettingService(settingRepo, nil)
	settingSvc.SetSettingsCacheInvalidationBus(bus)

	// Persist default_enabled=false, default_interval_hours=6 and check Redis broadcast + auto-tighten.
	applierRepo := &stubAutoSyncDefaultsApplierRepo{
		stubAutoSyncEndToEndRepo: stubAutoSyncEndToEndRepo{
			account: &Account{
				ID:          70,
				Type:        AccountTypeAPIKey,
				Status:      StatusActive,
				Credentials: map[string]any{"base_url": "https://upstream.example.test"},
				Extra:       map[string]any{},
			},
		},
		returnAffected: 3,
	}
	svc := NewModelWhitelistAutoSyncService(applierRepo, &stubAutoSyncFetcher{models: []string{"gpt-5"}})
	svc.SetSettingService(settingSvc)
	svc.now = func() time.Time { return now }

	disabled := false
	require.NoError(t, svc.UpdateSettings(context.Background(), &ModelWhitelistAutoSyncSettings{
		Enabled:              true,
		DefaultEnabled:       &disabled,
		DefaultIntervalHours: 6,
	}))
	require.Equal(t, 1, bus.published, "SetModelWhitelistAutoSyncSettings must broadcast settings:changed")
	require.Equal(t, 1, applierRepo.applyCalls)
	require.Equal(t, 6, applierRepo.lastDefaultHours)
	require.False(t, applierRepo.lastResetOverride)

	// Unconfigured account skips when default_enabled=false.
	resSkipped, err := svc.RunNow(context.Background(), 70)
	require.NoError(t, err)
	require.False(t, resSkipped.Applied)
	require.Equal(t, ModelWhitelistAutoSyncSkipDisabled, resSkipped.SkippedReason)

	// Explicit enabled=true + use_global_default_interval=true runs and follows global default_interval_hours (6h).
	applierRepo.account.Extra = map[string]any{
		ModelWhitelistAutoSyncExtraKey: map[string]any{
			"enabled":                     true,
			"use_global_default_interval": true,
			"mode":                        "whitelist",
		},
	}
	resFollow, err := svc.RunNow(context.Background(), 70)
	require.NoError(t, err)
	require.True(t, resFollow.Applied)
	require.NotNil(t, resFollow.State)
	require.NotNil(t, resFollow.State.NextRunAt)
	require.Equal(t, now.Add(6*time.Hour), *resFollow.State.NextRunAt)

	// Explicit per-account interval_hours=18 stays independent of global default_interval_hours.
	applierRepo.account.Extra = map[string]any{
		ModelWhitelistAutoSyncExtraKey: map[string]any{
			"enabled":        true,
			"interval_hours": 18,
			"mode":           "whitelist",
		},
	}
	resOverride, err := svc.RunNow(context.Background(), 70)
	require.NoError(t, err)
	require.True(t, resOverride.Applied)
	require.Equal(t, now.Add(18*time.Hour), *resOverride.State.NextRunAt)

	// Explicit ApplyGlobalDefaults(resetOverrides=true) delegates and returns affected count.
	affected, err := svc.ApplyGlobalDefaults(context.Background(), true)
	require.NoError(t, err)
	require.Equal(t, int64(3), affected)
	require.True(t, applierRepo.lastResetOverride)
}

func TestClampModelWhitelistAutoSyncStateNextRunAt(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

	// Tightens far-future next_run_at when global interval decreases from 24h to 2h.
	clamped, changed := ClampModelWhitelistAutoSyncStateNextRunAt(map[string]any{
		"last_run_at": now.Add(-1 * time.Hour).Format(time.RFC3339),
		"next_run_at": now.Add(23 * time.Hour).Format(time.RFC3339),
	}, 2, now)
	require.True(t, changed)
	require.Equal(t, now.Add(1*time.Hour).Format(time.RFC3339), clamped["next_run_at"])

	// Clamps to now if last_run_at + newInterval already passed.
	clampedNow, changedNow := ClampModelWhitelistAutoSyncStateNextRunAt(map[string]any{
		"last_run_at": now.Add(-5 * time.Hour).Format(time.RFC3339),
		"next_run_at": now.Add(19 * time.Hour).Format(time.RFC3339),
	}, 2, now)
	require.True(t, changedNow)
	require.Equal(t, now.Format(time.RFC3339), clampedNow["next_run_at"])

	// Active failure backoff is preserved untouched.
	_, changedBackoff := ClampModelWhitelistAutoSyncStateNextRunAt(map[string]any{
		"last_run_at":          now.Add(-10 * time.Minute).Format(time.RFC3339),
		"next_run_at":          now.Add(6 * time.Hour).Format(time.RFC3339),
		"consecutive_failures": 3,
	}, 1, now)
	require.False(t, changedBackoff)

	// Does not lengthen next_run_at when global interval increases.
	_, changedLonger := ClampModelWhitelistAutoSyncStateNextRunAt(map[string]any{
		"last_run_at": now.Add(-10 * time.Minute).Format(time.RFC3339),
		"next_run_at": now.Add(50 * time.Minute).Format(time.RFC3339),
	}, 12, now)
	require.False(t, changedLonger)
}

func TestUpstreamBillingProbeUpdateSettingsBroadcastsAndAppliesDefaults(t *testing.T) {
	bus := &stubCreateDefaultsInvalidationBus{}
	settingRepo := &stubModelWhitelistAutoSyncSettingRepo{values: map[string]string{}}
	settingSvc := NewSettingService(settingRepo, nil)
	settingSvc.SetSettingsCacheInvalidationBus(bus)

	probeRepo := &stubProbeDefaultsApplierRepo{returnAffected: 4}
	probeSvc := NewUpstreamBillingProbeService(probeRepo, nil, settingSvc)

	require.NoError(t, probeSvc.UpdateSettings(context.Background(), &UpstreamBillingProbeSettings{
		Enabled:                true,
		IntervalMinutes:        15,
		BalanceIntervalMinutes: 10,
	}))
	require.Equal(t, 1, bus.published, "SetUpstreamBillingProbeSettings must broadcast settings:changed")
	require.Equal(t, 1, probeRepo.applyCalls)
	require.Equal(t, 15, probeRepo.lastRateMinutes)
	require.Equal(t, 10, probeRepo.lastBalMinutes)
	require.False(t, probeRepo.lastResetOverride)

	affected, err := probeSvc.ApplyGlobalDefaults(context.Background(), true)
	require.NoError(t, err)
	require.Equal(t, int64(4), affected)
	require.True(t, probeRepo.lastResetOverride)
}
