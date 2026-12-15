package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/oauth"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

const (
	oauthPendingBrowserCookiePath = "/api/v1/auth/oauth"
	oauthPendingBrowserCookieName = "oauth_pending_browser_session"
	oauthPendingSessionCookiePath = "/api/v1/auth/oauth"
	oauthPendingSessionCookieName = "oauth_pending_session"
	oauthPromoCodeCookieName      = "oauth_promo_code"
	oauthAffiliateCodeCookieName  = "oauth_aff_code"
	oauthPendingCookieMaxAgeSec   = 10 * 60
	oauthPendingChoiceStep        = "choose_account_action_required"

	oauthCompletionResponseKey                = "completion_response"
	oauthPromoCodeStateKey                    = "promo_code"
	oauthAffiliateCodeStateKey                = "aff_code"
	oauthBindTokenIssuedAtStateKey            = "bind_token_iat"
	oauthBindTokenVersionStateKey             = "bind_token_version"
	oauthPendingBindAfter2FAStateKey          = "pending_bind_after_2fa"
	oauthPendingPostLoginSyncAfter2FAStateKey = "pending_post_login_sync_after_2fa"
	oauthSubsiteSameOriginStateKey            = "subsite_same_origin"

	oauthSubsiteHandoffReadyUserIDStateKey   = "subsite_handoff_ready_user_id"
	oauthSubsiteHandoffReadyProviderStateKey = "subsite_handoff_ready_provider"
)

var pendingOAuthCreateAccountPreCommitHook func(context.Context, *service.PendingAuthSession) error

type oauthPendingSessionPayload struct {
	Intent                     string
	Identity                   service.PendingAuthIdentityKey
	TargetUserID               *int64
	BindTokenIssuedAt          int64
	BindTokenVersion           int64
	HasBindTokenVersion        bool
	PendingBindAfter2FA        bool
	DeferPostLoginSyncAfter2FA bool
	ResolvedEmail              string
	RedirectTo                 string
	BrowserSessionKey          string
	UpstreamIdentityClaims     map[string]any
	CompletionResponse         map[string]any
}

type oauthAdoptionDecisionRequest struct {
	AdoptDisplayName *bool `json:"adopt_display_name,omitempty"`
	AdoptAvatar      *bool `json:"adopt_avatar,omitempty"`
}

type bindPendingOAuthLoginRequest struct {
	Email                 string `json:"email" binding:"required,email"`
	Password              string `json:"password" binding:"required"`
	TurnstileToken        string `json:"turnstile_token,omitempty"`
	TencentCaptchaTicket  string `json:"tencent_captcha_ticket,omitempty"`
	TencentCaptchaRandstr string `json:"tencent_captcha_randstr,omitempty"`
	AdoptDisplayName      *bool  `json:"adopt_display_name,omitempty"`
	AdoptAvatar           *bool  `json:"adopt_avatar,omitempty"`
}

type createPendingOAuthAccountRequest struct {
	Email                 string `json:"email" binding:"required,email"`
	VerifyCode            string `json:"verify_code,omitempty"`
	Password              string `json:"password" binding:"required,min=8"`
	TurnstileToken        string `json:"turnstile_token,omitempty"`
	TencentCaptchaTicket  string `json:"tencent_captcha_ticket,omitempty"`
	TencentCaptchaRandstr string `json:"tencent_captcha_randstr,omitempty"`
	InvitationCode        string `json:"invitation_code,omitempty"`
	AffCode               string `json:"aff_code,omitempty"`
	AdoptDisplayName      *bool  `json:"adopt_display_name,omitempty"`
	AdoptAvatar           *bool  `json:"adopt_avatar,omitempty"`
}

type sendPendingOAuthVerifyCodeRequest struct {
	Email                 string `json:"email" binding:"required,email"`
	TurnstileToken        string `json:"turnstile_token,omitempty"`
	TencentCaptchaTicket  string `json:"tencent_captcha_ticket,omitempty"`
	TencentCaptchaRandstr string `json:"tencent_captcha_randstr,omitempty"`
	PendingAuthToken      string `json:"pending_auth_token,omitempty"`
	PendingOAuthToken     string `json:"pending_oauth_token,omitempty"`
}

func (r bindPendingOAuthLoginRequest) adoptionDecision() oauthAdoptionDecisionRequest {
	return oauthAdoptionDecisionRequest{
		AdoptDisplayName: r.AdoptDisplayName,
		AdoptAvatar:      r.AdoptAvatar,
	}
}

func (r createPendingOAuthAccountRequest) adoptionDecision() oauthAdoptionDecisionRequest {
	return oauthAdoptionDecisionRequest{
		AdoptDisplayName: r.AdoptDisplayName,
		AdoptAvatar:      r.AdoptAvatar,
	}
}

func (h *AuthHandler) pendingIdentityService() (*service.AuthPendingIdentityService, error) {
	if h == nil || h.authService == nil || h.authService.EntClient() == nil {
		return nil, infraerrors.ServiceUnavailable("PENDING_AUTH_NOT_READY", "pending auth service is not ready")
	}
	return service.NewAuthPendingIdentityService(h.authService.EntClient()), nil
}

func generateOAuthPendingBrowserSession() (string, error) {
	return oauth.GenerateState()
}

func setOAuthPendingBrowserCookie(c *gin.Context, sessionKey string, secure bool) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     oauthPendingBrowserCookieName,
		Value:    encodeCookieValue(sessionKey),
		Path:     oauthPendingBrowserCookiePath,
		MaxAge:   oauthPendingCookieMaxAgeSec,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func clearOAuthPendingBrowserCookie(c *gin.Context, secure bool) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     oauthPendingBrowserCookieName,
		Value:    "",
		Path:     oauthPendingBrowserCookiePath,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func readOAuthPendingBrowserCookie(c *gin.Context) (string, error) {
	return readCookieDecoded(c, oauthPendingBrowserCookieName)
}

func setOAuthPendingSessionCookie(c *gin.Context, sessionToken string, secure bool) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     oauthPendingSessionCookieName,
		Value:    encodeCookieValue(sessionToken),
		Path:     oauthPendingSessionCookiePath,
		MaxAge:   oauthPendingCookieMaxAgeSec,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func clearOAuthPendingSessionCookie(c *gin.Context, secure bool) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     oauthPendingSessionCookieName,
		Value:    "",
		Path:     oauthPendingSessionCookiePath,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func readOAuthPendingSessionCookie(c *gin.Context) (string, error) {
	return readCookieDecoded(c, oauthPendingSessionCookieName)
}

