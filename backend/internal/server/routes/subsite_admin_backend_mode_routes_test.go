//go:build unit

package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type backendModeRouteSettingRepo struct {
	service.SettingRepository
	values map[string]string
}

func (r *backendModeRouteSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	v, ok := r.values[key]
	if !ok {
		return "", service.ErrSettingNotFound
	}
	return v, nil
}

func (r *backendModeRouteSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	if r.values == nil {
		r.values = make(map[string]string, len(settings))
	}
	for k, v := range settings {
		r.values[k] = v
	}
	return nil
}

func newRouteTestSubsiteEnabledSettingService(cfg *config.Config) *service.SettingService {
	return service.NewSettingService(&backendModeRouteSettingRepo{
		values: map[string]string{service.SettingKeySubsiteEnabled: "true"},
	}, cfg)
}

func TestRegisterSubsiteAdminRoutes_EnforcesBackendModeUserGuard(t *testing.T) {
	gin.SetMode(gin.TestMode)

	activeSub := &service.Subsite{ID: 88, OwnerUserID: 1001, Status: service.SubsiteStatusActive}

	buildRouter := func(backendMode bool, callerID int64, callerRole string) *gin.Engine {
		repo := &routeTestSubsiteRepo{subsite: activeSub}
		cfg := &config.Config{}

		val := "false"
		if backendMode {
			val = "true"
		}
		settingRepo := &backendModeRouteSettingRepo{
			values: map[string]string{
				service.SettingKeyBackendModeEnabled: val,
				service.SettingKeySubsiteEnabled:     "true",
			},
		}
		settingSvc := service.NewSettingService(settingRepo, cfg)
		require.NoError(t, settingSvc.UpdateSettings(context.Background(), &service.SystemSettings{
			BackendModeEnabled: backendMode,
			SubsiteEnabled:     true,
		}))
		subSvc := service.NewSubsiteService(repo, cfg, settingSvc, nil, nil, nil)
		consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, settingSvc)
		h := &handler.Handlers{SubsiteAdmin: handler.NewSubsiteAdminHandler(consoleSvc)}
		t.Cleanup(func() {
			_ = settingSvc.UpdateSettings(context.Background(), &service.SystemSettings{BackendModeEnabled: false})
		})

		r := gin.New()
		jwtMW := middleware.JWTAuthMiddleware(func(c *gin.Context) {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: callerID})
			c.Set(string(middleware.ContextKeyUserRole), callerRole)
			c.Set("auth_method", service.AuditAuthMethodJWT)
			c.Next()
		})
		ownerAuthMW := middleware.NewSubsiteOwnerAuthMiddleware(subSvc)
		stepUpMW := middleware.SubsiteOwnerStepUpMiddleware(func(c *gin.Context) { c.Next() })
		RegisterSubsiteAdminRoutesWithSettings(r.Group("/api/v1"), h, jwtMW, nil, ownerAuthMW, stepUpMW, nil, settingSvc)
		return r
	}

	t.Run("backend mode blocks non-admin subsite owner on read and write routes", func(t *testing.T) {
		r := buildRouter(true, activeSub.OwnerUserID, service.RoleUser)

		for _, tc := range []struct {
			method string
			path   string
			body   string
		}{
			{http.MethodGet, "/api/v1/subsite-admin/overview", ""},
			{http.MethodPut, "/api/v1/subsite-admin/brand", `{"site_name":"Blocked"}`},
		} {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			r.ServeHTTP(w, req)
			require.Equal(t, http.StatusForbidden, w.Code, tc.path)
			require.Contains(t, w.Body.String(), "Backend mode is active", tc.path)
		}
	})

	t.Run("backend mode allows admin role past BackendModeUserGuard", func(t *testing.T) {
		// Admin who is not the subsite owner reaches SubsiteOwnerAuthMiddleware (SUBSITE_NOT_OWNER),
		// proving BackendModeUserGuard did NOT block the admin role.
		r := buildRouter(true, 9999, service.RoleAdmin)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview", nil)
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), "SUBSITE_NOT_OWNER")
		require.NotContains(t, w.Body.String(), "Backend mode is active")
	})

	t.Run("normal mode allows non-admin subsite owner past BackendModeUserGuard", func(t *testing.T) {
		r := buildRouter(false, 2002, service.RoleUser)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview", nil)
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), "SUBSITE_NOT_OWNER")
		require.NotContains(t, w.Body.String(), "Backend mode is active")
	})
}
