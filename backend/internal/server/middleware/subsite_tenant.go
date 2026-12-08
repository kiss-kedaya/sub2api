package middleware

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const (
	// SubsiteEdgeSecretHeader is the shared secret injected exclusively by the
	// trusted Caddy edge layer and stripped on all main-site Nginx vhosts.
	SubsiteEdgeSecretHeader = "X-Subsite-Edge-Secret"
	// SubsiteHostHeader carries the normalized request hostname from the edge proxy.
	SubsiteHostHeader = "X-Subsite-Host"
	// SubsiteTenantContextKey stores the resolved *service.SubsiteTenant in gin.Context.
	SubsiteTenantContextKey = "subsite_tenant"
)

const neutralSubsiteUnavailableHTML = `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Service Unavailable</title><style>body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;font-family:-apple-system,BlinkMacSystemFont,Segoe UI,sans-serif;background:#0f172a;color:#e2e8f0}main{max-width:420px;padding:32px;text-align:center}h1{font-size:20px;margin:0 0 12px}p{font-size:14px;color:#94a3b8;margin:0}</style></head><body><main><h1>Service Temporarily Unavailable</h1><p>This site is currently unavailable. Please contact the site administrator.</p></main></body></html>`

const neutralSubsiteNotFoundHTML = `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Not Found</title><style>body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;font-family:-apple-system,BlinkMacSystemFont,Segoe UI,sans-serif;background:#0f172a;color:#e2e8f0}main{max-width:420px;padding:32px;text-align:center}h1{font-size:20px;margin:0 0 12px}p{font-size:14px;color:#94a3b8;margin:0}</style></head><body><main><h1>Site Not Found</h1><p>This domain is not configured or not active.</p></main></body></html>`

// SubsiteTenant resolves the active subsite tenant from verified edge requests.
//
// Security invariants:
//   - NEVER trusts raw X-Forwarded-Host.
//   - Requests with NO X-Subsite-Edge-Secret header fall through as main site
//     (and never trust X-Subsite-Host / X-Forwarded-Host).
//   - Requests carrying a NON-EMPTY X-Subsite-Edge-Secret that does not match
//     any configured secret (primary or previous during rotation) fail closed
//     with neutral 503 rather than falling back to the main site and leaking
//     main-site HTML/config on a subsite domain.
//   - Once a request presents a valid X-Subsite-Edge-Secret (arriving via the
//     subsite edge ingress instead of main-site WAF), it MUST NEVER fall through
//     to the main site: resolution errors return neutral 503, blocked subsites
//     return neutral 503, and unknown/inactive/pending hosts return neutral 421/404.
//   - Appends Vary: Host on every response to prevent cross-domain cache poisoning.
func SubsiteTenant(subsiteService *service.SubsiteService, cfg *config.Config) gin.HandlerFunc {
	var expectedSecrets []string
	if cfg != nil {
		expectedSecrets = cfg.Subsite.EdgeSecrets()
	}

	return func(c *gin.Context) {
		// Only bypass tenant resolution for internal Caddy tls-ask probes (which carry
		// no X-Subsite-Host). Public subsite edge requests carrying X-Subsite-Host must
		// resolve their subsite tenant so TLSAsk returns neutral 404 without revealing
		// internal endpoint existence.
		if c.Request != nil && c.Request.URL != nil &&
			c.Request.URL.Path == "/internal/subsites/tls-ask" &&
			strings.TrimSpace(c.GetHeader(SubsiteHostHeader)) == "" {
			c.Next()
			return
		}
		AppendVaryHeader(c, "Host")

		if subsiteService == nil || len(expectedSecrets) == 0 {
			c.Next()
			return
		}

		var secretVals []string
		if c.Request != nil {
			secretVals = c.Request.Header.Values(SubsiteEdgeSecretHeader)
		}
		hasNonEmptySecret := false
		for _, v := range secretVals {
			if v != "" {
				hasNonEmptySecret = true
				break
			}
		}
		if !hasNonEmptySecret {
			c.Next()
			return
		}
		if len(secretVals) != 1 || !config.MatchSubsiteEdgeSecrets(secretVals[0], expectedSecrets) {
			path := ""
			remoteAddr := ""
			if c.Request != nil {
				if c.Request.URL != nil {
					path = c.Request.URL.Path
				}
				remoteAddr = c.Request.RemoteAddr
			}
			slog.Warn("edge ingress secret mismatch; failing closed",
				"path", path,
				"has_host_header", strings.TrimSpace(c.GetHeader(SubsiteHostHeader)) != "",
				"remote_addr", remoteAddr,
			)
			abortSubsiteNeutralError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "This site is temporarily unavailable", neutralSubsiteUnavailableHTML)
			return
		}

		// Request authenticated as arriving via subsite edge ingress.
		// Fail closed on every non-active outcome to prevent WAF bypass & domain fronting.
		rawHost := strings.TrimSpace(c.GetHeader(SubsiteHostHeader))
		if rawHost == "" {
			abortSubsiteNeutralError(c, http.StatusMisdirectedRequest, "HOST_REQUIRED", "Host header is required", neutralSubsiteNotFoundHTML)
			return
		}

		tenant, found, err := subsiteService.ResolveTenantForMiddleware(c.Request.Context(), rawHost)
		if err != nil {
			abortSubsiteNeutralError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "This site is temporarily unavailable", neutralSubsiteUnavailableHTML)
			return
		}
		if !found || tenant == nil {
			abortSubsiteNeutralError(c, http.StatusNotFound, "SITE_NOT_FOUND", "Site not found", neutralSubsiteNotFoundHTML)
			return
		}

		if tenant.IsBlocked() {
			abortSubsiteNeutralError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "This site is temporarily unavailable", neutralSubsiteUnavailableHTML)
			return
		}

		if !tenant.IsActive() {
			abortSubsiteNeutralError(c, http.StatusNotFound, "SITE_NOT_FOUND", "Site not found", neutralSubsiteNotFoundHTML)
			return
		}

		ctx := service.WithSubsiteTenant(c.Request.Context(), tenant)
		c.Request = c.Request.WithContext(ctx)
		c.Set(SubsiteTenantContextKey, tenant)

		c.Next()
	}
}