func captureOAuthPromoCode(c *gin.Context, secure bool) {
	promoCode := strings.TrimSpace(c.Query("promo_code"))
	if promoCode == "" {
		clearOAuthPromoCodeCookie(c, secure)
		return
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     oauthPromoCodeCookieName,
		Value:    encodeCookieValue(promoCode),
		Path:     oauthPendingBrowserCookiePath,
		MaxAge:   oauthPendingCookieMaxAgeSec,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func clearOAuthPromoCodeCookie(c *gin.Context, secure bool) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     oauthPromoCodeCookieName,
		Value:    "",
		Path:     oauthPendingBrowserCookiePath,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func readOAuthPromoCode(c *gin.Context) string {
	if c == nil {
		return ""
	}
	promoCode, err := readCookieDecoded(c, oauthPromoCodeCookieName)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(promoCode)
}

func pendingOAuthPromoCode(session *service.PendingAuthSession) string {
	if session == nil {
		return ""
	}
	return pendingSessionStringValue(session.LocalFlowState, oauthPromoCodeStateKey)
}

func captureOAuthAffiliateCode(c *gin.Context, secure bool) {
	affCode := strings.TrimSpace(firstNonEmpty(c.Query("aff_code"), c.Query("aff")))
	if affCode == "" {
		clearOAuthAffiliateCodeCookie(c, secure)
		return
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     oauthAffiliateCodeCookieName,
		Value:    encodeCookieValue(affCode),
		Path:     oauthPendingBrowserCookiePath,
		MaxAge:   oauthPendingCookieMaxAgeSec,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func clearOAuthAffiliateCodeCookie(c *gin.Context, secure bool) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     oauthAffiliateCodeCookieName,
		Value:    "",
		Path:     oauthPendingBrowserCookiePath,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func readOAuthAffiliateCode(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if affCode, err := readCookieDecoded(c, oauthAffiliateCodeCookieName); err == nil {
		if trimmed := strings.TrimSpace(affCode); trimmed != "" {
			return trimmed
		}
	}
	if affCode, err := readCookieDecoded(c, emailOAuthAffiliateCookie); err == nil {
		return strings.TrimSpace(affCode)
	}
	return ""
}

func pendingOAuthAffiliateCode(session *service.PendingAuthSession) string {
	if session == nil {
		return ""
	}
	if code := pendingSessionStringValue(session.LocalFlowState, oauthAffiliateCodeStateKey); code != "" {
		return code
	}
	return pendingSessionStringValue(session.UpstreamIdentityClaims, oauthAffiliateCodeStateKey)
}

func redirectToFrontendCallback(c *gin.Context, frontendCallback string) {
	u, err := url.Parse(frontendCallback)
	if err != nil {
		c.Redirect(http.StatusFound, linuxDoOAuthDefaultRedirectTo)
		return
	}
	if u.Scheme != "" && !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		c.Redirect(http.StatusFound, linuxDoOAuthDefaultRedirectTo)
		return
	}
	u.Fragment = ""
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
	c.Redirect(http.StatusFound, u.String())
}

func (h *AuthHandler) createOAuthPendingSession(c *gin.Context, payload oauthPendingSessionPayload) error {
	svc, err := h.pendingIdentityService()
	if err != nil {
		return err
	}

	completionResponse := clonePendingMap(payload.CompletionResponse)
	if completionResponse == nil {
		completionResponse = map[string]any{}
	}
	localFlowState := map[string]any{
		oauthCompletionResponseKey: completionResponse,
	}
	if promoCode := readOAuthPromoCode(c); promoCode != "" {
		localFlowState[oauthPromoCodeStateKey] = promoCode
	}
	if affCode := readOAuthAffiliateCode(c); affCode != "" {
		localFlowState[oauthAffiliateCodeStateKey] = affCode
	}
	// 以十进制字符串落库 subsite_id，遵循 64-bit JSONB 不截断约束。
	if subsiteTenant := h.readValidatedOAuthSubsiteOrigin(c); subsiteTenant != nil && subsiteTenant.IsActive() {
		localFlowState[oauthSubsiteIDStateKey] = strconv.FormatInt(subsiteTenant.ID, 10)
		localFlowState[oauthSubsiteDomainStateKey] = subsiteTenant.Domain
		isSameOriginSubsite := false
		if c != nil && c.Request != nil {
			if ctxTenant, ok := service.SubsiteTenantFromContext(c.Request.Context()); ok && ctxTenant != nil && ctxTenant.IsActive() && ctxTenant.ID == subsiteTenant.ID {
				isSameOriginSubsite = true
			}
		}
		if isSameOriginSubsite {
			localFlowState[oauthSubsiteSameOriginStateKey] = true
		} else {
			completionResponse[oauthSubsiteDomainStateKey] = subsiteTenant.Domain
		}
	}
	// 以十进制字符串落库，避免 63 位 resolvedTokenVersion 经 JSON/JSONB 读回 map[string]any 时
	// 被 encoding/json 解码成 float64（仅 53 位尾数精度）而静默截断，导致正常用户绑定被误判 TOKEN_REVOKED。
	if payload.BindTokenIssuedAt > 0 {
		localFlowState[oauthBindTokenIssuedAtStateKey] = strconv.FormatInt(payload.BindTokenIssuedAt, 10)
	}
	if payload.HasBindTokenVersion {
		localFlowState[oauthBindTokenVersionStateKey] = strconv.FormatInt(payload.BindTokenVersion, 10)
	}
	if payload.PendingBindAfter2FA {
		localFlowState[oauthPendingBindAfter2FAStateKey] = true
	}
	if payload.DeferPostLoginSyncAfter2FA {
		localFlowState[oauthPendingPostLoginSyncAfter2FAStateKey] = true
	}

	session, err := svc.CreatePendingSession(c.Request.Context(), service.CreatePendingAuthSessionInput{
		Intent:                 strings.TrimSpace(payload.Intent),
		Identity:               payload.Identity,
		TargetUserID:           payload.TargetUserID,
		ResolvedEmail:          strings.TrimSpace(payload.ResolvedEmail),
		RedirectTo:             strings.TrimSpace(payload.RedirectTo),
		BrowserSessionKey:      strings.TrimSpace(payload.BrowserSessionKey),
		UpstreamIdentityClaims: payload.UpstreamIdentityClaims,
		LocalFlowState:         localFlowState,
	})
	if err != nil {
		slog.Error("pending auth session create failed",
			"intent", strings.TrimSpace(payload.Intent),
			"provider_type", strings.TrimSpace(payload.Identity.ProviderType),
			"provider_key", strings.TrimSpace(payload.Identity.ProviderKey),
			"provider_subject_len", len(strings.TrimSpace(payload.Identity.ProviderSubject)),
			"resolved_email_len", len(strings.TrimSpace(payload.ResolvedEmail)),
			"has_target_user", payload.TargetUserID != nil,
			"error", err.Error())
		return infraerrors.InternalServer("PENDING_AUTH_SESSION_CREATE_FAILED", "failed to create pending auth session").WithCause(err)
	}

	setOAuthPendingSessionCookie(c, session.SessionToken, h.isRequestHTTPS(c))
	return nil
}

func readCompletionResponse(session map[string]any) (map[string]any, bool) {
	if len(session) == 0 {
		return nil, false
	}
	value, ok := session[oauthCompletionResponseKey]
	if !ok {
		return nil, false
	}
	result, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	return result, true
}

func clonePendingMap(values map[string]any) map[string]any {
	if len(values) == 0 {
		return map[string]any{}
	}
	cloned := make(map[string]any, len(values))
	for key, value := range values {
		cloned[key] = value
	}
	return cloned
}

func mergePendingCompletionResponse(session *service.PendingAuthSession, overrides map[string]any) map[string]any {
	payload, _ := readCompletionResponse(session.LocalFlowState)
	merged := clonePendingMap(payload)
	if strings.TrimSpace(session.RedirectTo) != "" {
		if _, exists := merged["redirect"]; !exists {
			merged["redirect"] = session.RedirectTo
		}
	}
	for key, value := range overrides {
		if value == nil {
			delete(merged, key)
			continue
		}
		merged[key] = value
	}
	applySuggestedProfileToCompletionResponse(merged, session.UpstreamIdentityClaims)
	return merged
}

func pendingSessionStringValue(values map[string]any, key string) string {
	if len(values) == 0 {
		return ""
	}
	raw, ok := values[key]
	if !ok {
		return ""
	}
	value, ok := raw.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(value)
}

func pendingSessionWantsInvitation(payload map[string]any) bool {
	return strings.EqualFold(strings.TrimSpace(pendingSessionStringValue(payload, "error")), "invitation_required")
}

// pendingSessionRequiresEmailCompletion 判断 callback 写入的 completion payload 是否处于"补邮箱"状态。
// 钉钉跨组织/staff 邮箱缺失时进入此状态：前端跳到补邮箱页，exchange 不应走 adoption apply。
func pendingSessionRequiresEmailCompletion(payload map[string]any) bool {
	if v, ok := payload["requires_email_completion"].(bool); ok && v {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(pendingSessionStringValue(payload, "step")), "email_completion")
}

// pendingSessionRequiresBindLogin 判断 callback 写入的 completion payload 是否处于"必须绑定已有账户"状态。
// 钉钉 signupBlocked=true（注册关 + 钉钉企业豁免关）时进入此状态：前端渲染 bind_login 表单，
// exchange 不应消费 session，否则后续 /pending/bind-login 找不到 session。
func pendingSessionRequiresBindLogin(payload map[string]any) bool {
	return strings.EqualFold(strings.TrimSpace(pendingSessionStringValue(payload, "step")), "bind_login_required")
}

func pendingOAuthCompletionCanIssueTokenPair(session *service.PendingAuthSession, payload map[string]any) bool {
	if session == nil {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(session.Intent), oauthIntentLogin) {
		return false
	}
	if session.TargetUserID == nil || *session.TargetUserID <= 0 {
		return false
	}
	if pendingSessionWantsInvitation(payload) {
		return false
	}
	return strings.TrimSpace(pendingSessionStringValue(payload, "step")) == ""
}

func ensurePendingOAuthCompleteRegistrationSession(session *service.PendingAuthSession) error {
	if session == nil {
		return infraerrors.BadRequest("PENDING_AUTH_SESSION_INVALID", "pending auth registration context is invalid")
	}
	if strings.TrimSpace(session.Intent) != oauthIntentLogin {
		return infraerrors.BadRequest("PENDING_AUTH_SESSION_INVALID", "pending auth registration context is invalid")
	}
	if session.TargetUserID != nil && *session.TargetUserID > 0 {
		return infraerrors.BadRequest("PENDING_AUTH_SESSION_INVALID", "pending auth registration context is invalid")
	}
	payload, _ := readCompletionResponse(session.LocalFlowState)
	if strings.EqualFold(strings.TrimSpace(pendingSessionStringValue(payload, "step")), "bind_login_required") {
		return infraerrors.BadRequest("PENDING_AUTH_SESSION_INVALID", "pending auth registration context is invalid")
	}
	return nil
}

func buildLegacyCompleteRegistrationPendingResponse(
	session *service.PendingAuthSession,
	forceEmailOnSignup bool,
	emailVerificationRequired bool,
) map[string]any {
	completionResponse := normalizePendingOAuthCompletionResponse(mergePendingCompletionResponse(session, map[string]any{
		"step":                   oauthPendingChoiceStep,
		"adoption_required":      true,
		"create_account_allowed": true,
		"force_email_on_signup":  forceEmailOnSignup,
	}))

	if email := strings.TrimSpace(session.ResolvedEmail); email != "" {
		if _, exists := completionResponse["email"]; !exists {
			completionResponse["email"] = email
		}
		if _, exists := completionResponse["resolved_email"]; !exists {
			completionResponse["resolved_email"] = email
		}
	}
	if _, exists := completionResponse["choice_reason"]; !exists {
		switch {
		case forceEmailOnSignup:
			completionResponse["choice_reason"] = "force_email_on_signup"
		case emailVerificationRequired:
			completionResponse["choice_reason"] = "email_verification_required"
		default:
			completionResponse["choice_reason"] = "third_party_signup"
		}
	}
	return completionResponse
}

func (h *AuthHandler) legacyCompleteRegistrationSessionStatus(
	ctx context.Context,
	session *service.PendingAuthSession,
) (*service.PendingAuthSession, bool, error) {
	if session == nil {
		return nil, false, infraerrors.BadRequest("PENDING_AUTH_SESSION_INVALID", "pending auth registration context is invalid")
	}
	if readyUID, ok := pendingSessionInt64Value(session.LocalFlowState, oauthSubsiteHandoffReadyUserIDStateKey); ok && readyUID > 0 {
		return session, false, nil
	}

	payload := normalizePendingOAuthCompletionResponse(mergePendingCompletionResponse(session, nil))
	if step := pendingSessionStringValue(payload, "step"); step != "" {
		return session, true, nil
	}

	emailVerificationRequired := h != nil && h.authService != nil && h.authService.IsEmailVerifyEnabled(ctx)
	forceEmailOnSignup := h.isForceEmailOnThirdPartySignup(ctx)
	if !emailVerificationRequired && !forceEmailOnSignup {
		return session, false, nil
	}

	client := h.entClient()
	if client == nil {
		return nil, false, infraerrors.ServiceUnavailable("PENDING_AUTH_NOT_READY", "pending auth service is not ready")
	}

	updatedSession, err := updatePendingOAuthSessionProgress(
		ctx,
		client,
		session,
		strings.TrimSpace(session.Intent),
		strings.TrimSpace(session.ResolvedEmail),
		nil,
		buildLegacyCompleteRegistrationPendingResponse(session, forceEmailOnSignup, emailVerificationRequired),
	)
	if err != nil {
		return nil, false, infraerrors.InternalServer("PENDING_AUTH_SESSION_UPDATE_FAILED", "failed to update pending oauth session").WithCause(err)
	}
	return updatedSession, true, nil
}

func (r oauthAdoptionDecisionRequest) hasDecision() bool {
	return r.AdoptDisplayName != nil || r.AdoptAvatar != nil
}

func bindOptionalOAuthAdoptionDecision(c *gin.Context) (oauthAdoptionDecisionRequest, error) {
	var req oauthAdoptionDecisionRequest
	if c == nil || c.Request == nil || c.Request.Body == nil {
		return req, nil
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		if errors.Is(err, io.EOF) {
			return req, nil
		}
		return req, err
	}
	return req, nil
}

func cloneOAuthMetadata(values map[string]any) map[string]any {
	// 写进 auth_identities.metadata / auth_identity_channels.metadata 的副本
	// 必须先剥掉 subject 派生字段（subject/unionid/openid/email/...）。
	return service.SanitizeAuthIdentityMetadata(values)
}

func mergeOAuthMetadata(base map[string]any, overlay map[string]any) map[string]any {
	merged := cloneOAuthMetadata(base)
	for key, value := range overlay {
		merged[key] = value
	}
	return merged
}

func normalizeAdoptedOAuthDisplayName(value string) string {
	value = strings.TrimSpace(value)
	if len([]rune(value)) > 100 {
		value = string([]rune(value)[:100])
	}
	return value
}

func (h *AuthHandler) entClient() *dbent.Client {
	if h == nil || h.authService == nil {
		return nil
	}
	return h.authService.EntClient()
}

func (h *AuthHandler) isForceEmailOnThirdPartySignup(ctx context.Context) bool {
	if h == nil || h.settingSvc == nil {
		return false
	}
	defaults, err := h.settingSvc.GetAuthSourceDefaultSettings(ctx)
	if err != nil || defaults == nil {
		return false
	}
	return defaults.ForceEmailOnThirdPartySignup
}

func (h *AuthHandler) findOAuthIdentityUser(ctx context.Context, identity service.PendingAuthIdentityKey) (*service.User, error) {
	client := h.entClient()
	if client == nil {
		return nil, infraerrors.ServiceUnavailable("PENDING_AUTH_NOT_READY", "pending auth service is not ready")
	}

	record, err := service.GetAuthIdentityByProviderSubject(
		ctx,
		client,
		strings.TrimSpace(identity.ProviderType),
		strings.TrimSpace(identity.ProviderKey),
		service.NewAuthIdentitySubjectMatch(identity.ProviderType, identity.ProviderSubject),
	)
	if err != nil {
		if service.IsAuthIdentitySQLNotFound(err) {
			return nil, nil
		}
		return nil, infraerrors.InternalServer("AUTH_IDENTITY_LOOKUP_FAILED", "failed to inspect auth identity ownership").WithCause(err)
	}
	return findActiveUserByID(ctx, client, record.UserID)
}

// derefOptionalString 读取可空的 string 列。
func derefOptionalString(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

// pendingSessionProviderSubject 返回 pending 会话里的 (provider_type, hash, 明文)。
// 新会话三列都写；历史在途会话可能只有明文。
func pendingSessionProviderSubject(session *service.PendingAuthSession) (string, string, string) {
	if session == nil {
		return "", "", ""
	}
	return strings.TrimSpace(session.ProviderType),
		derefOptionalString(session.ProviderSubjectHash),
		service.PendingAuthSubjectPlaintext(derefOptionalString(session.ProviderSubject))
}

// pendingSessionIdentityMatch 用 pending 会话的 hash（或过渡期明文）
// 匹配 auth_identities，避免中间态明文参与比对。
func pendingSessionIdentityMatch(session *service.PendingAuthSession) service.AuthSubjectMatch {
	providerType, hashValue, plaintext := pendingSessionProviderSubject(session)
	return service.NewAuthIdentitySubjectHashMatch(providerType, hashValue, plaintext)
}

// pendingSessionSubjectHashPrefix 返回会话 subject 的 keyed hash + 展示前缀，
// 兼容只有明文的历史会话。
func pendingSessionSubjectHashPrefix(session *service.PendingAuthSession) (string, string) {
	providerType, hashValue, plaintext := pendingSessionProviderSubject(session)
	if hashValue == "" && plaintext != "" {
		hashValue = service.HashAuthIdentitySubject(providerType, plaintext)
	}
	prefix := derefOptionalString(session.ProviderSubjectPrefix)
	if prefix == "" && hashValue != "" {
		prefix = service.AuthSubjectPrefixFromHash(hashValue)
	}
	return hashValue, prefix
}

// applyPendingSessionIdentitySubject 给新建 identity 写 keyed hash + 前缀；
// 过渡期在会话仍带明文时继续双写明文，保证旧实例混跑期间可回退查询。
func applyPendingSessionIdentitySubject(record *service.AuthIdentity, session *service.PendingAuthSession) {
	providerType, _, plaintext := pendingSessionProviderSubject(session)
	if plaintext != "" {
		service.ApplyAuthIdentitySubject(record, providerType, plaintext)
		return
	}
	hashValue, prefix := pendingSessionSubjectHashPrefix(session)
	service.ApplyAuthIdentitySubjectOnlyHash(record, hashValue, prefix)
}

// pendingSessionSubjectFields 给未落库的合成 pending 会话准备明文 + keyed hash
// + 展示前缀。合成会话不落库，保留明文供 ensurePending* 在内存里直接双写
// identity/channel 的过渡期明文列。
func pendingSessionSubjectFields(providerType, subject string) (*string, *string, *string) {
	providerType = strings.TrimSpace(providerType)
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return nil, nil, nil
	}
	hashValue := service.HashAuthIdentitySubject(providerType, subject)
	prefix := service.AuthSubjectPrefixFromHash(hashValue)
	return &subject, &hashValue, &prefix
}

// applyPendingSessionIdentitySubjectUpdate 给已有 identity 改 subject 时同步
// 刷新 keyed hash + 前缀；过渡期仍带明文时继续双写。
func applyPendingSessionIdentitySubjectUpdate(patch *service.AuthIdentityUpdate, session *service.PendingAuthSession) {
	providerType, _, plaintext := pendingSessionProviderSubject(session)
	if plaintext != "" {
		service.ApplyAuthIdentitySubjectToUpdate(patch, providerType, plaintext)
		return
	}
	hashValue, prefix := pendingSessionSubjectHashPrefix(session)
	patch.SetHashAndPrefixOnly = true
	patch.ProviderSubjectHash = &hashValue
	patch.ProviderSubjectPrefix = &prefix
}

func (h *AuthHandler) BindLinuxDoOAuthLogin(c *gin.Context) { h.bindPendingOAuthLogin(c, "linuxdo") }
func (h *AuthHandler) BindOIDCOAuthLogin(c *gin.Context)    { h.bindPendingOAuthLogin(c, "oidc") }
func (h *AuthHandler) BindWeChatOAuthLogin(c *gin.Context)  { h.bindPendingOAuthLogin(c, "wechat") }
func (h *AuthHandler) BindPendingOAuthLogin(c *gin.Context) { h.bindPendingOAuthLogin(c, "") }

func (h *AuthHandler) CreateLinuxDoOAuthAccount(c *gin.Context) {
	h.createPendingOAuthAccount(c, "linuxdo")
}

func (h *AuthHandler) CreateOIDCOAuthAccount(c *gin.Context) { h.createPendingOAuthAccount(c, "oidc") }

func (h *AuthHandler) CreateWeChatOAuthAccount(c *gin.Context) {
	h.createPendingOAuthAccount(c, "wechat")
}

func (h *AuthHandler) CreatePendingOAuthAccount(c *gin.Context) {
	h.createPendingOAuthAccount(c, "")
}

func pendingOAuthSessionIsSameOriginSubsite(session *service.PendingAuthSession) bool {
	if session == nil || len(session.LocalFlowState) == 0 {
		return false
	}
	raw, ok := session.LocalFlowState[oauthSubsiteSameOriginStateKey]
	if !ok {
		return false
	}
	flag, ok := raw.(bool)
	return ok && flag
}

// pendingOAuthCaptchaContext selects the CAPTCHA verification context matching
// the host where the browser rendered public CAPTCHA settings:
//   - On an active subsite domain (same-origin custom OAuth), pendingCtx (which
//     matches the request host's subsite tenant) applies so the subsite's CAPTCHA
//     policy and tenant.Domain Turnstile hostname verification run.
//   - On a cross-origin main-site broker host (SubsiteTenantFromContext == nil)
//     for a broker-originated session, the broker page loads getPublicSettings()
//     and renders widgets (including Turnstile) on the broker hostname, so
//     VerifyCaptcha runs against c.Request.Context() while pendingCtx remains
//     subsite-scoped for SMTP/email sending, admin blocks, 2FA, and registration.
//   - If a session originated on a same-origin subsite, always enforce pendingCtx
//     to prevent cross-host cookie replay downgrades.
func (h *AuthHandler) pendingOAuthCaptchaContext(
	c *gin.Context,
	session *service.PendingAuthSession,
	pendingCtx context.Context,
) context.Context {
	if c == nil || c.Request == nil {
		return pendingCtx
	}
	if ctxTenant, ok := service.SubsiteTenantFromContext(c.Request.Context()); ok && ctxTenant != nil && ctxTenant.IsActive() {
		return pendingCtx
	}
	if pendingOAuthSessionIsSameOriginSubsite(session) {
		return pendingCtx
	}
	return c.Request.Context()
}

// SendPendingOAuthVerifyCode sends a verification code for a browser-bound
// pending OAuth account-creation flow.
// POST /api/v1/auth/oauth/pending/send-verify-code
func (h *AuthHandler) SendPendingOAuthVerifyCode(c *gin.Context) {
	var req sendPendingOAuthVerifyCodeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	_, session, _, err := readPendingOAuthBrowserSession(c, h)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if readyUID, ok := pendingSessionInt64Value(session.LocalFlowState, oauthSubsiteHandoffReadyUserIDStateKey); ok && readyUID > 0 {
		response.ErrorFrom(c, service.ErrPendingAuthSessionConsumed)
		return
	}
	if err := ensurePendingOAuthCompleteRegistrationSession(session); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	pendingCtx, err := h.applyPendingOAuthSubsiteContext(c.Request.Context(), session)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	captchaCtx := h.pendingOAuthCaptchaContext(c, session, pendingCtx)
	proof := captchaProof(req.TurnstileToken, req.TencentCaptchaTicket, req.TencentCaptchaRandstr)
	if err := h.authService.VerifyCaptcha(captchaCtx, proof, ip.GetClientIP(c)); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	client := h.entClient()
	if client == nil {
		response.ErrorFrom(c, infraerrors.ServiceUnavailable("PENDING_AUTH_NOT_READY", "pending auth service is not ready"))
		return
	}

	email := strings.TrimSpace(strings.ToLower(req.Email))
	if existingUser, err := findUserByNormalizedEmail(c.Request.Context(), client, email); err == nil && existingUser != nil {
		session, err = h.transitionPendingOAuthAccountToChoiceState(c, client, session, existingUser, email)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		c.JSON(http.StatusOK, buildPendingOAuthSessionStatusPayload(session))
		return
	} else if err != nil && !errors.Is(err, service.ErrUserNotFound) {
		response.ErrorFrom(c, err)
		return
	}

	result, err := h.authService.SendPendingOAuthVerifyCode(pendingCtx, req.Email, c.GetHeader("Accept-Language"))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, SendVerifyCodeResponse{
		Message:   "Verification code sent successfully",
		Countdown: result.Countdown,
	})
}

func (h *AuthHandler) upsertPendingOAuthAdoptionDecision(
	c *gin.Context,
	sessionID int64,
	req oauthAdoptionDecisionRequest,
) (*service.IdentityAdoptionDecision, error) {
	client := h.entClient()
	if client == nil {
		return nil, infraerrors.ServiceUnavailable("PENDING_AUTH_NOT_READY", "pending auth service is not ready")
	}

	existing, err := service.GetIdentityAdoptionDecisionBySessionID(c.Request.Context(), client, sessionID)
	if err != nil && !service.IsAuthIdentitySQLNotFound(err) {
		return nil, infraerrors.InternalServer("PENDING_AUTH_ADOPTION_LOAD_FAILED", "failed to load oauth profile adoption decision").WithCause(err)
	}
	if existing != nil && !req.hasDecision() {
		return existing, nil
	}
	if existing == nil && !req.hasDecision() {
		return nil, nil
	}

	input := service.PendingIdentityAdoptionDecisionInput{
		PendingAuthSessionID: sessionID,
	}
	if existing != nil {
		input.AdoptDisplayName = existing.AdoptDisplayName
		input.AdoptAvatar = existing.AdoptAvatar
		input.IdentityID = existing.IdentityID
	}
	if req.AdoptDisplayName != nil {
		input.AdoptDisplayName = *req.AdoptDisplayName
	}
	if req.AdoptAvatar != nil {
		input.AdoptAvatar = *req.AdoptAvatar
	}

	svc, err := h.pendingIdentityService()
	if err != nil {
		return nil, err
	}
	decision, err := svc.UpsertAdoptionDecision(c.Request.Context(), input)
	if err != nil {
		return nil, infraerrors.InternalServer("PENDING_AUTH_ADOPTION_SAVE_FAILED", "failed to save oauth profile adoption decision").WithCause(err)
	}
	return decision, nil
}

func (h *AuthHandler) ensurePendingOAuthAdoptionDecision(
	c *gin.Context,
	sessionID int64,
	req oauthAdoptionDecisionRequest,
) (*service.IdentityAdoptionDecision, error) {
	decision, err := h.upsertPendingOAuthAdoptionDecision(c, sessionID, req)
	if err != nil {
		return nil, err
	}
	if decision != nil {
		return decision, nil
	}

	svc, err := h.pendingIdentityService()
	if err != nil {
		return nil, err
	}
	decision, err = svc.UpsertAdoptionDecision(c.Request.Context(), service.PendingIdentityAdoptionDecisionInput{
		PendingAuthSessionID: sessionID,
	})
	if err != nil {
		return nil, infraerrors.InternalServer("PENDING_AUTH_ADOPTION_SAVE_FAILED", "failed to save oauth profile adoption decision").WithCause(err)
	}
	return decision, nil
}

func updatePendingOAuthSessionProgress(
	ctx context.Context,
	client *dbent.Client,
	session *service.PendingAuthSession,
	intent string,
	resolvedEmail string,
	targetUserID *int64,
	completionResponse map[string]any,
) (*service.PendingAuthSession, error) {
	if client == nil || session == nil {
		return nil, infraerrors.BadRequest("PENDING_AUTH_SESSION_INVALID", "pending auth session is invalid")
	}

	localFlowState := clonePendingMap(session.LocalFlowState)
	localFlowState[oauthCompletionResponseKey] = clonePendingMap(completionResponse)

	return service.UpdatePendingAuthSessionProgress(
		ctx,
		client,
		session.ID,
		strings.TrimSpace(intent),
		strings.TrimSpace(resolvedEmail),
		targetUserID,
		localFlowState,
	)
}

func resolvePendingOAuthTargetUserID(ctx context.Context, client *dbent.Client, session *service.PendingAuthSession) (int64, error) {
	if session == nil {
		return 0, infraerrors.BadRequest("PENDING_AUTH_SESSION_INVALID", "pending auth session is invalid")
	}
	if session.TargetUserID != nil && *session.TargetUserID > 0 {
		return *session.TargetUserID, nil
	}
	email := strings.TrimSpace(session.ResolvedEmail)
	if email == "" {
		return 0, infraerrors.BadRequest("PENDING_AUTH_TARGET_USER_MISSING", "pending auth target user is missing")
	}

	userEntity, err := findUserByNormalizedEmail(ctx, client, email)
	if err != nil {
		if errors.Is(err, service.ErrUserNotFound) {
			return 0, infraerrors.InternalServer("PENDING_AUTH_TARGET_USER_NOT_FOUND", "pending auth target user was not found")
		}
		return 0, err
	}
	return userEntity.ID, nil
}

func findUserByNormalizedEmail(ctx context.Context, client *dbent.Client, email string) (*service.User, error) {
	if client == nil {
		return nil, infraerrors.ServiceUnavailable("PENDING_AUTH_NOT_READY", "pending auth service is not ready")
	}

	matches, err := service.FindUsersByNormalizedEmailSQL(ctx, client, email)
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, service.ErrUserNotFound
	}
	if len(matches) > 1 {
		return nil, infraerrors.Conflict("USER_EMAIL_CONFLICT", "normalized email matched multiple users")
	}
	return matches[0], nil
}

func ensurePendingOAuthRegistrationIdentityAvailable(ctx context.Context, client *dbent.Client, session *service.PendingAuthSession) error {
	if client == nil || session == nil {
		return infraerrors.BadRequest("PENDING_AUTH_SESSION_INVALID", "pending auth registration context is invalid")
	}

	identity, err := service.GetAuthIdentityByProviderSubject(
		ctx,
		client,
		strings.TrimSpace(session.ProviderType),
		strings.TrimSpace(session.ProviderKey),
		pendingSessionIdentityMatch(session),
	)
	if err != nil {
		if service.IsAuthIdentitySQLNotFound(err) {
			return nil
		}
		return err
	}
	if identity == nil || identity.UserID <= 0 {
		return nil
	}

	activeOwner, err := findActiveUserByID(ctx, client, identity.UserID)
	if err != nil {
		return err
	}
	if activeOwner != nil {
		return infraerrors.Conflict("AUTH_IDENTITY_OWNERSHIP_CONFLICT", "auth identity already belongs to another user")
	}
	return nil
}

func oauthIdentityIssuer(session *service.PendingAuthSession) *string {
	if session == nil {
		return nil
	}
	switch strings.TrimSpace(session.ProviderType) {
	case "oidc":
		issuer := strings.TrimSpace(session.ProviderKey)
		if issuer == "" {
			issuer = pendingSessionStringValue(session.UpstreamIdentityClaims, "issuer")
		}
		if issuer == "" {
			return nil
		}
		return &issuer
	default:
		issuer := pendingSessionStringValue(session.UpstreamIdentityClaims, "issuer")
		if issuer == "" {
			return nil
		}
		return &issuer
	}
}

func ensurePendingOAuthIdentityForUser(ctx context.Context, tx *dbent.Tx, session *service.PendingAuthSession, userID int64) (*service.AuthIdentity, error) {
	if session != nil && strings.EqualFold(strings.TrimSpace(session.ProviderType), "wechat") {
		return ensurePendingWeChatOAuthIdentityForUser(ctx, tx, session, userID)
	}

	client := tx.Client()
	identity, err := service.GetAuthIdentityByProviderSubject(
		ctx,
		client,
		strings.TrimSpace(session.ProviderType),
		strings.TrimSpace(session.ProviderKey),
		pendingSessionIdentityMatch(session),
	)
	if err != nil && !service.IsAuthIdentitySQLNotFound(err) {
		return nil, err
	}
	if identity != nil {
		if identity.UserID != userID {
			activeOwner, err := findActiveUserByID(ctx, client, identity.UserID)
			if err != nil {
				return nil, err
			}
			if activeOwner != nil {
				return nil, infraerrors.Conflict("AUTH_IDENTITY_OWNERSHIP_CONFLICT", "auth identity already belongs to another user")
			}
			uidCopy := userID
			return service.UpdateAuthIdentity(ctx, client, identity.ID, service.AuthIdentityUpdate{
				UserID: &uidCopy,
			})
		}
		return identity, nil
	}

	record := &service.AuthIdentity{
		UserID:       userID,
		ProviderType: strings.TrimSpace(session.ProviderType),
		ProviderKey:  strings.TrimSpace(session.ProviderKey),
		Metadata:     cloneOAuthMetadata(session.UpstreamIdentityClaims),
	}
	applyPendingSessionIdentitySubject(record, session)
	if issuer := oauthIdentityIssuer(session); issuer != nil {
		trimmed := strings.TrimSpace(*issuer)
		record.Issuer = &trimmed
	}
	return service.CreateAuthIdentity(ctx, client, record)
}

func ensurePendingWeChatOAuthIdentityForUser(ctx context.Context, tx *dbent.Tx, session *service.PendingAuthSession, userID int64) (*service.AuthIdentity, error) {
	client := tx.Client()
	providerType := strings.TrimSpace(session.ProviderType)
	providerKey := strings.TrimSpace(session.ProviderKey)
	providerKeys := wechatCompatibleProviderKeys(providerKey)
	_, providerSubjectHash, _ := pendingSessionProviderSubject(session)
	channel := strings.TrimSpace(pendingSessionStringValue(session.UpstreamIdentityClaims, "channel"))
	channelAppID := strings.TrimSpace(pendingSessionStringValue(session.UpstreamIdentityClaims, "channel_app_id"))
	// 新会话 claims 已清洗：channel_subject 明文不存在，只保留 hash/前缀；
	// 历史在途会话仍带明文，读取时现算 hash 并按明文回退。
	legacyChannelSubject := strings.TrimSpace(pendingSessionStringValue(session.UpstreamIdentityClaims, "channel_subject"))
	if legacyChannelSubject == "" {
		// 新会话的 claims 只带安装密钥封存的 channel subject。
		if sealed := pendingSessionStringValue(session.UpstreamIdentityClaims, "channel_subject_sealed"); sealed != "" {
			legacyChannelSubject = service.PendingAuthSubjectPlaintext(sealed)
		}
	}
	channelSubjectHash := strings.TrimSpace(pendingSessionStringValue(session.UpstreamIdentityClaims, "channel_subject_hash"))
	channelSubjectPrefix := strings.TrimSpace(pendingSessionStringValue(session.UpstreamIdentityClaims, "channel_subject_prefix"))
	channelSubjectIdentityHash := strings.TrimSpace(pendingSessionStringValue(session.UpstreamIdentityClaims, "channel_subject_identity_hash"))
	if channelSubjectHash == "" && legacyChannelSubject != "" {
		channelSubjectHash = service.HashAuthChannelSubject(providerType, legacyChannelSubject)
		channelSubjectPrefix = service.AuthSubjectPrefixFromHash(channelSubjectHash)
	}
	if channelSubjectIdentityHash == "" && legacyChannelSubject != "" {
		channelSubjectIdentityHash = service.HashAuthIdentitySubject(providerType, legacyChannelSubject)
	}
	metadata := cloneOAuthMetadata(session.UpstreamIdentityClaims)

	identityRecords, err := service.ListAuthIdentitiesByProviderKeysAndSubject(
		ctx,
		client,
		providerType,
		providerKeys,
		pendingSessionIdentityMatch(session),
	)
	if err != nil {
		return nil, err
	}
	identity, hasCanonicalKey, err := chooseWeChatIdentityForUser(ctx, client, identityRecords, userID, providerKey)
	if err != nil {
		return nil, err
	}

	// 历史数据里可能有「provider_subject 存的是 openid、unionid 在 metadata」的
	// 老行：用 channel_subject 的 identity 域 hash 再查一次（不接受明文）。
	var legacyOpenIDIdentity *service.AuthIdentity
	if channelSubjectIdentityHash != "" && channelSubjectIdentityHash != providerSubjectHash {
		legacyOpenIDRecords, err := service.ListAuthIdentitiesByProviderKeysAndSubject(
			ctx,
			client,
			providerType,
			providerKeys,
			service.NewAuthIdentitySubjectHashMatch(providerType, channelSubjectIdentityHash, legacyChannelSubject),
		)
		if err != nil {
			return nil, err
		}
		legacyOpenIDIdentity, _, err = chooseWeChatIdentityForUser(ctx, client, legacyOpenIDRecords, userID, providerKey)
		if err != nil {
			return nil, err
		}
	}

	switch {
	case identity != nil:
		patch := service.AuthIdentityUpdate{
			SetMetadata: true,
			Metadata:    mergeOAuthMetadata(identity.Metadata, metadata),
		}
		if identity.UserID != userID {
			uidCopy := userID
			patch.UserID = &uidCopy
		}
		if !strings.EqualFold(strings.TrimSpace(identity.ProviderKey), providerKey) && !hasCanonicalKey {
			keyCopy := providerKey
			patch.ProviderKey = &keyCopy
		}
		if issuer := oauthIdentityIssuer(session); issuer != nil {
			trimmed := strings.TrimSpace(*issuer)
			patch.Issuer = &trimmed
		}
		identity, err = service.UpdateAuthIdentity(ctx, client, identity.ID, patch)
		if err != nil {
			return nil, err
		}
	case legacyOpenIDIdentity != nil:
		keyCopy := providerKey
		patch := service.AuthIdentityUpdate{
			ProviderKey: &keyCopy,
			SetMetadata: true,
			Metadata:    mergeOAuthMetadata(legacyOpenIDIdentity.Metadata, metadata),
		}
		applyPendingSessionIdentitySubjectUpdate(&patch, session)
		if issuer := oauthIdentityIssuer(session); issuer != nil {
			trimmed := strings.TrimSpace(*issuer)
			patch.Issuer = &trimmed
		}
		identity, err = service.UpdateAuthIdentity(ctx, client, legacyOpenIDIdentity.ID, patch)
		if err != nil {
			return nil, err
		}
	default:
		record := &service.AuthIdentity{
			UserID:       userID,
			ProviderType: providerType,
			ProviderKey:  providerKey,
			Metadata:     metadata,
		}
		applyPendingSessionIdentitySubject(record, session)
		if issuer := oauthIdentityIssuer(session); issuer != nil {
			trimmed := strings.TrimSpace(*issuer)
			record.Issuer = &trimmed
		}
		identity, err = service.CreateAuthIdentity(ctx, client, record)
		if err != nil {
			return nil, err
		}
	}

	if channel == "" || channelAppID == "" || (channelSubjectHash == "" && legacyChannelSubject == "") {
		return identity, nil
	}

	channelRecords, err := service.ListAuthIdentityChannelsWithIdentity(
		ctx,
		client,
		providerType,
		providerKeys,
		channel,
		channelAppID,
		service.NewAuthChannelSubjectHashMatch(providerType, channelSubjectHash, legacyChannelSubject),
	)
	if err != nil {
		return nil, err
	}
	channelRecord, hasCanonicalChannelKey, err := chooseWeChatChannelForUser(ctx, client, channelRecords, userID, providerKey)
	if err != nil {
		return nil, err
	}

	channelMetadata := mergeOAuthMetadata(channelRecordMetadata(channelRecord), metadata)
	if channelRecord == nil {
		channelRec := &service.AuthIdentityChannel{
			IdentityID:   identity.ID,
			ProviderType: providerType,
			ProviderKey:  providerKey,
			Channel:      channel,
			ChannelAppID: channelAppID,
			Metadata:     channelMetadata,
		}
		if legacyChannelSubject != "" {
			service.ApplyAuthChannelSubject(channelRec, providerType, legacyChannelSubject)
		} else {
			service.ApplyAuthChannelSubjectOnlyHash(channelRec, channelSubjectHash, channelSubjectPrefix)
		}
		if _, err := service.CreateAuthIdentityChannel(ctx, client, channelRec); err != nil {
			return nil, err
		}
		return identity, nil
	}

	identIDCopy := identity.ID
	patch := service.AuthIdentityChannelUpdate{
		IdentityID:  &identIDCopy,
		SetMetadata: true,
		Metadata:    channelMetadata,
	}
	if !strings.EqualFold(strings.TrimSpace(channelRecord.ProviderKey), providerKey) && !hasCanonicalChannelKey {
		keyCopy := providerKey
		patch.ProviderKey = &keyCopy
	}
	_, err = service.UpdateAuthIdentityChannel(ctx, client, channelRecord.ID, patch)
	if err != nil {
		return nil, err
	}
	return identity, nil
}

func chooseWeChatIdentityForUser(ctx context.Context, client *dbent.Client, records []*service.AuthIdentity, userID int64, preferredProviderKey string) (*service.AuthIdentity, bool, error) {
	var preferred *service.AuthIdentity
	var fallback *service.AuthIdentity
	hasCanonicalKey := false
	for _, record := range records {
		if record == nil {
			continue
		}
		if record.UserID != userID {
			activeOwner, err := findActiveUserByID(ctx, client, record.UserID)
			if err != nil {
				return nil, false, err
			}
			if activeOwner != nil {
				return nil, false, infraerrors.Conflict("AUTH_IDENTITY_OWNERSHIP_CONFLICT", "auth identity already belongs to another user")
			}
		}
		if strings.EqualFold(strings.TrimSpace(record.ProviderKey), preferredProviderKey) {
			hasCanonicalKey = true
			if preferred == nil {
				preferred = record
			}
			continue
		}
		if fallback == nil {
			fallback = record
		}
	}
	if preferred != nil {
		return preferred, hasCanonicalKey, nil
	}
	return fallback, hasCanonicalKey, nil
}

func chooseWeChatChannelForUser(ctx context.Context, client *dbent.Client, records []*service.AuthIdentityChannel, userID int64, preferredProviderKey string) (*service.AuthIdentityChannel, bool, error) {
	var preferred *service.AuthIdentityChannel
	var fallback *service.AuthIdentityChannel
	hasCanonicalKey := false
	for _, record := range records {
		if record == nil {
			continue
		}
		if record.Identity != nil && record.Identity.UserID != userID {
			activeOwner, err := findActiveUserByID(ctx, client, record.Identity.UserID)
			if err != nil {
				return nil, false, err
			}
			if activeOwner != nil {
				return nil, false, infraerrors.Conflict("AUTH_IDENTITY_CHANNEL_OWNERSHIP_CONFLICT", "auth identity channel already belongs to another user")
			}
		}
		if strings.EqualFold(strings.TrimSpace(record.ProviderKey), preferredProviderKey) {
			hasCanonicalKey = true
			if preferred == nil {
				preferred = record
			}
			continue
		}
		if fallback == nil {
			fallback = record
		}
	}
	if preferred != nil {
		return preferred, hasCanonicalKey, nil
	}
	return fallback, hasCanonicalKey, nil
}

func findActiveUserByID(ctx context.Context, client *dbent.Client, userID int64) (*service.User, error) {
	if client == nil || userID <= 0 {
		return nil, nil
	}
	userEntity, err := service.GetUserByIDSQL(ctx, client, userID)
	if err != nil {
		if service.IsUserSQLNotFound(err) {
			return nil, nil
		}
		return nil, infraerrors.InternalServer("AUTH_IDENTITY_USER_LOOKUP_FAILED", "failed to load auth identity user").WithCause(err)
	}
	if !strings.EqualFold(strings.TrimSpace(userEntity.Status), service.StatusActive) {
		return nil, service.ErrUserNotActive
	}
	return userEntity, nil
}

func channelRecordMetadata(channel *service.AuthIdentityChannel) map[string]any {
	if channel == nil {
		return map[string]any{}
	}
	return cloneOAuthMetadata(channel.Metadata)
}

func shouldBindPendingOAuthIdentity(session *service.PendingAuthSession, decision *service.IdentityAdoptionDecision) bool {
	if session == nil || decision == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(session.Intent)) {
	case "bind_current_user", "login", "adopt_existing_user_by_email":
		return true
	default:
		return decision.AdoptDisplayName || decision.AdoptAvatar
	}
}

