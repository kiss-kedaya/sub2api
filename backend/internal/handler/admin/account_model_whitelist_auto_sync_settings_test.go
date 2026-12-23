//go:build unit

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubAutoSyncAdminService struct {
	service.AdminService
	account *service.Account
}

func (s *stubAutoSyncAdminService) GetAccount(_ context.Context, _ int64) (*service.Account, error) {
	return s.account, nil
}

type stubAutoSyncSettingRepo struct {
	service.SettingRepository
	values map[string]string
}

func (r *stubAutoSyncSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", service.ErrSettingNotFound
}

func (r *stubAutoSyncSettingRepo) Set(_ context.Context, key, value string) error {
	if r.values == nil {
		r.values = map[string]string{}
	}
	r.values[key] = value
	return nil
}

func TestAccountHandlerModelWhitelistAutoSyncSettingsDefaultsAndValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := NewAccountHandler(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	handler.modelWhitelistAutoSync = service.NewModelWhitelistAutoSyncService(nil, nil)

	router := gin.New()
	router.GET("/admin/accounts/model-whitelist-auto-sync/settings", handler.GetModelWhitelistAutoSyncSettings)
	router.PUT("/admin/accounts/model-whitelist-auto-sync/settings", handler.UpdateModelWhitelistAutoSyncSettings)

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/admin/accounts/model-whitelist-auto-sync/settings", nil))
	require.Equal(t, http.StatusOK, recorder.Code)

	var resp struct {
		Data service.ModelWhitelistAutoSyncSettings `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &resp))
	require.True(t, resp.Data.Enabled)
	require.Equal(t, 1, resp.Data.DefaultIntervalHours)

	// Without SettingService wired, Update returns 503 unavailable cleanly.
	putReq := httptest.NewRequest(http.MethodPut, "/admin/accounts/model-whitelist-auto-sync/settings", bytes.NewBufferString(`{"enabled":false,"default_interval_hours":12}`))
	putReq.Header.Set("Content-Type", "application/json")
	putRec := httptest.NewRecorder()
	router.ServeHTTP(putRec, putReq)
	require.Equal(t, http.StatusServiceUnavailable, putRec.Code)
}

func TestAccountHandlerGetModelWhitelistAutoSyncInheritsGlobalDefaultsWhenUnconfigured(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settingRepo := &stubAutoSyncSettingRepo{
		values: map[string]string{
			service.SettingKeyModelWhitelistAutoSyncSettings: `{"enabled":true,"default_interval_hours":12}`,
		},
	}
	settingSvc := service.NewSettingService(settingRepo, nil)
	autoSyncSvc := service.NewModelWhitelistAutoSyncService(nil, nil)
	autoSyncSvc.SetSettingService(settingSvc)

	adminSvc := &stubAutoSyncAdminService{
		account: &service.Account{
			ID:    42,
			Type:  service.AccountTypeAPIKey,
			Extra: map[string]any{},
		},
	}
	handler := NewAccountHandler(adminSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	handler.modelWhitelistAutoSync = autoSyncSvc

	router := gin.New()
	router.GET("/admin/accounts/:id/model-whitelist-auto-sync", handler.GetModelWhitelistAutoSync)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/accounts/42/model-whitelist-auto-sync", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Data struct {
			HasConfig      bool                                     `json:"has_config"`
			Supported      bool                                     `json:"supported"`
			Config         service.ModelWhitelistAutoSyncConfigView `json:"config"`
			GlobalSettings *service.ModelWhitelistAutoSyncSettings  `json:"global_settings"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.True(t, resp.Data.Supported)
	require.False(t, resp.Data.HasConfig)
	require.True(t, resp.Data.Config.Enabled, "unconfigured apikey account defaults to enabled")
	require.Equal(t, 12, resp.Data.Config.IntervalHours, "unconfigured apikey account reflects global default_interval_hours")
	require.NotNil(t, resp.Data.GlobalSettings)
	require.Equal(t, 12, resp.Data.GlobalSettings.DefaultIntervalHours)
}

func TestAccountHandlerCreateDefaultsAndGlobalAutoSyncDefaultDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settingRepo := &stubAutoSyncSettingRepo{
		values: map[string]string{
			service.SettingKeyModelWhitelistAutoSyncSettings: `{"enabled":true,"default_enabled":false,"default_interval_hours":8}`,
		},
	}
	settingSvc := service.NewSettingService(settingRepo, nil)
	autoSyncSvc := service.NewModelWhitelistAutoSyncService(nil, nil)
	autoSyncSvc.SetSettingService(settingSvc)

	adminSvc := &stubAutoSyncAdminService{
		account: &service.Account{
			ID:    43,
			Type:  service.AccountTypeAPIKey,
			Extra: map[string]any{},
		},
	}
	handler := NewAccountHandler(adminSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	handler.modelWhitelistAutoSync = autoSyncSvc
	handler.SetCodexTicketSettings(settingSvc)

	router := gin.New()
	router.GET("/admin/accounts/create-defaults", handler.GetAPIKeyAccountCreateDefaults)
	router.PUT("/admin/accounts/create-defaults", handler.UpdateAPIKeyAccountCreateDefaults)
	router.GET("/admin/accounts/:id/model-whitelist-auto-sync", handler.GetModelWhitelistAutoSync)

	// 1. Unconfigured account reflects global default_enabled=false and default_interval_hours=8.
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/accounts/43/model-whitelist-auto-sync", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var statusResp struct {
		Data struct {
			HasConfig bool                                     `json:"has_config"`
			Config    service.ModelWhitelistAutoSyncConfigView `json:"config"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &statusResp))
	require.False(t, statusResp.Data.HasConfig)
	require.False(t, statusResp.Data.Config.Enabled)
	require.True(t, statusResp.Data.Config.UseGlobalDefaultInterval)
	require.Equal(t, 8, statusResp.Data.Config.IntervalHours)

	// 2. GET /create-defaults returns built-in defaults before customization.
	getDefRec := httptest.NewRecorder()
	router.ServeHTTP(getDefRec, httptest.NewRequest(http.MethodGet, "/admin/accounts/create-defaults", nil))
	require.Equal(t, http.StatusOK, getDefRec.Code)
	var getDefResp struct {
		Data service.APIKeyAccountCreateDefaults `json:"data"`
	}
	require.NoError(t, json.Unmarshal(getDefRec.Body.Bytes(), &getDefResp))
	require.True(t, getDefResp.Data.PoolModeEnabled)
	require.Equal(t, 10.0, getDefResp.Data.UpstreamBalanceAlertThreshold)

	// 3. PUT /create-defaults persists updated defaults and validates bad payloads.
	putBody := `{"pool_mode_enabled":false,"pool_mode_retry_count":2,"upstream_billing_probe_enabled":true,"upstream_billing_rate_sync_enabled":false,"upstream_balance_alert_enabled":true,"upstream_balance_alert_threshold":30,"upstream_balance_alert_cooldown_minutes":90,"upstream_balance_alert_notify_email":true,"upstream_balance_alert_notify_bark":false,"upstream_balance_auto_pause_enabled":false,"upstream_balance_auto_pause_confirm_count":2,"upstream_balance_auto_resume_enabled":false,"upstream_rate_guard_enabled":false,"upstream_rate_guard_mode":"selling_price","upstream_rate_guard_auto_resume":true}`
	putReq := httptest.NewRequest(http.MethodPut, "/admin/accounts/create-defaults", bytes.NewBufferString(putBody))
	putReq.Header.Set("Content-Type", "application/json")
	putRec := httptest.NewRecorder()
	router.ServeHTTP(putRec, putReq)
	require.Equal(t, http.StatusOK, putRec.Code)
	var putResp struct {
		Data service.APIKeyAccountCreateDefaults `json:"data"`
	}
	require.NoError(t, json.Unmarshal(putRec.Body.Bytes(), &putResp))
	require.False(t, putResp.Data.PoolModeEnabled)
	require.Equal(t, 30.0, putResp.Data.UpstreamBalanceAlertThreshold)

	badReq := httptest.NewRequest(http.MethodPut, "/admin/accounts/create-defaults", bytes.NewBufferString(`{"pool_mode_retry_count":99}`))
	badReq.Header.Set("Content-Type", "application/json")
	badRec := httptest.NewRecorder()
	router.ServeHTTP(badRec, badReq)
	require.Equal(t, http.StatusBadRequest, badRec.Code)
}
