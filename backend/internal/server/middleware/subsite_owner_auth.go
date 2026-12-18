package middleware

import (
	"errors"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// ContextKeySubsiteOwnerSubsite stores the resolved *service.Subsite owned by
// the authenticated caller on /api/v1/subsite-admin/* routes.
const ContextKeySubsiteOwnerSubsite = "subsite_owner_subsite"

// SubsiteOwnerAuthMiddleware enforces interactive subsite-owner identity and
// lifecycle write gating on /api/v1/subsite-admin/* routes.
type SubsiteOwnerAuthMiddleware gin.HandlerFunc

// SubsiteOwnerStepUpMiddleware enforces mandatory 2FA + 5-min step-up grant on
// Tier-4 and money-moving /api/v1/subsite-admin/* mutations regardless of the
// global admin step_up_enabled toggle.
type SubsiteOwnerStepUpMiddleware gin.HandlerFunc

// GetOwnedSubsiteFromContext returns the subsite attached by SubsiteOwnerAuthMiddleware.
func GetOwnedSubsiteFromContext(c *gin.Context) (*service.Subsite, bool) {
	if c == nil {
		return nil, false
	}
	val, exists := c.Get(ContextKeySubsiteOwnerSubsite)
	if !exists {
		return nil, false
	}
	sub, ok := val.(*service.Subsite)
	return sub, ok && sub != nil
}

// isReadOnlySubsitePostQuery identifies POST endpoints that perform strictly
// read-only queries (using POST body only to keep sensitive lookup inputs such
// as plaintext redeem codes out of URL query strings and access logs).
func isReadOnlySubsitePostQuery(method, fullPath, rawPath string) bool {
	if strings.ToUpper(strings.TrimSpace(method)) != http.MethodPost {
		return false
	}
	const lookupPath = "/api/v1/subsite-admin/redeem-codes/lookup"
	return strings.TrimSpace(fullPath) == lookupPath || strings.TrimSpace(rawPath) == lookupPath
}

// isPendingSubsiteAllowedMutation returns true for brand/domain setup writes
// permitted while a subsite is still in `pending` status so owners can prepare
// branding and verify DNS ownership ahead of approval.
func isPendingSubsiteAllowedMutation(method, fullPath, rawPath string) bool {
	method = strings.ToUpper(strings.TrimSpace(method))
	check := func(p string) bool {
		p = strings.TrimSpace(p)
		switch {
		case method == http.MethodPut && p == "/api/v1/subsite-admin/brand":
			return true
		case method == http.MethodPost && p == "/api/v1/subsite-admin/domains":
			return true
		case method == http.MethodPost && p == "/api/v1/subsite-admin/domains/wildcard":
			return true
		case method == http.MethodPost && p == "/api/v1/subsite-admin/domains/:id/verify-dns":
			return true
		case method == http.MethodPost && p == "/api/v1/subsite-admin/domains/:id/check-cname":
			return true
		case method == http.MethodDelete && p == "/api/v1/subsite-admin/domains/:id":
			return true
		}
		if method == http.MethodPost && strings.HasPrefix(p, "/api/v1/subsite-admin/domains/") && strings.HasSuffix(p, "/verify-dns") {
			rest := strings.TrimSuffix(strings.TrimPrefix(p, "/api/v1/subsite-admin/domains/"), "/verify-dns")
			return rest != "" && !strings.Contains(rest, "/")
		}
		if method == http.MethodPost && strings.HasPrefix(p, "/api/v1/subsite-admin/domains/") && strings.HasSuffix(p, "/check-cname") {
			rest := strings.TrimSuffix(strings.TrimPrefix(p, "/api/v1/subsite-admin/domains/"), "/check-cname")
			return rest != "" && !strings.Contains(rest, "/")
		}
		if method == http.MethodDelete && strings.HasPrefix(p, "/api/v1/subsite-admin/domains/") {
			rest := strings.TrimPrefix(p, "/api/v1/subsite-admin/domains/")
			return rest != "" && !strings.Contains(rest, "/")
		}
		return false
	}
	return check(fullPath) || check(rawPath)
}

func abortNeutralNotFound(c *gin.Context) {
	if c == nil {
		return
	}
	c.Header("Cache-Control", "no-store")
	c.AbortWithStatusJSON(http.StatusNotFound, gin.H{
		"code":    "NOT_FOUND",
		"message": "Not found",
	})
}

// NewMainSiteOnlyMiddleware silently returns a neutral 404 Not Found whenever a
// main-site-only route is invoked on a subsite host so isolated tenants cannot
// probe or discover platform-only management/application endpoints.
func NewMainSiteOnlyMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c != nil && c.Request != nil {
			if tenant, ok := service.SubsiteTenantFromContext(c.Request.Context()); ok && tenant != nil && tenant.ID > 0 {
				abortNeutralNotFound(c)
				return
			}
		}
		c.Next()
	}
}

// NewForbidPersonalAPIKeyMiddleware rejects personal API keys (uak_) and other
// non-JWT machine credentials on sensitive interactive-only user routes.
func NewForbidPersonalAPIKeyMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c == nil {
			return
		}
		authMethod := strings.TrimSpace(c.GetString("auth_method"))
		if authMethod == service.AuditAuthMethodUserAPIKey || (authMethod != "" && authMethod != service.AuditAuthMethodJWT) {
			AbortWithError(c, http.StatusForbidden, "PERSONAL_API_KEY_FORBIDDEN", "Personal API key cannot access this endpoint")
			return
		}
		c.Next()
	}
}

