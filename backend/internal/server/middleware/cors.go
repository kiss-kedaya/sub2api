package middleware

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type corsRequestPathContextKey struct{}

func hasUnsafeCORSOriginChars(value string) bool {
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c < 0x20 || c == 0x7f || c == '\\' {
			return true
		}
	}
	return false
}

// isSubsiteCrossOriginOAuthPath reports whether reqPath is strictly under the
// cross-origin OAuth broker start prefix (/api/v1/auth/oauth/).
func isSubsiteCrossOriginOAuthPath(reqPath string) bool {
	if reqPath == "" || hasUnsafeCORSOriginChars(reqPath) || strings.Contains(reqPath, "..") {
		return false
	}
	if !strings.HasPrefix(reqPath, "/api/v1/auth/oauth/") {
		return false
	}
	cleaned := path.Clean(reqPath)
	return strings.HasPrefix(cleaned, "/api/v1/auth/oauth/")
}

var corsWarningOnce sync.Once

// corsExposedHeaders are the response headers a browser script may read on a
// cross-origin response. Without this list a page sees only the CORS-safelisted
// headers, so a header the gateway forwards is present on the wire and still
// invisible to fetch().
//
// The request id and the Kimi/Moonshot cache headers are forwarded by the
// response header allowlist (util/responseheaders); a browser client verifying
// cache warm-up needs to read them, so they are exposed here too. Keep the two
// lists in step: exposing a header that is never forwarded is harmless, but
// forwarding one without exposing it reproduces this bug.
var corsExposedHeaders = []string{
	"ETag",
	"Server-Timing",
	"X-Request-Id",
	"Msh-Usage-Cache-Write-Tokens-5m",
	"Msh-Usage-Cache-Write-Tokens-1h",
	"Msh-Context-Cache-Token-Saved",
	// step-up 门控「跳过验证码」时必须让浏览器脚本读到剩余窗口，
	// 否则前端右下角的免授权倒计时在跨域部署下读不到这两个头。
	"X-StepUp-Skipped",
	"X-StepUp-Remaining",
}

// CORS 跨域中间件
func CORS(cfg config.CORSConfig) gin.HandlerFunc {
	return CORSWithDynamicOriginValidator(cfg, nil)
}

// SubsiteCORSOriginValidator returns a dynamic CORS origin validator that permits
// HTTPS origins belonging to active verified subsites strictly on cross-origin OAuth
// broker endpoints (/api/v1/auth/oauth/*) without exposing admin/user/ticket routes.
func SubsiteCORSOriginValidator(subsiteService *service.SubsiteService) func(ctx context.Context, origin string) bool {
	if subsiteService == nil {
		return nil
	}
	return func(ctx context.Context, origin string) bool {
		if hasUnsafeCORSOriginChars(origin) {
			return false
		}
		if ctx != nil {
			if reqPath, ok := ctx.Value(corsRequestPathContextKey{}).(string); ok {
				if !isSubsiteCrossOriginOAuthPath(reqPath) {
					return false
				}
			}
		}
		trimmed := strings.TrimSpace(origin)
		if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n\\") {
			return false
		}
		u, err := url.Parse(trimmed)
		if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.User != nil ||
			u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
			(u.Path != "" && u.Path != "/") {
			return false
		}
		if port := u.Port(); port != "" && port != "443" {
			return false
		}
		domain, err := service.NormalizeSubsiteDomain(u.Hostname())
		if err != nil {
			return false
		}
		return subsiteService.IsActiveDomain(ctx, domain)
	}
}

