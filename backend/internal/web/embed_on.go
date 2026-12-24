//go:build embed

package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	htmlpkg "html"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const (
	// NonceHTMLPlaceholder is the placeholder for nonce in HTML script tags
	NonceHTMLPlaceholder = "__CSP_NONCE_VALUE__"
)

//go:embed all:dist
var frontendFS embed.FS

// PublicSettingsProvider is an interface to fetch public settings
type PublicSettingsProvider interface {
	GetPublicSettingsForInjection(ctx context.Context) (any, error)
}

// SettingsInjectionVersionProvider is implemented by settings services that can
// report a monotonic version bumped on every settings change (local write or
// cross-instance broadcast). The rendered index.html cache is keyed on it, so a
// broadcast takes effect on the next request instead of never.
type SettingsInjectionVersionProvider interface {
	SettingsInjectionVersion() uint64
}

// SettingsInjectionCacheTTLProvider is implemented by settings services that can
// report the fallback lifetime of the injected index.html cache.
type SettingsInjectionCacheTTLProvider interface {
	SettingsInjectionCacheTTL() time.Duration
}

// MainSiteURLsProvider is an optional extension implemented by SettingService
// so fallback HTML and SEO injection can strip subsite logo URLs pointing to
// main-site hosts.
type MainSiteURLsProvider interface {
	MainSiteURLs(ctx context.Context) []string
}

// FrontendServer serves the embedded frontend with settings injection
type FrontendServer struct {
	distFS      fs.FS
	fileServer  http.Handler
	staticCache *embeddedStaticAssetCache
	baseHTML    []byte
	cache       *HTMLCache
	settings    PublicSettingsProvider
	overrideDir string // local file override directory
	logoMu      sync.RWMutex
	logoCache   map[string]*siteLogoCacheEntry
}

const maxCachedSiteLogos = 512

type siteLogoCacheEntry struct {
	version   uint64
	expiresAt time.Time
	asset     *siteLogoAsset
}

type siteLogoAsset struct {
	contentType string
	etag        string
	content     []byte
}

// NewFrontendServer creates a new frontend server with settings injection
func NewFrontendServer(settingsProvider PublicSettingsProvider) (*FrontendServer, error) {
	distFS, err := fs.Sub(frontendFS, "dist")
	if err != nil {
		return nil, err
	}

	// Read base HTML once
	file, err := distFS.Open("index.html")
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	baseHTML, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}

	cache := NewHTMLCacheWithTTL(settingsInjectionCacheTTL(settingsProvider))
	cache.SetBaseHTML(baseHTML)

	return &FrontendServer{
		distFS:      distFS,
		fileServer:  http.FileServer(http.FS(distFS)),
		staticCache: newEmbeddedStaticAssetCache(distFS),
		baseHTML:    baseHTML,
		cache:       cache,
		settings:    settingsProvider,
		overrideDir: filepath.Join("data", "public"),
	}, nil
}

// InvalidateCache invalidates the HTML cache (call when settings change)
func (s *FrontendServer) InvalidateCache() {
	if s != nil && s.cache != nil {
		s.cache.Invalidate()
	}
	if s != nil {
		s.logoMu.Lock()
		s.logoCache = nil
		s.logoMu.Unlock()
	}
}

