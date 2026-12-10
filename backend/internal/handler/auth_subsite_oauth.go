package handler

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

const (
	oauthSubsiteOriginCookieName       = "oauth_origin"
	legacyOAuthSubsiteOriginCookieName = "oauth_subsite_origin"
	oauthSubsiteOriginCookiePath       = oauthPendingBrowserCookiePath
	oauthSubsiteCallbackPath           = "/auth/handoff-callback"

	oauthSubsiteIDStateKey     = "subsite_id"
	oauthSubsiteDomainStateKey = "subsite_domain"

	oauthBoundSubsiteTenantContextKey = "_oauth_bound_subsite_tenant"
)

type oauthBoundSubsiteResolution struct {
	resolved bool
	tenant   *service.SubsiteTenant
}

// SubsiteOAuthTicketRequest requests a 30s single-use cross-domain login ticket
// for handing an authenticated main-site broker session back to an active subsite.
type SubsiteOAuthTicketRequest struct {
	SubsiteDomain string `json:"subsite_domain" binding:"required"`
	Redirect      string `json:"redirect,omitempty"`
}

// SubsiteOAuthTicketResponse returns the opaque 30s single-use ticket and safe
// fragment callback URL targeting the verified active subsite domain.
type SubsiteOAuthTicketResponse struct {
	Ticket        string `json:"ticket"`
	SubsiteDomain string `json:"subsite_domain"`
	CallbackURL   string `json:"callback_url"`
	Redirect      string `json:"redirect"`
	ExpiresIn     int    `json:"expires_in"`
}

// SubsiteOAuthExchangeRequest redeems a 30s single-use opaque ticket on the
// matching active subsite custom domain.
type SubsiteOAuthExchangeRequest struct {
	Ticket string `json:"ticket" binding:"required"`
}

// SubsiteOAuthExchangeResponse extends AuthResponse with redirect metadata.
type SubsiteOAuthExchangeResponse struct {
	AuthResponse
	Redirect string `json:"redirect,omitempty"`
	Provider string `json:"provider,omitempty"`
}

// SetSubsiteServices injects the subsite tenant resolver and OAuth broker service.
func (h *AuthHandler) SetSubsiteServices(subsiteSvc *service.SubsiteService, broker *service.SubsiteOAuthBrokerService) {
	if h == nil {
		return
	}
	if subsiteSvc != nil && h.subsiteService != subsiteSvc {
		subsiteSvc.OnInvalidate(h.InvalidateCurrentUserCache)
	}
	h.subsiteService = subsiteSvc
	h.subsiteOAuthBroker = broker
}

// InvalidateCurrentUserCache clears the short-lived /api/v1/auth/me cache on this node.
func (h *AuthHandler) InvalidateCurrentUserCache() {
	if h == nil {
		return
	}
	h.currentUserCache.clear()
}

func buildSubsiteOriginCookieValue(subsiteID int64, domain, secret string) string {
	secret = strings.TrimSpace(secret)
	if subsiteID <= 0 || strings.TrimSpace(domain) == "" || secret == "" {
		return ""
	}
	payload := fmt.Sprintf("%d:%s", subsiteID, domain)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + sig
}

func parseSubsiteOriginCookieValue(raw, secret string) (int64, string, bool) {
	raw = strings.TrimSpace(raw)
	secret = strings.TrimSpace(secret)
	if raw == "" || secret == "" {
		return 0, "", false
	}
	dot := strings.LastIndexByte(raw, '.')
	if dot <= 0 || dot >= len(raw)-1 {
		return 0, "", false
	}
	payload := raw[:dot]
	sig := raw[dot+1:]
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(sig), []byte(expected)) {
		return 0, "", false
	}
	colon := strings.IndexByte(payload, ':')
	if colon <= 0 || colon >= len(payload)-1 {
		return 0, "", false
	}
	id, err := strconv.ParseInt(payload[:colon], 10, 64)
	if err != nil || id <= 0 {
		return 0, "", false
	}
	domain, err := service.NormalizeSubsiteDomain(payload[colon+1:])
	if err != nil {
		return 0, "", false
	}
	return id, domain, true
}

func requestHasCookie(c *gin.Context, cookieName string) bool {
	if c == nil || c.Request == nil || cookieName == "" {
		return false
	}
	_, err := c.Request.Cookie(cookieName)
	return err == nil
}

func legacyOriginCookieAlias(cookieName string) string {
	switch cookieName {
	case oauthSubsiteOriginCookieName:
		return legacyOAuthSubsiteOriginCookieName
	case wechatPaymentOAuthSubsiteOrigin:
		return legacyWechatPaymentOAuthSubsiteOrigin
	default:
		return ""
	}
}

