package middleware

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const maxAPIKeyAuthorizationHeaderBytes = service.MaxAPIKeyCredentialBytes + 128

// NewAPIKeyAuthMiddleware 创建 API Key 认证中间件
func NewAPIKeyAuthMiddleware(apiKeyService *service.APIKeyService, subscriptionService *service.SubscriptionService, cfg *config.Config) APIKeyAuthMiddleware {
	return APIKeyAuthMiddleware(apiKeyAuthWithSubscription(apiKeyService, subscriptionService, cfg))
}

// apiKeyAuthWithSubscription API Key认证中间件（支持订阅验证）
//
// 中间件职责分为两层：
//   - 鉴权（Authentication）：验证 Key 有效性、过期状态、用户状态、IP 限制 —— 始终执行（含 SimpleMode 与 skipBilling）
//   - 计费执行（Billing Enforcement）：配额/订阅/余额检查 —— skipBilling 时整块跳过（但账号级 /v1/sub2api/account 拒绝配额耗尽 Key）
//
// /v1/models、/v1/usage、/v1/sub2api/{billing,key,groups,usage,account} 端点与异步生图任务查询只需鉴权，不需要计费执行。
// usage / key 允许配额耗尽的 Key 查询自身用量与状态，billing 用于读取当前 Key 的倍率配置，
// 异步生图查询允许已耗尽额度的 Key 拉取自身任务结果；已过期的 Key 在基础鉴权层一律 403 API_KEY_EXPIRED 拒绝。
func apiKeyAuthWithSubscription(apiKeyService *service.APIKeyService, subscriptionService *service.SubscriptionService, cfg *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		// ── 1. 提取 API Key ──────────────────────────────────────────

		if apiKeyHeadersTooLarge(c) {
			if rejectAnonymousCredentialFailure(c, apiKeyService, "malformed", false) {
				return
			}
			MarkIngressRejected(c, IngressRejectInvalidAPIKey)
			abortWithAPIKeyAuthError(c, http.StatusUnauthorized, "INVALID_API_KEY", "Invalid API key")
			return
		}

		queryKey := strings.TrimSpace(c.Query("key"))
		queryApiKey := strings.TrimSpace(c.Query("api_key"))
		if queryKey != "" || queryApiKey != "" {
			if rejectAnonymousCredentialFailure(c, apiKeyService, "malformed", false) {
				return
			}
			MarkIngressRejected(c, IngressRejectQueryAPIKeyDeprecated)
			AbortWithError(c, 400, "api_key_in_query_deprecated", "API key in query parameter is deprecated. Please use Authorization header instead.")
			return
		}

		// 尝试从Authorization header中提取API key (Bearer scheme)
		authHeader := c.GetHeader("Authorization")
		var apiKeyString string

		if authHeader != "" {
			// 验证Bearer scheme
			parts := strings.SplitN(authHeader, " ", 2)
			if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
				apiKeyString = strings.TrimSpace(parts[1])
			}
		}

		// 如果Authorization header中没有，尝试从x-api-key header中提取
		if apiKeyString == "" {
			apiKeyString = c.GetHeader("x-api-key")
		}
		if len(apiKeyString) > service.MaxAPIKeyCredentialBytes {
			if rejectAnonymousCredentialFailure(c, apiKeyService, "malformed", false) {
				return
			}
			MarkIngressRejected(c, IngressRejectInvalidAPIKey)
			abortWithAPIKeyAuthError(c, http.StatusUnauthorized, "INVALID_API_KEY", "Invalid API key")
			return
		}

		// 如果x-api-key header中没有，尝试从x-goog-api-key header中提取（Gemini CLI兼容）
		if apiKeyString == "" {
			apiKeyString = c.GetHeader("x-goog-api-key")
		}

		// 如果所有header都没有API key
		if apiKeyString == "" {
			if rejectAnonymousCredentialFailure(c, apiKeyService, "missing", false) {
				return
			}
			if hasAPIKeyCredentialInput(c) {
				MarkIngressRejected(c, IngressRejectInvalidAPIKey)
			} else {
				MarkIngressRejected(c, IngressRejectAPIKeyRequired)
			}
			abortWithAPIKeyAuthError(c, http.StatusUnauthorized, "API_KEY_REQUIRED", "API key is required in Authorization header (Bearer scheme), x-api-key header, or x-goog-api-key header")
			return
		}

		// ── 2. 验证 Key 存在 ─────────────────────────────────────────

		apiKey, err := apiKeyService.GetByKey(c.Request.Context(), apiKeyString)
		if err != nil {
			if errors.Is(err, service.ErrAPIKeyNotFound) {
				if rejectAnonymousCredentialFailure(c, apiKeyService, "unknown", false) {
					return
				}
				MarkIngressRejected(c, IngressRejectInvalidAPIKey)
				abortWithAPIKeyAuthError(c, http.StatusUnauthorized, "INVALID_API_KEY", "Invalid API key")
				return
			}
			if errors.Is(err, service.ErrAPIKeyAuthOverloaded) {
				MarkIngressRejected(c, IngressRejectAPIKeyAuthOverloaded)
				AbortWithError(c, http.StatusServiceUnavailable, "API_KEY_AUTH_OVERLOADED", "API key authentication is temporarily unavailable")
				return
			}
			if abortIfAPIKeyLookupClientGone(c, err) {
				return
			}
			AbortWithError(c, 500, "INTERNAL_ERROR", "Failed to validate API key")
			return
		}

		// ── 3. 基础鉴权（始终执行） ─────────────────────────────────

		// 活跃分站域名强租户隔离：拒绝主站用户、平台管理员及其他分站用户的 API Key。
		// 置于 Ops 回退归因与停用/过期/IP 限制/用户状态等检查之前，既避免跨站枚举泄露
		// Key 状态，也不向 ingress_reject / request_timing 附加跨租户 UserID/APIKeyID；
		// 统一返回中性 401 INVALID_API_KEY（/v1/messages* 为 Anthropic authentication_error），
		// 不触发匿名暴力破解封禁（Key 本身合法，仅为跨域名误用/探测）。
		if !isSubsiteAPIKeyHostAllowed(c.Request.Context(), apiKey.User) {
			MarkIngressRejected(c, IngressRejectInvalidAPIKey)
			abortWithAPIKeyAuthError(c, http.StatusUnauthorized, "INVALID_API_KEY", "Invalid API key")
			return
		}

		// apiKey 已加载（含 User/Group）。即便后续因分组停用/Key 停用/用户停用/
		// IP 限制等早退中断，也让 Ops 错误日志能回退取到 user/group/platform。
		SetOpsFallbackAPIKey(c, apiKey)

		// disabled / 未知状态 → 无条件拦截（expired 紧随其后在基础鉴权拦截；quota_exhausted 留给账号级门禁与计费阶段）
		if !apiKey.IsActive() &&
			apiKey.Status != service.StatusAPIKeyExpired &&
			apiKey.Status != service.StatusAPIKeyQuotaExhausted {
			if rejectAnonymousCredentialFailure(c, apiKeyService, "disabled", false) {
				return
			}
			MarkIngressRejected(c, IngressRejectAPIKeyDisabled)
			abortWithAPIKeyAuthError(c, http.StatusUnauthorized, "API_KEY_DISABLED", "API key is disabled")
			return
		}

		anonymousCredentialSuccess(c)

		// 过期属于凭证生命周期边界，必须在 SimpleMode 与 skipBilling 之前无条件拦截，
		// 避免已过期 Key 继续读取 /v1/sub2api/{key,account,groups,usage,billing}、/v1/models 或在 SimpleMode 放行。
		if apiKey.Status == service.StatusAPIKeyExpired || apiKey.IsExpired() {
			AbortWithError(c, http.StatusForbidden, "API_KEY_EXPIRED", "API key 已过期")
			return
		}

		// 检查 IP 限制（白名单/黑名单）
		// 注意：错误信息故意模糊，避免暴露具体的 IP 限制机制
		if len(apiKey.IPWhitelist) > 0 || len(apiKey.IPBlacklist) > 0 {
			clientIP := ip.GetSecurityClientIP(c, cfg.TrustForwardedIPForAPIKeyACL())
			allowed, _ := ip.CheckIPRestrictionWithCompiledRules(clientIP, apiKey.CompiledIPWhitelist, apiKey.CompiledIPBlacklist)
			if !allowed {
				if clientIP == "" {
					clientIP = "unknown"
				}
				service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonIPRestriction)
				MarkIngressRejected(c, IngressRejectIPRestricted)
				AbortWithError(c, 403, "ACCESS_DENIED", fmt.Sprintf("Access denied. Your IP is %s", clientIP))
				return
			}
		}

		// 检查关联的用户
		if apiKey.User == nil {
			abortWithAPIKeyAuthError(c, http.StatusUnauthorized, "USER_NOT_FOUND", "User associated with API key not found")
			return
		}

		// 检查用户状态
		if !apiKey.User.IsActive() {
			MarkIngressRejected(c, IngressRejectUserInactive)
			abortWithAPIKeyAuthError(c, http.StatusUnauthorized, "USER_INACTIVE", "User account is not active")
			return
		}
		if apiKey.TeamID != nil && *apiKey.TeamID > 0 {
			if apiKey.Team == nil || !apiKey.Team.IsActive() {
				AbortWithError(c, http.StatusForbidden, "TEAM_DISABLED", "Team is disabled or unavailable")
				return
			}
			if apiKey.TeamMember == nil || !apiKey.TeamMember.IsActive() {
				AbortWithError(c, http.StatusForbidden, "TEAM_MEMBER_INACTIVE", "User is not an active member of this team")
				return
			}
			if !teamInt64PtrEqual(apiKey.Team.SubsiteID, apiKey.User.SubsiteID) {
				AbortWithError(c, http.StatusForbidden, "TEAM_SITE_MISMATCH", "User does not belong to the same site as this team")
				return
			}
			if apiKey.Group != nil && apiKey.Group.IsSubscriptionType() {
				AbortWithError(c, http.StatusForbidden, "TEAM_SUBSCRIPTION_NOT_SUPPORTED", "Subscription groups are not supported for team API keys")
				return
			}
		}
		if abortIfAPIKeyGroupUnavailable(c, apiKey) {
			return
		}
		if abortIfAPIKeyGroupNotAllowed(c, apiKeyService, apiKey) {
			return
		}
		if apiKeyService != nil {
			apiKeyService.ApplySubsiteRuntimeGroupConstraints(c.Request.Context(), apiKey)
		}
		var selfOperatedSnap *service.SubsiteSelfOperatedSnapshot
		if apiKey.Group != nil && apiKey.Group.IsSelfOperated() {
			if apiKey.TeamID != nil && *apiKey.TeamID > 0 {
				AbortWithError(c, http.StatusForbidden, "TEAM_GROUP_NOT_SUPPORTED", "Team API keys are not supported on this group")
				return
			}
			selfOperatedSnap = apiKeyService.ResolveSelfOperatedSnapshot(c.Request.Context(), apiKey)
		}
		ctx := context.WithValue(c.Request.Context(), ctxkey.UserID, apiKey.User.ID)
		// 请求头覆写变量（{{user_id}} 等）的取值来源：只在此处由已认证的 Key 建立。
		ctx = service.WithHeaderOverrideRequestScope(ctx, apiKey.User.ID, apiKey.ID, apiKey.GroupID)
		if selfOperatedSnap != nil {
			ctx = service.WithSubsiteSelfOperatedSnapshot(ctx, selfOperatedSnap)
		}
		if apiKey.TeamID != nil && *apiKey.TeamID > 0 {
			ctx = context.WithValue(ctx, ctxkey.TeamID, *apiKey.TeamID)
			if apiKey.Team != nil && apiKey.Team.SubsiteID != nil && *apiKey.Team.SubsiteID > 0 {
				ctx = context.WithValue(ctx, ctxkey.TeamSubsiteID, *apiKey.Team.SubsiteID)
			}
			c.Set(string(ContextKeyTeamID), *apiKey.TeamID)
		}
		if subID := apiKey.EffectiveSubsiteID(); subID != nil && *subID > 0 {
			ctx = context.WithValue(ctx, ctxkey.CallerSubsiteID, *subID)
		}
		c.Request = c.Request.WithContext(ctx)
		// /v1/sub2api/billing and the key self-service endpoints (key, groups, usage, account): authentication only.
		keySelfServiceRequest := isKeySelfServicePath(c.Request.URL.Path)
		// Codex 0.178+ gateway usage endpoint (GET /v1/usage/me and /usage/me):
		// requires valid, non-expired, non-disabled key authentication (including
		// active-subsite tenant isolation) while skipping billing enforcement so
		// exhausted/zero-balance keys can query reached=true without bumping last_used_at.
		codexUsageMeRequest := isCodexUsageMeRequest(c.Request.Method, c.Request.URL.Path)
		// Async image task polling only reads data that already belongs to the
		// authenticated key and must remain available after the completed
		// generation consumes the key's remaining balance. OpenAI file deletes
		// similarly allow zero-balance keys to clean up previously uploaded files,
		// while still rejecting quota-exhausted keys and quota-exhausted team members.
		openAIFileDeleteRequest := isOpenAIFileDeleteRequest(c.Request.Method, c.Request.URL.Path)
		skipBilling := isModelDiscoveryRequest(c.Request.Method, c.Request.URL.Path) || c.Request.URL.Path == "/v1/usage" || codexUsageMeRequest || keySelfServiceRequest || isAsyncImageTaskRead(c.Request.Method, c.Request.URL.Path) || openAIFileDeleteRequest

		// ── 4. SimpleMode → early return ─────────────────────────────

		if cfg.RunMode == config.RunModeSimple {
			c.Set(string(ContextKeyAPIKey), apiKey)
			c.Set(string(ContextKeyUser), AuthSubject{
				UserID:      apiKey.User.ID,
				Concurrency: apiKey.User.Concurrency,
			})
			c.Set(string(ContextKeyUserRole), apiKey.User.Role)
			setGroupContext(c, apiKey.Group)
			if !keySelfServiceRequest && !codexUsageMeRequest {
				_ = apiKeyService.TouchLastUsed(c.Request.Context(), apiKey.ID)
			}
			nextWithAPIKeyAdmissionOwner(c, apiKeyService, apiKeyString, ip.GetClientIP(c), apiKey, false)
			return
		}

		// ── 5. 按端点需要加载订阅 ───────────────────────────────────

		var subscription *service.UserSubscription
		isSubscriptionType := apiKey.Group != nil && apiKey.Group.IsSubscriptionType()

		// 倍率自省不需要订阅数据；/v1/usage 仍保留原有订阅读取行为。
		if apiKey.TeamID == nil && isSubscriptionType && subscriptionService != nil && !keySelfServiceRequest {
			sub, subErr := subscriptionService.GetActiveSubscription(
				c.Request.Context(),
				apiKey.User.ID,
				apiKey.Group.ID,
			)
			if subErr != nil {
				if !skipBilling {
					AbortWithError(c, 403, "SUBSCRIPTION_NOT_FOUND", "No active subscription found for this group")
					return
				}
				// skipBilling: 订阅不存在也放行，handler 会返回可用的数据
			} else {
				subscription = sub
			}
		}

		// 账号级信息面（/v1/sub2api/account、/v1/account、/v1/account/summary）暴露所属账号的钱包余额、
		// 全部订阅与全账号当日消耗，配额已耗尽的 Key 不得继续读取全账号财务概览
		// （仍可访问 /v1/sub2api/key、/v1/account/key 与 /v1/usage 查看自身状态）；
		// DELETE /v1/files/:id 仅豁免 0 余额钱包，同样不得放行配额耗尽的 Key 或配额耗尽的团队成员，
		// 防止已停用的子 Key 删除同用户/同团队其他活跃 Key 的文件。
		if (isAccountSummarySelfServicePath(c.FullPath(), path.Clean(c.Request.URL.Path)) || openAIFileDeleteRequest) &&
			(apiKey.Status == service.StatusAPIKeyQuotaExhausted || apiKey.IsQuotaExhausted()) {
			abortWithAPIKeyQuotaError(c)
			return
		}
		if openAIFileDeleteRequest && apiKey.TeamID != nil && *apiKey.TeamID > 0 && apiKey.TeamMember != nil && apiKey.TeamMember.IsQuotaExhausted() {
			if isCodexOfficialClientRequest(c) {
				abortWithCodexSpendLimitError(c, "Team member spend limit reached. Please contact your team administrator to adjust your quota.")
				return
			}
			AbortWithError(c, http.StatusTooManyRequests, "TEAM_MEMBER_QUOTA_EXHAUSTED", "Team member quota exhausted")
			return
		}

		// ── 6. 计费执行（skipBilling 时整块跳过） ────────────────────

		if !skipBilling {
			// Key 配额检查（过期已在基础鉴权阶段拦截）
			if apiKey.Status == service.StatusAPIKeyQuotaExhausted || apiKey.IsQuotaExhausted() {
				abortWithAPIKeyQuotaError(c)
				return
			}

			if apiKey.TeamID != nil && *apiKey.TeamID > 0 {
				if apiKey.TeamMember == nil || !apiKey.TeamMember.IsActive() {
					AbortWithError(c, http.StatusForbidden, "TEAM_MEMBER_INACTIVE", "User is not an active member of this team")
					return
				}
				if apiKey.TeamMember.IsQuotaExhausted() {
					if isCodexOfficialClientRequest(c) {
						abortWithCodexSpendLimitError(c, "Team member spend limit reached. Please contact your team administrator to adjust your quota.")
						return
					}
					AbortWithError(c, http.StatusTooManyRequests, "TEAM_MEMBER_QUOTA_EXHAUSTED", "Team member quota exhausted")
					return
				}
				if apiKey.Team == nil || apiKey.Team.IsBudgetExhausted() {
					if isCodexOfficialClientRequest(c) {
						abortWithCodexSpendLimitError(c, "Team spend budget limit reached. Please contact your team administrator to adjust the budget.")
						return
					}
					AbortWithError(c, http.StatusTooManyRequests, "TEAM_BUDGET_EXHAUSTED", "Team budget limit exceeded")
					return
				}
				if apiKeyBalanceBelowAuthThreshold(apiKey.Team.Balance, cfg) {
					if isCodexOfficialClientRequest(c) {
						abortWithCodexSpendLimitError(c, "Team balance exhausted. Please contact your team administrator to top up the team balance.")
						return
					}
					AbortWithError(c, http.StatusTooManyRequests, "INSUFFICIENT_TEAM_BALANCE", "Insufficient team balance")
					return
				}
			} else if subscription != nil {
				if apiKey.Group != nil {
					subscription.Group = apiKey.Group
				}
				needsMaintenance, validateErr := subscriptionService.ValidateAndCheckLimits(subscription, apiKey.Group)
				if needsMaintenance {
					refreshed, maintenanceErr := subscriptionService.EnsureWindowMaintenance(c.Request.Context(), subscription)
					if maintenanceErr != nil {
						AbortWithError(c, 500, "SUBSCRIPTION_MAINTENANCE_FAILED", "Failed to maintain subscription usage windows")
						return
					}
					subscription = refreshed
					_, validateErr = subscriptionService.ValidateAndCheckLimits(subscription, apiKey.Group)
				}
				if validateErr != nil {
					code := "SUBSCRIPTION_INVALID"
					status := 403
					if errors.Is(validateErr, service.ErrDailyLimitExceeded) ||
						errors.Is(validateErr, service.ErrWeeklyLimitExceeded) ||
						errors.Is(validateErr, service.ErrMonthlyLimitExceeded) {
						code = "USAGE_LIMIT_EXCEEDED"
						status = 429
					}
					AbortWithError(c, status, code, validateErr.Error())
					return
				}
			} else if service.IsSelfOperatedBonusOnly(selfOperatedSnap) {
				if apiKey.User.BalanceDisabled {
					abortWithBalanceDisabled(c)
					return
				}
				// 自营 bonus_only 仅校验子站点赠送余额，忽略 users.balance。
				var bonusBalance float64
				if subSvc := apiKeyService.SubsiteService(); subSvc != nil {
					if subSvc.BonusRepository() != nil {
						balDec, balErr := subSvc.GetBonusBalanceCached(c.Request.Context(), selfOperatedSnap.SubsiteID, apiKey.User.ID)
						if balErr != nil {
							AbortWithError(c, http.StatusServiceUnavailable, "BILLING_SERVICE_ERROR", "Billing service temporarily unavailable. Please retry later.")
							return
						}
						bonusBalance, _ = balDec.Float64()
					}
				}
				if bonusBalance <= 0 {
					abortWithInsufficientSubsiteBonus(c)
					return
				}
			} else {
				// 非订阅模式 或 订阅模式但 subscriptionService 未注入：回退到余额检查
				if apiKey.User.BalanceDisabled {
					abortWithBalanceDisabled(c)
					return
				}
				if apiKeyBalanceBelowAuthThreshold(apiKey.User.Balance, cfg) {
					notifyBalanceExhausted(c.Request.Context(), apiKey.User)
					abortWithInsufficientBalance(c)
					return
				}
			}
		}

		// ── 7. 设置上下文 → Next ─────────────────────────────────────

		if subscription != nil {
			c.Set(string(ContextKeySubscription), subscription)
		}
		c.Set(string(ContextKeyAPIKey), apiKey)
		c.Set(string(ContextKeyUser), AuthSubject{
			UserID:      apiKey.User.ID,
			Concurrency: apiKey.User.Concurrency,
		})
		c.Set(string(ContextKeyUserRole), apiKey.User.Role)
		setGroupContext(c, apiKey.Group)
		if !keySelfServiceRequest && !codexUsageMeRequest {
			_ = apiKeyService.TouchLastUsed(c.Request.Context(), apiKey.ID)
		}

		nextWithAPIKeyAdmissionOwner(c, apiKeyService, apiKeyString, ip.GetClientIP(c), apiKey, false)
	}
}

