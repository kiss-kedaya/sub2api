//go:build embed

package web

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type seoTestSettingsProvider struct {
	mainSettings   map[string]any
	err            error
	frontendURL    string
	frontendURLErr error
}

func (p *seoTestSettingsProvider) GetPublicSettingsForInjection(ctx context.Context) (any, error) {
	if p.err != nil {
		return nil, p.err
	}
	if tenant, ok := service.SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		return map[string]any{
			"site_name":       tenant.SiteName,
			"site_logo":       tenant.LogoURL,
			"site_subtitle":   "Partner AI API Hub",
			"subsite_id":      tenant.ID,
			"subsite_domain":  tenant.Domain,
			"api_base_url":    "https://" + tenant.Domain,
			"tenant_isolated": true,
		}, nil
	}
	return p.mainSettings, nil
}

func (p *seoTestSettingsProvider) GetFrontendURL(_ context.Context) string {
	return p.frontendURL
}

func (p *seoTestSettingsProvider) GetFrontendURLWithError(_ context.Context) (string, error) {
	return p.frontendURL, p.frontendURLErr
}

func newTestSEOServer(t *testing.T, mainSettings map[string]any) *FrontendServer {
	t.Helper()
	gin.SetMode(gin.TestMode)
	baseHTML := []byte(`<!doctype html><html lang="zh-CN"><head><meta charset="UTF-8" /><meta name="description" content="static fallback" /><link rel="icon" type="image/svg+xml" href="/logo.svg" /><title>AI API Gateway</title></head><body><div id="app" class="isolate"></div><script type="module" src="/assets/index.js"></script></body></html>`)
	cache := NewHTMLCache()
	cache.SetBaseHTML(baseHTML)
	return &FrontendServer{
		distFS:   os.DirFS(t.TempDir()),
		baseHTML: baseHTML,
		cache:    cache,
		settings: &seoTestSettingsProvider{mainSettings: mainSettings},
	}
}