func clearSubsiteOriginCookie(c *gin.Context, cookieName, cookiePath string, secure bool) {
	if c == nil || c.Writer == nil {
		return
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     cookieName,
		Value:    "",
		Path:     cookiePath,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
	if legacy := legacyOriginCookieAlias(cookieName); legacy != "" && requestHasCookie(c, legacy) {
		http.SetCookie(c.Writer, &http.Cookie{
			Name:     legacy,
			Value:    "",
			Path:     cookiePath,
			MaxAge:   -1,
			HttpOnly: true,
			Secure:   secure,
			SameSite: http.SameSiteLaxMode,
		})
	}
}

func clearOAuthSubsiteOriginCookie(c *gin.Context, secure bool) {
	clearSubsiteOriginCookie(c, oauthSubsiteOriginCookieName, oauthSubsiteOriginCookiePath, secure)
}

func (h *AuthHandler) captureOAuthSubsiteOriginTenantForProvider(c *gin.Context, provider string, secure bool) (*service.SubsiteTenant, bool) {
	return h.captureSubsiteOriginCookieTenantForProvider(c, oauthSubsiteOriginCookieName, oauthSubsiteOriginCookiePath, oauthPendingCookieMaxAgeSec, secure, provider)
}

func (h *AuthHandler) captureSubsiteOriginCookieTenant(c *gin.Context, cookieName, cookiePath string, maxAge int, secure bool) (*service.SubsiteTenant, bool) {
	return h.captureSubsiteOriginCookieTenantForProvider(c, cookieName, cookiePath, maxAge, secure, "")
}

func (h *AuthHandler) captureSubsiteOriginCookieTenantForProvider(c *gin.Context, cookieName, cookiePath string, maxAge int, secure bool, provider string) (*service.SubsiteTenant, bool) {
	if c == nil {
		return nil, true
	}
	ctx := c.Request.Context()
	rawDomain := strings.TrimSpace(c.Query("subsite_domain"))
	var tenant *service.SubsiteTenant

	if ctxTenant, hasCtx := service.SubsiteTenantFromContext(ctx); hasCtx && ctxTenant != nil && ctxTenant.IsActive() {
		if rawDomain != "" && !strings.EqualFold(rawDomain, ctxTenant.Domain) {
			clearSubsiteOriginCookie(c, cookieName, cookiePath, secure)
			response.ErrorFrom(c, infraerrors.BadRequest("INVALID_REQUEST", "invalid request"))
			return nil, false
		}
		if provider != "" && h != nil && h.settingSvc != nil {
			if err := h.settingSvc.CheckSubsiteOAuthPolicy(ctx, ctxTenant.ID, provider, true); err != nil {
				clearSubsiteOriginCookie(c, cookieName, cookiePath, secure)
				response.ErrorFrom(c, err)
				return nil, false
			}
		}
		tenant = ctxTenant
	} else if rawDomain != "" {
		if h == nil || h.subsiteService == nil {
			clearSubsiteOriginCookie(c, cookieName, cookiePath, secure)
			response.ErrorFrom(c, service.ErrSubsiteDomainInvalid)
			return nil, false
		}
		resolved, err := h.subsiteService.ResolveActiveTenantByDomain(ctx, rawDomain)
		if err != nil || resolved == nil || !resolved.IsActive() {
			clearSubsiteOriginCookie(c, cookieName, cookiePath, secure)
			response.ErrorFrom(c, service.ErrSubsiteDomainInvalid)
			return nil, false
		}
		if provider != "" && h != nil && h.settingSvc != nil {
			if err := h.settingSvc.CheckSubsiteOAuthPolicy(ctx, resolved.ID, provider, false); err != nil {
				clearSubsiteOriginCookie(c, cookieName, cookiePath, secure)
				response.ErrorFrom(c, err)
				return nil, false
			}
		}
		tenant = resolved
	}

	if tenant == nil {
		clearSubsiteOriginCookie(c, cookieName, cookiePath, secure)
		return nil, true
	}

	value := buildSubsiteOriginCookieValue(tenant.ID, tenant.Domain, h.oauthBindCookieSecret())
	if value == "" {
		clearSubsiteOriginCookie(c, cookieName, cookiePath, secure)
		response.ErrorFrom(c, service.ErrSubsiteOAuthUnavailable)
		return nil, false
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     cookieName,
		Value:    encodeCookieValue(value),
		Path:     cookiePath,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
	return tenant, true
}

func buildBoundOAuthStateCookieValue(provider, state string, tenant *service.SubsiteTenant, secret string) string {
	provider = strings.ToLower(strings.TrimSpace(provider))
	secret = strings.TrimSpace(secret)
	if secret == "" || provider == "" || state == "" {
		return state
	}
	subsiteID := int64(0)
	domain := ""
	if tenant != nil && tenant.IsActive() && tenant.ID > 0 {
		subsiteID = tenant.ID
		domain = strings.TrimSpace(tenant.Domain)
	}
	payload := fmt.Sprintf("v1:%s:%s:%d:%s", encodeCookieValue(state), provider, subsiteID, domain)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + sig
}

func parseBoundOAuthStateCookieValue(raw, expectedProvider, secret string) (state string, subsiteID int64, domain string, bound bool, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", 0, "", false, false
	}
	if !strings.HasPrefix(raw, "v1:") {
		return raw, 0, "", false, true
	}
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return "", 0, "", true, false
	}
	dot := strings.LastIndexByte(raw, '.')
	if dot <= 0 || dot >= len(raw)-1 {
		return "", 0, "", true, false
	}
	payload := raw[:dot]
	sig := raw[dot+1:]
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	expectedSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(sig), []byte(expectedSig)) {
		return "", 0, "", true, false
	}
	parts := strings.SplitN(payload, ":", 5)
	if len(parts) != 5 || parts[0] != "v1" {
		return "", 0, "", true, false
	}
	decodedState, err := decodeCookieValue(parts[1])
	if err != nil || decodedState == "" {
		return "", 0, "", true, false
	}
	if expectedProvider != "" && !strings.EqualFold(strings.TrimSpace(parts[2]), strings.TrimSpace(expectedProvider)) {
		return "", 0, "", true, false
	}
	parsedID, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil || parsedID < 0 {
		return "", 0, "", true, false
	}
	if parsedID == 0 {
		if strings.TrimSpace(parts[4]) != "" {
			return "", 0, "", true, false
		}
		return decodedState, 0, "", true, true
	}
	normDomain, err := service.NormalizeSubsiteDomain(parts[4])
	if err != nil {
		return "", 0, "", true, false
	}
	return decodedState, parsedID, normDomain, true, true
}

