package handler

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const (
	linuxDoOAuthCookiePath         = "/api/v1/auth/oauth/linuxdo"
	oauthBindAccessTokenCookiePath = "/api/v1/auth/oauth"
	linuxDoOAuthStateCookieName    = "linuxdo_oauth_state"
	linuxDoOAuthVerifierCookie     = "linuxdo_oauth_verifier"
	linuxDoOAuthRedirectCookie     = "linuxdo_oauth_redirect"
	linuxDoOAuthIntentCookieName   = "linuxdo_oauth_intent"
	linuxDoOAuthBindUserCookieName = "linuxdo_oauth_bind_user"
	oauthBindAccessTokenCookieName = "oauth_bind_access_token"
	linuxDoOAuthCookieMaxAgeSec    = 10 * 60 // 10 minutes
	linuxDoOAuthDefaultRedirectTo  = "/dashboard"
	linuxDoOAuthDefaultFrontendCB  = "/auth/linuxdo/callback"

	linuxDoOAuthMaxRedirectLen      = 2048
	linuxDoOAuthMaxFragmentValueLen = 512
	linuxDoOAuthMaxSubjectLen       = 64 - len("linuxdo-")

	oauthIntentLogin           = "login"
	oauthIntentBindCurrentUser = "bind_current_user"
)

type linuxDoTokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token,omitempty"`
	Scope        string `json:"scope,omitempty"`
}