func apiKeyHeadersTooLarge(c *gin.Context) bool {
	if c == nil {
		return false
	}
	return len(c.GetHeader("Authorization")) > maxAPIKeyAuthorizationHeaderBytes ||
		len(c.GetHeader("x-api-key")) > service.MaxAPIKeyCredentialBytes ||
		len(c.GetHeader("x-goog-api-key")) > service.MaxAPIKeyCredentialBytes
}

func hasAPIKeyCredentialInput(c *gin.Context) bool {
	if c == nil {
		return false
	}
	return c.GetHeader("Authorization") != "" ||
		c.GetHeader("x-api-key") != "" ||
		c.GetHeader("x-goog-api-key") != ""
}

func abortWithAPIKeyQuotaError(c *gin.Context) {
	if isCodexOfficialClientRequest(c) && !isAccountSummarySelfServicePath(c.FullPath(), path.Clean(c.Request.URL.Path)) {
		abortWithCodexSpendLimitError(c, "API key spend limit reached. Please increase this API key's quota limit or create a new API key in the console.")
		return
	}
	const message = "API key 额度已用完"
	if isOpenAICompatibleAPIKeyRequest(c) {
		abortWithOpenAIQuotaError(c, http.StatusTooManyRequests, message)
		return
	}
	AbortWithError(c, http.StatusTooManyRequests, "API_KEY_QUOTA_EXHAUSTED", message)
}