func (h *AuthHandler) verifyAndBindOAuthCallbackState(
	c *gin.Context,
	provider string,
	expectedRawCookie string,
	queryState string,
	frontendCallback string,
	invalidStateCode string,
	invalidStateMsg string,
) bool {
	expectedState, subsiteID, domain, bound, ok := parseBoundOAuthStateCookieValue(expectedRawCookie, provider, h.oauthBindCookieSecret())
	if !ok || expectedState == "" || subtle.ConstantTimeCompare([]byte(queryState), []byte(expectedState)) != 1 {
		redirectOAuthError(c, frontendCallback, invalidStateCode, invalidStateMsg, "")
		return false
	}
	if !bound {
		_, tenantOK := h.verifySubsiteOAuthCallbackTenant(c, frontendCallback)
		return tenantOK
	}

	ctx := context.Background()
	if c != nil && c.Request != nil {
		ctx = c.Request.Context()
	}
	ctxTenant, hasCtx := service.SubsiteTenantFromContext(ctx)
	hasActiveCtx := hasCtx && ctxTenant != nil && ctxTenant.IsActive()

	var boundTenant *service.SubsiteTenant
	if subsiteID == 0 {
		if hasActiveCtx {
			redirectOAuthError(c, frontendCallback, "oauth_domain_mismatch", "oauth origin domain mismatch", "")
			return false
		}
	} else {
		if h == nil || h.subsiteService == nil {
			redirectOAuthError(c, frontendCallback, "oauth_domain_mismatch", "oauth origin domain mismatch", "")
			return false
		}
		resolved, resolveErr := h.subsiteService.ResolveActiveTenantByDomain(ctx, domain)
		if resolveErr != nil || resolved == nil || !resolved.IsActive() || resolved.ID != subsiteID {
			redirectOAuthError(c, frontendCallback, "oauth_domain_mismatch", "oauth origin domain mismatch", "")
			return false
		}
		if hasActiveCtx && (ctxTenant.ID != resolved.ID || !strings.EqualFold(ctxTenant.Domain, resolved.Domain)) {
			redirectOAuthError(c, frontendCallback, "oauth_domain_mismatch", "oauth origin domain mismatch", "")
			return false
		}
		if provider != "wechat_payment" && h.settingSvc != nil {
			if policyErr := h.settingSvc.CheckSubsiteOAuthPolicy(ctx, resolved.ID, provider, hasActiveCtx); policyErr != nil {
				redirectOAuthError(c, frontendCallback, "login_blocked", infraerrors.Reason(policyErr), infraerrors.Message(policyErr))
				return false
			}
		}
		boundTenant = resolved
	}

	if c != nil {
		c.Set(oauthBoundSubsiteTenantContextKey, oauthBoundSubsiteResolution{
			resolved: true,
			tenant:   boundTenant,
		})
	}
	return true
}

func (h *AuthHandler) isSubsiteOAuthInheritPlatform(ctx context.Context, subsiteID int64, provider string) bool {
	if subsiteID <= 0 {
		return false
	}
	if h == nil || h.settingSvc == nil {
		return true
	}
	return h.settingSvc.CheckSubsiteOAuthPolicy(ctx, subsiteID, provider, false) == nil
}

