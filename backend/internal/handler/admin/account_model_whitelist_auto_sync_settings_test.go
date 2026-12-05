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
