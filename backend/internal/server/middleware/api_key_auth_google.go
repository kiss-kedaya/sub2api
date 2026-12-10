package middleware

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/googleapi"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// APIKeyAuthGoogle is a Google-style error wrapper for API key auth.
func APIKeyAuthGoogle(apiKeyService *service.APIKeyService, cfg *config.Config) gin.HandlerFunc {
	return APIKeyAuthWithSubscriptionGoogle(apiKeyService, nil, cfg)
}

// APIKeyAuthWithSubscriptionGoogle behaves like ApiKeyAuthWithSubscription but returns Google-style errors:
// {"error":{"code":401,"message":"...","status":"UNAUTHENTICATED"}}
//
// It is intended for Gemini native endpoints (/v1beta) to match Gemini SDK expectations.
func APIKeyAuthWithSubscriptionGoogle(apiKeyService *service.APIKeyService, subscriptionService *service.SubscriptionService, cfg *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {

		if apiKeyHeadersTooLarge(c) {
			if rejectAnonymousCredentialFailure(c, apiKeyService, "malformed", true) {
				return
			}
			MarkIngressRejected(c, IngressRejectInvalidAPIKey)
			abortWithGoogleError(c, 401, "Invalid API key")
			return
		}
		if v := strings.TrimSpace(c.Query("api_key")); v != "" {
			if rejectAnonymousCredentialFailure(c, apiKeyService, "malformed", true) {
				return
			}
			MarkIngressRejected(c, IngressRejectQueryAPIKeyDeprecated)
			abortWithGoogleError(c, 400, "Query parameter api_key is deprecated. Use Authorization header or key instead.")
			return
		}
		apiKeyString := extractAPIKeyForGoogle(c)
		if apiKeyString == "" {
			if rejectAnonymousCredentialFailure(c, apiKeyService, "missing", true) {
				return
			}
			if hasAPIKeyCredentialInput(c) {
				MarkIngressRejected(c, IngressRejectInvalidAPIKey)
			} else {
				MarkIngressRejected(c, IngressRejectAPIKeyRequired)
			}
			abortWithGoogleError(c, 401, "API key is required")
			return
		}
		if len(apiKeyString) > service.MaxAPIKeyCredentialBytes {
			if rejectAnonymousCredentialFailure(c, apiKeyService, "malformed", true) {
				return
			}
			MarkIngressRejected(c, IngressRejectInvalidAPIKey)
			abortWithGoogleError(c, 401, "Invalid API key")
			return
		}

		apiKey, err := apiKeyService.GetByKey(c.Request.Context(), apiKeyString)
		if err != nil {
			if errors.Is(err, service.ErrAPIKeyNotFound) {
				if rejectAnonymousCredentialFailure(c, apiKeyService, "unknown", true) {
					return
				}
				MarkIngressRejected(c, IngressRejectInvalidAPIKey)
				abortWithGoogleError(c, 401, "Invalid API key")
				return
			}
			if errors.Is(err, service.ErrAPIKeyAuthOverloaded) {
				MarkIngressRejected(c, IngressRejectAPIKeyAuthOverloaded)
				abortWithGoogleError(c, 503, "API key authentication is temporarily unavailable")
				return
			}
			if abortIfAPIKeyLookupClientGone(c, err) {
				return
			}
			abortWithGoogleError(c, 500, "Failed to validate API key")
			return
		}

		// 与主网关 api_key_auth.go 保持一致：活跃分站域名仅允许本分站普通用户的 API Key，
		// 拒绝主站用户、管理员及其他分站 Key，置于 Ops 回退归因与停用/过期/IP 等检查前，
		// 防止跨站枚举与跨租户诊断归因，统一返回中性 Google 401 UNAUTHENTICATED 且不触发匿名暴力破解封禁。
		if !isSubsiteAPIKeyHostAllowed(c.Request.Context(), apiKey.User) {
			MarkIngressRejected(c, IngressRejectInvalidAPIKey)
			abortWithGoogleError(c, http.StatusUnauthorized, "Invalid API key")
			return
		}

		// 同 api_key_auth.go：早退中断前也写入 Ops 回退 key，便于错误日志展示
		// user/group/platform。
		SetOpsFallbackAPIKey(c, apiKey)

		// disabled / 未知状态 → 无条件拦截（expired 紧随其后在基础鉴权拦截；quota_exhausted 留给计费阶段，
		// 与主中间件 api_key_auth.go 保持一致）。
		if !apiKey.IsActive() &&
			apiKey.Status != service.StatusAPIKeyExpired &&
			apiKey.Status != service.StatusAPIKeyQuotaExhausted {
			if rejectAnonymousCredentialFailure(c, apiKeyService, "disabled", true) {
				return
			}
			MarkIngressRejected(c, IngressRejectAPIKeyDisabled)
			abortWithGoogleError(c, 401, "API key is disabled")
			return
		}

		anonymousCredentialSuccess(c)

		// 过期校验属于基础鉴权，必须在 RunModeSimple 早退之前执行，防止简易模式下过期 Key 绕过拦截。
		if apiKey.Status == service.StatusAPIKeyExpired || apiKey.IsExpired() {
			abortWithGoogleError(c, http.StatusForbidden, "API key 已过期")
			return
		}

		// 检查 IP 限制（白名单/黑名单）。与主中间件保持一致，避免 Gemini 端点绕过 Key 的 IP ACL。
		if len(apiKey.IPWhitelist) > 0 || len(apiKey.IPBlacklist) > 0 {
			clientIP := ip.GetSecurityClientIP(c, cfg.TrustForwardedIPForAPIKeyACL())
			allowed, _ := ip.CheckIPRestrictionWithCompiledRules(clientIP, apiKey.CompiledIPWhitelist, apiKey.CompiledIPBlacklist)
			if !allowed {
				if clientIP == "" {
					clientIP = "unknown"
				}
				service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonIPRestriction)
				MarkIngressRejected(c, IngressRejectIPRestricted)
				abortWithGoogleError(c, 403, fmt.Sprintf("Access denied. Your IP is %s", clientIP))
				return
			}
		}

		if apiKey.User == nil {
			abortWithGoogleError(c, 401, "User associated with API key not found")
			return
		}
		if !apiKey.User.IsActive() {
			MarkIngressRejected(c, IngressRejectUserInactive)
			abortWithGoogleError(c, 401, "User account is not active")
			return
		}
		// 请求头覆写变量（{{user_id}} 等）的取值来源，与 APIKeyAuth 保持一致。
		baseCtx := context.WithValue(c.Request.Context(), ctxkey.UserID, apiKey.User.ID)
		baseCtx = service.WithHeaderOverrideRequestScope(baseCtx, apiKey.User.ID, apiKey.ID, apiKey.GroupID)
		if subID := apiKey.EffectiveSubsiteID(); subID != nil && *subID > 0 {
			baseCtx = context.WithValue(baseCtx, ctxkey.CallerSubsiteID, *subID)
		}
		c.Request = c.Request.WithContext(baseCtx)
		if apiKey.TeamID != nil && *apiKey.TeamID > 0 {
			if apiKey.Team == nil || !apiKey.Team.IsActive() {
				abortWithGoogleError(c, http.StatusForbidden, "Team is disabled or unavailable")
				return
			}
			if apiKey.TeamMember == nil || !apiKey.TeamMember.IsActive() {
				abortWithGoogleError(c, http.StatusForbidden, "User is not an active member of this team")
				return
			}
			if !teamInt64PtrEqual(apiKey.Team.SubsiteID, apiKey.User.SubsiteID) {
				abortWithGoogleError(c, http.StatusForbidden, "User does not belong to the same site as this team")
				return
			}
			if apiKey.Group != nil && apiKey.Group.IsSubscriptionType() {
				abortWithGoogleError(c, http.StatusForbidden, "Subscription groups are not supported for team API keys")
				return
			}
			ctx := context.WithValue(c.Request.Context(), ctxkey.TeamID, *apiKey.TeamID)
			if apiKey.Team != nil && apiKey.Team.SubsiteID != nil && *apiKey.Team.SubsiteID > 0 {
				ctx = context.WithValue(ctx, ctxkey.TeamSubsiteID, *apiKey.Team.SubsiteID)
			}
			c.Request = c.Request.WithContext(ctx)
			c.Set(string(ContextKeyTeamID), *apiKey.TeamID)
		}
		if code, message, ok := validateAPIKeyGroupAvailable(apiKey); !ok {
			service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonAPIKeyGroupUnavailable)
			if code == "GROUP_DELETED" {
				MarkIngressRejected(c, IngressRejectGroupDeleted)
			} else {
				MarkIngressRejected(c, IngressRejectGroupDisabled)
			}
			abortWithGoogleError(c, 403, message)
			return
		}
		// 专属分组与分站分组授权校验：用户对该分组的授权被撤销后应拒绝（与主中间件一致，防止越权）。
		if !validateAPIKeyGroupAllowed(apiKey) || !validateAPIKeyGroupAllowedForSubsite(c.Request.Context(), apiKeyService, apiKey) {
			service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonAPIKeyGroupUnavailable)
			MarkIngressRejected(c, IngressRejectGroupNotAllowed)
			abortWithGoogleError(c, 403, "API Key 所属专属分组不再允许当前用户使用")
			return
		}
		if apiKeyService != nil {
			apiKeyService.ApplySubsiteRuntimeGroupConstraints(c.Request.Context(), apiKey)
		}
		var selfOperatedSnap *service.SubsiteSelfOperatedSnapshot
		if apiKey.Group != nil && apiKey.Group.IsSelfOperated() {
			if apiKey.TeamID != nil && *apiKey.TeamID > 0 {
				abortWithGoogleError(c, http.StatusForbidden, "Team API keys are not supported on this group")
				return
			}
			selfOperatedSnap = service.ResolveSubsiteSelfOperatedSnapshot(apiKey.Group, nil)
			c.Request = c.Request.WithContext(service.WithSubsiteSelfOperatedSnapshot(c.Request.Context(), selfOperatedSnap))
		}

		// 简易模式：跳过余额和订阅检查
		if cfg.RunMode == config.RunModeSimple {
			c.Set(string(ContextKeyAPIKey), apiKey)
			c.Set(string(ContextKeyUser), AuthSubject{
				UserID:      apiKey.User.ID,
				Concurrency: apiKey.User.Concurrency,
			})
			c.Set(string(ContextKeyUserRole), apiKey.User.Role)
			setGroupContext(c, apiKey.Group)
			_ = apiKeyService.TouchLastUsed(c.Request.Context(), apiKey.ID)
			nextWithAPIKeyAdmissionOwner(c, apiKeyService, apiKeyString, ip.GetClientIP(c), apiKey, true)
			return
		}

		// 模型发现端点（GET /v1beta/models、/v1beta/models/:model 等）只做鉴权不拦计费，
		// 与主网关中间件保持一致，避免新注册零余额用户拉取模型列表被 429 拦截。
		skipBilling := isModelDiscoveryRequest(c.Request.Method, c.Request.URL.Path)

		if !skipBilling {
			// Key 配额检查（过期已在基础鉴权阶段拦截，状态字段可能因后台异步刷新而滞后，故同时检查运行时用量）。
			if apiKey.Status == service.StatusAPIKeyQuotaExhausted || apiKey.IsQuotaExhausted() {
				abortWithGoogleError(c, 429, "API key 额度已用完")
				return
			}

			isSubscriptionType := apiKey.Group != nil && apiKey.Group.IsSubscriptionType()
			if apiKey.TeamID != nil && *apiKey.TeamID > 0 {
				if apiKey.TeamMember == nil || !apiKey.TeamMember.IsActive() {
					abortWithGoogleError(c, http.StatusForbidden, "User is not an active member of this team")
					return
				}
				if apiKey.TeamMember.IsQuotaExhausted() {
					abortWithGoogleError(c, http.StatusTooManyRequests, "Team member quota exhausted")
					return
				}
				if apiKey.Team == nil || apiKey.Team.IsBudgetExhausted() {
					abortWithGoogleError(c, http.StatusTooManyRequests, "Team budget limit exceeded")
					return
				}
				if apiKeyBalanceBelowAuthThreshold(apiKey.Team.Balance, cfg) {
					abortWithGoogleError(c, http.StatusTooManyRequests, "Insufficient team balance")
					return
				}
			} else if isSubscriptionType && subscriptionService != nil {
				subscription, err := subscriptionService.GetActiveSubscription(
					c.Request.Context(),
					apiKey.User.ID,
					apiKey.Group.ID,
				)
				if err != nil {
					abortWithGoogleError(c, 403, "No active subscription found for this group")
					return
				}

				if apiKey.Group != nil {
					subscription.Group = apiKey.Group
				}
				needsMaintenance, err := subscriptionService.ValidateAndCheckLimits(subscription, apiKey.Group)
				if needsMaintenance {
					refreshed, maintenanceErr := subscriptionService.EnsureWindowMaintenance(c.Request.Context(), subscription)
					if maintenanceErr != nil {
						abortWithGoogleError(c, 500, "Failed to maintain subscription usage windows")
						return
					}
					subscription = refreshed
					_, err = subscriptionService.ValidateAndCheckLimits(subscription, apiKey.Group)
				}
				if err != nil {
					status := 403
					if errors.Is(err, service.ErrDailyLimitExceeded) ||
						errors.Is(err, service.ErrWeeklyLimitExceeded) ||
						errors.Is(err, service.ErrMonthlyLimitExceeded) {
						status = 429
					}
					abortWithGoogleError(c, status, err.Error())
					return
				}

				c.Set(string(ContextKeySubscription), subscription)
			} else if service.IsSelfOperatedBonusOnly(selfOperatedSnap) {
				if apiKey.User.BalanceDisabled {
					abortWithGoogleError(c, http.StatusForbidden, "Account balance is disabled")
					return
				}
				var bonusBalance float64
				if subSvc := apiKeyService.SubsiteService(); subSvc != nil {
					if bonusRepo := subSvc.BonusRepository(); bonusRepo != nil {
						balDec, balErr := bonusRepo.GetBalance(c.Request.Context(), selfOperatedSnap.SubsiteID, apiKey.User.ID)
						if balErr != nil {
							abortWithGoogleError(c, http.StatusServiceUnavailable, "Billing service temporarily unavailable. Please retry later.")
							return
						}
						bonusBalance, _ = balDec.Float64()
					}
				}
				if bonusBalance <= 0 {
					abortWithGoogleError(c, http.StatusTooManyRequests, "Insufficient bonus balance")
					return
				}
			} else {
				if apiKey.User.BalanceDisabled {
					abortWithGoogleError(c, http.StatusForbidden, "Account balance is disabled")
					return
				}
				if apiKeyBalanceBelowAuthThreshold(apiKey.User.Balance, cfg) {
					notifyBalanceExhausted(c.Request.Context(), apiKey.User)
					abortWithGoogleError(c, http.StatusTooManyRequests, "Insufficient account balance")
					return
				}
			}
		}

		c.Set(string(ContextKeyAPIKey), apiKey)
		c.Set(string(ContextKeyUser), AuthSubject{
			UserID:      apiKey.User.ID,
			Concurrency: apiKey.User.Concurrency,
		})
		c.Set(string(ContextKeyUserRole), apiKey.User.Role)
		setGroupContext(c, apiKey.Group)
		_ = apiKeyService.TouchLastUsed(c.Request.Context(), apiKey.ID)
		nextWithAPIKeyAdmissionOwner(c, apiKeyService, apiKeyString, ip.GetClientIP(c), apiKey, true)
	}
}

