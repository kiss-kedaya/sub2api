package handler

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/handler/quotaview"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/gin-gonic/gin"
)

// UserHandler handles user-related requests
type UserHandler struct {
	userService           *service.UserService
	authService           *service.AuthService
	emailService          *email.EmailService
	emailCache            email.EmailCache
	affiliateService      *service.AffiliateService
	userPlatformQuotaRepo service.UserPlatformQuotaRepository
	// totpService 用于「校验当前密码」类入口的 5 分钟 2FA 凭证门控。
	// 由 wire 装配（ProvideUserHandler）；为 nil 时保持门控引入前的行为。
	totpService          *service.TotpService
	subsiteConsoleSvc    *service.SubsiteConsoleService
	balanceNotifyService *service.BalanceNotifyService
}

// NewUserHandler creates a new UserHandler
func NewUserHandler(
	userService *service.UserService,
	authService *service.AuthService,
	emailService *email.EmailService,
	emailCache email.EmailCache,
	affiliateService *service.AffiliateService,
	userPlatformQuotaRepo service.UserPlatformQuotaRepository,
) *UserHandler {
	return &UserHandler{
		userService:           userService,
		authService:           authService,
		emailService:          emailService,
		emailCache:            emailCache,
		affiliateService:      affiliateService,
		userPlatformQuotaRepo: userPlatformQuotaRepo,
	}
}

// SetTotpService 注入 5 分钟 2FA 凭证门控所需的 TOTP 服务。
func (h *UserHandler) SetTotpService(totpService *service.TotpService) {
	if h == nil {
		return
	}
	h.totpService = totpService
}

// SetSubsiteConsoleService attaches the shared payout/withdrawal service for
// main-site user affiliate payout account & withdrawal endpoints.
func (h *UserHandler) SetSubsiteConsoleService(consoleSvc *service.SubsiteConsoleService) {
	if h == nil {
		return
	}
	h.subsiteConsoleSvc = consoleSvc
}

// SetBalanceNotifyService attaches BalanceNotifyService for GET /api/v1/user/balance-notify/status.
func (h *UserHandler) SetBalanceNotifyService(svc *service.BalanceNotifyService) {
	if h == nil {
		return
	}
	h.balanceNotifyService = svc
}

// SetPasswordAttemptLimiter injects the isolated per-user password-change attempt
// limiter into UserService and AuthService (never shared with 2fa:verify:user:).
func (h *UserHandler) SetPasswordAttemptLimiter(limiter service.APIKeyPasswordAttemptLimiter) {
	if h == nil {
		return
	}
	if h.userService != nil {
		h.userService.SetPasswordAttemptLimiter(limiter)
	}
	if h.authService != nil {
		h.authService.SetPasswordAttemptLimiter(limiter)
	}
}

// GetBalanceNotifyStatus returns real-time balance alert & exhaustion countdown status.
// GET /api/v1/user/balance-notify/status
func (h *UserHandler) GetBalanceNotifyStatus(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	if h.balanceNotifyService == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	status, err := h.balanceNotifyService.GetUserBalanceNotifyStatus(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, status)
}

// SubsiteService exposes the attached SubsiteService for route middleware guards.
func (h *UserHandler) SubsiteService() *service.SubsiteService {
	if h == nil || h.subsiteConsoleSvc == nil {
		return nil
	}
	return h.subsiteConsoleSvc.SubsiteService()
}

// requirePasswordVerificationTwoFactor 对「校验当前密码」类入口做 5 分钟 2FA
// 凭证门控：启用 TOTP 的账号必须有有效凭证，否则返回 403 STEP_UP_REQUIRED，
// 由前端复用全局 TOTP 对话框完成 /user/totp/step-up 后重试。
func (h *UserHandler) requirePasswordVerificationTwoFactor(c *gin.Context, userID int64) bool {
	if h == nil || h.totpService == nil || h.userService == nil {
		return true
	}
	user, err := h.userService.GetByID(c.Request.Context(), userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return false
	}
	return requirePasswordVerificationGrant(c, h.totpService, user)
}