// balanceExhaustedNotifier is registered at startup so the auth middleware can
// alert the bound email without depending on the notification service.
var balanceExhaustedNotifier func(context.Context, *service.User)

func SetBalanceExhaustedNotifier(f func(context.Context, *service.User)) {
	balanceExhaustedNotifier = f
}

func notifyBalanceExhausted(ctx context.Context, user *service.User) {
	if balanceExhaustedNotifier != nil && user != nil {
		balanceExhaustedNotifier(ctx, user)
	}
}

func abortWithInsufficientBalance(c *gin.Context) {
	if isCodexOfficialClientRequest(c) {
		abortWithCodexSpendLimitError(c, "Account balance exhausted. Please top up your balance in the console to continue.")
		return
	}
	const message = "Insufficient account balance"
	if isOpenAICompatibleAPIKeyRequest(c) || isOpenAIV1APIKeyRequest(c) {
		abortWithOpenAIQuotaError(c, http.StatusTooManyRequests, message)
		return
	}
	AbortWithError(c, http.StatusTooManyRequests, "INSUFFICIENT_BALANCE", message)
}

func abortWithInsufficientSubsiteBonus(c *gin.Context) {
	if isCodexOfficialClientRequest(c) {
		abortWithCodexSpendLimitError(c, "Account balance exhausted. Please top up your balance in the console to continue.")
		return
	}
	const message = "Insufficient bonus balance"
	if isOpenAICompatibleAPIKeyRequest(c) || isOpenAIV1APIKeyRequest(c) {
		abortWithOpenAIQuotaError(c, http.StatusTooManyRequests, message)
		return
	}
	AbortWithError(c, http.StatusTooManyRequests, "INSUFFICIENT_BONUS_BALANCE", message)
}