func runSEORequest(s *FrontendServer, method, target, host string, tenant *service.SubsiteTenant, headers map[string]string) *httptest.ResponseRecorder {
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if tenant != nil {
			c.Request = c.Request.WithContext(service.WithSubsiteTenant(c.Request.Context(), tenant))
		}
		c.Set(middleware.CSPNonceKey, "test-nonce-123")
		c.Next()
	})
	r.Use(s.Middleware())
	r.NoRoute(func(c *gin.Context) {
		c.Status(http.StatusNotFound)
	})

	req := httptest.NewRequest(method, target, nil)
	if host != "" {
		req.Host = host
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestSEO_RobotsTxtAndSitemapXML_MultiTenant(t *testing.T) {
	srv := newTestSEOServer(t, map[string]any{
		"site_name":    "Gateway Pro",
		"api_base_url": "https://gateway.example.com/v1",
		"doc_url":      "https://gateway.example.com/docs",
	})

	// 1. Main-site robots.txt ignores spoofed X-Forwarded-Host and points to authoritative origin.
	robots := runSEORequest(srv, http.MethodGet, "/robots.txt", "gateway.example.com", nil, map[string]string{
		"X-Forwarded-Host": "evil.attacker.test",
	})
	require.Equal(t, http.StatusOK, robots.Code)
	require.Contains(t, robots.Header().Get("Content-Type"), "text/plain")
	require.Contains(t, robots.Header().Get("Vary"), "Host")
	robotsBody := robots.Body.String()
	require.Contains(t, robotsBody, "Sitemap: https://gateway.example.com/sitemap.xml")
	require.NotContains(t, robotsBody, "evil.attacker.test")
	require.Contains(t, robotsBody, "Disallow: /api/")
	require.Contains(t, robotsBody, "Disallow: /admin")
	require.Contains(t, robotsBody, "Disallow: /login")

	// 2. Main-site sitemap.xml is valid XML with unique canonical URLs only.
	sitemap := runSEORequest(srv, http.MethodGet, "/sitemap.xml", "gateway.example.com", nil, nil)
	require.Equal(t, http.StatusOK, sitemap.Code)
	require.Contains(t, sitemap.Header().Get("Content-Type"), "application/xml")
	require.Contains(t, sitemap.Header().Get("Vary"), "Host")

	type xmlURL struct {
		Loc string `xml:"loc"`
	}
	type xmlURLSet struct {
		URLs []xmlURL `xml:"url"`
	}
	var parsed xmlURLSet
	require.NoError(t, xml.Unmarshal(sitemap.Body.Bytes(), &parsed))
	require.GreaterOrEqual(t, len(parsed.URLs), 30)

	seen := make(map[string]struct{}, len(parsed.URLs))
	for _, u := range parsed.URLs {
		require.True(t, strings.HasPrefix(u.Loc, "https://gateway.example.com/"), "unexpected loc %s", u.Loc)
		require.NotContains(t, u.Loc, "/login")
		require.NotContains(t, u.Loc, "/admin")
		require.NotContains(t, u.Loc, "page=quick-start")
		_, dup := seen[u.Loc]
		require.False(t, dup, "duplicate sitemap loc %s", u.Loc)
		seen[u.Loc] = struct{}{}
	}
	require.Contains(t, seen, "https://gateway.example.com/")
	require.Contains(t, seen, "https://gateway.example.com/docs")
	require.Contains(t, seen, "https://gateway.example.com/docs?page=messages")
	require.Contains(t, seen, "https://gateway.example.com/model-plaza")
	require.Contains(t, seen, "https://gateway.example.com/legal/privacy")

	// 3. Subsite isolation: robots.txt and sitemap.xml use ONLY subsite domain and never leak main site.
	subsite := &service.SubsiteTenant{
		ID:           42,
		Status:       service.SubsiteStatusActive,
		Domain:       "partner.example.org",
		DomainStatus: service.SubsiteDomainStatusActive,
		SiteName:     "Partner Hub",
	}
	subRobots := runSEORequest(srv, http.MethodGet, "/robots.txt", "partner.example.org", subsite, nil)
	require.Equal(t, http.StatusOK, subRobots.Code)
	require.Contains(t, subRobots.Body.String(), "Sitemap: https://partner.example.org/sitemap.xml")
	require.NotContains(t, subRobots.Body.String(), "gateway.example.com")

	subSitemap := runSEORequest(srv, http.MethodGet, "/sitemap.xml", "partner.example.org", subsite, nil)
	require.Equal(t, http.StatusOK, subSitemap.Code)
	require.Contains(t, subSitemap.Body.String(), "<loc>https://partner.example.org/</loc>")
	require.NotContains(t, subSitemap.Body.String(), "gateway.example.com")
}

func TestSEO_PerRouteHTMLMetadataHeadingsAndNoIndex(t *testing.T) {
	srv := newTestSEOServer(t, map[string]any{
		"site_name":     "Gateway Pro",
		"site_subtitle": "Unified Multi-Model API Gateway",
		"site_logo":     "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==",
		"api_base_url":  "https://gateway.example.com/v1",
	})

	// Home & /home consolidate canonical to "/", inject unique <h1>, description, OG, and valid JSON-LD.
	for _, p := range []string{"/", "/home"} {
		resp := runSEORequest(srv, http.MethodGet, p, "gateway.example.com", nil, nil)
		require.Equal(t, http.StatusOK, resp.Code)
		require.Empty(t, resp.Header().Get("X-Robots-Tag"))
		body := resp.Body.String()
		require.Equal(t, 1, strings.Count(body, `<meta name="description"`))
		require.Contains(t, body, `<meta name="robots" content="index, follow" />`)
		require.Contains(t, body, `<link rel="canonical" href="https://gateway.example.com/" />`)
		require.Contains(t, body, `<meta property="og:image" content="https://gateway.example.com/site-logo" />`)
		require.Contains(t, body, `<h1>Gateway Pro</h1>`)
		require.Contains(t, body, `<main class="seo-boot-shell" data-seo-shell="1">`)
		require.Contains(t, body, `<script type="application/ld+json" nonce="test-nonce-123">`)
		require.NotContains(t, body, NonceHTMLPlaceholder)
	}

	// Docs pages get distinct titles, descriptions, headings, and canonicals.
	docsRoot := runSEORequest(srv, http.MethodGet, "/docs", "gateway.example.com", nil, nil)
	docsQuick := runSEORequest(srv, http.MethodGet, "/docs?page=quick-start", "gateway.example.com", nil, nil)
	docsMessages := runSEORequest(srv, http.MethodGet, "/docs?page=messages", "gateway.example.com", nil, nil)
	docsUnknown := runSEORequest(srv, http.MethodGet, "/docs?page=does-not-exist", "gateway.example.com", nil, nil)

	require.Contains(t, docsRoot.Body.String(), `<link rel="canonical" href="https://gateway.example.com/docs" />`)
	require.Contains(t, docsQuick.Body.String(), `<link rel="canonical" href="https://gateway.example.com/docs" />`)
	require.Contains(t, docsMessages.Body.String(), `<title>Anthropic Messages 接口参考 · API 文档 - Gateway Pro</title>`)
	require.Contains(t, docsMessages.Body.String(), `<link rel="canonical" href="https://gateway.example.com/docs?page=messages" />`)
	require.Contains(t, docsMessages.Body.String(), `<h1>Anthropic Messages 接口参考</h1>`)
	require.Contains(t, docsMessages.Body.String(), `"@type":"TechArticle"`)
	require.NotEqual(t, extractBetween(docsRoot.Body.String(), "<title>", "</title>"), extractBetween(docsMessages.Body.String(), "<title>", "</title>"))

	require.Equal(t, "noindex, nofollow", docsUnknown.Header().Get("X-Robots-Tag"))
	require.Contains(t, docsUnknown.Body.String(), `<meta name="robots" content="noindex, nofollow" />`)
	require.NotContains(t, docsUnknown.Body.String(), `seo-boot-shell`)

	// Legal alias resolves to canonical legal URL.
	legalAlias := runSEORequest(srv, http.MethodGet, "/legal/terms-of-service", "gateway.example.com", nil, nil)
	require.Contains(t, legalAlias.Body.String(), `<title>服务条款 - Gateway Pro</title>`)
	require.Contains(t, legalAlias.Body.String(), `<link rel="canonical" href="https://gateway.example.com/legal/terms" />`)
	require.Contains(t, legalAlias.Body.String(), `<h1>服务条款</h1>`)

	// Auth, console, and unknown routes emit noindex + X-Robots-Tag without injecting boot shell.
	for _, p := range []string{"/login", "/register", "/dashboard", "/keys", "/admin/settings", "/random-404-page"} {
		resp := runSEORequest(srv, http.MethodGet, p, "gateway.example.com", nil, nil)
		require.Equal(t, http.StatusOK, resp.Code)
		require.Equal(t, "noindex, nofollow", resp.Header().Get("X-Robots-Tag"), "path=%s", p)
		require.Contains(t, resp.Body.String(), `<meta name="robots" content="noindex, nofollow" />`, "path=%s", p)
		require.Equal(t, 1, strings.Count(resp.Body.String(), `<meta name="description"`), "path=%s", p)
		require.NotContains(t, resp.Body.String(), `seo-boot-shell`, "path=%s", p)
	}
}

func TestSEO_DescriptionLengthsAndUniquenessAcrossCatalog(t *testing.T) {
	site := seoSiteMeta{SiteName: "Acme Gateway"}
	seenTitles := make(map[string]string)
	seenDescs := make(map[string]string)

	paths := []string{"/", "/model-plaza", "/key-usage", "/docs"}
	for _, doc := range seoDocCatalog {
		if doc.ID == "quick-start" {
			continue
		}
		paths = append(paths, "/docs?page="+doc.ID)
	}
	for _, legal := range seoLegalCatalog {
		paths = append(paths, "/legal/"+legal.ID)
	}

	for _, raw := range paths {
		parts := strings.SplitN(raw, "?", 2)
		path := parts[0]
		var queryMap map[string][]string
		if len(parts) == 2 {
			kv := strings.SplitN(parts[1], "=", 2)
			queryMap = map[string][]string{kv[0]: {kv[1]}}
		}
		spec := resolveRouteSEO(path, queryMap, site)
		require.True(t, spec.Indexable, "expected %s indexable", raw)
		require.NotEmpty(t, spec.Heading, "missing heading for %s", raw)
		require.GreaterOrEqual(t, len([]rune(spec.Description)), 55, "description too short for %s: %q", raw, spec.Description)
		require.LessOrEqual(t, len([]rune(spec.Description)), 170, "description too long for %s: %q", raw, spec.Description)

		if prev, dup := seenTitles[spec.Title]; dup {
			t.Fatalf("duplicate title %q between %s and %s", spec.Title, prev, raw)
		}
		seenTitles[spec.Title] = raw
		if prev, dup := seenDescs[spec.Description]; dup {
			t.Fatalf("duplicate description %q between %s and %s", spec.Description, prev, raw)
		}
		seenDescs[spec.Description] = raw
	}
}

func TestSEO_EscapesXSSInSiteNameAndJSONLD(t *testing.T) {
	srv := newTestSEOServer(t, map[string]any{
		"site_name":    `</title><script>alert("xss")</script>`,
		"api_base_url": "https://safe.example.com/v1",
	})
	resp := runSEORequest(srv, http.MethodGet, "/", "safe.example.com", nil, nil)
	body := resp.Body.String()
	require.NotContains(t, body, `<script>alert("xss")</script>`)
	// Verify JSON-LD script body parses cleanly as valid JSON.
	startMarker := `<script type="application/ld+json" nonce="test-nonce-123">`
	ldStart := strings.Index(body, startMarker)
	require.NotEqual(t, -1, ldStart)
	rest := body[ldStart+len(startMarker):]
	ldEnd := strings.Index(rest, "</script>")
	require.NotEqual(t, -1, ldEnd)
	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(rest[:ldEnd]), &parsed))
}

