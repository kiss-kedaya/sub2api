package middleware

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
)

const (
	// CSPNonceKey is the context key for storing the CSP nonce
	CSPNonceKey = "csp_nonce"
	// NonceTemplate is the placeholder in CSP policy for nonce
	NonceTemplate = "__CSP_NONCE__"
	// CloudflareInsightsDomain is the domain for Cloudflare Web Analytics
	CloudflareInsightsDomain = "https://static.cloudflareinsights.com"
	// TencentCaptchaDomain is the Tencent Captcha 2.0 Web SDK domain (Chinese mainland site).
	TencentCaptchaDomain = "https://turing.captcha.qcloud.com"
	// TencentCaptchaStaticDomain is the Tencent Captcha static asset domain.
	TencentCaptchaStaticDomain = "https://*.captcha.gtimg.com"
	// TencentCaptchaCDNDomain 是天御国内站的核心 JS CDN 主机：
	// 入口脚本 TJCaptcha.js 会再从这里加载 /1/tgJCap.*.js，缺失时会被 script-src 拦截。
	TencentCaptchaCDNDomain = "https://turing.captcha.gtimg.com"
	// TencentCaptchaGlobalDomain 是天御国际站的 Web SDK 与验证弹窗 iframe 主机。
	TencentCaptchaGlobalDomain = "https://ca.turing.captcha.qcloud.com"
	// TencentCaptchaGlobalCDNDomain 是天御国际站的核心 JS CDN 主机。
	TencentCaptchaGlobalCDNDomain = "https://global.turing.captcha.gtimg.com"
	// TencentCaptchaPrehandleDomain 是天御 SDK 动态预处理脚本与预处理接口主机。
	TencentCaptchaPrehandleDomain = "https://www.tycaptcha.com"
	// TencentCaptchaJQueryDomain 是国内站入口脚本动态加载的 jQuery CDN 主机。
	TencentCaptchaJQueryDomain = "https://cloudcache.tencentcs.com"
	// TencentCaptchaRceDomain 是国际站风控校验接口主机。
	TencentCaptchaRceDomain = "https://rce.tencentrio.com"
	// TencentCaptchaWorkerSource 是天御国际站创建验证码 Web Worker 时使用的来源。
	TencentCaptchaWorkerSource = "blob:"
	// StripeDomain is the domain for Stripe.js SDK
	StripeDomain = "https://*.stripe.com"
	// AirwallexStaticDomain 是 Airwallex 生产环境 SDK 脚本域名。
	AirwallexStaticDomain = "https://static.airwallex.com"
	// AirwallexCheckoutDomain 是 Airwallex 生产环境收银台元素和 iframe 域名。
	AirwallexCheckoutDomain = "https://checkout.airwallex.com"
	// AirwallexDemoStaticDomain 是 Airwallex 沙箱环境 SDK 脚本域名（不默认注入生产 CSP，仅按需手动配置）。
	AirwallexDemoStaticDomain = "https://static-demo.airwallex.com"
	// AirwallexDemoCheckoutDomain 是 Airwallex 沙箱环境收银台元素和 iframe 域名（不默认注入生产 CSP，仅按需手动配置）。
	AirwallexDemoCheckoutDomain = "https://checkout-demo.airwallex.com"
	// CSPAllowedFrameOriginsEnv constrains dynamic/DB-driven frame-src origins
	// injected by SecurityHeaders. Set to "none" to block all dynamic origins.
	CSPAllowedFrameOriginsEnv = "CSP_ALLOWED_FRAME_ORIGINS"
)

type cspFrameOriginAllowlist struct {
	configured bool
	allowed    map[string]struct{}
}

func parseCSPAllowedFrameOriginsFromEnv() cspFrameOriginAllowlist {
	raw := strings.TrimSpace(os.Getenv(CSPAllowedFrameOriginsEnv))
	if raw == "" {
		return cspFrameOriginAllowlist{}
	}
	allowed := make(map[string]struct{})
	for _, token := range strings.Split(raw, ",") {
		entry := strings.TrimSpace(token)
		if entry == "" {
			continue
		}
		lower := strings.ToLower(entry)
		if lower == "none" || lower == "'none'" {
			return cspFrameOriginAllowlist{configured: true, allowed: map[string]struct{}{}}
		}
		if canonical := canonicalizeCSPOrigin(entry); canonical != "" {
			allowed[canonical] = struct{}{}
		}
	}
	return cspFrameOriginAllowlist{configured: true, allowed: allowed}
}