func abortWithBalanceDisabled(c *gin.Context) {
	const message = "Account balance is disabled"
	if isAnthropicMessagesAPIKeyRequest(c) {
		AnthropicErrorWriter(c, http.StatusForbidden, message)
		c.Abort()
		return
	}
	AbortWithError(c, http.StatusForbidden, "BALANCE_DISABLED", message)
}

func abortWithAPIKeyAuthError(c *gin.Context, statusCode int, code, message string) {
	if statusCode == http.StatusUnauthorized && isAnthropicMessagesAPIKeyRequest(c) {
		AnthropicErrorWriter(c, statusCode, message)
		c.Abort()
		return
	}
	AbortWithError(c, statusCode, code, message)
}

func isAnthropicMessagesAPIKeyRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return false
	}
	path := strings.TrimRight(c.Request.URL.Path, "/")
	for _, root := range []string{
		"/v1/messages",
		"/messages",
		"/anthropic/v1/messages",
		"/anthropic/messages",
		"/antigravity/v1/messages",
		"/antigravity/messages",
	} {
		if path == root || strings.HasPrefix(path, root+"/") {
			return true
		}
	}
	return false
}

func isOpenAICompatibleAPIKeyRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return false
	}

	path := strings.TrimRight(c.Request.URL.Path, "/")
	for _, root := range []string{
		"/v1/responses",
		"/openai/v1/responses",
		"/responses",
		"/backend-api/codex/responses",
	} {
		if path == root || strings.HasPrefix(path, root+"/") {
			return true
		}
	}
	return false
}