// Middleware returns the Gin middleware handler
func (s *FrontendServer) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.Request.URL.Path

		if path == "/site-logo" {
			s.serveSiteLogo(c)
			return
		}

		if c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead {
			if path == "/robots.txt" {
				s.serveRobotsTxt(c)
				return
			}
			if path == "/sitemap.xml" {
				s.serveSitemapXML(c)
				return
			}
			if s.tryServeIndexNowKey(c, path) {
				return
			}
		}

		// Skip API routes
		if shouldBypassEmbeddedFrontend(path) {
			c.Next()
			return
		}

		cleanPath := strings.TrimPrefix(path, "/")
		if cleanPath == "" {
			cleanPath = "index.html"
		}

		subsiteTenant, isSubsite := activeSubsiteTenant(c.Request.Context())

		// Hide internal build metadata on subsite hosts so visitors cannot
		// correlate commit/build metadata with the main deployment.
		if cleanPath == "frontend-build.json" {
			middleware.AppendVaryHeader(c, "Host")
			if isSubsite {
				c.AbortWithStatus(http.StatusNotFound)
				return
			}
		}

		// For index.html or SPA routes, serve with injected settings.
		// Hashed /assets/* must 404 when missing so Vue lazy imports do not
		// receive HTML and fail with "Failed to fetch dynamically imported module".
		if cleanPath == "index.html" || !s.fileExists(cleanPath) {
			if isEmbeddedStaticAssetPath(cleanPath) {
				c.Status(http.StatusNotFound)
				c.Abort()
				return
			}
			s.serveIndexHTML(c)
			return
		}

		if cleanPath == "logo.svg" {
			middleware.AppendVaryHeader(c, "Host")
			if isSubsite {
				s.serveSubsiteDefaultLogo(c, subsiteTenant)
				return
			}
		}

		// Try local override first on main site only so main-site data/public files
		// (such as custom main-site logo.svg / favicon.ico) never bleed onto subsites.
		if !isSubsite && s.tryServeOverride(c, cleanPath) {
			return
		}

		// Serve static files with in-memory gzip & ETag/304 caching
		// (hashed assets also receive long-lived immutable Cache-Control headers;
		// index.html is handled earlier by serveIndexHTML and never enters staticCache).
		if s.staticCache != nil && s.staticCache.ServeHTTP(c.Writer, c.Request, cleanPath) {
			c.Abort()
			return
		}
		applyStaticAssetCacheHeaders(c.Writer.Header(), cleanPath)
		s.fileServer.ServeHTTP(c.Writer, c.Request)
		c.Abort()
	}
}

func (s *FrontendServer) fileExists(path string) bool {
	file, err := s.distFS.Open(path)
	if err != nil {
		return false
	}
	_ = file.Close()
	return true
}

// settingsInjectionCacheTTL resolves the rendered-HTML cache TTL from the
// settings provider, falling back to the package default.
func settingsInjectionCacheTTL(provider PublicSettingsProvider) time.Duration {
	if p, ok := provider.(SettingsInjectionCacheTTLProvider); ok {
		if ttl := p.SettingsInjectionCacheTTL(); ttl > 0 {
			return ttl
		}
	}
	return defaultInjectedHTMLCacheTTL
}

// settingsInjectionVersion reports the settings version this request should key
// the rendered-HTML cache on. Providers that do not expose one (test doubles,
// static builds) yield 0, which keeps the pre-existing "cache until invalidated"
// behaviour while the TTL still bounds staleness.
func (s *FrontendServer) settingsInjectionVersion() uint64 {
	if p, ok := s.settings.(SettingsInjectionVersionProvider); ok {
		return p.SettingsInjectionVersion()
	}
	return 0
}

// allowedOverrideFiles restricts local disk overrides under data/public/ to
// brand-icon and web-manifest assets only. Executable code, HTML documents,
// stylesheets, and build metadata (index.html, assets/*, *.js, *.mjs, *.css,
// frontend-build.json) must never be overridden from disk.
var allowedOverrideFiles = map[string]struct{}{
	"logo.svg":             {},
	"favicon.ico":          {},
	"favicon.png":          {},
	"apple-touch-icon.png": {},
	"site.webmanifest":     {},
}

func isAllowedOverridePath(cleanPath string) (string, bool) {
	trimmed := strings.TrimPrefix(cleanPath, "/")
	if trimmed == "" || strings.ContainsAny(trimmed, "/\\") {
		return "", false
	}
	if _, ok := allowedOverrideFiles[trimmed]; !ok {
		return "", false
	}
	return trimmed, true
}

// tryServeOverride checks if an allowlisted local brand-icon override exists
// and serves it. Only exact brand-icon/manifest files in allowedOverrideFiles
// may override embedded files.
func (s *FrontendServer) tryServeOverride(c *gin.Context, cleanPath string) bool {
	return tryServeOverrideFile(c, s.overrideDir, cleanPath)
}

func activeSubsiteTenant(ctx context.Context) (*service.SubsiteTenant, bool) {
	if tenant, ok := service.SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		return tenant, true
	}
	return nil, false
}

func htmlCacheTenantKey(ctx context.Context) string {
	if tenant, ok := activeSubsiteTenant(ctx); ok {
		if domain := strings.TrimSpace(tenant.Domain); domain != "" {
			return fmt.Sprintf("subsite:%d:%s", tenant.ID, domain)
		}
		return fmt.Sprintf("subsite:%d", tenant.ID)
	}
	return defaultHTMLCacheTenantKey
}

