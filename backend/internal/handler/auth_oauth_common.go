package handler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"strings"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/oauth"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func setOAuthScopedCookie(c *gin.Context, path, name, value string, maxAgeSec int, secure bool) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     path,
		MaxAge:   maxAgeSec,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func clearOAuthScopedCookie(c *gin.Context, path, name string, secure bool) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     path,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func sanitizeOAuthRedirectOrDefault(raw, fallback string) string {
	redirectTo := sanitizeFrontendRedirectPath(raw)
	if redirectTo == "" {
		return fallback
	}
	return redirectTo
}

type oauthTokenExchangeError struct {
	StatusCode          int
	ProviderError       string
	ProviderDescription string
	Body                string
}

func (e *oauthTokenExchangeError) Error() string {
	if e == nil {
		return ""
	}
	parts := []string{fmt.Sprintf("token exchange status=%d", e.StatusCode)}
	if strings.TrimSpace(e.ProviderError) != "" {
		parts = append(parts, "error="+strings.TrimSpace(e.ProviderError))
	}
	if strings.TrimSpace(e.ProviderDescription) != "" {
		parts = append(parts, "error_description="+strings.TrimSpace(e.ProviderDescription))
	}
	return strings.Join(parts, " ")
}

func logAndRedirectOAuthTokenExchangeError(c *gin.Context, logPrefix, frontendCallback string, err error) {
	description := ""
	var exchangeErr *oauthTokenExchangeError
	if errors.As(err, &exchangeErr) && exchangeErr != nil {
		log.Printf(
			"%s token exchange failed: status=%d provider_error=%q provider_description=%q body=%s",
			logPrefix,
			exchangeErr.StatusCode,
			exchangeErr.ProviderError,
			exchangeErr.ProviderDescription,
			truncateLogValue(exchangeErr.Body, 2048),
		)
		description = exchangeErr.Error()
	} else {
		log.Printf("%s token exchange failed: %v", logPrefix, err)
		description = err.Error()
	}
	redirectOAuthError(c, frontendCallback, "token_exchange_failed", "failed to exchange oauth code", singleLine(description))
}

type oauthCookieKV struct {
	Name  string
	Value string // empty value clears the cookie
}

type oauthStartSpec struct {
	Provider           string
	CookiePath         string
	CookieMaxAgeSec    int
	StateCookieName    string
	RedirectCookieName string
	IntentCookieName   string
	BindUserCookieName string
	VerifierCookieName string
	NonceCookieName    string
	DefaultRedirectTo  string
	NormalizeIntent    func(string) string
	UsePendingBrowser  bool
	CaptureAffiliate   bool
	UsePKCE            bool
	UseNonce           bool
	ExtraCookies       []oauthCookieKV
}

type oauthStartPrepared struct {
	State         string
	RedirectTo    string
	Intent        string
	CodeChallenge string
	Nonce         string
	SecureCookie  bool
}