// LinuxDoOAuthStart 启动 LinuxDo Connect OAuth 登录流程。
// GET /api/v1/auth/oauth/linuxdo/start?redirect=/dashboard
func (h *AuthHandler) LinuxDoOAuthStart(c *gin.Context) {
	if !h.requireActionCaptchaForOAuthLoginStart(c) {
		return
	}
	cfg, err := h.getLinuxDoOAuthConfig(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	prepared, ok := h.prepareOAuthStart(c, oauthStartSpec{
		Provider:           "linuxdo",
		CookiePath:         linuxDoOAuthCookiePath,
		CookieMaxAgeSec:    linuxDoOAuthCookieMaxAgeSec,
		StateCookieName:    linuxDoOAuthStateCookieName,
		RedirectCookieName: linuxDoOAuthRedirectCookie,
		IntentCookieName:   linuxDoOAuthIntentCookieName,
		BindUserCookieName: linuxDoOAuthBindUserCookieName,
		VerifierCookieName: linuxDoOAuthVerifierCookie,
		DefaultRedirectTo:  linuxDoOAuthDefaultRedirectTo,
		UsePendingBrowser:  true,
		CaptureAffiliate:   true,
		UsePKCE:            cfg.UsePKCE,
	})
	if !ok {
		return
	}

	redirectURI := strings.TrimSpace(cfg.RedirectURL)
	if redirectURI == "" {
		response.ErrorFrom(c, infraerrors.InternalServer("OAUTH_CONFIG_INVALID", "oauth redirect url not configured"))
		return
	}

	authURL, err := buildLinuxDoAuthorizeURL(cfg, prepared.State, prepared.CodeChallenge, redirectURI)
	if err != nil {
		response.ErrorFrom(c, infraerrors.InternalServer("OAUTH_BUILD_URL_FAILED", "failed to build oauth authorization url").WithCause(err))
		return
	}

	respondOAuthStart(c, authURL)
}

// LinuxDoOAuthCallback 处理 OAuth 回调：创建/登录用户，然后重定向到前端。
// GET /api/v1/auth/oauth/linuxdo/callback?code=...&state=...
func (h *AuthHandler) LinuxDoOAuthCallback(c *gin.Context) {
	cfg, cfgErr := h.getLinuxDoOAuthConfig(c.Request.Context())
	if cfgErr != nil {
		response.ErrorFrom(c, cfgErr)
		return
	}

	frontendCallback := strings.TrimSpace(cfg.FrontendRedirectURL)
	if frontendCallback == "" {
		frontendCallback = linuxDoOAuthDefaultFrontendCB
	}

	cb, cleanup, ok := h.prepareOAuthCallback(c, oauthCallbackSpec{
		Provider:           "linuxdo",
		FrontendCallback:   frontendCallback,
		CookiePath:         linuxDoOAuthCookiePath,
		StateCookieName:    linuxDoOAuthStateCookieName,
		RedirectCookieName: linuxDoOAuthRedirectCookie,
		IntentCookieName:   linuxDoOAuthIntentCookieName,
		VerifierCookieName: linuxDoOAuthVerifierCookie,
		ClearCookieNames: []string{
			linuxDoOAuthStateCookieName,
			linuxDoOAuthVerifierCookie,
			linuxDoOAuthRedirectCookie,
			linuxDoOAuthIntentCookieName,
			linuxDoOAuthBindUserCookieName,
		},
		ClearAffiliateCookie:  true,
		DefaultRedirectTo:     linuxDoOAuthDefaultRedirectTo,
		RequireBrowserSession: true,
		RequirePKCE:           cfg.UsePKCE,
	})
	if !ok {
		return
	}
	defer cleanup()

	redirectURI := strings.TrimSpace(cfg.RedirectURL)
	if redirectURI == "" {
		redirectOAuthError(c, frontendCallback, "config_error", "oauth redirect url not configured", "")
		return
	}

	tokenResp, err := linuxDoExchangeCode(c.Request.Context(), cfg, cb.Code, redirectURI, cb.CodeVerifier)
	if err != nil {
		logAndRedirectOAuthTokenExchangeError(c, "[LinuxDo OAuth]", frontendCallback, err)
		return
	}

	email, username, subject, displayName, avatarURL, err := linuxDoFetchUserInfo(c.Request.Context(), cfg, tokenResp)
	if err != nil {
		log.Printf("[LinuxDo OAuth] userinfo fetch failed: %v", err)
		redirectOAuthError(c, frontendCallback, "userinfo_failed", "failed to fetch user info", "")
		return
	}
	compatEmail := strings.TrimSpace(email)

	// 安全考虑：不要把第三方返回的 email 直接映射到本地账号（可能与本地邮箱用户冲突导致账号被接管）。
	// 统一使用基于 subject 的稳定合成邮箱来做账号绑定。
	if subject != "" {
		email = linuxDoSyntheticEmail(subject)
	}
	oauthCtx := h.applyCookieOAuthSubsiteContext(c)
	identityKey := service.PendingAuthIdentityKey{
		ProviderType:    "linuxdo",
		ProviderKey:     scopedOAuthProviderKey(oauthCtx, "linuxdo"),
		ProviderSubject: subject,
	}
	upstreamClaims := map[string]any{
		"email":                  email,
		"username":               username,
		"subject":                subject,
		"suggested_display_name": displayName,
		"suggested_avatar_url":   avatarURL,
	}
	if compatEmail != "" && !strings.EqualFold(strings.TrimSpace(compatEmail), strings.TrimSpace(email)) {
		upstreamClaims["compat_email"] = compatEmail
	}
	// 审计：只登记被尝试账号的邮箱指纹（LinuxDo 用合成邮箱，不落明文）。
	markAuthAuditEmail(c, email)
	if cb.Intent == oauthIntentBindCurrentUser {
		h.handleOAuthBindCurrentUserCallback(c, oauthBindCallbackSpec{
			BindUserCookieName: linuxDoOAuthBindUserCookieName,
			FrontendCallback:   frontendCallback,
			Identity:           identityKey,
			ResolvedEmail:      email,
			RedirectTo:         cb.RedirectTo,
			BrowserSessionKey:  cb.BrowserSessionKey,
			UpstreamClaims:     upstreamClaims,
		})
		return
	}

	existingIdentityUser, err := h.findOAuthIdentityUser(c.Request.Context(), identityKey)
	if err != nil {
		redirectOAuthError(c, frontendCallback, "session_error", infraerrors.Reason(err), infraerrors.Message(err))
		return
	}
	if existingIdentityUser != nil {
		h.handleExistingOAuthIdentityPendingLogin(c, oauthCtx, oauthExistingIdentityLoginSpec{
			FrontendCallback:  frontendCallback,
			Identity:          identityKey,
			ExistingUser:      existingIdentityUser,
			RedirectTo:        cb.RedirectTo,
			BrowserSessionKey: cb.BrowserSessionKey,
			UpstreamClaims:    upstreamClaims,
		})
		return
	}

	compatEmailUser, err := h.findThirdPartyCompatEmailUser(c.Request.Context(), compatEmail)
	if err != nil {
		redirectOAuthError(c, frontendCallback, "session_error", infraerrors.Reason(err), infraerrors.Message(err))
		return
	}
	emailVerificationRequired := h != nil && h.authService != nil && h.authService.IsEmailVerifyEnabled(oauthCtx)
	forceEmailOnSignup := h.isForceEmailOnThirdPartySignup(c.Request.Context())
	if compatEmailUser == nil && !emailVerificationRequired && !forceEmailOnSignup {
		if err := h.ensureBackendModeAllowsNewUserLogin(oauthCtx); err != nil {
			redirectOAuthError(c, frontendCallback, "session_error", infraerrors.Reason(err), infraerrors.Message(err))
			return
		}
		tokenPair, user, err := h.authService.LoginOrRegisterOAuthWithTokenPairAndPromoCode(
			service.WithRegistrationClientIP(oauthCtx, ip.GetTrustedClientIP(c)),
			email,
			username,
			"",
			readOAuthAffiliateCode(c),
			readOAuthPromoCode(c),
			"linuxdo",
		)
		if err == nil {
			if modeErr := h.ensureLoginPolicyAllowsUser(oauthCtx, user); modeErr != nil {
				if tokenPair != nil {
					_ = h.authService.RevokeRefreshToken(c.Request.Context(), tokenPair.RefreshToken)
				}
				redirectOAuthError(c, frontendCallback, "login_blocked", infraerrors.Reason(modeErr), infraerrors.Message(modeErr))
				return
			}
			subjectPlaintext, subjectHash, subjectPrefix := pendingSessionSubjectFields(identityKey.ProviderType, identityKey.ProviderSubject)
			if err := applyPendingOAuthBinding(
				c.Request.Context(),
				h.entClient(),
				h.authService,
				h.userService,
				&service.PendingAuthSession{
					Intent:                 oauthIntentLogin,
					ProviderType:           identityKey.ProviderType,
					ProviderKey:            identityKey.ProviderKey,
					ProviderSubject:        subjectPlaintext,
					ProviderSubjectHash:    subjectHash,
					ProviderSubjectPrefix:  subjectPrefix,
					ResolvedEmail:          email,
					UpstreamIdentityClaims: upstreamClaims,
				},
				nil,
				&user.ID,
				true,
				false,
			); err != nil {
				redirectOAuthError(c, frontendCallback, "session_error", "failed to bind oauth identity", "")
				return
			}
			h.authService.RecordSuccessfulLogin(c.Request.Context(), user.ID)
			markAuthAuditSuccess(c, user.ID, user.Email)
			clearOAuthPendingSessionCookie(c, cb.SecureCookie)
			clearOAuthPendingBrowserCookie(c, cb.SecureCookie)
			h.redirectEmailOAuthSession(c, "linuxdo", frontendCallback, cb.RedirectTo, tokenPair, user)
			return
		}
		if errors.Is(err, service.ErrLoginTOTPRequired) {
			if user == nil {
				redirectOAuthError(c, frontendCallback, "two_factor_unavailable", "two-factor verification is unavailable", "")
				return
			}
			h.redirectEmailOAuthPending2FAChallenge(c, user, "linuxdo", service.EmailOAuthIdentityInput{
				ProviderType:     identityKey.ProviderType,
				ProviderKey:      identityKey.ProviderKey,
				ProviderSubject:  identityKey.ProviderSubject,
				Email:            email,
				Username:         username,
				DisplayName:      displayName,
				AvatarURL:        avatarURL,
				UpstreamMetadata: upstreamClaims,
			}, frontendCallback, cb.RedirectTo)
			return
		}
		if !errors.Is(err, service.ErrOAuthInvitationRequired) {
			redirectOAuthError(c, frontendCallback, "session_error", infraerrors.Reason(err), infraerrors.Message(err))
			return
		}
	}
	if err := h.createThirdPartyOAuthChoicePendingSession(c, thirdPartyOAuthChoiceSpec{
		Identity:                        identityKey,
		SuggestedEmail:                  email,
		ResolvedEmail:                   email,
		RedirectTo:                      cb.RedirectTo,
		BrowserSessionKey:               cb.BrowserSessionKey,
		UpstreamClaims:                  upstreamClaims,
		CompatEmail:                     compatEmail,
		CompatEmailUser:                 compatEmailUser,
		EmailVerificationRequired:       emailVerificationRequired,
		ForceEmailOnSignup:              forceEmailOnSignup,
		RequireCreateAccountOnEmailRule: true,
	}); err != nil {
		redirectOAuthError(c, frontendCallback, "session_error", "failed to continue oauth login", "")
		return
	}
	markAuthAuditPending(c, "registration_choice")
	redirectToFrontendCallback(c, frontendCallback)
}

// CompleteLinuxDoOAuthRegistration completes a pending OAuth registration by validating
// the invitation code and creating the user account.
// POST /api/v1/auth/oauth/linuxdo/complete-registration
func (h *AuthHandler) CompleteLinuxDoOAuthRegistration(c *gin.Context) {
	h.completePendingOAuthRegistration(c, completePendingOAuthRegistrationSpec{
		Provider: "linuxdo",
	})
}

func (h *AuthHandler) getLinuxDoOAuthConfig(ctx context.Context) (config.LinuxDoConnectConfig, error) {
	if h != nil && h.settingSvc != nil {
		return h.settingSvc.GetLinuxDoConnectOAuthConfig(ctx)
	}
	if h == nil || h.cfg == nil {
		return config.LinuxDoConnectConfig{}, infraerrors.ServiceUnavailable("CONFIG_NOT_READY", "config not loaded")
	}
	if !h.cfg.LinuxDo.Enabled {
		return config.LinuxDoConnectConfig{}, infraerrors.NotFound("OAUTH_DISABLED", "oauth login is disabled")
	}
	return h.cfg.LinuxDo, nil
}

func linuxDoExchangeCode(
	ctx context.Context,
	cfg config.LinuxDoConnectConfig,
	code string,
	redirectURI string,
	codeVerifier string,
) (*linuxDoTokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("client_id", cfg.ClientID)
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	if strings.TrimSpace(codeVerifier) != "" {
		form.Set("code_verifier", codeVerifier)
	}

	var basicAuthUser, basicAuthPass string
	switch strings.ToLower(strings.TrimSpace(cfg.TokenAuthMethod)) {
	case "", "client_secret_post":
		form.Set("client_secret", cfg.ClientSecret)
	case "client_secret_basic":
		basicAuthUser = cfg.ClientID
		basicAuthPass = cfg.ClientSecret
	case "none":
	default:
		return nil, fmt.Errorf("unsupported token_auth_method: %s", cfg.TokenAuthMethod)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("build token request: %w", err)
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if basicAuthUser != "" || basicAuthPass != "" {
		httpReq.SetBasicAuth(basicAuthUser, basicAuthPass)
	}

	resp, err := service.NewOAuthNoRedirectOutboundHTTPClient(30 * time.Second).Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("request token: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	rawBody, err := readBoundedOAuthResponseBody(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read token response: %w", err)
	}
	body := strings.TrimSpace(string(rawBody))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		providerErr, providerDesc := parseOAuthProviderError(body)
		return nil, &oauthTokenExchangeError{
			StatusCode:          resp.StatusCode,
			ProviderError:       providerErr,
			ProviderDescription: providerDesc,
			Body:                body,
		}
	}

	tokenResp, ok := parseLinuxDoTokenResponse(body)
	if !ok || strings.TrimSpace(tokenResp.AccessToken) == "" {
		return nil, &oauthTokenExchangeError{
			StatusCode: resp.StatusCode,
			Body:       body,
		}
	}
	if strings.TrimSpace(tokenResp.TokenType) == "" {
		tokenResp.TokenType = "Bearer"
	}
	return tokenResp, nil
}