func (s *FrontendServer) serveIndexHTML(c *gin.Context) {
	// Get nonce from context (generated by SecurityHeaders middleware)
	nonce := middleware.GetNonceFromContext(c)
	middleware.AppendVaryHeader(c, "Host")

	// Check cache first, partitioned per tenant ("main" vs "subsite:<id>").
	tenantKey := htmlCacheTenantKey(c.Request.Context())
	version := s.settingsInjectionVersion()
	cached := s.cache.GetForKeyAndVersion(tenantKey, version)
	if cached != nil {
		// Apply per-route SEO metadata, canonical/robots tags, and per-request CSP nonce.
		// Settings-injected HTML carries per-request CSP nonces and tenant
		// branding, so never emit ETag or return 304 Not Modified.
		siteMeta := cached.SEOMeta
		if !siteMeta.IsSubsite && siteMeta.ConfiguredOrigin == "" {
			ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
			defer cancel()
			s.enrichConfiguredOrigin(ctx, &siteMeta)
		}
		spec := resolveRouteSEO(c.Request.URL.Path, c.Request.URL.Query(), siteMeta)
		if !spec.Indexable {
			c.Header("X-Robots-Tag", "noindex, nofollow")
		}
		origin := resolveCanonicalOrigin(c, siteMeta)
		content := applyRouteSEO(cached.Content, spec, siteMeta, origin, nonce)

		applyHTMLNoCacheHeaders(c.Writer.Header())
		c.Data(http.StatusOK, "text/html; charset=utf-8", content)
		c.Abort()
		return
	}

	// Cache miss - fetch settings and render
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()

	settings, err := s.settings.GetPublicSettingsForInjection(ctx)
	if err != nil {
		// Fallback: serve without injection, still neutralizing subsite branding and applying route SEO.
		s.serveFallbackIndexHTML(c, nonce)
		return
	}

	settingsJSON, err := json.Marshal(settings)
	if err != nil {
		// Fallback: serve without injection, still neutralizing subsite branding and applying route SEO.
		s.serveFallbackIndexHTML(c, nonce)
		return
	}

	rendered := s.injectSettings(settingsJSON)
	_ = s.cache.SetForKeyAndVersion(tenantKey, rendered, settingsJSON, version)
	siteMeta := extractSEOSiteMeta(settingsJSON)
	s.enrichConfiguredOrigin(ctx, &siteMeta)
	if siteMeta.IsSubsite && siteMeta.SiteLogo != "" {
		siteMeta.SiteLogo = service.SanitizeSubsiteLogoURL(siteMeta.SiteLogo, s.mainSiteURLs(ctx)...)
	}
	spec := resolveRouteSEO(c.Request.URL.Path, c.Request.URL.Query(), siteMeta)
	if !spec.Indexable {
		c.Header("X-Robots-Tag", "noindex, nofollow")
	}
	origin := resolveCanonicalOrigin(c, siteMeta)
	content := applyRouteSEO(rendered, spec, siteMeta, origin, nonce)

	applyHTMLNoCacheHeaders(c.Writer.Header())
	c.Data(http.StatusOK, "text/html; charset=utf-8", content)
	c.Abort()
}

func (s *FrontendServer) serveFallbackIndexHTML(c *gin.Context, nonce string) {
	siteMeta := seoSiteMeta{SiteName: seoDefaultSiteName}
	if tenant, ok := activeSubsiteTenant(c.Request.Context()); ok {
		siteName := strings.TrimSpace(tenant.SiteName)
		if siteName == "" || strings.EqualFold(siteName, "Sub2API") {
			siteName = strings.TrimSpace(tenant.Domain)
		}
		if siteName == "" {
			siteName = seoDefaultSiteName
		}
		siteMeta.SiteName = siteName
		siteMeta.IsSubsite = true
		if domain := sanitizeHostForCanonical(tenant.Domain); domain != "" {
			siteMeta.ConfiguredOrigin = "https://" + domain
		}
	}
	spec := resolveRouteSEO(c.Request.URL.Path, c.Request.URL.Query(), siteMeta)
	if !spec.Indexable {
		c.Header("X-Robots-Tag", "noindex, nofollow")
	}
	origin := resolveCanonicalOrigin(c, siteMeta)
	content := applyRouteSEO(s.fallbackIndexHTML(c.Request.Context()), spec, siteMeta, origin, nonce)
	applyHTMLNoCacheHeaders(c.Writer.Header())
	c.Data(http.StatusOK, "text/html; charset=utf-8", content)
	c.Abort()
}

func (s *FrontendServer) mainSiteURLs(ctx context.Context) []string {
	if s == nil || s.settings == nil {
		return nil
	}
	if p, ok := s.settings.(MainSiteURLsProvider); ok {
		return p.MainSiteURLs(ctx)
	}
	return nil
}