// GetMyPlatformQuotas GET /user/platform-quotas
// 返回当前 JWT 用户的 platform quota 状态。
// D14: 对每条记录逐档判断窗口过期，过期档位 usage=0、window_resets_at=null（不写 DB）
func (h *UserHandler) GetMyPlatformQuotas(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	if h.userPlatformQuotaRepo == nil {
		response.Success(c, map[string]any{"platform_quotas": []any{}})
		return
	}
	records, err := h.userPlatformQuotaRepo.ListByUser(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	now := time.Now().UTC()
	out := make([]map[string]any, 0, len(records))
	for _, r := range records {
		out = append(out, quotaview.LazyZeroQuotaForResponse(r, now, false))
	}
	response.Success(c, map[string]any{"platform_quotas": out})
}

// ChangePasswordRequest represents the change password request payload
type ChangePasswordRequest struct {
	OldPassword string `json:"old_password" binding:"required"`
	NewPassword string `json:"new_password" binding:"required,min=8"`
}

// SetPasswordByEmailRequest represents setting/resetting an OAuth user's local password via email OTP.
type SetPasswordByEmailRequest struct {
	VerifyCode  string `json:"verify_code" binding:"required,len=6"`
	NewPassword string `json:"new_password" binding:"required,min=8"`
}

// UpdateProfileRequest represents the update profile request payload
type UpdateProfileRequest struct {
	Username                   *string  `json:"username"`
	AvatarURL                  *string  `json:"avatar_url"`
	BalanceNotifyEnabled       *bool    `json:"balance_notify_enabled"`
	BalanceNotifyThreshold     *float64 `json:"balance_notify_threshold"`
	BalanceNotifyThresholdType *string  `json:"balance_notify_threshold_type"`
}

type userProfileResponse struct {
	dto.User
	AvatarURL                  string                                 `json:"avatar_url,omitempty"`
	AvatarSource               *userProfileSourceContext              `json:"avatar_source,omitempty"`
	UsernameSource             *userProfileSourceContext              `json:"username_source,omitempty"`
	DisplayNameSource          *userProfileSourceContext              `json:"display_name_source,omitempty"`
	NicknameSource             *userProfileSourceContext              `json:"nickname_source,omitempty"`
	ProfileSources             map[string]*userProfileSourceContext   `json:"profile_sources,omitempty"`
	Identities                 service.UserIdentitySummarySet         `json:"identities"`
	AuthBindings               map[string]service.UserIdentitySummary `json:"auth_bindings"`
	IdentityBindings           map[string]service.UserIdentitySummary `json:"identity_bindings"`
	EmailBound                 bool                                   `json:"email_bound"`
	LinuxDoBound               bool                                   `json:"linuxdo_bound"`
	OIDCBound                  bool                                   `json:"oidc_bound"`
	WeChatBound                bool                                   `json:"wechat_bound"`
	DingTalkBound              bool                                   `json:"dingtalk_bound"`
	GitHubBound                bool                                   `json:"github_bound"`
	GoogleBound                bool                                   `json:"google_bound"`
	EmailPasswordResetEligible bool                                   `json:"email_password_reset_eligible,omitempty"`
}

type userProfileSourceContext struct {
	Provider string `json:"provider,omitempty"`
	Source   string `json:"source,omitempty"`
}

// GetProfile handles getting user profile
// GET /api/v1/users/me
func (h *UserHandler) GetProfile(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	userData, err := h.userService.GetProfile(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	profileResp, err := h.buildUserProfileResponse(c.Request.Context(), subject.UserID, userData)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, profileResp)
}

// ChangePassword handles changing user password
// POST /api/v1/users/me/password
func (h *UserHandler) ChangePassword(c *gin.Context) {
	// 密码类响应不缓存（与 2FA 凭证相关的 Cookie 只下发给当前浏览器）。
	c.Header("Cache-Control", "no-store")
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	var req ChangePasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	svcReq := service.ChangePasswordRequest{
		CurrentPassword: req.OldPassword,
		NewPassword:     req.NewPassword,
	}
	// 校验当前密码属于「试密码」入口：启用 TOTP 的账号必须先持有 5 分钟内
	// 的 2FA 凭证（或现场完成一次动态码），防止仅凭密码校验接口做口令探测。
	if !h.requirePasswordVerificationTwoFactor(c, subject.UserID) {
		return
	}
	err := h.userService.ChangePassword(c.Request.Context(), subject.UserID, svcReq)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	// 密码已变更：同步撤销全部访问/刷新会话、个人接口密钥（uak_）与 2FA 凭证。
	// 使用脱离客户端断连取消的有界上下文，避免改密落库后客户端立即断开导致吊销被跳过。
	revokeCtx, cancelRevoke := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 5*time.Second)
	defer cancelRevoke()

	if h.authService != nil {
		if err := h.authService.RevokeAllUserTokens(revokeCtx, subject.UserID); err != nil {
			slog.Warn("revoke sessions after password change failed",
				"user_id", subject.UserID, "error", err)
			// 即使 Redis 吊销失败，也确保单独吊销个人接口密钥（uak_）。
			h.authService.RevokePersonalAPIKeyQuietly(revokeCtx, subject.UserID, "password change")
		}
	}

	// 密码已变更：该用户全部未过期的 2FA 凭证立即作废，本浏览器的 Cookie 一并清掉。
	if h.totpService != nil {
		if err := h.totpService.RevokeTwoFactorGrantsForUser(revokeCtx, subject.UserID); err != nil {
			slog.Warn("revoke two-factor grants after password change failed",
				"user_id", subject.UserID, "error", err)
		}
	}
	clearAllTwoFactorGrantCookies(c)

	response.Success(c, gin.H{"message": "Password changed successfully"})
}