// verifySubsiteOAuthCallbackTenant enforces strict (subsite_id, domain) binding
// between the active request host tenant and the signed oauth_subsite_origin cookie
// (fallbackToContext = false) on custom subsite OAuth callbacks.
func (h *AuthHandler) verifySubsiteOAuthCallbackTenant(c *gin.Context, frontendCallback string) (*service.SubsiteTenant, bool) {
	if c == nil || c.Request == nil {
		return nil, true
	}
	if raw, exists := c.Get(oauthBoundSubsiteTenantContextKey); exists {
		if res, ok := raw.(oauthBoundSubsiteResolution); ok && res.resolved {
			return res.tenant, true
		}
	}
	ctxTenant, hasCtx := service.SubsiteTenantFromContext(c.Request.Context())
	if !hasCtx || ctxTenant == nil || !ctxTenant.IsActive() {
		return nil, true
	}
	cookieTenant := h.readValidatedSubsiteOriginCookie(c, oauthSubsiteOriginCookieName, false)
	if cookieTenant == nil || cookieTenant.ID != ctxTenant.ID || !strings.EqualFold(cookieTenant.Domain, ctxTenant.Domain) {
		redirectOAuthError(c, frontendCallback, "oauth_domain_mismatch", "oauth origin domain mismatch", "")
		return nil, false
	}
	return ctxTenant, true
}

func scopedOAuthProviderKey(ctx context.Context, baseKey string) string {
	key := strings.TrimSpace(baseKey)
	if tenant, ok := service.SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		return fmt.Sprintf("%s:subsite:%d", key, tenant.ID)
	}
	return key
}

func scopedOIDCProviderKey(ctx context.Context, issuer string) string {
	iss := strings.TrimSpace(issuer)
	if tenant, ok := service.SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		return fmt.Sprintf("oidc:subsite:%d:%s", tenant.ID, iss)
	}
	return iss
}

func scopedWeChatProviderKey(ctx context.Context) string {
	if tenant, ok := service.SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		return fmt.Sprintf("wechat:subsite:%d", tenant.ID)
	}
	return wechatOAuthProviderKey
}

// readValidatedOAuthSubsiteOrigin reads the state-bound OAuth subsite tenant (when
// resolved during callback state verification), falling back to the OAuth subsite
// origin cookie (or current request tenant context) and re-validates that the target
// subsite and domain are still active.
func (h *AuthHandler) readValidatedOAuthSubsiteOrigin(c *gin.Context) *service.SubsiteTenant {
	if c != nil {
		if raw, exists := c.Get(oauthBoundSubsiteTenantContextKey); exists {
			if res, ok := raw.(oauthBoundSubsiteResolution); ok && res.resolved {
				return res.tenant
			}
		}
	}
	return h.readValidatedSubsiteOriginCookie(c, oauthSubsiteOriginCookieName, true)
}

func (h *AuthHandler) readValidatedSubsiteOriginCookie(c *gin.Context, cookieName string, fallbackToContext bool) *service.SubsiteTenant {
	if c == nil {
		return nil
	}
	raw, err := readCookieDecoded(c, cookieName)
	if (err != nil || strings.TrimSpace(raw) == "") && legacyOriginCookieAlias(cookieName) != "" {
		raw, err = readCookieDecoded(c, legacyOriginCookieAlias(cookieName))
	}
	if err == nil && strings.TrimSpace(raw) != "" {
		subsiteID, domain, ok := parseSubsiteOriginCookieValue(raw, h.oauthBindCookieSecret())
		if !ok || h == nil || h.subsiteService == nil {
			return nil
		}
		tenant, resolveErr := h.subsiteService.ResolveActiveTenantByDomain(c.Request.Context(), domain)
		if resolveErr != nil || tenant == nil || !tenant.IsActive() || tenant.ID != subsiteID {
			return nil
		}
		return tenant
	}
	if fallbackToContext {
		if ctxTenant, ok := service.SubsiteTenantFromContext(c.Request.Context()); ok && ctxTenant != nil && ctxTenant.IsActive() {
			return ctxTenant
		}
	}
	return nil
}

// applyCookieOAuthSubsiteContext attaches the validated OAuth subsite tenant (if any)
// to c.Request.Context() so user registration locks users.subsite_id and affiliate inviter.
func (h *AuthHandler) applyCookieOAuthSubsiteContext(c *gin.Context) context.Context {
	if c == nil || c.Request == nil {
		return context.Background()
	}
	ctx := c.Request.Context()
	if tenant := h.readValidatedOAuthSubsiteOrigin(c); tenant != nil && tenant.IsActive() {
		return service.WithSubsiteTenant(ctx, tenant)
	}
	return ctx
}

