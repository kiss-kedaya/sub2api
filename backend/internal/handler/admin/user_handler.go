package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/handler/quotaview"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// UserWithConcurrency wraps AdminUser with current concurrency info
type UserWithConcurrency struct {
	dto.AdminUser
	CurrentConcurrency int `json:"current_concurrency"`
	// PlatformQuotas 仅在 include_platform_quotas=true 时内联返回，
	// 供列表页一次取整页配额，避免逐行请求 /admin/users/:id/platform-quotas。
	PlatformQuotas []map[string]any `json:"platform_quotas,omitempty"`
}

// UserHandler handles admin user management
type UserHandler struct {
	adminService          service.AdminService
	concurrencyService    *service.ConcurrencyService
	userPlatformQuotaRepo service.UserPlatformQuotaRepository // T13 admin quota view
	billingCache          service.BillingCache                // T17/T18 缓存失效（PUT/POST 路径）
	totpService           *service.TotpService                // 角色提升为管理员的 step-up 门控
	userService           *service.UserService
	settingService        *service.SettingService // step-up 功能开关
	// admin2FAReset 是破玻璃重置 2FA 的装配点。用 SetAdmin2FAResetService 注入，
	// 不塞构造函数参数：这是低频管理功能，不该让所有 NewUserHandler 调用方
	// （含大量测试）都跟着改签名。
	admin2FAReset        *service.Admin2FAResetService
	authService          *service.AuthService
	loginLockoutUnlocker service.LoginLockoutUnlocker
	onUserBalanceChanged func(userID int64)
}

// NewUserHandler creates a new admin user handler
func NewUserHandler(
	adminService service.AdminService,
	concurrencyService *service.ConcurrencyService,
	userPlatformQuotaRepo service.UserPlatformQuotaRepository,
	billingCache service.BillingCache,
	totpService *service.TotpService,
	userService *service.UserService,
	settingService *service.SettingService,
) *UserHandler {
	return &UserHandler{
		adminService:          adminService,
		concurrencyService:    concurrencyService,
		userPlatformQuotaRepo: userPlatformQuotaRepo,
		billingCache:          billingCache,
		totpService:           totpService,
		userService:           userService,
		settingService:        settingService,
	}
}

// SetAdmin2FAResetService 注入破玻璃重置 2FA 服务（装配见 handler.ProvideAdminHandlers）。
func (h *UserHandler) SetAdmin2FAResetService(reset *service.Admin2FAResetService) {
	if h == nil {
		return
	}
	h.admin2FAReset = reset
}

// SetAuthService 注入 AuthService，供管理员向用户邮箱发送一次性重置密码链接。
func (h *UserHandler) SetAuthService(authService *service.AuthService) {
	if h == nil {
		return
	}
	h.authService = authService
}

// SetLoginLockoutUnlocker wires the per-email login lockout unlocker (called from routes/auth.go).
func (h *UserHandler) SetLoginLockoutUnlocker(unlocker service.LoginLockoutUnlocker) {
	if h == nil {
		return
	}
	h.loginLockoutUnlocker = unlocker
}

// SetOnUserBalanceChanged registers a callback invoked after admin user
// mutations (balance, status, concurrency, group) so process-local
// /api/v1/auth/me short caches are evicted immediately.
func (h *UserHandler) SetOnUserBalanceChanged(fn func(userID int64)) {
	if h == nil {
		return
	}
	h.onUserBalanceChanged = fn
}

func (h *UserHandler) notifyUserBalanceChanged(userID int64) {
	if h != nil && h.onUserBalanceChanged != nil && userID > 0 {
		h.onUserBalanceChanged(userID)
	}
}

// CreateUserRequest represents admin create user request
type CreateUserRequest struct {
	Email                string   `json:"email" binding:"required,email"`
	Password             string   `json:"password" binding:"required,min=8"`
	Username             string   `json:"username"`
	Notes                string   `json:"notes"`
	Role                 string   `json:"role" binding:"omitempty,oneof=admin user"`
	Balance              *float64 `json:"balance"`
	Concurrency          int      `json:"concurrency" binding:"gte=0"`
	RPMLimit             int      `json:"rpm_limit" binding:"gte=0"`
	AllowedGroups        []int64  `json:"allowed_groups"`
	RestrictPublicGroups bool     `json:"restrict_public_groups"`
}

// UpdateUserRequest represents admin update user request
// 使用指针类型来区分"未提供"和"设置为0"
type UpdateUserRequest struct {
	Email                string   `json:"email" binding:"omitempty,email"`
	Password             string   `json:"password" binding:"omitempty,min=8"`
	Username             *string  `json:"username"`
	Notes                *string  `json:"notes"`
	Role                 string   `json:"role" binding:"omitempty,oneof=admin user"`
	Balance              *float64 `json:"balance"`
	Concurrency          *int     `json:"concurrency" binding:"omitempty,gte=0"`
	RPMLimit             *int     `json:"rpm_limit" binding:"omitempty,gte=0"`
	Status               string   `json:"status" binding:"omitempty,oneof=active disabled"`
	AllowedGroups        *[]int64 `json:"allowed_groups"`
	RestrictPublicGroups *bool    `json:"restrict_public_groups"`
	// GroupRates 用户专属分组倍率配置
	// map[groupID]*rate，nil 表示删除该分组的专属倍率
	GroupRates map[int64]*float64 `json:"group_rates"`
}

// UpdateBalanceRequest represents balance update request
type UpdateBalanceRequest struct {
	Balance   float64 `json:"balance" binding:"required,gt=0"`
	Operation string  `json:"operation" binding:"required,oneof=set add subtract"`
	Notes     string  `json:"notes"`
}

type BindUserAuthIdentityRequest struct {
	ProviderType    string                              `json:"provider_type"`
	ProviderKey     string                              `json:"provider_key"`
	ProviderSubject string                              `json:"provider_subject"`
	Issuer          *string                             `json:"issuer"`
	Metadata        map[string]any                      `json:"metadata"`
	Channel         *BindUserAuthIdentityChannelRequest `json:"channel"`
}

type BindUserAuthIdentityChannelRequest struct {
	Channel        string         `json:"channel"`
	ChannelAppID   string         `json:"channel_app_id"`
	ChannelSubject string         `json:"channel_subject"`
	Metadata       map[string]any `json:"metadata"`
}

