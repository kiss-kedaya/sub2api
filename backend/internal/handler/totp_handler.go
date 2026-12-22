package handler

import (
	"context"
	"log/slog"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// TotpHandler handles TOTP-related requests
type TotpHandler struct {
	totpService *service.TotpService
	// twoFactorLimiter 按账号维度限制 2FA 校验尝试（60s 滚动窗口 5 次）。
	twoFactorLimiter twoFactorRateLimiter
	// sessionFamilyLister 列举用户活跃会话族 ID，供 TOTP 关闭/重置/重绑后撤销全部会话的 step-up 授权。
	sessionFamilyLister func(ctx context.Context, userID int64) []string
}

// NewTotpHandler creates a new TotpHandler
func NewTotpHandler(totpService *service.TotpService) *TotpHandler {
	return &TotpHandler{
		totpService: totpService,
	}
}

// TotpStatusResponse represents the TOTP status response
type TotpStatusResponse struct {
	Enabled        bool   `json:"enabled"`
	EnabledAt      *int64 `json:"enabled_at,omitempty"` // Unix timestamp
	FeatureEnabled bool   `json:"feature_enabled"`
}

// SetTwoFactorRateLimiter 注入账号维度 2FA 限速器（由 router 装配）。
func (h *TotpHandler) SetTwoFactorRateLimiter(limiter twoFactorRateLimiter) {
	h.twoFactorLimiter = limiter
}

// SetPasswordAttemptLimiter 注入 TOTP 绑定密码校验的独立失败预算器并透传给 TotpService。
// 严禁复用 twoFactorLimiter（2fa:verify:user: 桶）。
func (h *TotpHandler) SetPasswordAttemptLimiter(limiter service.APIKeyPasswordAttemptLimiter) {
	if h == nil || h.totpService == nil {
		return
	}
	h.totpService.SetPasswordAttemptLimiter(limiter)
}

// SetPersonalAPIKeyRevoker 注入个人接口密钥吊销器并透传给 TotpService（由路由装配）。
func (h *TotpHandler) SetPersonalAPIKeyRevoker(revoker service.PersonalAPIKeyRevoker) {
	if h == nil || h.totpService == nil {
		return
	}
	h.totpService.SetPersonalAPIKeyRevoker(revoker)
}

// SetSessionFamilyLister 注入活跃会话族列举器并透传给 TotpService（由路由装配），
// 确保关闭/恢复码重置/重绑 TOTP 后同时撤销当前会话与全部活跃会话的 totp:stepup:* 授权。
func (h *TotpHandler) SetSessionFamilyLister(lister func(ctx context.Context, userID int64) []string) {
	if h == nil {
		return
	}
	h.sessionFamilyLister = lister
	if h.totpService != nil {
		h.totpService.SetSessionFamilyLister(lister)
	}
}

// finalizeTotpSecurityStateChange 在 TOTP 启用/重绑/关闭/恢复码重置成功后：
//  1. 使用脱离客户端断连取消的有界上下文，撤销当前会话、全部活跃会话与遗留 u<uid> 键下的 totp:stepup:* 授权；
//  2. 清理本浏览器携带的 2FA 凭证 Cookie（与 PasskeyHandler.Delete 保持一致）。
func (h *TotpHandler) finalizeTotpSecurityStateChange(c *gin.Context, userID int64, action string) {
	if h != nil && h.totpService != nil && userID > 0 {
		revokeCtx, cancelRevoke := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 5*time.Second)
		defer cancelRevoke()
		sessionKeys := []string{middleware2.StepUpSessionKey(c, userID)}
		if h.sessionFamilyLister != nil {
			sessionKeys = append(sessionKeys, h.sessionFamilyLister(revokeCtx, userID)...)
		}
		if err := h.totpService.RevokeStepUpGrantsForSessions(revokeCtx, userID, sessionKeys); err != nil {
			slog.Warn("revoke step-up grants after totp change failed",
				"action", action, "user_id", userID, "error", err)
		}
	}
	clearAllTwoFactorGrantCookies(c)
}

