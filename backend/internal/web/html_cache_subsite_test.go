//go:build embed

package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
	require.Contains(t, respA.Body.String(), `"tenant_isolated":true`)
	require.NotContains(t, respA.Body.String(), `"subsite_domain"`)
	require.NotContains(t, respA.Body.String(), `"subsite_id"`)
	require.Contains(t, respA.Body.String(), `"api_base_url":"https://a.example.com"`)
	require.Contains(t, respA.Header().Get("Vary"), "Host")

	// Second domain on the SAME subsite ID must NOT collide with first domain's cache entry.
	respB := serveForTenant(sub10B)
	require.Contains(t, respB.Body.String(), `"tenant_isolated":true`)
	require.NotContains(t, respB.Body.String(), `"subsite_domain"`)
	require.NotContains(t, respB.Body.String(), `"subsite_id"`)
	require.Contains(t, respB.Body.String(), `"api_base_url":"https://b.example.com"`)
	require.Empty(t, respA.Header().Get("ETag"))
	require.Empty(t, respB.Header().Get("ETag"))
	require.Equal(t, "no-cache, no-store, must-revalidate", respB.Header().Get("Cache-Control"))
	require.Equal(t, 3, provider.calls)

	// Repeat hit for sub10B uses server-side cached entry (0 additional provider calls) without emitting ETag.
	respB2 := serveForTenant(sub10B)
	require.Empty(t, respB2.Header().Get("ETag"))
	require.Equal(t, "no-cache, no-store, must-revalidate", respB2.Header().Get("Cache-Control"))
	require.Contains(t, respB2.Body.String(), `"api_base_url":"https://b.example.com"`)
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