func TestSEO_IndexNowKeyServing(t *testing.T) {
	overrideDir := t.TempDir()
	srv := newTestSEOServer(t, map[string]any{
		"site_name":    "Gateway Pro",
		"api_base_url": "https://gateway.example.com/v1",
	})
	srv.overrideDir = overrideDir

	// 1. Env var IndexNow key served on main site only.
	t.Setenv(seoIndexNowEnvKey, "abcdef0123456789abcdef0123456789")
	okResp := runSEORequest(srv, http.MethodGet, "/abcdef0123456789abcdef0123456789.txt", "gateway.example.com", nil, nil)
	require.Equal(t, http.StatusOK, okResp.Code)
	require.Contains(t, okResp.Header().Get("Content-Type"), "text/plain")
	require.Equal(t, "abcdef0123456789abcdef0123456789", okResp.Body.String())

	// Subsite must NOT inherit main-site IndexNow key.
	subsite := &service.SubsiteTenant{
		ID:           99,
		Status:       service.SubsiteStatusActive,
		Domain:       "sub.example.org",
		DomainStatus: service.SubsiteDomainStatusActive,
		SiteName:     "Sub",
	}
	subResp := runSEORequest(srv, http.MethodGet, "/abcdef0123456789abcdef0123456789.txt", "sub.example.org", subsite, nil)
	require.Contains(t, subResp.Header().Get("Content-Type"), "text/html")

	// 2. File-based override key in data/public/<key>.txt works when contents match key.
	fileKey := "fedcba9876543210fedcba9876543210"
	require.NoError(t, os.WriteFile(filepath.Join(overrideDir, fileKey+".txt"), []byte(fileKey+"\n"), 0o600))
	fileResp := runSEORequest(srv, http.MethodGet, "/"+fileKey+".txt", "gateway.example.com", nil, nil)
	require.Equal(t, http.StatusOK, fileResp.Code)
	require.Equal(t, fileKey, fileResp.Body.String())

	// 3. Unknown .txt path falls back to noindex HTML rather than leaking arbitrary files.
	require.NoError(t, os.WriteFile(filepath.Join(overrideDir, "secret-notes.txt"), []byte("not-a-key"), 0o600))
	unknownResp := runSEORequest(srv, http.MethodGet, "/secret-notes.txt", "gateway.example.com", nil, nil)
	require.Contains(t, unknownResp.Header().Get("Content-Type"), "text/html")
	require.Equal(t, "noindex, nofollow", unknownResp.Header().Get("X-Robots-Tag"))
}