func canonicalizeCSPOrigin(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n;,*") {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.User != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return ""
	}
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		return scheme + "://" + host + ":" + port
	}
	return scheme + "://" + host
}

func (a cspFrameOriginAllowlist) blocksAll() bool {
	return a.configured && len(a.allowed) == 0
}

func (a cspFrameOriginAllowlist) filter(origins []string) []string {
	if len(origins) == 0 || a.blocksAll() {
		return nil
	}
	var filtered []string
	var seen map[string]struct{}
	for _, raw := range origins {
		origin := strings.TrimSpace(raw)
		if origin == "" || strings.ContainsAny(origin, " \t\r\n;,*") {
			continue
		}
		if a.configured {
			canonical := canonicalizeCSPOrigin(origin)
			if canonical == "" {
				continue
			}
			if _, ok := a.allowed[canonical]; !ok {
				continue
			}
		}
		if seen == nil {
			seen = make(map[string]struct{}, len(origins))
		}
		if _, dup := seen[origin]; dup {
			continue
		}
		seen[origin] = struct{}{}
		filtered = append(filtered, origin)
	}
	return filtered
}

var requiredCSPDirectiveValues = []struct {
	directive string
	value     string
}{
	// 插件配置 UI 使用同源 iframe；目标响应仍必须显式放开 X-Frame-Options，
	// 因此这里只允许 'self' 不会使其他默认 DENY 的管理/API 页面可被嵌入。
	{"frame-src", "'self'"},
	{"script-src", CloudflareInsightsDomain},
	{"script-src", TencentCaptchaDomain},
	{"frame-src", TencentCaptchaDomain},
	{"style-src", TencentCaptchaStaticDomain},
	{"script-src", TencentCaptchaCDNDomain},
	{"script-src", TencentCaptchaGlobalDomain},
	{"script-src", TencentCaptchaGlobalCDNDomain},
	{"script-src", TencentCaptchaPrehandleDomain},
	{"script-src", TencentCaptchaJQueryDomain},
	{"connect-src", TencentCaptchaDomain},
	{"connect-src", TencentCaptchaPrehandleDomain},
	{"connect-src", TencentCaptchaRceDomain},
	{"frame-src", TencentCaptchaGlobalDomain},
	{"frame-src", TencentCaptchaPrehandleDomain},
	{"worker-src", TencentCaptchaWorkerSource},
	{"script-src", StripeDomain},
	{"frame-src", StripeDomain},
	{"script-src", AirwallexStaticDomain},
	{"script-src", AirwallexCheckoutDomain},
	{"style-src", AirwallexStaticDomain},
	{"style-src", AirwallexCheckoutDomain},
	{"frame-src", AirwallexCheckoutDomain},
}

var (
	// 预分配只读 len==cap==1 切片，避免热路径对固定安全头做 Header.Set 的逐请求切片分配。
	securityHeaderNosniff           = []string{"nosniff"}
	securityHeaderReferrerPolicy    = []string{"strict-origin-when-cross-origin"}
	securityHeaderPermissionsPolicy = []string{"geolocation=(), camera=(), usb=()"}
	securityHeaderFrameDeny         = []string{"DENY"}
	securityHeaderFrameSameOrigin   = []string{"SAMEORIGIN"}
	securityHeaderAPICSP            = []string{"default-src 'none'; frame-ancestors 'none'"}
	generateNonceFunc               = GenerateNonce
)

type cspPolicyTemplate struct {
	normalParts       []string
	normalBaseLen     int
	normalNoNonce     []string
	sameOriginParts   []string
	sameOriginLen     int
	sameOriginNoNonce []string
}

type cachedDynamicCSPPolicy struct {
	origins  []string
	template cspPolicyTemplate
}