func isOpenAIV1APIKeyRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return false
	}
	path := strings.TrimRight(c.Request.URL.Path, "/")
	if path == "/v1" || strings.HasPrefix(path, "/v1/") {
		return true
	}
	return path == "/openai/v1" || strings.HasPrefix(path, "/openai/v1/")
}

func isModelDiscoveryRequest(method, path string) bool {
	if method != http.MethodGet {
		return false
	}
	path = strings.TrimRight(path, "/")
	switch path {
	case "/models", "/v1/models", "/openai/v1/models", "/v1beta/models",
		"/backend-api/codex/models", "/antigravity/models", "/antigravity/v1/models", "/antigravity/v1beta/models":
		return true
	default:
		return strings.HasPrefix(path, "/models/") ||
			strings.HasPrefix(path, "/v1/models/") ||
			strings.HasPrefix(path, "/openai/v1/models/") ||
			strings.HasPrefix(path, "/v1beta/models/") ||
			strings.HasPrefix(path, "/backend-api/codex/models/") ||
			strings.HasPrefix(path, "/antigravity/v1/models/") ||
			strings.HasPrefix(path, "/antigravity/v1beta/models/")
	}
}

func isAsyncImageTaskRead(method, path string) bool {
	if method != http.MethodGet {
		return false
	}
	return strings.HasPrefix(path, "/v1/images/tasks/") || strings.HasPrefix(path, "/images/tasks/")
}