func TestSEO_ResolveCanonicalOriginRequiresTrustedProxyForXForwardedProto(t *testing.T) {
	srv := newTestSEOServer(t, map[string]any{
		"site_name": "Gateway Pro",
	})

	runWithPeer := func(remoteAddr string, trustedProxies []string, configured bool) string {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			ip.SetTrustedProxyConfig(c, trustedProxies, configured)
			c.Set(middleware.CSPNonceKey, "test-nonce-123")
			c.Next()
		})
		r.Use(srv.Middleware())
		req := httptest.NewRequest(http.MethodGet, "/robots.txt", nil)
		req.Host = "gateway.example.com"
		req.RemoteAddr = remoteAddr
		req.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		return w.Body.String()
	}

	// Untrusted direct peer spoofing X-Forwarded-Proto: https must stay http://.
	untrusted := runWithPeer("203.0.113.9:12345", []string{"10.0.0.1"}, true)
	require.Contains(t, untrusted, "Sitemap: http://gateway.example.com/sitemap.xml")
	require.NotContains(t, untrusted, "Sitemap: https://gateway.example.com/sitemap.xml")

	// Trusted proxy peer honors X-Forwarded-Proto: https.
	trusted := runWithPeer("10.0.0.1:44321", []string{"10.0.0.1"}, true)
	require.Contains(t, trusted, "Sitemap: https://gateway.example.com/sitemap.xml")
}

