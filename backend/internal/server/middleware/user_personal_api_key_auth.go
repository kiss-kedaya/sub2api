package middleware

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	intmw "github.com/Wei-Shaw/sub2api/internal/middleware"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

const (
	// ContextKeyPersonalAPIKeyPrefix 记录当前请求使用的个人接口密钥脱敏前缀（不含完整明文）。
	ContextKeyPersonalAPIKeyPrefix = "personal_api_key_prefix"
	// ContextKeyPersonalAPIKeyAllowWrite 标识当前个人接口密钥是否经用户显式授权开启了 /api/v1/keys* 写权限。
	ContextKeyPersonalAPIKeyAllowWrite = "personal_api_key_allow_api_key_write"

	personalAPIKeyInvalidWindowPrefix = "personal_key:invalid:ip:"
	personalAPIKeyBadFmtWindowPrefix  = "personal_key:badfmt:ip:"
	personalAPIKeyInvalidBlockPrefix  = "rate_limit:personal_key:invalid_block:ip:"
	personalAPIKeyMinBlockDuration    = 30 * time.Second
)

type userPersonalAPIKeyAuthenticator interface {
	Authenticate(ctx context.Context, rawKey, clientIP string) (*service.UserPersonalAPIKey, error)
}

type personalAPIKeyInvalidAttemptGuard interface {
	IsBlocked(ctx context.Context, clientIP string) (blocked bool, retryAfter time.Duration)
	RecordBadFormat(ctx context.Context, clientIP string) (blocked bool, retryAfter time.Duration)
	RecordInvalid(ctx context.Context, clientIP string) (blocked bool, retryAfter time.Duration)
}

type redisPersonalAPIKeyInvalidGuard struct {
	redis   *redis.Client
	limiter *intmw.RateLimiter
}

func newPersonalAPIKeyInvalidGuard(redisClient *redis.Client) personalAPIKeyInvalidAttemptGuard {
	if redisClient == nil {
		return nil
	}
	return &redisPersonalAPIKeyInvalidGuard{
		redis:   redisClient,
		limiter: intmw.NewRateLimiter(redisClient),
	}
}

func (g *redisPersonalAPIKeyInvalidGuard) IsBlocked(ctx context.Context, clientIP string) (bool, time.Duration) {
	// 与 PanelRateLimiter.PublicIP 保持一致：仅对公网单播 IP 生效，避免反代内网地址坍缩造成全站误封。
	if g == nil || g.redis == nil || !isPubliclyRoutableClientIP(clientIP) {
		return false, 0
	}
	ttl, err := g.redis.PTTL(ctx, personalAPIKeyInvalidBlockPrefix+clientIP).Result()
	if err != nil {
		// Redis 异常 fail-open，避免基础设施抖动把合法请求误杀。
		return false, 0
	}
	if ttl > 0 {
		return true, ttl
	}
	return false, 0
}

// RecordBadFormat 对畸形格式探针单独按滑动窗口限流（0 DB 查询），不写 invalid_block，
// 防止共享 NAT 下垃圾请求误封同一出口的合法 uak_ 业务。
func (g *redisPersonalAPIKeyInvalidGuard) RecordBadFormat(ctx context.Context, clientIP string) (bool, time.Duration) {
	if g == nil || g.limiter == nil || !isPubliclyRoutableClientIP(clientIP) {
		return false, 0
	}
	res, err := g.limiter.AllowSliding(
		ctx,
		personalAPIKeyBadFmtWindowPrefix+clientIP,
		service.UserPersonalAPIKeyInvalidIPMaxAttempts,
		service.UserPersonalAPIKeyInvalidIPWindow,
	)
	if err != nil {
		slog.Warn("personal api key bad-format rate limit check failed", "error", err)
		return false, 0
	}
	if !res.Allowed {
		return true, res.RetryAfter
	}
	return false, 0
}

func (g *redisPersonalAPIKeyInvalidGuard) RecordInvalid(ctx context.Context, clientIP string) (bool, time.Duration) {
	if g == nil || g.limiter == nil || !isPubliclyRoutableClientIP(clientIP) {
		return false, 0
	}
	res, err := g.limiter.AllowSliding(
		ctx,
		personalAPIKeyInvalidWindowPrefix+clientIP,
		service.UserPersonalAPIKeyInvalidIPMaxAttempts,
		service.UserPersonalAPIKeyInvalidIPWindow,
	)
	if err != nil {
		slog.Warn("personal api key invalid-attempt rate limit check failed", "error", err)
		return false, 0
	}
	if !res.Allowed {
		blockTTL := res.RetryAfter
		if blockTTL < personalAPIKeyMinBlockDuration {
			blockTTL = personalAPIKeyMinBlockDuration
		}
		if g.redis != nil {
			_ = g.redis.Set(ctx, personalAPIKeyInvalidBlockPrefix+clientIP, "1", blockTTL).Err()
		}
		return true, blockTTL
	}
	return false, 0
}