func shouldSkipAvatarAdoption(err error) bool {
	return errors.Is(err, service.ErrAvatarInvalid) ||
		errors.Is(err, service.ErrAvatarTooLarge) ||
		errors.Is(err, service.ErrAvatarNotImage)
}

func applyPendingOAuthBinding(
	ctx context.Context,
	client *dbent.Client,
	authService *service.AuthService,
	userService *service.UserService,
	session *service.PendingAuthSession,
	decision *service.IdentityAdoptionDecision,
	overrideUserID *int64,
	forceBind bool,
	applyFirstBindDefaults bool,
) error {
	if client == nil || session == nil {
		return nil
	}
	if !forceBind && !shouldBindPendingOAuthIdentity(session, decision) {
		return nil
	}

	if tx := dbent.TxFromContext(ctx); tx != nil {
		return applyPendingOAuthBindingTx(ctx, tx, authService, userService, session, decision, overrideUserID, forceBind, applyFirstBindDefaults)
	}

	tx, err := client.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	txCtx := dbent.NewTxContext(ctx, tx)
	if err := applyPendingOAuthBindingTx(txCtx, tx, authService, userService, session, decision, overrideUserID, forceBind, applyFirstBindDefaults); err != nil {
		return err
	}
	return tx.Commit()
}

func applyPendingOAuthBindingTx(
	ctx context.Context,
	tx *dbent.Tx,
	authService *service.AuthService,
	userService *service.UserService,
	session *service.PendingAuthSession,
	decision *service.IdentityAdoptionDecision,
	overrideUserID *int64,
	forceBind bool,
	applyFirstBindDefaults bool,
) error {
	if tx == nil || session == nil {
		return nil
	}
	if !forceBind && !shouldBindPendingOAuthIdentity(session, decision) {
		return nil
	}

	txClient := tx.Client()
	targetUserID := int64(0)
	if overrideUserID != nil && *overrideUserID > 0 {
		targetUserID = *overrideUserID
	} else {
		resolvedUserID, err := resolvePendingOAuthTargetUserID(ctx, txClient, session)
		if err != nil {
			return err
		}
		targetUserID = resolvedUserID
	}

	adoptedDisplayName := ""
	if decision != nil && decision.AdoptDisplayName {
		adoptedDisplayName = normalizeAdoptedOAuthDisplayName(pendingSessionStringValue(session.UpstreamIdentityClaims, "suggested_display_name"))
	}
	adoptedAvatarURL := ""
	if decision != nil && decision.AdoptAvatar {
		adoptedAvatarURL = pendingSessionStringValue(session.UpstreamIdentityClaims, "suggested_avatar_url")
	}
	shouldAdoptAvatar := false
	if decision != nil && decision.AdoptAvatar && adoptedAvatarURL != "" {
		if err := service.ValidateUserAvatar(adoptedAvatarURL); err == nil {
			shouldAdoptAvatar = true
		} else if !shouldSkipAvatarAdoption(err) {
			return err
		}
	}

	if decision != nil && decision.AdoptDisplayName && adoptedDisplayName != "" {
		if err := service.UpdateUserUsernameSQL(ctx, txClient, targetUserID, adoptedDisplayName); err != nil {
			return err
		}
	}

	identity, err := ensurePendingOAuthIdentityForUser(ctx, tx, session, targetUserID)
	if err != nil {
		return err
	}

	metadata := cloneOAuthMetadata(identity.Metadata)
	for key, value := range session.UpstreamIdentityClaims {
		metadata[key] = value
	}
	if decision != nil && decision.AdoptDisplayName && adoptedDisplayName != "" {
		metadata["display_name"] = adoptedDisplayName
	}
	if shouldAdoptAvatar {
		metadata["avatar_url"] = adoptedAvatarURL
	}

	patch := service.AuthIdentityUpdate{
		SetMetadata: true,
		Metadata:    service.SanitizeAuthIdentityMetadata(metadata),
	}
	if issuer := oauthIdentityIssuer(session); issuer != nil {
		trimmed := strings.TrimSpace(*issuer)
		patch.Issuer = &trimmed
	}
	if _, err := service.UpdateAuthIdentity(ctx, txClient, identity.ID, patch); err != nil {
		return err
	}

	if decision != nil && (decision.IdentityID == nil || *decision.IdentityID != identity.ID) {
		if _, err := service.ClearIdentityAdoptionDecisionIdentityIDExceptID(ctx, txClient, identity.ID, decision.ID); err != nil {
			return err
		}
		if _, err := service.SetIdentityAdoptionDecisionIdentityID(ctx, txClient, decision.ID, identity.ID); err != nil {
			return err
		}
	}

	if applyFirstBindDefaults && authService != nil {
		if err := authService.ApplyProviderDefaultSettingsOnFirstBind(ctx, targetUserID, session.ProviderType); err != nil {
			return err
		}
	}

	if shouldAdoptAvatar && userService != nil {
		if _, err := userService.SetAvatar(ctx, targetUserID, adoptedAvatarURL); err != nil {
			return err
		}
	}

	return nil
}

