//go:build unit

package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func buildRepresentativeGatewayRouter() *gin.Engine {
	r := gin.New()
	noop := func(c *gin.Context) { c.Status(http.StatusOK) }
	r.POST("/v1/messages", noop)
	r.POST("/v1/messages/count_tokens", noop)
	r.POST("/v1/responses", noop)
	r.POST("/v1/chat/completions", noop)
	r.GET("/v1/models", noop)
	r.GET("/v1/models/:model", noop)
	r.GET("/v1/usage", noop)
	r.GET("/v1beta/models", noop)
	r.POST("/v1beta/models/*modelAction", noop)
	r.POST("/messages", noop)
	r.POST("/messages/count_tokens", noop)
	r.POST("/responses", noop)
	r.POST("/chat/completions", noop)
	r.POST("/backend-api/codex/responses", noop)
	r.GET("/backend-api/codex/models", noop)
	r.GET("/antigravity/models", noop)
	r.POST("/antigravity/v1/messages", noop)
	r.GET("/antigravity/v1beta/models/:model", noop)
	r.GET("/api/v1/auth/login", noop)
	r.GET("/api/v1/admin/users/:id", noop)
	r.GET("/health", noop)
	return r
}

func TestGatewayPathIndexFastPassthroughMatchesSlowPath(t *testing.T) {
	r := buildRepresentativeGatewayRouter()
	idx := newGatewayRouteIndex(r)

	cases := []struct {
		method         string
		path           string
		wantFast       bool
		wantNormalized string
	}{
		{http.MethodPost, "/v1/messages", true, ""},
		{http.MethodPost, "/v1/responses", true, ""},
		{http.MethodPost, "/v1/chat/completions", true, ""},
		{http.MethodGet, "/v1/models", true, ""},
		{http.MethodGet, "/v1/models/claude-sonnet-4", true, ""},
		{http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", true, ""},
		{http.MethodPost, "/backend-api/codex/responses", true, ""},
		{http.MethodGet, "/antigravity/models", true, ""},
		{http.MethodPost, "/antigravity/v1/messages", true, ""},
		{http.MethodGet, "/api/v1/auth/login", true, ""},
		{http.MethodGet, "/api/v1/admin/users/42", true, ""},
		{http.MethodGet, "/health", true, ""},
		// Bare aliases MUST NOT hit fast passthrough.
		{http.MethodPost, "/messages", false, "/v1/messages"},
		{http.MethodPost, "/messages/count_tokens", false, "/v1/messages/count_tokens"},
		{http.MethodPost, "/responses", false, "/v1/responses"},
		{http.MethodPost, "/chat/completions", false, "/v1/chat/completions"},
		// Rewrites / cleanups / diagnostics MUST NOT hit fast passthrough.
		{http.MethodPost, "/v1/v1/messages", false, "/v1/messages"},
		{http.MethodPost, "/v1/beta/messages", false, ""},
		{http.MethodPost, "/v1//messages", false, "/v1/messages"},
		{http.MethodPost, "/v1/messages/", false, "/v1/messages"},
		{http.MethodPost, "/backend-api/codex/v1/responses", false, "/backend-api/codex/responses"},
		{http.MethodPost, "/backend-api/codex/v1/v1/responses", false, "/backend-api/codex/responses"},
		{http.MethodPost, "/antigravity/messages", false, "/antigravity/v1/messages"},
		{http.MethodPost, "/v1/v1/nonexistent", false, ""},
	}

	for _, tc := range cases {
		gotFast := idx.isFastPassthrough(tc.method, tc.path)
		assert.Equal(t, tc.wantFast, gotFast, "%s %s fast passthrough mismatch", tc.method, tc.path)

		info, ok := idx.canonicalGatewayPath(tc.method, tc.path)
		cleaned, cleanedOK := idx.canonicalCleanedGatewayPath(tc.method, tc.path)
		if gotFast {
			assert.False(t, ok, "%s %s fast passthrough contradicted canonicalGatewayPath", tc.method, tc.path)
			assert.False(t, cleanedOK, "%s %s fast passthrough contradicted canonicalCleanedGatewayPath", tc.method, tc.path)
			assert.False(t, gatewayUnmatchedDiagnostic(info), "%s %s fast passthrough contradicted diagnostic", tc.method, tc.path)
		}
		if tc.wantNormalized != "" {
			if ok {
				assert.Equal(t, tc.wantNormalized, info.Normalized, "%s %s", tc.method, tc.path)
			} else {
				require.True(t, cleanedOK, "%s %s expected normalization to %s", tc.method, tc.path, tc.wantNormalized)
				assert.Equal(t, tc.wantNormalized, cleaned.Normalized, "%s %s", tc.method, tc.path)
			}
		}
	}
}

func TestHoneypotFastPathMatchesLinearScan(t *testing.T) {
	linearMatch := func(path string) bool {
		p := strings.ToLower(strings.TrimSpace(path))
		if p == "" {
			return false
		}
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		for strings.Contains(p, "//") {
			p = strings.ReplaceAll(p, "//", "/")
		}
		p = strings.TrimRight(p, "/")
		if p == "" || p == "/" {
			return false
		}
		for _, prefix := range honeypotPrefixes {
			if p == prefix || strings.HasPrefix(p, prefix+"/") || strings.HasPrefix(p, prefix+".") {
				return true
			}
		}
		base := p
		if i := strings.LastIndex(p, "/"); i >= 0 {
			base = p[i+1:]
		}
		for _, ext := range honeypotExts {
			if strings.HasSuffix(base, ext) {
				return true
			}
		}
		return false
	}

	candidates := []string{
		"/",
		"",
		"/v1/messages",
		"/v1/chat/completions",
		"/v1/responses",
		"/v1beta/models/gemini-2.5-pro:generateContent",
		"/api/v1/auth/login",
		"/api/install",
		"/api/install/step1",
		"/api/install.bak",
		"/API/INSTALL",
		"//.env//",
		"/.env.local",
		"/.env.production",
		"/swagger-ui.html",
		"/swagger-ui.html.bak",
		"/swagger.json",
		"/web.config",
		"/web.config.old",
		"/assets/index.js",
		"/foo/bar.php",
		"/foo/bar.PHP",
		"/health",
	}
	for _, prefix := range honeypotPrefixes {
		candidates = append(candidates, prefix, prefix+"/child", prefix+".bak", strings.ToUpper(prefix))
	}
	for _, path := range candidates {
		assert.Equal(t, linearMatch(path), honeypotPathNormalized(honeypotNorm(path)), "path=%q", path)
	}
}

func TestSecurityHeadersAPIRouteSkipsFrameOriginsCallbackAndCachesMainSite(t *testing.T) {
	var calls atomic.Int64
	origins := []string{"https://embed1.example.test"}
	mw := SecurityHeaders(config.CSPConfig{Enabled: true, Policy: "default-src 'self'; script-src 'self' __CSP_NONCE__"}, func() []string {
		calls.Add(1)
		return origins
	})

	// API routes (/v1/* and /api/*) must short-circuit before calling getFrameSrcOrigins
	// and emit the compact API CSP header without nonce generation.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/v1/messages"},
		{http.MethodGet, "/api/v1/users"},
	} {
		wAPI := httptest.NewRecorder()
		cAPI, _ := gin.CreateTestContext(wAPI)
		cAPI.Request = httptest.NewRequest(tc.method, tc.path, nil)
		mw(cAPI)
		assert.Equal(t, int64(0), calls.Load(), tc.path)
		assert.Equal(t, "nosniff", wAPI.Header().Get("X-Content-Type-Options"), tc.path)
		assert.Equal(t, "DENY", wAPI.Header().Get("X-Frame-Options"), tc.path)
		assert.Equal(t, "geolocation=(), camera=(), usb=()", wAPI.Header().Get("Permissions-Policy"), tc.path)
		assert.Equal(t, "default-src 'none'; frame-ancestors 'none'", wAPI.Header().Get("Content-Security-Policy"), tc.path)
	}

	// Page route calls getFrameSrcOrigins and injects dynamic frame-src; updates take effect on change.
	w1 := httptest.NewRecorder()
	c1, _ := gin.CreateTestContext(w1)
	c1.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	mw(c1)
	assert.Contains(t, w1.Header().Get("Content-Security-Policy"), "https://embed1.example.test")

	origins = []string{"https://embed2.example.test"}
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	mw(c2)
	assert.Contains(t, w2.Header().Get("Content-Security-Policy"), "https://embed2.example.test")
	assert.NotContains(t, w2.Header().Get("Content-Security-Policy"), "https://embed1.example.test")
}