// SendPasswordEmailCode sends a purpose-isolated email OTP to an authenticated
// main-site OAuth user with a real provider-verified inbox so they can set a
// local password without knowing the system-generated random placeholder password.
// POST /api/v1/user/password/email-code
func (h *UserHandler) SendPasswordEmailCode(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	if h.authService == nil {
		response.InternalError(c, "Auth service not configured")
		return
	}

	result, err := h.authService.SendOAuthPasswordSetCode(c.Request.Context(), subject.UserID, c.GetHeader("Accept-Language"))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, result)
}

// SetPasswordByEmail verifies the purpose-isolated email OTP and sets a new
// local password for an authenticated OAuth user, revoking personal API keys,
// active JWT/refresh sessions, and two-factor grants.
// PUT /api/v1/user/password/email
func (h *UserHandler) SetPasswordByEmail(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	if h.authService == nil {
		response.InternalError(c, "Auth service not configured")
		return
	}

	var req SetPasswordByEmailRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	// If the account already has 2FA bound, require a fresh 5-minute step-up grant
	// before overwriting the password so a stolen session + inbox cannot bypass 2FA.
	if !h.requirePasswordVerificationTwoFactor(c, subject.UserID) {
		return
	}

	if err := h.authService.SetPasswordByEmailCode(c.Request.Context(), subject.UserID, req.VerifyCode, req.NewPassword); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	revokeCtx, cancelRevoke := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 5*time.Second)
	defer cancelRevoke()
	if h.totpService != nil {
		if err := h.totpService.RevokeTwoFactorGrantsForUser(revokeCtx, subject.UserID); err != nil {
			slog.Warn("revoke two-factor grants after email password set failed",
				"user_id", subject.UserID, "error", err)
		}
	}
	clearAllTwoFactorGrantCookies(c)

	response.Success(c, gin.H{"message": "Password changed successfully"})
}

