//go:build embed

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestHTMLCache_TenantIsolationAndInvalidation(t *testing.T) {
	cache := NewHTMLCacheWithTTL(time.Minute)
	cache.SetBaseHTML([]byte("<html><head></head><body>base</body></html>"))

	cache.SetForKeyAndVersion("main", []byte("<html>main</html>"), []byte(`{"site_name":"Main"}`), 1)
	cache.SetForKeyAndVersion("subsite:10:a.example.com", []byte("<html>subsite-10-a</html>"), []byte(`{"site_name":"Sub10","subsite_domain":"a.example.com"}`), 1)
	cache.SetForKeyAndVersion("subsite:10:b.example.com", []byte("<html>subsite-10-b</html>"), []byte(`{"site_name":"Sub10","subsite_domain":"b.example.com"}`), 1)
	cache.SetForKeyAndVersion("subsite:20:c.example.com", []byte("<html>subsite-20</html>"), []byte(`{"site_name":"Sub20","subsite_domain":"c.example.com"}`), 1)

	mainEntry := cache.GetForKeyAndVersion("main", 1)
	sub10A := cache.GetForKeyAndVersion("subsite:10:a.example.com", 1)
	sub10B := cache.GetForKeyAndVersion("subsite:10:b.example.com", 1)
	sub20 := cache.GetForKeyAndVersion("subsite:20:c.example.com", 1)

	require.NotNil(t, mainEntry)
	require.NotNil(t, sub10A)
	require.NotNil(t, sub10B)
	require.NotNil(t, sub20)
	require.Equal(t, "<html>main</html>", string(mainEntry.Content))
	require.Equal(t, "<html>subsite-10-a</html>", string(sub10A.Content))
	require.Equal(t, "<html>subsite-10-b</html>", string(sub10B.Content))
	require.Equal(t, "<html>subsite-20</html>", string(sub20.Content))
	require.NotEqual(t, mainEntry.ETag, sub10A.ETag)
	require.NotEqual(t, sub10A.ETag, sub10B.ETag)
	require.NotEqual(t, sub10A.ETag, sub20.ETag)

	// Invalidating one tenant key leaves others intact
	cache.InvalidateKey("subsite:10:a.example.com")
	require.Nil(t, cache.GetForKeyAndVersion("subsite:10:a.example.com", 1))
	require.NotNil(t, cache.GetForKeyAndVersion("subsite:10:b.example.com", 1))
	require.NotNil(t, cache.GetForKeyAndVersion("main", 1))
	require.NotNil(t, cache.GetForKeyAndVersion("subsite:20:c.example.com", 1))

	// Global invalidate clears all tenant entries
	cache.Invalidate()
	require.Nil(t, cache.GetForKeyAndVersion("main", 1))
	require.Nil(t, cache.GetForKeyAndVersion("subsite:10:b.example.com", 1))
	require.Nil(t, cache.GetForKeyAndVersion("subsite:20:c.example.com", 1))
}

type tenantAwareInjectionProvider struct {
	calls int
}

func (p *tenantAwareInjectionProvider) GetPublicSettingsForInjection(ctx context.Context) (any, error) {
	p.calls++
	if tenant, ok := service.SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		return map[string]any{
			"site_name":      tenant.SiteName,
			"site_logo":      tenant.LogoURL,
			"subsite_id":     tenant.ID,
			"subsite_domain": tenant.Domain,
			"api_base_url":   "https://" + tenant.Domain,
		}, nil
	}
	return map[string]any{
		"site_name": "MainSite",
		"site_logo": "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==",
	}, nil
}

func TestFrontendServer_MultiTenantAndMultiDomainIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	provider := &tenantAwareInjectionProvider{}
	server, err := NewFrontendServer(provider)
	require.NoError(t, err)

	serveForTenant := func(tenant *service.SubsiteTenant) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if tenant != nil {
			req = req.WithContext(service.WithSubsiteTenant(req.Context(), tenant))
		}
		c.Request = req
		c.Set(middleware.CSPNonceKey, "test-nonce")
		server.serveIndexHTML(c)
		return w
	}

	mainResp := serveForTenant(nil)
	require.Contains(t, mainResp.Body.String(), `"site_name":"MainSite"`)
	require.Contains(t, mainResp.Header().Get("Vary"), "Host")

	sub10A := &service.SubsiteTenant{ID: 10, Status: service.SubsiteStatusActive, Domain: "a.example.com", DomainStatus: service.SubsiteDomainStatusActive, SiteName: "Alpha"}
	sub10B := &service.SubsiteTenant{ID: 10, Status: service.SubsiteStatusActive, Domain: "b.example.com", DomainStatus: service.SubsiteDomainStatusActive, SiteName: "Alpha"}

	respA := serveForTenant(sub10A)
	require.Contains(t, respA.Body.String(), `"subsite_domain":"a.example.com"`)
	require.Contains(t, respA.Body.String(), `"api_base_url":"https://a.example.com"`)
	require.Contains(t, respA.Header().Get("Vary"), "Host")

	// Second domain on the SAME subsite ID must NOT collide with first domain's cache entry.
	respB := serveForTenant(sub10B)
	require.Contains(t, respB.Body.String(), `"subsite_domain":"b.example.com"`)
	require.Contains(t, respB.Body.String(), `"api_base_url":"https://b.example.com"`)
	require.NotEqual(t, respA.Header().Get("ETag"), respB.Header().Get("ETag"))
	require.Equal(t, 3, provider.calls)

	// Repeat hit for sub10B uses cached entry (0 additional provider calls).
	respB2 := serveForTenant(sub10B)
	require.Equal(t, respB.Header().Get("ETag"), respB2.Header().Get("ETag"))
	require.Equal(t, 3, provider.calls)

	// /internal/subsites/* must bypass embedded frontend.
	require.True(t, shouldBypassEmbeddedFrontend("/internal/subsites/tls-ask"))
}