// hasConflictingPersonalAPIKeyHeaders 检测请求是否同时携带了互不相同的 X-API-Key (uak_)
// 与 Authorization Bearer 凭据。同一请求带两份不同身份凭据容易造成隐蔽的认证遮蔽，直接拒绝。
func hasConflictingPersonalAPIKeyHeaders(c *gin.Context) bool {
	if c == nil {
		return false
	}
	xAPIKey := strings.TrimSpace(c.GetHeader("X-API-Key"))
	if xAPIKey == "" || !service.IsUserPersonalAPIKeyPrefix(xAPIKey) {
		return false
	}
	authHeader := strings.TrimSpace(c.GetHeader("Authorization"))
	if authHeader == "" {
		return false
	}
	parts := strings.SplitN(authHeader, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return true
	}
	token := strings.TrimSpace(parts[1])
	return token != "" && token != xAPIKey
}

// extractPersonalAPIKeyFromRequest 判断本次请求是否试图使用用户个人接口密钥（uak_）。
//
// 支持两种主流传递方式，方便第三方上游渠道管理与脚本集成：
//   - X-API-Key: uak_...
//   - Authorization: Bearer uak_...
//
// 若仅携带非 uak_ 的 X-API-Key 且未携带 Authorization，则同样按个人接口密钥失败路径处理，
// 避免畸形凭证落入模糊错误并使其受无效密钥 IP 限流保护。
func extractPersonalAPIKeyFromRequest(c *gin.Context) (rawKey string, isPersonalAttempt bool) {
	if c == nil {
		return "", false
	}
	xAPIKey := strings.TrimSpace(c.GetHeader("X-API-Key"))
	authHeader := strings.TrimSpace(c.GetHeader("Authorization"))

	if xAPIKey != "" {
		if service.IsUserPersonalAPIKeyPrefix(xAPIKey) {
			return xAPIKey, true
		}
		// 若同时带了 Authorization（例如浏览器扩展或代理附带了无关头），优先让 Authorization 走正常校验；
		// 仅带 X-API-Key 时按个人密钥无效尝试拦截并计数。
		if authHeader == "" {
			return xAPIKey, true
		}
	}

	if authHeader != "" {
		parts := strings.SplitN(authHeader, " ", 2)
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			token := strings.TrimSpace(parts[1])
			if service.IsUserPersonalAPIKeyPrefix(token) {
				return token, true
			}
		}
	}
	return "", false
}