// UpdateProfile handles updating user profile
// PUT /api/v1/users/me
func (h *UserHandler) UpdateProfile(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	var req UpdateProfileRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	if req.BalanceNotifyThreshold != nil {
		if err := service.ValidateBalanceLowNotifyThreshold(*req.BalanceNotifyThreshold); err != nil {
			response.ErrorFrom(c, err)
			return
		}
	}
	if req.BalanceNotifyThresholdType != nil {
		normalized := strings.ToLower(strings.TrimSpace(*req.BalanceNotifyThresholdType))
		if normalized != "" && normalized != "fixed" && normalized != "percentage" {
			response.BadRequest(c, "balance_notify_threshold_type must be 'fixed' or 'percentage'")
			return
		}
		if normalized == "percentage" && req.BalanceNotifyThreshold != nil && *req.BalanceNotifyThreshold > 100 {
			response.BadRequest(c, "Percentage balance notify threshold must be between 0 and 100")
			return
		}
	}
	svcReq := service.UpdateProfileRequest{
		Username:                   req.Username,
		AvatarURL:                  req.AvatarURL,
		BalanceNotifyEnabled:       req.BalanceNotifyEnabled,
		BalanceNotifyThreshold:     req.BalanceNotifyThreshold,
		BalanceNotifyThresholdType: req.BalanceNotifyThresholdType,
	}
	updatedUser, err := h.userService.UpdateProfile(c.Request.Context(), subject.UserID, svcReq)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	profileResp, err := h.buildUserProfileResponse(c.Request.Context(), subject.UserID, updatedUser)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, profileResp)
}

// GetAffiliate returns the current user's affiliate details.
// GET /api/v1/user/aff
func (h *UserHandler) GetAffiliate(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	detail, err := h.affiliateService.GetAffiliateDetail(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, detail)
}

type affiliatePaginatedWithSummary struct {
	Items    any   `json:"items"`
	Total    int64 `json:"total"`
	Page     int   `json:"page"`
	PageSize int   `json:"page_size"`
	Pages    int   `json:"pages"`
	Summary  any   `json:"summary"`
}

func computeAffiliatePaginatedPages(total int64, pageSize int) int {
	if total <= 0 || pageSize <= 0 {
		return 1
	}
	return int((total-1)/int64(pageSize) + 1)
}

// ListAffiliateRecords returns paginated affiliate ledger records strictly
// scoped to the authenticated user along with account-wide summary totals.
// GET /api/v1/user/aff/records
func (h *UserHandler) ListAffiliateRecords(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	page, pageSize := response.ParsePagination(c)
	if pageSize > 100 {
		pageSize = 100
	}

	var sourceUserID *int64
	if rawSourceUserID := strings.TrimSpace(c.Query("source_user_id")); rawSourceUserID != "" {
		parsed, err := strconv.ParseInt(rawSourceUserID, 10, 64)
		if err != nil || parsed <= 0 {
			response.ErrorFrom(c, service.ErrAffiliateInvalidSourceUserID)
			return
		}
		sourceUserID = &parsed
	}

	userTZ := c.Query("timezone")
	startAt, err := service.ParseAffiliateRecordStartTime(c.Query("start_at"), userTZ)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	endAt, endExclusive, err := service.ParseAffiliateRecordEndTime(c.Query("end_at"), userTZ)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	filter := service.UserAffiliateRecordFilter{
		Action:       c.Query("action"),
		SourceType:   c.Query("source_type"),
		Status:       c.Query("status"),
		SourceUserID: sourceUserID,
		Search:       c.Query("search"),
		StartAt:      startAt,
		EndAt:        endAt,
		EndExclusive: endExclusive,
		SortBy:       c.Query("sort_by"),
		SortDesc:     c.Query("sort_order") != "asc",
		Page:         page,
		PageSize:     pageSize,
	}

	items, total, summary, err := h.affiliateService.ListUserAffiliateRecords(c.Request.Context(), subject.UserID, filter)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, affiliatePaginatedWithSummary{
		Items:    items,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		Pages:    computeAffiliatePaginatedPages(total, pageSize),
		Summary:  summary,
	})
}

// TransferAffiliateQuota transfers all available affiliate quota into current balance.
// POST /api/v1/user/aff/transfer
func (h *UserHandler) TransferAffiliateQuota(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	transferred, balance, err := h.affiliateService.TransferAffiliateQuota(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{
		"transferred_quota": transferred,
		"balance":           balance,
	})
}