func linuxDoFetchUserInfo(
	ctx context.Context,
	cfg config.LinuxDoConnectConfig,
	token *linuxDoTokenResponse,
) (email string, username string, subject string, displayName string, avatarURL string, err error) {
	authorization, err := buildBearerAuthorization(token.TokenType, token.AccessToken)
	if err != nil {
		return "", "", "", "", "", fmt.Errorf("invalid token for userinfo request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.UserInfoURL, nil)
	if err != nil {
		return "", "", "", "", "", fmt.Errorf("build userinfo request: %w", err)
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", authorization)

	resp, err := service.NewOAuthSameOriginOutboundHTTPClient(30 * time.Second).Do(httpReq)
	if err != nil {
		return "", "", "", "", "", fmt.Errorf("request userinfo: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	rawBody, err := readBoundedOAuthResponseBody(resp.Body)
	if err != nil {
		return "", "", "", "", "", fmt.Errorf("read userinfo response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", "", "", "", fmt.Errorf("userinfo status=%d", resp.StatusCode)
	}

	return linuxDoParseUserInfo(string(rawBody), cfg)
}

func linuxDoParseUserInfo(body string, cfg config.LinuxDoConnectConfig) (email string, username string, subject string, displayName string, avatarURL string, err error) {
	email = firstNonEmpty(
		getGJSON(body, cfg.UserInfoEmailPath),
		getGJSON(body, "email"),
		getGJSON(body, "user.email"),
		getGJSON(body, "data.email"),
		getGJSON(body, "attributes.email"),
	)
	username = firstNonEmpty(
		getGJSON(body, cfg.UserInfoUsernamePath),
		getGJSON(body, "username"),
		getGJSON(body, "preferred_username"),
		getGJSON(body, "name"),
		getGJSON(body, "user.username"),
		getGJSON(body, "user.name"),
	)
	subject = firstNonEmpty(
		getGJSON(body, cfg.UserInfoIDPath),
		getGJSON(body, "sub"),
		getGJSON(body, "id"),
		getGJSON(body, "user_id"),
		getGJSON(body, "uid"),
		getGJSON(body, "user.id"),
	)

	displayName = firstNonEmpty(
		getGJSON(body, "name"),
		getGJSON(body, "nickname"),
		getGJSON(body, "display_name"),
		getGJSON(body, "user.name"),
		getGJSON(body, "user.username"),
		username,
	)
	avatarURL = firstNonEmpty(
		getGJSON(body, "avatar_url"),
		getGJSON(body, "avatar"),
		getGJSON(body, "picture"),
		getGJSON(body, "profile_image_url"),
		getGJSON(body, "user.avatar"),
		getGJSON(body, "user.avatar_url"),
	)

	subject = strings.TrimSpace(subject)
	if subject == "" {
		return "", "", "", "", "", errors.New("userinfo missing id field")
	}
	if !isSafeLinuxDoSubject(subject) {
		return "", "", "", "", "", errors.New("userinfo returned invalid id field")
	}

	email = strings.TrimSpace(email)
	if email == "" {
		// LinuxDo Connect 的 userinfo 可能不提供 email。为兼容现有用户模型（email 必填且唯一），使用稳定的合成邮箱。
		email = linuxDoSyntheticEmail(subject)
	}

	username = strings.TrimSpace(username)
	if username == "" {
		username = "linuxdo_" + subject
	}
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = username
	}
	avatarURL = strings.TrimSpace(avatarURL)

	return email, username, subject, displayName, avatarURL, nil
}

func buildLinuxDoAuthorizeURL(cfg config.LinuxDoConnectConfig, state string, codeChallenge string, redirectURI string) (string, error) {
	u, err := url.Parse(cfg.AuthorizeURL)
	if err != nil {
		return "", fmt.Errorf("parse authorize_url: %w", err)
	}

	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", cfg.ClientID)
	q.Set("redirect_uri", redirectURI)
	if strings.TrimSpace(cfg.Scopes) != "" {
		q.Set("scope", cfg.Scopes)
	}
	q.Set("state", state)
	if strings.TrimSpace(codeChallenge) != "" {
		q.Set("code_challenge", codeChallenge)
		q.Set("code_challenge_method", "S256")
	}

	u.RawQuery = q.Encode()
	return u.String(), nil
}

func redirectOAuthError(c *gin.Context, frontendCallback string, code string, message string, description string) {
	// 审计：OAuth 回调失败（错误码即失败原因分类来源；message/description 不入审计）。
	markAuthAuditFailure(c, code)
	fragment := url.Values{}
	fragment.Set("error", truncateFragmentValue(code))
	if strings.TrimSpace(message) != "" {
		fragment.Set("error_message", truncateFragmentValue(message))
	}
	if strings.TrimSpace(description) != "" {
		fragment.Set("error_description", truncateFragmentValue(description))
	}
	redirectWithFragment(c, frontendCallback, fragment)
}

func redirectWithFragment(c *gin.Context, frontendCallback string, fragment url.Values) {
	u, err := url.Parse(frontendCallback)
	if err != nil {
		// 兜底：尽力跳转到默认页面，避免卡死在回调页。
		c.Redirect(http.StatusFound, linuxDoOAuthDefaultRedirectTo)
		return
	}
	if u.Scheme != "" && !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		c.Redirect(http.StatusFound, linuxDoOAuthDefaultRedirectTo)
		return
	}
	u.Fragment = fragment.Encode()
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
	c.Redirect(http.StatusFound, u.String())
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v != "" {
			return v
		}
	}
	return ""
}

func parseOAuthProviderError(body string) (providerErr string, providerDesc string) {
	body = strings.TrimSpace(body)
	if body == "" {
		return "", ""
	}

	providerErr = firstNonEmpty(
		getGJSON(body, "error"),
		getGJSON(body, "code"),
		getGJSON(body, "error.code"),
	)
	providerDesc = firstNonEmpty(
		getGJSON(body, "error_description"),
		getGJSON(body, "error.message"),
		getGJSON(body, "message"),
		getGJSON(body, "detail"),
	)

	if providerErr != "" || providerDesc != "" {
		return providerErr, providerDesc
	}

	values, err := url.ParseQuery(body)
	if err != nil {
		return "", ""
	}
	providerErr = firstNonEmpty(values.Get("error"), values.Get("code"))
	providerDesc = firstNonEmpty(values.Get("error_description"), values.Get("error_message"), values.Get("message"))
	return providerErr, providerDesc
}

func parseLinuxDoTokenResponse(body string) (*linuxDoTokenResponse, bool) {
	body = strings.TrimSpace(body)
	if body == "" {
		return nil, false
	}

	accessToken := strings.TrimSpace(getGJSON(body, "access_token"))
	if accessToken != "" {
		tokenType := strings.TrimSpace(getGJSON(body, "token_type"))
		refreshToken := strings.TrimSpace(getGJSON(body, "refresh_token"))
		scope := strings.TrimSpace(getGJSON(body, "scope"))
		expiresIn := gjson.Get(body, "expires_in").Int()
		return &linuxDoTokenResponse{
			AccessToken:  accessToken,
			TokenType:    tokenType,
			ExpiresIn:    expiresIn,
			RefreshToken: refreshToken,
			Scope:        scope,
		}, true
	}

	values, err := url.ParseQuery(body)
	if err != nil {
		return nil, false
	}
	accessToken = strings.TrimSpace(values.Get("access_token"))
	if accessToken == "" {
		return nil, false
	}
	expiresIn := int64(0)
	if raw := strings.TrimSpace(values.Get("expires_in")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil {
			expiresIn = v
		}
	}
	return &linuxDoTokenResponse{
		AccessToken:  accessToken,
		TokenType:    strings.TrimSpace(values.Get("token_type")),
		ExpiresIn:    expiresIn,
		RefreshToken: strings.TrimSpace(values.Get("refresh_token")),
		Scope:        strings.TrimSpace(values.Get("scope")),
	}, true
}

func getGJSON(body string, path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	res := gjson.Get(body, path)
	if !res.Exists() {
		return ""
	}
	return res.String()
}

func truncateLogValue(value string, maxLen int) string {
	value = strings.TrimSpace(value)
	if value == "" || maxLen <= 0 {
		return ""
	}
	if len(value) <= maxLen {
		return value
	}
	value = value[:maxLen]
	for !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}

func singleLine(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	return strings.Join(strings.Fields(value), " ")
}

func hasUnsafeRedirectControlOrBackslash(value string) bool {
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if ch < 0x20 || ch == 0x7f || ch == '\\' {
			return true
		}
	}
	return false
}

func sanitizeFrontendRedirectPath(path string) string {
	// Check raw input BEFORE TrimSpace so leading/trailing control chars (\r, \n, \t)
	// or backslashes are rejected rather than silently stripped.
	if hasUnsafeRedirectControlOrBackslash(path) {
		return ""
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if len(path) > linuxDoOAuthMaxRedirectLen {
		return ""
	}
	// 只允许同源相对路径（避免开放重定向、反斜杠及控制字符/制表符规范化绕过）。
	if !strings.HasPrefix(path, "/") {
		return ""
	}
	if strings.HasPrefix(path, "//") {
		return ""
	}
	if strings.Contains(path, "://") {
		return ""
	}
	return path
}

func (h *AuthHandler) isRequestHTTPS(c *gin.Context) bool {
	var cfg *config.Config
	if h != nil {
		cfg = h.cfg
	}
	return isRequestHTTPSWithConfig(c, cfg)
}

func isRequestHTTPSWithConfig(c *gin.Context, cfg *config.Config) bool {
	if c == nil || c.Request == nil {
		return false
	}
	if cfg != nil {
		return ip.IsRequestHTTPS(c, cfg.Server.TrustedProxies, cfg.Server.TrustedProxiesConfigured)
	}
	return ip.IsContextHTTPS(c)
}

func encodeCookieValue(value string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(value))
}

func decodeCookieValue(value string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func readCookieDecoded(c *gin.Context, name string) (string, error) {
	ck, err := c.Request.Cookie(name)
	if err != nil {
		return "", err
	}
	return decodeCookieValue(ck.Value)
}

func clearOAuthBindAccessTokenCookie(c *gin.Context, secure bool) {
	clearOAuthScopedCookie(c, oauthBindAccessTokenCookiePath, oauthBindAccessTokenCookieName, secure)
}

func setOAuthBindAccessTokenCookie(c *gin.Context, token string, secure bool) {
	setOAuthScopedCookie(c, oauthBindAccessTokenCookiePath, oauthBindAccessTokenCookieName, url.QueryEscape(strings.TrimSpace(token)), linuxDoOAuthCookieMaxAgeSec, secure)
}

func truncateFragmentValue(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if len(value) > linuxDoOAuthMaxFragmentValueLen {
		value = value[:linuxDoOAuthMaxFragmentValueLen]
		for !utf8.ValidString(value) {
			value = value[:len(value)-1]
		}
	}
	return value
}

func buildBearerAuthorization(tokenType, accessToken string) (string, error) {
	tokenType = strings.TrimSpace(tokenType)
	if tokenType == "" {
		tokenType = "Bearer"
	}
	if !strings.EqualFold(tokenType, "Bearer") {
		return "", fmt.Errorf("unsupported token_type: %s", tokenType)
	}

	accessToken = strings.TrimSpace(accessToken)
	if accessToken == "" {
		return "", errors.New("missing access_token")
	}
	if strings.ContainsAny(accessToken, " \t\r\n") {
		return "", errors.New("access_token contains whitespace")
	}
	return "Bearer " + accessToken, nil
}

func isSafeLinuxDoSubject(subject string) bool {
	subject = strings.TrimSpace(subject)
	if subject == "" || len(subject) > linuxDoOAuthMaxSubjectLen {
		return false
	}
	for _, r := range subject {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r == '_' || r == '-':
		default:
			return false
		}
	}
	return true
}

func linuxDoSyntheticEmail(subject string) string {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return ""
	}
	return "linuxdo-" + subject + service.LinuxDoConnectSyntheticEmailDomain
}

func normalizeOAuthIntent(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", oauthIntentLogin:
		return oauthIntentLogin
	case "bind", oauthIntentBindCurrentUser:
		return oauthIntentBindCurrentUser
	default:
		return oauthIntentLogin
	}
}