// fallbackIndexHTML renders a safe fallback index.html when settings injection
// cannot load from the provider, ensuring active subsites never flash main-site
// titles or the default Sub2API logo.
func (s *FrontendServer) fallbackIndexHTML(ctx context.Context) []byte {
	tenant, isSubsite := activeSubsiteTenant(ctx)
	if !isSubsite {
		return s.baseHTML
	}
	rawLogo := strings.TrimSpace(tenant.LogoURL)
	var logo string
	if strings.HasPrefix(strings.ToLower(rawLogo), "data:image/") {
		logo = "/site-logo"
	} else if rawLogo != "" {
		// Bound any fallback settings lookup to a short deadline so a stalled DB never
		// blocks fallback HTML rendering; fail closed to neutral logo if the lookup fails or times out.
		if _, hasProvider := s.settings.(MainSiteURLsProvider); hasProvider {
			lookupCtx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
			mainURLs := s.mainSiteURLs(lookupCtx)
			lookupErr := lookupCtx.Err()
			cancel()
			if lookupErr != nil || len(mainURLs) == 0 {
				logo = ""
			} else {
				logo = safeImageURL(service.SanitizeSubsiteLogoURL(rawLogo, mainURLs...))
			}
		} else {
			logo = safeImageURL(rawLogo)
		}
	}
	siteName := strings.TrimSpace(tenant.SiteName)
	if siteName == "" || strings.EqualFold(siteName, "Sub2API") {
		siteName = strings.TrimSpace(tenant.Domain)
	}
	if siteName == "" {
		siteName = "AI API Gateway"
	}
	fallbackCfg, err := json.Marshal(map[string]any{
		"site_name":       siteName,
		"site_logo":       logo,
		"tenant_isolated": true,
	})
	if err != nil {
		return s.baseHTML
	}
	result := injectSiteTitle(s.baseHTML, fallbackCfg)
	result = injectSiteFavicon(result, fallbackCfg)
	return result
}

func (s *FrontendServer) injectSettings(settingsJSON []byte) []byte {
	settingsJSON = normalizeInjectedSettings(settingsJSON)

	// Create the script tag to inject with nonce placeholder
	// The placeholder will be replaced with actual nonce at request time
	script := []byte(`<script nonce="` + NonceHTMLPlaceholder + `">window.__APP_CONFIG__=` + string(settingsJSON) + `;</script>`)

	// Inject before </head>
	headClose := []byte("</head>")
	result := bytes.Replace(s.baseHTML, headClose, append(script, headClose...), 1)

	// Apply custom branding before the browser paints the static defaults.
	result = injectSiteTitle(result, settingsJSON)
	result = injectSiteFavicon(result, settingsJSON)

	return result
}

