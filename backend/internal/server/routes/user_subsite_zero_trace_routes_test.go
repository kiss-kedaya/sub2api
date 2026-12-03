package routes

import (
	"bytes"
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

func TestRegisterUserRoutes_SubsiteApplicationGuardRunsBeforeJWTAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)

	jwtCalls := 0
	jwtAuth := middleware.JWTAuthMiddleware(func(c *gin.Context) {
		jwtCalls++
		if c.GetHeader("Authorization") == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": "UNAUTHORIZED", "message": "User not authenticated"})
			return
		}
		c.Set("auth_method", service.AuditAuthMethodJWT)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
		c.Next()
	})
	noopAudit := middleware.AuditLogMiddleware(func(c *gin.Context) { c.Next() })
	settings := service.NewSettingService(&cryptoRouteSettingsRepo{values: map[string]string{}}, nil)

	h := &handler.Handlers{
		Subsite: handler.NewSubsiteHandler(nil, &config.Config{}),
	}

	tenant := &service.SubsiteTenant{
		ID:           77,
		OwnerUserID:  900,
		Status:       service.SubsiteStatusActive,
		Domain:       "portal.alpha-ai.test",
		DomainStatus: service.SubsiteDomainStatusActive,
	}

	router := gin.New()
	router.Use(func(c *gin.Context) {
		if c.GetHeader("X-Test-Subsite") == "1" {
			c.Request = c.Request.WithContext(service.WithSubsiteTenant(c.Request.Context(), tenant))
			c.Set(middleware.SubsiteTenantContextKey, tenant)
		}
		c.Next()
	})
	v1 := router.Group("/api/v1")
	RegisterUserRoutes(v1, h, jwtAuth, noopAudit, nil, settings, nil)

	// 1. Subsite host (both unauthenticated and authenticated) MUST return neutral 404 before jwtAuth runs.
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		for _, authHeader := range []string{"", "Bearer test-token"} {
			jwtCalls = 0
			w := httptest.NewRecorder()
			req := httptest.NewRequest(method, "/api/v1/user/subsite-application", bytes.NewBufferString(`{}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Test-Subsite", "1")
			if authHeader != "" {
				req.Header.Set("Authorization", authHeader)
			}
			router.ServeHTTP(w, req)

			require.Equal(t, http.StatusNotFound, w.Code, "%s auth=%q", method, authHeader)
			require.Equal(t, 0, jwtCalls, "jwtAuth must not run on subsite host for %s", method)
			require.Contains(t, w.Body.String(), `"code":"NOT_FOUND"`)
			require.NotContains(t, strings.ToLower(w.Body.String()), "subsite")
		}
	}

	// 2. Main-site host unauthenticated MUST hit jwtAuth and return 401 (preserving normal auth behavior).
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		jwtCalls = 0
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/v1/user/subsite-application", bytes.NewBufferString(`{}`))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(w, req)

		require.Equal(t, http.StatusUnauthorized, w.Code, "main-site %s without auth", method)
		require.Equal(t, 1, jwtCalls, "jwtAuth must run on main-site host for %s", method)
	}
}