func newCSPPolicyTemplate(policy string) cspPolicyTemplate {
	normalParts, normalLen := splitCSPNonceTemplate(policy)
	sameOriginPolicy := rewriteCSPFrameAncestors(policy, "'self'")
	sameOriginParts, sameOriginLen := splitCSPNonceTemplate(sameOriginPolicy)
	return cspPolicyTemplate{
		normalParts:       normalParts,
		normalBaseLen:     normalLen,
		normalNoNonce:     []string{stripCSPNoncePlaceholder(policy)},
		sameOriginParts:   sameOriginParts,
		sameOriginLen:     sameOriginLen,
		sameOriginNoNonce: []string{stripCSPNoncePlaceholder(sameOriginPolicy)},
	}
}

func (t *cspPolicyTemplate) noNonceHeader(sameOrigin bool) []string {
	if sameOrigin {
		return t.sameOriginNoNonce
	}
	return t.normalNoNonce
}

func stripCSPNoncePlaceholder(policy string) string {
	rawDirectives := strings.Split(policy, ";")
	out := make([]string, 0, len(rawDirectives))
	for _, raw := range rawDirectives {
		fields := strings.Fields(raw)
		if len(fields) == 0 {
			continue
		}
		filtered := make([]string, 0, len(fields))
		for _, field := range fields {
			if field == NonceTemplate {
				continue
			}
			cleaned := strings.ReplaceAll(field, NonceTemplate, "")
			if cleaned != "" {
				filtered = append(filtered, cleaned)
			}
		}
		if len(filtered) == 1 {
			filtered = append(filtered, "'none'")
		}
		if len(filtered) > 0 {
			out = append(out, strings.Join(filtered, " "))
		}
	}
	return strings.Join(out, "; ")
}

func splitCSPNonceTemplate(policy string) ([]string, int) {
	parts := strings.Split(policy, NonceTemplate)
	baseLen := 0
	for _, p := range parts {
		baseLen += len(p)
	}
	return parts, baseLen
}

func (t *cspPolicyTemplate) render(sameOrigin bool, prefix, nonce, suffix string) string {
	parts := t.normalParts
	baseLen := t.normalBaseLen
	if sameOrigin {
		parts = t.sameOriginParts
		baseLen = t.sameOriginLen
	}
	if len(parts) == 1 {
		return parts[0]
	}
	replLen := len(prefix) + len(nonce) + len(suffix)
	var b strings.Builder
	b.Grow(baseLen + (len(parts)-1)*replLen)
	_, _ = b.WriteString(parts[0])
	for _, p := range parts[1:] {
		_, _ = b.WriteString(prefix)
		_, _ = b.WriteString(nonce)
		_, _ = b.WriteString(suffix)
		_, _ = b.WriteString(p)
	}
	return b.String()
}

func resolveDynamicCSPTemplate(cache *atomic.Pointer[cachedDynamicCSPPolicy], basePolicy string, origins []string) *cspPolicyTemplate {
	if cached := cache.Load(); cached != nil && slices.Equal(cached.origins, origins) {
		return &cached.template
	}
	finalPolicy := basePolicy
	for _, origin := range origins {
		if origin != "" {
			finalPolicy = addToDirective(finalPolicy, "frame-src", origin)
		}
	}
	next := &cachedDynamicCSPPolicy{
		origins:  slices.Clone(origins),
		template: newCSPPolicyTemplate(finalPolicy),
	}
	cache.Store(next)
	return &next.template
}

// GenerateNonce generates a cryptographically secure random nonce.
// 返回 error 以确保调用方在 crypto/rand 失败时能正确降级。
func GenerateNonce() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate CSP nonce: %w", err)
	}
	var encoded [24]byte
	base64.StdEncoding.Encode(encoded[:], b[:])
	return string(encoded[:]), nil
}

// GetNonceFromContext retrieves the CSP nonce from gin context
func GetNonceFromContext(c *gin.Context) string {
	if nonce, exists := c.Get(CSPNonceKey); exists {
		if s, ok := nonce.(string); ok {
			return s
		}
	}
	return ""
}

// SecurityHeadersOption configures optional runtime guards for SecurityHeaders.
type SecurityHeadersOption func(*securityHeadersOptions)

type securityHeadersOptions struct {
	isAIToolsEnabled func(context.Context) bool
}

// WithAIToolsEnabledCheck gates same-origin iframe relaxation for /canvas on the
// AI Tools feature flag.
func WithAIToolsEnabledCheck(check func(context.Context) bool) SecurityHeadersOption {
	return func(o *securityHeadersOptions) {
		o.isAIToolsEnabled = check
	}
}