// normalizeInjectedSettings keeps large data URLs out of the HTML document and
// applies defense-in-depth white-label normalization on subsite payloads so
// main-site defaults/links never leak into window.__APP_CONFIG__.
// The browser still receives the same configured logo through /site-logo.
func normalizeInjectedSettings(settingsJSON []byte) []byte {
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(settingsJSON, &settings); err != nil {
		return settingsJSON
	}

	changed := false

	var logo string
	if raw, ok := settings["site_logo"]; ok && json.Unmarshal(raw, &logo) == nil {
		lowerLogo := strings.ToLower(strings.TrimSpace(logo))
		if strings.HasPrefix(lowerLogo, "data:image/svg+xml") {
			settings["site_logo"] = json.RawMessage(`""`)
			changed = true
		} else if strings.HasPrefix(lowerLogo, "data:image/") {
			settings["site_logo"] = json.RawMessage(`"/site-logo"`)
			changed = true
		}
	}

	var tenantIsolated bool
	if raw, ok := settings["tenant_isolated"]; ok {
		_ = json.Unmarshal(raw, &tenantIsolated)
	}
	var subsiteID int64
	if raw, ok := settings["subsite_id"]; ok {
		_ = json.Unmarshal(raw, &subsiteID)
	}
	var subsiteDomain string
	if raw, ok := settings["subsite_domain"]; ok {
		_ = json.Unmarshal(raw, &subsiteDomain)
		subsiteDomain = strings.TrimSpace(subsiteDomain)
	}
	isSubsite := tenantIsolated || subsiteID > 0 || subsiteDomain != ""
	if isSubsite {
		if !tenantIsolated {
			settings["tenant_isolated"] = json.RawMessage(`true`)
			changed = true
		}
		// Migrate any legacy subsite-prefixed keys into neutral keys before stripping.
		for _, pair := range [][2]string{
			{"subsite_footer_text", "site_footer_text"},
			{"subsite_contact_url", "site_contact_url"},
			{"oauth_custom_providers", "oauth_providers"},
		} {
			if raw, ok := settings[pair[0]]; ok {
				if _, hasNeutral := settings[pair[1]]; !hasNeutral {
					trimmed := bytes.TrimSpace(raw)
					if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte(`""`)) && !bytes.Equal(trimmed, []byte(`null`)) && !bytes.Equal(trimmed, []byte(`[]`)) {
						settings[pair[1]] = raw
					}
				}
			}
		}
		var siteName string
		if raw, ok := settings["site_name"]; ok {
			_ = json.Unmarshal(raw, &siteName)
			siteName = strings.TrimSpace(siteName)
		}
		if siteName == "" || strings.EqualFold(siteName, "Sub2API") {
			fallbackName := subsiteDomain
			if fallbackName == "" {
				fallbackName = "AI API Gateway"
			}
			if encoded, err := json.Marshal(fallbackName); err == nil {
				settings["site_name"] = encoded
				changed = true
			}
		}

		// Defense-in-depth: strip all subsite_* / oauth_custom_providers / platform version keys.
		for _, stripKey := range []string{
			"subsite_id",
			"subsite_domain",
			"subsite_footer_text",
			"subsite_contact_url",
			"subsite_enabled",
			"subsite_self_apply_enabled",
			"oauth_custom_providers",
			"version",
		} {
			if _, ok := settings[stripKey]; ok {
				delete(settings, stripKey)
				changed = true
			}
		}
		if raw, ok := settings["oauth_broker_origin"]; ok {
			trimmed := bytes.TrimSpace(raw)
			if len(trimmed) == 0 || bytes.Equal(trimmed, []byte(`""`)) || bytes.Equal(trimmed, []byte(`null`)) {
				delete(settings, "oauth_broker_origin")
				changed = true
			}
		}

		// Defense-in-depth: clear main-site-only link/content fields if ever populated.
		for _, stringKey := range []string{
			"doc_url",
			"home_content",
			"purchase_subscription_url",
			"balance_low_notify_recharge_url",
		} {
			if raw, ok := settings[stringKey]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte(`""`)) {
				settings[stringKey] = json.RawMessage(`""`)
				changed = true
			}
		}
		for _, boolKey := range []string{
			"purchase_subscription_enabled",
		} {
			if raw, ok := settings[boolKey]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte(`false`)) {
				settings[boolKey] = json.RawMessage(`false`)
				changed = true
			}
		}
		if raw, ok := settings["custom_menu_items"]; ok {
			trimmed := bytes.TrimSpace(raw)
			if !bytes.Equal(trimmed, []byte(`[]`)) && !bytes.Equal(trimmed, []byte(`""`)) {
				settings["custom_menu_items"] = json.RawMessage(`[]`)
				changed = true
			}
		}
	}

	if changed {
		if normalized, err := json.Marshal(settings); err == nil {
			return normalized
		}
	}
	return settingsJSON
}

func (s *FrontendServer) serveSubsiteDefaultLogo(c *gin.Context, tenant *service.SubsiteTenant) {
	siteName, domain := "", ""
	if tenant != nil {
		siteName = tenant.SiteName
		domain = tenant.Domain
	}
	content := subsiteDefaultLogoSVG(siteName, domain)
	digest := sha256.Sum256(content)
	etag := `"` + fmt.Sprintf("%x", digest[:16]) + `"`

	c.Header("Cache-Control", "public, max-age=3600, stale-while-revalidate=86400")
	c.Header("ETag", etag)
	if c.GetHeader("If-None-Match") == etag {
		c.Status(http.StatusNotModified)
		c.Abort()
		return
	}
	c.Data(http.StatusOK, "image/svg+xml; charset=utf-8", content)
	c.Abort()
}

func subsiteLogoInitial(siteName, domain string) byte {
	for _, candidate := range []string{siteName, domain} {
		trimmed := strings.TrimSpace(candidate)
		if trimmed == "" || strings.EqualFold(trimmed, "Sub2API") {
			continue
		}
		for i := 0; i < len(trimmed); i++ {
			b := trimmed[i]
			if b >= 'a' && b <= 'z' {
				return b - 'a' + 'A'
			}
			if (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') {
				return b
			}
		}
	}
	return 0
}