func consumePendingOAuthBrowserSessionTx(
	ctx context.Context,
	tx *dbent.Tx,
	session *service.PendingAuthSession,
) error {
	if tx == nil || session == nil {
		return service.ErrPendingAuthSessionNotFound
	}

	txClient := tx.Client()
	storedSession, err := service.GetPendingAuthSessionByID(ctx, txClient, session.ID)
	if err != nil {
		if service.IsAuthIdentitySQLNotFound(err) {
			return service.ErrPendingAuthSessionNotFound
		}
		return err
	}

	now := time.Now().UTC()
	if storedSession.ConsumedAt != nil {
		return service.ErrPendingAuthSessionConsumed
	}
	if !storedSession.ExpiresAt.IsZero() && now.After(storedSession.ExpiresAt) {
		return service.ErrPendingAuthSessionExpired
	}
	if strings.TrimSpace(storedSession.BrowserSessionKey) != "" &&
		strings.TrimSpace(storedSession.BrowserSessionKey) != strings.TrimSpace(session.BrowserSessionKey) {
		return service.ErrPendingAuthBrowserMismatch
	}

	sanitizedFlowState := sanitizePendingOAuthLocalFlowStateOnConsume(storedSession.LocalFlowState)
	affected, err := service.ConsumePendingAuthSessionIfUnconsumed(ctx, txClient, storedSession.ID, now, sanitizedFlowState)
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrPendingAuthSessionConsumed
	}

	return nil
}

func sanitizePendingOAuthLocalFlowStateOnConsume(localFlowState map[string]any) map[string]any {
	sanitized := cloneOAuthMetadata(localFlowState)
	if len(sanitized) == 0 {
		return sanitized
	}
	completion, ok := sanitized[oauthCompletionResponseKey].(map[string]any)
	if !ok {
		return sanitized
	}
	cleaned := cloneOAuthMetadata(completion)
	for _, key := range []string{"access_token", "refresh_token", "expires_in", "token_type"} {
		delete(cleaned, key)
	}
	sanitized[oauthCompletionResponseKey] = cleaned
	return sanitized
}

func applyPendingOAuthBindingAndConsumeSession(
	ctx context.Context,
	client *dbent.Client,
	authService *service.AuthService,
	userService *service.UserService,
	session *service.PendingAuthSession,
	decision *service.IdentityAdoptionDecision,
	userID int64,
	forceBind bool,
	applyFirstBindDefaults bool,
) error {
	if client == nil {
		return infraerrors.ServiceUnavailable("PENDING_AUTH_NOT_READY", "pending auth service is not ready")
	}
	if session == nil || userID <= 0 {
		return infraerrors.BadRequest("PENDING_AUTH_SESSION_INVALID", "pending auth registration context is invalid")
	}

	tx, err := client.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	txCtx := dbent.NewTxContext(ctx, tx)
	// 先在事务内用 WHERE consumed_at IS NULL 原子占坑消费，再执行绑定与首次赠额，
	// 防止并发完成请求双重落库或重复触发首次绑定默认配置。
	if err := consumePendingOAuthBrowserSessionTx(txCtx, tx, session); err != nil {
		return err
	}
	if err := applyPendingOAuthBindingTx(txCtx, tx, authService, userService, session, decision, &userID, forceBind, applyFirstBindDefaults); err != nil {
		return err
	}
	return tx.Commit()
}

func applyPendingOAuthAdoptionAndConsumeSession(
	ctx context.Context,
	client *dbent.Client,
	authService *service.AuthService,
	userService *service.UserService,
	session *service.PendingAuthSession,
	decision *service.IdentityAdoptionDecision,
	userID int64,
) error {
	applyFirstBindDefaults := session != nil && strings.EqualFold(strings.TrimSpace(session.Intent), oauthIntentBindCurrentUser)
	return applyPendingOAuthBindingAndConsumeSession(ctx, client, authService, userService, session, decision, userID, false, applyFirstBindDefaults)
}

