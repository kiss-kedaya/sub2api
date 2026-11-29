package middleware

import (
	"crypto/subtle"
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

// SubsiteTenant resolves the active subsite tenant from verified edge requests.
//
// Security invariants:
//   - NEVER trusts raw X-Forwarded-Host.
//   - Only parses subsite host when cfg.Subsite.EdgeSecret is non-empty AND
//     X-Subsite-Edge-Secret matches in constant time; otherwise falls through as main site.
//   - Suspended/closed subsites are aborted with a neutral 503 (never leaking main site or other subsites).
//   - Appends Vary: Host on every response to prevent cross-domain cache poisoning.
func SubsiteTenant(subsiteService *service.SubsiteService, cfg *config.Config) gin.HandlerFunc {
	expectedSecret := ""
	if cfg != nil {
		expectedSecret = strings.TrimSpace(cfg.Subsite.EdgeSecret)
	}

	return func(c *gin.Context) {
		if c.Request != nil && c.Request.URL != nil && c.Request.URL.Path == "/internal/subsites/tls-ask" {
			c.Next()
			return
		}
		AppendVaryHeader(c, "Host")

		if subsiteService == nil || expectedSecret == "" {
			c.Next()
			return
		}

		providedSecret := c.GetHeader(SubsiteEdgeSecretHeader)
		if providedSecret == "" || subtle.ConstantTimeCompare([]byte(providedSecret), []byte(expectedSecret)) != 1 {
			c.Next()
			return
		}

		rawHost := strings.TrimSpace(c.GetHeader(SubsiteHostHeader))
		if rawHost == "" {
			rawHost = strings.TrimSpace(c.Request.Host)
		}
		if rawHost == "" {
			c.Next()
			return
		}

		tenant, found, err := subsiteService.ResolveTenantForMiddleware(c.Request.Context(), rawHost)
		if err != nil || !found || tenant == nil {
			c.Next()
			return
		}

		if tenant.IsBlocked() {
			c.Header("Cache-Control", "no-store")
			if isSubsiteAPIPath(c.Request.URL.Path) || strings.Contains(strings.ToLower(c.GetHeader("Accept")), "application/json") {
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{
					"code":    "SUBSITE_UNAVAILABLE",
					"message": "This site is temporarily unavailable",
				})
				return
			}
			c.Data(http.StatusServiceUnavailable, "text/html; charset=utf-8", []byte(neutralSubsiteUnavailableHTML))
			c.Abort()
			return
		}

		if tenant.IsActive() {
			ctx := service.WithSubsiteTenant(c.Request.Context(), tenant)
			c.Request = c.Request.WithContext(ctx)
			c.Set(SubsiteTenantContextKey, tenant)
		}

		c.Next()
	}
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