type oauthBindTargetMeta struct {
	UserID          int64
	TokenIssuedAt   int64
	TokenVersion    int64
	HasTokenVersion bool
}

func (h *AuthHandler) checkOAuthBindStepUp(c *gin.Context, user *service.User, sessionKey string) error {
	if user == nil {
		return infraerrors.Unauthorized("UNAUTHORIZED", "authentication required")
	}
	if h == nil || h.totpService == nil {
		return service.ErrTwoFactorPolicyUnavailable
	}
	factors, err := h.totpService.RequiredFactorsForUser(c.Request.Context(), user)
	if err != nil {
		return service.ErrTwoFactorPolicyUnavailable
	}
	if len(factors) == 0 {
		return nil
	}

	verified := make([]service.Factor, 0, len(factors))
	for _, factor := range factors {
		if sessionKey != "" {
			granted, grantErr := h.totpService.HasStepUpGrant(c.Request.Context(), user.ID, sessionKey, factor)
			if grantErr != nil {
				return service.ErrTwoFactorPolicyUnavailable
			}
			if granted {
				verified = append(verified, factor)
				continue
			}
		}
		if consumeTwoFactorGrant(c, h.totpService, user.ID, factor) != nil {
			verified = append(verified, factor)
		}
	}
	satisfied := service.StepUpSatisfiedFactors(factors, verified)
	if len(satisfied) > 0 {
		servermiddleware.SetAuditExtra(c, map[string]any{
			"two_factor_satisfied_factors": strings.Join(service.FactorStrings(satisfied), ","),
		})
		return nil
	}
	return infraerrors.Forbidden("STEP_UP_REQUIRED", "This operation requires recent two-factor verification").
		WithMetadata(service.StepUpChallengeMetadata(factors))
}