func (h *AuthHandler) prepareOAuthStart(c *gin.Context, spec oauthStartSpec) (*oauthStartPrepared, bool) {
	state, err := oauth.GenerateState()
	if err != nil {
		response.ErrorFrom(c, infraerrors.InternalServer("OAUTH_STATE_GEN_FAILED", "failed to generate oauth state").WithCause(err))
		return nil, false
	}

	redirectTo := sanitizeOAuthRedirectOrDefault(c.Query("redirect"), spec.DefaultRedirectTo)

	var browserSessionKey string
	if spec.UsePendingBrowser {
		browserSessionKey, err = generateOAuthPendingBrowserSession()
		if err != nil {
			response.ErrorFrom(c, infraerrors.InternalServer("OAUTH_BROWSER_SESSION_GEN_FAILED", "failed to generate oauth browser session").WithCause(err))
			return nil, false
		}
	}

	normalizeIntent := spec.NormalizeIntent
	if normalizeIntent == nil {
		normalizeIntent = normalizeOAuthIntent
	}
	intent := normalizeIntent(c.Query("intent"))

	secureCookie := h.isRequestHTTPS(c)
	subsiteTenant, ok := h.captureOAuthSubsiteOriginTenantForProvider(c, spec.Provider, secureCookie)
	if !ok {
		return nil, false
	}

	setOAuthScopedCookie(
		c,
		spec.CookiePath,
		spec.StateCookieName,
		encodeCookieValue(buildBoundOAuthStateCookieValue(spec.Provider, state, subsiteTenant, h.oauthBindCookieSecret())),
		spec.CookieMaxAgeSec,
		secureCookie,
	)
	setOAuthScopedCookie(c, spec.CookiePath, spec.RedirectCookieName, encodeCookieValue(redirectTo), spec.CookieMaxAgeSec, secureCookie)
	setOAuthScopedCookie(c, spec.CookiePath, spec.IntentCookieName, encodeCookieValue(intent), spec.CookieMaxAgeSec, secureCookie)
	for _, extra := range spec.ExtraCookies {
		if extra.Value == "" {
			clearOAuthScopedCookie(c, spec.CookiePath, extra.Name, secureCookie)
		} else {
			setOAuthScopedCookie(c, spec.CookiePath, extra.Name, encodeCookieValue(extra.Value), spec.CookieMaxAgeSec, secureCookie)
		}
	}
	captureOAuthPromoCode(c, secureCookie)
	if spec.CaptureAffiliate {
		captureOAuthAffiliateCode(c, secureCookie)
	}
	if spec.UsePendingBrowser {
		setOAuthPendingBrowserCookie(c, browserSessionKey, secureCookie)
		clearOAuthPendingSessionCookie(c, secureCookie)
	}
	if intent == oauthIntentBindCurrentUser {
		bindCookieValue, bindErr := h.buildOAuthBindUserCookieFromContext(c)
		if bindErr != nil {
			response.ErrorFrom(c, bindErr)
			return nil, false
		}
		setOAuthScopedCookie(c, spec.CookiePath, spec.BindUserCookieName, encodeCookieValue(bindCookieValue), spec.CookieMaxAgeSec, secureCookie)
	} else {
		clearOAuthScopedCookie(c, spec.CookiePath, spec.BindUserCookieName, secureCookie)
	}

	codeChallenge := ""
	if spec.UsePKCE {
		verifier, genErr := oauth.GenerateCodeVerifier()
		if genErr != nil {
			response.ErrorFrom(c, infraerrors.InternalServer("OAUTH_PKCE_GEN_FAILED", "failed to generate pkce verifier").WithCause(genErr))
			return nil, false
		}
		codeChallenge = oauth.GenerateCodeChallenge(verifier)
		setOAuthScopedCookie(c, spec.CookiePath, spec.VerifierCookieName, encodeCookieValue(verifier), spec.CookieMaxAgeSec, secureCookie)
	}

	nonce := ""
	if spec.UseNonce {
		nonce, err = oauth.GenerateState()
		if err != nil {
			response.ErrorFrom(c, infraerrors.InternalServer("OAUTH_NONCE_GEN_FAILED", "failed to generate oauth nonce").WithCause(err))
			return nil, false
		}
		setOAuthScopedCookie(c, spec.CookiePath, spec.NonceCookieName, encodeCookieValue(nonce), spec.CookieMaxAgeSec, secureCookie)
	}

	return &oauthStartPrepared{
		State:         state,
		RedirectTo:    redirectTo,
		Intent:        intent,
		CodeChallenge: codeChallenge,
		Nonce:         nonce,
		SecureCookie:  secureCookie,
	}, true
}

type oauthCallbackSpec struct {
	Provider              string
	FrontendCallback      string
	CookiePath            string
	StateCookieName       string
	RedirectCookieName    string
	IntentCookieName      string
	ProviderCookieName    string
	VerifierCookieName    string
	NonceCookieName       string
	ClearCookieNames      []string
	ClearAffiliateCookie  bool
	DefaultRedirectTo     string
	RequireBrowserSession bool
	MissingBrowserMsg     string
	InvalidStateCode      string
	InvalidStateMsg       string
	NormalizeIntent       func(string) string
	RequirePKCE           bool
	RequireNonce          bool
}

type oauthCallbackPrelude struct {
	Code              string
	State             string
	RedirectTo        string
	BrowserSessionKey string
	Intent            string
	CodeVerifier      string
	ExpectedNonce     string
	SecureCookie      bool
}

