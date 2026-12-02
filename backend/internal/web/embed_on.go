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

// FrontendServer serves the embedded frontend with settings injection
type FrontendServer struct {
	distFS      fs.FS
	fileServer  http.Handler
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

		// Skip API routes
		if shouldBypassEmbeddedFrontend(path) {
			c.Next()
			return
		}

		cleanPath := strings.TrimPrefix(path, "/")
		if cleanPath == "" {
			cleanPath = "index.html"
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

		// Try local override first
		if s.tryServeOverride(c, cleanPath) {
			return
		}

		// Serve static files normally (hashed assets get long-lived cache headers)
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

// tryServeOverride checks if a local override file exists and serves it.
// Files in overrideDir take precedence over embedded files.
func (s *FrontendServer) tryServeOverride(c *gin.Context, cleanPath string) bool {
	if s.overrideDir == "" {
		return false
	}
	filePath := filepath.Join(s.overrideDir, filepath.Clean("/"+cleanPath))
	info, err := os.Stat(filePath)
	if err != nil || info.IsDir() {
		return false
	}
	c.File(filePath)
	c.Abort()
	return true
}

func htmlCacheTenantKey(ctx context.Context) string {
	if tenant, ok := service.SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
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
		// Check If-None-Match for 304 response
		if match := c.GetHeader("If-None-Match"); match == cached.ETag {
			c.Status(http.StatusNotModified)
			c.Abort()
			return
		}

		// Replace nonce placeholder with actual nonce before serving
		content := replaceNoncePlaceholder(cached.Content, nonce)

		c.Header("ETag", cached.ETag)
		c.Header("Cache-Control", "no-cache") // Must revalidate
		c.Data(http.StatusOK, "text/html; charset=utf-8", content)
		c.Abort()
		return
	}

	// Cache miss - fetch settings and render
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()

	settings, err := s.settings.GetPublicSettingsForInjection(ctx)
	if err != nil {
		// Fallback: serve without injection
		c.Data(http.StatusOK, "text/html; charset=utf-8", s.baseHTML)
		c.Abort()
		return
	}

	settingsJSON, err := json.Marshal(settings)
	if err != nil {
		// Fallback: serve without injection
		c.Data(http.StatusOK, "text/html; charset=utf-8", s.baseHTML)
		c.Abort()
		return
	}

	rendered := s.injectSettings(settingsJSON)
	etag := s.cache.SetForKeyAndVersion(tenantKey, rendered, settingsJSON, version)

	// Replace nonce placeholder with actual nonce before serving
	content := replaceNoncePlaceholder(rendered, nonce)

	if etag != "" {
		c.Header("ETag", etag)
	}
	c.Header("Cache-Control", "no-cache")
	c.Data(http.StatusOK, "text/html; charset=utf-8", content)
	c.Abort()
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

// normalizeInjectedSettings keeps large data URLs out of the HTML document.
// The browser still receives the same configured logo through /site-logo.
func normalizeInjectedSettings(settingsJSON []byte) []byte {
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(settingsJSON, &settings); err != nil {
		return settingsJSON
	}

	var logo string
	if raw, ok := settings["site_logo"]; ok && json.Unmarshal(raw, &logo) == nil {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(logo)), "data:image/") {
			settings["site_logo"] = json.RawMessage(`"/site-logo"`)
			if normalized, err := json.Marshal(settings); err == nil {
				return normalized
			}
		}
	}
	return settingsJSON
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
	trimmed := strings.TrimSpace(value)
	if !strings.HasPrefix(strings.ToLower(trimmed), "data:image/") {
		return "", nil, false
	}
	comma := strings.IndexByte(trimmed, ',')
	if comma <= len("data:") || !strings.Contains(strings.ToLower(trimmed[:comma]), ";base64") {
		return "", nil, false
	}
	metadata := strings.TrimSpace(trimmed[len("data:"):comma])
	contentType := strings.ToLower(strings.TrimSpace(strings.SplitN(metadata, ";", 2)[0]))
	if !strings.HasPrefix(strings.ToLower(contentType), "image/") {
		return "", nil, false
	}
	content, err := base64.StdEncoding.DecodeString(strings.TrimSpace(trimmed[comma+1:]))
	if err != nil || len(content) == 0 || len(content) > 2*1024*1024 {
		return "", nil, false
	}
	return contentType, content, true
}

// injectSiteFavicon replaces the static favicon with a configured, browser-safe image URL.
func injectSiteFavicon(html, settingsJSON []byte) []byte {
	var cfg struct {
		SiteLogo string `json:"site_logo"`
	}
	if err := json.Unmarshal(settingsJSON, &cfg); err != nil {
		return html
	}

	logoURL := safeImageURL(cfg.SiteLogo)
	if logoURL == "" {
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
	replacement := []byte(`<link rel="icon" href="` + htmlpkg.EscapeString(logoURL) + `" />`)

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
	if strings.HasPrefix(strings.ToLower(trimmed), "data:image/") {
		return trimmed
	}

	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return ""
	}
	return trimmed
}

// injectSiteTitle replaces the static <title> in HTML with the configured site name.
// This ensures the browser tab shows the correct title before JS executes.
func injectSiteTitle(html, settingsJSON []byte) []byte {
	var cfg struct {
		SiteName string `json:"site_name"`
	}
	if err := json.Unmarshal(settingsJSON, &cfg); err != nil || cfg.SiteName == "" {
		return html
	}

	// Find and replace the existing <title>...</title>
	titleStart := bytes.Index(html, []byte("<title>"))
	titleEnd := bytes.Index(html, []byte("</title>"))
	if titleStart == -1 || titleEnd == -1 || titleEnd <= titleStart {
		return html
	}

	newTitle := []byte("<title>" + htmlpkg.EscapeString(cfg.SiteName) + " - AI API Gateway</title>")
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
func tryServeOverrideFile(c *gin.Context, overrideDir, cleanPath string) bool {
	if overrideDir == "" {
		return false
	}
	filePath := filepath.Join(overrideDir, filepath.Clean("/"+cleanPath))
	info, err := os.Stat(filePath)
	if err != nil || info.IsDir() {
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
		strings.HasPrefix(trimmed, "/antigravity/") ||
		strings.HasPrefix(trimmed, "/setup/") ||
		trimmed == "/health" ||
		trimmed == "/readyz" ||
		trimmed == "/models" ||
		trimmed == "/responses" ||
		strings.HasPrefix(trimmed, "/responses/") ||
		trimmed == "/alpha/search" ||
		strings.HasPrefix(trimmed, "/chat/completions") ||
		strings.HasPrefix(trimmed, "/messages") ||
		strings.HasPrefix(trimmed, "/embeddings") ||
		strings.HasPrefix(trimmed, "/images/") ||
		strings.HasPrefix(trimmed, "/videos/") ||
		trimmed == "/canvas" ||
		strings.HasPrefix(trimmed, "/canvas/")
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