// extractAPIKeyForGoogle extracts API key for Google/Gemini endpoints.
// Priority: x-goog-api-key > Authorization: Bearer > x-api-key > query key
// This allows OpenClaw and other clients using Bearer auth to work with Gemini endpoints.
func extractAPIKeyForGoogle(c *gin.Context) string {
	// 1) preferred: Gemini native header
	if k := strings.TrimSpace(c.GetHeader("x-goog-api-key")); k != "" {
		return k
	}

	// 2) fallback: Authorization: Bearer <key>
	auth := strings.TrimSpace(c.GetHeader("Authorization"))
	if auth != "" {
		parts := strings.SplitN(auth, " ", 2)
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			if k := strings.TrimSpace(parts[1]); k != "" {
				return k
			}
		}
	}

	// 3) x-api-key header (backward compatibility)
	if k := strings.TrimSpace(c.GetHeader("x-api-key")); k != "" {
		return k
	}

	// 4) query parameter key (for specific paths)
	if allowGoogleQueryKey(c.Request.URL.Path) {
		if v := strings.TrimSpace(c.Query("key")); v != "" {
			return v
		}
	}

	return ""
}

func allowGoogleQueryKey(path string) bool {
	return strings.HasPrefix(path, "/v1beta") || strings.HasPrefix(path, "/antigravity/v1beta")
}

func abortWithGoogleError(c *gin.Context, status int, message string) {
	c.JSON(status, gin.H{
		"error": gin.H{
			"code":    status,
			"message": message,
			"status":  googleapi.HTTPStatusToGoogleStatus(status),
		},
	})
	c.Abort()
}