// subsiteDefaultLogoSVG generates a neutral, white-label Studio Blue SVG mark
// for subsites that have not uploaded a custom logo, containing strictly either
// one ASCII alphanumeric initial or a neutral geometric emblem (never raw user text).
func subsiteDefaultLogoSVG(siteName, domain string) []byte {
	ch := subsiteLogoInitial(siteName, domain)
	if ch != 0 {
		return []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" role="img" aria-label="Site icon"><defs><linearGradient id="bg" x1="8" y1="6" x2="56" y2="58" gradientUnits="userSpaceOnUse"><stop stop-color="#2563EB"/><stop offset="1" stop-color="#1D4ED8"/></linearGradient></defs><rect x="2" y="2" width="60" height="60" rx="16" fill="url(#bg)"/><text x="32" y="42" text-anchor="middle" fill="#FFFFFF" font-family="system-ui,-apple-system,Segoe UI,sans-serif" font-size="30" font-weight="700">` + string(ch) + `</text></svg>`)
	}
	return []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" role="img" aria-label="Site icon"><defs><linearGradient id="bg" x1="8" y1="6" x2="56" y2="58" gradientUnits="userSpaceOnUse"><stop stop-color="#2563EB"/><stop offset="1" stop-color="#1D4ED8"/></linearGradient></defs><rect x="2" y="2" width="60" height="60" rx="16" fill="url(#bg)"/><path d="M32 16L37 27L48 32L37 37L32 48L27 37L16 32L27 27Z" fill="#FFFFFF"/></svg>`)
}

func subsiteDefaultLogoDataURI(siteName, domain string) string {
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(subsiteDefaultLogoSVG(siteName, domain))
}

func (s *FrontendServer) serveSiteLogo(c *gin.Context) {
	middleware.AppendVaryHeader(c, "Host")
	asset := s.cachedSiteLogo(c.Request.Context())
	if asset == nil {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}

	c.Header("Cache-Control", "public, max-age=3600, stale-while-revalidate=86400")
	c.Header("ETag", asset.etag)
	if c.GetHeader("If-None-Match") == asset.etag {
		c.Status(http.StatusNotModified)
		c.Abort()
		return
	}
	c.Data(http.StatusOK, asset.contentType, asset.content)
	c.Abort()
}

func (s *FrontendServer) cachedSiteLogo(reqCtx context.Context) *siteLogoAsset {
	if reqCtx == nil {
		reqCtx = context.Background()
	}
	tenantKey := htmlCacheTenantKey(reqCtx)
	version := s.settingsInjectionVersion()
	now := time.Now()

	s.logoMu.RLock()
	if entry, ok := s.logoCache[tenantKey]; ok && entry != nil && entry.version == version && now.Before(entry.expiresAt) {
		asset := entry.asset
		s.logoMu.RUnlock()
		return asset
	}
	s.logoMu.RUnlock()

	ctx, cancel := context.WithTimeout(reqCtx, 2*time.Second)
	defer cancel()
	settings, err := s.settings.GetPublicSettingsForInjection(ctx)
	if err != nil {
		return nil
	}
	settingsJSON, err := json.Marshal(settings)
	if err != nil {
		return nil
	}
	var cfg struct {
		SiteLogo string `json:"site_logo"`
	}
	if err := json.Unmarshal(settingsJSON, &cfg); err != nil {
		return nil
	}
	var asset *siteLogoAsset
	if contentType, content, ok := decodeSiteLogoDataURL(cfg.SiteLogo); ok {
		digest := sha256.Sum256(content)
		asset = &siteLogoAsset{
			contentType: contentType,
			etag:        `"` + fmt.Sprintf("%x", digest[:]) + `"`,
			content:     content,
		}
	}

	ttl := settingsInjectionCacheTTL(s.settings)
	if ttl <= 0 {
		ttl = defaultInjectedHTMLCacheTTL
	}
	s.logoMu.Lock()
	if s.logoCache == nil || len(s.logoCache) >= maxCachedSiteLogos {
		s.logoCache = make(map[string]*siteLogoCacheEntry)
	}
	s.logoCache[tenantKey] = &siteLogoCacheEntry{
		version:   version,
		expiresAt: now.Add(ttl),
		asset:     asset,
	}
	s.logoMu.Unlock()
	return asset
}

func decodeSiteLogoDataURL(value string) (string, []byte, bool) {
	contentType, content, err := service.DecodeAndValidateRasterDataURLCanonical(value, 2*1024*1024)
	if err != nil {
		return "", nil, false
	}
	return contentType, content, true
}