func TestSubsiteHTMLInjection_TitleFaviconAndAppConfigWhiteLabel(t *testing.T) {
	baseHTML := []byte(`<!doctype html><html><head><link rel="icon" type="image/svg+xml" href="/logo.svg" /><title>Sub2API - AI API Gateway</title></head><body></body></html>`)

	t.Run("subsite_without_site_name_or_sub2api_name_falls_back_to_domain", func(t *testing.T) {
		for _, payload := range []string{
			`{"subsite_id":7,"subsite_domain":"ai.partner.test","site_name":""}`,
			`{"subsite_id":7,"subsite_domain":"ai.partner.test","site_name":"Sub2API"}`,
			`{"subsite_id":7,"subsite_domain":"ai.partner.test"}`,
		} {
			got := string(injectSiteTitle(baseHTML, []byte(payload)))
			require.Contains(t, got, "<title>ai.partner.test - AI API Gateway</title>")
			require.NotContains(t, strings.ToLower(got), "sub2api")
		}
	})

	t.Run("subsite_without_name_or_domain_uses_neutral_title", func(t *testing.T) {
		got := string(injectSiteTitle(baseHTML, []byte(`{"subsite_id":7,"site_name":"Sub2API"}`)))
		require.Contains(t, got, "<title>AI API Gateway</title>")
		require.NotContains(t, strings.ToLower(got), "sub2api")
	})

	t.Run("subsite_without_logo_neutralizes_default_favicon_svg", func(t *testing.T) {
		got := string(injectSiteFavicon(baseHTML, []byte(`{"subsite_id":7,"subsite_domain":"alpha.partner.test","site_name":"Alpha AI","site_logo":""}`)))
		require.NotContains(t, got, `href="/logo.svg"`)
		require.Contains(t, got, `href="data:image/svg+xml;base64,`)

		prefix := `href="data:image/svg+xml;base64,`
		start := strings.Index(got, prefix)
		require.NotEqual(t, -1, start)
		rest := got[start+len(prefix):]
		end := strings.IndexByte(rest, '"')
		require.NotEqual(t, -1, end)
		decoded, err := base64.StdEncoding.DecodeString(rest[:end])
		require.NoError(t, err)
		svg := string(decoded)
		require.Contains(t, svg, "<svg")
		require.Contains(t, svg, ">A<")
		require.NotContains(t, strings.ToLower(svg), "sub2api")
		require.NotContains(t, strings.ToLower(svg), "kedaya")
	})

	t.Run("subsite_cjk_name_without_ascii_uses_geometric_emblem", func(t *testing.T) {
		svg := string(subsiteDefaultLogoSVG("星河模型", ""))
		require.Contains(t, svg, "<path")
		require.NotContains(t, strings.ToLower(svg), "sub2api")
	})

	t.Run("subsite_with_custom_logo_keeps_custom_favicon", func(t *testing.T) {
		got := string(injectSiteFavicon(baseHTML, []byte(`{"subsite_id":7,"subsite_domain":"alpha.partner.test","site_logo":"https://cdn.partner.test/icon.png"}`)))
		require.Contains(t, got, `<link rel="icon" href="https://cdn.partner.test/icon.png" />`)
	})

	t.Run("normalizeInjectedSettings_preserves_subsite_runtime_fields_and_clears_main_links", func(t *testing.T) {
		raw := []byte(`{
			"site_name":"Sub2API",
			"site_logo":"data:image/png;base64,aGVsbG8=",
			"version":"2.3.170",
			"subsite_id":42,
			"subsite_domain":"portal.partner.test",
			"oauth_broker_origin":"https://broker.example.test",
			"oauth_custom_providers":["github"],
			"subsite_footer_text":"Partner Footer",
			"subsite_contact_url":"https://t.me/partner",
			"doc_url":"https://docs.main.test",
			"home_content":"https://home.main.test",
			"purchase_subscription_enabled":true,
			"purchase_subscription_url":"https://pay.main.test",
			"balance_low_notify_recharge_url":"https://pay.main.test/topup",
			"custom_menu_items":[{"id":"1","url":"https://main.test"}],
			"subsite_enabled":true,
			"subsite_self_apply_enabled":true
		}`)
		normalized := normalizeInjectedSettings(raw)
		var out map[string]any
		require.NoError(t, json.Unmarshal(normalized, &out))

		require.Equal(t, "portal.partner.test", out["site_name"])
		require.Equal(t, "/site-logo", out["site_logo"])
		require.Equal(t, true, out["tenant_isolated"])
		require.Equal(t, "https://broker.example.test", out["oauth_broker_origin"])
		require.Equal(t, "Partner Footer", out["site_footer_text"])
		require.Equal(t, "https://t.me/partner", out["site_contact_url"])
		require.Equal(t, []any{"github"}, out["oauth_providers"])

		// Zero-trace white-label: platform version & subsite_* keys must never appear on subsite HTML.
		for _, stripped := range []string{
			"version",
			"subsite_id",
			"subsite_domain",
			"subsite_footer_text",
			"subsite_contact_url",
			"subsite_enabled",
			"subsite_self_apply_enabled",
			"oauth_custom_providers",
		} {
			_, exists := out[stripped]
			require.False(t, exists, "key %q must be stripped from subsite injected config", stripped)
		}

		require.Equal(t, "", out["doc_url"])
		require.Equal(t, "", out["home_content"])
		require.Equal(t, false, out["purchase_subscription_enabled"])
		require.Equal(t, "", out["purchase_subscription_url"])
		require.Equal(t, "", out["balance_low_notify_recharge_url"])
		require.Empty(t, out["custom_menu_items"])
	})
}