func (h *AuthHandler) requiresCrossOriginSubsiteHandoff(ctx context.Context, session *service.PendingAuthSession) bool {
	if h == nil || session == nil {
		return false
	}
	tenant, hasTarget, err := h.pendingOAuthSubsiteTenantStrict(ctx, session)
	if err != nil || !hasTarget || tenant == nil || !tenant.IsActive() {
		return false
	}
	if ctxTenant, ok := service.SubsiteTenantFromContext(ctx); ok && ctxTenant != nil && ctxTenant.IsActive() {
		return false
	}
	return true
}

func markPendingOAuthSubsiteHandoffReadyTx(
	ctx context.Context,
	tx *dbent.Tx,
	session *service.PendingAuthSession,
	userID int64,
	provider string,
) error {
	if tx == nil || session == nil || userID <= 0 {
		return service.ErrPendingAuthSessionNotFound
	}
	txClient := tx.Client()
	storedSession, err := service.GetPendingAuthSessionByID(ctx, txClient, session.ID)
	if err != nil {
		if service.IsAuthIdentitySQLNotFound(err) {
			return service.ErrPendingAuthSessionNotFound
		}
		return err
	}
	now := time.Now().UTC()
	if storedSession.ConsumedAt != nil {
		return service.ErrPendingAuthSessionConsumed
	}
	if !storedSession.ExpiresAt.IsZero() && now.After(storedSession.ExpiresAt) {
		return service.ErrPendingAuthSessionExpired
	}
	if strings.TrimSpace(storedSession.BrowserSessionKey) != "" &&
		strings.TrimSpace(storedSession.BrowserSessionKey) != strings.TrimSpace(session.BrowserSessionKey) {
		return service.ErrPendingAuthBrowserMismatch
	}
	if readyUID, ok := pendingSessionInt64Value(storedSession.LocalFlowState, oauthSubsiteHandoffReadyUserIDStateKey); ok && readyUID > 0 {
		return service.ErrPendingAuthSessionConsumed
	}

	nextState := sanitizePendingOAuthLocalFlowStateOnConsume(storedSession.LocalFlowState)
	if nextState == nil {
		nextState = map[string]any{}
	}
	nextState[oauthSubsiteHandoffReadyUserIDStateKey] = strconv.FormatInt(userID, 10)
	if trimmedProvider := strings.TrimSpace(provider); trimmedProvider != "" {
		nextState[oauthSubsiteHandoffReadyProviderStateKey] = trimmedProvider
	}

	affected, err := service.UpdatePendingAuthSessionLocalFlowStateIfUnconsumed(ctx, txClient, storedSession.ID, nextState)
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrPendingAuthSessionConsumed
	}
	session.LocalFlowState = nextState
	return nil
}

func applyPendingOAuthBindingForSubsiteHandoff(
	ctx context.Context,
	client *dbent.Client,
	authService *service.AuthService,
	userService *service.UserService,
	session *service.PendingAuthSession,
	decision *service.IdentityAdoptionDecision,
	userID int64,
	provider string,
	forceBind bool,
	applyFirstBindDefaults bool,
) error {
	if client == nil {
		return infraerrors.ServiceUnavailable("PENDING_AUTH_NOT_READY", "pending auth service is not ready")
	}
	if session == nil || userID <= 0 {
		return infraerrors.BadRequest("PENDING_AUTH_SESSION_INVALID", "pending auth registration context is invalid")
	}

	tx, err := client.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	txCtx := dbent.NewTxContext(ctx, tx)
	if err := markPendingOAuthSubsiteHandoffReadyTx(txCtx, tx, session, userID, provider); err != nil {
		return err
	}
	if err := applyPendingOAuthBindingTx(txCtx, tx, authService, userService, session, decision, &userID, forceBind, applyFirstBindDefaults); err != nil {
		return err
	}
	return tx.Commit()
}

func applyPendingOAuthAdoptionForSubsiteHandoff(
	ctx context.Context,
	client *dbent.Client,
	authService *service.AuthService,
	userService *service.UserService,
	session *service.PendingAuthSession,
	decision *service.IdentityAdoptionDecision,
	userID int64,
	provider string,
) error {
	applyFirstBindDefaults := session != nil && strings.EqualFold(strings.TrimSpace(session.Intent), oauthIntentBindCurrentUser)
	return applyPendingOAuthBindingForSubsiteHandoff(ctx, client, authService, userService, session, decision, userID, provider, false, applyFirstBindDefaults)
}

func (h *AuthHandler) finishSubsiteHandoffAndConsume(
	c *gin.Context,
	session *service.PendingAuthSession,
	user *service.User,
	provider string,
	tokenPair *service.TokenPair,
	clearCookies func(),
) bool {
	if h == nil || c == nil || session == nil || user == nil {
		return false
	}
	body := gin.H{}
	handedOff, err := h.attachSubsiteHandoffToPayload(c.Request.Context(), session, user.ID, session.RedirectTo, provider, body)
	if err != nil {
		if tokenPair != nil && h.authService != nil && strings.TrimSpace(tokenPair.RefreshToken) != "" {
			_ = h.authService.RevokeRefreshToken(c.Request.Context(), tokenPair.RefreshToken)
		}
		response.ErrorFrom(c, err)
		return false
	}

	pendingSvc, svcErr := h.pendingIdentityService()
	if svcErr != nil {
		if tokenPair != nil && h.authService != nil && strings.TrimSpace(tokenPair.RefreshToken) != "" {
			_ = h.authService.RevokeRefreshToken(c.Request.Context(), tokenPair.RefreshToken)
		}
		response.ErrorFrom(c, svcErr)
		return false
	}
	if _, consumeErr := pendingSvc.ConsumeBrowserSession(c.Request.Context(), session.SessionToken, session.BrowserSessionKey); consumeErr != nil {
		if tokenPair != nil && h.authService != nil && strings.TrimSpace(tokenPair.RefreshToken) != "" {
			_ = h.authService.RevokeRefreshToken(c.Request.Context(), tokenPair.RefreshToken)
		}
		if clearCookies != nil {
			clearCookies()
		}
		response.ErrorFrom(c, consumeErr)
		return false
	}

	if handedOff {
		if tokenPair != nil && h.authService != nil && strings.TrimSpace(tokenPair.RefreshToken) != "" {
			_ = h.authService.RevokeRefreshToken(c.Request.Context(), tokenPair.RefreshToken)
		}
	} else {
		if tokenPair == nil {
			var tpErr error
			tokenPair, tpErr = h.authService.GenerateTokenPair(c.Request.Context(), user, "")
			if tpErr != nil {
				if clearCookies != nil {
					clearCookies()
				}
				response.ErrorFrom(c, service.ErrServiceUnavailable)
				return false
			}
		}
		body["access_token"] = tokenPair.AccessToken
		body["refresh_token"] = tokenPair.RefreshToken
		body["expires_in"] = tokenPair.ExpiresIn
		body["token_type"] = "Bearer"
	}

	if clearCookies != nil {
		clearCookies()
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
	c.JSON(http.StatusOK, body)
	return true
}

func (h *AuthHandler) tryResumeCommittedSubsiteHandoff(
	c *gin.Context,
	session *service.PendingAuthSession,
	expectedProvider string,
	clearCookies func(),
) bool {
	if h == nil || c == nil || session == nil {
		return false
	}
	readyUserID, ok := pendingSessionInt64Value(session.LocalFlowState, oauthSubsiteHandoffReadyUserIDStateKey)
	if !ok || readyUserID <= 0 {
		return false
	}
	if strings.TrimSpace(expectedProvider) != "" && !strings.EqualFold(strings.TrimSpace(session.ProviderType), strings.TrimSpace(expectedProvider)) {
		response.BadRequest(c, "Pending oauth session provider mismatch")
		return true
	}
	regCtx, err := h.applyPendingOAuthSubsiteContext(c.Request.Context(), session)
	if err != nil {
		response.ErrorFrom(c, err)
		return true
	}
	if h.authService == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return true
	}
	user, err := h.authService.GetActiveUserForLogin(regCtx, readyUserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return true
	}
	if subsiteTenant, hasTenant := service.SubsiteTenantFromContext(regCtx); hasTenant && subsiteTenant != nil && subsiteTenant.IsActive() {
		if user.IsAdmin() {
			response.ErrorFrom(c, service.ErrAdminSubsiteLoginForbidden)
			return true
		}
		if !serviceUserMatchesSubsiteContext(regCtx, user) {
			response.ErrorFrom(c, infraerrors.Conflict("AUTH_IDENTITY_OWNERSHIP_CONFLICT", "account belongs to another tenant"))
			return true
		}
	}
	if err := h.ensureLoginPolicyAllowsUser(regCtx, user); err != nil {
		response.ErrorFrom(c, err)
		return true
	}
	if h.totpService == nil {
		response.ErrorFrom(c, service.ErrTwoFactorPolicyUnavailable)
		return true
	}
	factors, factorErr := h.totpService.LoginRequiredFactors(regCtx, user)
	if factorErr != nil {
		response.ErrorFrom(c, service.ErrTwoFactorPolicyUnavailable)
		return true
	}
	if len(factors) > 0 {
		tempToken, twoFAErr := h.totpService.CreateLoginSessionForFactors(
			c.Request.Context(),
			user.ID,
			user.Email,
			factors,
			nil,
		)
		if twoFAErr != nil {
			response.ErrorFrom(c, infraerrors.InternalServer("TWO_FACTOR_SESSION_FAILED", "failed to create two-factor session"))
			return true
		}
		if factors[0] == service.FactorPasskey && h.passkeys == nil {
			_ = h.totpService.DeleteLoginSession(c.Request.Context(), tempToken)
			response.ErrorFrom(c, service.ErrTwoFactorPasskeyUnavailable)
			return true
		}
		if subsiteTenant := h.pendingOAuthSubsiteTenant(c.Request.Context(), session); subsiteTenant != nil && subsiteTenant.IsActive() {
			if ctxTenant, ok := service.SubsiteTenantFromContext(c.Request.Context()); !ok || ctxTenant == nil || ctxTenant.ID != subsiteTenant.ID {
				h.attachTotpLoginSubsiteHandoff(c.Request.Context(), tempToken, subsiteTenant, session.RedirectTo, session.ProviderType)
			}
		}
		if pendingSvc, svcErr := h.pendingIdentityService(); svcErr == nil {
			_, _ = pendingSvc.ConsumeBrowserSession(c.Request.Context(), session.SessionToken, session.BrowserSessionKey)
		}
		if clearCookies != nil {
			clearCookies()
		}
		markAuthAuditChallenge(c, user.ID, user.Email)
		h.respondLoginFactorChallenge(c, tempToken, user, user.Email, factors, nil, factors)
		return true
	}

	provider := firstNonEmpty(
		pendingSessionStringValue(session.LocalFlowState, oauthSubsiteHandoffReadyProviderStateKey),
		strings.TrimSpace(expectedProvider),
		strings.TrimSpace(session.ProviderType),
	)
	var tokenPair *service.TokenPair
	if !h.requiresCrossOriginSubsiteHandoff(c.Request.Context(), session) {
		tokenPair, err = h.authService.GenerateTokenPair(c.Request.Context(), user, "")
		if err != nil {
			response.ErrorFrom(c, service.ErrServiceUnavailable)
			return true
		}
	}
	if h.finishSubsiteHandoffAndConsume(c, session, user, provider, tokenPair, clearCookies) {
		markAuthAuditSuccess(c, user.ID, user.Email)
		h.authService.RecordSuccessfulLogin(c.Request.Context(), user.ID)
	}
	return true
}

func applyPendingOAuthAdoption(
	ctx context.Context,
	client *dbent.Client,
	authService *service.AuthService,
	userService *service.UserService,
	session *service.PendingAuthSession,
	decision *service.IdentityAdoptionDecision,
	overrideUserID *int64,
) error {
	return applyPendingOAuthBinding(
		ctx,
		client,
		authService,
		userService,
		session,
		decision,
		overrideUserID,
		false,
		strings.EqualFold(strings.TrimSpace(session.Intent), "bind_current_user"),
	)
}

func applySuggestedProfileToCompletionResponse(payload map[string]any, upstream map[string]any) {
	if len(payload) == 0 || len(upstream) == 0 {
		return
	}

	displayName := pendingSessionStringValue(upstream, "suggested_display_name")
	avatarURL := pendingSessionStringValue(upstream, "suggested_avatar_url")

	if displayName != "" {
		if _, exists := payload["suggested_display_name"]; !exists {
			payload["suggested_display_name"] = displayName
		}
	}
	if avatarURL != "" {
		if _, exists := payload["suggested_avatar_url"]; !exists {
			payload["suggested_avatar_url"] = avatarURL
		}
	}
	if displayName != "" || avatarURL != "" {
		payload["adoption_required"] = true
	}
}