func (h *AuthHandler) prepareOAuthCallback(c *gin.Context, spec oauthCallbackSpec) (*oauthCallbackPrelude, func(), bool) {
	if providerErr := strings.TrimSpace(c.Query("error")); providerErr != "" {
		redirectOAuthError(c, spec.FrontendCallback, "provider_error", providerErr, c.Query("error_description"))
		return nil, nil, false
	}

	code := strings.TrimSpace(c.Query("code"))
	state := strings.TrimSpace(c.Query("state"))
	if code == "" || state == "" {
		redirectOAuthError(c, spec.FrontendCallback, "missing_params", "missing code/state", "")
		return nil, nil, false
	}

	secureCookie := h.isRequestHTTPS(c)
	cleanup := func() {
		for _, name := range spec.ClearCookieNames {
			clearOAuthScopedCookie(c, spec.CookiePath, name, secureCookie)
		}
		clearOAuthPromoCodeCookie(c, secureCookie)
		if spec.ClearAffiliateCookie {
			clearOAuthAffiliateCodeCookie(c, secureCookie)
		}
		clearOAuthSubsiteOriginCookie(c, secureCookie)
	}

	if spec.ProviderCookieName != "" {
		expectedProvider, _ := readCookieDecoded(c, spec.ProviderCookieName)
		if !strings.EqualFold(strings.TrimSpace(expectedProvider), spec.Provider) {
			cleanup()
			redirectOAuthError(c, spec.FrontendCallback, "invalid_state", "invalid oauth provider", "")
			return nil, nil, false
		}
	}

	invalidStateCode := spec.InvalidStateCode
	if invalidStateCode == "" {
		invalidStateCode = "invalid_state"
	}
	invalidStateMsg := spec.InvalidStateMsg
	if invalidStateMsg == "" {
		invalidStateMsg = "invalid oauth state"
	}

	expectedStateRaw, err := readCookieDecoded(c, spec.StateCookieName)
	if err != nil || !h.verifyAndBindOAuthCallbackState(c, spec.Provider, expectedStateRaw, state, spec.FrontendCallback, invalidStateCode, invalidStateMsg) {
		cleanup()
		if err != nil {
			redirectOAuthError(c, spec.FrontendCallback, invalidStateCode, invalidStateMsg, "")
		}
		return nil, nil, false
	}

	redirectTo, _ := readCookieDecoded(c, spec.RedirectCookieName)
	redirectTo = sanitizeOAuthRedirectOrDefault(redirectTo, spec.DefaultRedirectTo)

	var browserSessionKey string
	if spec.RequireBrowserSession {
		browserSessionKey, _ = readOAuthPendingBrowserCookie(c)
		if strings.TrimSpace(browserSessionKey) == "" {
			cleanup()
			missingBrowserMsg := spec.MissingBrowserMsg
			if missingBrowserMsg == "" {
				missingBrowserMsg = "missing oauth browser session"
			}
			redirectOAuthError(c, spec.FrontendCallback, "missing_browser_session", missingBrowserMsg, "")
			return nil, nil, false
		}
	}

	intent, _ := readCookieDecoded(c, spec.IntentCookieName)
	if spec.NormalizeIntent != nil {
		intent = spec.NormalizeIntent(intent)
	} else {
		intent = normalizeOAuthIntent(intent)
	}

	codeVerifier := ""
	if spec.RequirePKCE {
		codeVerifier, _ = readCookieDecoded(c, spec.VerifierCookieName)
		if codeVerifier == "" {
			cleanup()
			redirectOAuthError(c, spec.FrontendCallback, "missing_verifier", "missing pkce verifier", "")
			return nil, nil, false
		}
	}

	expectedNonce := ""
	if spec.RequireNonce {
		expectedNonce, _ = readCookieDecoded(c, spec.NonceCookieName)
		if expectedNonce == "" {
			cleanup()
			redirectOAuthError(c, spec.FrontendCallback, "missing_nonce", "missing oauth nonce", "")
			return nil, nil, false
		}
	}

	return &oauthCallbackPrelude{
		Code:              code,
		State:             state,
		RedirectTo:        redirectTo,
		BrowserSessionKey: browserSessionKey,
		Intent:            intent,
		CodeVerifier:      codeVerifier,
		ExpectedNonce:     expectedNonce,
		SecureCookie:      secureCookie,
	}, cleanup, true
}

type oauthBindCallbackSpec struct {
	BindUserCookieName string
	FrontendCallback   string
	Identity           service.PendingAuthIdentityKey
	ResolvedEmail      string
	RedirectTo         string
	BrowserSessionKey  string
	UpstreamClaims     map[string]any
	InvalidBindMsg     string
	UseErrDetail       bool
	AfterCreated       func()
}

