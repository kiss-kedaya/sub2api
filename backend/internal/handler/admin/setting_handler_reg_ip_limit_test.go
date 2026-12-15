//go:build unit

package admin

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUpdateSettingsRegistrationIPLimitPartialAndValidation(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeySiteName:                       "Example Gateway",
		service.SettingKeyRegistrationIPLimitEnabled:     "false",
		service.SettingKeyRegistrationIPLimitCount:       "3",
		service.SettingKeyRegistrationIPLimitWindowHours: "24",
	})

	// Valid partial update persists only the IP limit fields and leaves unrelated settings untouched.
	rec := doUpdateSettings(t, h, map[string]any{
		"registration_ip_limit_enabled":      true,
		"registration_ip_limit_count":        5,
		"registration_ip_limit_window_hours": 0,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "true", repo.values[service.SettingKeyRegistrationIPLimitEnabled])
	require.Equal(t, "5", repo.values[service.SettingKeyRegistrationIPLimitCount])
	require.Equal(t, "0", repo.values[service.SettingKeyRegistrationIPLimitWindowHours])
	require.Equal(t, "Example Gateway", repo.values[service.SettingKeySiteName])

	// Response DTO contains updated values.
	var body struct {
		Data struct {
			RegistrationIPLimitEnabled     bool `json:"registration_ip_limit_enabled"`
			RegistrationIPLimitCount       int  `json:"registration_ip_limit_count"`
			RegistrationIPLimitWindowHours int  `json:"registration_ip_limit_window_hours"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.True(t, body.Data.RegistrationIPLimitEnabled)
	require.Equal(t, 5, body.Data.RegistrationIPLimitCount)
	require.Equal(t, 0, body.Data.RegistrationIPLimitWindowHours)

	// Unrelated partial update preserves IP limit settings.
	rec = doUpdateSettings(t, h, map[string]any{
		"site_name": "Updated Gateway",
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "true", repo.values[service.SettingKeyRegistrationIPLimitEnabled])
	require.Equal(t, "5", repo.values[service.SettingKeyRegistrationIPLimitCount])
	require.Equal(t, "0", repo.values[service.SettingKeyRegistrationIPLimitWindowHours])

	// Out-of-range validation errors.
	for _, tc := range []struct {
		name    string
		payload map[string]any
	}{
		{"count too low", map[string]any{"registration_ip_limit_count": 0}},
		{"count too high", map[string]any{"registration_ip_limit_count": 1001}},
		{"window negative", map[string]any{"registration_ip_limit_window_hours": -1}},
		{"window too high", map[string]any{"registration_ip_limit_window_hours": 8761}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := doUpdateSettings(t, h, tc.payload, nil)
			require.Equal(t, http.StatusBadRequest, rec.Code)
		})
	}
}

func TestDiffSettingsTracksRegistrationIPLimitChanges(t *testing.T) {
	before := &service.SystemSettings{
		RegistrationIPLimitEnabled:     false,
		RegistrationIPLimitCount:       3,
		RegistrationIPLimitWindowHours: 24,
	}
	after := &service.SystemSettings{
		RegistrationIPLimitEnabled:     true,
		RegistrationIPLimitCount:       10,
		RegistrationIPLimitWindowHours: 0,
	}
	changed := diffSettings(before, after, nil, nil, UpdateSettingsRequest{})
	require.Contains(t, changed, "registration_ip_limit_enabled")
	require.Contains(t, changed, "registration_ip_limit_count")
	require.Contains(t, changed, "registration_ip_limit_window_hours")
}
