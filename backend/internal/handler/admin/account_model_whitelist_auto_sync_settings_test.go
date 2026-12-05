//go:build unit

package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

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