// authenticatePersonalAPIKey 使用用户个人接口密钥（uak_）完成认证。
//
// 安全边界：
//   - 只按 SHA-256 哈希查库并在常数时间内比对；
//   - 查库前检查按 IP 的无效尝试封禁标记，阻断在线暴力探测；
//   - 免除浏览器会话网络指纹绑定（允许跨服务器 IP/UA 稳定调用）；
//   - 始终校验账号有效状态（停用/删除立即拒绝）；
//   - 严禁调用账户安全/凭证管理/自身密钥管理/封存密文相关路由（403 PERSONAL_API_KEY_FORBIDDEN + 审计）。
func authenticatePersonalAPIKey(
	c *gin.Context,
	rawKey string,
	authenticator userPersonalAPIKeyAuthenticator,
	invalidGuard personalAPIKeyInvalidAttemptGuard,
	userService jwtUserReader,
	activityToucher userActivityToucher,
	auditService *service.AuditLogService,
) {
	if authenticator == nil {
		AbortWithError(c, http.StatusUnauthorized, "INVALID_PERSONAL_API_KEY", "Invalid personal API key")
		return
	}

	clientIP := SecurityClientIP(c)
	// 先做零 DB 成本的格式快速拒绝：畸形请求只计入独立的 bad-format 滑动窗口，不污染同 NAT 合法 uak_ 用户的 DB 防穿透封禁桶。
	if !service.IsUserPersonalAPIKeyFormat(rawKey) {
		if invalidGuard != nil {
			if blocked, retryAfter := invalidGuard.RecordBadFormat(c.Request.Context(), clientIP); blocked {
				abortPanelRateLimited(c, retryAfter)
				return
			}
		}
		AbortWithError(c, http.StatusUnauthorized, "INVALID_PERSONAL_API_KEY", "Invalid personal API key")
		return
	}

	if invalidGuard != nil {
		if blocked, retryAfter := invalidGuard.IsBlocked(c.Request.Context(), clientIP); blocked {
			abortPanelRateLimited(c, retryAfter)
			return
		}
	}

	record, err := authenticator.Authenticate(c.Request.Context(), rawKey, clientIP)
	if err != nil {
		if errors.Is(err, service.ErrUserPersonalAPIKeyInvalid) {
			if invalidGuard != nil {
				if blocked, retryAfter := invalidGuard.RecordInvalid(c.Request.Context(), clientIP); blocked {
					abortPanelRateLimited(c, retryAfter)
					return
				}
			}
			AbortWithError(c, http.StatusUnauthorized, "INVALID_PERSONAL_API_KEY", "Invalid personal API key")
			return
		}
		if errors.Is(err, service.ErrUserPersonalAPIKeyDisabled) {
			AbortWithError(c, http.StatusForbidden, "PERSONAL_API_KEY_DISABLED", "Personal API key feature is disabled")
			return
		}
		if errors.Is(err, service.ErrUserPersonalAPIKeyUnavailable) {
			AbortWithError(c, http.StatusServiceUnavailable, "PERSONAL_API_KEY_UNAVAILABLE", "Personal API key service is unavailable")
			return
		}
		if errors.Is(err, service.ErrServiceUnavailable) {
			AbortWithError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Personal API key service is temporarily unavailable")
			return
		}
		AbortWithError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to verify personal API key")
		return
	}

	user, err := loadUserForAuth(c.Request.Context(), userService, record.UserID)
	if err != nil {
		if errors.Is(err, service.ErrUserNotFound) {
			AbortWithError(c, http.StatusUnauthorized, "USER_NOT_FOUND", "User not found")
		} else {
			AbortWithError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to load user")
		}
		return
	}
	if user == nil || !user.IsActive() {
		AbortWithError(c, http.StatusUnauthorized, "USER_INACTIVE", "User account is not active")
		return
	}
	if err := service.EnsureSubsiteAllowsUser(c.Request.Context(), user); err != nil {
		abortSubsiteLoginForbidden(c, err)
		return
	}

	var subsiteIDCopy *int64
	if user.SubsiteID != nil && *user.SubsiteID > 0 {
		id := *user.SubsiteID
		subsiteIDCopy = &id
	}
	c.Set(string(ContextKeyUser), AuthSubject{
		UserID:      user.ID,
		Concurrency: user.Concurrency,
		SubsiteID:   subsiteIDCopy,
	})
	c.Set(string(ContextKeyUserRole), user.Role)
	c.Set(ContextKeyAuthEmail, user.Email)
	c.Set("auth_method", service.AuditAuthMethodUserAPIKey)
	c.Set(ContextKeyPersonalAPIKeyPrefix, record.KeyPrefix)
	c.Set(ContextKeyPersonalAPIKeyAllowWrite, record.AllowAPIKeyWrite)

	// Strict white-label isolation: subsite-attributed users probing main-site
	// affiliate payout/withdrawal endpoints with a personal API key must receive
	// a neutral 404 (never 403 PERSONAL_API_KEY_FORBIDDEN) so endpoint existence
	// is not leaked.
	if user.SubsiteID != nil && *user.SubsiteID > 0 &&
		(matchPersonalAPIKeyAffiliatePayoutPath(c.FullPath()) || matchPersonalAPIKeyAffiliatePayoutPath(c.Request.URL.Path)) {
		c.Header("Cache-Control", "no-store")
		AbortWithError(c, http.StatusNotFound, "NOT_FOUND", "Not found")
		return
	}

	if forbidden, denyReason, denyMessage := checkPersonalAPIKeyRouteAccess(
		c.Request.Method,
		c.FullPath(),
		c.Request.URL.Path,
		record.AllowAPIKeyWrite,
	); forbidden {
		recordPersonalAPIKeyForbiddenAudit(c, auditService, user, record.KeyPrefix, denyReason)
		AbortWithError(
			c,
			http.StatusForbidden,
			"PERSONAL_API_KEY_FORBIDDEN",
			denyMessage,
		)
		return
	}

	if activityToucher != nil && !service.CryptoAdminTestMode() {
		activityToucher.TouchLastActiveForUser(c.Request.Context(), user)
	}
	c.Next()
}

