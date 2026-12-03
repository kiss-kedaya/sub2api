//go:build unit

package routes

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type m2RouteSettingRepo struct {
	service.SettingRepository
	vals map[string]string
}

func (r *m2RouteSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.vals[key]; ok {
		return v, nil
	}
	return "", service.ErrSettingNotFound
}

func (r *m2RouteSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.vals[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func TestSubsiteAdminM2Routes_RegistrationStepUpAndGuards(t *testing.T) {
	gin.SetMode(gin.TestMode)

	owner := &service.User{
		ID:          101,
		Email:       "owner-m2@example.test",
		Role:        service.RoleUser,
		Status:      service.StatusActive,
		TotpEnabled: true,
		Concurrency: 5,
	}
	cfg := &config.Config{
		JWT: config.JWTConfig{
			Secret:                   "test-jwt-secret-32bytes-long!!!",
			AccessTokenExpireMinutes: 60,
		},
	}
	userRepo := &routeTestUserRepo{users: map[int64]*service.User{owner.ID: owner}}
	authSvc := service.NewAuthService(nil, userRepo, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	userSvc := service.NewUserService(userRepo, nil, nil, nil)
	jwtMW := middleware.NewJWTAuthMiddleware(authSvc, userSvc, nil, nil)

	subRepo := &m1RouteTestSubsiteRepo{
		routeTestSubsiteRepo: &routeTestSubsiteRepo{
			subsite: &service.Subsite{
				ID:          77,
				OwnerUserID: owner.ID,
				Status:      service.SubsiteStatusActive,
				SiteName:    "M2 Route Sub",
			},
		},
	}
	subSvc := service.NewSubsiteService(subRepo, cfg, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, nil)

	settingRepo := &m2RouteSettingRepo{
		vals: map[string]string{
			service.SettingKeyChannelMonitorEnabled: "true",
			service.SettingKeyChannelMonitorMode:    "v1",
		},
	}
	settingSvc := service.NewSettingService(settingRepo, cfg)

	allowStepUp := false
	stepUpMW := middleware.SubsiteOwnerStepUpMiddleware(func(c *gin.Context) {
		if !allowStepUp {
			middleware.AbortWithError(c, http.StatusForbidden, "STEP_UP_REQUIRED", "Step-up verification required")
			return
		}
		c.Next()
	})
	ownerAuthMW := middleware.NewSubsiteOwnerAuthMiddleware(subSvc)

	subHandler := handler.NewSubsiteAdminHandler(consoleSvc)
	subHandler.SetChannelMonitorV2Deps(nil, settingSvc)
	h := &handler.Handlers{SubsiteAdmin: subHandler}

	r := gin.New()
	v1 := r.Group("/api/v1")
	RegisterSubsiteAdminRoutesWithSettings(v1, h, jwtMW, nil, ownerAuthMW, stepUpMW, nil, settingSvc)

	token, err := authSvc.GenerateToken(context.Background(), owner)
	require.NoError(t, err)

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		r.ServeHTTP(w, req)
		return w
	}

	// 1. Step-Up gated M2 routes must return 403 STEP_UP_REQUIRED before handler logic.
	stepUpCases := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts/1/models/sync-upstream", map[string]any{}},
		{http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts/models/sync-upstream-preview", map[string]any{"platform": "openai", "type": "apikey", "api_key": "test-key-must-not-leak"}},
		{http.MethodPut, "/api/v1/subsite-admin/self-operated/accounts/1/upstream-billing-probe", map[string]any{"enabled": true}},
		{http.MethodPost, "/api/v1/subsite-admin/self-operated/channels", map[string]any{"name": "ch"}},
		{http.MethodPut, "/api/v1/subsite-admin/self-operated/channels/1", map[string]any{"name": "ch"}},
		{http.MethodDelete, "/api/v1/subsite-admin/self-operated/channels/1", nil},
	}
	for _, tc := range stepUpCases {
		w := doReq(tc.method, tc.path, tc.body)
		require.Equal(t, http.StatusForbidden, w.Code, "expected stepUp 403 on %s %s", tc.method, tc.path)
		require.Contains(t, w.Body.String(), "STEP_UP_REQUIRED", tc.path)
	}

	// 1b. Non-step-up M2 routes (matching adminroutepolicy ClassSecretFree / read-only GET)
	// must be registered and NOT blocked by step-up when allowStepUp == false.
	registeredRoutes := make(map[string]struct{})
	for _, rt := range r.Routes() {
		registeredRoutes[rt.Method+" "+rt.Path] = struct{}{}
	}
	nonStepUpRoutes := []struct {
		method      string
		routePath   string
		requestPath string
		body        any
	}{
		{http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts/:id/test", "/api/v1/subsite-admin/self-operated/accounts/1/test", map[string]any{}},
		{http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts/:id/upstream-billing-probe", "/api/v1/subsite-admin/self-operated/accounts/1/upstream-billing-probe", map[string]any{}},
		{http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts/upstream-billing-probe/batch", "/api/v1/subsite-admin/self-operated/accounts/upstream-billing-probe/batch", map[string]any{"account_ids": []int64{1}}},
		{http.MethodGet, "/api/v1/subsite-admin/self-operated/channels/pricing/sync-models", "/api/v1/subsite-admin/self-operated/channels/pricing/sync-models", nil},
	}
	for _, tc := range nonStepUpRoutes {
		require.Contains(t, registeredRoutes, tc.method+" "+tc.routePath)
		w := doReq(tc.method, tc.requestPath, tc.body)
		require.NotEqual(t, http.StatusNotFound, w.Code, "expected route %s %s to be registered", tc.method, tc.requestPath)
		require.NotEqual(t, http.StatusForbidden, w.Code, "route %s %s must not require step-up", tc.method, tc.requestPath)
		require.NotContains(t, w.Body.String(), "STEP_UP_REQUIRED", tc.requestPath)
	}

	// 2. Global upstream-billing-probe settings routes must NEVER be exposed on subsite-admin.
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		w := doReq(method, "/api/v1/subsite-admin/self-operated/accounts/upstream-billing-probe/settings", nil)
		require.Equal(t, http.StatusNotFound, w.Code, "global probe settings must not be mounted on subsite-admin")
	}

	// 3. Subsite self-operated monitor V2 routes are decoupled from main-site channel_monitor_mode:
	// even when main-site channel_monitor_mode is unset or "v1", requests pass straight to the
	// subsite monitor handler (which returns 503 here because channelMonitorV2Svc is nil in this route test).
	w := doReq(http.MethodGet, "/api/v1/subsite-admin/self-operated/channel-monitor-v2/dimensions", nil)
	require.NotEqual(t, http.StatusNotFound, w.Code)
	require.NotContains(t, w.Body.String(), "CHANNEL_MONITOR_MODE_MISMATCH")
	require.Equal(t, http.StatusServiceUnavailable, w.Code)

	settingRepo.vals[service.SettingKeyChannelMonitorMode] = "v1"
	w = doReq(http.MethodGet, "/api/v1/subsite-admin/self-operated/channel-monitor-v2/snapshot", nil)
	require.NotContains(t, w.Body.String(), "CHANNEL_MONITOR_MODE_MISMATCH")
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
}