func (h *AuthHandler) handleOAuthBindCurrentUserCallback(c *gin.Context, spec oauthBindCallbackSpec) {
	bindMeta, err := h.readOAuthBindUserMetaFromCookie(c, spec.BindUserCookieName)
	if err != nil {
		msg := spec.InvalidBindMsg
		if msg == "" {
			msg = "invalid oauth bind target"
		}
		redirectOAuthError(c, spec.FrontendCallback, "invalid_state", msg, "")
		return
	}
	targetUserID := bindMeta.UserID
	if err := h.createOAuthPendingSession(c, oauthPendingSessionPayload{
		Intent:                 oauthIntentBindCurrentUser,
		Identity:               spec.Identity,
		TargetUserID:           &targetUserID,
		BindTokenIssuedAt:      bindMeta.TokenIssuedAt,
		BindTokenVersion:       bindMeta.TokenVersion,
		HasBindTokenVersion:    bindMeta.HasTokenVersion,
		ResolvedEmail:          spec.ResolvedEmail,
		RedirectTo:             spec.RedirectTo,
		BrowserSessionKey:      spec.BrowserSessionKey,
		UpstreamIdentityClaims: spec.UpstreamClaims,
		CompletionResponse: map[string]any{
			"redirect": spec.RedirectTo,
		},
	}); err != nil {
		if spec.UseErrDetail {
			redirectOAuthError(c, spec.FrontendCallback, "session_error", infraerrors.Reason(err), infraerrors.Message(err))
		} else {
			redirectOAuthError(c, spec.FrontendCallback, "session_error", "failed to continue oauth bind", "")
		}
		return
	}
	if spec.AfterCreated != nil {
		spec.AfterCreated()
	}
	redirectToFrontendCallback(c, spec.FrontendCallback)
}

type oauthExistingIdentityLoginSpec struct {
	FrontendCallback           string
	Intent                     string
	Identity                   service.PendingAuthIdentityKey
	ExistingUser               *service.User
	RedirectTo                 string
	BrowserSessionKey          string
	UpstreamClaims             map[string]any
	UseErrDetail               bool
	DeferPostLoginSyncAfter2FA bool
}

func (h *AuthHandler) handleExistingOAuthIdentityPendingLogin(c *gin.Context, oauthCtx context.Context, spec oauthExistingIdentityLoginSpec) {
	user := spec.ExistingUser
	if err := h.ensureLoginPolicyAllowsUser(oauthCtx, &service.User{
		ID:        user.ID,
		Email:     user.Email,
		Role:      user.Role,
		Status:    user.Status,
		SubsiteID: user.SubsiteID,
	}); err != nil {
		redirectOAuthError(c, spec.FrontendCallback, "login_blocked", infraerrors.Reason(err), infraerrors.Message(err))
		return
	}
	intent := spec.Intent
	if intent == "" {
		intent = oauthIntentLogin
	}
	if err := h.createOAuthPendingSession(c, oauthPendingSessionPayload{
		Intent:                     intent,
		Identity:                   spec.Identity,
		TargetUserID:               &user.ID,
		DeferPostLoginSyncAfter2FA: spec.DeferPostLoginSyncAfter2FA,
		ResolvedEmail:              user.Email,
		RedirectTo:                 spec.RedirectTo,
		BrowserSessionKey:          spec.BrowserSessionKey,
		UpstreamIdentityClaims:     spec.UpstreamClaims,
		CompletionResponse: map[string]any{
			"redirect": spec.RedirectTo,
		},
	}); err != nil {
		if spec.UseErrDetail {
			redirectOAuthError(c, spec.FrontendCallback, "session_error", infraerrors.Reason(err), infraerrors.Message(err))
		} else {
			redirectOAuthError(c, spec.FrontendCallback, "session_error", "failed to continue oauth login", "")
		}
		return
	}
	redirectToFrontendCallback(c, spec.FrontendCallback)
}

func isThirdPartySyntheticEmail(email string) bool {
	return strings.HasSuffix(email, service.LinuxDoConnectSyntheticEmailDomain) ||
		strings.HasSuffix(email, service.OIDCConnectSyntheticEmailDomain) ||
		strings.HasSuffix(email, service.WeChatConnectSyntheticEmailDomain) ||
		strings.HasSuffix(email, service.DingTalkConnectSyntheticEmailDomain)
}