func TestEmbeddedFrontend_BypassesAgentSetupPromptMarkdown(t *testing.T) {
	srv := newTestSEOServer(t, map[string]any{
		"site_name": "Gateway Pro",
	})

	// /agent-setup/prompt.md must pass through FrontendServer.Middleware() so Gin's
	// markdown handler serves it instead of SPA HTML fallback.
	promptResp := runSEORequest(srv, http.MethodGet, "/agent-setup/prompt.md", "gateway.example.com", nil, nil)
	require.Equal(t, http.StatusNotFound, promptResp.Code)
	require.NotContains(t, promptResp.Header().Get("Content-Type"), "text/html")

	// /agent-setup SPA page itself remains served as HTML.
	pageResp := runSEORequest(srv, http.MethodGet, "/agent-setup", "gateway.example.com", nil, nil)
	require.Equal(t, http.StatusOK, pageResp.Code)
	require.Contains(t, pageResp.Header().Get("Content-Type"), "text/html")
}

type seoTestSettingsWithMainURLs struct {
	seoTestSettingsProvider
	mainURLs []string
}

func (p *seoTestSettingsWithMainURLs) MainSiteURLs(_ context.Context) []string {
	return p.mainURLs
}

func TestSEO_RobotsTxtSubsiteOmitsMainOnlyPaths(t *testing.T) {
	srv := newTestSEOServer(t, map[string]any{
		"site_name":    "Gateway Pro",
		"api_base_url": "https://gateway.example.com/v1",
	})

	mainResp := runSEORequest(srv, http.MethodGet, "/robots.txt", "gateway.example.com", nil, nil)
	require.Equal(t, http.StatusOK, mainResp.Code)
	mainBody := mainResp.Body.String()
	require.Contains(t, mainBody, "Disallow: /subsite-admin")
	require.Contains(t, mainBody, "Disallow: /subsite-apply")
	require.Contains(t, mainBody, "Disallow: /infinite-canvas")
	require.Contains(t, mainBody, "Disallow: /canvas")

	subsite := &service.SubsiteTenant{
		ID:           88,
		Status:       service.SubsiteStatusActive,
		Domain:       "partner.example.org",
		DomainStatus: service.SubsiteDomainStatusActive,
		SiteName:     "Partner Hub",
	}
	subResp := runSEORequest(srv, http.MethodGet, "/robots.txt", "partner.example.org", subsite, nil)
	require.Equal(t, http.StatusOK, subResp.Code)
	require.Contains(t, subResp.Header().Get("Vary"), "Host")
	subBody := subResp.Body.String()
	require.Contains(t, subBody, "Disallow: /api/")
	require.Contains(t, subBody, "Sitemap: https://partner.example.org/sitemap.xml")
	require.NotContains(t, subBody, "/subsite-admin")
	require.NotContains(t, subBody, "/subsite-apply")
	require.NotContains(t, subBody, "/infinite-canvas")
	require.NotContains(t, subBody, "/canvas")
	require.NotContains(t, strings.ToLower(subBody), "subsite")
}