// pendingOAuthSubsiteTenantStrict resolves and re-validates the subsite tenant recorded
// inside PendingAuthSession.LocalFlowState (stored with 64-bit safe decimal string ID).
// Returns (tenant, hasStoredTarget, err) so callers can reject domain reassignment or
// cross-tenant mismatches instead of silently falling back to the request context.
func (h *AuthHandler) pendingOAuthSubsiteTenantStrict(ctx context.Context, session *dbent.PendingAuthSession) (*service.SubsiteTenant, bool, error) {
	if session == nil || len(session.LocalFlowState) == 0 {
		return nil, false, nil
	}
	domain := strings.TrimSpace(pendingSessionStringValue(session.LocalFlowState, oauthSubsiteDomainStateKey))
	subsiteID, hasID := pendingSessionInt64Value(session.LocalFlowState, oauthSubsiteIDStateKey)
	if !hasID && domain == "" {
		return nil, false, nil
	}
	if !hasID || subsiteID <= 0 || domain == "" {
		return nil, true, service.ErrSubsiteDomainInvalid
	}
	if ctxTenant, ok := service.SubsiteTenantFromContext(ctx); ok && ctxTenant != nil && ctxTenant.IsActive() {
		if ctxTenant.ID != subsiteID {
			return nil, true, infraerrors.Forbidden("AUTH_SESSION_MISMATCH", "pending oauth session does not belong to current site")
		}
	}
	if h == nil || h.subsiteService == nil {
		return nil, true, service.ErrSubsiteOAuthUnavailable
	}
	tenant, err := h.subsiteService.ResolveActiveTenantByDomain(ctx, domain)
	if err != nil || tenant == nil || !tenant.IsActive() || tenant.ID != subsiteID {
		return nil, true, service.ErrSubsiteDomainInvalid
	}
	return tenant, true, nil
}

// pendingOAuthSubsiteTenant resolves and re-validates the subsite tenant recorded
// inside PendingAuthSession.LocalFlowState (stored with 64-bit safe decimal string ID).
func (h *AuthHandler) pendingOAuthSubsiteTenant(ctx context.Context, session *dbent.PendingAuthSession) *service.SubsiteTenant {
	tenant, hasTarget, err := h.pendingOAuthSubsiteTenantStrict(ctx, session)
	if err != nil || !hasTarget {
		return nil
	}
	return tenant
}

// applyPendingOAuthSubsiteContext attaches the validated subsite tenant recorded
// on a PendingAuthSession to ctx for account creation / finalization, rejecting any
// active request tenant mismatch or domain reassignment since session creation.
func (h *AuthHandler) applyPendingOAuthSubsiteContext(ctx context.Context, session *dbent.PendingAuthSession) (context.Context, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tenant, hasTarget, err := h.pendingOAuthSubsiteTenantStrict(ctx, session)
	if err != nil {
		return ctx, err
	}
	if hasTarget && tenant != nil && tenant.IsActive() {
		return service.WithSubsiteTenant(ctx, tenant), nil
	}
	return ctx, nil
}

func buildSubsiteOAuthCallbackURL(domain, ticket, redirectTo string) string {
	safeRedirect := sanitizeFrontendRedirectPath(redirectTo)
	if safeRedirect == "" {
		safeRedirect = "/dashboard"
	}
	fragment := url.Values{}
	fragment.Set("ticket", ticket)
	fragment.Set("redirect", safeRedirect)
	return "https://" + domain + oauthSubsiteCallbackPath + "#" + fragment.Encode()
}