func (h *AuthHandler) buildOAuthBindUserCookieFromContext(c *gin.Context) (string, error) {
	meta, err := h.resolveOAuthBindTarget(c)
	if err != nil || meta == nil || meta.UserID <= 0 {
		var appErr *infraerrors.ApplicationError
		if errors.As(err, &appErr) && appErr != nil {
			return "", appErr
		}
		return "", infraerrors.Unauthorized("UNAUTHORIZED", "authentication required")
	}
	return buildOAuthBindUserCookieValueWithMeta(*meta, h.oauthBindCookieSecret())
}

func (h *AuthHandler) PrepareOAuthBindAccessTokenCookie(c *gin.Context) {
	const bearerPrefix = "Bearer "

	authHeader := strings.TrimSpace(c.GetHeader("Authorization"))
	if !strings.HasPrefix(strings.ToLower(authHeader), strings.ToLower(bearerPrefix)) {
		response.ErrorFrom(c, infraerrors.Unauthorized("UNAUTHORIZED", "authentication required"))
		return
	}

	token := strings.TrimSpace(authHeader[len(bearerPrefix):])
	if token == "" {
		response.ErrorFrom(c, infraerrors.Unauthorized("UNAUTHORIZED", "authentication required"))
		return
	}

	if subject, ok := servermiddleware.GetAuthSubjectFromContext(c); ok && subject.UserID > 0 {
		if h == nil || h.userService == nil || h.totpService == nil {
			response.ErrorFrom(c, service.ErrTwoFactorPolicyUnavailable)
			return
		}
		user, err := h.userService.GetByID(c.Request.Context(), subject.UserID)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		if err := ensureLoginUserActive(user); err != nil {
			response.ErrorFrom(c, err)
			return
		}
		if err := h.ensureLoginPolicyAllowsUser(c.Request.Context(), user); err != nil {
			response.ErrorFrom(c, err)
			return
		}
		if err := h.checkOAuthBindStepUp(c, user, servermiddleware.StepUpSessionKey(c, subject.UserID)); err != nil {
			response.ErrorFrom(c, err)
			return
		}
	}

	setOAuthBindAccessTokenCookie(c, token, h.isRequestHTTPS(c))
	c.Status(http.StatusNoContent)
	c.Writer.WriteHeaderNow()
}