// List handles listing all users with pagination
// GET /api/v1/admin/users
// Query params:
//   - status: filter by user status
//   - role: filter by user role
//   - search: search in email, username
//   - attr[{id}]: filter by custom attribute value, e.g. attr[1]=company
//   - group_name: fuzzy filter by allowed group name
//   - api_key_group_id: filter by the exact group bound to the user's API keys
func (h *UserHandler) List(c *gin.Context) {
	page, pageSize := response.ParsePagination(c)

	search := c.Query("search")
	// 标准化和验证 search 参数
	search = strings.TrimSpace(search)
	if runes := []rune(search); len(runes) > 100 {
		search = string(runes[:100])
	}

	filters := service.UserListFilters{
		Status:          c.Query("status"),
		ExcludeDisabled: parseBoolQueryWithDefault(c.Query("exclude_disabled"), false),
		Role:            c.Query("role"),
		Search:          search,
		GroupName:       strings.TrimSpace(c.Query("group_name")),
		Attributes:      parseAttributeFilters(c),
	}
	if raw := strings.TrimSpace(c.Query("api_key_group_id")); raw != "" {
		if id, parseErr := strconv.ParseInt(raw, 10, 64); parseErr == nil && id > 0 {
			filters.APIKeyGroupID = id
		}
	}
	sortBy := c.DefaultQuery("sort_by", "created_at")
	sortOrder := c.DefaultQuery("sort_order", "desc")
	if raw, ok := c.GetQuery("include_subscriptions"); ok {
		includeSubscriptions := parseBoolQueryWithDefault(raw, true)
		filters.IncludeSubscriptions = &includeSubscriptions
	}
	// 受限管理密钥不隐式获得订阅/配额等整页关联数据。
	principal := adminaccess.FromContext(c.Request.Context())
	if principal != nil {
		includeSubscriptions := false
		filters.IncludeSubscriptions = &includeSubscriptions
	}
	if raw, ok := c.GetQuery("include_allowed_groups"); ok {
		includeAllowedGroups := parseBoolQueryWithDefault(raw, true)
		filters.IncludeAllowedGroups = &includeAllowedGroups
	}
	// include_platform_quotas=true 时把整页用户配额一次性批量查出并内联进响应。
	// 默认关闭，保持旧调用方的响应形状不变，也不额外付出一次查询。
	includePlatformQuotas := false
	if raw, ok := c.GetQuery("include_platform_quotas"); ok {
		includePlatformQuotas = parseBoolQueryWithDefault(raw, false)
	}
	// include_last_used_at=false skips one MAX(created_at) lookup per user.
	// The admin list hides this column by default; only ask for it when the
	// column is visible (or when sorting by it).
	if raw, ok := c.GetQuery("include_last_used_at"); ok {
		includeLastUsedAt := parseBoolQueryWithDefault(raw, true)
		filters.IncludeLastUsedAt = &includeLastUsedAt
	}

	users, total, err := h.adminService.ListUsers(c.Request.Context(), page, pageSize, filters, sortBy, sortOrder)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	if principal != nil {
		out := make([]any, len(users))
		for i := range users {
			out[i] = adminUserResponse(c, &users[i])
		}
		response.Paginated(c, out, total, page, pageSize)
		return
	}

	// Batch get current concurrency (nil map if unavailable)
	var loadInfo map[int64]*service.UserLoadInfo
	if len(users) > 0 && h.concurrencyService != nil {
		usersConcurrency := make([]service.UserWithConcurrency, len(users))
		for i := range users {
			usersConcurrency[i] = service.UserWithConcurrency{
				ID:             users[i].ID,
				MaxConcurrency: users[i].Concurrency,
			}
		}
		loadInfo, _ = h.concurrencyService.GetUsersLoadBatch(c.Request.Context(), usersConcurrency)
	}

	// Build response with concurrency info
	out := make([]UserWithConcurrency, len(users))
	for i := range users {
		out[i] = UserWithConcurrency{
			AdminUser: *dto.UserFromServiceAdmin(&users[i]),
		}
		if info := loadInfo[users[i].ID]; info != nil {
			out[i].CurrentConcurrency = info.CurrentConcurrency
		}
	}

	attachPlatformQuotas(c, h, out, includePlatformQuotas)

	response.Paginated(c, out, total, page, pageSize)
}

// attachPlatformQuotas 用一次批量查询把整页用户的平台配额填进响应。
// 相比前端逐行请求：1 次 HTTP + 1 条 IN 查询（原先 N 次 HTTP、N 次用户存在性校验、N 次查询）。
// 配额读取失败时不阻断列表（与并发信息一致，失败即留空）。
func attachPlatformQuotas(c *gin.Context, h *UserHandler, out []UserWithConcurrency, enabled bool) {
	if !enabled || h.userPlatformQuotaRepo == nil || len(out) == 0 {
		return
	}
	ids := make([]int64, 0, len(out))
	seen := make(map[int64]struct{}, len(out))
	for i := range out {
		id := out[i].ID
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	quotas, err := h.userPlatformQuotaRepo.ListByUsers(c.Request.Context(), ids)
	if err != nil || len(quotas) == 0 {
		return
	}
	now := time.Now().UTC()
	for i := range out {
		records := quotas[out[i].ID]
		if len(records) == 0 {
			continue
		}
		list := make([]map[string]any, 0, len(records))
		for _, record := range records {
			list = append(list, quotaview.LazyZeroQuotaForResponse(record, now, true))
		}
		out[i].PlatformQuotas = list
	}
}

// parseAttributeFilters extracts attribute filters from query params
// Format: attr[{attributeID}]=value, e.g. attr[1]=company&attr[2]=developer
func parseAttributeFilters(c *gin.Context) map[int64]string {
	result := make(map[int64]string)

	// Get all query params and look for attr[*] pattern
	for key, values := range c.Request.URL.Query() {
		if len(values) == 0 || values[0] == "" {
			continue
		}
		// Check if key matches pattern attr[{id}]
		if len(key) > 5 && key[:5] == "attr[" && key[len(key)-1] == ']' {
			idStr := key[5 : len(key)-1]
			id, err := strconv.ParseInt(idStr, 10, 64)
			if err == nil && id > 0 {
				result[id] = values[0]
			}
		}
	}

	return result
}

// GetByID handles getting a user by ID
// GET /api/v1/admin/users/:id
func (h *UserHandler) GetByID(c *gin.Context) {
	userID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid user ID")
		return
	}

	var user *service.User
	if c.Query("include_deleted") == "true" {
		user, err = h.adminService.GetUserIncludeDeleted(c.Request.Context(), userID)
	} else {
		user, err = h.adminService.GetUser(c.Request.Context(), userID)
	}
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, adminUserResponse(c, user))
}

// UserGroupLoad is one group row in the admin user load hover payload.
type UserGroupLoad struct {
	GroupID   int64    `json:"group_id"`
	GroupName string   `json:"group_name,omitempty"`
	Inflight  int      `json:"inflight"`
	Models    []string `json:"models,omitempty"`
}