// tryRedirectSubsiteOAuthDirectHandoff redirects a completed direct OAuth callback
// back to the originating active subsite custom domain with a 30s single-use opaque
// ticket in the URL fragment (`#ticket=<opaque>&redirect=<path>`).
func (h *AuthHandler) tryRedirectSubsiteOAuthDirectHandoff(
	c *gin.Context,
	user *service.User,
	provider string,
	frontendCallback string,
	redirectTo string,
	tokenPair *service.TokenPair,
) bool {
	if h == nil || c == nil || user == nil {
		return false
	}
	tenant := h.readValidatedOAuthSubsiteOrigin(c)
	if tenant == nil || !tenant.IsActive() {
		return false
	}
	if err := ensureSubsiteAllowsUser(service.WithSubsiteTenant(c.Request.Context(), tenant), user); err != nil {
		if tokenPair != nil && h.authService != nil {
			_ = h.authService.RevokeRefreshToken(c.Request.Context(), tokenPair.RefreshToken)
		}
		redirectOAuthError(c, frontendCallback, "login_blocked", infraerrors.Reason(err), infraerrors.Message(err))
		return true
	}
	if ctxTenant, ok := service.SubsiteTenantFromContext(c.Request.Context()); ok && ctxTenant != nil && ctxTenant.IsActive() {
		// Callback is already on the target subsite domain (custom OAuth); stay same-origin.
		return false
	}
	if h.subsiteOAuthBroker == nil || !h.subsiteOAuthBroker.Available() {
		if tokenPair != nil && h.authService != nil {
			_ = h.authService.RevokeRefreshToken(c.Request.Context(), tokenPair.RefreshToken)
		}
		redirectOAuthError(c, frontendCallback, "oauth_handoff_failed", "failed to issue login ticket", "")
		return true
	}
	safeRedirect := sanitizeFrontendRedirectPath(redirectTo)
	if safeRedirect == "" {
		safeRedirect = "/dashboard"
	}
	ticket, err := h.subsiteOAuthBroker.IssueTicket(
		c.Request.Context(),
		user.ID,
		tenant.ID,
		tenant.Domain,
		safeRedirect,
		provider,
	)
	if err != nil {
		slog.Warn("subsite oauth ticket issue failed", "subsite_id", tenant.ID, "domain", tenant.Domain, "error", err)
		if tokenPair != nil && h.authService != nil {
			_ = h.authService.RevokeRefreshToken(c.Request.Context(), tokenPair.RefreshToken)
		}
		redirectOAuthError(c, frontendCallback, "oauth_handoff_failed", "failed to issue login ticket", "")
		return true
	}
	if tokenPair != nil && h.authService != nil {
		_ = h.authService.RevokeRefreshToken(c.Request.Context(), tokenPair.RefreshToken)
	}
	fragment := url.Values{}
	fragment.Set("ticket", ticket)
	fragment.Set("redirect", safeRedirect)
	redirectWithFragment(c, "https://"+tenant.Domain+oauthSubsiteCallbackPath, fragment)
	return true
}

// attachSubsiteHandoffToPayload enriches a completed pending-auth JSON payload
// (only after all 2FA/binding gates pass) with subsite handoff metadata.
// Returns (issued, err) to distinguish "no cross-origin handoff needed" (false, nil),
// "cross-origin ticket issued" (true, nil), and "cross-origin handoff failed" (false, err).
func (h *AuthHandler) attachSubsiteHandoffToPayload(
	ctx context.Context,
	session *dbent.PendingAuthSession,
	userID int64,
	redirectTo string,
	provider string,
	payload map[string]any,
) (bool, error) {
	if h == nil || session == nil || payload == nil || userID <= 0 {
		return false, nil
	}
	tenant, hasTarget, err := h.pendingOAuthSubsiteTenantStrict(ctx, session)
	if err != nil {
		return false, err
	}
	if !hasTarget || tenant == nil || !tenant.IsActive() {
		return false, nil
	}
	if ctxTenant, ok := service.SubsiteTenantFromContext(ctx); ok && ctxTenant != nil && ctxTenant.IsActive() {
		if tenant.ID == ctxTenant.ID {
			// Same-origin custom OAuth already serves directly on tenant.Domain.
			return false, nil
		}
		return false, service.ErrSubsiteDomainInvalid
	}
	if h.subsiteOAuthBroker == nil || !h.subsiteOAuthBroker.Available() {
		return false, service.ErrSubsiteOAuthUnavailable
	}
	safeRedirect := sanitizeFrontendRedirectPath(redirectTo)
	if safeRedirect == "" {
		safeRedirect = "/dashboard"
	}
	ticket, err := h.subsiteOAuthBroker.IssueTicket(ctx, userID, tenant.ID, tenant.Domain, safeRedirect, provider)
	if err != nil {
		slog.Warn("subsite oauth ticket attach failed", "subsite_id", tenant.ID, "error", err)
		return false, service.ErrSubsiteOAuthUnavailable
	}
	callbackURL := buildSubsiteOAuthCallbackURL(tenant.Domain, ticket, safeRedirect)
	payload["subsite_domain"] = tenant.Domain
	payload["subsite_ticket"] = ticket
	payload["subsite_callback_url"] = callbackURL
	payload["subsite_handoff_url"] = callbackURL
	return true, nil
}

// attachTotpLoginSubsiteHandoff persists a validated subsite handoff target onto a
// 2FA login session so that Login2FA / Login2FAPasskeyFinish can mint a 30s single-use
// ticket ONLY after all required 2FA factors have passed.
func (h *AuthHandler) attachTotpLoginSubsiteHandoff(
	ctx context.Context,
	tempToken string,
	tenant *service.SubsiteTenant,
	redirectTo string,
	provider string,
) {
	if h == nil || h.totpService == nil || tempToken == "" || tenant == nil || !tenant.IsActive() {
		return
	}
	safeRedirect := sanitizeFrontendRedirectPath(redirectTo)
	if safeRedirect == "" {
		safeRedirect = "/dashboard"
	}
	if err := h.totpService.SetLoginSessionSubsiteHandoff(ctx, tempToken, &service.SubsiteOAuthHandoffSession{
		SubsiteID:  tenant.ID,
		Domain:     tenant.Domain,
		RedirectTo: safeRedirect,
		Provider:   strings.TrimSpace(provider),
	}); err != nil {
		slog.Warn("failed to attach subsite handoff to 2fa login session", "subsite_id", tenant.ID, "error", err)
	}
}

