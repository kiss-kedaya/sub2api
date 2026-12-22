//go:build unit

package routes

import (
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

func TestRegisterSubsiteAdminRoutes_CreateUserEnforcesAuthLifecycleAndStepUp(t *testing.T) {
	gin.SetMode(gin.TestMode)

	buildRouter := func(subsite *service.Subsite, callerID int64, stepUpMW middleware.SubsiteOwnerStepUpMiddleware, attachSubsiteTenant bool) *gin.Engine {
		repo := &routeTestSubsiteRepo{subsite: subsite}
		cfg := &config.Config{}
		subSvc := service.NewSubsiteService(repo, cfg, newRouteTestSubsiteEnabledSettingService(cfg), nil, nil, nil)
		consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		h := &handler.Handlers{SubsiteAdmin: handler.NewSubsiteAdminHandler(consoleSvc)}

		r := gin.New()
		if attachSubsiteTenant {
			r.Use(func(c *gin.Context) {
				c.Request = c.Request.WithContext(service.WithSubsiteTenant(c.Request.Context(), &service.SubsiteTenant{
					ID:          subsite.ID,
					OwnerUserID: subsite.OwnerUserID,
					Status:      service.SubsiteStatusActive,
				}))
				c.Next()
			})
		}
		jwtMW := middleware.JWTAuthMiddleware(func(c *gin.Context) {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: callerID})
			c.Set("auth_method", service.AuditAuthMethodJWT)
			c.Next()
		})
		ownerAuthMW := middleware.NewSubsiteOwnerAuthMiddleware(subSvc)
		RegisterSubsiteAdminRoutes(r.Group("/api/v1"), h, jwtMW, nil, ownerAuthMW, stepUpMW, nil)
		return r
	}

	activeSub := &service.Subsite{ID: 77, OwnerUserID: 1001, Status: service.SubsiteStatusActive}

	t.Run("subsite host receives neutral 404", func(t *testing.T) {
		r := buildRouter(activeSub, 1001, func(c *gin.Context) { c.Next() }, true)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users", strings.NewReader(`{"email":"a@example.com","password":"Password123!"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("non-owner receives 403 SUBSITE_NOT_OWNER", func(t *testing.T) {
		r := buildRouter(activeSub, 2002, func(c *gin.Context) { c.Next() }, false)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users", strings.NewReader(`{"email":"a@example.com","password":"Password123!"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), "SUBSITE_NOT_OWNER")
	})

	t.Run("pending subsite receives 403 SUBSITE_PENDING_APPROVAL", func(t *testing.T) {
		pendingSub := &service.Subsite{ID: 77, OwnerUserID: 1001, Status: service.SubsiteStatusPending}
		r := buildRouter(pendingSub, 1001, func(c *gin.Context) { c.Next() }, false)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users", strings.NewReader(`{"email":"a@example.com","password":"Password123!"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), "SUBSITE_PENDING_APPROVAL")
	})

	t.Run("suspended subsite receives 403 SUBSITE_INACTIVE", func(t *testing.T) {
		suspendedSub := &service.Subsite{ID: 77, OwnerUserID: 1001, Status: service.SubsiteStatusSuspended}
		r := buildRouter(suspendedSub, 1001, func(c *gin.Context) { c.Next() }, false)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users", strings.NewReader(`{"email":"a@example.com","password":"Password123!"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), "SUBSITE_INACTIVE")
	})

	t.Run("nil stepUp fails closed with 503 STEP_UP_UNAVAILABLE", func(t *testing.T) {
		r := buildRouter(activeSub, 1001, nil, false)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users", strings.NewReader(`{"email":"a@example.com","password":"Password123!"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		require.Contains(t, w.Body.String(), "STEP_UP_UNAVAILABLE")
	})

	t.Run("stepUp gate blocks unverified owner", func(t *testing.T) {
		rejectStepUp := middleware.SubsiteOwnerStepUpMiddleware(func(c *gin.Context) {
			middleware.AbortWithError(c, http.StatusForbidden, "STEP_UP_REQUIRED", "Step-up required")
		})
		r := buildRouter(activeSub, 1001, rejectStepUp, false)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users", strings.NewReader(`{"email":"a@example.com","password":"Password123!"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), "STEP_UP_REQUIRED")
	})
}