// SecurityHeaders sets baseline security headers for all responses.
// getFrameSrcOrigins is an optional function that returns extra origins to inject into frame-src;
// pass nil to disable dynamic frame-src injection.
func SecurityHeaders(cfg config.CSPConfig, getFrameSrcOrigins func() []string, opts ...SecurityHeadersOption) gin.HandlerFunc {
	var options securityHeadersOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&options)
		}
	}
	policy := strings.TrimSpace(cfg.Policy)
	if policy == "" {
		policy = config.DefaultCSPPolicy
	}

	// Enhance policy with required directives (nonce placeholder and Cloudflare Insights)
	policy = enhanceCSPPolicy(policy)
	baseTemplate := newCSPPolicyTemplate(policy)
	frameOriginAllowlist := parseCSPAllowedFrameOriginsFromEnv()
	var dynamicCache atomic.Pointer[cachedDynamicCSPPolicy]

	return func(c *gin.Context) {
		hdr := c.Writer.Header()
		hdr["X-Content-Type-Options"] = securityHeaderNosniff
		hdr["Referrer-Policy"] = securityHeaderReferrerPolicy
		hdr["Permissions-Policy"] = securityHeaderPermissionsPolicy
		if isAPIRoutePath(c) {
			hdr["X-Frame-Options"] = securityHeaderFrameDeny
			if cfg.Enabled {
				hdr["Content-Security-Policy"] = securityHeaderAPICSP
			}
			c.Next()
			return
		}

		sameOrigin := isSameOriginEmbedPath(c)
		if sameOrigin && options.isAIToolsEnabled != nil && !options.isAIToolsEnabled(c.Request.Context()) {
			sameOrigin = false
		}
		if sameOrigin {
			// 无限画布页用同源 iframe 嵌 /canvas；XFO/CSP 必须在被嵌目标上放开。
			hdr["X-Frame-Options"] = securityHeaderFrameSameOrigin
		} else {
			hdr["X-Frame-Options"] = securityHeaderFrameDeny
		}

		if cfg.Enabled {
			tmpl := &baseTemplate
			// Main-site frame-src origins (home_content, purchase_subscription_url,
			// custom_menu_items) belong exclusively to the main site and are cleared on
			// subsites; skip injecting them on active subsite requests so main-site
			// domains never leak into subsite CSP headers.
			if getFrameSrcOrigins != nil && !frameOriginAllowlist.blocksAll() {
				if _, isSubsite := GetSubsiteTenantFromContext(c); !isSubsite {
					if origins := frameOriginAllowlist.filter(getFrameSrcOrigins()); len(origins) > 0 {
						tmpl = resolveDynamicCSPTemplate(&dynamicCache, policy, origins)
					}
				}
			}

			// Generate nonce for this request
			nonce, err := generateNonceFunc()
			if err != nil {
				// crypto/rand 失败时 fail-closed 移除 nonce 占位符，绝不降级放开 'unsafe-inline'
				log.Printf("[SecurityHeaders] %v — fail-closed 移除 CSP nonce 占位符", err)
				hdr["Content-Security-Policy"] = tmpl.noNonceHeader(sameOrigin)
			} else {
				c.Set(CSPNonceKey, nonce)
				hdr["Content-Security-Policy"] = []string{tmpl.render(sameOrigin, "'nonce-", nonce, "'")}
			}
		}
		c.Next()
	}
}

func isSameOriginEmbedPath(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return false
	}
	path := c.Request.URL.Path
	return path == "/canvas" || strings.HasPrefix(path, "/canvas/")
}

// AllowSameOriginEmbedHeaders lets the same origin iframe this response.
// Other pages keep DENY / frame-ancestors 'none'; only rewrite existing CSP.
func AllowSameOriginEmbedHeaders(header http.Header) {
	if header == nil {
		return
	}
	header.Set("X-Frame-Options", "SAMEORIGIN")
	values := header.Values("Content-Security-Policy")
	if len(values) == 0 {
		return
	}
	header.Del("Content-Security-Policy")
	for _, csp := range values {
		header.Add("Content-Security-Policy", rewriteCSPFrameAncestors(csp, "'self'"))
	}
}