func (h *AuthHandler) resolveOAuthBindTarget(c *gin.Context) (*oauthBindTargetMeta, error) {
	if subject, ok := servermiddleware.GetAuthSubjectFromContext(c); ok && subject.UserID > 0 {
		if h != nil && h.userService != nil {
			user, err := h.userService.GetByID(c.Request.Context(), subject.UserID)
			if err != nil {
				return nil, err
			}
			if err := ensureLoginUserActive(user); err != nil {
				return nil, err
			}
			if err := h.ensureLoginPolicyAllowsUser(c.Request.Context(), user); err != nil {
				return nil, err
			}
			if err := h.checkOAuthBindStepUp(c, user, servermiddleware.StepUpSessionKey(c, subject.UserID)); err != nil {
				return nil, err
			}
			return &oauthBindTargetMeta{
				UserID:          user.ID,
				TokenIssuedAt:   time.Now().Unix(),
				TokenVersion:    user.TokenVersion,
				HasTokenVersion: true,
			}, nil
		}
		return &oauthBindTargetMeta{UserID: subject.UserID}, nil
	}
	if h == nil || h.authService == nil || h.userService == nil {
		return nil, service.ErrInvalidToken
	}

	ck, err := c.Request.Cookie(oauthBindAccessTokenCookieName)
	clearOAuthBindAccessTokenCookie(c, h.isRequestHTTPS(c))
	if err != nil {
		return nil, err
	}

	tokenString, err := url.QueryUnescape(strings.TrimSpace(ck.Value))
	if err != nil {
		return nil, err
	}
	if tokenString == "" {
		return nil, service.ErrInvalidToken
	}

	claims, err := h.authService.ValidateToken(tokenString)
	if err != nil {
		return nil, err
	}
	user, err := h.userService.GetByID(c.Request.Context(), claims.UserID)
	if err != nil {
		return nil, err
	}
	if user == nil || !user.IsActive() || claims.TokenVersion != user.TokenVersion {
		return nil, service.ErrInvalidToken
	}
	// 与 jwt_auth.go / admin_auth.go 对齐：缺省、零值或非正 iat 一律 fail-closed 拒绝，
	// 防止绕过 revoke-all-sessions / logout 吊销检查或触发 pending flow 回退到 session.CreatedAt。
	if claims.IssuedAt == nil || claims.IssuedAt.Time.IsZero() || claims.IssuedAt.Time.Unix() <= 0 {
		return nil, service.ErrInvalidToken
	}
	if h.authService.IsAccessTokenRevoked(c.Request.Context(), user.ID, claims.IssuedAt.Time) {
		return nil, infraerrors.Unauthorized("TOKEN_REVOKED", "Token has been revoked")
	}
	if err := h.ensureLoginPolicyAllowsUser(c.Request.Context(), user); err != nil {
		return nil, err
	}
	// 与 jwt_auth.go 对齐：开启会话绑定时校验 IP/UA 指纹，防止跨端重放偷来的 access token 绑定第三方身份。
	if h.settingSvc != nil && h.settingSvc.IsSessionBindingEnabled(c.Request.Context()) &&
		claims.BindingHash != "" && claims.BindingVersion > 0 {
		binding := service.SessionBindingFromContext(c.Request.Context())
		if binding == nil {
			binding = &service.SessionBinding{
				IP:        ip.GetTrustedClientIP(c),
				UserAgent: strings.TrimSpace(c.Request.UserAgent()),
			}
		}
		match := h.settingSvc.SessionBindingMatch(binding, claims.BindingHash, claims.BindingCoarse)
		if match == service.BindingMismatch {
			revoke := h.settingSvc.SessionBindingRevokesOnMismatch()
			if revoke {
				_ = h.authService.RevokeSessionFamily(c.Request.Context(), claims.SessionID)
			}
			h.authService.NoteAccessBindingMismatch(claims.UserID, revoke)
			return nil, infraerrors.Unauthorized("SESSION_BINDING_MISMATCH", "Session network fingerprint changed, please login again")
		}
		if match == service.BindingMatchedAcrossIPFamily {
			h.authService.NoteAccessIPFamilySwitch()
		}
	}

	sessionKey := strings.TrimSpace(claims.SessionID)
	if sessionKey == "" {
		sessionKey = fmt.Sprintf("u%d", user.ID)
	}
	if err := h.checkOAuthBindStepUp(c, user, sessionKey); err != nil {
		return nil, err
	}

	return &oauthBindTargetMeta{
		UserID:          user.ID,
		TokenIssuedAt:   claims.IssuedAt.Unix(),
		TokenVersion:    user.TokenVersion,
		HasTokenVersion: true,
	}, nil
}