// UserLoadResponse is the lazy hover payload for /admin/users/:id/load.
// It deliberately contains no usage-log history: the hover only needs the live
// counters and which groups those in-flight requests belong to.
type UserLoadResponse struct {
	UserID             int64           `json:"user_id"`
	CurrentConcurrency int             `json:"current_concurrency"`
	WaitingCount       int             `json:"waiting_count"`
	LoadRate           int             `json:"load_rate"`
	MaxConcurrency     int             `json:"max_concurrency"`
	Groups             []UserGroupLoad `json:"groups"`
}

// GetLoad returns the live concurrency of one user and the per-group split of
// their in-flight requests. It is fetched only when an admin opens the capacity
// hover, so it stays off the list first-screen path.
// GET /api/v1/admin/users/:id/load
func (h *UserHandler) GetLoad(c *gin.Context) {
	userID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || userID <= 0 {
		response.BadRequest(c, "Invalid user ID")
		return
	}

	user, err := h.adminService.GetUser(c.Request.Context(), userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	out := UserLoadResponse{UserID: userID, MaxConcurrency: user.Concurrency, Groups: []UserGroupLoad{}}
	if h.concurrencyService != nil {
		loads, loadErr := h.concurrencyService.GetUsersLoadBatch(c.Request.Context(), []service.UserWithConcurrency{{
			ID:             userID,
			MaxConcurrency: user.Concurrency,
		}})
		if loadErr == nil {
			if info := loads[userID]; info != nil {
				out.CurrentConcurrency = info.CurrentConcurrency
				out.WaitingCount = info.WaitingCount
				out.LoadRate = info.LoadRate
			}
		}
	}

	rows := service.VisibleUsageInflight(c.Request.Context(), userID, usagestats.UsageLogFilters{UserID: userID}, nil)
	groups := service.SummarizeUserGroupLoad(rows)
	out.Groups = make([]UserGroupLoad, 0, len(groups))
	for _, group := range groups {
		out.Groups = append(out.Groups, UserGroupLoad{
			GroupID:   group.GroupID,
			GroupName: group.GroupName,
			Inflight:  group.Inflight,
			Models:    group.Models,
		})
	}
	response.Success(c, out)
}

// BindAuthIdentity manually binds a canonical auth identity to a user.
// POST /api/v1/admin/users/:id/auth-identities
func (h *UserHandler) BindAuthIdentity(c *gin.Context) {
	userID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid user ID")
		return
	}

	var req BindUserAuthIdentityRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	input := service.AdminBindAuthIdentityInput{
		ProviderType:    req.ProviderType,
		ProviderKey:     req.ProviderKey,
		ProviderSubject: req.ProviderSubject,
		Issuer:          req.Issuer,
		Metadata:        req.Metadata,
	}
	if req.Channel != nil {
		input.Channel = &service.AdminBindAuthIdentityChannelInput{
			Channel:        req.Channel.Channel,
			ChannelAppID:   req.Channel.ChannelAppID,
			ChannelSubject: req.Channel.ChannelSubject,
			Metadata:       req.Channel.Metadata,
		}
	}

	result, err := h.adminService.BindUserAuthIdentity(c.Request.Context(), userID, input)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

// Create handles creating a new user
// POST /api/v1/admin/users
func (h *UserHandler) Create(c *gin.Context) {
	var req CreateUserRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	// 建号属敏感操作：请求体携带非零余额或授权分组时，即使目标只是普通用户，
	// 也要求最近完成 step-up 2FA（否则建号即绕过 step-up 发钱/授权）。
	// 路由层集中注册表已对 POST /admin/users 统一要求 step-up（fail-closed），
	// 这里按请求内容再做一层，避免将来绕过注册表直接挂 handler。
	if req.Role == service.RoleAdmin || createUserWritesSensitiveFields(&req) {
		if !middleware.EnforceStepUp(c, h.totpService, h.userService, h.settingService) {
			return
		}
	}

	user, err := h.adminService.CreateUser(c.Request.Context(), &service.CreateUserInput{
		Email:                req.Email,
		Password:             req.Password,
		Username:             req.Username,
		Notes:                req.Notes,
		Role:                 req.Role,
		Balance:              req.Balance,
		Concurrency:          req.Concurrency,
		RPMLimit:             req.RPMLimit,
		AllowedGroups:        req.AllowedGroups,
		RestrictPublicGroups: req.RestrictPublicGroups,
		ActorAdminID:         getAdminIDFromContext(c),
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	invalidateDashboardStatsCaches(c.Request.Context())

	response.Success(c, dto.UserFromServiceAdmin(user))
}

// createUserWritesSensitiveFields 判断建号请求是否携带权限/资金敏感字段。
// 余额只允许显式 0（覆盖系统默认初始余额，不产生金额）；非零余额必须走
// POST /admin/users/:id/balance（step-up + 余额流水），service 会直接拒绝。
func createUserWritesSensitiveFields(req *CreateUserRequest) bool {
	if req == nil {
		return false
	}
	if req.Balance != nil && *req.Balance != 0 {
		return true
	}
	return len(req.AllowedGroups) > 0
}

// Update handles updating a user
// PUT /api/v1/admin/users/:id
func (h *UserHandler) Update(c *gin.Context) {
	userID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid user ID")
		return
	}

	var req UpdateUserRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	// 修改他人密码等同于账号接管：必须完成 step-up 二次验证。
	// 未携带 password 的常规资料编辑不触发，避免日常维护被打断。
	if strings.TrimSpace(req.Password) != "" {
		if !middleware.EnforceStepUp(c, h.totpService, h.userService, h.settingService) {
			return
		}
	}

	// 防锁死保护：管理员不能把自己降级为普通用户(单管理员场景下会失去后台访问权)。
	// 与既有"不能禁用/删除 admin"保护一致。降级其他管理员仍然允许。
	if req.Role == service.RoleUser && userID == getAdminIDFromContext(c) {
		response.BadRequest(c, "cannot demote yourself from admin")
		return
	}

	// 加载目标用户用于“字段是否真的变更”判断：前端编辑表单会回传未修改的
	// email/role/concurrency/rpm_limit，只有真实变更的敏感字段才触发 step-up。
	target, err := h.adminService.GetUser(c.Request.Context(), userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	// 邮箱是登录身份与密码找回的接收地址：改它等于把账号控制权转移到新邮箱，
	// 攻击者「改邮箱 → 忘记密码」即可接管账号。管理员账号一律要求 step-up；
	// 普通真人账号（真实邮箱）同样要求。第三方 OAuth 合成邮箱（@*-connect.invalid）
	// 没有真实收件箱，改邮箱属于补全登录身份，不触发，避免打断首次绑定。
	stepUpEnforced := false
	if userEmailChangeRequested(target, req.Email) &&
		(target.Role == service.RoleAdmin || !service.IsSyntheticConnectEmail(target.Email)) {
		if !middleware.EnforceStepUp(c, h.totpService, h.userService, h.settingService) {
			return
		}
		stepUpEnforced = true
	}

	// 降级管理员会移除其管理员 TOTP 保护，必须校验操作者的动态码授权。
	// 不受全局 step-up 开关影响；批准标记只由此处设置，不接受请求绑定。
	totpDemotionApproved := false
	if req.Role == service.RoleUser && target.Role == service.RoleAdmin {
		if !middleware.EnforceStepUpAlways(c, h.totpService, h.userService) {
			return
		}
		totpDemotionApproved = true
		stepUpEnforced = true
	}

	// 把普通用户提升为管理员属权限敏感操作：需最近完成 step-up 2FA 验证。
	// 目标已是管理员时（前端编辑表单总是携带 role）不触发，避免日常编辑被打断。
	if req.Role == service.RoleAdmin && target.Role != service.RoleAdmin {
		if !middleware.EnforceStepUp(c, h.totpService, h.userService, h.settingService) {
			return
		}
		stepUpEnforced = true
	}

	// 启停账号、分组授权（allowed_groups / restrict_public_groups）、用户专属倍率、
	// 并发与 RPM 上限均属账号安全或权限敏感操作，统一要求 step-up 二次验证。
	// 普通资料字段（username/notes）以及前端回传但未变更的字段不触发。
	if !stepUpEnforced && updateUserRequiresStepUp(target, req) {
		if !middleware.EnforceStepUp(c, h.totpService, h.userService, h.settingService) {
			return
		}
	}

	// 使用指针类型直接传递，nil 表示未提供该字段
	user, err := h.adminService.UpdateUser(c.Request.Context(), userID, &service.UpdateUserInput{
		Email:                req.Email,
		Password:             req.Password,
		Username:             req.Username,
		Notes:                req.Notes,
		Role:                 req.Role,
		Balance:              req.Balance,
		Concurrency:          req.Concurrency,
		RPMLimit:             req.RPMLimit,
		Status:               req.Status,
		AllowedGroups:        req.AllowedGroups,
		RestrictPublicGroups: req.RestrictPublicGroups,
		GroupRates:           req.GroupRates,
		ActorAdminID:         getAdminIDFromContext(c),
		TotpDemotionApproved: totpDemotionApproved,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	// 分组配置（专属倍率 / 可用分组 / 限制公开分组）变更属改钱改权限：审计里
	// 必须能回溯旧值与新值。只记分组 ID 与倍率数字；SetAuditExtra 走键白名单，
	// 请求体里的密码、邮箱等敏感值不会进入这条摘要。
	setUserGroupConfigAuditExtra(c, target, req)

	// 管理员改密 / 启停账号 / 改角色后，目标的 5 分钟 2FA 凭证必须立即作废，
	// 否则旧凭证能在安全状态已变更后继续跳过动态码（最多 5 分钟窗口）。
	if req.Password != "" ||
		(req.Status != "" && req.Status != target.Status) ||
		(req.Role != "" && req.Role != target.Role) {
		h.revokeTwoFactorGrants(c, userID)
	}
	h.notifyUserBalanceChanged(userID)

	response.Success(c, dto.UserFromServiceAdmin(user))
}

// userEmailChangeRequested 判断请求是否真的要把目标账号邮箱改成另一个地址。
// 前端编辑表单会回传未修改的 email，因此必须按「值是否变化」判断。
func userEmailChangeRequested(target *service.User, requestedEmail string) bool {
	email := strings.TrimSpace(requestedEmail)
	if email == "" {
		return false
	}
	if target == nil {
		return true
	}
	return !strings.EqualFold(email, strings.TrimSpace(target.Email))
}

// updateUserRequiresStepUp 判断一次管理员用户更新是否改动了敏感字段。
// 前端编辑表单会回传未修改的 concurrency/rpm_limit 等字段，因此逐项与当前值
// 比较；只有真实变更才返回 true。密码/邮箱/角色由 Update 内独立门控处理。
func updateUserRequiresStepUp(target *service.User, req UpdateUserRequest) bool {
	if target == nil {
		return true
	}
	if req.Status != "" && req.Status != target.Status {
		return true
	}
	if req.AllowedGroups != nil && !sameInt64SetForStepUp(*req.AllowedGroups, target.AllowedGroups) {
		return true
	}
	if req.RestrictPublicGroups != nil && *req.RestrictPublicGroups != target.RestrictPublicGroups {
		return true
	}
	if req.Concurrency != nil && *req.Concurrency != target.Concurrency {
		return true
	}
	if req.RPMLimit != nil && *req.RPMLimit != target.RPMLimit {
		return true
	}
	return groupRatesChangedForStepUp(target.GroupRates, req.GroupRates)
}

func sameInt64SetForStepUp(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	counts := make(map[int64]int, len(a))
	for _, v := range a {
		counts[v]++
	}
	for _, v := range b {
		if counts[v] == 0 {
			return false
		}
		counts[v]--
	}
	return true
}

// groupRatesChangedForStepUp 复刻 SyncUserGroupRates 的语义：nil 表示不修改；
// 空 map 表示清空该用户全部专属倍率；非空 map 只处理列出的分组（nil 值=删除）。
func groupRatesChangedForStepUp(current map[int64]float64, next map[int64]*float64) bool {
	if next == nil {
		return false
	}
	if len(next) == 0 {
		// 空集合会清空全部专属倍率，属资金敏感变更。
		return true
	}
	for groupID, rate := range next {
		currentRate, exists := current[groupID]
		if rate == nil {
			if exists {
				return true
			}
			continue
		}
		if !exists || currentRate != *rate {
			return true
		}
	}
	return false
}

// setUserGroupConfigAuditExtra 把本次用户更新里真实发生的分组配置变更写进审计摘要。
//
// 用户分组配置弹窗同时能改「专属倍率」（直接决定实付价格）与「可用分组/限制公开
// 分组」（直接改变访问权限）。只有 step-up 门控、不落旧/新值时，事后无法对账
// 「这次保存到底把谁的价格改成了多少」，所以这里补一份前后值摘要：只含分组 ID、
// 倍率数字与开关，均为非敏感标量；请求体（可能含密码/邮箱）不经过这里。
func setUserGroupConfigAuditExtra(c *gin.Context, target *service.User, req UpdateUserRequest) {
	if c == nil || target == nil {
		return
	}
	fields := map[string]any{"target_user_id": target.ID}

	if req.GroupRates != nil {
		nextRates := effectiveUserGroupRates(target.GroupRates, req.GroupRates)
		oldChanged, newChanged := changedUserGroupRates(target.GroupRates, nextRates)
		if len(newChanged) > 0 {
			fields["user_group_rates_old"] = marshalAuditJSON(oldChanged)
			fields["user_group_rates_new"] = marshalAuditJSON(newChanged)
			fields["user_group_rates_changed"] = len(newChanged)
		}
	}

	if req.AllowedGroups != nil && !sameInt64SetForStepUp(*req.AllowedGroups, target.AllowedGroups) {
		fields["user_allowed_groups_old"] = compactAuditGroupIDs(target.AllowedGroups)
		fields["user_allowed_groups_new"] = compactAuditGroupIDs(*req.AllowedGroups)
		fields["user_allowed_groups_changed"] = true
	}

	if req.RestrictPublicGroups != nil && *req.RestrictPublicGroups != target.RestrictPublicGroups {
		fields["user_restrict_public_groups_old"] = target.RestrictPublicGroups
		fields["user_restrict_public_groups_new"] = *req.RestrictPublicGroups
		fields["user_restrict_public_groups_changed"] = true
	}

	// target_user_id 之外的键都只在真实变更时写入；没有变更就不留噪声。
	if len(fields) > 1 {
		middleware.SetAuditExtra(c, fields)
	}
}

// effectiveUserGroupRates 复刻 SyncUserGroupRates 的语义计算保存后的倍率表：
// nil 表示不修改；空 map 表示清空该用户全部专属倍率；非空 map 逐分组写入或删除。
func effectiveUserGroupRates(current map[int64]float64, next map[int64]*float64) map[int64]float64 {
	out := make(map[int64]float64, len(current))
	for groupID, rate := range current {
		out[groupID] = rate
	}
	if next == nil {
		return out
	}
	if len(next) == 0 {
		return map[int64]float64{}
	}
	for groupID, rate := range next {
		if rate == nil {
			delete(out, groupID)
			continue
		}
		out[groupID] = *rate
	}
	return out
}

// changedUserGroupRates 返回新旧倍率表之间真实变化的条目。
// old 只含原本有旧值的分组；new 中 nil 表示该分组的专属倍率被删除。
func changedUserGroupRates(current, next map[int64]float64) (oldChanged map[int64]float64, newChanged map[int64]*float64) {
	oldChanged = map[int64]float64{}
	newChanged = map[int64]*float64{}
	for groupID, rate := range next {
		oldRate, existed := current[groupID]
		if existed && oldRate == rate {
			continue
		}
		value := rate
		newChanged[groupID] = &value
		if existed {
			oldChanged[groupID] = oldRate
		}
	}
	for groupID, oldRate := range current {
		if _, exists := next[groupID]; exists {
			continue
		}
		oldChanged[groupID] = oldRate
		newChanged[groupID] = nil
	}
	return oldChanged, newChanged
}

// marshalAuditJSON 把变更摘要压成稳定 JSON 字符串（encoding/json 对 map key
// 排序）。审计 extra 只接受标量，不能直接塞 map。
func marshalAuditJSON(value any) string {
	if value == nil {
		return ""
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(raw)
}

// compactAuditGroupIDs 把分组 ID 列表压成 "2,3,7" 形式的稳定字符串（去重、
// 升序、跳过非法 ID）。审计只记分组 ID，不记分组名和用户可读信息。
func compactAuditGroupIDs(ids []int64) string {
	if len(ids) == 0 {
		return ""
	}
	sorted := append([]int64(nil), ids...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	parts := make([]string, 0, len(sorted))
	var last int64 = -1
	for _, id := range sorted {
		if id <= 0 || id == last {
			continue
		}
		last = id
		parts = append(parts, strconv.FormatInt(id, 10))
	}
	return strings.Join(parts, ",")
}

// Delete handles deleting a user
// DELETE /api/v1/admin/users/:id
func (h *UserHandler) Delete(c *gin.Context) {
	userID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid user ID")
		return
	}

	err = h.adminService.DeleteUser(c.Request.Context(), userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	// 删除账号等同于永久下线：清掉全部 5 分钟 2FA 凭证。
	h.revokeTwoFactorGrants(c, userID)
	h.notifyUserBalanceChanged(userID)
	invalidateDashboardStatsCaches(c.Request.Context())

	response.Success(c, gin.H{"message": "User deleted successfully"})
}

// revokeTwoFactorGrants 撤销目标用户全部未过期的 5 分钟 2FA 凭证。
// 撤销失败不回滚已完成的安全状态变更，但必须留日志（窗口最多 5 分钟）。
func (h *UserHandler) revokeTwoFactorGrants(c *gin.Context, userID int64) {
	if h == nil || h.totpService == nil || userID <= 0 || c == nil {
		return
	}
	if err := h.totpService.RevokeTwoFactorGrantsForUser(c.Request.Context(), userID); err != nil {
		slog.Warn("revoke two-factor grants after admin security change failed",
			"user_id", userID, "error", err)
	}
}

// UpdateBalance handles updating user balance
// POST /api/v1/admin/users/:id/balance
func (h *UserHandler) UpdateBalance(c *gin.Context) {
	userID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid user ID")
		return
	}

	var req UpdateBalanceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	idempotencyPayload := struct {
		UserID int64                `json:"user_id"`
		Body   UpdateBalanceRequest `json:"body"`
	}{
		UserID: userID,
		Body:   req,
	}
	executeAdminIdempotentJSONWithResponse(c, "admin.users.balance.update", idempotencyPayload, service.DefaultWriteIdempotencyTTL(), func(ctx context.Context) (any, error) {
		user, execErr := h.adminService.UpdateUserBalance(ctx, userID, req.Balance, req.Operation, req.Notes)
		if execErr != nil {
			return nil, execErr
		}
		h.notifyUserBalanceChanged(userID)
		invalidateDashboardStatsCaches(ctx)
		return dto.UserFromServiceAdmin(user), nil
	}, func(data any) any {
		// 成功确认不隐式授予用户资料或余额读取权限；缓存重放也必须经过此边界。
		if adminaccess.FromContext(c.Request.Context()) != nil {
			return gin.H{"id": userID}
		}
		return data
	})
}

// GetUserAPIKeys handles getting user's API keys
// GET /api/v1/admin/users/:id/api-keys
func (h *UserHandler) GetUserAPIKeys(c *gin.Context) {
	userID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid user ID")
		return
	}

	page, pageSize := response.ParsePagination(c)
	sortBy := c.DefaultQuery("sort_by", "created_at")
	sortOrder := c.DefaultQuery("sort_order", "desc")

	keys, total, err := h.adminService.GetUserAPIKeys(c.Request.Context(), userID, page, pageSize, sortBy, sortOrder)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	out := make([]dto.APIKey, 0, len(keys))
	for i := range keys {
		out = append(out, *dto.APIKeyFromService(&keys[i]))
	}
	response.Paginated(c, out, total, page, pageSize)
}

// GetUserUsage handles getting user's usage statistics
// GET /api/v1/admin/users/:id/usage
func (h *UserHandler) GetUserUsage(c *gin.Context) {
	userID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid user ID")
		return
	}

	period := c.DefaultQuery("period", "month")

	stats, err := h.adminService.GetUserUsageStats(c.Request.Context(), userID, period)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, stats)
}

type userBalanceHistoryRefundReader interface {
	GetUserBalanceHistoryWithRefund(ctx context.Context, userID int64, page, pageSize int, codeType string) ([]service.RedeemCode, int64, float64, float64, error)
}

// GetBalanceHistory handles getting user's balance/concurrency change history
// GET /api/v1/admin/users/:id/balance-history
// Query params:
//   - type: filter by record type (balance, affiliate_balance, admin_balance, concurrency, admin_concurrency, subscription)
func (h *UserHandler) GetBalanceHistory(c *gin.Context) {
	userID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid user ID")
		return
	}

	page, pageSize := response.ParsePagination(c)
	codeType := c.Query("type")

	var (
		codes          []service.RedeemCode
		total          int64
		totalRecharged float64
		refundedAmount float64
	)
	if reader, ok := h.adminService.(userBalanceHistoryRefundReader); ok {
		codes, total, totalRecharged, refundedAmount, err = reader.GetUserBalanceHistoryWithRefund(c.Request.Context(), userID, page, pageSize, codeType)
	} else {
		codes, total, totalRecharged, err = h.adminService.GetUserBalanceHistory(c.Request.Context(), userID, page, pageSize, codeType)
	}
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	// Convert to admin DTO (includes notes field for admin visibility)
	out := make([]dto.AdminRedeemCode, 0, len(codes))
	for i := range codes {
		out = append(out, *dto.RedeemCodeFromServiceAdmin(&codes[i]))
	}

	// Custom response with total_recharged (net of settled refunds) alongside pagination
	pages := int((total + int64(pageSize) - 1) / int64(pageSize))
	if pages < 1 {
		pages = 1
	}
	payload := gin.H{
		"items":           out,
		"total":           total,
		"page":            page,
		"page_size":       pageSize,
		"pages":           pages,
		"total_recharged": totalRecharged,
	}
	if refundedAmount > 0 {
		payload["refunded_amount"] = refundedAmount
	}
	response.Success(c, payload)
}

// ReplaceGroupRequest represents the request to replace a user's exclusive group
type ReplaceGroupRequest struct {
	OldGroupID int64 `json:"old_group_id" binding:"required,gt=0"`
	NewGroupID int64 `json:"new_group_id" binding:"required,gt=0"`
}

// ReplaceGroup handles replacing a user's exclusive group
// POST /api/v1/admin/users/:id/replace-group
func (h *UserHandler) ReplaceGroup(c *gin.Context) {
	userID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid user ID")
		return
	}

	var req ReplaceGroupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	result, err := h.adminService.ReplaceUserGroup(c.Request.Context(), userID, req.OldGroupID, req.NewGroupID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{
		"migrated_keys": result.MigratedKeys,
	})
}

// GetUserRPMStatus 返回指定用户当前分钟的 RPM 用量
// GET /api/v1/admin/users/:id/rpm-status
func (h *UserHandler) GetUserRPMStatus(c *gin.Context) {
	userID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid user ID")
		return
	}

	status, err := h.adminService.GetUserRPMStatus(c.Request.Context(), userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, status)
}

