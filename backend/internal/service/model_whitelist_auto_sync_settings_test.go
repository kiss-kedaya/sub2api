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