// CORSWithDynamicOriginValidator creates the CORS middleware with an optional
// dynamic origin check (e.g. active verified subsite custom domains).
func CORSWithDynamicOriginValidator(cfg config.CORSConfig, dynamicValidator func(ctx context.Context, origin string) bool) gin.HandlerFunc {
	allowedOrigins := normalizeOrigins(cfg.AllowedOrigins)
	allowAll := false
	for _, origin := range allowedOrigins {
		if origin == "*" {
			allowAll = true
			break
		}
	}
	wildcardWithSpecific := allowAll && len(allowedOrigins) > 1
	if wildcardWithSpecific {
		allowedOrigins = []string{"*"}
	}
	allowCredentials := cfg.AllowCredentials

	corsWarningOnce.Do(func() {
		if len(allowedOrigins) == 0 && dynamicValidator == nil {
			log.Println("Warning: CORS allowed_origins not configured; cross-origin requests will be rejected.")
		}
		if wildcardWithSpecific {
			log.Println("Warning: CORS allowed_origins includes '*'; wildcard will take precedence over explicit origins.")
		}
		if allowAll && allowCredentials {
			log.Println("Warning: CORS allowed_origins set to '*', disabling allow_credentials.")
		}
	})
	if allowAll && allowCredentials {
		allowCredentials = false
	}

	allowedSet := make(map[string]struct{}, len(allowedOrigins))
	for _, origin := range allowedOrigins {
		if origin == "" || origin == "*" {
			continue
		}
		allowedSet[origin] = struct{}{}
	}
	allowHeaders := []string{
		"Content-Type", "Content-Length", "Accept-Encoding", "X-CSRF-Token", "Authorization",
		"accept", "origin", "Cache-Control", "X-Requested-With", "X-API-Key", "X-Admin-UI-Request", "X-User-UI-Request",
		"X-Anthropic-sig-self", "X-End-User-Id",
	}
	// OpenAI Node SDK 会发送 x-stainless-* 请求头，需在 CORS 中显式放行。
	openAIProperties := []string{
		"lang", "package-version", "os", "arch", "retry-count", "runtime",
		"runtime-version", "async", "helper-method", "poll-helper", "custom-poll-interval", "timeout",
	}
	for _, prop := range openAIProperties {
		allowHeaders = append(allowHeaders, "x-stainless-"+prop)
	}
	allowHeadersValue := strings.Join(allowHeaders, ", ")
	exposeHeadersValue := strings.Join(corsExposedHeaders, ", ")

	return func(c *gin.Context) {
		rawOrigin := c.GetHeader("Origin")
		originUnsafe := hasUnsafeCORSOriginChars(rawOrigin)
		origin := ""
		if !originUnsafe {
			origin = strings.TrimSpace(rawOrigin)
		}
		originAllowed := allowAll
		if origin != "" && !allowAll {
			_, originAllowed = allowedSet[origin]
			if !originAllowed && dynamicValidator != nil {
				reqPath := ""
				if c.Request != nil && c.Request.URL != nil {
					reqPath = c.Request.URL.Path
				}
				validatorCtx := context.WithValue(c.Request.Context(), corsRequestPathContextKey{}, reqPath)
				originAllowed = dynamicValidator(validatorCtx, origin)
			}
		}

		if originAllowed {
			if allowAll {
				c.Writer.Header().Set("Access-Control-Allow-Origin", "*")
			} else if origin != "" {
				c.Writer.Header().Set("Access-Control-Allow-Origin", origin)
				c.Writer.Header().Add("Vary", "Origin")
			}
			if allowCredentials {
				c.Writer.Header().Set("Access-Control-Allow-Credentials", "true")
			}
			c.Writer.Header().Set("Access-Control-Allow-Headers", allowHeadersValue)
			c.Writer.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS, GET, PUT, DELETE, PATCH")
			c.Writer.Header().Set("Access-Control-Expose-Headers", exposeHeadersValue)
			c.Writer.Header().Set("Access-Control-Max-Age", "86400")
		}
		// 处理预检请求
		if c.Request.Method == http.MethodOptions {
			if originAllowed {
				c.AbortWithStatus(http.StatusNoContent)
			} else {
				c.AbortWithStatus(http.StatusForbidden)
			}
			return
		}

		c.Next()
	}
}

func normalizeOrigins(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	normalized := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		normalized = append(normalized, trimmed)
	}
	return normalized
}