// checkPersonalAPIKeyRouteAccess 判断某个用户端路由是否禁止由个人接口密钥调用，并返回拒绝原因与错误文案。
//
// 个人接口密钥默认定位于「远程服务端免 AT/RT 自动化只读查询（余额/分组/渠道/用量/API Key 元数据列表/
// 订阅/订单列表等）」，并支持用户经严格身份验证显式勾选开启推理 API Key 管理写权限：
//  1. 对账户安全、凭证管理、个人密钥自身、工单会话与附件、安全风控事件、封存密文、团队及分站管理面无论方法一律禁止；
//  2. GET/HEAD 与只读查询型 POST（/api/v1/usage/dashboard/api-keys-usage）始终放行；
//  3. 仅当 allowAPIKeyWrite=true 时，白名单放行本人推理 API Key 管理写接口（/api/v1/keys* 的 5 条写路由）；
//  4. 其余一切写操作（支付、兑换、邀请码/转出、资料修改、未知未来写路由等）默认拒绝。
//
// 同时匹配 Gin 路由模板与归一化原始路径，避免斜杠/路径清洗绕过。
func checkPersonalAPIKeyRouteAccess(method, fullPath, rawPath string, allowAPIKeyWrite bool) (forbidden bool, denyReason, message string) {
	if matchPersonalAPIKeyForbiddenPath(fullPath) || matchPersonalAPIKeyForbiddenPath(rawPath) {
		return true, "security_route", "Personal API key cannot access account security or credential management endpoints"
	}
	if strings.EqualFold(method, http.MethodGet) || strings.EqualFold(method, http.MethodHead) {
		return false, "", ""
	}
	if isPersonalAPIKeyAllowedReadOnlyWrite(method, fullPath, rawPath) {
		return false, "", ""
	}
	if isPersonalAPIKeyKeysWriteRoute(method, fullPath, rawPath) {
		if allowAPIKeyWrite {
			return false, "", ""
		}
		return true, "write_scope_disabled", "Personal API key is read-only; enable API key write permission in Profile > Personal API Key to create, update, rotate, or delete API keys"
	}
	return true, "write_not_permitted", "Personal API key does not permit write operations on this endpoint"
}

func isASCIIPositiveDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func matchPersonalAPIKeyKeysWriteTarget(method, target string, allowParam bool) bool {
	cleaned := normalizePersonalAPIKeyRoutePath(target)
	if cleaned == "" {
		return false
	}
	switch {
	case strings.EqualFold(method, http.MethodPost):
		if cleaned == "/api/v1/keys" || cleaned == "/api/v1/keys/batch-rotate" {
			return true
		}
		if strings.HasPrefix(cleaned, "/api/v1/keys/") && strings.HasSuffix(cleaned, "/block-datacenter-ips") {
			mid := strings.TrimSuffix(strings.TrimPrefix(cleaned, "/api/v1/keys/"), "/block-datacenter-ips")
			if allowParam && mid == ":id" {
				return true
			}
			return isASCIIPositiveDigits(mid)
		}
		return false
	case strings.EqualFold(method, http.MethodPut), strings.EqualFold(method, http.MethodDelete):
		if !strings.HasPrefix(cleaned, "/api/v1/keys/") {
			return false
		}
		idPart := strings.TrimPrefix(cleaned, "/api/v1/keys/")
		if allowParam && idPart == ":id" {
			return true
		}
		return isASCIIPositiveDigits(idPart)
	default:
		return false
	}
}

func isPersonalAPIKeyKeysWriteRoute(method, fullPath, rawPath string) bool {
	cleanFull := normalizePersonalAPIKeyRoutePath(fullPath)
	cleanRaw := normalizePersonalAPIKeyRoutePath(rawPath)
	if cleanFull == "" && cleanRaw == "" {
		return false
	}
	if cleanFull != "" && !matchPersonalAPIKeyKeysWriteTarget(method, cleanFull, true) {
		return false
	}
	if cleanRaw != "" && !matchPersonalAPIKeyKeysWriteTarget(method, cleanRaw, false) {
		return false
	}
	return true
}

func normalizePersonalAPIKeyRoutePath(target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	cleaned := path.Clean(target)
	if !strings.HasPrefix(cleaned, "/") {
		cleaned = "/" + cleaned
	}
	return cleaned
}