// GetStatus returns the TOTP status for the current user
// GET /api/v1/user/totp/status
func (h *TotpHandler) GetStatus(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	status, err := h.totpService.GetStatus(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	resp := TotpStatusResponse{
		Enabled:        status.Enabled,
		FeatureEnabled: status.FeatureEnabled,
	}

	if status.EnabledAt != nil {
		ts := status.EnabledAt.Unix()
		resp.EnabledAt = &ts
	}

	response.Success(c, resp)
}

// TotpSetupRequest represents the request to initiate TOTP setup
type TotpSetupRequest struct {
	EmailCode string `json:"email_code"`
	Password  string `json:"password"`
}

// TotpSetupResponse represents the TOTP setup response
type TotpSetupResponse struct {
	Secret     string `json:"secret"`
	QRCodeURL  string `json:"qr_code_url"`
	SetupToken string `json:"setup_token"`
	Countdown  int    `json:"countdown"`
}

// InitiateSetup starts the TOTP setup process
// POST /api/v1/user/totp/setup
func (h *TotpHandler) InitiateSetup(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	var req TotpSetupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		// Allow empty body (optional params)
		req = TotpSetupRequest{}
	}

	result, err := h.totpService.InitiateSetupForSession(c.Request.Context(), subject.UserID, req.EmailCode, req.Password, cryptoSessionID(c))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, TotpSetupResponse{
		Secret:     result.Secret,
		QRCodeURL:  result.QRCodeURL,
		SetupToken: result.SetupToken,
		Countdown:  result.Countdown,
	})
}

// TotpEnableRequest represents the request to enable TOTP
type TotpEnableRequest struct {
	TotpCode   string `json:"totp_code" binding:"required,len=6"`
	SetupToken string `json:"setup_token" binding:"required"`
}

// Enable completes the TOTP setup
// POST /api/v1/user/totp/enable
func (h *TotpHandler) Enable(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	var req TotpEnableRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	attemptCtx, ok := checkTwoFactorRateLimit(c, h.twoFactorLimiter, subject.UserID)
	if !ok {
		return
	}
	if err := h.totpService.CompleteSetupForSession(attemptCtx, subject.UserID, req.TotpCode, req.SetupToken, cryptoSessionID(c)); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	resetTwoFactorRateLimit(c.Request.Context(), h.twoFactorLimiter, subject.UserID)
	h.finalizeTotpSecurityStateChange(c, subject.UserID, "totp enable")

	response.Success(c, gin.H{"success": true})
}

// TotpDisableRequest represents the request to disable TOTP
type TotpDisableRequest struct {
	EmailCode               string `json:"email_code"`
	Password                string `json:"password"`
	TotpCode                string `json:"totp_code"`
	ServerAuthorizationCode string `json:"server_authorization_code"`
}

// Disable disables TOTP for the current user
// POST /api/v1/user/totp/disable
func (h *TotpHandler) Disable(c *gin.Context) {
	cryptoNoStore(c)
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	var req TotpDisableRequest
	if !decodeCryptoRequest(c, &req, 4<<10, "Invalid two-factor disable request") {
		return
	}

	var err error
	if req.ServerAuthorizationCode != "" {
		if req.TotpCode != "" || req.Password != "" || req.EmailCode != "" {
			response.BadRequest(c, "Choose one two-factor disable verification method")
			return
		}
		err = h.totpService.DisableWithServerAuthorization(c.Request.Context(), subject.UserID, req.ServerAuthorizationCode)
	} else {
		attemptCtx, ok := checkTwoFactorRateLimit(c, h.twoFactorLimiter, subject.UserID)
		if !ok {
			return
		}
		err = h.totpService.Disable(attemptCtx, subject.UserID, req.EmailCode, req.Password, req.TotpCode)
	}
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if req.ServerAuthorizationCode == "" {
		resetTwoFactorRateLimit(c.Request.Context(), h.twoFactorLimiter, subject.UserID)
	}
	action := "totp disable"
	if req.ServerAuthorizationCode != "" {
		action = "totp recovery reset"
	}
	h.finalizeTotpSecurityStateChange(c, subject.UserID, action)

	response.Success(c, gin.H{"success": true})
}

// GetVerificationMethod returns the verification method for TOTP operations
// GET /api/v1/user/totp/verification-method
func (h *TotpHandler) GetVerificationMethod(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	operation := c.DefaultQuery("operation", "enable")
	if operation != "enable" && operation != "disable" {
		response.BadRequest(c, "Invalid TOTP operation")
		return
	}
	method, err := h.totpService.GetVerificationMethod(c.Request.Context(), subject.UserID, operation)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, method)
}

// SendVerifyCode sends an email verification code for TOTP operations
// POST /api/v1/user/totp/send-code
func (h *TotpHandler) SendVerifyCode(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	if err := h.totpService.SendVerifyCode(c.Request.Context(), subject.UserID, c.GetHeader("Accept-Language")); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{"success": true})
}

// TotpStepUpRequest represents the request to verify a step-up TOTP code
type TotpStepUpRequest struct {
	Code string `json:"code" binding:"required"`
}