func TestOpenAIErrorWriterStatusMapping(t *testing.T) {
	cases := []struct {
		status   int
		wantType string
		wantCode string
	}{
		{http.StatusBadRequest, "invalid_request_error", "invalid_request_error"},
		{http.StatusUnauthorized, "authentication_error", "invalid_api_key"},
		{http.StatusForbidden, "permission_error", "permission_denied"},
		{http.StatusNotFound, "invalid_request_error", "model_not_found"},
		{http.StatusRequestEntityTooLarge, "invalid_request_error", "request_too_large"},
		{http.StatusTooManyRequests, "rate_limit_error", "rate_limit_exceeded"},
		{http.StatusServiceUnavailable, "server_error", "service_unavailable"},
		{http.StatusInternalServerError, "server_error", "server_error"},
	}

	for _, tc := range cases {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		OpenAIErrorWriter(c, tc.status, "boom")
		assert.Equal(t, tc.status, w.Code)

		var payload struct {
			Error struct {
				Message string `json:"message"`
				Type    string `json:"type"`
				Code    string `json:"code"`
			} `json:"error"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
		assert.Equal(t, "boom", payload.Error.Message)
		assert.Equal(t, tc.wantType, payload.Error.Type, "status=%d", tc.status)
		assert.Equal(t, tc.wantCode, payload.Error.Code, "status=%d", tc.status)
	}
}

func TestAbortWithErrorSetsResponseErrorReason(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	AbortWithError(c, http.StatusForbidden, "SUBSITE_INACTIVE", "suspended")
	assert.True(t, c.IsAborted())
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "SUBSITE_INACTIVE", c.GetString("response_error_reason"))
}

type noopHTTPResponseWriter struct {
	header http.Header
}

func (w *noopHTTPResponseWriter) Header() http.Header         { return w.header }
func (w *noopHTTPResponseWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *noopHTTPResponseWriter) WriteHeader(int)             {}

func BenchmarkGatewayPathAliasCanonical(b *testing.B) {
	gin.SetMode(gin.ReleaseMode)
	r := buildRepresentativeGatewayRouter()
	h := &gatewayPathAliasHandler{
		next:  http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}),
		index: newGatewayRouteIndex(r),
	}

	paths := []struct {
		name   string
		method string
		path   string
	}{
		{"v1_messages", http.MethodPost, "/v1/messages"},
		{"v1beta_dynamic", http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent"},
		{"codex_responses", http.MethodPost, "/backend-api/codex/responses"},
	}

	for _, tc := range paths {
		b.Run(tc.name, func(b *testing.B) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			w := &noopHTTPResponseWriter{header: make(http.Header)}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				h.ServeHTTP(w, req)
			}
		})
	}
}

func BenchmarkHoneypotCanonical(b *testing.B) {
	gin.SetMode(gin.ReleaseMode)
	paths := []struct {
		name   string
		method string
		path   string
	}{
		{"v1_messages", http.MethodPost, "/v1/messages"},
		{"api_v1_login", http.MethodGet, "/api/v1/auth/login"},
	}
	for _, tc := range paths {
		b.Run(tc.name, func(b *testing.B) {
			r := gin.New()
			r.Use(Honeypot(nil))
			r.Handle(tc.method, tc.path, func(c *gin.Context) {})
			req := httptest.NewRequest(tc.method, tc.path, nil)
			w := &noopHTTPResponseWriter{header: make(http.Header)}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				r.ServeHTTP(w, req)
			}
		})
	}
}

func BenchmarkSecurityHeadersAPIV1(b *testing.B) {
	gin.SetMode(gin.ReleaseMode)
	cfg := config.CSPConfig{
		Enabled: true,
		Policy:  config.DefaultCSPPolicy,
	}
	r := gin.New()
	r.Use(SecurityHeaders(cfg, func() []string {
		return []string{"https://embed.example.test"}
	}))
	r.POST("/v1/messages", func(c *gin.Context) {})
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	w := &noopHTTPResponseWriter{header: make(http.Header, 6)}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.ServeHTTP(w, req)
	}
}