func isAPIRoutePath(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return false
	}
	path := c.Request.URL.Path
	if strings.HasPrefix(path, "/api/") ||
		strings.HasPrefix(path, "/v1/") ||
		strings.HasPrefix(path, "/v1beta/") ||
		strings.HasPrefix(path, "/antigravity/") ||
		strings.HasPrefix(path, "/anthropic/") ||
		strings.HasPrefix(path, "/backend-api/") {
		return true
	}
	for _, prefix := range []string{
		"/responses",
		"/usage/me",
		"/images",
		"/videos",
		"/messages",
		"/chat/completions",
		"/models",
		"/custom-voices",
		"/tts",
		"/stt",
		"/embeddings",
		"/alpha/search",
		"/web_search",
		"/x_search",
		"/realtime",
	} {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

// enhanceCSPPolicy 确保 CSP 策略包含 nonce 支持和运行时组件必需域名。
// 这样旧配置文件没有及时补域名时，验证码和支付组件仍能正常加载。
func enhanceCSPPolicy(policy string) string {
	// Add nonce placeholder to script-src if not present
	if !strings.Contains(policy, NonceTemplate) && !strings.Contains(policy, "'nonce-") {
		policy = addToDirective(policy, "script-src", NonceTemplate)
	}

	for _, required := range requiredCSPDirectiveValues {
		if !directiveHasValue(policy, required.directive, required.value) {
			policy = addToDirective(policy, required.directive, required.value)
		}
	}

	return policy
}

func directiveHasValue(policy, directive, value string) bool {
	for _, rawDirective := range strings.Split(policy, ";") {
		fields := strings.Fields(strings.TrimSpace(rawDirective))
		if len(fields) == 0 || fields[0] != directive {
			continue
		}
		for _, field := range fields[1:] {
			if field == value {
				return true
			}
		}
		return false
	}
	return false
}

// addToDirective adds a value to a specific CSP directive.
// If the directive doesn't exist, it will be added after default-src.
func addToDirective(policy, directive, value string) string {
	if end, ok := cspDirectiveEnd(policy, directive); ok {
		return policy[:end] + " " + value + policy[end:]
	}
	trimmed := strings.TrimSpace(policy)
	if trimmed == "" {
		return newCSPDirective(directive, value)
	}
	if !strings.HasSuffix(trimmed, ";") {
		trimmed += ";"
	}
	return trimmed + " " + newCSPDirective(directive, value)
}

func rewriteCSPFrameAncestors(policy, value string) string {
	policy = strings.TrimSpace(policy)
	if policy == "" {
		return "frame-ancestors " + value
	}
	start := 0
	for start <= len(policy) {
		end := len(policy)
		if relativeEnd := strings.IndexByte(policy[start:], ';'); relativeEnd >= 0 {
			end = start + relativeEnd
		}
		fields := strings.Fields(policy[start:end])
		if len(fields) > 0 && fields[0] == "frame-ancestors" {
			prefix := strings.TrimRight(policy[:start], " \t")
			suffix := policy[end:]
			var b strings.Builder
			if prefix != "" {
				_, _ = b.WriteString(prefix)
				if !strings.HasSuffix(prefix, ";") {
					_, _ = b.WriteString(";")
				}
				_ = b.WriteByte(' ')
			}
			_, _ = b.WriteString("frame-ancestors ")
			_, _ = b.WriteString(value)
			_, _ = b.WriteString(suffix)
			return b.String()
		}
		if end == len(policy) {
			break
		}
		start = end + 1
	}
	return addToDirective(policy, "frame-ancestors", value)
}

func cspDirectiveEnd(policy, directive string) (int, bool) {
	start := 0
	for start <= len(policy) {
		end := len(policy)
		if relativeEnd := strings.IndexByte(policy[start:], ';'); relativeEnd >= 0 {
			end = start + relativeEnd
		}
		fields := strings.Fields(policy[start:end])
		if len(fields) > 0 && fields[0] == directive {
			return end, true
		}
		if end == len(policy) {
			break
		}
		start = end + 1
	}
	return 0, false
}

func newCSPDirective(directive, value string) string {
	if value == "'self'" {
		return directive + " 'self';"
	}
	return directive + " 'self' " + value + ";"
}
