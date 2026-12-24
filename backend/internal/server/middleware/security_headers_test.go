package middleware

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func TestGenerateNonce(t *testing.T) {
	t.Run("generates_valid_base64_string", func(t *testing.T) {
		nonce, err := GenerateNonce()
		require.NoError(t, err)

		// Should be valid base64
		decoded, err := base64.StdEncoding.DecodeString(nonce)
		require.NoError(t, err)

		// Should decode to 16 bytes
		assert.Len(t, decoded, 16)
	})

	t.Run("generates_unique_nonces", func(t *testing.T) {
		nonces := make(map[string]bool)
		for i := 0; i < 100; i++ {
			nonce, err := GenerateNonce()
			require.NoError(t, err)
			assert.False(t, nonces[nonce], "nonce should be unique")
			nonces[nonce] = true
		}
	})

	t.Run("nonce_has_expected_length", func(t *testing.T) {
		nonce, err := GenerateNonce()
		require.NoError(t, err)
		// 16 bytes -> 24 chars in base64 (with padding)
		assert.Len(t, nonce, 24)
	})
}

func TestGetNonceFromContext(t *testing.T) {
	t.Run("returns_nonce_when_present", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)

		expectedNonce := "test-nonce-123"
		c.Set(CSPNonceKey, expectedNonce)

		nonce := GetNonceFromContext(c)
		assert.Equal(t, expectedNonce, nonce)
	})

	t.Run("returns_empty_string_when_not_present", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)

		nonce := GetNonceFromContext(c)
		assert.Empty(t, nonce)
	})

	t.Run("returns_empty_for_wrong_type", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)

		// Set a non-string value
		c.Set(CSPNonceKey, 12345)

		// Should return empty string for wrong type (safe type assertion)
		nonce := GetNonceFromContext(c)
		assert.Empty(t, nonce)
	})
}

