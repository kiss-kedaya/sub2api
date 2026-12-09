//go:build unit

package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	adminhandler "github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type adminHeavyProbeRateSettings struct{ service.SettingRepository }

func (*adminHeavyProbeRateSettings) GetValue(_ context.Context, key string) (string, error) {
	if key == service.SettingKeyPanelRateLimitSettings {
		return `{"enabled":true,"user_rpm":100,"heavy_rpm":1,"exempt_admin":false}`, nil
	}
	return "", service.ErrSettingNotFound
}

func TestAdminAccountProbeRoutesAttachHeavyRateLimiter(t *testing.T) {
	gin.SetMode(gin.TestMode)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	settings := service.NewSettingService(&adminHeavyProbeRateSettings{}, nil)
	panelRateLimiter := middleware.NewPanelRateLimiter(rdb, settings)

	r := gin.New()
	admin := r.Group("/api/v1/admin")
	admin.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 77, Concurrency: 1})
		c.Set(string(middleware.ContextKeyUserRole), service.RoleAdmin)
		c.Set("auth_method", service.AuditAuthMethodJWT)
		c.Next()
	})
	admin.Use(panelRateLimiter.Global())

	h := &handler.Handlers{
		Admin: &handler.AdminHandlers{
			Account: &adminhandler.AccountHandler{},
		},
	}
	registerAccountRoutes(admin, h, middleware.StepUpAuthMiddleware(func(c *gin.Context) { c.Next() }), panelRateLimiter)

	routes := []struct {
		name string
		path string
		body string
	}{
		{
			name: "sync-upstream-preview",
			path: "/api/v1/admin/accounts/models/sync-upstream-preview",
			body: `{}`,
		},
		{
			name: "sync-upstream",
			path: "/api/v1/admin/accounts/invalid/models/sync-upstream",
			body: ``,
		},
		{
			name: "detect-preview",
			path: "/api/v1/admin/accounts/upstream-request-id-header/detect-preview",
			body: `{}`,
		},
		{
			name: "detect",
			path: "/api/v1/admin/accounts/invalid/upstream-request-id-header/detect",
			body: ``,
		},
	}

	for _, tc := range routes {
		t.Run(tc.name, func(t *testing.T) {
			mr.FlushAll()

			// First request passes Heavy (heavy_rpm=1) and reaches the handler (400 on invalid input).
			req1 := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req1.Header.Set("Content-Type", "application/json")
			w1 := httptest.NewRecorder()
			r.ServeHTTP(w1, req1)
			require.Equal(t, http.StatusBadRequest, w1.Code, "first request must pass Heavy limiter and hit handler validation")

			// Second request in the same minute must be blocked by panelRateLimiter.Heavy() -> 429.
			req2 := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req2.Header.Set("Content-Type", "application/json")
			w2 := httptest.NewRecorder()
			r.ServeHTTP(w2, req2)
			require.Equal(t, http.StatusTooManyRequests, w2.Code, "second request to %s must be rate-limited by Heavy()", tc.path)
			require.NotEmpty(t, w2.Header().Get("Retry-After"))

			heavyKeys, err := rdb.Keys(context.Background(), "*heavy*").Result()
			require.NoError(t, err)
			require.NotEmpty(t, heavyKeys, "%s must record a heavy rate-limit bucket", tc.path)
		})
	}
}