func TestFrontendServer_SubsiteLogoSVGAndOverrideIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	provider := &tenantAwareInjectionProvider{}
	server, err := NewFrontendServer(provider)
	require.NoError(t, err)

	// Simulate a main-site local override (e.g. data/public/logo.svg with main-site branding).
	overrideDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(overrideDir, "logo.svg"), []byte(`<svg><title>MainSiteOverride</title></svg>`), 0o644))
	server.overrideDir = overrideDir

	router := gin.New()
	router.Use(func(c *gin.Context) {
		if c.GetHeader("X-Test-Subsite") == "1" {
			tenant := &service.SubsiteTenant{
				ID:           55,
				Status:       service.SubsiteStatusActive,
				Domain:       "brand.partner.test",
				DomainStatus: service.SubsiteDomainStatusActive,
				SiteName:     "Partner Cloud",
			}
			c.Request = c.Request.WithContext(service.WithSubsiteTenant(c.Request.Context(), tenant))
		}
		c.Next()
	})
	router.Use(server.Middleware())

	// Main site still gets its local override and sets Vary: Host.
	wMain := httptest.NewRecorder()
	router.ServeHTTP(wMain, httptest.NewRequest(http.MethodGet, "/logo.svg", nil))
	require.Equal(t, http.StatusOK, wMain.Code)
	require.Contains(t, wMain.Body.String(), "MainSiteOverride")
	require.Contains(t, wMain.Header().Get("Vary"), "Host")

	// Subsite NEVER gets main-site override or Sub2API embedded logo; gets neutral SVG with ETag/304.
	reqSub := httptest.NewRequest(http.MethodGet, "/logo.svg", nil)
	reqSub.Header.Set("X-Test-Subsite", "1")
	wSub := httptest.NewRecorder()
	router.ServeHTTP(wSub, reqSub)
	require.Equal(t, http.StatusOK, wSub.Code)
	require.Contains(t, wSub.Header().Get("Content-Type"), "image/svg+xml")
	require.Contains(t, wSub.Header().Get("Vary"), "Host")
	require.NotEmpty(t, wSub.Header().Get("ETag"))
	require.Contains(t, wSub.Body.String(), ">P<")
	require.NotContains(t, wSub.Body.String(), "MainSiteOverride")
	require.NotContains(t, strings.ToLower(wSub.Body.String()), "sub2api")

	// Matching ETag returns 304.
	reqSub304 := httptest.NewRequest(http.MethodGet, "/logo.svg", nil)
	reqSub304.Header.Set("X-Test-Subsite", "1")
	reqSub304.Header.Set("If-None-Match", wSub.Header().Get("ETag"))
	wSub304 := httptest.NewRecorder()
	router.ServeHTTP(wSub304, reqSub304)
	require.Equal(t, http.StatusNotModified, wSub304.Code)
}

func TestFrontendServer_SubsiteFallbackHTMLOnProviderError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	provider := &mockSettingsProvider{err: errors.New("db unavailable")}
	server, err := NewFrontendServer(provider)
	require.NoError(t, err)
	server.baseHTML = []byte(`<!doctype html><html><head><link rel="icon" type="image/svg+xml" href="/logo.svg" /><title>Sub2API - AI API Gateway</title></head><body></body></html>`)

	tenant := &service.SubsiteTenant{
		ID:           88,
		Status:       service.SubsiteStatusActive,
		Domain:       "fallback.partner.test",
		DomainStatus: service.SubsiteDomainStatusActive,
		SiteName:     "Fallback Brand",
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req = req.WithContext(service.WithSubsiteTenant(req.Context(), tenant))
	c.Request = req
	c.Set(middleware.CSPNonceKey, "test-nonce")

	server.serveIndexHTML(c)

	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	require.Contains(t, body, "<title>Fallback Brand - AI API Gateway</title>")
	require.NotContains(t, strings.ToLower(body), "sub2api")
	require.NotContains(t, body, `href="/logo.svg"`)
	require.Contains(t, body, `href="data:image/svg+xml;base64,`)
	require.NotContains(t, strings.ToLower(body), "subsite")
	require.NotContains(t, strings.ToLower(body), "kedaya")
}

func TestFrontendServer_SubsiteHTMLZeroTraceWhiteLabel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	provider := &tenantAwareInjectionProvider{}
	server, err := NewFrontendServer(provider)
	require.NoError(t, err)
	server.baseHTML = []byte(`<!doctype html><html><head><link rel="icon" type="image/svg+xml" href="/logo.svg" /><title>Sub2API - AI API Gateway</title></head><body><div id="app"></div></body></html>`)

	tenant := &service.SubsiteTenant{
		ID:           91,
		Status:       service.SubsiteStatusActive,
		Domain:       "cloud.partner-zero.test",
		DomainStatus: service.SubsiteDomainStatusActive,
		SiteName:     "Partner Zero",
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req = req.WithContext(service.WithSubsiteTenant(req.Context(), tenant))
	c.Request = req
	c.Set(middleware.CSPNonceKey, "test-nonce")

	server.serveIndexHTML(c)
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	require.Contains(t, body, `"tenant_isolated":true`)
	require.Contains(t, body, `"site_name":"Partner Zero"`)
	for _, forbidden := range []string{
		"subsite",
		"sub2api",
		"kedaya",
		"is_self_operated",
		"self_operated_funding_mode",
		"show_on_subsites",
		"主站",
		"分站",
	} {
		require.NotContains(t, strings.ToLower(body), forbidden, "subsite rendered HTML leaked forbidden token %q", forbidden)
	}
}