func TestReplaceNoncePlaceholder_DoesNotReflectIntoAppConfigJSON(t *testing.T) {
	// N-12: A subsite owner setting site_name or site_subtitle to "__CSP_NONCE_VALUE__"
	// MUST NOT cause the server to reflect the real per-request CSP nonce into JSON text.
	rawHTML := []byte(`<!DOCTYPE html><html><head><script nonce="__CSP_NONCE_VALUE__">window.__APP_CONFIG__={"site_name":"hello __CSP_NONCE_VALUE__ world","site_subtitle":"__CSP_NONCE_VALUE__"};</script></head><body></body></html>`)
	got := string(replaceNoncePlaceholder(rawHTML, "secret-req-nonce-42"))
	require.Contains(t, got, `<script nonce="secret-req-nonce-42">`)
	require.Contains(t, got, `"site_name":"hello __CSP_NONCE_VALUE__ world"`)
	require.Contains(t, got, `"site_subtitle":"__CSP_NONCE_VALUE__"`)
	require.NotContains(t, got, `"site_name":"hello secret-req-nonce-42 world"`)
}

func TestFrontendServer_SiteLogoTenantIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	provider := &tenantAwareInjectionProvider{}
	server, err := NewFrontendServer(provider)
	require.NoError(t, err)

	serveLogo := func(tenant *service.SubsiteTenant) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodGet, "/site-logo", nil)
		if tenant != nil {
			req = req.WithContext(service.WithSubsiteTenant(req.Context(), tenant))
		}
		c.Request = req
		server.serveSiteLogo(c)
		return w
	}

	// Main site serves its own data:image logo and sets Vary: Host.
	mainResp := serveLogo(nil)
	require.Equal(t, http.StatusOK, mainResp.Code)
	require.Equal(t, "image/png", mainResp.Header().Get("Content-Type"))
	require.Contains(t, mainResp.Header().Get("Vary"), "Host")
	require.NotEmpty(t, mainResp.Body.Bytes())

	// Subsite without a data:image logo MUST return 404 (never leak main site's logo).
	subNoLogo := &service.SubsiteTenant{
		ID:           31,
		Status:       service.SubsiteStatusActive,
		Domain:       "nologo.example.com",
		DomainStatus: service.SubsiteDomainStatusActive,
		SiteName:     "NoLogo",
		LogoURL:      "",
	}
	subNoLogoResp := serveLogo(subNoLogo)
	require.Equal(t, http.StatusNotFound, subNoLogoResp.Code)
	require.Contains(t, subNoLogoResp.Header().Get("Vary"), "Host")
	require.Empty(t, subNoLogoResp.Body.Bytes())

	// Subsite with its own data:image logo serves its own bytes and distinct ETag.
	subWithLogo := &service.SubsiteTenant{
		ID:           32,
		Status:       service.SubsiteStatusActive,
		Domain:       "withlogo.example.com",
		DomainStatus: service.SubsiteDomainStatusActive,
		SiteName:     "WithLogo",
		LogoURL:      "data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7",
	}
	subWithLogoResp := serveLogo(subWithLogo)
	require.Equal(t, http.StatusOK, subWithLogoResp.Code)
	require.Equal(t, "image/gif", subWithLogoResp.Header().Get("Content-Type"))
	require.Contains(t, subWithLogoResp.Header().Get("Vary"), "Host")
	require.NotEqual(t, mainResp.Header().Get("ETag"), subWithLogoResp.Header().Get("ETag"))
	require.NotEqual(t, mainResp.Body.Bytes(), subWithLogoResp.Body.Bytes())
}