// BatchUpdateConcurrency 批量修改用户并发数
// POST /api/v1/admin/users/batch-concurrency
type BatchUpdateConcurrencyRequest struct {
	UserIDs     []int64 `json:"user_ids"`
	All         bool    `json:"all"`
	Concurrency int     `json:"concurrency"`
	Mode        string  `json:"mode" binding:"required,oneof=set add"`
}

func (h *UserHandler) BatchUpdateConcurrency(c *gin.Context) {
	var req BatchUpdateConcurrencyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if !req.All && len(req.UserIDs) == 0 {
		response.BadRequest(c, "user_ids is required unless all=true")
		return
	}
	if len(req.UserIDs) > 500 {
		response.BadRequest(c, "user_ids cannot exceed 500")
		return
	}

	var userIDs []int64
	if req.All {
		// Fetch all user IDs via pagination without expensive association/usage lookups.
		page := 1
		const pageSize = 500
		noExtra := false
		idOnlyFilters := service.UserListFilters{
			IncludeSubscriptions: &noExtra,
			IncludeAllowedGroups: &noExtra,
			IncludeLastUsedAt:    &noExtra,
		}
		for {
			users, _, err := h.adminService.ListUsers(c.Request.Context(), page, pageSize, idOnlyFilters, "id", "asc")
			if err != nil {
				response.ErrorFrom(c, err)
				return
			}
			for _, u := range users {
				userIDs = append(userIDs, u.ID)
			}
			if len(users) < pageSize {
				break
			}
			page++
		}
	} else {
		userIDs = req.UserIDs
	}

	if len(userIDs) == 0 {
		response.Success(c, gin.H{"affected": 0})
		return
	}

	affected, err := h.adminService.BatchUpdateConcurrency(c.Request.Context(), userIDs, req.Concurrency, req.Mode)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"affected": affected})
}