func (h *AuthHandler) findThirdPartyCompatEmailUser(ctx context.Context, email string) (*service.User, error) {
	client := h.entClient()
	if client == nil {
		return nil, infraerrors.ServiceUnavailable("PENDING_AUTH_NOT_READY", "pending auth service is not ready")
	}

	email = strings.TrimSpace(strings.ToLower(email))
	if email == "" || isThirdPartySyntheticEmail(email) {
		return nil, nil
	}

	userEntity, err := findUserByNormalizedEmail(ctx, client, email)
	if err != nil {
		if errors.Is(err, service.ErrUserNotFound) {
			return nil, nil
		}
		var appErr *infraerrors.ApplicationError
		if errors.As(err, &appErr) {
			return nil, appErr
		}
		return nil, infraerrors.InternalServer("COMPAT_EMAIL_LOOKUP_FAILED", "failed to look up compat email user").WithCause(err)
	}
	return userEntity, nil
}

type thirdPartyOAuthChoiceSpec struct {
	Identity                        service.PendingAuthIdentityKey
	SuggestedEmail                  string
	ResolvedEmail                   string
	RedirectTo                      string
	BrowserSessionKey               string
	UpstreamClaims                  map[string]any
	CompatEmail                     string
	CompatEmailUser                 *service.User
	EmailVerificationRequired       bool
	ForceEmailOnSignup              bool
	RequireCreateAccountOnEmailRule bool
	SignupBlocked                   bool
}

func (h *AuthHandler) createThirdPartyOAuthChoicePendingSession(c *gin.Context, spec thirdPartyOAuthChoiceSpec) error {
	suggestionEmail := strings.TrimSpace(spec.SuggestedEmail)
	canonicalEmail := strings.TrimSpace(spec.ResolvedEmail)
	if suggestionEmail == "" {
		suggestionEmail = canonicalEmail
	}

	completionResponse := map[string]any{
		"step":                      oauthPendingChoiceStep,
		"adoption_required":         true,
		"redirect":                  strings.TrimSpace(spec.RedirectTo),
		"email":                     suggestionEmail,
		"resolved_email":            canonicalEmail,
		"existing_account_email":    "",
		"existing_account_bindable": false,
		"create_account_allowed":    !spec.SignupBlocked,
		"force_email_on_signup":     spec.ForceEmailOnSignup,
		"choice_reason":             "third_party_signup",
	}
	if strings.TrimSpace(spec.CompatEmail) != "" {
		completionResponse["compat_email"] = strings.TrimSpace(spec.CompatEmail)
	}
	resolvedChoiceEmail := suggestionEmail
	if spec.CompatEmailUser != nil {
		completionResponse["email"] = strings.TrimSpace(spec.CompatEmailUser.Email)
		completionResponse["existing_account_email"] = strings.TrimSpace(spec.CompatEmailUser.Email)
		completionResponse["existing_account_bindable"] = true
		completionResponse["choice_reason"] = "compat_email_match"
		resolvedChoiceEmail = strings.TrimSpace(spec.CompatEmailUser.Email)
	}
	if spec.ForceEmailOnSignup && spec.CompatEmailUser == nil {
		completionResponse["choice_reason"] = "force_email_on_signup"
	}
	if spec.RequireCreateAccountOnEmailRule && (spec.EmailVerificationRequired || spec.ForceEmailOnSignup) && spec.CompatEmailUser == nil {
		completionResponse["step"] = "create_account_required"
		completionResponse["email_binding_required"] = true
		completionResponse["force_email_on_signup"] = true
		if spec.EmailVerificationRequired {
			completionResponse["choice_reason"] = "email_verification_required"
		}
		delete(completionResponse, "email")
		delete(completionResponse, "resolved_email")
		resolvedChoiceEmail = ""
	}
	if spec.SignupBlocked {
		completionResponse["step"] = "bind_login_required"
		completionResponse["existing_account_bindable"] = true
		completionResponse["choice_reason"] = "signup_blocked_redirect_to_bind"
	}

	var targetUserID *int64
	if spec.CompatEmailUser != nil && spec.CompatEmailUser.ID > 0 {
		targetUserID = &spec.CompatEmailUser.ID
	}

	return h.createOAuthPendingSession(c, oauthPendingSessionPayload{
		Intent:                 oauthIntentLogin,
		Identity:               spec.Identity,
		TargetUserID:           targetUserID,
		ResolvedEmail:          resolvedChoiceEmail,
		RedirectTo:             spec.RedirectTo,
		BrowserSessionKey:      spec.BrowserSessionKey,
		UpstreamIdentityClaims: spec.UpstreamClaims,
		CompletionResponse:     completionResponse,
	})
}