func TestFrontendServer_SubsiteHidesFrontendBuildJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	distDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(distDir, "frontend-build.json"), []byte(`{"build":"commit-abc123"}`), 0o600))

	baseHTML := []byte(`<!doctype html><html><head><title>App</title></head><body><div id="app"></div></body></html>`)
	cache := NewHTMLCache()
	cache.SetBaseHTML(baseHTML)
	srv := &FrontendServer{
		distFS:     os.DirFS(distDir),
		fileServer: http.FileServer(http.FS(os.DirFS(distDir))),
		baseHTML:   baseHTML,
		cache:      cache,
		settings:   &seoTestSettingsProvider{mainSettings: map[string]any{"site_name": "Main"}},
	}

	// Main site still serves frontend-build.json with Vary: Host.
	mainResp := runSEORequest(srv, http.MethodGet, "/frontend-build.json", "main.example.com", nil, nil)
	require.Equal(t, http.StatusOK, mainResp.Code)
	require.Contains(t, mainResp.Header().Get("Vary"), "Host")
	require.Contains(t, mainResp.Body.String(), "commit-abc123")

	// Active subsite returns neutral 404 with Vary: Host and zero build metadata.
	subsite := &service.SubsiteTenant{
		ID:           89,
		Status:       service.SubsiteStatusActive,
		Domain:       "partner.example.org",
		DomainStatus: service.SubsiteDomainStatusActive,
		SiteName:     "Partner Hub",
	}
	subResp := runSEORequest(srv, http.MethodGet, "/frontend-build.json", "partner.example.org", subsite, nil)
	require.Equal(t, http.StatusNotFound, subResp.Code)
	require.Contains(t, subResp.Header().Get("Vary"), "Host")
	require.NotContains(t, subResp.Body.String(), "commit-abc123")
}

func TestFrontendServer_SubsiteStripsMainSiteLogoURLInFallbackAndSEO(t *testing.T) {
	gin.SetMode(gin.TestMode)
	baseHTML := []byte(`<!doctype html><html><head><link rel="icon" type="image/svg+xml" href="/logo.svg" /><title>AI API Gateway</title></head><body><div id="app"></div></body></html>`)
	cache := NewHTMLCache()
	cache.SetBaseHTML(baseHTML)
	srv := &FrontendServer{
		distFS:   os.DirFS(t.TempDir()),
		baseHTML: baseHTML,
		cache:    cache,
		settings: &seoTestSettingsWithMainURLs{
			seoTestSettingsProvider: seoTestSettingsProvider{mainSettings: map[string]any{"site_name": "Main"}},
			mainURLs:                []string{"https://main.example.com", "https://api.main.example.com"},
		},
	}

	subWithMainLogo := &service.SubsiteTenant{
		ID:           90,
		Status:       service.SubsiteStatusActive,
		Domain:       "partner.example.org",
		DomainStatus: service.SubsiteDomainStatusActive,
		SiteName:     "Partner Hub",
		LogoURL:      "https://cdn.main.example.com/logo.png",
	}
	fallback := string(srv.fallbackIndexHTML(service.WithSubsiteTenant(context.Background(), subWithMainLogo)))
	require.NotContains(t, fallback, "main.example.com")

	meta := extractSEOSiteMeta([]byte(`{"site_name":"Partner Hub","site_logo":"https://main.example.com/site-logo","oauth_broker_origin":"https://main.example.com","tenant_isolated":true}`))
	require.Empty(t, meta.SiteLogo)

	subWithExternalLogo := &service.SubsiteTenant{
		ID:           91,
		Status:       service.SubsiteStatusActive,
		Domain:       "partner.example.org",
		DomainStatus: service.SubsiteDomainStatusActive,
		SiteName:     "Partner Hub",
		LogoURL:      "https://partner-cdn.example.org/logo.png",
	}
	fallbackExt := string(srv.fallbackIndexHTML(service.WithSubsiteTenant(context.Background(), subWithExternalLogo)))
	require.Contains(t, fallbackExt, "https://partner-cdn.example.org/logo.png")
}

