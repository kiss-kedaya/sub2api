//go:build unit

package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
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

	// 2. Non-empty mismatched secret -> MUST fail closed with neutral 503 (never fall back to main site)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	req.Header.Set(SubsiteEdgeSecretHeader, "wrong-secret")
	req.Header.Set(SubsiteHostHeader, "active.example.com")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Contains(t, w.Body.String(), "SERVICE_UNAVAILABLE")
	require.NotContains(t, strings.ToLower(w.Body.String()), "main")
	require.NotContains(t, strings.ToLower(w.Body.String()), "subsite")
	require.NotContains(t, strings.ToLower(w.Body.String()), "kedaya")
	require.NotContains(t, strings.ToLower(w.Body.String()), "sub2api")

	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	reqHTML.Header.Set(SubsiteEdgeSecretHeader, "wrong-secret")
	reqHTML.Header.Set(SubsiteHostHeader, "active.example.com")
	wHTML := httptest.NewRecorder()
	r.ServeHTTP(wHTML, reqHTML)
	require.Equal(t, http.StatusServiceUnavailable, wHTML.Code)
	require.Equal(t, "no-store", wHTML.Header().Get("Cache-Control"))
	require.Contains(t, wHTML.Body.String(), "Service Temporarily Unavailable")
	require.NotContains(t, wHTML.Body.String(), "main-html")
	require.NotContains(t, strings.ToLower(wHTML.Body.String()), "subsite")
	require.NotContains(t, strings.ToLower(wHTML.Body.String()), "kedaya")
	require.NotContains(t, strings.ToLower(wHTML.Body.String()), "sub2api")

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

	// 5a. Internal Caddy /internal/subsites/tls-ask probe (no X-Subsite-Host) bypasses tenant blocking
	req = httptest.NewRequest(http.MethodGet, "/internal/subsites/tls-ask?domain=suspended.example.com", nil)
	req.Header.Set(SubsiteEdgeSecretHeader, "edge-shared-secret-test-value")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "ask-ok", w.Body.String())

	// 5b. Public subsite edge request to /internal/subsites/tls-ask WITH X-Subsite-Host does NOT bypass tenant middleware
	req = httptest.NewRequest(http.MethodGet, "/internal/subsites/tls-ask?domain=suspended.example.com", nil)
	req.Header.Set(SubsiteEdgeSecretHeader, "edge-shared-secret-test-value")
	req.Header.Set(SubsiteHostHeader, "suspended.example.com")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.NotContains(t, w.Body.String(), "ask-ok")
}

func TestSubsiteTenantMiddleware_DualSecretRotationAndFailClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subSvc := newTestSubsiteServiceForMiddleware()

	buildRouter := func(subsiteCfg config.SubsiteConfig) *gin.Engine {
		r := gin.New()
		r.Use(SubsiteTenant(subSvc, &config.Config{Subsite: subsiteCfg}))
		r.GET("/api/v1/ping", func(c *gin.Context) {
			tenant, ok := service.SubsiteTenantFromContext(c.Request.Context())
			if !ok {
				c.JSON(http.StatusOK, gin.H{"tenant": "main"})
				return
			}
			c.JSON(http.StatusOK, gin.H{"tenant": tenant.Domain, "id": tenant.ID})
		})
		r.GET("/", func(c *gin.Context) {
			c.String(http.StatusOK, "main-site-index-html")
		})
		return r
	}

	t.Run("primary and previous secret both authenticate", func(t *testing.T) {
		r := buildRouter(config.SubsiteConfig{
			EdgeSecret:         "edge-secret-v2",
			EdgeSecretPrevious: "edge-secret-v1",
		})
		for _, secret := range []string{"edge-secret-v2", "edge-secret-v1"} {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
			req.Header.Set(SubsiteEdgeSecretHeader, secret)
			req.Header.Set(SubsiteHostHeader, "active.example.com")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code)
			require.Contains(t, w.Body.String(), `"tenant":"active.example.com"`)
		}

		// Empty secret header continues normal main-site routing unchanged
		req := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		require.Contains(t, w.Body.String(), `"tenant":"main"`)

		// Non-empty mismatched secret fails closed with neutral 503 (never main-site fallback)
		req = httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set(SubsiteEdgeSecretHeader, "stale-secret-v0")
		req.Header.Set(SubsiteHostHeader, "active.example.com")
		w = httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		require.NotContains(t, w.Body.String(), "main-site-index-html")
		require.NotContains(t, strings.ToLower(w.Body.String()), "subsite")
		require.NotContains(t, strings.ToLower(w.Body.String()), "kedaya")
		require.NotContains(t, strings.ToLower(w.Body.String()), "sub2api")

		// Duplicate edge secret headers fail closed with neutral 503
		req = httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
		req.Header.Add(SubsiteEdgeSecretHeader, "")
		req.Header.Add(SubsiteEdgeSecretHeader, "edge-secret-v2")
		req.Header.Set(SubsiteHostHeader, "active.example.com")
		w = httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		require.Contains(t, w.Body.String(), "SERVICE_UNAVAILABLE")
	})

	t.Run("opaque secret with comma is not split and rejects halves", func(t *testing.T) {
		r := buildRouter(config.SubsiteConfig{
			EdgeSecret: "edge-secret,with-comma",
		})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
		req.Header.Set(SubsiteEdgeSecretHeader, "edge-secret,with-comma")
		req.Header.Set(SubsiteHostHeader, "active.example.com")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		require.Contains(t, w.Body.String(), `"tenant":"active.example.com"`)

		for _, half := range []string{"edge-secret", "with-comma"} {
			req = httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
			req.Header.Set(SubsiteEdgeSecretHeader, half)
			req.Header.Set(SubsiteHostHeader, "active.example.com")
			w = httptest.NewRecorder()
			r.ServeHTTP(w, req)
			require.Equal(t, http.StatusServiceUnavailable, w.Code)
			require.Contains(t, w.Body.String(), "SERVICE_UNAVAILABLE")
		}
	})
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