// BatchUpdateLimits overwrites concurrency and/or RPM limits for multiple users.
// POST /api/v1/admin/users/batch-limits
type BatchUpdateLimitsRequest struct {
	UserIDs     []int64 `json:"user_ids"`
	All         bool    `json:"all"`
	Concurrency *int    `json:"concurrency" binding:"omitempty,min=0"`
	RPMLimit    *int    `json:"rpm_limit" binding:"omitempty,min=0"`
}

func (h *UserHandler) BatchUpdateLimits(c *gin.Context) {
	var req BatchUpdateLimitsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if req.Concurrency == nil && req.RPMLimit == nil {
		response.BadRequest(c, "at least one of concurrency or rpm_limit is required")
		return
	}
	if !req.All && len(req.UserIDs) == 0 {
		response.BadRequest(c, "user_ids is required unless all=true")
		return
	}
	if !req.All && len(req.UserIDs) > 500 {
		response.BadRequest(c, "user_ids cannot exceed 500")
		return
	}

	userIDs := req.UserIDs
	if req.All {
		userIDs = nil
		page := 1
		const pageSize = 500
		noExtra := false
		idOnlyFilters := service.UserListFilters{
			IncludeSubscriptions: &noExtra,
			IncludeAllowedGroups: &noExtra,
			IncludeLastUsedAt:    &noExtra,
		}
		for {
			users, _, err := h.adminService.ListUsers(c.Request.Context(), page, pageSize, idOnlyFilters, "id", "asc")
			if err != nil {
				response.ErrorFrom(c, err)
				return
			}
			for _, user := range users {
				userIDs = append(userIDs, user.ID)
			}
			if len(users) < pageSize {
				break
			}
			page++
		}
	}

	if len(userIDs) == 0 {
		response.Success(c, gin.H{"affected": 0})
		return
	}

	affected, err := h.adminService.BatchUpdateLimits(
		c.Request.Context(),
		userIDs,
		req.Concurrency,
		req.RPMLimit,
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"affected": affected})
}

