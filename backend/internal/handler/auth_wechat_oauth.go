package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbuser "github.com/Wei-Shaw/sub2api/ent/user"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/oauth"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

const (
	wechatOAuthCookiePath                 = "/api/v1/auth/oauth/wechat"
	wechatOAuthCookieMaxAgeSec            = 10 * 60
	wechatOAuthStateCookieName            = "wechat_oauth_state"
	wechatOAuthRedirectCookieName         = "wechat_oauth_redirect"
	wechatOAuthIntentCookieName           = "wechat_oauth_intent"
	wechatOAuthModeCookieName             = "wechat_oauth_mode"
	wechatOAuthBindUserCookieName         = "wechat_oauth_bind_user"
	wechatOAuthDefaultRedirectTo          = "/dashboard"
	wechatOAuthDefaultFrontendCB          = "/auth/wechat/callback"
	wechatOAuthProviderKey                = "wechat-main"
	wechatOAuthLegacyProviderKey          = "wechat"
	wechatPaymentOAuthCookiePath          = "/api/v1/auth/oauth/wechat/payment"
	wechatPaymentOAuthStateName           = "wechat_payment_oauth_state"
	wechatPaymentOAuthRedirect            = "wechat_payment_oauth_redirect"
	wechatPaymentOAuthContextName         = "wechat_payment_oauth_context"
	wechatPaymentOAuthScope               = "wechat_payment_oauth_scope"
	wechatPaymentOAuthSubsiteOrigin       = "wechat_payment_oauth_origin"
	legacyWechatPaymentOAuthSubsiteOrigin = "wechat_payment_oauth_subsite_origin"
	wechatPaymentOAuthDefaultTo           = "/purchase"
	wechatPaymentOAuthFrontendCB          = "/auth/wechat/payment/callback"

	wechatOAuthIntentLogin      = "login"
	wechatOAuthIntentBind       = "bind_current_user"
	wechatOAuthIntentAdoptEmail = "adopt_existing_user_by_email"
)

var (
	wechatOAuthAccessTokenURL = "https://api.weixin.qq.com/sns/oauth2/access_token"
	wechatOAuthUserInfoURL    = "https://api.weixin.qq.com/sns/userinfo"
)

type wechatOAuthConfig struct {
	mode             string
	appID            string
	appSecret        string
	authorizeURL     string
	scope            string
	redirectURI      string
	frontendCallback string
	openEnabled      bool
	mpEnabled        bool
}