// isOpenAIFileDeleteRequest reports whether the request deletes a previously
// uploaded OpenAI file (DELETE /v1/files/:id, /openai/v1/files/:id, or
// /files/:id), allowing zero-balance keys to clean up stored files.
func isOpenAIFileDeleteRequest(method, rawPath string) bool {
	if method != http.MethodDelete {
		return false
	}
	clean := strings.TrimRight(path.Clean(rawPath), "/")
	for _, prefix := range []string{"/v1/files/", "/openai/v1/files/", "/files/"} {
		if rest, ok := strings.CutPrefix(clean, prefix); ok && rest != "" && !strings.Contains(rest, "/") {
			return true
		}
	}
	return false
}

func isCodexUsageMeRequest(method, rawPath string) bool {
	if method != http.MethodGet {
		return false
	}
	clean := strings.TrimRight(path.Clean(rawPath), "/")
	return clean == "/v1/usage/me" || clean == "/usage/me"
}

// GetAPIKeyFromContext 从上下文中获取API key
func GetAPIKeyFromContext(c *gin.Context) (*service.APIKey, bool) {
	value, exists := c.Get(string(ContextKeyAPIKey))
	if !exists {
		return nil, false
	}
	apiKey, ok := value.(*service.APIKey)
	return apiKey, ok
}