// GetUserPlatformQuotas GET /admin/users/:id/platform-quotas
// admin 视角：D14 lazy 归零 + 暴露 *_window_start 调试字段
func (h *UserHandler) GetUserPlatformQuotas(c *gin.Context) {
	idStr := c.Param("id")
	userID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		response.BadRequest(c, "invalid user id")
		return
	}
	if h.userPlatformQuotaRepo == nil {
		response.Success(c, map[string]any{"platform_quotas": []any{}})
		return
	}
	// 校验用户存在：与 PUT/POST 路径一致，不存在返回 404 而非空数组（避免 admin 界面误判用户存在）。
	if _, err := h.adminService.GetUser(c.Request.Context(), userID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	records, err := h.userPlatformQuotaRepo.ListByUser(c.Request.Context(), userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	now := time.Now().UTC()
	out := make([]map[string]any, 0, len(records))
	for _, r := range records {
		out = append(out, quotaview.LazyZeroQuotaForResponse(r, now, true)) // true = 暴露 window_start
	}
	response.Success(c, map[string]any{"platform_quotas": out})
}

// UpdateUserPlatformQuotasRequest is the body for PUT /admin/users/:id/platform-quotas.
type UpdateUserPlatformQuotasRequest struct {
	Quotas []PlatformQuotaInput `json:"quotas" binding:"required"`
}

// PlatformQuotaInput 单平台限额输入；limit 字段为 nil 表示不限制。
type PlatformQuotaInput struct {
	Platform        string   `json:"platform" binding:"required"`
	DailyLimitUSD   *float64 `json:"daily_limit_usd"`
	WeeklyLimitUSD  *float64 `json:"weekly_limit_usd"`
	MonthlyLimitUSD *float64 `json:"monthly_limit_usd"`
}

// platform 合法性由 service.IsAllowedQuotaPlatform / service.AllowedQuotaPlatforms 统一判断（单一源）。

// UpdateUserPlatformQuotas PUT /admin/users/:id/platform-quotas
// 全量替换该用户所有平台限额。
func (h *UserHandler) UpdateUserPlatformQuotas(c *gin.Context) {
	if h.userPlatformQuotaRepo == nil {
		response.Error(c, 503, "platform quota service not available")
		return
	}

	userID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid user ID")
		return
	}

	var req UpdateUserPlatformQuotasRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	if len(req.Quotas) > len(service.AllowedQuotaPlatforms) {
		response.BadRequest(c, fmt.Sprintf("quotas length must be <= %d", len(service.AllowedQuotaPlatforms)))
		return
	}
	seen := make(map[string]struct{}, len(req.Quotas))
	for _, q := range req.Quotas {
		if !service.IsAllowedQuotaPlatform(q.Platform) {
			response.BadRequest(c, "invalid platform: "+q.Platform)
			return
		}
		if _, dup := seen[q.Platform]; dup {
			response.BadRequest(c, "duplicate platform: "+q.Platform)
			return
		}
		seen[q.Platform] = struct{}{}
		// daily_limit_usd / weekly_limit_usd / monthly_limit_usd 的语义：
		//   nil / not set → 无限额（完全放行）
		//   0            → 完全禁用（任何请求都会被拒绝，因为 usage >= 0 恒成立）
		//   > 0          → USD 限额上限
		// 拦截 NaN / ±Inf：客户端可发送超大数（如 1e308 × 2）使 JSON 反序列化得到 +Inf，
		// 进入 DB 后 cache check 中 usage >= limit 永不成立，limit 等同失效。
		for _, f := range []struct {
			name string
			val  *float64
		}{
			{"daily_limit_usd", q.DailyLimitUSD},
			{"weekly_limit_usd", q.WeeklyLimitUSD},
			{"monthly_limit_usd", q.MonthlyLimitUSD},
		} {
			if f.val == nil {
				continue
			}
			v := *f.val
			if v < 0 {
				response.BadRequest(c, f.name+" must be >= 0")
				return
			}
			if math.IsNaN(v) || math.IsInf(v, 0) {
				response.BadRequest(c, f.name+" must be a finite number")
				return
			}
		}
	}

	records := make([]service.UserPlatformQuotaRecord, 0, len(req.Quotas))
	for _, q := range req.Quotas {
		records = append(records, service.UserPlatformQuotaRecord{
			UserID:          userID,
			Platform:        q.Platform,
			DailyLimitUSD:   q.DailyLimitUSD,
			WeeklyLimitUSD:  q.WeeklyLimitUSD,
			MonthlyLimitUSD: q.MonthlyLimitUSD,
		})
	}

	ctx := c.Request.Context()
	// 校验用户是否存在，避免 FK 违反导致 500；用户不存在时返回 404。
	if _, err := h.adminService.GetUser(ctx, userID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	// 在 UpsertForUser 之前抓取 before snapshot 用于审计 before/after 对比。
	// ListByUser 失败不阻断主操作（best-effort），仅记录降级 warn。
	beforeRecords, beforeErr := h.userPlatformQuotaRepo.ListByUser(ctx, userID)
	if beforeErr != nil {
		slog.Warn("quota audit before snapshot failed", "user_id", userID, "err", beforeErr)
	}
	if err := h.userPlatformQuotaRepo.UpsertForUser(ctx, userID, records); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	beforeByPlatform := make(map[string]service.UserPlatformQuotaRecord, len(beforeRecords))
	for _, r := range beforeRecords {
		beforeByPlatform[r.Platform] = r
	}
	afterPlatforms := make(map[string]struct{}, len(records))
	for _, r := range records {
		afterPlatforms[r.Platform] = struct{}{}
	}
	changes := make([]map[string]any, 0, len(records))
	for _, r := range records {
		entry := map[string]any{
			"platform":          r.Platform,
			"daily_limit_usd":   r.DailyLimitUSD,
			"weekly_limit_usd":  r.WeeklyLimitUSD,
			"monthly_limit_usd": r.MonthlyLimitUSD,
		}
		if prev, ok := beforeByPlatform[r.Platform]; ok {
			entry["before_daily_limit_usd"] = prev.DailyLimitUSD
			entry["before_weekly_limit_usd"] = prev.WeeklyLimitUSD
			entry["before_monthly_limit_usd"] = prev.MonthlyLimitUSD
		}
		changes = append(changes, entry)
	}
	// 补 removed 条目：before 存在但 after 缺失 = 该平台被软删除。
	// 缺少这条记录，审计消费方无法察觉"管理员把某平台从配额列表移除"的操作（合规盲区）。
	for _, prev := range beforeRecords {
		if _, kept := afterPlatforms[prev.Platform]; kept {
			continue
		}
		changes = append(changes, map[string]any{
			"platform":                 prev.Platform,
			"removed":                  true,
			"before_daily_limit_usd":   prev.DailyLimitUSD,
			"before_weekly_limit_usd":  prev.WeeklyLimitUSD,
			"before_monthly_limit_usd": prev.MonthlyLimitUSD,
		})
	}
	// before_snapshot_available 让审计消费方能识别 changes 中是否带 before_* 字段；
	// false 时所有 entry 都会缺失 before_*_limit_usd，仅有 after 视图。
	slog.Info("admin.quota_updated",
		"actor_admin_id", getAdminIDFromContext(c),
		"target_user_id", userID,
		"platform_count", len(records),
		"before_snapshot_available", beforeErr == nil,
		"changes", changes)

	// 失效 cache：对全部允许的 platform 统一 invalidate。
	// Trade-off：精确失效（仅 req 涉及平台 + 被软删平台）需 upsert 前额外 ListByUser，
	// 增加一次 DB 查询和逻辑复杂度。由于 AllowedQuotaPlatforms 数量很少，
	// 全量 invalidate 的额外开销可接受，且能可靠覆盖软删除场景。
	if h.billingCache != nil {
		for _, p := range service.AllowedQuotaPlatforms {
			if err := h.billingCache.DeleteUserPlatformQuotaCache(ctx, userID, p); err != nil {
				slog.Error("ALERT: quota cache invalidation failed after UpsertForUser; limit 生效可能延迟至 sentinel TTL(最长 1h),需人工确认或重试失效", "user_id", userID, "platform", p, "err", err)
			}
		}
	}

	// 返回最新状态
	if scopedAdminWriteOnly(c, "users.quotas.read") {
		response.Success(c, gin.H{"id": userID})
		return
	}
	now := time.Now().UTC()
	records2, err := h.userPlatformQuotaRepo.ListByUser(ctx, userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]map[string]any, 0, len(records2))
	for i := range records2 {
		out = append(out, quotaview.LazyZeroQuotaForResponse(records2[i], now, true))
	}
	response.Success(c, map[string]any{"platform_quotas": out})
}