func abortSubsiteNeutralError(c *gin.Context, status int, code, message, htmlBody string) {
	c.Header("Cache-Control", "no-store")
	path := ""
	if c.Request != nil && c.Request.URL != nil {
		path = c.Request.URL.Path
	}
	if isSubsiteAPIPath(path) || strings.Contains(strings.ToLower(c.GetHeader("Accept")), "application/json") {
		c.AbortWithStatusJSON(status, gin.H{
			"code":    code,
			"message": message,
		})
		return
	}
	c.Data(status, "text/html; charset=utf-8", []byte(htmlBody))
	c.Abort()
}

// GetSubsiteTenantFromContext retrieves the resolved SubsiteTenant from gin or request context.
func GetSubsiteTenantFromContext(c *gin.Context) (*service.SubsiteTenant, bool) {
	if c == nil {
		return nil, false
	}
	if val, exists := c.Get(SubsiteTenantContextKey); exists {
		if tenant, ok := val.(*service.SubsiteTenant); ok && tenant != nil && tenant.ID > 0 {
			cp := *tenant
			return &cp, true
		}
	}
	if c.Request != nil {
		return service.SubsiteTenantFromContext(c.Request.Context())
	}
	return nil, false
}

// AppendVaryHeader ensures token is present in the HTTP Vary response header without duplicating it.
func AppendVaryHeader(c *gin.Context, token string) {
	if c == nil || c.Writer == nil || strings.TrimSpace(token) == "" {
		return
	}
	for _, existing := range c.Writer.Header().Values("Vary") {
		for _, part := range strings.Split(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return
			}
		}
	}
	c.Writer.Header().Add("Vary", token)
}

func isSubsiteAPIPath(path string) bool {
	return strings.HasPrefix(path, "/api/") ||
		strings.HasPrefix(path, "/v1/") ||
		strings.HasPrefix(path, "/v1beta/") ||
		strings.HasPrefix(path, "/internal/")
}