// injectSiteFavicon replaces the static favicon with a configured, browser-safe image URL.
// On subsites without a custom logo, it replaces the static /logo.svg reference with a
// neutral white-label SVG data URI so main-site branding never appears in the browser tab.
func injectSiteFavicon(html, settingsJSON []byte) []byte {
	var cfg struct {
		SiteLogo       string `json:"site_logo"`
		SiteName       string `json:"site_name"`
		TenantIsolated bool   `json:"tenant_isolated"`
		SubsiteID      *int64 `json:"subsite_id"`
		SubsiteDomain  string `json:"subsite_domain"`
	}
	if err := json.Unmarshal(settingsJSON, &cfg); err != nil {
		return html
	}

	isSubsite := cfg.TenantIsolated || (cfg.SubsiteID != nil && *cfg.SubsiteID > 0) || strings.TrimSpace(cfg.SubsiteDomain) != ""
	logoURL := safeImageURL(cfg.SiteLogo)
	var replacement []byte
	switch {
	case logoURL != "":
		replacement = []byte(`<link rel="icon" href="` + htmlpkg.EscapeString(logoURL) + `" />`)
	case isSubsite:
		replacement = []byte(`<link rel="icon" type="image/svg+xml" href="` + subsiteDefaultLogoDataURI(cfg.SiteName, cfg.SubsiteDomain) + `" />`)
	default:
		return html
	}

	linkStart := bytes.Index(html, []byte(`<link rel="icon"`))
	if linkStart == -1 {
		return html
	}
	linkEndOffset := bytes.IndexByte(html[linkStart:], '>')
	if linkEndOffset == -1 {
		return html
	}
	linkEnd := linkStart + linkEndOffset + 1

	var buf bytes.Buffer
	buf.Write(html[:linkStart])
	buf.Write(replacement)
	buf.Write(html[linkEnd:])
	return buf.Bytes()
}

func safeImageURL(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "/") && !strings.HasPrefix(trimmed, "//") {
		return trimmed
	}
	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{"data:image/png;", "data:image/jpeg;", "data:image/webp;", "data:image/gif;"} {
		if strings.HasPrefix(lower, prefix) {
			return trimmed
		}
	}

	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return ""
	}
	return trimmed
}

// injectSiteTitle replaces the static <title> in HTML with the configured site name.
// This ensures the browser tab shows the correct title before JS executes.
// On subsites, it never allows a "Sub2API" fallback title to survive.
func injectSiteTitle(html, settingsJSON []byte) []byte {
	var cfg struct {
		SiteName       string `json:"site_name"`
		TenantIsolated bool   `json:"tenant_isolated"`
		SubsiteID      *int64 `json:"subsite_id"`
		SubsiteDomain  string `json:"subsite_domain"`
	}
	if err := json.Unmarshal(settingsJSON, &cfg); err != nil {
		return html
	}

	isSubsite := cfg.TenantIsolated || (cfg.SubsiteID != nil && *cfg.SubsiteID > 0) || strings.TrimSpace(cfg.SubsiteDomain) != ""
	siteName := strings.TrimSpace(cfg.SiteName)
	if isSubsite && (siteName == "" || strings.EqualFold(siteName, "Sub2API")) {
		siteName = strings.TrimSpace(cfg.SubsiteDomain)
	}
	if siteName == "" && !isSubsite {
		return html
	}

	// Find and replace the existing <title>...</title>
	titleStart := bytes.Index(html, []byte("<title>"))
	titleEnd := bytes.Index(html, []byte("</title>"))
	if titleStart == -1 || titleEnd == -1 || titleEnd <= titleStart {
		return html
	}

	var newTitle []byte
	if siteName != "" {
		newTitle = []byte("<title>" + htmlpkg.EscapeString(siteName) + " - AI API Gateway</title>")
	} else {
		newTitle = []byte("<title>AI API Gateway</title>")
	}
	var buf bytes.Buffer
	buf.Write(html[:titleStart])
	buf.Write(newTitle)
	buf.Write(html[titleEnd+len("</title>"):])
	return buf.Bytes()
}

// replaceNoncePlaceholder replaces only the HTML attribute nonce="__CSP_NONCE_VALUE__"
// so tenant-controlled text/JSON (e.g. subsite brand fields inside window.__APP_CONFIG__)
// can never reflect the per-request CSP nonce.
func replaceNoncePlaceholder(html []byte, nonce string) []byte {
	return bytes.ReplaceAll(
		html,
		[]byte(`nonce="`+NonceHTMLPlaceholder+`"`),
		[]byte(`nonce="`+nonce+`"`),
	)
}