func isPersonalAPIKeyAllowedReadOnlyWrite(method, fullPath, rawPath string) bool {
	if !strings.EqualFold(method, http.MethodPost) {
		return false
	}
	const allowedReadOnlyPostPath = "/api/v1/usage/dashboard/api-keys-usage"
	cleanFull := normalizePersonalAPIKeyRoutePath(fullPath)
	cleanRaw := normalizePersonalAPIKeyRoutePath(rawPath)
	if cleanFull == "" && cleanRaw == "" {
		return false
	}
	if cleanFull != "" && cleanFull != allowedReadOnlyPostPath {
		return false
	}
	if cleanRaw != "" && cleanRaw != allowedReadOnlyPostPath {
		return false
	}
	return true
}

func matchPersonalAPIKeyAffiliatePayoutPath(target string) bool {
	cleaned := normalizePersonalAPIKeyRoutePath(target)
	if cleaned == "" {
		return false
	}
	for _, prefix := range []string{
		"/api/v1/user/aff/payout-account",
		"/api/v1/user/aff/withdrawals",
	} {
		if cleaned == prefix || strings.HasPrefix(cleaned, prefix+"/") {
			return true
		}
	}
	return false
}

func matchPersonalAPIKeyForbiddenPath(target string) bool {
	cleaned := normalizePersonalAPIKeyRoutePath(target)
	if cleaned == "" {
		return false
	}

	// 1. 任何方法（含 GET）都禁止访问的高敏安全、凭证、工单与风控前缀。
	forbiddenPrefixes := []string{
		"/api/v1/user/personal-api-key",
		"/api/v1/user/password",
		"/api/v1/user/account-bindings",
		"/api/v1/user/auth-identities",
		"/api/v1/user/totp",
		"/api/v1/user/passkeys",
		"/api/v1/user/step-up",
		"/api/v1/user/2fa",
		"/api/v1/user/notify-email",
		"/api/v1/user/bark",
		"/api/v1/user/notify-channels",
		"/api/v1/user/security",
		"/api/v1/user/aff/transfer",
		"/api/v1/user/aff/payout-account",
		"/api/v1/user/aff/withdrawals",
		"/api/v1/auth/revoke-all-sessions",
		"/api/v1/auth/oauth/bind-token",
		"/api/v1/tickets",
		"/api/v1/teams",
		"/api/v1/subsite-admin",
	}
	for _, prefix := range forbiddenPrefixes {
		if cleaned == prefix || strings.HasPrefix(cleaned, prefix+"/") {
			return true
		}
	}

	// 2. 浏览器端封存 API Key 密文与二次查看授权（/api/v1/user/api-keys/:id/secret-seal|reveal-authorize）。
	if strings.HasPrefix(cleaned, "/api/v1/user/api-keys/") &&
		(strings.HasSuffix(cleaned, "/secret-seal") || strings.HasSuffix(cleaned, "/reveal-authorize")) {
		return true
	}

	return false
}

func recordPersonalAPIKeyForbiddenAudit(c *gin.Context, auditService *service.AuditLogService, user *service.User, keyPrefix, denyReason string) {
	if c == nil || auditService == nil || service.CryptoAdminTestReadOnly() {
		return
	}
	p := c.FullPath()
	if p == "" && c.Request != nil && c.Request.URL != nil {
		p = c.Request.URL.Path
	}
	var actorID *int64
	actorEmail := ""
	actorRole := ""
	if user != nil {
		id := user.ID
		actorID = &id
		actorEmail = user.Email
		actorRole = user.Role
	}
	extra := map[string]any{
		"personal_api_key_prefix": keyPrefix,
		"error_code":              "PERSONAL_API_KEY_FORBIDDEN",
	}
	if denyReason != "" {
		extra["deny_reason"] = denyReason
	}
	entry := &service.AuditLog{
		CreatedAt:        time.Now().UTC(),
		ActorUserID:      actorID,
		ActorEmail:       actorEmail,
		ActorRole:        actorRole,
		AuthMethod:       service.AuditAuthMethodUserAPIKey,
		CredentialMasked: MaskedRequestCredential(c),
		Action:           service.AuditActionUserPersonalAPIKeyForbidden,
		Method:           c.Request.Method,
		Path:             p,
		ClientIP:         SecurityClientIP(c),
		UserAgent:        c.Request.UserAgent(),
		StatusCode:       http.StatusForbidden,
		Extra:            extra,
	}
	if requestID, ok := c.Request.Context().Value(ctxkey.RequestID).(string); ok {
		entry.RequestID = requestID
	}
	auditService.Record(entry)
}
