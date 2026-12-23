package middleware

import (
	"net/http"

	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
)

// DefaultPanelRequestBodyLimit is the unified request body ceiling for /api/v1/*
// panel endpoints (2 MiB). Legitimate upload, bulk import, multimodal test, and
// rich-text/settings routes receive explicit higher route-level caps via
// DefaultPanelRequestBodyLimitOverrides so they are never falsely rejected.
const DefaultPanelRequestBodyLimit int64 = 2 << 20

// DefaultPanelRequestBodyLimitOverrides returns explicit per-route body caps
// ("METHOD /api/v1/...") for panel endpoints that legitimately accept payloads
// larger than DefaultPanelRequestBodyLimit.
func DefaultPanelRequestBodyLimitOverrides() map[string]int64 {
	return map[string]int64{
		// Ticket attachment uploads (handler enforces 5 MiB file + 1 MiB multipart envelope).
		"POST /api/v1/tickets/attachments":               8 << 20,
		"POST /api/v1/admin/tickets/attachments":         8 << 20,
		"POST /api/v1/subsite-admin/tickets/attachments": 8 << 20,

		// Alipay payout QR uploads (handler enforces 2 MiB file + 512 KiB multipart envelope).
		"POST /api/v1/user/aff/payout-account/alipay-qr":      4 << 20,
		"POST /api/v1/subsite-admin/payout-account/alipay-qr": 4 << 20,

		// Multimodal account test (frontend permits up to 6 MiB image/audio base64 JSON).
		"POST /api/v1/admin/accounts/:id/test":                       20 << 20,
		"POST /api/v1/subsite-admin/self-operated/accounts/:id/test": 20 << 20,

		// Full account / proxy migration JSON imports.
		"POST /api/v1/admin/accounts/data": 64 << 20,
		"POST /api/v1/admin/proxies/data":  32 << 20,

		// Bulk account / proxy / credential / Codex session / CRS sync / SSO imports.
		"POST /api/v1/admin/accounts/batch":                       16 << 20,
		"POST /api/v1/admin/accounts/bulk-update":                 16 << 20,
		"POST /api/v1/admin/accounts/batch-update-credentials":    16 << 20,
		"POST /api/v1/admin/accounts/import/codex-session":        16 << 20,
		"POST /api/v1/admin/accounts/sync/crs":                    16 << 20,
		"POST /api/v1/admin/accounts/sync/crs/preview":            16 << 20,
		"POST /api/v1/admin/grok/sso-to-oauth":                    16 << 20,
		"POST /api/v1/admin/proxies/batch":                        16 << 20,
		"POST /api/v1/subsite-admin/self-operated/accounts/batch": 16 << 20,

		// Bulk subscription/user migration, batch subsite ops, and large channel pricing tables.
		"POST /api/v1/admin/subscriptions/bulk-assign":                             8 << 20,
		"POST /api/v1/admin/subsites/:id/user-migrations":                          8 << 20,
		"POST /api/v1/admin/subsites/:id/user-migrations/preview":                  8 << 20,
		"POST /api/v1/subsite-admin/self-operated/channels/batch":                  8 << 20,
		"POST /api/v1/subsite-admin/self-operated/groups/batch":                    8 << 20,
		"POST /api/v1/subsite-admin/users/batch":                                   8 << 20,
		"POST /api/v1/admin/channels":                                              8 << 20,
		"PUT /api/v1/admin/channels/:id":                                           8 << 20,
		"POST /api/v1/admin/channels/domestic-pricing-batch":                       8 << 20,
		"POST /api/v1/subsite-admin/self-operated/channels":                        8 << 20,
		"PUT /api/v1/subsite-admin/self-operated/channels/:id":                     8 << 20,
		"POST /api/v1/subsite-admin/self-operated/channels/domestic-pricing-batch": 8 << 20,

		// Rich-text announcements, base64 logo settings/brand, email templates, blacklists, and redeem batches.
		"PUT /api/v1/admin/settings":                                8 << 20,
		"PUT /api/v1/admin/settings/registration-email-blacklist":   8 << 20,
		"PUT /api/v1/admin/settings/email-templates/:event/:locale": 8 << 20,
		"POST /api/v1/admin/settings/email-template-preview":        8 << 20,
		"PUT /api/v1/admin/risk-control/config":                     8 << 20,
		"PUT /api/v1/subsite-admin/brand":                           8 << 20,
		"POST /api/v1/admin/announcements":                          8 << 20,
		"PUT /api/v1/admin/announcements/:id":                       8 << 20,
		"POST /api/v1/subsite-admin/announcements":                  8 << 20,
		"PUT /api/v1/subsite-admin/announcements/:id":               8 << 20,
		"POST /api/v1/admin/redeem-codes/generate":                  8 << 20,
		"POST /api/v1/subsite-admin/redeem-codes":                   8 << 20,
		"POST /api/v1/subsite-admin/bonus-redeem-codes":             8 << 20,
	}
}

// PanelRequestBodyLimit enforces a unified default request body ceiling across
// /api/v1/* panel routes while applying route-specific relaxed caps BEFORE
// wrapping http.MaxBytesReader so higher route overrides are never choked by
// a tighter outer group limit.
func PanelRequestBodyLimit(defaultLimit int64, overrides map[string]int64) gin.HandlerFunc {
	copied := make(map[string]int64, len(overrides))
	for k, v := range overrides {
		if v > 0 {
			copied[k] = v
		}
	}
	return func(c *gin.Context) {
		if c == nil || c.Request == nil || defaultLimit <= 0 {
			c.Next()
			return
		}
		limit := defaultLimit
		if fullPath := c.FullPath(); fullPath != "" {
			if override, ok := copied[c.Request.Method+" "+fullPath]; ok && override > 0 {
				limit = override
			}
		}
		if c.Request.ContentLength > limit {
			response.ErrorWithDetails(c, http.StatusRequestEntityTooLarge, "Request body too large", "REQUEST_BODY_TOO_LARGE", nil)
			c.Abort()
			return
		}
		ctx := pkghttputil.WithRequestBodyLimit(c.Request.Context(), limit)
		c.Request = c.Request.WithContext(ctx)
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		c.Next()
	}
}

// RequestBodyLimit 使用 MaxBytesReader 限制请求体大小，并可附加实例级请求体内存预算。
func RequestBodyLimit(maxBytes int64, budgets ...*pkghttputil.BodyMemoryBudget) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := pkghttputil.WithRequestBodyLimit(c.Request.Context(), maxBytes)
		if len(budgets) > 0 && budgets[0] != nil {
			var release func()
			ctx, release = pkghttputil.WithRequestBodyMemoryBudget(ctx, budgets[0])
			defer release()
		}
		c.Request = c.Request.WithContext(ctx)
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
		c.Next()
	}
}