func (h *AuthHandler) readOAuthBindUserMetaFromCookie(c *gin.Context, cookieName string) (oauthBindTargetMeta, error) {
	value, err := readCookieDecoded(c, cookieName)
	if err != nil {
		return oauthBindTargetMeta{}, err
	}
	return parseOAuthBindUserCookieMeta(value, h.oauthBindCookieSecret())
}

func (h *AuthHandler) oauthBindCookieSecret() string {
	if h == nil || h.cfg == nil {
		return ""
	}
	return strings.TrimSpace(h.cfg.JWT.Secret)
}

func buildOAuthBindUserCookieValue(userID int64, secret string) (string, error) {
	return buildOAuthBindUserCookieValueWithMeta(oauthBindTargetMeta{UserID: userID}, secret)
}

func buildOAuthBindUserCookieValueWithMeta(meta oauthBindTargetMeta, secret string) (string, error) {
	secret = strings.TrimSpace(secret)
	if meta.UserID <= 0 || secret == "" {
		return "", errors.New("invalid oauth bind cookie input")
	}
	payload := strconv.FormatInt(meta.UserID, 10)
	if meta.HasTokenVersion || meta.TokenIssuedAt > 0 {
		payload = fmt.Sprintf("%d:%d:%d", meta.UserID, meta.TokenIssuedAt, meta.TokenVersion)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	signature := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + signature, nil
}

func parseOAuthBindUserCookieValue(value string, secret string) (int64, error) {
	meta, err := parseOAuthBindUserCookieMeta(value, secret)
	if err != nil {
		return 0, err
	}
	return meta.UserID, nil
}

func parseOAuthBindUserCookieMeta(value string, secret string) (oauthBindTargetMeta, error) {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return oauthBindTargetMeta{}, errors.New("missing oauth bind cookie secret")
	}
	payload, signature, ok := strings.Cut(strings.TrimSpace(value), ".")
	if !ok || payload == "" || signature == "" {
		return oauthBindTargetMeta{}, errors.New("invalid oauth bind cookie")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	expectedSignature := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(signature), []byte(expectedSignature)) {
		return oauthBindTargetMeta{}, errors.New("invalid oauth bind cookie signature")
	}
	parts := strings.Split(payload, ":")
	switch len(parts) {
	case 1:
		userID, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || userID <= 0 {
			return oauthBindTargetMeta{}, errors.New("invalid oauth bind cookie user")
		}
		return oauthBindTargetMeta{UserID: userID}, nil
	case 3:
		userID, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || userID <= 0 {
			return oauthBindTargetMeta{}, errors.New("invalid oauth bind cookie user")
		}
		iat, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || iat < 0 {
			return oauthBindTargetMeta{}, errors.New("invalid oauth bind cookie iat")
		}
		ver, err := strconv.ParseInt(parts[2], 10, 64)
		if err != nil || ver < 0 {
			return oauthBindTargetMeta{}, errors.New("invalid oauth bind cookie token version")
		}
		return oauthBindTargetMeta{
			UserID:          userID,
			TokenIssuedAt:   iat,
			TokenVersion:    ver,
			HasTokenVersion: true,
		}, nil
	default:
		return oauthBindTargetMeta{}, errors.New("invalid oauth bind cookie payload")
	}
}
