//go:build unit

package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubMiddlewareSubsiteRepo struct {
	service.SubsiteRepository
	subsites map[int64]*service.Subsite
	domains  map[string]*service.SubsiteDomain
}

func (r *stubMiddlewareSubsiteRepo) GetTenantByDomain(_ context.Context, domain string) (*service.SubsiteTenant, error) {
	d, ok := r.domains[domain]
	if !ok {
		return nil, service.ErrSubsiteDomainNotFound
	}
	s, ok := r.subsites[d.SubsiteID]
	if !ok {
		return nil, service.ErrSubsiteNotFound
	}
	return s.ToTenant(d.Domain, d.Status), nil
}

func newTestSubsiteServiceForMiddleware() *service.SubsiteService {
	repo := &stubMiddlewareSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			1: {ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "ActiveSub"},
			2: {ID: 2, OwnerUserID: 20, Status: service.SubsiteStatusSuspended, SiteName: "SuspendedSub"},
		},
		domains: map[string]*service.SubsiteDomain{
			"active.example.com":    {ID: 1, SubsiteID: 1, Domain: "active.example.com", Status: service.SubsiteDomainStatusActive},
			"suspended.example.com": {ID: 2, SubsiteID: 2, Domain: "suspended.example.com", Status: service.SubsiteDomainStatusActive},
		},
	}
	return service.NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
}

func TestSubsiteTenantMiddleware_SecurityAndBlocking(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subSvc := newTestSubsiteServiceForMiddleware()
	cfg := &config.Config{
		Subsite: config.SubsiteConfig{EdgeSecret: "edge-shared-secret-test-value"},
	}

	r := gin.New()
	r.Use(SubsiteTenant(subSvc, cfg))
	r.GET("/api/v1/ping", func(c *gin.Context) {
		tenant, ok := service.SubsiteTenantFromContext(c.Request.Context())
		if !ok {
			c.JSON(http.StatusOK, gin.H{"tenant": "main"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"tenant": tenant.Domain, "id": tenant.ID})
	})
	r.GET("/", func(c *gin.Context) {
		c.String(http.StatusOK, "main-html")
	})
	r.GET("/internal/subsites/tls-ask", func(c *gin.Context) {
		c.String(http.StatusOK, "ask-ok")
	})

	// 1. Missing secret -> ignores X-Subsite-Host & spoofed X-Forwarded-Host, falls through as main, sets Vary: Host
	req := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	req.Header.Set(SubsiteHostHeader, "active.example.com")
	req.Header.Set("X-Forwarded-Host", "active.example.com")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"tenant":"main"`)
	require.Contains(t, w.Header().Get("Vary"), "Host")

	// 2. Wrong secret -> still ignored
	req = httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	req.Header.Set(SubsiteEdgeSecretHeader, "wrong-secret")
	req.Header.Set(SubsiteHostHeader, "active.example.com")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"tenant":"main"`)

	// 3. Valid secret -> resolves active subsite from X-Subsite-Host (ignores X-Forwarded-Host)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	req.Header.Set(SubsiteEdgeSecretHeader, "edge-shared-secret-test-value")
	req.Header.Set(SubsiteHostHeader, "active.example.com")
	req.Header.Set("X-Forwarded-Host", "suspended.example.com")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"tenant":"active.example.com"`)
	require.Contains(t, w.Header().Get("Vary"), "Host")

	// 4. Suspended subsite returns neutral 503 JSON for API and neutral 503 HTML for browser
	req = httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	req.Header.Set(SubsiteEdgeSecretHeader, "edge-shared-secret-test-value")
	req.Header.Set(SubsiteHostHeader, "suspended.example.com")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Contains(t, w.Body.String(), "SERVICE_UNAVAILABLE")
	require.NotContains(t, w.Body.String(), "SUBSITE")

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set(SubsiteEdgeSecretHeader, "edge-shared-secret-test-value")
	req.Header.Set(SubsiteHostHeader, "suspended.example.com")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Contains(t, w.Body.String(), "Service Temporarily Unavailable")

	// 5. /internal/subsites/tls-ask bypasses tenant blocking
	req = httptest.NewRequest(http.MethodGet, "/internal/subsites/tls-ask?domain=suspended.example.com", nil)
	req.Header.Set(SubsiteEdgeSecretHeader, "edge-shared-secret-test-value")
	req.Header.Set(SubsiteHostHeader, "suspended.example.com")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "ask-ok", w.Body.String())
}

func TestCORSWithDynamicOriginValidator_ActiveSubsites(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subSvc := newTestSubsiteServiceForMiddleware()
	corsCfg := config.CORSConfig{
		AllowedOrigins:   []string{"https://main.example.com"},
		AllowCredentials: true,
	}

	r := gin.New()
	r.Use(CORSWithDynamicOriginValidator(corsCfg, SubsiteCORSOriginValidator(subSvc)))
	r.POST("/api/v1/auth/oauth/github/start", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.GET("/test", func(c *gin.Context) { c.Status(http.StatusOK) })

	// Active HTTPS subsite origin allowed on cross-origin OAuth broker start endpoint
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/github/start", nil)
	req.Header.Set("Origin", "https://active.example.com")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, "https://active.example.com", w.Header().Get("Access-Control-Allow-Origin"))
	require.Equal(t, "true", w.Header().Get("Access-Control-Allow-Credentials"))

	// Active HTTPS subsite origin rejected on non-OAuth endpoints (P1-1 scope restriction)
	req = httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Origin", "https://active.example.com")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Empty(t, w.Header().Get("Access-Control-Allow-Origin"))
	require.Empty(t, w.Header().Get("Access-Control-Allow-Credentials"))

	// HTTP downgrade on active subsite rejected
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/github/start", nil)
	req.Header.Set("Origin", "http://active.example.com")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Empty(t, w.Header().Get("Access-Control-Allow-Origin"))

	// Suspended / unknown origin rejected
	for _, origin := range []string{"https://suspended.example.com", "https://evil.example.com"} {
		req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/github/start", nil)
		req.Header.Set("Origin", origin)
		w = httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Empty(t, w.Header().Get("Access-Control-Allow-Origin"), "origin %q must not be allowed", origin)
	}
}