// populateAuthResponseSubsiteHandoff re-validates handoff and mints a 30s single-use
// opaque ticket for resp after all required 2FA factors have passed.
// Clears platform credentials from resp once a handoff ticket is issued.
func (h *AuthHandler) populateAuthResponseSubsiteHandoff(
	ctx context.Context,
	user *service.User,
	handoff *service.SubsiteOAuthHandoffSession,
	resp *AuthResponse,
) error {
	if h == nil || user == nil || user.ID <= 0 || handoff == nil || resp == nil {
		return nil
	}
	if err := ensureSubsiteHandoffAllowsUser(ctx, user, handoff); err != nil {
		return err
	}
	if ctxTenant, ok := service.SubsiteTenantFromContext(ctx); ok && ctxTenant != nil && ctxTenant.IsActive() && handoff.SubsiteID == ctxTenant.ID {
		return nil
	}
	if h.subsiteService == nil {
		return service.ErrSubsiteOAuthUnavailable
	}
	tenant, err := h.subsiteService.ResolveActiveTenantByDomain(ctx, handoff.Domain)
	if err != nil || tenant == nil || !tenant.IsActive() || tenant.ID != handoff.SubsiteID {
		return service.ErrSubsiteDomainInvalid
	}
	if err := ensureSubsiteAllowsUser(service.WithSubsiteTenant(ctx, tenant), user); err != nil {
		return err
	}
	if ctxTenant, ok := service.SubsiteTenantFromContext(ctx); ok && ctxTenant != nil && ctxTenant.IsActive() && tenant.ID == ctxTenant.ID {
		return nil
	}
	if h.subsiteOAuthBroker == nil || !h.subsiteOAuthBroker.Available() {
		return service.ErrSubsiteOAuthUnavailable
	}
	safeRedirect := sanitizeFrontendRedirectPath(handoff.RedirectTo)
	if safeRedirect == "" {
		safeRedirect = "/dashboard"
	}
	ticket, err := h.subsiteOAuthBroker.IssueTicket(ctx, user.ID, tenant.ID, tenant.Domain, safeRedirect, handoff.Provider)
	if err != nil {
		slog.Warn("subsite oauth 2fa handoff ticket issue failed", "subsite_id", tenant.ID, "error", err)
		return service.ErrSubsiteOAuthUnavailable
	}
	callbackURL := buildSubsiteOAuthCallbackURL(tenant.Domain, ticket, safeRedirect)
	if h.authService != nil && strings.TrimSpace(resp.RefreshToken) != "" {
		_ = h.authService.RevokeRefreshToken(ctx, resp.RefreshToken)
	}
	resp.AccessToken = ""
	resp.RefreshToken = ""
	resp.ExpiresIn = 0
	resp.SubsiteDomain = tenant.Domain
	resp.SubsiteTicket = ticket
	resp.SubsiteCallbackURL = callbackURL
	resp.SubsiteHandoffURL = callbackURL
	return nil
}