// TotpStepUpResponse represents the step-up verification response
type TotpStepUpResponse struct {
	Verified bool `json:"verified"`
	// ExpiresAt 授权到期时间（Unix 秒），与链上充值 crypto grant 的返回结构一致。
	ExpiresAt int64 `json:"expires_at"`
	// ExpiresIn 授权剩余有效期（秒）。
	ExpiresIn int64 `json:"expires_in"`
}

// TwoFactorPolicyResponse 返回当前账号「已绑定因子」及 step-up 的满足规则。
//
// 前端全局 step-up 对话框据此决定展示哪些验证方式：已绑定的因子并列展示，
// step_up_mode=any 时任选其一验证即可放行原请求。
type TwoFactorPolicyResponse struct {
	// RequiredFactors 已绑定的因子（顺序：totp,passkey）。登录要求全部完成；
	// step-up 按 step_up_mode 满足。字段名沿用旧版，含义是「已绑定」。
	RequiredFactors []string `json:"required_factors"`
	// TotpEnabled 是否启用了 TOTP（与 required_factors 中的 totp 一致）。
	TotpEnabled bool `json:"totp_enabled"`
	// PasskeyBound 是否至少绑定了一枚 Passkey。
	PasskeyBound bool `json:"passkey_bound"`
	// PasskeyEnabled 当前请求环境/域名下 Passkey 是否可用。
	PasskeyEnabled bool `json:"passkey_enabled"`
	// StepUpEnabled 全局 step-up 开关（关闭时风险操作不需要二次验证）。
	StepUpEnabled bool `json:"step_up_enabled"`
	// StepUpMode step-up 对已绑定因子的满足规则："any" = 任选其一即可（现行唯一取值）。
	StepUpMode string `json:"step_up_mode"`
}

// GetPolicy 返回当前账号的双因子策略（需要认证）。
// GET /api/v1/user/2fa/policy
func (h *TotpHandler) GetPolicy(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	var host, origin string
	if c.Request != nil {
		host = c.Request.Host
		origin = c.GetHeader("Origin")
	}
	bound, effective, passkeyUsable, err := h.totpService.StepUpFactorPolicy(c.Request.Context(), host, origin, subject.UserID)
	if err != nil {
		response.ErrorFrom(c, service.ErrTwoFactorPolicyUnavailable)
		return
	}
	stepUpEnabled := true
	if h.totpService != nil {
		if enabled, err := h.totpService.StepUpEnabled(c.Request.Context()); err == nil {
			stepUpEnabled = enabled
		}
	}
	response.Success(c, TwoFactorPolicyResponse{
		RequiredFactors: service.FactorStrings(effective),
		TotpEnabled:     service.HasFactor(bound, service.FactorTOTP),
		PasskeyBound:    service.HasFactor(bound, service.FactorPasskey),
		PasskeyEnabled:  passkeyUsable,
		StepUpEnabled:   stepUpEnabled,
		StepUpMode:      service.StepUpModeAny,
	})
}

// StepUp 敏感操作二次验证：校验 TOTP 码并为当前会话授予一段时间的 step-up 权限。
// POST /api/v1/user/totp/step-up
func (h *TotpHandler) StepUp(c *gin.Context) {
	// 响应包含新的 2FA 凭证 Cookie，禁止缓存。
	c.Header("Cache-Control", "no-store")
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	var req TotpStepUpRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "TOTP code is required")
		return
	}

	attemptCtx, ok := checkTwoFactorRateLimit(c, h.twoFactorLimiter, subject.UserID)
	if !ok {
		return
	}

	sessionKey := middleware2.StepUpSessionKey(c, subject.UserID)
	ttl, err := h.totpService.VerifyStepUp(attemptCtx, subject.UserID, sessionKey, req.Code)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	resetTwoFactorRateLimit(c.Request.Context(), h.twoFactorLimiter, subject.UserID)

	// 敏感操作 step-up 也是「一次验证成功」：按同一契约下发 5 分钟不透明
	// 凭证（因子=TOTP），之后密码登录 / 密码校验入口可以凭它免 TOTP
	// （scope 记为 password）。
	issueTwoFactorGrant(c, h.totpService, subject.UserID, service.TwoFactorGrantScopePassword, service.FactorTOTP)

	response.Success(c, TotpStepUpResponse{
		Verified:  true,
		ExpiresAt: time.Now().Add(ttl).Unix(),
		ExpiresIn: int64(ttl.Seconds()),
	})
}