// SetOpsFallbackAPIKey 记录已加载的 API Key，供 Ops 错误日志在鉴权早退时回退使用。
// 与 ContextKeyAPIKey 区分：写入它不代表请求已通过鉴权，因此不影响 handler、
// 审计日志等对“已鉴权”的判断。
func SetOpsFallbackAPIKey(c *gin.Context, apiKey *service.APIKey) {
	if c == nil || apiKey == nil {
		return
	}
	c.Set(string(ContextKeyOpsFallbackAPIKey), apiKey)
}

// GetOpsFallbackAPIKey 读取 Ops 错误日志专用的回退 API Key。
func GetOpsFallbackAPIKey(c *gin.Context) (*service.APIKey, bool) {
	value, exists := c.Get(string(ContextKeyOpsFallbackAPIKey))
	if !exists {
		return nil, false
	}
	apiKey, ok := value.(*service.APIKey)
	return apiKey, ok
}

// GetSubscriptionFromContext 从上下文中获取订阅信息
func GetSubscriptionFromContext(c *gin.Context) (*service.UserSubscription, bool) {
	value, exists := c.Get(string(ContextKeySubscription))
	if !exists {
		return nil, false
	}
	subscription, ok := value.(*service.UserSubscription)
	return subscription, ok
}

func setGroupContext(c *gin.Context, group *service.Group) {
	if !service.IsGroupContextValid(group) {
		return
	}
	if existing, ok := c.Request.Context().Value(ctxkey.Group).(*service.Group); ok && existing != nil && existing.ID == group.ID && service.IsGroupContextValid(existing) {
		return
	}
	ctx := context.WithValue(c.Request.Context(), ctxkey.Group, group)
	c.Request = c.Request.WithContext(ctx)
}