type wechatOAuthTokenResponse struct {
	AccessToken  string `json:"access_token"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	OpenID       string `json:"openid"`
	Scope        string `json:"scope"`
	UnionID      string `json:"unionid"`
	ErrCode      int64  `json:"errcode"`
	ErrMsg       string `json:"errmsg"`
}

type wechatOAuthUserInfoResponse struct {
	OpenID     string `json:"openid"`
	Nickname   string `json:"nickname"`
	HeadImgURL string `json:"headimgurl"`
	UnionID    string `json:"unionid"`
	ErrCode    int64  `json:"errcode"`
	ErrMsg     string `json:"errmsg"`
}

type wechatPaymentOAuthContext struct {
	PaymentType string `json:"payment_type"`
	Amount      string `json:"amount,omitempty"`
	OrderType   string `json:"order_type,omitempty"`
	PlanID      int64  `json:"plan_id,omitempty"`
}

// WeChatOAuthStart starts the WeChat OAuth login flow and stores the short-lived
// browser cookies required by the rebuild pending-auth bridge.
func (h *AuthHandler) WeChatOAuthStart(c *gin.Context) {
	if !h.requireActionCaptchaForOAuthLoginStart(c) {
		return
	}
	cfg, err := h.getWeChatOAuthConfig(c.Request.Context(), c.Query("mode"), c)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	prepared, ok := h.prepareOAuthStart(c, oauthStartSpec{
		Provider:           "wechat",
		CookiePath:         wechatOAuthCookiePath,
		CookieMaxAgeSec:    wechatOAuthCookieMaxAgeSec,
		StateCookieName:    wechatOAuthStateCookieName,
		RedirectCookieName: wechatOAuthRedirectCookieName,
		IntentCookieName:   wechatOAuthIntentCookieName,
		BindUserCookieName: wechatOAuthBindUserCookieName,
		DefaultRedirectTo:  wechatOAuthDefaultRedirectTo,
		NormalizeIntent:    normalizeWeChatOAuthIntent,
		UsePendingBrowser:  true,
		CaptureAffiliate:   true,
		ExtraCookies: []oauthCookieKV{
			{Name: wechatOAuthModeCookieName, Value: cfg.mode},
		},
	})
	if !ok {
		return
	}

	authURL, err := buildWeChatAuthorizeURL(cfg, prepared.State)
	if err != nil {
		response.ErrorFrom(c, infraerrors.InternalServer("OAUTH_BUILD_URL_FAILED", "failed to build oauth authorization url").WithCause(err))
		return
	}

	respondOAuthStart(c, authURL)
}

// WeChatOAuthCallback exchanges the code with WeChat, resolves openid/unionid,
// and stores the result in the unified pending-auth flow.
func (h *AuthHandler) WeChatOAuthCallback(c *gin.Context) {
	frontendCallback := h.wechatOAuthFrontendCallback(c.Request.Context())

	cb, cleanup, ok := h.prepareOAuthCallback(c, oauthCallbackSpec{
		Provider:           "wechat",
		FrontendCallback:   frontendCallback,
		CookiePath:         wechatOAuthCookiePath,
		StateCookieName:    wechatOAuthStateCookieName,
		RedirectCookieName: wechatOAuthRedirectCookieName,
		IntentCookieName:   wechatOAuthIntentCookieName,
		ClearCookieNames: []string{
			wechatOAuthStateCookieName,
			wechatOAuthRedirectCookieName,
			wechatOAuthIntentCookieName,
			wechatOAuthModeCookieName,
			wechatOAuthBindUserCookieName,
		},
		ClearAffiliateCookie:  true,
		DefaultRedirectTo:     wechatOAuthDefaultRedirectTo,
		RequireBrowserSession: true,
		NormalizeIntent:       normalizeWeChatOAuthIntent,
	})
	if !ok {
		return
	}
	defer cleanup()

	mode, err := readCookieDecoded(c, wechatOAuthModeCookieName)
	if err != nil || strings.TrimSpace(mode) == "" {
		redirectOAuthError(c, frontendCallback, "invalid_state", "missing oauth mode", "")
		return
	}

	cfg, err := h.getWeChatOAuthConfig(c.Request.Context(), mode, c)
	if err != nil {
		redirectOAuthError(c, frontendCallback, "provider_error", infraerrors.Reason(err), infraerrors.Message(err))
		return
	}

	tokenResp, userInfo, err := fetchWeChatOAuthIdentity(c.Request.Context(), cfg, cb.Code)
	if err != nil {
		redirectOAuthError(c, frontendCallback, "provider_error", "wechat_identity_fetch_failed", singleLine(err.Error()))
		return
	}

	unionid := strings.TrimSpace(firstNonEmpty(userInfo.UnionID, tokenResp.UnionID))
	openid := strings.TrimSpace(firstNonEmpty(userInfo.OpenID, tokenResp.OpenID))
	providerSubject := unionid
	if providerSubject == "" {
		if cfg.requiresUnionID() {
			redirectOAuthError(c, frontendCallback, "provider_error", "wechat_missing_unionid", "")
			return
		}
		providerSubject = openid
	}
	if providerSubject == "" {
		redirectOAuthError(c, frontendCallback, "provider_error", "wechat_missing_unionid", "")
		return
	}

	oauthCtx := h.applyCookieOAuthSubsiteContext(c)
	username := firstNonEmpty(userInfo.Nickname, wechatFallbackUsername(providerSubject))
	email := wechatSyntheticEmailForContext(oauthCtx, providerSubject)
	upstreamClaims := map[string]any{
		"email":                  email,
		"username":               username,
		"subject":                providerSubject,
		"openid":                 openid,
		"unionid":                unionid,
		"mode":                   cfg.mode,
		"channel":                cfg.mode,
		"channel_app_id":         strings.TrimSpace(cfg.appID),
		"channel_subject":        openid,
		"suggested_display_name": strings.TrimSpace(userInfo.Nickname),
		"suggested_avatar_url":   strings.TrimSpace(userInfo.HeadImgURL),
	}
	providerKey := scopedWeChatProviderKey(oauthCtx)
	identityRef := service.PendingAuthIdentityKey{
		ProviderType:    "wechat",
		ProviderKey:     providerKey,
		ProviderSubject: providerSubject,
	}

	if cb.Intent == wechatOAuthIntentBind {
		if err := h.createWeChatBindPendingSession(c, oauthCtx, cfg, providerKey, providerSubject, openid, cb.RedirectTo, cb.BrowserSessionKey, upstreamClaims); err != nil {
			switch infraerrors.Code(err) {
			case http.StatusConflict:
				redirectOAuthError(c, frontendCallback, "ownership_conflict", infraerrors.Reason(err), infraerrors.Message(err))
			case http.StatusUnauthorized, http.StatusForbidden:
				redirectOAuthError(c, frontendCallback, "auth_required", infraerrors.Reason(err), infraerrors.Message(err))
			default:
				redirectOAuthError(c, frontendCallback, "session_error", infraerrors.Reason(err), infraerrors.Message(err))
			}
			return
		}
		redirectToFrontendCallback(c, frontendCallback)
		return
	}

	existingIdentityUser, err := h.findOAuthIdentityUser(c.Request.Context(), identityRef)
	if err != nil {
		redirectOAuthError(c, frontendCallback, "session_error", infraerrors.Reason(err), infraerrors.Message(err))
		return
	}
	if existingIdentityUser == nil {
		existingIdentityUser, err = h.findWeChatUserByLegacyOpenID(c.Request.Context(), identityRef, cfg, openid)
		if err != nil {
			redirectOAuthError(c, frontendCallback, "session_error", infraerrors.Reason(err), infraerrors.Message(err))
			return
		}
	}
	if existingIdentityUser == nil {
		existingIdentityUser, err = h.findAndMigrateLegacySubsiteWeChatUser(c.Request.Context(), oauthCtx, cfg, providerKey, providerSubject, openid)
		if err != nil {
			redirectOAuthError(c, frontendCallback, "session_error", infraerrors.Reason(err), infraerrors.Message(err))
			return
		}
	}
	if existingIdentityUser != nil {
		h.handleExistingOAuthIdentityPendingLogin(c, oauthCtx, oauthExistingIdentityLoginSpec{
			FrontendCallback:  frontendCallback,
			Intent:            cb.Intent,
			Identity:          identityRef,
			ExistingUser:      existingIdentityUser,
			RedirectTo:        cb.RedirectTo,
			BrowserSessionKey: cb.BrowserSessionKey,
			UpstreamClaims:    upstreamClaims,
			BeforeCreateSession: func(u *dbent.User) error {
				return h.ensureWeChatRuntimeIdentityBinding(c.Request.Context(), u.ID, identityRef, upstreamClaims)
			},
		})
		return
	}

	if err := h.createThirdPartyOAuthChoicePendingSession(c, thirdPartyOAuthChoiceSpec{
		Identity:           identityRef,
		SuggestedEmail:     email,
		ResolvedEmail:      email,
		RedirectTo:         cb.RedirectTo,
		BrowserSessionKey:  cb.BrowserSessionKey,
		UpstreamClaims:     upstreamClaims,
		ForceEmailOnSignup: h.isForceEmailOnThirdPartySignup(c.Request.Context()),
	}); err != nil {
		redirectOAuthError(c, frontendCallback, "session_error", "failed to continue oauth login", "")
		return
	}
	redirectToFrontendCallback(c, frontendCallback)
}

// WeChatPaymentOAuthStart starts the WeChat payment OAuth flow.
// GET /api/v1/auth/oauth/wechat/payment/start?payment_type=wxpay&redirect=/purchase
func (h *AuthHandler) WeChatPaymentOAuthStart(c *gin.Context) {
	// Zero-trace white-label isolation: never redirect subsite visitors to the
	// main-site payment OAuth broker or expose subsite_domain errors.
	if tenant, ok := service.SubsiteTenantFromContext(c.Request.Context()); ok && tenant != nil && tenant.IsActive() {
		response.NotFound(c, "Not found")
		return
	}

	cfg, err := h.getPlatformWeChatPaymentOAuthConfig(c.Request.Context(), c)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	paymentType := normalizeWeChatPaymentType(c.Query("payment_type"))
	if paymentType == "" {
		response.BadRequest(c, "Invalid payment type")
		return
	}

	state, err := oauth.GenerateState()
	if err != nil {
		response.ErrorFrom(c, infraerrors.InternalServer("OAUTH_STATE_GEN_FAILED", "failed to generate oauth state").WithCause(err))
		return
	}

	redirectTo := normalizeWeChatPaymentRedirectPath(sanitizeFrontendRedirectPath(c.Query("redirect")))
	if redirectTo == "" {
		redirectTo = wechatPaymentOAuthDefaultTo
	}
	rawContext, err := encodeWeChatPaymentOAuthContext(wechatPaymentOAuthContext{
		PaymentType: paymentType,
		Amount:      strings.TrimSpace(c.Query("amount")),
		OrderType:   strings.TrimSpace(c.Query("order_type")),
		PlanID:      parseWeChatPaymentPlanID(c.Query("plan_id")),
	})
	if err != nil {
		response.ErrorFrom(c, infraerrors.InternalServer("OAUTH_CONTEXT_ENCODE_FAILED", "failed to encode oauth context").WithCause(err))
		return
	}

	scope := normalizeWeChatPaymentScope(c.Query("scope"))

	secureCookie := h.isRequestHTTPS(c)
	// N-7: Bind optional subsite origin to a payment-specific signed cookie so an
	// unrelated login OAuth start on another subsite cannot overwrite the payment
	// callback destination and hijack wechat_resume_token across tenants.
	paymentTenant, ok := h.captureSubsiteOriginCookieTenant(c, wechatPaymentOAuthSubsiteOrigin, wechatPaymentOAuthCookiePath, wechatOAuthCookieMaxAgeSec, secureCookie)
	if !ok {
		return
	}
	setOAuthScopedCookie(c, wechatPaymentOAuthCookiePath, wechatPaymentOAuthStateName, encodeCookieValue(buildBoundOAuthStateCookieValue("wechat_payment", state, paymentTenant, h.oauthBindCookieSecret())), wechatOAuthCookieMaxAgeSec, secureCookie)
	setOAuthScopedCookie(c, wechatPaymentOAuthCookiePath, wechatPaymentOAuthRedirect, encodeCookieValue(redirectTo), wechatOAuthCookieMaxAgeSec, secureCookie)
	setOAuthScopedCookie(c, wechatPaymentOAuthCookiePath, wechatPaymentOAuthContextName, encodeCookieValue(rawContext), wechatOAuthCookieMaxAgeSec, secureCookie)
	setOAuthScopedCookie(c, wechatPaymentOAuthCookiePath, wechatPaymentOAuthScope, encodeCookieValue(scope), wechatOAuthCookieMaxAgeSec, secureCookie)

	cfg.redirectURI = h.resolveWeChatPaymentOAuthCallbackURL(c.Request.Context(), c)
	cfg.scope = scope
	authURL, err := buildWeChatAuthorizeURL(cfg, state)
	if err != nil {
		response.ErrorFrom(c, infraerrors.InternalServer("OAUTH_BUILD_URL_FAILED", "failed to build oauth authorization url").WithCause(err))
		return
	}

	c.Redirect(http.StatusFound, authURL)
}

// WeChatPaymentOAuthCallback exchanges a payment OAuth code for an OpenID and
// forwards the browser back to the frontend callback route.
func (h *AuthHandler) WeChatPaymentOAuthCallback(c *gin.Context) {
	frontendCallback := wechatPaymentOAuthFrontendCB
	secureCookie := h.isRequestHTTPS(c)
	if tenant := h.readValidatedSubsiteOriginCookie(c, wechatPaymentOAuthSubsiteOrigin, false); tenant != nil && tenant.IsActive() && strings.TrimSpace(tenant.Domain) != "" {
		frontendCallback = "https://" + strings.TrimSpace(tenant.Domain) + wechatPaymentOAuthFrontendCB
	}

	if providerErr := strings.TrimSpace(c.Query("error")); providerErr != "" {
		redirectOAuthError(c, frontendCallback, "provider_error", providerErr, c.Query("error_description"))
		return
	}

	code := strings.TrimSpace(c.Query("code"))
	state := strings.TrimSpace(c.Query("state"))
	if code == "" || state == "" {
		redirectOAuthError(c, frontendCallback, "missing_params", "missing code/state", "")
		return
	}

	defer func() {
		clearOAuthScopedCookie(c, wechatPaymentOAuthCookiePath, wechatPaymentOAuthStateName, secureCookie)
		clearOAuthScopedCookie(c, wechatPaymentOAuthCookiePath, wechatPaymentOAuthRedirect, secureCookie)
		clearOAuthScopedCookie(c, wechatPaymentOAuthCookiePath, wechatPaymentOAuthContextName, secureCookie)
		clearOAuthScopedCookie(c, wechatPaymentOAuthCookiePath, wechatPaymentOAuthScope, secureCookie)
		clearOAuthScopedCookie(c, wechatPaymentOAuthCookiePath, wechatPaymentOAuthSubsiteOrigin, secureCookie)
		if requestHasCookie(c, legacyWechatPaymentOAuthSubsiteOrigin) {
			clearOAuthScopedCookie(c, wechatPaymentOAuthCookiePath, legacyWechatPaymentOAuthSubsiteOrigin, secureCookie)
		}
	}()

	expectedStateRaw, err := readCookieDecoded(c, wechatPaymentOAuthStateName)
	if err != nil || !h.verifyAndBindOAuthCallbackState(c, "wechat_payment", expectedStateRaw, state, frontendCallback, "invalid_state", "invalid oauth state") {
		if err != nil {
			redirectOAuthError(c, frontendCallback, "invalid_state", "invalid oauth state", "")
		}
		return
	}

	redirectTo, _ := readCookieDecoded(c, wechatPaymentOAuthRedirect)
	redirectTo = normalizeWeChatPaymentRedirectPath(sanitizeFrontendRedirectPath(redirectTo))
	if redirectTo == "" {
		redirectTo = wechatPaymentOAuthDefaultTo
	}

	rawContext, _ := readCookieDecoded(c, wechatPaymentOAuthContextName)
	paymentContext, err := decodeWeChatPaymentOAuthContext(rawContext)
	if err != nil {
		redirectOAuthError(c, frontendCallback, "invalid_context", "invalid oauth context", "")
		return
	}
	if paymentContext.PaymentType == "" {
		paymentContext.PaymentType = payment.TypeWxpay
	}

	scope, _ := readCookieDecoded(c, wechatPaymentOAuthScope)
	scope = normalizeWeChatPaymentScope(scope)

	cfg, err := h.getPlatformWeChatPaymentOAuthConfig(c.Request.Context(), c)
	if err != nil {
		redirectOAuthError(c, frontendCallback, "provider_error", infraerrors.Reason(err), infraerrors.Message(err))
		return
	}
	cfg.redirectURI = h.resolveWeChatPaymentOAuthCallbackURL(c.Request.Context(), c)
	tokenResp, err := exchangeWeChatOAuthCode(c.Request.Context(), cfg, code)
	if err != nil {
		redirectOAuthError(c, frontendCallback, "token_exchange_failed", "failed to exchange oauth code", err.Error())
		return
	}

	openid := strings.TrimSpace(tokenResp.OpenID)
	if openid == "" {
		redirectOAuthError(c, frontendCallback, "missing_openid", "missing openid", "")
		return
	}
	if strings.TrimSpace(tokenResp.Scope) != "" {
		scope = strings.TrimSpace(tokenResp.Scope)
	}

	resumeToken, err := h.wechatPaymentResumeService().CreateWeChatPaymentResumeToken(service.WeChatPaymentResumeClaims{
		OpenID:      openid,
		PaymentType: paymentContext.PaymentType,
		Amount:      paymentContext.Amount,
		OrderType:   paymentContext.OrderType,
		PlanID:      paymentContext.PlanID,
		RedirectTo:  redirectTo,
		Scope:       scope,
	})
	if err != nil {
		redirectOAuthError(c, frontendCallback, "invalid_context", "failed to encode payment resume context", "")
		return
	}

	fragment := url.Values{}
	fragment.Set("wechat_resume_token", resumeToken)
	fragment.Set("redirect", redirectTo)
	redirectWithFragment(c, frontendCallback, fragment)
}

func (h *AuthHandler) wechatPaymentResumeService() *service.PaymentResumeService {
	var legacyKey []byte
	key, err := payment.ProvideEncryptionKey(h.cfg)
	if err == nil {
		legacyKey = []byte(key)
	}
	return service.NewLegacyAwarePaymentResumeService(legacyKey)
}

// CompleteWeChatOAuthRegistration completes a pending WeChat OAuth registration by
// validating the invitation code and consuming the current pending browser session.
// POST /api/v1/auth/oauth/wechat/complete-registration
func (h *AuthHandler) CompleteWeChatOAuthRegistration(c *gin.Context) {
	h.completePendingOAuthRegistration(c, completePendingOAuthRegistrationSpec{
		Provider:               "wechat",
		RollbackNewUserOnError: true,
		PrepareLoginEmail: func(regCtx context.Context, client *dbent.Client, session *service.PendingAuthSession, email string) (string, error) {
			if isWeChatSyntheticEmail(email) {
				scopedEmail, ok := scopeWeChatSyntheticEmailForRegistration(regCtx, session, email)
				if !ok {
					return "", infraerrors.BadRequest("PENDING_AUTH_SESSION_INVALID", "pending auth registration context is invalid")
				}
				email = scopedEmail
			}
			existingEmailUser, lookupErr := findUserByNormalizedEmail(regCtx, client, email)
			if lookupErr != nil && !errors.Is(lookupErr, service.ErrUserNotFound) {
				return "", lookupErr
			}
			if existingEmailUser != nil {
				if !entUserMatchesSubsiteContext(regCtx, existingEmailUser) {
					return "", infraerrors.Conflict("AUTH_IDENTITY_OWNERSHIP_CONFLICT", "account already belongs to another user or tenant")
				}
				if isWeChatSyntheticEmail(email) {
					if strings.EqualFold(strings.TrimSpace(existingEmailUser.Role), service.RoleAdmin) {
						return "", infraerrors.Conflict("AUTH_IDENTITY_OWNERSHIP_CONFLICT", "account already belongs to another user or tenant")
					}
					hasIdentity, idErr := service.HasAuthIdentityForUser(regCtx, client, existingEmailUser.ID)
					if idErr != nil {
						return "", infraerrors.InternalServer("AUTH_IDENTITY_LOOKUP_FAILED", "failed to inspect user auth identities").WithCause(idErr)
					}
					if hasIdentity {
						return "", infraerrors.Conflict("AUTH_IDENTITY_OWNERSHIP_CONFLICT", "account already belongs to another user or tenant")
					}
				}
				return existingEmailUser.Email, nil
			}
			return email, nil
		},
	})
}

func (h *AuthHandler) createWeChatBindPendingSession(
	c *gin.Context,
	oauthCtx context.Context,
	cfg wechatOAuthConfig,
	providerKey string,
	providerSubject string,
	channelSubject string,
	redirectTo string,
	browserSessionKey string,
	upstreamClaims map[string]any,
) error {
	if strings.TrimSpace(providerKey) == "" {
		providerKey = wechatOAuthProviderKey
	}
	if oauthCtx == nil {
		oauthCtx = c.Request.Context()
	}
	currentUser, bindMeta, err := h.readOAuthBindTargetUser(c, wechatOAuthBindUserCookieName)
	if err != nil {
		return err
	}
	if err := h.ensureWeChatBindOwnership(oauthCtx, currentUser.ID, providerKey, providerSubject, cfg, channelSubject); err != nil {
		return err
	}
	targetUserID := currentUser.ID
	return h.createOAuthPendingSession(c, oauthPendingSessionPayload{
		Intent: wechatOAuthIntentBind,
		Identity: service.PendingAuthIdentityKey{
			ProviderType:    "wechat",
			ProviderKey:     strings.TrimSpace(providerKey),
			ProviderSubject: providerSubject,
		},
		TargetUserID:           &targetUserID,
		BindTokenIssuedAt:      bindMeta.TokenIssuedAt,
		BindTokenVersion:       bindMeta.TokenVersion,
		HasBindTokenVersion:    bindMeta.HasTokenVersion,
		ResolvedEmail:          currentUser.Email,
		RedirectTo:             redirectTo,
		BrowserSessionKey:      browserSessionKey,
		UpstreamIdentityClaims: upstreamClaims,
		CompletionResponse: map[string]any{
			"redirect": redirectTo,
		},
	})
}

func (h *AuthHandler) readOAuthBindTargetUser(c *gin.Context, cookieName string) (*dbent.User, oauthBindTargetMeta, error) {
	client := h.entClient()
	if client == nil {
		return nil, oauthBindTargetMeta{}, infraerrors.ServiceUnavailable("PENDING_AUTH_NOT_READY", "pending auth service is not ready")
	}
	bindMeta, err := h.readOAuthBindUserMetaFromCookie(c, cookieName)
	if err != nil {
		return nil, oauthBindTargetMeta{}, infraerrors.Unauthorized("AUTH_REQUIRED", "current user is required to bind wechat account")
	}
	userEntity, err := client.User.Get(c.Request.Context(), bindMeta.UserID)
	if err != nil {
		if dbent.IsNotFound(err) {
			return nil, oauthBindTargetMeta{}, infraerrors.Unauthorized("AUTH_REQUIRED", "current user is required to bind wechat account")
		}
		return nil, oauthBindTargetMeta{}, infraerrors.InternalServer("WECHAT_BIND_USER_LOOKUP_FAILED", "failed to load current user").WithCause(err)
	}
	return userEntity, bindMeta, nil
}

func (h *AuthHandler) ensureWeChatBindOwnership(
	ctx context.Context,
	userID int64,
	providerKey string,
	providerSubject string,
	cfg wechatOAuthConfig,
	channelSubject string,
) error {
	client := h.entClient()
	if client == nil {
		return infraerrors.ServiceUnavailable("PENDING_AUTH_NOT_READY", "pending auth service is not ready")
	}

	providerKeys := wechatCompatibleProviderKeys(providerKey)
	identities, err := service.ListAuthIdentitiesByProviderKeysAndSubject(
		ctx,
		client,
		"wechat",
		providerKeys,
		service.NewAuthIdentitySubjectMatch("wechat", providerSubject),
	)
	if err != nil {
		return infraerrors.InternalServer("WECHAT_BIND_LOOKUP_FAILED", "failed to inspect wechat identity ownership").WithCause(err)
	}
	for _, identity := range identities {
		if identity != nil && identity.UserID != userID {
			activeOwner, lookupErr := findActiveUserByID(ctx, client, identity.UserID)
			if lookupErr != nil {
				return lookupErr
			}
			if activeOwner != nil {
				return infraerrors.Conflict("AUTH_IDENTITY_OWNERSHIP_CONFLICT", "auth identity already belongs to another user")
			}
		}
	}

	subsiteID, isScopedSubsite := parseWeChatSubsiteProviderKey(providerKey)
	checkLegacySameTenant := isScopedSubsite && h.isSubsiteOAuthInheritPlatform(ctx, subsiteID, service.SubsiteOAuthProviderWeChat)
	legacyKeys := []string{wechatOAuthProviderKey, wechatOAuthLegacyProviderKey}
	if checkLegacySameTenant {
		legacyIdentities, err := service.ListAuthIdentitiesByProviderKeysAndSubject(
			ctx,
			client,
			"wechat",
			legacyKeys,
			service.NewAuthIdentitySubjectMatch("wechat", providerSubject),
		)
		if err != nil {
			return infraerrors.InternalServer("WECHAT_BIND_LOOKUP_FAILED", "failed to inspect legacy wechat identity ownership").WithCause(err)
		}
		legacyUsersByID, userErr := loadEntUsersForAuthIdentities(ctx, client, legacyIdentities)
		if userErr != nil {
			return infraerrors.InternalServer("WECHAT_BIND_LOOKUP_FAILED", "failed to load legacy wechat identity users").WithCause(userErr)
		}
		for _, identity := range legacyIdentities {
			if identity == nil || identity.UserID == userID || !isSubsiteTenantWeChatUser(subsiteID, legacyUsersByID[identity.UserID]) {
				continue
			}
			activeOwner, lookupErr := findActiveUserByID(ctx, client, identity.UserID)
			if lookupErr != nil {
				return lookupErr
			}
			if activeOwner != nil {
				return infraerrors.Conflict("AUTH_IDENTITY_OWNERSHIP_CONFLICT", "auth identity already belongs to another user")
			}
		}
	}

	channelSubject = strings.TrimSpace(channelSubject)
	channelAppID := strings.TrimSpace(cfg.appID)
	if channelSubject == "" || channelAppID == "" {
		return nil
	}

	channels, err := service.ListAuthIdentityChannelsWithIdentity(
		ctx,
		client,
		"wechat",
		providerKeys,
		strings.TrimSpace(cfg.mode),
		channelAppID,
		service.NewAuthChannelSubjectMatch("wechat", channelSubject),
	)
	if err != nil {
		return infraerrors.InternalServer("WECHAT_BIND_CHANNEL_LOOKUP_FAILED", "failed to inspect wechat identity channel ownership").WithCause(err)
	}
	for _, channel := range channels {
		if channel != nil && channel.Identity != nil && channel.Identity.UserID != userID {
			activeOwner, lookupErr := findActiveUserByID(ctx, client, channel.Identity.UserID)
			if lookupErr != nil {
				return lookupErr
			}
			if activeOwner != nil {
				return infraerrors.Conflict("AUTH_IDENTITY_CHANNEL_OWNERSHIP_CONFLICT", "auth identity channel already belongs to another user")
			}
		}
	}

	if checkLegacySameTenant {
		legacyChannels, err := service.ListAuthIdentityChannelsWithIdentity(
			ctx,
			client,
			"wechat",
			legacyKeys,
			strings.TrimSpace(cfg.mode),
			channelAppID,
			service.NewAuthChannelSubjectMatch("wechat", channelSubject),
		)
		if err != nil {
			return infraerrors.InternalServer("WECHAT_BIND_CHANNEL_LOOKUP_FAILED", "failed to inspect legacy wechat identity channel ownership").WithCause(err)
		}
		legacyChanUsersByID, userErr := loadEntUsersForAuthChannels(ctx, client, legacyChannels)
		if userErr != nil {
			return infraerrors.InternalServer("WECHAT_BIND_CHANNEL_LOOKUP_FAILED", "failed to load legacy wechat channel users").WithCause(userErr)
		}
		for _, channel := range legacyChannels {
			if channel == nil || channel.Identity == nil || channel.Identity.UserID == userID ||
				!isSubsiteTenantWeChatUser(subsiteID, legacyChanUsersByID[channel.Identity.UserID]) {
				continue
			}
			activeOwner, lookupErr := findActiveUserByID(ctx, client, channel.Identity.UserID)
			if lookupErr != nil {
				return lookupErr
			}
			if activeOwner != nil {
				return infraerrors.Conflict("AUTH_IDENTITY_CHANNEL_OWNERSHIP_CONFLICT", "auth identity channel already belongs to another user")
			}
		}
	}
	return nil
}

func (h *AuthHandler) findWeChatUserByLegacyOpenID(
	ctx context.Context,
	identity service.PendingAuthIdentityKey,
	cfg wechatOAuthConfig,
	openid string,
) (*dbent.User, error) {
	client := h.entClient()
	if client == nil {
		return nil, infraerrors.ServiceUnavailable("PENDING_AUTH_NOT_READY", "pending auth service is not ready")
	}

	providerType := strings.TrimSpace(identity.ProviderType)
	providerSubject := strings.TrimSpace(identity.ProviderSubject)
	providerKeys := wechatCompatibleProviderKeys(identity.ProviderKey)
	if providerSubject != "" {
		records, err := service.ListAuthIdentitiesByProviderKeysAndSubject(
			ctx,
			client,
			providerType,
			providerKeys,
			service.NewAuthIdentitySubjectMatch(providerType, providerSubject),
		)
		if err != nil {
			return nil, infraerrors.InternalServer("AUTH_IDENTITY_LOOKUP_FAILED", "failed to inspect auth identity ownership").WithCause(err)
		}
		usersByID, userErr := loadEntUsersForAuthIdentities(ctx, client, records)
		if userErr != nil {
			return nil, infraerrors.InternalServer("AUTH_IDENTITY_LOOKUP_FAILED", "failed to load auth identity users").WithCause(userErr)
		}
		if user, err := singleWeChatIdentityUser(records, usersByID); err != nil || user != nil {
			if err != nil || user == nil {
				return user, err
			}
			return findActiveUserByID(ctx, client, user.ID)
		}
	}

	openid = strings.TrimSpace(openid)
	channel := strings.TrimSpace(cfg.mode)
	channelAppID := strings.TrimSpace(cfg.appID)
	if openid != "" && channel != "" && channelAppID != "" {
		records, err := service.ListAuthIdentityChannelsWithIdentity(
			ctx,
			client,
			providerType,
			providerKeys,
			channel,
			channelAppID,
			service.NewAuthChannelSubjectMatch(providerType, openid),
		)
		if err != nil {
			return nil, infraerrors.InternalServer("AUTH_IDENTITY_CHANNEL_LOOKUP_FAILED", "failed to inspect auth identity channel ownership").WithCause(err)
		}
		usersByID, userErr := loadEntUsersForAuthChannels(ctx, client, records)
		if userErr != nil {
			return nil, infraerrors.InternalServer("AUTH_IDENTITY_CHANNEL_LOOKUP_FAILED", "failed to load auth identity channel users").WithCause(userErr)
		}
		if user, err := singleWeChatChannelUser(records, usersByID); err != nil || user != nil {
			if err != nil || user == nil {
				return user, err
			}
			return findActiveUserByID(ctx, client, user.ID)
		}
	}

	if openid == "" {
		return nil, nil
	}

	records, err := service.ListAuthIdentitiesByProviderKeysAndSubject(
		ctx,
		client,
		providerType,
		providerKeys,
		service.NewAuthIdentitySubjectMatch(providerType, openid),
	)
	if err != nil {
		return nil, infraerrors.InternalServer("AUTH_IDENTITY_LOOKUP_FAILED", "failed to inspect auth identity ownership").WithCause(err)
	}
	usersByID, userErr := loadEntUsersForAuthIdentities(ctx, client, records)
	if userErr != nil {
		return nil, infraerrors.InternalServer("AUTH_IDENTITY_LOOKUP_FAILED", "failed to load auth identity users").WithCause(userErr)
	}
	user, err := singleWeChatIdentityUser(records, usersByID)
	if err != nil || user == nil {
		return user, err
	}
	return findActiveUserByID(ctx, client, user.ID)
}

func (h *AuthHandler) findAndMigrateLegacySubsiteWeChatUser(
	ctx context.Context,
	oauthCtx context.Context,
	cfg wechatOAuthConfig,
	scopedProviderKey string,
	providerSubject string,
	openid string,
) (*dbent.User, error) {
	subsiteTenant, hasTenant := service.SubsiteTenantFromContext(oauthCtx)
	if !hasTenant || subsiteTenant == nil || !subsiteTenant.IsActive() || subsiteTenant.ID <= 0 {
		return nil, nil
	}
	scopedKey := strings.TrimSpace(scopedProviderKey)
	if !strings.Contains(scopedKey, ":subsite:") {
		return nil, nil
	}
	if !h.isSubsiteOAuthInheritPlatform(oauthCtx, subsiteTenant.ID, service.SubsiteOAuthProviderWeChat) {
		return nil, nil
	}
	client := h.entClient()
	if client == nil {
		return nil, infraerrors.ServiceUnavailable("PENDING_AUTH_NOT_READY", "pending auth service is not ready")
	}

	legacyKeys := []string{wechatOAuthProviderKey, wechatOAuthLegacyProviderKey}
	providerSubject = strings.TrimSpace(providerSubject)
	openid = strings.TrimSpace(openid)

	var matchedIdentity *service.AuthIdentity
	var matchedUser *dbent.User

	if providerSubject != "" {
		records, err := service.ListAuthIdentitiesByProviderKeysAndSubject(
			ctx,
			client,
			"wechat",
			legacyKeys,
			service.NewAuthIdentitySubjectMatch("wechat", providerSubject),
		)
		if err != nil {
			return nil, infraerrors.InternalServer("AUTH_IDENTITY_LOOKUP_FAILED", "failed to inspect legacy wechat identity ownership").WithCause(err)
		}
		usersByID, userErr := loadEntUsersForAuthIdentities(ctx, client, records)
		if userErr != nil {
			return nil, infraerrors.InternalServer("AUTH_IDENTITY_LOOKUP_FAILED", "failed to load legacy wechat identity users").WithCause(userErr)
		}
		matchedIdentity, matchedUser, err = selectSubsiteTenantWeChatIdentity(subsiteTenant.ID, records, usersByID)
		if err != nil {
			return nil, err
		}
	}

	if matchedIdentity == nil && openid != "" && strings.TrimSpace(cfg.mode) != "" && strings.TrimSpace(cfg.appID) != "" {
		channelRecords, err := service.ListAuthIdentityChannelsWithIdentity(
			ctx,
			client,
			"wechat",
			legacyKeys,
			strings.TrimSpace(cfg.mode),
			strings.TrimSpace(cfg.appID),
			service.NewAuthChannelSubjectMatch("wechat", openid),
		)
		if err != nil {
			return nil, infraerrors.InternalServer("AUTH_IDENTITY_CHANNEL_LOOKUP_FAILED", "failed to inspect legacy wechat channel ownership").WithCause(err)
		}
		usersByID, userErr := loadEntUsersForAuthChannels(ctx, client, channelRecords)
		if userErr != nil {
			return nil, infraerrors.InternalServer("AUTH_IDENTITY_CHANNEL_LOOKUP_FAILED", "failed to load legacy wechat channel users").WithCause(userErr)
		}
		matchedIdentity, matchedUser, err = selectSubsiteTenantWeChatChannel(subsiteTenant.ID, channelRecords, usersByID)
		if err != nil {
			return nil, err
		}
	}

	if matchedIdentity == nil && openid != "" {
		records, err := service.ListAuthIdentitiesByProviderKeysAndSubject(
			ctx,
			client,
			"wechat",
			legacyKeys,
			service.NewAuthIdentitySubjectMatch("wechat", openid),
		)
		if err != nil {
			return nil, infraerrors.InternalServer("AUTH_IDENTITY_LOOKUP_FAILED", "failed to inspect legacy wechat identity ownership").WithCause(err)
		}
		usersByID, userErr := loadEntUsersForAuthIdentities(ctx, client, records)
		if userErr != nil {
			return nil, infraerrors.InternalServer("AUTH_IDENTITY_LOOKUP_FAILED", "failed to load legacy wechat identity users").WithCause(userErr)
		}
		matchedIdentity, matchedUser, err = selectSubsiteTenantWeChatIdentity(subsiteTenant.ID, records, usersByID)
		if err != nil {
			return nil, err
		}
	}

	if matchedIdentity == nil || matchedUser == nil {
		return nil, nil
	}
	if !strings.EqualFold(strings.TrimSpace(matchedUser.Status), service.StatusActive) {
		return nil, service.ErrUserNotActive
	}

	tx, err := client.Tx(ctx)
	if err != nil {
		return nil, infraerrors.InternalServer("AUTH_IDENTITY_MIGRATION_FAILED", "failed to begin legacy wechat migration transaction").WithCause(err)
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(ctx, tx)
	txClient := tx.Client()

	if _, err := service.UpdateAuthIdentityProviderKeyIfMatches(txCtx, txClient, matchedIdentity.ID, matchedUser.ID, legacyKeys, scopedKey); err != nil {
		return h.retryMigratedSubsiteWeChatLookup(ctx, subsiteTenant.ID, scopedKey, providerSubject, cfg, openid, matchedUser.ID, err)
	}
	if _, err := service.UpdateAuthIdentityChannelsProviderKeyForIdentity(txCtx, txClient, matchedIdentity.ID, "wechat", legacyKeys, scopedKey); err != nil {
		return h.retryMigratedSubsiteWeChatLookup(ctx, subsiteTenant.ID, scopedKey, providerSubject, cfg, openid, matchedUser.ID, err)
	}
	if err := tx.Commit(); err != nil {
		return h.retryMigratedSubsiteWeChatLookup(ctx, subsiteTenant.ID, scopedKey, providerSubject, cfg, openid, matchedUser.ID, err)
	}
	return matchedUser, nil
}

func (h *AuthHandler) retryMigratedSubsiteWeChatLookup(
	ctx context.Context,
	subsiteID int64,
	scopedKey string,
	providerSubject string,
	cfg wechatOAuthConfig,
	openid string,
	expectedUserID int64,
	origErr error,
) (*dbent.User, error) {
	scopedIdentity := service.PendingAuthIdentityKey{
		ProviderType:    "wechat",
		ProviderKey:     scopedKey,
		ProviderSubject: providerSubject,
	}
	if retryUser, retryErr := h.findOAuthIdentityUser(ctx, scopedIdentity); retryErr == nil && retryUser != nil &&
		retryUser.ID == expectedUserID && retryUser.SubsiteID != nil && *retryUser.SubsiteID == subsiteID {
		return retryUser, nil
	}
	if retryUser, retryErr := h.findWeChatUserByLegacyOpenID(ctx, scopedIdentity, cfg, openid); retryErr == nil && retryUser != nil &&
		retryUser.ID == expectedUserID && retryUser.SubsiteID != nil && *retryUser.SubsiteID == subsiteID {
		return retryUser, nil
	}
	return nil, infraerrors.InternalServer("AUTH_IDENTITY_MIGRATION_FAILED", "failed to migrate legacy wechat identity").WithCause(origErr)
}

func loadEntUsersByIDs(ctx context.Context, client *dbent.Client, userIDs []int64) (map[int64]*dbent.User, error) {
	if client == nil || len(userIDs) == 0 {
		return nil, nil
	}
	seen := make(map[int64]struct{}, len(userIDs))
	dedup := make([]int64, 0, len(userIDs))
	for _, id := range userIDs {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		dedup = append(dedup, id)
	}
	if len(dedup) == 0 {
		return nil, nil
	}
	users, err := client.User.Query().Where(dbuser.IDIn(dedup...)).All(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]*dbent.User, len(users))
	for _, u := range users {
		if u != nil {
			byID[u.ID] = u
		}
	}
	return byID, nil
}

func loadEntUsersForAuthIdentities(ctx context.Context, client *dbent.Client, records []*service.AuthIdentity) (map[int64]*dbent.User, error) {
	if len(records) == 0 {
		return nil, nil
	}
	ids := make([]int64, 0, len(records))
	for _, r := range records {
		if r != nil && r.UserID > 0 {
			ids = append(ids, r.UserID)
		}
	}
	return loadEntUsersByIDs(ctx, client, ids)
}

func loadEntUsersForAuthChannels(ctx context.Context, client *dbent.Client, records []*service.AuthIdentityChannel) (map[int64]*dbent.User, error) {
	if len(records) == 0 {
		return nil, nil
	}
	ids := make([]int64, 0, len(records))
	for _, r := range records {
		if r != nil && r.Identity != nil && r.Identity.UserID > 0 {
			ids = append(ids, r.Identity.UserID)
		}
	}
	return loadEntUsersByIDs(ctx, client, ids)
}

func isSubsiteTenantWeChatUser(subsiteID int64, user *dbent.User) bool {
	if user == nil || subsiteID <= 0 || user.SubsiteID == nil || *user.SubsiteID != subsiteID {
		return false
	}
	return !strings.EqualFold(strings.TrimSpace(user.Role), service.RoleAdmin)
}

func selectSubsiteTenantWeChatIdentity(subsiteID int64, records []*service.AuthIdentity, usersByID map[int64]*dbent.User) (*service.AuthIdentity, *dbent.User, error) {
	var matchedIdentity *service.AuthIdentity
	var matchedUser *dbent.User
	for _, record := range records {
		if record == nil {
			continue
		}
		user := usersByID[record.UserID]
		if user == nil || !isSubsiteTenantWeChatUser(subsiteID, user) {
			continue
		}
		if matchedUser == nil {
			matchedIdentity = record
			matchedUser = user
			continue
		}
		if matchedUser.ID != user.ID {
			return nil, nil, infraerrors.Conflict("AUTH_IDENTITY_OWNERSHIP_CONFLICT", "auth identity already belongs to another user")
		}
	}
	return matchedIdentity, matchedUser, nil
}

func selectSubsiteTenantWeChatChannel(subsiteID int64, records []*service.AuthIdentityChannel, usersByID map[int64]*dbent.User) (*service.AuthIdentity, *dbent.User, error) {
	var matchedIdentity *service.AuthIdentity
	var matchedUser *dbent.User
	for _, record := range records {
		if record == nil || record.Identity == nil {
			continue
		}
		user := usersByID[record.Identity.UserID]
		if user == nil || !isSubsiteTenantWeChatUser(subsiteID, user) {
			continue
		}
		if matchedUser == nil {
			matchedIdentity = record.Identity
			matchedUser = user
			continue
		}
		if matchedUser.ID != user.ID {
			return nil, nil, infraerrors.Conflict("AUTH_IDENTITY_CHANNEL_OWNERSHIP_CONFLICT", "auth identity channel already belongs to another user")
		}
	}
	return matchedIdentity, matchedUser, nil
}

func wechatCompatibleProviderKeys(providerKey string) []string {
	preferred := strings.TrimSpace(providerKey)
	if preferred == "" {
		preferred = wechatOAuthProviderKey
	}
	if strings.Contains(preferred, ":subsite:") {
		return []string{preferred}
	}
	keys := []string{preferred}
	if !strings.EqualFold(preferred, wechatOAuthLegacyProviderKey) {
		keys = append(keys, wechatOAuthLegacyProviderKey)
	}
	return keys
}

func parseWeChatSubsiteProviderKey(providerKey string) (int64, bool) {
	trimmed := strings.TrimSpace(providerKey)
	const prefix = "wechat:subsite:"
	if !strings.HasPrefix(trimmed, prefix) {
		return 0, false
	}
	id, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(trimmed, prefix)), 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

func singleWeChatIdentityUser(records []*service.AuthIdentity, usersByID map[int64]*dbent.User) (*dbent.User, error) {
	var resolved *dbent.User
	for _, record := range records {
		if record == nil {
			continue
		}
		user := usersByID[record.UserID]
		if user == nil {
			continue
		}
		if resolved == nil {
			resolved = user
			continue
		}
		if resolved.ID != user.ID {
			return nil, infraerrors.Conflict("AUTH_IDENTITY_OWNERSHIP_CONFLICT", "auth identity already belongs to another user")
		}
	}
	return resolved, nil
}

func singleWeChatChannelUser(records []*service.AuthIdentityChannel, usersByID map[int64]*dbent.User) (*dbent.User, error) {
	var resolved *dbent.User
	for _, record := range records {
		if record == nil || record.Identity == nil {
			continue
		}
		user := usersByID[record.Identity.UserID]
		if user == nil {
			continue
		}
		if resolved == nil {
			resolved = user
			continue
		}
		if resolved.ID != user.ID {
			return nil, infraerrors.Conflict("AUTH_IDENTITY_CHANNEL_OWNERSHIP_CONFLICT", "auth identity channel already belongs to another user")
		}
	}
	return resolved, nil
}

func (h *AuthHandler) ensureWeChatRuntimeIdentityBinding(
	ctx context.Context,
	userID int64,
	identity service.PendingAuthIdentityKey,
	upstreamClaims map[string]any,
) error {
	client := h.entClient()
	if client == nil {
		return infraerrors.ServiceUnavailable("PENDING_AUTH_NOT_READY", "pending auth service is not ready")
	}

	tx, err := client.Tx(ctx)
	if err != nil {
		return infraerrors.InternalServer("AUTH_IDENTITY_BIND_FAILED", "failed to begin wechat identity repair transaction").WithCause(err)
	}
	defer func() { _ = tx.Rollback() }()

	subjectPlaintext, subjectHash, subjectPrefix := pendingSessionSubjectFields(identity.ProviderType, identity.ProviderSubject)
	_, err = ensurePendingOAuthIdentityForUser(dbent.NewTxContext(ctx, tx), tx, &service.PendingAuthSession{
		ProviderType:           strings.TrimSpace(identity.ProviderType),
		ProviderKey:            strings.TrimSpace(identity.ProviderKey),
		ProviderSubject:        subjectPlaintext,
		ProviderSubjectHash:    subjectHash,
		ProviderSubjectPrefix:  subjectPrefix,
		UpstreamIdentityClaims: clonePendingMap(upstreamClaims),
	}, userID)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (h *AuthHandler) getWeChatOAuthConfig(ctx context.Context, rawMode string, c *gin.Context) (wechatOAuthConfig, error) {
	mode, err := resolveWeChatOAuthMode(rawMode, c)
	if err != nil {
		return wechatOAuthConfig{}, err
	}

	if h == nil || h.settingSvc == nil {
		return wechatOAuthConfig{}, infraerrors.ServiceUnavailable("CONFIG_NOT_READY", "wechat oauth settings service not ready")
	}

	effective, err := h.settingSvc.GetWeChatConnectOAuthConfig(ctx)
	if err != nil {
		return wechatOAuthConfig{}, err
	}
	if !effective.SupportsMode(mode) {
		return wechatOAuthConfig{}, infraerrors.NotFound("OAUTH_DISABLED", "wechat oauth is disabled")
	}

	cfg := wechatOAuthConfig{
		mode:             mode,
		appID:            strings.TrimSpace(effective.AppIDForMode(mode)),
		appSecret:        strings.TrimSpace(effective.AppSecretForMode(mode)),
		redirectURI:      firstNonEmpty(strings.TrimSpace(effective.RedirectURL), h.resolveWeChatOAuthCallbackURL(ctx, c, "/api/v1/auth/oauth/wechat/callback")),
		frontendCallback: firstNonEmpty(strings.TrimSpace(effective.FrontendRedirectURL), wechatOAuthDefaultFrontendCB),
		scope:            effective.ScopeForMode(mode),
		openEnabled:      effective.OpenEnabled,
		mpEnabled:        effective.MPEnabled,
	}

	switch mode {
	case "mp":
		cfg.authorizeURL = "https://open.weixin.qq.com/connect/oauth2/authorize"
	default:
		cfg.authorizeURL = "https://open.weixin.qq.com/connect/qrconnect"
	}
	if strings.TrimSpace(cfg.redirectURI) == "" {
		return wechatOAuthConfig{}, infraerrors.InternalServer("OAUTH_CONFIG_INVALID", "wechat oauth redirect url not configured")
	}

	return cfg, nil
}

func (h *AuthHandler) getPlatformWeChatPaymentOAuthConfig(ctx context.Context, c *gin.Context) (wechatOAuthConfig, error) {
	if h == nil || h.settingSvc == nil {
		return wechatOAuthConfig{}, infraerrors.ServiceUnavailable("CONFIG_NOT_READY", "wechat oauth settings service not ready")
	}

	effective, err := h.settingSvc.GetPlatformWeChatConnectOAuthConfig(ctx)
	if err != nil {
		return wechatOAuthConfig{}, err
	}
	if !effective.SupportsMode("mp") {
		return wechatOAuthConfig{}, infraerrors.NotFound("OAUTH_DISABLED", "wechat oauth is disabled")
	}

	cfg := wechatOAuthConfig{
		mode:             "mp",
		appID:            strings.TrimSpace(effective.AppIDForMode("mp")),
		appSecret:        strings.TrimSpace(effective.AppSecretForMode("mp")),
		redirectURI:      firstNonEmpty(strings.TrimSpace(effective.RedirectURL), h.resolveWeChatPaymentOAuthCallbackURL(ctx, c)),
		frontendCallback: firstNonEmpty(strings.TrimSpace(effective.FrontendRedirectURL), wechatOAuthDefaultFrontendCB),
		scope:            effective.ScopeForMode("mp"),
		openEnabled:      effective.OpenEnabled,
		mpEnabled:        effective.MPEnabled,
		authorizeURL:     "https://open.weixin.qq.com/connect/oauth2/authorize",
	}
	if strings.TrimSpace(cfg.redirectURI) == "" {
		return wechatOAuthConfig{}, infraerrors.InternalServer("OAUTH_CONFIG_INVALID", "wechat oauth redirect url not configured")
	}
	return cfg, nil
}

func (cfg wechatOAuthConfig) requiresUnionID() bool {
	return cfg.openEnabled && cfg.mpEnabled
}

func (h *AuthHandler) wechatOAuthFrontendCallback(ctx context.Context) string {
	if h != nil && h.settingSvc != nil {
		cfg, err := h.settingSvc.GetWeChatConnectOAuthConfig(ctx)
		if err == nil && strings.TrimSpace(cfg.FrontendRedirectURL) != "" {
			return strings.TrimSpace(cfg.FrontendRedirectURL)
		}
	}
	return wechatOAuthDefaultFrontendCB
}

func resolveWeChatOAuthMode(rawMode string, c *gin.Context) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(rawMode))
	if mode == "" {
		if isWeChatBrowserRequest(c) {
			return "mp", nil
		}
		return "open", nil
	}
	if mode != "open" && mode != "mp" {
		return "", infraerrors.BadRequest("INVALID_MODE", "wechat oauth mode must be open or mp")
	}
	return mode, nil
}

func isWeChatBrowserRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	return strings.Contains(strings.ToLower(strings.TrimSpace(c.GetHeader("User-Agent"))), "micromessenger")
}

func normalizeWeChatOAuthIntent(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "login":
		return wechatOAuthIntentLogin
	case "bind", "bind_current_user":
		return wechatOAuthIntentBind
	case "adopt", "adopt_existing_user_by_email":
		return wechatOAuthIntentAdoptEmail
	default:
		return wechatOAuthIntentLogin
	}
}

func buildWeChatAuthorizeURL(cfg wechatOAuthConfig, state string) (string, error) {
	u, err := url.Parse(cfg.authorizeURL)
	if err != nil {
		return "", fmt.Errorf("parse authorize url: %w", err)
	}
	query := u.Query()
	query.Set("appid", cfg.appID)
	query.Set("redirect_uri", cfg.redirectURI)
	query.Set("response_type", "code")
	query.Set("scope", cfg.scope)
	query.Set("state", state)
	u.RawQuery = query.Encode()
	u.Fragment = "wechat_redirect"
	return u.String(), nil
}

func (h *AuthHandler) resolveWeChatOAuthCallbackURL(ctx context.Context, c *gin.Context, callbackPath string) string {
	var dbFrontendURL, dbAPIBaseURL string
	if h != nil && h.settingSvc != nil {
		if settings, err := h.settingSvc.GetAllSettings(ctx); err == nil && settings != nil {
			dbFrontendURL = strings.TrimSpace(settings.FrontendURL)
			dbAPIBaseURL = strings.TrimSpace(settings.APIBaseURL)
		}
	}
	var cfg *config.Config
	var cfgFrontendURL string
	if h != nil && h.cfg != nil {
		cfg = h.cfg
		cfgFrontendURL = strings.TrimSpace(h.cfg.Server.FrontendURL)
	}
	frontendOrigin := ""
	for _, candidate := range []string{dbFrontendURL, cfgFrontendURL} {
		if origin, ok := ip.ExtractHTTPOrigin(candidate); ok {
			frontendOrigin = origin
			break
		}
	}
	return resolveWeChatOAuthAbsoluteURLWithConfig(
		frontendOrigin,
		dbAPIBaseURL,
		c,
		cfg,
		callbackPath,
	)
}

func resolveWeChatOAuthAbsoluteURLWithConfig(frontendURL string, apiBaseURL string, c *gin.Context, cfg *config.Config, callbackPath string) string {
	callbackPath = strings.TrimSpace(callbackPath)
	if callbackPath == "" {
		return ""
	}

	if origin, ok := ip.ExtractHTTPOrigin(frontendURL); ok {
		return origin + callbackPath
	}

	if raw := strings.TrimSpace(apiBaseURL); raw != "" && !strings.ContainsAny(raw, "\\\r\n\t") {
		if parsed, err := url.Parse(raw); err == nil && parsed.IsAbs() && parsed.Opaque == "" && parsed.User == nil {
			scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
			if validHost, ok := ip.ValidateRequestHost(parsed.Host); ok && (scheme == "http" || scheme == "https") {
				basePath := strings.TrimRight(parsed.EscapedPath(), "/")
				targetPath := callbackPath
				if basePath == "/v1" {
					targetPath = callbackPath
				} else if basePath != "" && strings.HasSuffix(basePath, "/api/v1") && strings.HasPrefix(callbackPath, "/api/v1") {
					targetPath = basePath + strings.TrimPrefix(callbackPath, "/api/v1")
				} else if basePath != "" {
					targetPath = basePath + callbackPath
				}
				return scheme + "://" + validHost + targetPath
			}
		}
	}

	if c == nil || c.Request == nil {
		return ""
	}
	scheme := "http"
	if isRequestHTTPSWithConfig(c, cfg) {
		scheme = "https"
	}
	host := publicRequestHostWithConfig(c, cfg)
	if host == "" {
		return ""
	}
	return scheme + "://" + host + callbackPath
}

func fetchWeChatOAuthIdentity(ctx context.Context, cfg wechatOAuthConfig, code string) (*wechatOAuthTokenResponse, *wechatOAuthUserInfoResponse, error) {
	tokenResp, err := exchangeWeChatOAuthCode(ctx, cfg, code)
	if err != nil {
		return nil, nil, err
	}
	userInfo, err := fetchWeChatUserInfo(ctx, tokenResp)
	if err != nil {
		return nil, nil, err
	}
	return tokenResp, userInfo, nil
}

var (
	newWeChatTokenHTTPClient = func() *http.Client {
		return service.NewOAuthNoRedirectOutboundHTTPClient(30 * time.Second)
	}
	newWeChatUserInfoHTTPClient = func() *http.Client {
		return service.NewOAuthSameOriginOutboundHTTPClient(30 * time.Second)
	}
)

func redactWeChatOAuthURL(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	q := parsed.Query()
	changed := false
	for _, key := range []string{"secret", "access_token", "refresh_token", "token", "code", "openid"} {
		if q.Has(key) {
			q.Set(key, "[REDACTED]")
			changed = true
		}
	}
	if changed {
		parsed.RawQuery = q.Encode()
	}
	return parsed.String()
}

func classifyWeChatOAuthRequestError(err error) string {
	switch {
	case err == nil:
		return "unknown"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case strings.Contains(strings.ToLower(fmt.Sprintf("%T", err)), "dnserror"):
		return "dns_error"
	case strings.Contains(strings.ToLower(fmt.Sprintf("%T", err)), "operror"):
		return "network_error"
	default:
		return "outbound_request_failed"
	}
}

func logWeChatOAuthRequestError(action string, err error) {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr != nil {
		root := urlErr.Err
		var inner *url.Error
		for errors.As(root, &inner) && inner != nil && inner.Err != nil {
			root = inner.Err
		}
		slog.Warn(action,
			"op", urlErr.Op,
			"url", redactWeChatOAuthURL(urlErr.URL),
			"error_type", fmt.Sprintf("%T", root),
			"reason", classifyWeChatOAuthRequestError(root),
		)
		return
	}
	slog.Warn(action,
		"error_type", fmt.Sprintf("%T", err),
		"reason", classifyWeChatOAuthRequestError(err),
	)
}

func exchangeWeChatOAuthCode(ctx context.Context, cfg wechatOAuthConfig, code string) (*wechatOAuthTokenResponse, error) {
	endpoint, err := url.Parse(wechatOAuthAccessTokenURL)
	if err != nil {
		return nil, fmt.Errorf("parse wechat access token url: %w", err)
	}

	query := endpoint.Query()
	query.Set("appid", cfg.appID)
	query.Set("secret", cfg.appSecret)
	query.Set("code", strings.TrimSpace(code))
	query.Set("grant_type", "authorization_code")
	endpoint.RawQuery = query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("build wechat access token request: %w", err)
	}

	client := newWeChatTokenHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		logWeChatOAuthRequestError("wechat access token request failed", err)
		return nil, fmt.Errorf("request wechat access token failed")
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := readBoundedOAuthResponseBody(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read wechat access token response: %w", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("wechat access token status=%d", resp.StatusCode)
	}

	var tokenResp wechatOAuthTokenResponse
	if err := json.Unmarshal(body, &tokenResp); err != nil {
		return nil, fmt.Errorf("decode wechat access token response: %w", err)
	}
	if tokenResp.ErrCode != 0 {
		return nil, fmt.Errorf("wechat access token error=%d %s", tokenResp.ErrCode, strings.TrimSpace(tokenResp.ErrMsg))
	}
	if strings.TrimSpace(tokenResp.AccessToken) == "" {
		return nil, fmt.Errorf("wechat access token missing access_token")
	}
	return &tokenResp, nil
}

func fetchWeChatUserInfo(ctx context.Context, tokenResp *wechatOAuthTokenResponse) (*wechatOAuthUserInfoResponse, error) {
	if tokenResp == nil {
		return nil, fmt.Errorf("wechat token response is nil")
	}

	endpoint, err := url.Parse(wechatOAuthUserInfoURL)
	if err != nil {
		return nil, fmt.Errorf("parse wechat userinfo url: %w", err)
	}
	query := endpoint.Query()
	query.Set("access_token", strings.TrimSpace(tokenResp.AccessToken))
	query.Set("openid", strings.TrimSpace(tokenResp.OpenID))
	query.Set("lang", "zh_CN")
	endpoint.RawQuery = query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("build wechat userinfo request: %w", err)
	}

	client := newWeChatUserInfoHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		logWeChatOAuthRequestError("wechat userinfo request failed", err)
		return nil, fmt.Errorf("request wechat userinfo failed")
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := readBoundedOAuthResponseBody(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read wechat userinfo response: %w", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("wechat userinfo status=%d", resp.StatusCode)
	}

	var userInfo wechatOAuthUserInfoResponse
	if err := json.Unmarshal(body, &userInfo); err != nil {
		return nil, fmt.Errorf("decode wechat userinfo response: %w", err)
	}
	if userInfo.ErrCode != 0 {
		return nil, fmt.Errorf("wechat userinfo error=%d %s", userInfo.ErrCode, strings.TrimSpace(userInfo.ErrMsg))
	}
	return &userInfo, nil
}

func wechatSyntheticEmail(subject string) string {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return ""
	}
	return "wechat-" + subject + service.WeChatConnectSyntheticEmailDomain
}

func wechatSyntheticEmailForContext(ctx context.Context, subject string) string {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return ""
	}
	if tenant, ok := service.SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		return fmt.Sprintf("wechat-sub%d-%s%s", tenant.ID, subject, service.WeChatConnectSyntheticEmailDomain)
	}
	return wechatSyntheticEmail(subject)
}

func isWeChatSyntheticEmail(email string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(email)), service.WeChatConnectSyntheticEmailDomain)
}

func scopeWeChatSyntheticEmailForRegistration(ctx context.Context, session *service.PendingAuthSession, email string) (string, bool) {
	trimmed := strings.TrimSpace(email)
	if !isWeChatSyntheticEmail(trimmed) {
		return trimmed, true
	}
	tenant, hasTenant := service.SubsiteTenantFromContext(ctx)
	if !hasTenant || tenant == nil || !tenant.IsActive() {
		return trimmed, true
	}
	expectedPrefix := fmt.Sprintf("wechat-sub%d-", tenant.ID)
	if strings.HasPrefix(strings.ToLower(trimmed), expectedPrefix) {
		return trimmed, true
	}
	subject := pendingSessionStringValue(session.UpstreamIdentityClaims, "subject")
	if subject == "" && session != nil {
		subject = service.PendingAuthSubjectPlaintext(derefOptionalString(session.ProviderSubject))
	}
	if subject == "" {
		localPart := strings.TrimSuffix(trimmed, service.WeChatConnectSyntheticEmailDomain)
		if strings.HasPrefix(strings.ToLower(localPart), "wechat-sub") {
			rest := localPart[len("wechat-sub"):]
			if dash := strings.IndexByte(rest, '-'); dash > 0 {
				subject = rest[dash+1:]
			}
		} else if strings.HasPrefix(strings.ToLower(localPart), "wechat-") {
			subject = localPart[len("wechat-"):]
		}
	}
	scoped := wechatSyntheticEmailForContext(ctx, subject)
	if scoped == "" {
		return "", false
	}
	return scoped, true
}

func entUserMatchesSubsiteContext(ctx context.Context, user *dbent.User) bool {
	if user == nil {
		return false
	}
	tenant, hasTenant := service.SubsiteTenantFromContext(ctx)
	if hasTenant && tenant != nil && tenant.IsActive() {
		return user.SubsiteID != nil && *user.SubsiteID == tenant.ID
	}
	// On the main host (tenant == nil), both main-site and subsite-attributed users
	// are allowed to bind/claim an unbound WeChat identity.
	return true
}

func serviceUserMatchesSubsiteContext(ctx context.Context, user *service.User) bool {
	if user == nil {
		return false
	}
	tenant, hasTenant := service.SubsiteTenantFromContext(ctx)
	if hasTenant && tenant != nil && tenant.IsActive() {
		return user.SubsiteID != nil && *user.SubsiteID == tenant.ID
	}
	return true
}

func wechatFallbackUsername(subject string) string {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return "wechat_user"
	}
	return "wechat_" + truncateFragmentValue(subject)
}

func normalizeWeChatPaymentType(raw string) string {
	switch strings.TrimSpace(raw) {
	case payment.TypeWxpay, payment.TypeWxpayDirect:
		return strings.TrimSpace(raw)
	default:
		return ""
	}
}

func normalizeWeChatPaymentScope(raw string) string {
	for _, part := range strings.FieldsFunc(strings.TrimSpace(raw), func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	}) {
		switch strings.TrimSpace(part) {
		case "snsapi_userinfo":
			return "snsapi_userinfo"
		case "snsapi_base":
			return "snsapi_base"
		}
	}
	return "snsapi_base"
}

func normalizeWeChatPaymentRedirectPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") ||
		strings.Contains(path, "://") || hasUnsafeRedirectControlOrBackslash(path) {
		return wechatPaymentOAuthDefaultTo
	}
	if path == "/payment" {
		return "/purchase"
	}
	if strings.HasPrefix(path, "/payment?") {
		return "/purchase" + strings.TrimPrefix(path, "/payment")
	}
	return path
}

func (h *AuthHandler) resolveWeChatPaymentOAuthCallbackURL(ctx context.Context, c *gin.Context) string {
	return h.resolveWeChatOAuthCallbackURL(ctx, c, "/api/v1/auth/oauth/wechat/payment/callback")
}

func encodeWeChatPaymentOAuthContext(ctx wechatPaymentOAuthContext) (string, error) {
	data, err := json.Marshal(ctx)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func decodeWeChatPaymentOAuthContext(raw string) (wechatPaymentOAuthContext, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return wechatPaymentOAuthContext{}, nil
	}
	var ctx wechatPaymentOAuthContext
	if err := json.Unmarshal([]byte(raw), &ctx); err != nil {
		return wechatPaymentOAuthContext{}, err
	}
	return ctx, nil
}

func parseWeChatPaymentPlanID(raw string) int64 {
	id, _ := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	return id
}