func TestSEO_RobotsTxtAndSitemapXML_OriginPrecedenceAndCacheControl(t *testing.T) {
	assertVary := func(t *testing.T, h http.Header) {
		t.Helper()
		vary := strings.ToLower(strings.Join(h.Values("Vary"), ", "))
		require.Contains(t, vary, "host")
		require.Contains(t, vary, "x-forwarded-proto")
	}

	t.Run("prefers_api_base_url_over_frontend_url_and_doc_url_with_public_cache", func(t *testing.T) {
		srv := newTestSEOServer(t, map[string]any{
			"site_name":    "Gateway Pro",
			"api_base_url": "https://api.example.com/v1",
			"doc_url":      "https://docs.other.example.com",
		})
		srv.settings.(*seoTestSettingsProvider).frontendURL = "https://app.example.com"

		for _, target := range []string{"/robots.txt", "/sitemap.xml"} {
			resp := runSEORequest(srv, http.MethodGet, target, "untrusted.host.test", nil, nil)
			require.Equal(t, http.StatusOK, resp.Code, target)
			require.Equal(t, "public, max-age=3600", resp.Header().Get("Cache-Control"), target)
			assertVary(t, resp.Header())
			require.Contains(t, resp.Body.String(), "https://api.example.com/", target)
			require.NotContains(t, resp.Body.String(), "docs.other.example.com", target)
			require.NotContains(t, resp.Body.String(), "untrusted.host.test", target)
		}
	})

	t.Run("falls_back_to_frontend_url_when_api_base_url_empty_with_public_cache", func(t *testing.T) {
		srv := newTestSEOServer(t, map[string]any{
			"site_name": "Gateway Pro",
			"doc_url":   "https://docs.other.example.com",
		})
		srv.settings.(*seoTestSettingsProvider).frontendURL = "https://portal.example.com/console"

		for _, target := range []string{"/robots.txt", "/sitemap.xml"} {
			resp := runSEORequest(srv, http.MethodGet, target, "untrusted.host.test", nil, nil)
			require.Equal(t, http.StatusOK, resp.Code, target)
			require.Equal(t, "public, max-age=3600", resp.Header().Get("Cache-Control"), target)
			assertVary(t, resp.Header())
			require.Contains(t, resp.Body.String(), "https://portal.example.com/", target)
			require.NotContains(t, resp.Body.String(), "docs.other.example.com", target)
		}
	})

	t.Run("host_fallback_disables_public_caching_and_ignores_doc_url", func(t *testing.T) {
		srv := newTestSEOServer(t, map[string]any{
			"site_name": "Gateway Pro",
			"doc_url":   "https://docs.other.example.com",
		})

		for _, target := range []string{"/robots.txt", "/sitemap.xml"} {
			resp := runSEORequest(srv, http.MethodGet, target, "fallback.example.test", nil, nil)
			require.Equal(t, http.StatusOK, resp.Code, target)
			require.Equal(t, "private, no-store", resp.Header().Get("Cache-Control"), target)
			assertVary(t, resp.Header())
			require.Contains(t, resp.Body.String(), "http://fallback.example.test/", target)
			require.NotContains(t, resp.Body.String(), "docs.other.example.com", target)
		}
	})

	t.Run("settings_error_disables_public_caching", func(t *testing.T) {
		srv := newTestSEOServer(t, map[string]any{
			"site_name":    "Gateway Pro",
			"api_base_url": "https://api.example.com/v1",
		})
		srv.settings.(*seoTestSettingsProvider).err = errors.New("db unavailable")

		for _, target := range []string{"/robots.txt", "/sitemap.xml"} {
			resp := runSEORequest(srv, http.MethodGet, target, "fallback.example.test", nil, nil)
			require.Equal(t, http.StatusOK, resp.Code, target)
			require.Equal(t, "private, no-store", resp.Header().Get("Cache-Control"), target)
			assertVary(t, resp.Header())
		}
	})

	t.Run("frontend_url_db_error_with_config_fallback_disables_public_caching", func(t *testing.T) {
		srv := newTestSEOServer(t, map[string]any{
			"site_name": "Gateway Pro",
		})
		provider := srv.settings.(*seoTestSettingsProvider)
		provider.frontendURL = "https://portal.example.com"
		provider.frontendURLErr = errors.New("frontend_url db timeout")

		for _, target := range []string{"/robots.txt", "/sitemap.xml"} {
			resp := runSEORequest(srv, http.MethodGet, target, "fallback.example.test", nil, nil)
			require.Equal(t, http.StatusOK, resp.Code, target)
			require.Equal(t, "private, no-store", resp.Header().Get("Cache-Control"), target)
			assertVary(t, resp.Header())
			require.Contains(t, resp.Body.String(), "https://portal.example.com/", target)
		}
	})
}

func extractBetween(s, start, end string) string {
	i := strings.Index(s, start)
	if i == -1 {
		return ""
	}
	rest := s[i+len(start):]
	j := strings.Index(rest, end)
	if j == -1 {
		return ""
	}
	return rest[:j]
}