func (h *AuthHandler) writeOAuthTokenPairWithSubsiteHandoff(
	c *gin.Context,
	session *dbent.PendingAuthSession,
	user *service.User,
	provider string,
	tokenPair *service.TokenPair,
) bool {
	body := gin.H{}
	handedOff := false
	if session != nil && user != nil {
		var err error
		handedOff, err = h.attachSubsiteHandoffToPayload(c.Request.Context(), session, user.ID, session.RedirectTo, provider, body)
		if err != nil {
			if tokenPair != nil && h.authService != nil && strings.TrimSpace(tokenPair.RefreshToken) != "" {
				_ = h.authService.RevokeRefreshToken(c.Request.Context(), tokenPair.RefreshToken)
			}
			response.ErrorFrom(c, err)
			return false
		}
	}
	if handedOff {
		if tokenPair != nil && h.authService != nil && strings.TrimSpace(tokenPair.RefreshToken) != "" {
			_ = h.authService.RevokeRefreshToken(c.Request.Context(), tokenPair.RefreshToken)
		}
	} else {
		if tokenPair == nil {
			response.ErrorFrom(c, service.ErrServiceUnavailable)
			return false
		}
		body["access_token"] = tokenPair.AccessToken
		body["refresh_token"] = tokenPair.RefreshToken
		body["expires_in"] = tokenPair.ExpiresIn
		body["token_type"] = "Bearer"
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
	c.JSON(http.StatusOK, body)
	return true
}

// IssueSubsiteOAuthTicket issues a 30s single-use opaque ticket for an interactive
// authenticated user on the main broker domain so the browser can complete login on
// an active subsite custom domain (including after 2FA or pending registration).
// POST /api/v1/auth/subsite-ticket
func (h *AuthHandler) IssueSubsiteOAuthTicket(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")

	if tenant, ok := service.SubsiteTenantFromContext(c.Request.Context()); ok && tenant != nil && tenant.IsActive() {
		response.NotFound(c, "Not found")
		return
	}
	if c.GetString("auth_method") == service.AuditAuthMethodUserAPIKey {
		response.ErrorFrom(c, infraerrors.Forbidden(
			"PERSONAL_API_KEY_FORBIDDEN",
			"Personal API key cannot issue subsite interactive login tickets",
		))
		return
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	if h == nil || h.authService == nil || h.subsiteService == nil || h.subsiteOAuthBroker == nil || !h.subsiteOAuthBroker.Available() {
		response.ErrorFrom(c, service.ErrSubsiteOAuthUnavailable)
		return
	}

	var req SubsiteOAuthTicketRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	ctx := c.Request.Context()
	user, err := h.authService.GetActiveUserForLogin(ctx, subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if err := h.ensureLoginPolicyAllowsUser(ctx, user); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	tenant, err := h.subsiteService.ResolveActiveTenantByDomain(ctx, req.SubsiteDomain)
	if err != nil || tenant == nil || !tenant.IsActive() {
		response.ErrorFrom(c, service.ErrSubsiteDomainInvalid)
		return
	}
	if err := ensureSubsiteAllowsUser(service.WithSubsiteTenant(ctx, tenant), user); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	safeRedirect := sanitizeFrontendRedirectPath(req.Redirect)
	if safeRedirect == "" {
		safeRedirect = "/dashboard"
	}
	ticket, err := h.subsiteOAuthBroker.IssueTicket(ctx, user.ID, tenant.ID, tenant.Domain, safeRedirect, "broker")
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, SubsiteOAuthTicketResponse{
		Ticket:        ticket,
		SubsiteDomain: tenant.Domain,
		CallbackURL:   buildSubsiteOAuthCallbackURL(tenant.Domain, ticket, safeRedirect),
		Redirect:      safeRedirect,
		ExpiresIn:     int(service.SubsiteOAuthTicketTTL.Seconds()),
	})
}

// ExchangeSubsiteOAuthTicket exchanges a 30s single-use opaque broker ticket for
// a JWT token pair on the matching active subsite custom domain.
// POST /api/v1/auth/subsite-exchange
func (h *AuthHandler) ExchangeSubsiteOAuthTicket(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")

	ctx := c.Request.Context()
	tenant, ok := service.SubsiteTenantFromContext(ctx)
	if ok && tenant != nil && tenant.IsActive() {
		if h != nil && h.settingSvc != nil && h.settingSvc.HasSubsiteSecurityReader() && !h.settingSvc.SubsiteAllowsBrokerExchange(ctx, tenant.ID) {
			response.NotFound(c, "Not found")
			return
		}
	}
	if h == nil || h.authService == nil || h.subsiteOAuthBroker == nil || !h.subsiteOAuthBroker.Available() {
		response.ErrorFrom(c, service.ErrSubsiteOAuthUnavailable)
		return
	}
	if !ok || tenant == nil || !tenant.IsActive() {
		response.ErrorFrom(c, service.ErrSubsiteOAuthTicketInvalid)
		return
	}

	var req SubsiteOAuthExchangeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request")
		return
	}

	ticketData, err := h.subsiteOAuthBroker.ConsumeTicket(ctx, req.Ticket, tenant.Domain)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if ticketData.SubsiteID != tenant.ID {
		response.ErrorFrom(c, service.ErrSubsiteOAuthTicketInvalid)
		return
	}

	user, err := h.authService.GetActiveUserForLogin(ctx, ticketData.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if err := h.ensureLoginPolicyAllowsUser(ctx, user); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	tokenPair, err := h.authService.GenerateTokenPair(ctx, user, "")
	if err != nil {
		slog.Error("failed to issue session for subsite oauth exchange", "user_id", user.ID, "subsite_id", tenant.ID, "error", err)
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	h.authService.RecordSuccessfulLogin(ctx, user.ID)
	markAuthAuditSuccess(c, user.ID, user.Email)

	response.Success(c, SubsiteOAuthExchangeResponse{
		AuthResponse: AuthResponse{
			AccessToken:  tokenPair.AccessToken,
			RefreshToken: tokenPair.RefreshToken,
			ExpiresIn:    tokenPair.ExpiresIn,
			TokenType:    "Bearer",
			User:         dto.UserFromService(user),
		},
		Redirect: ticketData.RedirectTo,
		Provider: ticketData.Provider,
	})
}