// CreateAffiliateCode creates an extra custom affiliate code for the current user.
// POST /api/v1/user/aff/codes
func (h *UserHandler) CreateAffiliateCode(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	var req struct {
		Code string `json:"code" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request payload")
		return
	}

	code, err := h.affiliateService.CreateUserAffiliateCode(c.Request.Context(), subject.UserID, req.Code, false)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	_, quota, err := h.affiliateService.ListUserAffiliateCodes(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{
		"code":  code,
		"quota": quota,
	})
}

// DeleteAffiliateCode removes one of the current user's custom affiliate codes.
// DELETE /api/v1/user/aff/codes/:id
func (h *UserHandler) DeleteAffiliateCode(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	codeID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || codeID <= 0 {
		response.BadRequest(c, "Invalid code id")
		return
	}
	if err := h.affiliateService.DeleteUserAffiliateCode(c.Request.Context(), subject.UserID, codeID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	_, quota, err := h.affiliateService.ListUserAffiliateCodes(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"quota": quota})
}

type StartIdentityBindingRequest struct {
	Provider   string `json:"provider" binding:"required"`
	RedirectTo string `json:"redirect_to"`
}

type BindEmailIdentityRequest struct {
	Email      string `json:"email" binding:"required,email"`
	VerifyCode string `json:"verify_code" binding:"required"`
	Password   string `json:"password" binding:"required"`
}

type SendEmailBindingCodeRequest struct {
	Email string `json:"email" binding:"required,email"`
}

// StartIdentityBinding returns the backend authorize URL for starting a third-party identity bind flow.
// POST /api/v1/user/auth-identities/bind/start
func (h *UserHandler) StartIdentityBinding(c *gin.Context) {
	if _, ok := middleware2.GetAuthSubjectFromContext(c); !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	var req StartIdentityBindingRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	result, err := h.userService.PrepareIdentityBindingStart(c.Request.Context(), service.StartUserIdentityBindingRequest{
		Provider:   req.Provider,
		RedirectTo: req.RedirectTo,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, result)
}

// BindEmailIdentity verifies and binds a local email identity for the current user.
// POST /api/v1/user/account-bindings/email
func (h *UserHandler) BindEmailIdentity(c *gin.Context) {
	// 响应含登录身份变更结果，禁止缓存。
	c.Header("Cache-Control", "no-store")
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	if h.authService == nil {
		response.InternalError(c, "Auth service not configured")
		return
	}

	var req BindEmailIdentityRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	// 绑定/更换登录邮箱需要校验当前密码（首次绑定则是设置密码），属于
	// 「试密码」入口：启用 TOTP 的账号必须先持有 5 分钟内的 2FA 凭证。
	if !h.requirePasswordVerificationTwoFactor(c, subject.UserID) {
		return
	}

	updatedUser, err := h.authService.BindEmailIdentity(
		c.Request.Context(),
		subject.UserID,
		req.Email,
		req.VerifyCode,
		req.Password,
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	// 邮箱绑定/更换会重写登录身份与密码哈希：该用户全部 2FA 凭证立即作废。
	if h.totpService != nil {
		if err := h.totpService.RevokeTwoFactorGrantsForUser(c.Request.Context(), subject.UserID); err != nil {
			slog.Warn("revoke two-factor grants after email binding failed",
				"user_id", subject.UserID, "error", err)
		}
	}
	clearAllTwoFactorGrantCookies(c)

	profileResp, err := h.buildUserProfileResponse(c.Request.Context(), subject.UserID, updatedUser)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, profileResp)
}

// UnbindIdentity removes a third-party sign-in provider from the current user.
// DELETE /api/v1/user/account-bindings/:provider
func (h *UserHandler) UnbindIdentity(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	updatedUser, unbound, err := h.userService.UnbindUserAuthProviderWithResult(
		c.Request.Context(),
		subject.UserID,
		c.Param("provider"),
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if unbound {
		revokeCtx, cancelRevoke := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 5*time.Second)
		defer cancelRevoke()

		var revokeErr error
		if h.authService != nil {
			if err := h.authService.RevokeAllUserTokens(revokeCtx, subject.UserID); err != nil {
				revokeErr = err
				h.authService.RevokePersonalAPIKeyQuietly(revokeCtx, subject.UserID, "identity unbind")
			}
		}
		if h.totpService != nil {
			if err := h.totpService.RevokeTwoFactorGrantsForUser(revokeCtx, subject.UserID); err != nil {
				slog.Warn("revoke two-factor grants after identity unbind failed",
					"user_id", subject.UserID, "error", err)
			}
		}
		clearAllTwoFactorGrantCookies(c)
		if revokeErr != nil {
			response.ErrorFrom(c, revokeErr)
			return
		}
	}

	profileResp, err := h.buildUserProfileResponse(c.Request.Context(), subject.UserID, updatedUser)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, profileResp)
}

// SendEmailBindingCode sends a verification code for the current user's email binding flow.
// POST /api/v1/user/account-bindings/email/send-code
func (h *UserHandler) SendEmailBindingCode(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	if h.authService == nil {
		response.InternalError(c, "Auth service not configured")
		return
	}

	var req SendEmailBindingCodeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	if err := h.authService.SendEmailIdentityBindCode(c.Request.Context(), subject.UserID, req.Email, c.GetHeader("Accept-Language")); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{"message": "Verification code sent successfully"})
}

// SendNotifyEmailCodeRequest represents the request to send notify email verification code
type SendNotifyEmailCodeRequest struct {
	Email string `json:"email" binding:"required,email"`
}

// SendNotifyEmailCode sends verification code to extra notification email
// POST /api/v1/user/notify-email/send-code
func (h *UserHandler) SendNotifyEmailCode(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	var req SendNotifyEmailCodeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	err := h.userService.SendNotifyEmailCode(c.Request.Context(), subject.UserID, req.Email, h.emailService, h.emailCache, c.GetHeader("Accept-Language"))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{"message": "Verification code sent successfully"})
}

// VerifyNotifyEmailRequest represents the request to verify and add notify email
type VerifyNotifyEmailRequest struct {
	Email string `json:"email" binding:"required,email"`
	Code  string `json:"code" binding:"required,len=6"`
}

// VerifyNotifyEmail verifies code and adds email to notification list
// POST /api/v1/user/notify-email/verify
func (h *UserHandler) VerifyNotifyEmail(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	var req VerifyNotifyEmailRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	err := h.userService.VerifyAndAddNotifyEmail(c.Request.Context(), subject.UserID, req.Email, req.Code, h.emailCache)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	// Return updated user
	updatedUser, err := h.userService.GetByID(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	profileResp, err := h.buildUserProfileResponse(c.Request.Context(), subject.UserID, updatedUser)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, profileResp)
}

// RemoveNotifyEmailRequest represents the request to remove a notify email
type RemoveNotifyEmailRequest struct {
	Email string `json:"email" binding:"required,email"`
}

// RemoveNotifyEmail removes email from notification list
// DELETE /api/v1/user/notify-email
func (h *UserHandler) RemoveNotifyEmail(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	var req RemoveNotifyEmailRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	err := h.userService.RemoveNotifyEmail(c.Request.Context(), subject.UserID, req.Email)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	// Return updated user
	updatedUser, err := h.userService.GetByID(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	profileResp, err := h.buildUserProfileResponse(c.Request.Context(), subject.UserID, updatedUser)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, profileResp)
}

// ToggleNotifyEmailRequest represents the request to toggle a notify email's disabled state
type ToggleNotifyEmailRequest struct {
	Email    string `json:"email" binding:"required,email"`
	Disabled bool   `json:"disabled"`
}

// ToggleNotifyEmail toggles the disabled state of a notification email
// PUT /api/v1/user/notify-email/toggle
func (h *UserHandler) ToggleNotifyEmail(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	var req ToggleNotifyEmailRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	err := h.userService.ToggleNotifyEmail(c.Request.Context(), subject.UserID, req.Email, req.Disabled)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	updatedUser, err := h.userService.GetByID(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	profileResp, err := h.buildUserProfileResponse(c.Request.Context(), subject.UserID, updatedUser)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, profileResp)
}

func (h *UserHandler) buildUserProfileResponse(ctx context.Context, userID int64, user *service.User) (userProfileResponse, error) {
	identities, err := h.userService.GetProfileIdentitySummaries(ctx, userID, user)
	if err != nil {
		return userProfileResponse{}, err
	}
	resp := userProfileResponseFromService(user, identities)
	if h.authService != nil {
		resp.EmailPasswordResetEligible = h.authService.IsOAuthEmailPasswordResetEligible(ctx, user)
	}
	return resp, nil
}

func userProfileResponseFromService(user *service.User, identities service.UserIdentitySummarySet) userProfileResponse {
	base := dto.UserFromService(user)
	if base == nil {
		return userProfileResponse{}
	}
	bindings := userProfileBindingMap(identities)
	profileSources, avatarSource, usernameSource := inferUserProfileSources(user, identities)
	return userProfileResponse{
		User:              *base,
		AvatarURL:         user.AvatarURL,
		AvatarSource:      avatarSource,
		UsernameSource:    usernameSource,
		DisplayNameSource: usernameSource,
		NicknameSource:    usernameSource,
		ProfileSources:    profileSources,
		Identities:        identities,
		AuthBindings:      bindings,
		IdentityBindings:  bindings,
		EmailBound:        identities.Email.Bound,
		LinuxDoBound:      identities.LinuxDo.Bound,
		OIDCBound:         identities.OIDC.Bound,
		WeChatBound:       identities.WeChat.Bound,
		DingTalkBound:     identities.DingTalk.Bound,
		GitHubBound:       identities.GitHub.Bound,
		GoogleBound:       identities.Google.Bound,
	}
}

func userProfileBindingMap(identities service.UserIdentitySummarySet) map[string]service.UserIdentitySummary {
	return map[string]service.UserIdentitySummary{
		"email":    identities.Email,
		"github":   identities.GitHub,
		"google":   identities.Google,
		"linuxdo":  identities.LinuxDo,
		"oidc":     identities.OIDC,
		"wechat":   identities.WeChat,
		"dingtalk": identities.DingTalk,
	}
}

func inferUserProfileSources(user *service.User, identities service.UserIdentitySummarySet) (
	map[string]*userProfileSourceContext,
	*userProfileSourceContext,
	*userProfileSourceContext,
) {
	if user == nil {
		return nil, nil, nil
	}

	thirdParty := thirdPartyIdentityProviders(identities)
	var avatarSource *userProfileSourceContext
	avatarValue := strings.TrimSpace(user.AvatarURL)
	for _, summary := range thirdParty {
		if avatarValue != "" && avatarValue == strings.TrimSpace(summary.AvatarURL) {
			avatarSource = buildUserProfileSourceContext(summary.Provider)
			break
		}
	}

	usernameValue := strings.TrimSpace(user.Username)
	var usernameSource *userProfileSourceContext
	for _, summary := range thirdParty {
		if usernameValue != "" && usernameValue == strings.TrimSpace(summary.DisplayName) {
			usernameSource = buildUserProfileSourceContext(summary.Provider)
			break
		}
	}

	profileSources := map[string]*userProfileSourceContext{}
	if avatarSource != nil {
		profileSources["avatar"] = avatarSource
	}
	if usernameSource != nil {
		profileSources["username"] = usernameSource
		profileSources["display_name"] = usernameSource
		profileSources["nickname"] = usernameSource
	}
	if len(profileSources) == 0 {
		return nil, avatarSource, usernameSource
	}
	return profileSources, avatarSource, usernameSource
}

func thirdPartyIdentityProviders(identities service.UserIdentitySummarySet) []service.UserIdentitySummary {
	out := make([]service.UserIdentitySummary, 0, 3)
	for _, summary := range []service.UserIdentitySummary{identities.LinuxDo, identities.OIDC, identities.WeChat, identities.DingTalk} {
		if summary.Bound {
			out = append(out, summary)
		}
	}
	return out
}

func buildUserProfileSourceContext(provider string) *userProfileSourceContext {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		return nil
	}
	return &userProfileSourceContext{
		Provider: provider,
		Source:   provider,
	}
}