// ServeEmbeddedFrontend returns a middleware for serving embedded frontend
// This is the legacy function for backward compatibility when no settings provider is available
func ServeEmbeddedFrontend() gin.HandlerFunc {
	distFS, err := fs.Sub(frontendFS, "dist")
	if err != nil {
		panic("failed to get dist subdirectory: " + err.Error())
	}
	fileServer := http.FileServer(http.FS(distFS))
	overrideDir := filepath.Join("data", "public")

	return func(c *gin.Context) {
		path := c.Request.URL.Path

		if shouldBypassEmbeddedFrontend(path) {
			c.Next()
			return
		}

		cleanPath := strings.TrimPrefix(path, "/")
		if cleanPath == "" {
			cleanPath = "index.html"
		}

		if file, err := distFS.Open(cleanPath); err == nil {
			_ = file.Close()
			// Try local override first
			if tryServeOverrideFile(c, overrideDir, cleanPath) {
				return
			}
			applyStaticAssetCacheHeaders(c.Writer.Header(), cleanPath)
			fileServer.ServeHTTP(c.Writer, c.Request)
			c.Abort()
			return
		}

		if isEmbeddedStaticAssetPath(cleanPath) {
			c.Status(http.StatusNotFound)
			c.Abort()
			return
		}

		serveIndexHTML(c, distFS)
	}
}

// tryServeOverrideFile is a standalone version of tryServeOverride for legacy usage.
// Only regular files whose exact basename is in allowedOverrideFiles are served.
func tryServeOverrideFile(c *gin.Context, overrideDir, cleanPath string) bool {
	if overrideDir == "" {
		return false
	}
	allowedName, ok := isAllowedOverridePath(cleanPath)
	if !ok {
		return false
	}
	filePath := filepath.Join(overrideDir, allowedName)
	info, err := os.Lstat(filePath)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	c.File(filePath)
	c.Abort()
	return true
}

func shouldBypassEmbeddedFrontend(path string) bool {
	trimmed := strings.TrimSpace(path)
	return strings.HasPrefix(trimmed, "/api/") ||
		strings.HasPrefix(trimmed, "/internal/serverless/") ||
		strings.HasPrefix(trimmed, "/internal/subsites/") ||
		strings.HasPrefix(trimmed, "/v1/") ||
		strings.HasPrefix(trimmed, "/v1beta/") ||
		strings.HasPrefix(trimmed, "/backend-api/") ||
		strings.HasPrefix(trimmed, "/anthropic/") ||
		strings.HasPrefix(trimmed, "/antigravity/") ||
		strings.HasPrefix(trimmed, "/setup/") ||
		trimmed == "/health" ||
		trimmed == "/readyz" ||
		trimmed == "/models" ||
		strings.HasPrefix(trimmed, "/models/") ||
		strings.HasPrefix(trimmed, "/openai/") ||
		trimmed == "/responses" ||
		strings.HasPrefix(trimmed, "/responses/") ||
		trimmed == "/usage/me" ||
		trimmed == "/alpha/search" ||
		strings.HasPrefix(trimmed, "/chat/completions") ||
		strings.HasPrefix(trimmed, "/messages") ||
		strings.HasPrefix(trimmed, "/embeddings") ||
		trimmed == "/files" ||
		strings.HasPrefix(trimmed, "/files/") ||
		strings.HasPrefix(trimmed, "/images/") ||
		strings.HasPrefix(trimmed, "/videos/") ||
		trimmed == "/canvas" ||
		strings.HasPrefix(trimmed, "/canvas/") ||
		trimmed == "/agent-setup/prompt.md"
}

func serveIndexHTML(c *gin.Context, fsys fs.FS) {
	file, err := fsys.Open("index.html")
	if err != nil {
		c.String(http.StatusNotFound, "Frontend not found")
		c.Abort()
		return
	}
	defer func() { _ = file.Close() }()

	content, err := io.ReadAll(file)
	if err != nil {
		c.String(http.StatusInternalServerError, "Failed to read index.html")
		c.Abort()
		return
	}

	c.Data(http.StatusOK, "text/html; charset=utf-8", content)
	c.Abort()
}

func HasEmbeddedFrontend() bool {
	_, err := frontendFS.ReadFile("dist/index.html")
	return err == nil
}