type completeThirdPartyOAuthRequest struct {
	InvitationCode   string `json:"invitation_code" binding:"required"`
	AffCode          string `json:"aff_code,omitempty"`
	AdoptDisplayName *bool  `json:"adopt_display_name,omitempty"`
	AdoptAvatar      *bool  `json:"adopt_avatar,omitempty"`
}

type completePendingOAuthRegistrationSpec struct {
	Provider                  string
	FallbackUsernameFromEmail bool
	RollbackNewUserOnError    bool
	PrepareLoginEmail         func(regCtx context.Context, client *dbent.Client, session *service.PendingAuthSession, email string) (string, error)
	AfterAdopted              func(c *gin.Context, regCtx context.Context, session *service.PendingAuthSession, user *service.User)
}

func (h *AuthHandler) completePendingOAuthRegistration(c *gin.Context, spec completePendingOAuthRegistrationSpec) {
	var req completeThirdPartyOAuthRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": err.Error()})
		return
	}

	secureCookie := h.isRequestHTTPS(c)
	clearPendingCookies := func() {
		clearOAuthPendingSessionCookie(c, secureCookie)
		clearOAuthPendingBrowserCookie(c, secureCookie)
	}
	sessionToken, err := readOAuthPendingSessionCookie(c)
	if err != nil {
		clearPendingCookies()
		response.ErrorFrom(c, service.ErrPendingAuthSessionNotFound)
		return
	}
	browserSessionKey, err := readOAuthPendingBrowserCookie(c)
	if err != nil {
		clearPendingCookies()
		response.ErrorFrom(c, service.ErrPendingAuthBrowserMismatch)
		return
	}
	pendingSvc, err := h.pendingIdentityService()
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	session, err := pendingSvc.GetBrowserSession(c.Request.Context(), sessionToken, browserSessionKey)
	if err != nil {
		clearPendingCookies()
		response.ErrorFrom(c, err)
		return
	}
	if strings.TrimSpace(spec.Provider) == "" || !strings.EqualFold(strings.TrimSpace(session.ProviderType), strings.TrimSpace(spec.Provider)) {
		response.BadRequest(c, "Pending oauth session provider mismatch")
		return
	}
	if h.tryResumeCommittedSubsiteHandoff(c, session, spec.Provider, clearPendingCookies) {
		return
	}
	if err := ensurePendingOAuthCompleteRegistrationSession(session); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	regCtx, err := h.applyPendingOAuthSubsiteContext(c.Request.Context(), session)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	regCtx = service.WithRegistrationClientIP(regCtx, ip.GetTrustedClientIP(c))
	if updatedSession, handled, err := h.legacyCompleteRegistrationSessionStatus(regCtx, session); err != nil {
		response.ErrorFrom(c, err)
		return
	} else if handled {
		c.JSON(http.StatusOK, buildPendingOAuthSessionStatusPayload(updatedSession))
		return
	} else {
		session = updatedSession
	}
	if err := h.ensureBackendModeAllowsNewUserLogin(regCtx); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	email := strings.TrimSpace(session.ResolvedEmail)
	username := pendingSessionStringValue(session.UpstreamIdentityClaims, "username")
	if username == "" && spec.FallbackUsernameFromEmail {
		if at := strings.Index(email, "@"); at > 0 {
			username = email[:at]
		} else {
			username = email
		}
	}
	if email == "" || username == "" {
		response.ErrorFrom(c, infraerrors.BadRequest("PENDING_AUTH_SESSION_INVALID", "pending auth registration context is invalid"))
		return
	}

	client := h.entClient()
	if client == nil {
		response.ErrorFrom(c, infraerrors.ServiceUnavailable("PENDING_AUTH_NOT_READY", "pending auth service is not ready"))
		return
	}
	if err := ensurePendingOAuthRegistrationIdentityAvailable(c.Request.Context(), client, session); err != nil {
		respondPendingOAuthBindingApplyError(c, err)
		return
	}
	decision, err := h.ensurePendingOAuthAdoptionDecision(c, session.ID, oauthAdoptionDecisionRequest{
		AdoptDisplayName: req.AdoptDisplayName,
		AdoptAvatar:      req.AdoptAvatar,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	loginEmail := email
	if spec.PrepareLoginEmail != nil {
		loginEmail, err = spec.PrepareLoginEmail(regCtx, client, session, email)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
	}

	affCode := firstNonEmpty(strings.TrimSpace(req.AffCode), pendingOAuthAffiliateCode(session))
	promoCode := pendingOAuthPromoCode(session)

	var (
		tokenPair      *service.TokenPair
		user           *service.User
		createdNewUser bool
	)
	if spec.RollbackNewUserOnError {
		tokenPair, user, createdNewUser, err = h.authService.LoginOrRegisterOAuthWithTokenPairAndPromoCodeWithCreated(
			regCtx,
			loginEmail,
			username,
			req.InvitationCode,
			affCode,
			promoCode,
			spec.Provider,
		)
	} else {
		tokenPair, user, err = h.authService.LoginOrRegisterOAuthWithTokenPairAndPromoCode(
			regCtx,
			loginEmail,
			username,
			req.InvitationCode,
			affCode,
			promoCode,
			spec.Provider,
		)
	}
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	rollbackNewUserIfUnbound := func() {
		if tokenPair != nil && h.authService != nil && strings.TrimSpace(tokenPair.RefreshToken) != "" {
			_ = h.authService.RevokeRefreshToken(c.Request.Context(), tokenPair.RefreshToken)
		}
		if !spec.RollbackNewUserOnError || !createdNewUser || user == nil || user.ID <= 0 || h.authService == nil {
			return
		}
		hasIdentity, idErr := service.HasAuthIdentityForUser(c.Request.Context(), client, user.ID)
		if idErr != nil || hasIdentity {
			return
		}
		if rollbackErr := h.authService.RollbackOAuthEmailAccountCreation(
			c.Request.Context(),
			user.ID,
			strings.TrimSpace(req.InvitationCode),
		); rollbackErr != nil {
			slog.Warn("failed to rollback oauth user creation", "provider", spec.Provider, "user_id", user.ID, "error", rollbackErr)
		}
	}

	if spec.RollbackNewUserOnError && !serviceUserMatchesSubsiteContext(regCtx, user) {
		if tokenPair != nil && h.authService != nil {
			_ = h.authService.RevokeRefreshToken(c.Request.Context(), tokenPair.RefreshToken)
		}
		response.ErrorFrom(c, infraerrors.Conflict("AUTH_IDENTITY_OWNERSHIP_CONFLICT", "account belongs to another tenant"))
		return
	}
	if err := h.ensureLoginPolicyAllowsUser(regCtx, user); err != nil {
		rollbackNewUserIfUnbound()
		response.ErrorFrom(c, err)
		return
	}

	handleApplyErr := func(applyErr error) {
		if spec.RollbackNewUserOnError {
			if errors.Is(applyErr, service.ErrPendingAuthSessionConsumed) ||
				errors.Is(applyErr, service.ErrPendingAuthSessionExpired) ||
				errors.Is(applyErr, service.ErrPendingAuthSessionNotFound) {
				clearPendingCookies()
			}
			rollbackNewUserIfUnbound()
		}
		respondPendingOAuthBindingApplyError(c, applyErr)
	}

	crossOriginHandoff := h.requiresCrossOriginSubsiteHandoff(c.Request.Context(), session)
	if crossOriginHandoff {
		if err := applyPendingOAuthAdoptionForSubsiteHandoff(c.Request.Context(), client, h.authService, h.userService, session, decision, user.ID, spec.Provider); err != nil {
			handleApplyErr(err)
			return
		}
	} else if err := applyPendingOAuthAdoptionAndConsumeSession(c.Request.Context(), client, h.authService, h.userService, session, decision, user.ID); err != nil {
		handleApplyErr(err)
		return
	}

	if spec.AfterAdopted != nil {
		spec.AfterAdopted(c, regCtx, session, user)
	}

	if crossOriginHandoff {
		if h.finishSubsiteHandoffAndConsume(c, session, user, spec.Provider, tokenPair, clearPendingCookies) {
			markAuthAuditSuccess(c, user.ID, user.Email)
			h.authService.RecordSuccessfulLogin(c.Request.Context(), user.ID)
		}
		return
	}

	markAuthAuditSuccess(c, user.ID, user.Email)
	h.authService.RecordSuccessfulLogin(c.Request.Context(), user.ID)
	clearPendingCookies()

	h.writeOAuthTokenPairWithSubsiteHandoff(c, session, user, spec.Provider, tokenPair)
}