func TestSecurityHeaders(t *testing.T) {
	t.Run("sets_basic_security_headers", func(t *testing.T) {
		cfg := config.CSPConfig{Enabled: false}
		middleware := SecurityHeaders(cfg, nil)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

		middleware(c)

		assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
		assert.Equal(t, "DENY", w.Header().Get("X-Frame-Options"))
		assert.Equal(t, "strict-origin-when-cross-origin", w.Header().Get("Referrer-Policy"))
		assert.Equal(t, "geolocation=(), camera=(), usb=()", w.Header().Get("Permissions-Policy"))
		assert.NotContains(t, w.Header().Get("Permissions-Policy"), "microphone")
		assert.NotContains(t, w.Header().Get("Permissions-Policy"), "payment")
		assert.NotContains(t, w.Header().Get("Permissions-Policy"), "publickey-credentials")
	})

	t.Run("csp_disabled_no_csp_header", func(t *testing.T) {
		cfg := config.CSPConfig{Enabled: false}
		middleware := SecurityHeaders(cfg, nil)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

		middleware(c)

		assert.Empty(t, w.Header().Get("Content-Security-Policy"))
	})

	t.Run("csp_enabled_sets_csp_header", func(t *testing.T) {
		cfg := config.CSPConfig{
			Enabled: true,
			Policy:  "default-src 'self'",
		}
		middleware := SecurityHeaders(cfg, nil)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

		middleware(c)

		csp := w.Header().Get("Content-Security-Policy")
		assert.NotEmpty(t, csp)
		// Policy is auto-enhanced with nonce and Cloudflare Insights domain
		assert.Contains(t, csp, "default-src 'self'")
		assert.Contains(t, csp, "'nonce-")
		assert.Contains(t, csp, CloudflareInsightsDomain)
		assert.Equal(t, 1, countDirectiveValue(csp, "worker-src", TencentCaptchaWorkerSource))
	})

	t.Run("old_custom_policy_dynamically_allows_same_origin_frames", func(t *testing.T) {
		cfg := config.CSPConfig{
			Enabled: true,
			Policy:  "default-src 'self'; frame-src https://checkout.example.com",
		}
		middleware := SecurityHeaders(cfg, nil)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/admin/plugins", nil)

		middleware(c)

		csp := w.Header().Get("Content-Security-Policy")
		assert.Equal(t, 1, countDirectiveValue(csp, "frame-src", "'self'"))
		assert.Equal(t, 1, countDirectiveValue(csp, "frame-src", "https://checkout.example.com"))
		assert.Equal(t, "DENY", w.Header().Get("X-Frame-Options"))
	})

	t.Run("api_route_skips_csp_nonce_generation_and_sets_compact_csp", func(t *testing.T) {
		cfg := config.CSPConfig{
			Enabled: true,
			Policy:  "default-src 'self'; script-src 'self' __CSP_NONCE__",
		}
		middleware := SecurityHeaders(cfg, nil)

		for _, tc := range []struct {
			method string
			path   string
		}{
			{http.MethodPost, "/v1/messages"},
			{http.MethodGet, "/api/v1/users"},
			{http.MethodPost, "/api/v1/auth/logout"},
			{http.MethodGet, "/videos/vid_1/content"},
			{http.MethodPost, "/messages"},
			{http.MethodPost, "/chat/completions"},
			{http.MethodGet, "/models"},
			{http.MethodPost, "/backend-api/codex/responses"},
			{http.MethodPost, "/anthropic/v1/messages"},
			{http.MethodPost, "/embeddings"},
			{http.MethodPost, "/web_search"},
			{http.MethodGet, "/usage/me"},
		} {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(tc.method, tc.path, nil)

			middleware(c)

			assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"), tc.path)
			assert.Equal(t, "DENY", w.Header().Get("X-Frame-Options"), tc.path)
			assert.Equal(t, "strict-origin-when-cross-origin", w.Header().Get("Referrer-Policy"), tc.path)
			assert.Equal(t, "geolocation=(), camera=(), usb=()", w.Header().Get("Permissions-Policy"), tc.path)
			assert.Equal(t, "default-src 'none'; frame-ancestors 'none'", w.Header().Get("Content-Security-Policy"), tc.path)
			assert.Empty(t, GetNonceFromContext(c), tc.path)
		}

		// Frontend SPA /usage route must still be treated as a page route, not an API route.
		wPage := httptest.NewRecorder()
		cPage, _ := gin.CreateTestContext(wPage)
		cPage.Request = httptest.NewRequest(http.MethodGet, "/usage", nil)
		assert.False(t, isAPIRoutePath(cPage))
	})

	t.Run("api_route_omits_csp_when_disabled", func(t *testing.T) {
		cfg := config.CSPConfig{Enabled: false}
		middleware := SecurityHeaders(cfg, nil)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)

		middleware(c)

		assert.Empty(t, w.Header().Get("Content-Security-Policy"))
		assert.Equal(t, "geolocation=(), camera=(), usb=()", w.Header().Get("Permissions-Policy"))
	})

	t.Run("nonce_generation_failure_fails_closed_without_unsafe_inline", func(t *testing.T) {
		orig := generateNonceFunc
		generateNonceFunc = func() (string, error) {
			return "", errors.New("entropy unavailable")
		}
		t.Cleanup(func() {
			generateNonceFunc = orig
		})

		cfg := config.CSPConfig{
			Enabled: true,
			Policy:  "default-src 'self'; script-src 'self' __CSP_NONCE__; style-src 'self'; frame-ancestors 'none'",
		}
		middleware := SecurityHeaders(cfg, nil)

		// Normal page: fails closed without 'unsafe-inline', retains frame-ancestors 'none'.
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		middleware(c)

		csp := w.Header().Get("Content-Security-Policy")
		assert.NotEmpty(t, csp)
		assert.NotContains(t, csp, "'unsafe-inline'")
		assert.NotContains(t, csp, NonceTemplate)
		assert.NotContains(t, csp, "'nonce-")
		assert.Equal(t, 1, countDirectiveValue(csp, "script-src", "'self'"))
		assert.Equal(t, 1, countDirectiveValue(csp, "frame-ancestors", "'none'"))
		assert.Empty(t, GetNonceFromContext(c))

		// Same-origin embed page (/canvas/): fails closed without 'unsafe-inline', keeps frame-ancestors 'self'.
		wCanvas := httptest.NewRecorder()
		cCanvas, _ := gin.CreateTestContext(wCanvas)
		cCanvas.Request = httptest.NewRequest(http.MethodGet, "/canvas/", nil)
		middleware(cCanvas)

		canvasCSP := wCanvas.Header().Get("Content-Security-Policy")
		assert.NotContains(t, canvasCSP, "'unsafe-inline'")
		assert.NotContains(t, canvasCSP, NonceTemplate)
		assert.Equal(t, 1, countDirectiveValue(canvasCSP, "frame-ancestors", "'self'"))
		assert.Empty(t, GetNonceFromContext(cCanvas))

		// Directive with only __CSP_NONCE__ fails closed to 'none' rather than empty directive.
		stripped := stripCSPNoncePlaceholder("default-src 'self'; script-src __CSP_NONCE__")
		assert.Equal(t, "default-src 'self'; script-src 'none'", stripped)
	})

	t.Run("canvas_allows_same_origin_embed", func(t *testing.T) {
		cfg := config.CSPConfig{Enabled: true, Policy: ""}
		middleware := SecurityHeaders(cfg, nil)

		for _, path := range []string{"/canvas/", "/canvas/assets/app.js"} {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, path, nil)
			middleware(c)

			assert.Equal(t, "SAMEORIGIN", w.Header().Get("X-Frame-Options"), path)
			csp := w.Header().Get("Content-Security-Policy")
			assert.Equal(t, 1, countDirectiveValue(csp, "frame-ancestors", "'self'"), path)
			assert.Equal(t, 0, countDirectiveValue(csp, "frame-ancestors", "'none'"), path)
			assert.Contains(t, csp, "'nonce-", path)
			assert.Contains(t, csp, "script-src", path)
		}
	})

	t.Run("home_still_denies_framing", func(t *testing.T) {
		cfg := config.CSPConfig{Enabled: true, Policy: ""}
		middleware := SecurityHeaders(cfg, nil)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		middleware(c)

		assert.Equal(t, "DENY", w.Header().Get("X-Frame-Options"))
		csp := w.Header().Get("Content-Security-Policy")
		assert.Equal(t, 1, countDirectiveValue(csp, "frame-ancestors", "'none'"))
		assert.Equal(t, 0, countDirectiveValue(csp, "frame-ancestors", "'self'"))
	})

	t.Run("csp_enabled_with_nonce_placeholder", func(t *testing.T) {
		cfg := config.CSPConfig{
			Enabled: true,
			Policy:  "script-src 'self' __CSP_NONCE__",
		}
		middleware := SecurityHeaders(cfg, nil)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

		middleware(c)

		csp := w.Header().Get("Content-Security-Policy")
		assert.NotEmpty(t, csp)
		assert.NotContains(t, csp, "__CSP_NONCE__", "placeholder should be replaced")
		assert.Contains(t, csp, "'nonce-", "should contain nonce directive")

		// Verify nonce is stored in context
		nonce := GetNonceFromContext(c)
		assert.NotEmpty(t, nonce)
		assert.Contains(t, csp, "'nonce-"+nonce+"'")
	})

	t.Run("uses_default_policy_when_empty", func(t *testing.T) {
		cfg := config.CSPConfig{
			Enabled: true,
			Policy:  "",
		}
		middleware := SecurityHeaders(cfg, nil)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

		middleware(c)

		csp := w.Header().Get("Content-Security-Policy")
		assert.NotEmpty(t, csp)
		// Default policy should contain these elements
		assert.Contains(t, csp, "default-src 'self'")
		assert.Contains(t, csp, TencentCaptchaDomain)
	})

	t.Run("uses_default_policy_when_whitespace_only", func(t *testing.T) {
		cfg := config.CSPConfig{
			Enabled: true,
			Policy:  "   \t\n  ",
		}
		middleware := SecurityHeaders(cfg, nil)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

		middleware(c)

		csp := w.Header().Get("Content-Security-Policy")
		assert.NotEmpty(t, csp)
		assert.Contains(t, csp, "default-src 'self'")
	})

	t.Run("multiple_nonce_placeholders_replaced", func(t *testing.T) {
		cfg := config.CSPConfig{
			Enabled: true,
			Policy:  "script-src __CSP_NONCE__; style-src __CSP_NONCE__",
		}
		middleware := SecurityHeaders(cfg, nil)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

		middleware(c)

		csp := w.Header().Get("Content-Security-Policy")
		nonce := GetNonceFromContext(c)

		// Count occurrences of the nonce
		count := strings.Count(csp, "'nonce-"+nonce+"'")
		assert.Equal(t, 2, count, "both placeholders should be replaced with same nonce")
	})

	t.Run("calls_next_handler", func(t *testing.T) {
		cfg := config.CSPConfig{Enabled: true, Policy: "default-src 'self'"}
		middleware := SecurityHeaders(cfg, nil)

		nextCalled := false
		router := gin.New()
		router.Use(middleware)
		router.GET("/test", func(c *gin.Context) {
			nextCalled = true
			c.Status(http.StatusOK)
		})

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		router.ServeHTTP(w, req)

		assert.True(t, nextCalled, "next handler should be called")
		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("nonce_unique_per_request", func(t *testing.T) {
		cfg := config.CSPConfig{
			Enabled: true,
			Policy:  "script-src __CSP_NONCE__",
		}
		middleware := SecurityHeaders(cfg, nil)

		nonces := make(map[string]bool)
		for i := 0; i < 10; i++ {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

			middleware(c)

			nonce := GetNonceFromContext(c)
			assert.False(t, nonces[nonce], "nonce should be unique per request")
			nonces[nonce] = true
		}
	})
}

func TestCSPNonceKey(t *testing.T) {
	t.Run("constant_value", func(t *testing.T) {
		assert.Equal(t, "csp_nonce", CSPNonceKey)
	})
}

func TestNonceTemplate(t *testing.T) {
	t.Run("constant_value", func(t *testing.T) {
		assert.Equal(t, "__CSP_NONCE__", NonceTemplate)
	})
}

func TestEnhanceCSPPolicy(t *testing.T) {
	t.Run("adds_nonce_placeholder_if_missing", func(t *testing.T) {
		policy := "default-src 'self'; script-src 'self'"
		enhanced := enhanceCSPPolicy(policy)

		assert.Contains(t, enhanced, NonceTemplate)
		assert.Contains(t, enhanced, CloudflareInsightsDomain)
	})

	t.Run("allows_only_same_origin_plugin_frames", func(t *testing.T) {
		policy := "default-src 'self'; frame-src https://checkout.example.com"
		enhanced := enhanceCSPPolicy(policy)

		assert.Equal(t, 1, countDirectiveValue(enhanced, "frame-src", "'self'"))
		assert.Equal(t, 1, countDirectiveValue(enhanced, "frame-src", "https://checkout.example.com"))
		assert.NotContains(t, enhanced, "frame-src *")
	})

	t.Run("adds_same_origin_frame_source_once_when_directive_is_missing", func(t *testing.T) {
		enhanced := enhanceCSPPolicy("default-src 'self'; script-src 'self'")

		assert.Equal(t, 1, countDirectiveValue(enhanced, "frame-src", "'self'"))
	})

	t.Run("does_not_duplicate_nonce_placeholder", func(t *testing.T) {
		policy := "default-src 'self'; script-src 'self' __CSP_NONCE__"
		enhanced := enhanceCSPPolicy(policy)

		// Should not duplicate
		count := strings.Count(enhanced, NonceTemplate)
		assert.Equal(t, 1, count)
	})

	t.Run("does_not_duplicate_cloudflare_domain", func(t *testing.T) {
		policy := "default-src 'self'; script-src 'self' https://static.cloudflareinsights.com"
		enhanced := enhanceCSPPolicy(policy)

		count := strings.Count(enhanced, CloudflareInsightsDomain)
		assert.Equal(t, 1, count)
	})

	t.Run("adds_tencent_captcha_domain_for_web_sdk", func(t *testing.T) {
		policy := "default-src 'self'; script-src 'self' __CSP_NONCE__"
		enhanced := enhanceCSPPolicy(policy)

		assert.Equal(t, 1, countDirectiveValue(enhanced, "script-src", TencentCaptchaDomain))
		assert.Equal(t, 1, countDirectiveValue(enhanced, "frame-src", TencentCaptchaDomain))
		assert.Equal(t, 1, countDirectiveValue(enhanced, "style-src", TencentCaptchaStaticDomain))
		assert.Contains(t, config.DefaultCSPPolicy, "style-src 'self' 'unsafe-inline' https://*.captcha.gtimg.com")

		// 入口脚本会再从 CDN 拉核心 JS，国际站还会换用 ca./global. 两个主机；
		// 缺任意一个都会让天御 SDK 触发 script-src 拦截。
		assert.Equal(t, 1, countDirectiveValue(enhanced, "script-src", TencentCaptchaCDNDomain))
		assert.Equal(t, 1, countDirectiveValue(enhanced, "script-src", TencentCaptchaGlobalDomain))
		assert.Equal(t, 1, countDirectiveValue(enhanced, "script-src", TencentCaptchaGlobalCDNDomain))
		assert.Equal(t, 1, countDirectiveValue(enhanced, "script-src", TencentCaptchaPrehandleDomain))
		assert.Equal(t, 1, countDirectiveValue(enhanced, "script-src", TencentCaptchaJQueryDomain))
		assert.Equal(t, 1, countDirectiveValue(enhanced, "connect-src", TencentCaptchaDomain))
		assert.Equal(t, 1, countDirectiveValue(enhanced, "connect-src", TencentCaptchaPrehandleDomain))
		assert.Equal(t, 1, countDirectiveValue(enhanced, "connect-src", TencentCaptchaRceDomain))
		assert.Equal(t, 1, countDirectiveValue(enhanced, "frame-src", TencentCaptchaGlobalDomain))
		assert.Equal(t, 1, countDirectiveValue(enhanced, "frame-src", TencentCaptchaPrehandleDomain))
		assert.Equal(t, 1, countDirectiveValue(enhanced, "worker-src", TencentCaptchaWorkerSource))
	})

	t.Run("does_not_duplicate_tencent_captcha_worker_source", func(t *testing.T) {
		policy := "default-src 'self'; worker-src 'self' blob:; script-src 'self' __CSP_NONCE__"
		enhanced := enhanceCSPPolicy(policy)

		assert.Equal(t, 1, countDirectiveValue(enhanced, "worker-src", TencentCaptchaWorkerSource))
	})

	t.Run("default_policy_already_carries_tencent_captcha_domains", func(t *testing.T) {
		// 默认策略与中间件强制注入表必须同形，否则 config.example.yaml 会误导自建用户
		for _, required := range requiredCSPDirectiveValues {
			assert.Equal(t, 1, countDirectiveValue(config.DefaultCSPPolicy, required.directive, required.value),
				"DefaultCSPPolicy 缺少 %s %s", required.directive, required.value)
		}
		assert.NotContains(t, config.DefaultCSPPolicy, AirwallexDemoStaticDomain)
		assert.NotContains(t, config.DefaultCSPPolicy, AirwallexDemoCheckoutDomain)
	})

	t.Run("empty_policy_omits_airwallex_demo_domains_while_explicit_policy_preserves_them", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		rDefault := gin.New()
		rDefault.Use(SecurityHeaders(config.CSPConfig{Enabled: true, Policy: ""}, nil))
		rDefault.GET("/", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
		wDefault := httptest.NewRecorder()
		rDefault.ServeHTTP(wDefault, httptest.NewRequest(http.MethodGet, "/", nil))
		defaultCSP := wDefault.Header().Get("Content-Security-Policy")
		assert.Contains(t, defaultCSP, AirwallexStaticDomain)
		assert.Contains(t, defaultCSP, AirwallexCheckoutDomain)
		assert.NotContains(t, defaultCSP, AirwallexDemoStaticDomain)
		assert.NotContains(t, defaultCSP, AirwallexDemoCheckoutDomain)

		explicit := "default-src 'self'; script-src 'self' __CSP_NONCE__ " + AirwallexDemoStaticDomain + "; frame-src 'self' " + AirwallexDemoCheckoutDomain
		rExplicit := gin.New()
		rExplicit.Use(SecurityHeaders(config.CSPConfig{Enabled: true, Policy: explicit}, nil))
		rExplicit.GET("/", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
		wExplicit := httptest.NewRecorder()
		rExplicit.ServeHTTP(wExplicit, httptest.NewRequest(http.MethodGet, "/", nil))
		explicitCSP := wExplicit.Header().Get("Content-Security-Policy")
		assert.Contains(t, explicitCSP, AirwallexDemoStaticDomain)
		assert.Contains(t, explicitCSP, AirwallexDemoCheckoutDomain)
	})

	t.Run("handles_policy_without_script_src", func(t *testing.T) {
		policy := "default-src 'self'"
		enhanced := enhanceCSPPolicy(policy)

		assert.Contains(t, enhanced, "script-src")
		assert.Contains(t, enhanced, NonceTemplate)
		assert.Contains(t, enhanced, CloudflareInsightsDomain)
	})

	t.Run("preserves_existing_nonce", func(t *testing.T) {
		policy := "script-src 'self' 'nonce-existing'"
		enhanced := enhanceCSPPolicy(policy)

		// Should not add placeholder if nonce already exists
		assert.NotContains(t, enhanced, NonceTemplate)
		assert.Contains(t, enhanced, "'nonce-existing'")
	})

	t.Run("adds_production_airwallex_domains_without_demo_domains", func(t *testing.T) {
		policy := "default-src 'self'; script-src 'self' __CSP_NONCE__; style-src 'self'; frame-src 'self'"
		enhanced := enhanceCSPPolicy(policy)

		assert.Contains(t, enhanced, "script-src 'self' __CSP_NONCE__")
		assert.Contains(t, enhanced, AirwallexStaticDomain)
		assert.Contains(t, enhanced, AirwallexCheckoutDomain)
		assert.NotContains(t, enhanced, AirwallexDemoStaticDomain)
		assert.NotContains(t, enhanced, AirwallexDemoCheckoutDomain)
		assert.Contains(t, enhanced, "style-src 'self'")
		assert.Contains(t, enhanced, "frame-src 'self'")
	})

	t.Run("does_not_duplicate_airwallex_domains", func(t *testing.T) {
		policy := "default-src 'self'; script-src 'self' https://static.airwallex.com; frame-src https://checkout.airwallex.com"
		enhanced := enhanceCSPPolicy(policy)

		assert.Equal(t, 1, countDirectiveValue(enhanced, "script-src", AirwallexStaticDomain))
		assert.Equal(t, 1, countDirectiveValue(enhanced, "script-src", AirwallexCheckoutDomain))
		assert.Equal(t, 1, countDirectiveValue(enhanced, "style-src", AirwallexStaticDomain))
		assert.Equal(t, 1, countDirectiveValue(enhanced, "style-src", AirwallexCheckoutDomain))
		assert.Equal(t, 1, countDirectiveValue(enhanced, "frame-src", AirwallexCheckoutDomain))
		assert.Equal(t, 0, countDirectiveValue(enhanced, "script-src", AirwallexDemoStaticDomain))
		assert.Equal(t, 0, countDirectiveValue(enhanced, "script-src", AirwallexDemoCheckoutDomain))
		assert.Equal(t, 0, countDirectiveValue(enhanced, "style-src", AirwallexDemoStaticDomain))
		assert.Equal(t, 0, countDirectiveValue(enhanced, "style-src", AirwallexDemoCheckoutDomain))
		assert.Equal(t, 0, countDirectiveValue(enhanced, "frame-src", AirwallexDemoCheckoutDomain))
	})
}

func countDirectiveValue(policy, directive, value string) int {
	for _, rawDirective := range strings.Split(policy, ";") {
		fields := strings.Fields(strings.TrimSpace(rawDirective))
		if len(fields) == 0 || fields[0] != directive {
			continue
		}
		count := 0
		for _, field := range fields[1:] {
			if field == value {
				count++
			}
		}
		return count
	}
	return 0
}

func TestAddToDirective(t *testing.T) {
	t.Run("adds_to_existing_directive", func(t *testing.T) {
		policy := "script-src 'self'; style-src 'self'"
		result := addToDirective(policy, "script-src", "https://example.com")

		assert.Contains(t, result, "script-src 'self' https://example.com")
	})

	t.Run("creates_directive_if_not_exists", func(t *testing.T) {
		policy := "default-src 'self'"
		result := addToDirective(policy, "script-src", "https://example.com")

		assert.Contains(t, result, "script-src")
		assert.Contains(t, result, "https://example.com")
	})

	t.Run("handles_directive_at_end_without_semicolon", func(t *testing.T) {
		policy := "default-src 'self'; script-src 'self'"
		result := addToDirective(policy, "script-src", "https://example.com")

		assert.Contains(t, result, "https://example.com")
	})

	t.Run("handles_empty_policy", func(t *testing.T) {
		policy := ""
		result := addToDirective(policy, "script-src", "https://example.com")

		assert.Contains(t, result, "script-src")
		assert.Contains(t, result, "https://example.com")
	})

	t.Run("does_not_match_a_directive_name_suffix", func(t *testing.T) {
		policy := "default-src 'none'; child-frame-src https://legacy.example.com"
		result := addToDirective(policy, "frame-src", "'self'")

		assert.Equal(t, 1, countDirectiveValue(result, "frame-src", "'self'"))
		assert.Equal(t, 0, countDirectiveValue(result, "child-frame-src", "'self'"))
		assert.Equal(t, 1, countDirectiveValue(result, "child-frame-src", "https://legacy.example.com"))
	})
}

func TestRewriteCSPFrameAncestors(t *testing.T) {
	t.Run("replaces_none", func(t *testing.T) {
		got := rewriteCSPFrameAncestors("default-src 'self'; frame-ancestors 'none'; base-uri 'self'", "'self'")
		assert.Equal(t, 1, countDirectiveValue(got, "frame-ancestors", "'self'"))
		assert.Equal(t, 0, countDirectiveValue(got, "frame-ancestors", "'none'"))
		assert.Contains(t, got, "default-src 'self'")
		assert.Contains(t, got, "base-uri 'self'")
	})

	t.Run("adds_when_missing", func(t *testing.T) {
		got := rewriteCSPFrameAncestors("default-src 'self'; script-src 'self'", "'self'")
		assert.Equal(t, 1, countDirectiveValue(got, "frame-ancestors", "'self'"))
	})

	t.Run("replaces_foreign_ancestors", func(t *testing.T) {
		got := rewriteCSPFrameAncestors("frame-ancestors https://evil.example", "'self'")
		assert.Equal(t, 1, countDirectiveValue(got, "frame-ancestors", "'self'"))
		assert.NotContains(t, got, "evil.example")
	})
}

func TestAllowSameOriginEmbedHeaders(t *testing.T) {
	header := http.Header{}
	header.Set("X-Frame-Options", "DENY")
	header.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")

	AllowSameOriginEmbedHeaders(header)

	assert.Equal(t, []string{"SAMEORIGIN"}, header.Values("X-Frame-Options"))
	csp := header.Get("Content-Security-Policy")
	assert.Equal(t, 1, countDirectiveValue(csp, "frame-ancestors", "'self'"))
	assert.Equal(t, 0, countDirectiveValue(csp, "frame-ancestors", "'none'"))
}

func TestSecurityHeaders_SkipsMainSiteFrameSrcOriginsOnSubsites(t *testing.T) {
	cfg := config.CSPConfig{
		Enabled: true,
		Policy:  "default-src 'self'; script-src 'self' __CSP_NONCE__; frame-src 'self'",
	}
	mw := SecurityHeaders(cfg, func() []string {
		return []string{"https://pay.main-site.test", "https://docs.main-site.test"}
	})

	// Main-site request receives configured main-site frame-src origins.
	wMain := httptest.NewRecorder()
	cMain, _ := gin.CreateTestContext(wMain)
	cMain.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	mw(cMain)
	mainCSP := wMain.Header().Get("Content-Security-Policy")
	require.Contains(t, mainCSP, "https://pay.main-site.test")
	require.Contains(t, mainCSP, "https://docs.main-site.test")

	// Active subsite request MUST NOT leak main-site frame-src origins into CSP.
	wSub := httptest.NewRecorder()
	cSub, _ := gin.CreateTestContext(wSub)
	reqSub := httptest.NewRequest(http.MethodGet, "/", nil)
	tenant := &service.SubsiteTenant{
		ID:           9,
		Status:       service.SubsiteStatusActive,
		Domain:       "partner.example.test",
		DomainStatus: service.SubsiteDomainStatusActive,
	}
	reqSub = reqSub.WithContext(service.WithSubsiteTenant(reqSub.Context(), tenant))
	cSub.Request = reqSub
	cSub.Set(SubsiteTenantContextKey, tenant)
	mw(cSub)
	subCSP := wSub.Header().Get("Content-Security-Policy")
	require.NotEmpty(t, subCSP)
	require.NotContains(t, subCSP, "https://pay.main-site.test")
	require.NotContains(t, subCSP, "https://docs.main-site.test")
}

func TestSecurityHeaders_FrameSrcEnvAllowlist(t *testing.T) {
	cfg := config.CSPConfig{
		Enabled: true,
		Policy:  "default-src 'self'; script-src 'self' __CSP_NONCE__; frame-src 'self'",
	}
	dbOrigins := func() []string {
		return []string{
			"https://pay.main-site.test",
			"https://docs.main-site.test",
			"https://evil.attacker.test",
		}
	}

	t.Run("none_blocks_all_dynamic_db_origins", func(t *testing.T) {
		t.Setenv(CSPAllowedFrameOriginsEnv, "none")
		called := false
		mw := SecurityHeaders(cfg, func() []string {
			called = true
			return dbOrigins()
		})

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		mw(c)

		csp := w.Header().Get("Content-Security-Policy")
		require.False(t, called, "provider should not be invoked when CSP_ALLOWED_FRAME_ORIGINS=none")
		require.NotContains(t, csp, "https://pay.main-site.test")
		require.NotContains(t, csp, "https://docs.main-site.test")
		require.NotContains(t, csp, "https://evil.attacker.test")
		// Static baseline frame-src entries remain intact.
		require.Equal(t, 1, countDirectiveValue(csp, "frame-src", "'self'"))
	})

	t.Run("allowlist_permits_only_exact_origins", func(t *testing.T) {
		t.Setenv(CSPAllowedFrameOriginsEnv, "https://pay.main-site.test:443, https://other.allowed.test")
		mw := SecurityHeaders(cfg, dbOrigins)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		mw(c)

		csp := w.Header().Get("Content-Security-Policy")
		require.Equal(t, 1, countDirectiveValue(csp, "frame-src", "https://pay.main-site.test"))
		require.NotContains(t, csp, "https://docs.main-site.test")
		require.NotContains(t, csp, "https://evil.attacker.test")
	})

	t.Run("wildcard_or_malformed_allowlist_fails_closed", func(t *testing.T) {
		t.Setenv(CSPAllowedFrameOriginsEnv, "https://*.main-site.test, *")
		mw := SecurityHeaders(cfg, dbOrigins)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		mw(c)

		csp := w.Header().Get("Content-Security-Policy")
		require.NotContains(t, csp, "https://pay.main-site.test")
		require.NotContains(t, csp, "https://docs.main-site.test")
		require.NotContains(t, csp, "https://evil.attacker.test")
	})

	t.Run("rejects_csp_injection_characters_even_when_env_unset", func(t *testing.T) {
		t.Setenv(CSPAllowedFrameOriginsEnv, "")
		mw := SecurityHeaders(cfg, func() []string {
			return []string{"https://ok.example.test", "https://bad.test; script-src 'unsafe-inline'"}
		})

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		mw(c)

		csp := w.Header().Get("Content-Security-Policy")
		require.Equal(t, 1, countDirectiveValue(csp, "frame-src", "https://ok.example.test"))
		require.NotContains(t, csp, "bad.test")
		require.NotContains(t, csp, "'unsafe-inline';")
	})
}

func TestSecurityHeaders_CanvasEmbedAllowedOnSubsiteAndDeniedWhenAIToolsDisabled(t *testing.T) {
	cfg := config.CSPConfig{Enabled: true, Policy: ""}

	t.Run("active_subsite_allows_sameorigin_on_canvas_without_main_frame_src", func(t *testing.T) {
		mw := SecurityHeaders(cfg, func() []string { return []string{"https://pay.main-site.test"} })
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodGet, "/canvas/", nil)
		tenant := &service.SubsiteTenant{
			ID:           15,
			Status:       service.SubsiteStatusActive,
			Domain:       "sub.example.test",
			DomainStatus: service.SubsiteDomainStatusActive,
		}
		req = req.WithContext(service.WithSubsiteTenant(req.Context(), tenant))
		c.Request = req
		c.Set(SubsiteTenantContextKey, tenant)

		mw(c)
		require.Equal(t, "SAMEORIGIN", w.Header().Get("X-Frame-Options"))
		csp := w.Header().Get("Content-Security-Policy")
		require.Equal(t, 1, countDirectiveValue(csp, "frame-ancestors", "'self'"))
		require.Equal(t, 0, countDirectiveValue(csp, "frame-ancestors", "'none'"))
		require.NotContains(t, csp, "https://pay.main-site.test")
	})

	t.Run("ai_tools_disabled_keeps_deny_on_canvas_for_main_and_subsite", func(t *testing.T) {
		mw := SecurityHeaders(cfg, nil, WithAIToolsEnabledCheck(func(context.Context) bool { return false }))
		for _, withSubsite := range []bool{false, true} {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			req := httptest.NewRequest(http.MethodGet, "/canvas/", nil)
			if withSubsite {
				tenant := &service.SubsiteTenant{
					ID:           15,
					Status:       service.SubsiteStatusActive,
					Domain:       "sub.example.test",
					DomainStatus: service.SubsiteDomainStatusActive,
				}
				req = req.WithContext(service.WithSubsiteTenant(req.Context(), tenant))
				c.Set(SubsiteTenantContextKey, tenant)
			}
			c.Request = req

			mw(c)
			require.Equal(t, "DENY", w.Header().Get("X-Frame-Options"))
			csp := w.Header().Get("Content-Security-Policy")
			require.Equal(t, 1, countDirectiveValue(csp, "frame-ancestors", "'none'"))
			require.Equal(t, 0, countDirectiveValue(csp, "frame-ancestors", "'self'"))
		}
	})
}

// Benchmark tests
func BenchmarkGenerateNonce(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_, _ = GenerateNonce()
	}
}

func BenchmarkSecurityHeadersMiddleware(b *testing.B) {
	cfg := config.CSPConfig{
		Enabled: true,
		Policy:  "script-src 'self' __CSP_NONCE__",
	}
	middleware := SecurityHeaders(cfg, nil)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		middleware(c)
	}
}
