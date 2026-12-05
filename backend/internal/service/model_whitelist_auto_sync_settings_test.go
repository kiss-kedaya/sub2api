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
