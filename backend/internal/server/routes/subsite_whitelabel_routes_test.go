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

func TestSubsiteWhiteLabelRoutes_MainSiteOnlyGatesBeforeAuth(t *testing.T) {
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
	apiKeyCalls := 0
	apiKeyAuth := middleware.APIKeyAuthMiddleware(func(c *gin.Context) {
		apiKeyCalls++
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": gin.H{"message": "missing key"}})
	})
	noopAudit := middleware.AuditLogMiddleware(func(c *gin.Context) { c.Next() })
	settings := service.NewSettingService(&cryptoRouteSettingsRepo{values: map[string]string{}}, nil)

	h := &handler.Handlers{
		Auth:    &handler.AuthHandler{},
		Passkey: &handler.PasskeyHandler{},
		Setting: &handler.SettingHandler{},
		Subsite: handler.NewSubsiteHandler(nil, &config.Config{}),
		Gateway: &handler.GatewayHandler{},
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
	RegisterAuthRoutes(v1, h, jwtAuth, noopAudit, nil, settings, nil)
	RegisterUserRoutes(v1, h, jwtAuth, noopAudit, nil, settings, nil)
	RegisterGatewayRoutes(router, h, apiKeyAuth, nil, nil, nil, settings, nil, &config.Config{})

	// 1. /api/v1/auth/subsite-ticket returns neutral 404 on subsite BEFORE jwtAuth.
	jwtCalls = 0
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/subsite-ticket", bytes.NewBufferString(`{}`))
	req.Header.Set("X-Test-Subsite", "1")
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Equal(t, 0, jwtCalls)
	require.NotContains(t, strings.ToLower(w.Body.String()), "subsite")

	// Main site still hits jwtAuth -> 401.
	jwtCalls = 0
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/subsite-ticket", bytes.NewBufferString(`{}`))
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusUnauthorized, w.Code)
	require.Equal(t, 1, jwtCalls)

	// 2. /api/v1/auth/oauth/wechat/payment/{start,callback} return neutral 404 on subsite.
	for _, p := range []string{"/api/v1/auth/oauth/wechat/payment/start", "/api/v1/auth/oauth/wechat/payment/callback"} {
		w = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, p, nil)
		req.Header.Set("X-Test-Subsite", "1")
		router.ServeHTTP(w, req)
		require.Equal(t, http.StatusNotFound, w.Code, "path=%s", p)
		require.NotContains(t, strings.ToLower(w.Body.String()), "subsite")
	}

	// 3. Neutral alias POST /api/v1/auth/handoff-exchange is registered alongside /subsite-exchange.
	routesList := router.Routes()
	foundHandoff := false
	foundSubsiteEx := false
	for _, r := range routesList {
		if r.Method == http.MethodPost && r.Path == "/api/v1/auth/handoff-exchange" {
			foundHandoff = true
		}
		if r.Method == http.MethodPost && r.Path == "/api/v1/auth/subsite-exchange" {
			foundSubsiteEx = true
		}
	}
	require.True(t, foundHandoff, "/api/v1/auth/handoff-exchange must be registered")
	require.True(t, foundSubsiteEx, "/api/v1/auth/subsite-exchange must remain registered")

	// 4. Legacy /api/v1/user/subsite-bonus returns 404 on subsite BEFORE jwtAuth,
	//    while neutral /api/v1/user/bonus-wallet stays reachable (hits jwtAuth -> 401).
	jwtCalls = 0
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/user/subsite-bonus", nil)
	req.Header.Set("X-Test-Subsite", "1")
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Equal(t, 0, jwtCalls)

	jwtCalls = 0
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/user/bonus-wallet", nil)
	req.Header.Set("X-Test-Subsite", "1")
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusUnauthorized, w.Code)
	require.Equal(t, 1, jwtCalls)

	// 5. Legacy /v1/sub2api/* returns 404 on subsite BEFORE apiKeyAuth,
	//    while neutral /v1/account/* remains reachable (hits apiKeyAuth -> 401).
	for _, legacyPath := range []string{
		"/v1/sub2api/billing",
		"/v1/sub2api/key",
		"/v1/sub2api/groups",
		"/v1/sub2api/usage",
		"/v1/sub2api/account",
	} {
		apiKeyCalls = 0
		w = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, legacyPath, nil)
		req.Header.Set("X-Test-Subsite", "1")
		router.ServeHTTP(w, req)
		require.Equal(t, http.StatusNotFound, w.Code, "legacy path %s must 404 on subsite", legacyPath)
		require.Equal(t, 0, apiKeyCalls, "apiKeyAuth must not run on subsite for %s", legacyPath)
	}
	for _, neutralPath := range []string{
		"/v1/account/billing",
		"/v1/account/key",
		"/v1/account/groups",
		"/v1/account/usage",
		"/v1/account",
		"/v1/account/summary",
	} {
		apiKeyCalls = 0
		w = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, neutralPath, nil)
		req.Header.Set("X-Test-Subsite", "1")
		router.ServeHTTP(w, req)
		require.Equal(t, http.StatusUnauthorized, w.Code, "neutral path %s must stay open on subsite", neutralPath)
		require.Equal(t, 1, apiKeyCalls)
	}
}