func pendingOAuthIdentityExistsForUser(
	ctx context.Context,
	client *dbent.Client,
	session *service.PendingAuthSession,
	userID int64,
) (bool, error) {
	if client == nil || session == nil || userID <= 0 {
		return false, nil
	}

	providerType := strings.TrimSpace(session.ProviderType)
	providerKey := strings.TrimSpace(session.ProviderKey)
	providerSubjectHash, providerSubjectPlaintext := func() (string, string) {
		_, hashValue, plaintext := pendingSessionProviderSubject(session)
		return hashValue, plaintext
	}()
	if providerType == "" || (providerSubjectHash == "" && providerSubjectPlaintext == "") {
		return false, nil
	}

	var providerKeys []string
	if strings.EqualFold(providerType, "wechat") {
		providerKeys = wechatCompatibleProviderKeys(providerKey)
	} else if providerKey != "" {
		providerKeys = []string{providerKey}
	}

	count, err := service.CountAuthIdentitiesForUser(
		ctx,
		client,
		userID,
		providerType,
		providerKeys,
		service.NewAuthIdentitySubjectHashMatch(providerType, providerSubjectHash, providerSubjectPlaintext),
	)
	if err != nil {
		return false, infraerrors.InternalServer("AUTH_IDENTITY_LOOKUP_FAILED", "failed to inspect auth identity ownership").WithCause(err)
	}
	if count > 0 {
		return true, nil
	}
	if strings.EqualFold(providerType, "wechat") {
		legacyChannelSubject := strings.TrimSpace(pendingSessionStringValue(session.UpstreamIdentityClaims, "channel_subject"))
		if legacyChannelSubject == "" {
			if sealed := pendingSessionStringValue(session.UpstreamIdentityClaims, "channel_subject_sealed"); sealed != "" {
				legacyChannelSubject = service.PendingAuthSubjectPlaintext(sealed)
			}
		}
		channelSubjectIdentityHash := strings.TrimSpace(pendingSessionStringValue(session.UpstreamIdentityClaims, "channel_subject_identity_hash"))
		if channelSubjectIdentityHash == "" && legacyChannelSubject != "" {
			channelSubjectIdentityHash = service.HashAuthIdentitySubject(providerType, legacyChannelSubject)
		}
		if channelSubjectIdentityHash != "" && channelSubjectIdentityHash != providerSubjectHash {
			legacyCount, legacyErr := service.CountAuthIdentitiesForUser(
				ctx,
				client,
				userID,
				providerType,
				providerKeys,
				service.NewAuthIdentitySubjectHashMatch(providerType, channelSubjectIdentityHash, legacyChannelSubject),
			)
			if legacyErr != nil {
				return false, infraerrors.InternalServer("AUTH_IDENTITY_LOOKUP_FAILED", "failed to inspect auth identity ownership").WithCause(legacyErr)
			}
			if legacyCount > 0 {
				return true, nil
			}
		}

		channel := strings.TrimSpace(pendingSessionStringValue(session.UpstreamIdentityClaims, "channel"))
		channelAppID := strings.TrimSpace(pendingSessionStringValue(session.UpstreamIdentityClaims, "channel_app_id"))
		channelSubjectHash := strings.TrimSpace(pendingSessionStringValue(session.UpstreamIdentityClaims, "channel_subject_hash"))
		if channelSubjectHash == "" && legacyChannelSubject != "" {
			channelSubjectHash = service.HashAuthChannelSubject(providerType, legacyChannelSubject)
		}
		if channel != "" && channelAppID != "" && (channelSubjectHash != "" || legacyChannelSubject != "") {
			channelRecords, chErr := service.ListAuthIdentityChannelsWithIdentity(
				ctx,
				client,
				providerType,
				providerKeys,
				channel,
				channelAppID,
				service.NewAuthChannelSubjectHashMatch(providerType, channelSubjectHash, legacyChannelSubject),
			)
			if chErr != nil {
				return false, infraerrors.InternalServer("AUTH_IDENTITY_CHANNEL_LOOKUP_FAILED", "failed to inspect auth identity channel ownership").WithCause(chErr)
			}
			for _, rec := range channelRecords {
				if rec != nil && rec.Identity != nil && rec.Identity.UserID == userID {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

func (h *AuthHandler) shouldSkipPendingOAuthAdoptionPrompt(
	ctx context.Context,
	session *service.PendingAuthSession,
	payload map[string]any,
) (bool, error) {
	if session == nil || len(payload) == 0 {
		return false, nil
	}
	if !pendingOAuthCompletionCanIssueTokenPair(session, payload) {
		return false, nil
	}
	if pendingSessionStringValue(session.UpstreamIdentityClaims, "suggested_display_name") == "" &&
		pendingSessionStringValue(session.UpstreamIdentityClaims, "suggested_avatar_url") == "" {
		return false, nil
	}

	return pendingOAuthIdentityExistsForUser(ctx, h.entClient(), session, *session.TargetUserID)
}

func readPendingOAuthBrowserSession(c *gin.Context, h *AuthHandler) (*service.AuthPendingIdentityService, *service.PendingAuthSession, func(), error) {
	secureCookie := h.isRequestHTTPS(c)
	clearCookies := func() {
		clearOAuthPendingSessionCookie(c, secureCookie)
		clearOAuthPendingBrowserCookie(c, secureCookie)
	}

	sessionToken, err := readOAuthPendingSessionCookie(c)
	if err != nil || strings.TrimSpace(sessionToken) == "" {
		clearCookies()
		return nil, nil, clearCookies, service.ErrPendingAuthSessionNotFound
	}
	browserSessionKey, err := readOAuthPendingBrowserCookie(c)
	if err != nil || strings.TrimSpace(browserSessionKey) == "" {
		clearCookies()
		return nil, nil, clearCookies, service.ErrPendingAuthBrowserMismatch
	}

	svc, err := h.pendingIdentityService()
	if err != nil {
		clearCookies()
		return nil, nil, clearCookies, err
	}

	session, err := svc.GetBrowserSession(c.Request.Context(), sessionToken, browserSessionKey)
	if err != nil {
		clearCookies()
		return nil, nil, clearCookies, err
	}

	return svc, session, clearCookies, nil
}

func (h *AuthHandler) consumePendingOAuthSessionOnLogout(c *gin.Context) {
	if c == nil || c.Request == nil {
		return
	}

	sessionToken, err := readOAuthPendingSessionCookie(c)
	if err != nil || strings.TrimSpace(sessionToken) == "" {
		return
	}
	browserSessionKey, err := readOAuthPendingBrowserCookie(c)
	if err != nil || strings.TrimSpace(browserSessionKey) == "" {
		return
	}

	svc, err := h.pendingIdentityService()
	if err != nil {
		return
	}
	_, _ = svc.ConsumeBrowserSession(c.Request.Context(), sessionToken, browserSessionKey)
}

func clearOAuthLogoutCookies(c *gin.Context, secureCookie bool) {
	present := presentRequestCookieNames(c)
	if len(present) == 0 {
		return
	}
	hasCookie := func(name string) bool {
		_, ok := present[name]
		return ok
	}

	if hasCookie(oauthPendingSessionCookieName) {
		clearOAuthPendingSessionCookie(c, secureCookie)
	}
	if hasCookie(oauthPendingBrowserCookieName) {
		clearOAuthPendingBrowserCookie(c, secureCookie)
	}
	if hasCookie(oauthBindAccessTokenCookieName) {
		clearOAuthBindAccessTokenCookie(c, secureCookie)
	}

	for _, name := range []string{
		linuxDoOAuthStateCookieName,
		linuxDoOAuthVerifierCookie,
		linuxDoOAuthRedirectCookie,
		linuxDoOAuthIntentCookieName,
		linuxDoOAuthBindUserCookieName,
	} {
		if hasCookie(name) {
			clearOAuthScopedCookie(c, linuxDoOAuthCookiePath, name, secureCookie)
		}
	}

	for _, name := range []string{
		oidcOAuthStateCookieName,
		oidcOAuthVerifierCookie,
		oidcOAuthRedirectCookie,
		oidcOAuthNonceCookie,
		oidcOAuthIntentCookieName,
		oidcOAuthBindUserCookieName,
	} {
		if hasCookie(name) {
			clearOAuthScopedCookie(c, oidcOAuthCookiePath, name, secureCookie)
		}
	}

	for _, name := range []string{
		wechatOAuthStateCookieName,
		wechatOAuthRedirectCookieName,
		wechatOAuthIntentCookieName,
		wechatOAuthModeCookieName,
		wechatOAuthBindUserCookieName,
	} {
		if hasCookie(name) {
			clearOAuthScopedCookie(c, wechatOAuthCookiePath, name, secureCookie)
		}
	}

	for _, name := range []string{
		wechatPaymentOAuthStateName,
		wechatPaymentOAuthRedirect,
		wechatPaymentOAuthContextName,
		wechatPaymentOAuthScope,
	} {
		if hasCookie(name) {
			clearOAuthScopedCookie(c, wechatPaymentOAuthCookiePath, name, secureCookie)
		}
	}
}

func buildPendingOAuthSessionStatusPayload(session *service.PendingAuthSession) gin.H {
	completionResponse := normalizePendingOAuthCompletionResponse(mergePendingCompletionResponse(session, nil))
	payload := gin.H{
		"auth_result": "pending_session",
		"provider":    strings.TrimSpace(session.ProviderType),
		"intent":      strings.TrimSpace(session.Intent),
	}
	for key, value := range completionResponse {
		payload[key] = value
	}
	if email := strings.TrimSpace(session.ResolvedEmail); email != "" {
		payload["email"] = email
	}
	return payload
}

func normalizePendingOAuthCompletionResponse(payload map[string]any) map[string]any {
	normalized := clonePendingMap(payload)
	for _, key := range []string{"access_token", "refresh_token", "expires_in", "token_type"} {
		delete(normalized, key)
	}
	step := strings.ToLower(strings.TrimSpace(pendingSessionStringValue(normalized, "step")))
	// 把多种 choice 别名归一为 oauthPendingChoiceStep；bind_login_required 是独立终态
	// （前端渲染 needsBindLogin 而非 needsChooser），故不能并入归一化列表。
	switch step {
	case "choice", "choose_account_action", "choose_account", "choose", "email_required":
		normalized["step"] = oauthPendingChoiceStep
	}
	if strings.EqualFold(strings.TrimSpace(pendingSessionStringValue(normalized, "step")), oauthPendingChoiceStep) {
		normalized["adoption_required"] = true
	}
	if _, exists := normalized["adoption_required"]; !exists {
		if _, hasChoiceFields := normalized["email_binding_required"]; hasChoiceFields {
			normalized["adoption_required"] = true
		}
	}
	return normalized
}

func pendingOAuthChoiceCompletionResponse(session *service.PendingAuthSession, email string) map[string]any {
	response := mergePendingCompletionResponse(session, map[string]any{
		"step":                      oauthPendingChoiceStep,
		"adoption_required":         true,
		"force_email_on_signup":     true,
		"email_binding_required":    true,
		"existing_account_bindable": true,
	})
	if email = strings.TrimSpace(email); email != "" {
		response["email"] = email
		response["resolved_email"] = email
	}
	return response
}

func (h *AuthHandler) transitionPendingOAuthAccountToChoiceState(
	c *gin.Context,
	client *dbent.Client,
	session *service.PendingAuthSession,
	targetUser *service.User,
	email string,
) (*service.PendingAuthSession, error) {
	completionResponse := pendingOAuthChoiceCompletionResponse(session, email)
	var targetUserID *int64
	if targetUser != nil && targetUser.ID > 0 {
		targetUserID = &targetUser.ID
	}
	session, err := updatePendingOAuthSessionProgress(
		c.Request.Context(),
		client,
		session,
		strings.TrimSpace(session.Intent),
		email,
		targetUserID,
		completionResponse,
	)
	if err != nil {
		return nil, infraerrors.InternalServer("PENDING_AUTH_SESSION_UPDATE_FAILED", "failed to update pending oauth session").WithCause(err)
	}
	return session, nil
}

func pendingSessionInt64Value(values map[string]any, key string) (int64, bool) {
	if len(values) == 0 {
		return 0, false
	}
	raw, ok := values[key]
	if !ok || raw == nil {
		return 0, false
	}
	switch v := raw.(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case float64:
		return int64(v), true
	case json.Number:
		if parsed, err := v.Int64(); err == nil {
			return parsed, true
		}
	case string:
		if parsed, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			return parsed, true
		}
	}
	return 0, false
}

func pendingOAuthRequiresBindAfter2FA(session *service.PendingAuthSession) bool {
	if session == nil || len(session.LocalFlowState) == 0 {
		return false
	}
	v, ok := session.LocalFlowState[oauthPendingBindAfter2FAStateKey].(bool)
	return ok && v
}

func pendingOAuthRequiresPostLoginSyncAfter2FA(session *service.PendingAuthSession) bool {
	if session == nil || len(session.LocalFlowState) == 0 {
		return false
	}
	v, ok := session.LocalFlowState[oauthPendingPostLoginSyncAfter2FAStateKey].(bool)
	return ok && v
}

func (h *AuthHandler) checkBindLoginRateLimit(c *gin.Context, email string) bool {
	if h == nil || h.bindLoginLimiter == nil {
		return true
	}
	clientIP := ip.GetClientIP(c)
	normalizedEmail := strings.ToLower(strings.TrimSpace(email))
	emailDigest := sha256.Sum256([]byte(normalizedEmail))
	key := "oauth-bind-login:ip-email:" + clientIP + ":" + hex.EncodeToString(emailDigest[:8])
	allowed, retryAfter, err := h.bindLoginLimiter(c.Request.Context(), key, 10, time.Minute)
	if err != nil {
		response.ErrorFrom(c, infraerrors.ServiceUnavailable("RATE_LIMIT_UNAVAILABLE", "rate limit service unavailable"))
		return false
	}
	if !allowed {
		if retryAfter > 0 {
			sec := int(retryAfter.Seconds())
			if sec < 1 {
				sec = 1
			}
			c.Header("Retry-After", strconv.Itoa(sec))
		}
		response.ErrorFrom(c, infraerrors.TooManyRequests("RATE_LIMIT_EXCEEDED", "Too many requests. Please try again later."))
		return false
	}
	return true
}

func (h *AuthHandler) bindPendingOAuthLogin(c *gin.Context, provider string) {
	var req bindPendingOAuthLoginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	pendingSvc, session, clearCookies, err := readPendingOAuthBrowserSession(c, h)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if strings.TrimSpace(provider) != "" && !strings.EqualFold(strings.TrimSpace(session.ProviderType), provider) {
		response.BadRequest(c, "Pending oauth session provider mismatch")
		return
	}
	if h.tryResumeCommittedSubsiteHandoff(c, session, provider, clearCookies) {
		return
	}
	markAuthAuditProvider(c, pendingOAuthAuditProvider(provider, session.ProviderType))
	markAuthAuditEmail(c, req.Email)

	if !h.checkBindLoginRateLimit(c, req.Email) {
		return
	}

	pendingCtx, err := h.applyPendingOAuthSubsiteContext(c.Request.Context(), session)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	captchaCtx := h.pendingOAuthCaptchaContext(c, session, pendingCtx)
	proof := captchaProof(req.TurnstileToken, req.TencentCaptchaTicket, req.TencentCaptchaRandstr)
	if err := h.authService.VerifyCaptcha(captchaCtx, proof, ip.GetClientIP(c)); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	user, err := h.authService.ValidatePasswordCredentials(c.Request.Context(), strings.TrimSpace(req.Email), req.Password)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if session.TargetUserID != nil && *session.TargetUserID > 0 && user.ID != *session.TargetUserID {
		response.ErrorFrom(c, infraerrors.Conflict("PENDING_AUTH_TARGET_USER_MISMATCH", "pending oauth session must be completed by the targeted user"))
		return
	}
	if err := h.ensureLoginPolicyAllowsUser(pendingCtx, user); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	decision, err := h.ensurePendingOAuthAdoptionDecision(c, session.ID, req.adoptionDecision())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	// 绑定已有账户登录同样必须与密码登录同口径（TOTP / Passkey / 双因子），
	// 缺失依赖或策略读取失败一律 fail-closed（503），不能静默跳过二次验证。
	if h.totpService == nil || h.settingSvc == nil {
		response.ErrorFrom(c, service.ErrTwoFactorPolicyUnavailable)
		return
	}
	factors, err := h.totpService.LoginRequiredFactors(pendingCtx, user)
	if err != nil {
		response.ErrorFrom(c, service.ErrTwoFactorPolicyUnavailable)
		return
	}
	if len(factors) > 0 {
		tempToken, err := h.totpService.CreateLoginSessionForFactors(
			c.Request.Context(),
			user.ID,
			user.Email,
			factors,
			nil,
			&service.PendingOAuthBindLoginSession{
				PendingSessionToken: session.SessionToken,
				BrowserSessionKey:   session.BrowserSessionKey,
			},
		)
		if err != nil {
			response.InternalError(c, "Failed to create 2FA session")
			return
		}
		if factors[0] == service.FactorPasskey && h.passkeys == nil {
			_ = h.totpService.DeleteLoginSession(c.Request.Context(), tempToken)
			response.ErrorFrom(c, service.ErrTwoFactorPasskeyUnavailable)
			return
		}
		if subsiteTenant := h.pendingOAuthSubsiteTenant(c.Request.Context(), session); subsiteTenant != nil && subsiteTenant.IsActive() {
			if ctxTenant, ok := service.SubsiteTenantFromContext(c.Request.Context()); !ok || ctxTenant == nil || ctxTenant.ID != subsiteTenant.ID {
				h.attachTotpLoginSubsiteHandoff(c.Request.Context(), tempToken, subsiteTenant, session.RedirectTo, session.ProviderType)
			}
		}
		// 审计：OAuth 绑定登录被 2FA 拦下（挑战下发，未签发会话）。
		markAuthAuditChallenge(c, user.ID, user.Email)
		h.respondLoginFactorChallenge(c, tempToken, user, user.Email, factors, nil, factors)
		return
	}
	crossOriginHandoff := h.requiresCrossOriginSubsiteHandoff(c.Request.Context(), session)
	if crossOriginHandoff {
		if err := applyPendingOAuthBindingForSubsiteHandoff(c.Request.Context(), h.entClient(), h.authService, h.userService, session, decision, user.ID, strings.TrimSpace(session.ProviderType), true, true); err != nil {
			if errors.Is(err, service.ErrPendingAuthSessionConsumed) ||
				errors.Is(err, service.ErrPendingAuthSessionExpired) ||
				errors.Is(err, service.ErrPendingAuthSessionNotFound) {
				clearCookies()
			}
			respondPendingOAuthBindingApplyError(c, err)
			return
		}
		_ = pendingSvc
		h.maybeSyncDingTalkAfterLogin(c.Request.Context(), session, user.ID)
		tokenPair, err := h.authService.GenerateTokenPair(c.Request.Context(), user, "")
		if err != nil {
			response.InternalError(c, "Failed to generate token pair")
			return
		}
		if h.finishSubsiteHandoffAndConsume(c, session, user, strings.TrimSpace(session.ProviderType), tokenPair, clearCookies) {
			markAuthAuditSuccess(c, user.ID, user.Email)
			h.authService.RecordSuccessfulLogin(c.Request.Context(), user.ID)
		}
		return
	}
	if err := applyPendingOAuthBindingAndConsumeSession(c.Request.Context(), h.entClient(), h.authService, h.userService, session, decision, user.ID, true, true); err != nil {
		if errors.Is(err, service.ErrPendingAuthSessionConsumed) ||
			errors.Is(err, service.ErrPendingAuthSessionExpired) ||
			errors.Is(err, service.ErrPendingAuthSessionNotFound) {
			clearCookies()
		}
		respondPendingOAuthBindingApplyError(c, err)
		return
	}
	_ = pendingSvc

	markAuthAuditSuccess(c, user.ID, user.Email)
	h.authService.RecordSuccessfulLogin(c.Request.Context(), user.ID)
	// bindPendingOAuthLogin = 绑定已有账户登录，不动 users.username（用户已有自己的名字）
	h.maybeSyncDingTalkAfterLogin(c.Request.Context(), session, user.ID)
	tokenPair, err := h.authService.GenerateTokenPair(c.Request.Context(), user, "")
	if err != nil {
		clearCookies()
		response.InternalError(c, "Failed to generate token pair")
		return
	}

	clearCookies()
	h.writeOAuthTokenPairWithSubsiteHandoff(c, session, user, strings.TrimSpace(session.ProviderType), tokenPair)
}

func respondPendingOAuthBindingApplyError(c *gin.Context, err error) {
	if code := infraerrors.Code(err); code >= http.StatusBadRequest && code < http.StatusInternalServerError {
		response.ErrorFrom(c, err)
		return
	}
	response.ErrorFrom(c, infraerrors.InternalServer("PENDING_AUTH_BIND_APPLY_FAILED", "failed to bind pending oauth identity").WithCause(err))
}

func (h *AuthHandler) createPendingOAuthAccount(c *gin.Context, provider string) {
	var req createPendingOAuthAccountRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	_, session, clearCookies, err := readPendingOAuthBrowserSession(c, h)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if h.tryResumeCommittedSubsiteHandoff(c, session, provider, clearCookies) {
		return
	}
	if err := ensurePendingOAuthCompleteRegistrationSession(session); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if strings.TrimSpace(provider) != "" && !strings.EqualFold(strings.TrimSpace(session.ProviderType), provider) {
		response.BadRequest(c, "Pending oauth session provider mismatch")
		return
	}
	markAuthAuditProvider(c, pendingOAuthAuditProvider(provider, session.ProviderType))

	client := h.entClient()
	if client == nil {
		response.ErrorFrom(c, infraerrors.ServiceUnavailable("PENDING_AUTH_NOT_READY", "pending auth service is not ready"))
		return
	}

	email := strings.TrimSpace(strings.ToLower(req.Email))
	markAuthAuditEmail(c, email)
	existingUser, err := findUserByNormalizedEmail(c.Request.Context(), client, email)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrUserNotFound):
			existingUser = nil
		case infraerrors.Code(err) >= http.StatusBadRequest && infraerrors.Code(err) < http.StatusInternalServerError:
			response.ErrorFrom(c, err)
			return
		default:
			response.ErrorFrom(c, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "service temporarily unavailable"))
			return
		}
	}
	if existingUser != nil {
		session, err = h.transitionPendingOAuthAccountToChoiceState(c, client, session, existingUser, email)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		c.JSON(http.StatusOK, buildPendingOAuthSessionStatusPayload(session))
		return
	}
	if err := h.ensureBackendModeAllowsNewUserLogin(c.Request.Context()); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	regCtx, err := h.applyPendingOAuthSubsiteContext(c.Request.Context(), session)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	regCtx = service.WithRegistrationClientIP(regCtx, ip.GetTrustedClientIP(c))
	captchaCtx := h.pendingOAuthCaptchaContext(c, session, regCtx)
	proof := captchaProof(req.TurnstileToken, req.TencentCaptchaTicket, req.TencentCaptchaRandstr)
	if err := h.authService.VerifyCaptcha(captchaCtx, proof, ip.GetClientIP(c)); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	tokenPair, user, err := h.authService.RegisterOAuthEmailAccount(
		regCtx,
		email,
		req.Password,
		strings.TrimSpace(req.VerifyCode),
		strings.TrimSpace(req.InvitationCode),
		strings.TrimSpace(session.ProviderType),
	)
	if err != nil {
		if errors.Is(err, service.ErrEmailExists) {
			existingUser, lookupErr := findUserByNormalizedEmail(c.Request.Context(), client, email)
			if lookupErr != nil {
				response.ErrorFrom(c, lookupErr)
				return
			}
			session, err = h.transitionPendingOAuthAccountToChoiceState(c, client, session, existingUser, email)
			if err != nil {
				response.ErrorFrom(c, err)
				return
			}
			c.JSON(http.StatusOK, buildPendingOAuthSessionStatusPayload(session))
			return
		}
		response.ErrorFrom(c, err)
		return
	}

	rollbackCreatedUser := func(originalErr error) bool {
		if user == nil || user.ID <= 0 {
			return false
		}
		if rollbackErr := h.authService.RollbackOAuthEmailAccountCreation(
			c.Request.Context(),
			user.ID,
			strings.TrimSpace(req.InvitationCode),
		); rollbackErr != nil {
			response.ErrorFrom(c, infraerrors.InternalServer(
				"PENDING_AUTH_ACCOUNT_ROLLBACK_FAILED",
				"failed to rollback pending oauth account creation",
			).WithCause(fmt.Errorf("original error: %w; rollback error: %v", originalErr, rollbackErr)))
			return true
		}
		user = nil
		return false
	}

	decision, err := h.ensurePendingOAuthAdoptionDecision(c, session.ID, req.adoptionDecision())
	if err != nil {
		if rollbackCreatedUser(err) {
			return
		}
		response.ErrorFrom(c, err)
		return
	}

	tx, err := client.Tx(regCtx)
	if err != nil {
		if rollbackCreatedUser(err) {
			return
		}
		response.ErrorFrom(c, infraerrors.InternalServer("PENDING_AUTH_BIND_APPLY_FAILED", "failed to bind pending oauth identity").WithCause(err))
		return
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(regCtx, tx)

	if err := applyPendingOAuthBinding(txCtx, client, h.authService, h.userService, session, decision, &user.ID, true, false); err != nil {
		_ = tx.Rollback()
		if rollbackCreatedUser(err) {
			return
		}
		respondPendingOAuthBindingApplyError(c, err)
		return
	}

	if err := h.authService.FinalizeOAuthEmailAccount(
		txCtx,
		user,
		strings.TrimSpace(req.InvitationCode),
		strings.TrimSpace(session.ProviderType),
		firstNonEmpty(strings.TrimSpace(req.AffCode), pendingOAuthAffiliateCode(session)),
	); err != nil {
		_ = tx.Rollback()
		if rollbackCreatedUser(err) {
			return
		}
		response.ErrorFrom(c, err)
		return
	}

	crossOriginHandoff := h.requiresCrossOriginSubsiteHandoff(c.Request.Context(), session)
	if crossOriginHandoff {
		if err := markPendingOAuthSubsiteHandoffReadyTx(txCtx, tx, session, user.ID, strings.TrimSpace(session.ProviderType)); err != nil {
			_ = tx.Rollback()
			if rollbackCreatedUser(err) {
				return
			}
			clearCookies()
			response.ErrorFrom(c, err)
			return
		}
	} else {
		if err := consumePendingOAuthBrowserSessionTx(txCtx, tx, session); err != nil {
			_ = tx.Rollback()
			if rollbackCreatedUser(err) {
				return
			}
			clearCookies()
			response.ErrorFrom(c, err)
			return
		}
	}

	if pendingOAuthCreateAccountPreCommitHook != nil {
		if err := pendingOAuthCreateAccountPreCommitHook(txCtx, session); err != nil {
			_ = tx.Rollback()
			if rollbackCreatedUser(err) {
				return
			}
			respondPendingOAuthBindingApplyError(c, err)
			return
		}
	}

	if err := tx.Commit(); err != nil {
		if rollbackCreatedUser(err) {
			return
		}
		response.ErrorFrom(c, infraerrors.InternalServer("PENDING_AUTH_BIND_APPLY_FAILED", "failed to bind pending oauth identity").WithCause(err))
		return
	}
	if h.subsiteService != nil && user != nil && user.ID > 0 {
		h.subsiteService.InvalidateUserSubsiteCache(user.ID)
	}

	h.authService.ApplyOAuthSignupPromoCode(c.Request.Context(), user.ID, pendingOAuthPromoCode(session))
	// createPendingOAuthAccount = 注册新账户，需要把钉钉昵称同步到 users.username 作为初始值
	h.maybeSyncDingTalkAfterRegistration(c.Request.Context(), session, user.ID)
	if crossOriginHandoff {
		if h.finishSubsiteHandoffAndConsume(c, session, user, strings.TrimSpace(session.ProviderType), tokenPair, clearCookies) {
			markAuthAuditSuccess(c, user.ID, user.Email)
			h.authService.RecordSuccessfulLogin(c.Request.Context(), user.ID)
		}
		return
	}
	markAuthAuditSuccess(c, user.ID, user.Email)
	h.authService.RecordSuccessfulLogin(c.Request.Context(), user.ID)
	clearCookies()
	h.writeOAuthTokenPairWithSubsiteHandoff(c, session, user, strings.TrimSpace(session.ProviderType), tokenPair)
}

// ExchangePendingOAuthCompletion redeems a pending OAuth browser session into a frontend-safe payload.
// POST /api/v1/auth/oauth/pending/exchange
func (h *AuthHandler) ExchangePendingOAuthCompletion(c *gin.Context) {
	secureCookie := h.isRequestHTTPS(c)
	clearCookies := func() {
		clearOAuthPendingSessionCookie(c, secureCookie)
		clearOAuthPendingBrowserCookie(c, secureCookie)
	}
	adoptionDecision, err := bindOptionalOAuthAdoptionDecision(c)
	if err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	sessionToken, err := readOAuthPendingSessionCookie(c)
	if err != nil || strings.TrimSpace(sessionToken) == "" {
		clearCookies()
		response.ErrorFrom(c, service.ErrPendingAuthSessionNotFound)
		return
	}
	browserSessionKey, err := readOAuthPendingBrowserCookie(c)
	if err != nil || strings.TrimSpace(browserSessionKey) == "" {
		clearCookies()
		response.ErrorFrom(c, service.ErrPendingAuthBrowserMismatch)
		return
	}

	svc, err := h.pendingIdentityService()
	if err != nil {
		clearCookies()
		response.ErrorFrom(c, err)
		return
	}

	session, err := svc.GetBrowserSession(c.Request.Context(), sessionToken, browserSessionKey)
	if err != nil {
		clearCookies()
		response.ErrorFrom(c, err)
		return
	}
	if h.tryResumeCommittedSubsiteHandoff(c, session, "", clearCookies) {
		return
	}
	// 审计：pending 兑换无法从路径判断渠道，用 session 里的真实 provider 回填。
	markAuthAuditProvider(c, pendingOAuthAuditProvider("", session.ProviderType))
	markAuthAuditEmail(c, session.ResolvedEmail)

	payload, ok := readCompletionResponse(session.LocalFlowState)
	if !ok {
		clearCookies()
		response.ErrorFrom(c, infraerrors.InternalServer("PENDING_AUTH_COMPLETION_INVALID", "pending auth completion payload is invalid"))
		return
	}
	payload = normalizePendingOAuthCompletionResponse(payload)
	if strings.TrimSpace(session.RedirectTo) != "" {
		if _, exists := payload["redirect"]; !exists {
			payload["redirect"] = session.RedirectTo
		}
	}
	applySuggestedProfileToCompletionResponse(payload, session.UpstreamIdentityClaims)

	pendingCtx, err := h.applyPendingOAuthSubsiteContext(c.Request.Context(), session)
	if err != nil {
		clearCookies()
		response.ErrorFrom(c, err)
		return
	}
	canIssueTokenPair := pendingOAuthCompletionCanIssueTokenPair(session, payload)
	var loginUser *service.User
	if canIssueTokenPair {
		loginUser, err = h.userService.GetByID(c.Request.Context(), *session.TargetUserID)
		if err != nil {
			clearCookies()
			response.ErrorFrom(c, err)
			return
		}
		if err := ensureLoginUserActive(loginUser); err != nil {
			clearCookies()
			response.ErrorFrom(c, err)
			return
		}
		if err := h.ensureLoginPolicyAllowsUser(pendingCtx, loginUser); err != nil {
			clearCookies()
			response.ErrorFrom(c, err)
			return
		}
		// 身份已绑定就直接签会话的路径同样不能绕过登录二次验证
		// （GitHub / Google / LinuxDo / 钉钉 / 微信 / OIDC 等第三方登录共用此兑换接口），
		// 统一走 LoginRequiredFactors（覆盖 TOTP / Passkey / 双因子），缺失依赖或读取失败 fail-closed。
		if h.totpService == nil || h.settingSvc == nil {
			clearCookies()
			response.ErrorFrom(c, infraerrors.ServiceUnavailable("TWO_FACTOR_UNAVAILABLE", "two-factor verification is unavailable"))
			return
		}
		factors, factorErr := h.totpService.LoginRequiredFactors(pendingCtx, loginUser)
		if factorErr != nil {
			clearCookies()
			response.ErrorFrom(c, infraerrors.ServiceUnavailable("TWO_FACTOR_UNAVAILABLE", "two-factor verification is unavailable"))
			return
		}
		if len(factors) > 0 {
			var pendingBind *service.PendingOAuthBindLoginSession
			if pendingOAuthRequiresBindAfter2FA(session) || pendingOAuthRequiresPostLoginSyncAfter2FA(session) {
				pendingBind = &service.PendingOAuthBindLoginSession{
					PendingSessionToken: session.SessionToken,
					BrowserSessionKey:   session.BrowserSessionKey,
				}
			}
			tempToken, err := h.totpService.CreateLoginSessionForFactors(
				c.Request.Context(),
				loginUser.ID,
				loginUser.Email,
				factors,
				nil,
				pendingBind,
			)
			if err != nil {
				clearCookies()
				response.ErrorFrom(c, infraerrors.InternalServer("TWO_FACTOR_SESSION_FAILED", "failed to create two-factor session"))
				return
			}
			if subsiteTenant := h.pendingOAuthSubsiteTenant(c.Request.Context(), session); subsiteTenant != nil && subsiteTenant.IsActive() {
				if ctxTenant, ok := service.SubsiteTenantFromContext(c.Request.Context()); !ok || ctxTenant == nil || ctxTenant.ID != subsiteTenant.ID {
					h.attachTotpLoginSubsiteHandoff(c.Request.Context(), tempToken, subsiteTenant, session.RedirectTo, session.ProviderType)
				}
			}
			next := factors[0]
			if next == service.FactorPasskey {
				if tenant, ok := service.SubsiteTenantFromContext(c.Request.Context()); ok && tenant != nil && tenant.IsActive() {
					_ = h.totpService.DeleteLoginSession(c.Request.Context(), tempToken)
					clearCookies()
					response.ErrorFrom(c, service.ErrTwoFactorPasskeyUnavailable)
					return
				}
				if h.passkeys == nil {
					_ = h.totpService.DeleteLoginSession(c.Request.Context(), tempToken)
					clearCookies()
					response.ErrorFrom(c, service.ErrTwoFactorPasskeyUnavailable)
					return
				}
				assertion, passkeySessionToken, pkErr := h.passkeys.BeginLoginForUser(
					c.Request.Context(), loginUser.ID, service.PasskeySessionKindLogin2FA)
				if pkErr != nil {
					_ = h.totpService.DeleteLoginSession(c.Request.Context(), tempToken)
					clearCookies()
					response.ErrorFrom(c, pkErr)
					return
				}
				payload["passkey_session_token"] = passkeySessionToken
				payload["passkey_options"] = assertion
			}
			// 仅对已绑定的身份立即消费 pending 会话；未绑定身份（pending_bind_after_2fa）
			// 保持 pending 会话未消费，留待全部 2FA 因子通过后由 finalizePendingOAuthBindOn2FAComplete 原子落库并消费。
			if pendingBind == nil {
				if _, err := svc.ConsumeBrowserSession(c.Request.Context(), sessionToken, browserSessionKey); err != nil {
					_ = h.totpService.DeleteLoginSession(c.Request.Context(), tempToken)
					clearCookies()
					response.ErrorFrom(c, err)
					return
				}
			}
			payload["requires_2fa"] = true
			payload["temp_token"] = tempToken
			payload["user_email_masked"] = service.MaskEmail(loginUser.Email)
			payload["required_factors"] = service.FactorStrings(factors)
			payload["passed_factors"] = []string{}
			payload["next_factor"] = next.String()
			servermiddleware.SetAuditExtra(c, map[string]any{
				"two_factor_required_factors": strings.Join(service.FactorStrings(factors), ","),
				"two_factor_next_factor":      next.String(),
			})
			// 审计：2FA 挑战下发（第三方登录不能绕过二次验证）。
			markAuthAuditChallenge(c, loginUser.ID, loginUser.Email)
			clearCookies()
			response.Success(c, payload)
			return
		}
	}
	skipAdoptionPrompt, err := h.shouldSkipPendingOAuthAdoptionPrompt(c.Request.Context(), session, payload)
	if err != nil {
		clearCookies()
		response.ErrorFrom(c, err)
		return
	}
	if skipAdoptionPrompt {
		delete(payload, "adoption_required")
	}

	if pendingSessionWantsInvitation(payload) {
		if adoptionDecision.hasDecision() {
			decision, err := h.upsertPendingOAuthAdoptionDecision(c, session.ID, adoptionDecision)
			if err != nil {
				response.ErrorFrom(c, err)
				return
			}
			_ = decision
		}
		markAuthAuditPending(c, "invitation_required")
		response.Success(c, payload)
		return
	}
	if pendingSessionRequiresEmailCompletion(payload) {
		markAuthAuditPending(c, "email_completion")
		response.Success(c, payload)
		return
	}
	if pendingSessionRequiresBindLogin(payload) {
		markAuthAuditPending(c, "bind_login_required")
		response.Success(c, payload)
		return
	}
	// ─── 安全修复（账号接管 0day）────────────────────────────────────────────
	// 非终态 session（如 choose_account_action_required）的 TargetUserID 可能来自
	// 攻击者提交的他人邮箱：createPendingOAuthAccount / SendPendingOAuthVerifyCode
	// 发现邮箱已存在时会把本 session 指向该邮箱用户，全程无密码、无邮箱验证码、
	// 无账号所有权证明。若此时带着 adoption decision 继续执行，下方的
	// applyPendingOAuthAdoption 会把本 OAuth identity 直接绑定到 TargetUserID，
	// 攻击者随后再次 OAuth 登录即被系统识别为受害者本人（完整账号接管）。
	// 只有两类 session 允许在此处执行 adoption/binding：
	//   1. canIssueTokenPair == true —— 登录终态，identity 已安全绑定该用户；
	//   2. intent == bind_current_user —— 已登录用户主动发起绑定（绑定目标来自登录态 cookie）。
	// 其余状态一律只返回 payload，不绑定、不消费 session。
	if !canIssueTokenPair && !strings.EqualFold(strings.TrimSpace(session.Intent), oauthIntentBindCurrentUser) {
		markAuthAuditPending(c, "choice_required")
		response.Success(c, payload)
		return
	}
	// 主动绑定（bind_current_user）在最终落库绑定前必须复核目标用户的登录态是否已被吊销
	// （含 revoke-all-sessions / 改密 / 停用 / 后台模式），防止在途绑定流程逃逸吊销。
	if strings.EqualFold(strings.TrimSpace(session.Intent), oauthIntentBindCurrentUser) {
		if session.TargetUserID == nil || *session.TargetUserID <= 0 || h.userService == nil || h.authService == nil {
			clearCookies()
			response.ErrorFrom(c, infraerrors.Unauthorized("UNAUTHORIZED", "authentication required"))
			return
		}
		bindUser, bindErr := h.userService.GetByID(c.Request.Context(), *session.TargetUserID)
		if bindErr != nil {
			clearCookies()
			response.ErrorFrom(c, bindErr)
			return
		}
		if err := ensureLoginUserActive(bindUser); err != nil {
			clearCookies()
			response.ErrorFrom(c, err)
			return
		}
		if err := h.ensureLoginPolicyAllowsUser(pendingCtx, bindUser); err != nil {
			clearCookies()
			response.ErrorFrom(c, err)
			return
		}
		if recordedVersion, hasVer := pendingSessionInt64Value(session.LocalFlowState, oauthBindTokenVersionStateKey); hasVer && recordedVersion != bindUser.TokenVersion {
			_, _ = svc.ConsumeBrowserSession(c.Request.Context(), sessionToken, browserSessionKey)
			clearCookies()
			response.ErrorFrom(c, infraerrors.Unauthorized("TOKEN_REVOKED", "Token has been revoked"))
			return
		}
		bindIssuedAt := session.CreatedAt
		if recordedIAT, hasIAT := pendingSessionInt64Value(session.LocalFlowState, oauthBindTokenIssuedAtStateKey); hasIAT && recordedIAT > 0 {
			bindIssuedAt = time.Unix(recordedIAT, 0).UTC()
		}
		if h.authService.IsAccessTokenRevoked(c.Request.Context(), bindUser.ID, bindIssuedAt) {
			_, _ = svc.ConsumeBrowserSession(c.Request.Context(), sessionToken, browserSessionKey)
			clearCookies()
			response.ErrorFrom(c, infraerrors.Unauthorized("TOKEN_REVOKED", "Token has been revoked"))
			return
		}
	}
	if !adoptionDecision.hasDecision() {
		adoptionRequired, _ := payload["adoption_required"].(bool)
		if adoptionRequired {
			markAuthAuditPending(c, "adoption_required")
			response.Success(c, payload)
			return
		}
	}

	decisionReq := adoptionDecision
	if !decisionReq.hasDecision() {
		adoptDisplayName := false
		adoptAvatar := false
		decisionReq = oauthAdoptionDecisionRequest{
			AdoptDisplayName: &adoptDisplayName,
			AdoptAvatar:      &adoptAvatar,
		}
	}

	decision, err := h.ensurePendingOAuthAdoptionDecision(c, session.ID, decisionReq)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	targetUserID := int64(0)
	if session.TargetUserID != nil && *session.TargetUserID > 0 {
		targetUserID = *session.TargetUserID
	}
	forceBind := pendingOAuthRequiresBindAfter2FA(session)
	applyFirstBindDefaults := strings.EqualFold(strings.TrimSpace(session.Intent), oauthIntentBindCurrentUser) || forceBind
	deferConsumeForSubsiteHandoff := canIssueTokenPair && h.requiresCrossOriginSubsiteHandoff(c.Request.Context(), session)
	if targetUserID > 0 {
		if deferConsumeForSubsiteHandoff {
			if err := applyPendingOAuthBindingForSubsiteHandoff(
				c.Request.Context(),
				h.entClient(),
				h.authService,
				h.userService,
				session,
				decision,
				targetUserID,
				strings.TrimSpace(session.ProviderType),
				forceBind,
				applyFirstBindDefaults,
			); err != nil {
				if errors.Is(err, service.ErrPendingAuthSessionConsumed) ||
					errors.Is(err, service.ErrPendingAuthSessionExpired) ||
					errors.Is(err, service.ErrPendingAuthSessionNotFound) {
					clearCookies()
					response.ErrorFrom(c, err)
					return
				}
				response.ErrorFrom(c, infraerrors.InternalServer("PENDING_AUTH_ADOPTION_APPLY_FAILED", "failed to apply oauth profile adoption").WithCause(err))
				return
			}
		} else if err := applyPendingOAuthBindingAndConsumeSession(
			c.Request.Context(),
			h.entClient(),
			h.authService,
			h.userService,
			session,
			decision,
			targetUserID,
			forceBind,
			applyFirstBindDefaults,
		); err != nil {
			if errors.Is(err, service.ErrPendingAuthSessionConsumed) ||
				errors.Is(err, service.ErrPendingAuthSessionExpired) ||
				errors.Is(err, service.ErrPendingAuthSessionNotFound) {
				clearCookies()
				response.ErrorFrom(c, err)
				return
			}
			response.ErrorFrom(c, infraerrors.InternalServer("PENDING_AUTH_ADOPTION_APPLY_FAILED", "failed to apply oauth profile adoption").WithCause(err))
			return
		}
	} else {
		if err := applyPendingOAuthAdoption(c.Request.Context(), h.entClient(), h.authService, h.userService, session, decision, session.TargetUserID); err != nil {
			response.ErrorFrom(c, infraerrors.InternalServer("PENDING_AUTH_ADOPTION_APPLY_FAILED", "failed to apply oauth profile adoption").WithCause(err))
			return
		}
		if !deferConsumeForSubsiteHandoff {
			if _, err := svc.ConsumeBrowserSession(c.Request.Context(), sessionToken, browserSessionKey); err != nil {
				clearCookies()
				response.ErrorFrom(c, err)
				return
			}
		}
	}

	if canIssueTokenPair {
		tokenPair, err := h.authService.GenerateTokenPair(c.Request.Context(), loginUser, "")
		if err != nil {
			if !deferConsumeForSubsiteHandoff {
				clearCookies()
			}
			response.InternalError(c, "Failed to generate token pair")
			return
		}
		handedOff, handoffErr := h.attachSubsiteHandoffToPayload(c.Request.Context(), session, loginUser.ID, session.RedirectTo, session.ProviderType, payload)
		if handoffErr != nil {
			delete(payload, "access_token")
			delete(payload, "refresh_token")
			delete(payload, "expires_in")
			delete(payload, "token_type")
			if h.authService != nil && strings.TrimSpace(tokenPair.RefreshToken) != "" {
				_ = h.authService.RevokeRefreshToken(c.Request.Context(), tokenPair.RefreshToken)
			}
			if !deferConsumeForSubsiteHandoff {
				clearCookies()
			}
			response.ErrorFrom(c, handoffErr)
			return
		}
		if deferConsumeForSubsiteHandoff {
			if _, consumeErr := svc.ConsumeBrowserSession(c.Request.Context(), sessionToken, browserSessionKey); consumeErr != nil {
				delete(payload, "access_token")
				delete(payload, "refresh_token")
				delete(payload, "expires_in")
				delete(payload, "token_type")
				if h.authService != nil && strings.TrimSpace(tokenPair.RefreshToken) != "" {
					_ = h.authService.RevokeRefreshToken(c.Request.Context(), tokenPair.RefreshToken)
				}
				clearCookies()
				response.ErrorFrom(c, consumeErr)
				return
			}
		}
		if handedOff {
			if h.authService != nil && strings.TrimSpace(tokenPair.RefreshToken) != "" {
				_ = h.authService.RevokeRefreshToken(c.Request.Context(), tokenPair.RefreshToken)
			}
			delete(payload, "access_token")
			delete(payload, "refresh_token")
			delete(payload, "expires_in")
			delete(payload, "token_type")
		} else {
			payload["access_token"] = tokenPair.AccessToken
			payload["refresh_token"] = tokenPair.RefreshToken
			payload["expires_in"] = tokenPair.ExpiresIn
			payload["token_type"] = "Bearer"
		}
		h.authService.RecordSuccessfulLogin(c.Request.Context(), loginUser.ID)
		markAuthAuditSuccess(c, loginUser.ID, loginUser.Email)
		h.maybeSyncDingTalkAfterLogin(pendingCtx, session, loginUser.ID)
	} else {
		markAuthAuditPending(c, "binding_applied")
	}

	clearCookies()
	response.Success(c, payload)
}