// NewForbidSubsiteAttributedUserMiddleware returns a neutral 404 Not Found
// (+ Cache-Control: no-store) for any user attributed to a subsite (either on
// the auth subject claim or in live DB via subsiteService), enforcing strict
// white-label zero-trace isolation on main-site-only affiliate payout routes.
func NewForbidSubsiteAttributedUserMiddleware(subsiteService *service.SubsiteService) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c == nil || c.Request == nil {
			return
		}
		if tenant, ok := service.SubsiteTenantFromContext(c.Request.Context()); ok && tenant != nil && tenant.ID > 0 {
			abortNeutralNotFound(c)
			return
		}
		subject, ok := GetAuthSubjectFromContext(c)
		if !ok || subject.UserID <= 0 {
			AbortWithError(c, http.StatusUnauthorized, "UNAUTHORIZED", "User not authenticated")
			return
		}
		if subject.SubsiteID != nil && *subject.SubsiteID > 0 {
			abortNeutralNotFound(c)
			return
		}
		if subsiteService != nil {
			subID, err := subsiteService.GetUserSubsiteIDCached(c.Request.Context(), subject.UserID)
			if err != nil {
				AbortWithError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Failed to verify account scope")
				return
			}
			if subID != nil && *subID > 0 {
				abortNeutralNotFound(c)
				return
			}
		}
		c.Next()
	}
}

// NewSubsiteOwnerAuthMiddleware constructs the subsite owner authentication
// and status-gating middleware.
func NewSubsiteOwnerAuthMiddleware(subsiteService *service.SubsiteService) SubsiteOwnerAuthMiddleware {
	return SubsiteOwnerAuthMiddleware(func(c *gin.Context) {
		if c != nil && c.Request != nil {
			if tenant, hasTenant := service.SubsiteTenantFromContext(c.Request.Context()); hasTenant && tenant != nil && tenant.ID > 0 {
				abortNeutralNotFound(c)
				return
			}
		}
		subject, ok := GetAuthSubjectFromContext(c)
		if !ok || subject.UserID <= 0 {
			AbortWithError(c, http.StatusUnauthorized, "UNAUTHORIZED", "User not authenticated")
			return
		}

		// Subsite owner console strictly requires an interactive human JWT session.
		// Personal API keys (uak_) and machine credentials are forbidden.
		authMethod := strings.TrimSpace(c.GetString("auth_method"))
		if authMethod == service.AuditAuthMethodUserAPIKey {
			AbortWithError(c, http.StatusForbidden, "PERSONAL_API_KEY_FORBIDDEN", "Personal API key cannot access subsite owner console")
			return
		}
		if authMethod != "" && authMethod != service.AuditAuthMethodJWT {
			AbortWithError(c, http.StatusForbidden, "SUBSITE_HUMAN_SESSION_REQUIRED", "Subsite owner console requires an interactive browser session")
			return
		}

		if subsiteService == nil || subsiteService.Repository() == nil {
			AbortWithError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Subsite service is unavailable")
			return
		}
		if enabled, enabledErr := subsiteService.IsSubsiteEnabled(c.Request.Context()); enabledErr != nil {
			AbortWithError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Failed to verify subsite feature availability")
			return
		} else if !enabled {
			AbortWithError(c, http.StatusForbidden, "SUBSITE_DISABLED", "Subsite feature is currently disabled")
			return
		}

		subsite, err := subsiteService.Repository().GetSubsiteByOwnerUserID(c.Request.Context(), subject.UserID)
		if err != nil {
			if errors.Is(err, service.ErrSubsiteNotFound) {
				AbortWithError(c, http.StatusForbidden, "SUBSITE_NOT_OWNER", "Current account does not own a subsite")
				return
			}
			AbortWithError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to load owned subsite")
			return
		}
		if subsite == nil || subsite.OwnerUserID != subject.UserID {
			AbortWithError(c, http.StatusForbidden, "SUBSITE_NOT_OWNER", "Current account does not own a subsite")
			return
		}

		c.Set(ContextKeySubsiteOwnerSubsite, subsite)
		c.Request = c.Request.WithContext(
			service.WithActorScope(c.Request.Context(), service.SubsiteOwnerActorScope(subject.UserID, subsite.ID)),
		)

		// Read-only methods remain visible for pending/suspended/closed owners so
		// they can inspect status banners, ledger history, and audit logs.
		method := strings.ToUpper(strings.TrimSpace(c.Request.Method))
		rawPath := ""
		if c.Request != nil && c.Request.URL != nil {
			rawPath = c.Request.URL.Path
		}
		isReadOnly := method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions ||
			isReadOnlySubsitePostQuery(method, c.FullPath(), rawPath)
		if !isReadOnly && subsite.Status != service.SubsiteStatusActive {
			if subsite.Status == service.SubsiteStatusPending {
				if !isPendingSubsiteAllowedMutation(method, c.FullPath(), rawPath) {
					AbortWithError(c, http.StatusForbidden, "SUBSITE_PENDING_APPROVAL", "Subsite is pending approval; only branding and domain verification are allowed")
					return
				}
			} else {
				AbortWithError(c, http.StatusForbidden, "SUBSITE_INACTIVE", "Subsite is suspended or closed; write operations are disabled")
				return
			}
		}

		c.Next()
	})
}

// NewSubsiteOwnerStepUpMiddleware constructs the mandatory 2FA + 5-min step-up
// gate for Tier-4 and money-moving subsite owner endpoints.
func NewSubsiteOwnerStepUpMiddleware(
	totpService *service.TotpService,
	userService *service.UserService,
) SubsiteOwnerStepUpMiddleware {
	return SubsiteOwnerStepUpMiddleware(func(c *gin.Context) {
		if !EnforceStepUpAlways(c, totpService, userService) {
			return
		}
		c.Next()
	})
}