// apiKeyBalanceBelowAuthThreshold 保持鉴权层的历史语义：仅在余额耗尽（<=0）时拒绝。
// MinimumBalanceReserve 只作为 billing-cache 预检的保守下限，不得复用为鉴权硬门槛，
// 否则已配置该值的存量部署升级后，0 < balance < reserve 的用户会在所有端点被静默 403。
func apiKeyBalanceBelowAuthThreshold(balance float64, _ *config.Config) bool {
	return balance <= 0
}

func abortIfAPIKeyGroupUnavailable(c *gin.Context, apiKey *service.APIKey) bool {
	code, message, ok := validateAPIKeyGroupAvailable(apiKey)
	if ok {
		return false
	}
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonAPIKeyGroupUnavailable)
	if code == "GROUP_DELETED" {
		MarkIngressRejected(c, IngressRejectGroupDeleted)
	} else {
		MarkIngressRejected(c, IngressRejectGroupDisabled)
	}
	AbortWithError(c, 403, code, message)
	return true
}

func abortIfAPIKeyGroupNotAllowed(c *gin.Context, apiKeyService *service.APIKeyService, apiKey *service.APIKey) bool {
	if validateAPIKeyGroupAllowed(apiKey) && validateAPIKeyGroupAllowedForSubsite(c.Request.Context(), apiKeyService, apiKey) {
		return false
	}
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonAPIKeyGroupUnavailable)
	MarkIngressRejected(c, IngressRejectGroupNotAllowed)
	AbortWithError(c, 403, "GROUP_NOT_ALLOWED", "API Key 所属专属分组不再允许当前用户使用")
	return true
}

func validateAPIKeyGroupAllowedForSubsite(ctx context.Context, apiKeyService *service.APIKeyService, apiKey *service.APIKey) bool {
	if apiKeyService == nil || apiKey == nil || apiKey.GroupID == nil || apiKey.User == nil || apiKey.Group == nil {
		return true
	}
	return apiKeyService.IsGroupAllowedForSubsiteAPIKey(ctx, apiKey, apiKey.Group)
}

// isSubsiteAPIKeyHostAllowed enforces active-subsite host tenant isolation on
// API key gateway auth paths (parity with jwt_auth.go and
// user_personal_api_key_auth.go). On the main-site host (no active
// SubsiteTenant in ctx), it returns true to preserve existing compatibility.
func isSubsiteAPIKeyHostAllowed(ctx context.Context, user *service.User) bool {
	tenant, ok := service.SubsiteTenantFromContext(ctx)
	if !ok || tenant == nil || !tenant.IsActive() {
		return true
	}
	return service.EnsureSubsiteAllowsUser(ctx, user) == nil
}

func teamInt64PtrEqual(a, b *int64) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func validateAPIKeyGroupAllowed(apiKey *service.APIKey) bool {
	if apiKey == nil || apiKey.GroupID == nil || apiKey.User == nil || apiKey.Group == nil {
		return true
	}
	group := apiKey.Group
	if group.IsSubscriptionType() {
		return true
	}
	return apiKey.User.CanBindGroup(group.ID, group.IsExclusive)
}

func validateAPIKeyGroupAvailable(apiKey *service.APIKey) (string, string, bool) {
	if apiKey == nil || apiKey.GroupID == nil {
		return "", "", true
	}
	group := apiKey.Group
	if group == nil || strings.EqualFold(group.Status, "deleted") {
		return "GROUP_DELETED", "API Key 所属分组已删除", false
	}
	if !group.IsActiveForSubsiteID(apiKey.EffectiveSubsiteID()) {
		return "GROUP_DISABLED", "API Key 所属分组已停用", false
	}
	return "", "", true
}

// abortIfAPIKeyLookupClientGone handles non-business errors from GetByKey.
// When the client disconnected and canceled the request context, return 499
// instead of 500. Otherwise log a credential-free warning and let caller return 500.
func abortIfAPIKeyLookupClientGone(c *gin.Context, err error) bool {
	ctx := c.Request.Context()
	if ctx.Err() != nil {
		c.AbortWithStatus(pkghttputil.StatusClientClosedRequest)
		return true
	}
	logger.FromContext(ctx).Warn("api key lookup failed", zap.Error(err))
	return false
}