// ResetUserPlatformQuotaWindowRequest is the body for POST /admin/users/:id/platform-quotas/reset.
type ResetUserPlatformQuotaWindowRequest struct {
	Platform string `json:"platform" binding:"required"`
	Window   string `json:"window" binding:"required"`
}

var allowedWindowsForQuotaReset = map[string]struct{}{
	"daily":   {},
	"weekly":  {},
	"monthly": {},
}

// ResetUserPlatformQuotaWindow POST /admin/users/:id/platform-quotas/reset
// 立即归零指定 (platform, window) 的用量并更新 window_start。
func (h *UserHandler) ResetUserPlatformQuotaWindow(c *gin.Context) {
	if h.userPlatformQuotaRepo == nil {
		response.Error(c, 503, "platform quota service not available")
		return
	}

	userID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid user ID")
		return
	}

	var req ResetUserPlatformQuotaWindowRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	if !service.IsAllowedQuotaPlatform(req.Platform) {
		response.BadRequest(c, "invalid platform: "+req.Platform)
		return
	}
	if _, ok := allowedWindowsForQuotaReset[req.Window]; !ok {
		response.BadRequest(c, "invalid window: "+req.Window)
		return
	}

	ctx := c.Request.Context()
	// 校验用户是否存在，避免对不存在的用户执行操作返回误导性的 500。
	if _, err := h.adminService.GetUser(ctx, userID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	now := time.Now().UTC()
	if err := h.userPlatformQuotaRepo.ResetExpiredWindow(ctx, userID, req.Platform, req.Window, now); err != nil {
		if errors.Is(err, service.ErrUserPlatformQuotaNotFound) {
			response.NotFound(c, "user platform quota not found")
			return
		}
		response.ErrorFrom(c, err)
		return
	}

	slog.Info("admin.quota_window_reset",
		"actor_admin_id", getAdminIDFromContext(c),
		"target_user_id", userID,
		"platform", req.Platform,
		"window", req.Window)

	if h.billingCache != nil {
		if err := h.billingCache.DeleteUserPlatformQuotaCache(ctx, userID, req.Platform); err != nil {
			slog.Error("ALERT: quota cache invalidation failed after ResetExpiredWindow; 窗口重置可能延迟至 sentinel TTL(最长 1h)", "user_id", userID, "platform", req.Platform, "err", err)
		}
	}

	if scopedAdminWriteOnly(c, "users.quotas.read") {
		response.Success(c, gin.H{"id": userID})
		return
	}

	records, err := h.userPlatformQuotaRepo.ListByUser(ctx, userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]map[string]any, 0, len(records))
	for i := range records {
		out = append(out, quotaview.LazyZeroQuotaForResponse(records[i], now, true))
	}
	response.Success(c, map[string]any{"platform_quotas": out})
}

// UnlockUserLogin clears the per-email failed-login lockout for a user.
// POST /api/v1/admin/users/:id/unlock-login
func (h *UserHandler) UnlockUserLogin(c *gin.Context) {
	userID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || userID <= 0 {
		response.BadRequest(c, "Invalid user ID")
		return
	}
	user, err := h.adminService.GetUser(c.Request.Context(), userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if h.loginLockoutUnlocker != nil {
		if err := h.loginLockoutUnlocker.ClearLoginLockout(c.Request.Context(), user.Email); err != nil {
			response.ErrorFrom(c, service.ErrServiceUnavailable)
			return
		}
	}
	slog.Info("admin.user_login_unlocked",
		"actor_admin_id", getAdminIDFromContext(c),
		"target_user_id", user.ID)
	response.Success(c, gin.H{
		"user_id":  user.ID,
		"unlocked": true,
	})
}
