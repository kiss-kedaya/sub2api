package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service/captcha"
	subemail "github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

var (
	ErrInvalidCredentials  = infraerrors.Unauthorized("INVALID_CREDENTIALS", "invalid email or password")
	ErrUserNotActive       = infraerrors.Forbidden("USER_NOT_ACTIVE", "user is not active")
	ErrEmailExists         = infraerrors.Conflict("EMAIL_EXISTS", "email already exists")
	ErrEmailReserved       = infraerrors.BadRequest("EMAIL_RESERVED", "email is reserved")
	ErrInvalidToken        = infraerrors.Unauthorized("INVALID_TOKEN", "invalid token")
	ErrTokenExpired        = infraerrors.Unauthorized("TOKEN_EXPIRED", "token has expired")
	ErrAccessTokenExpired  = infraerrors.Unauthorized("ACCESS_TOKEN_EXPIRED", "access token has expired")
	ErrTokenTooLarge       = infraerrors.BadRequest("TOKEN_TOO_LARGE", "token too large")
	ErrTokenRevoked        = infraerrors.Unauthorized("TOKEN_REVOKED", "token has been revoked")
	ErrRefreshTokenInvalid = infraerrors.Unauthorized("REFRESH_TOKEN_INVALID", "invalid refresh token")
	ErrRefreshTokenExpired = infraerrors.Unauthorized("REFRESH_TOKEN_EXPIRED", "refresh token has expired")
	// ErrRefreshTokenReuse 表示已消费（已轮换）的 Refresh Token 在重试宽限
	// （jwt.refresh_token_reuse_leeway_seconds）之外被再次使用：
	// 按标准 OAuth 实践撤销整个 token family，合法端需要重新登录。
	ErrRefreshTokenReuse  = infraerrors.Unauthorized("REFRESH_TOKEN_REUSE", "refresh token has already been used; the session has been revoked")
	ErrRefreshTokenReused = infraerrors.Unauthorized("REFRESH_TOKEN_REUSED", "refresh token has been reused")
	// ErrRefreshTokenSessionExpired 表示该登录会话已达绝对寿命上限
	// （首次签发时间 + jwt.session_max_lifetime_days），必须重新登录。
	ErrRefreshTokenSessionExpired   = infraerrors.Unauthorized("REFRESH_TOKEN_SESSION_EXPIRED", "session lifetime exceeded, please login again")
	ErrEmailVerifyRequired          = infraerrors.BadRequest("EMAIL_VERIFY_REQUIRED", "email verification is required")
	ErrEmailSuffixNotAllowed        = infraerrors.BadRequest("EMAIL_SUFFIX_NOT_ALLOWED", "email suffix is not allowed")
	ErrEmailFormatInvalid           = infraerrors.BadRequest("EMAIL_FORMAT_INVALID", "email format is invalid")
	ErrEmailDomainRegistrationLimit = infraerrors.BadRequest(
		"EMAIL_DOMAIN_REGISTRATION_LIMIT",
		"this email domain cannot register another account; use a mainstream email or contact support to add the enterprise domain",
	)
	ErrRegDisabled             = infraerrors.Forbidden("REGISTRATION_DISABLED", "registration is currently disabled")
	ErrServiceUnavailable      = infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "service temporarily unavailable")
	ErrInvitationCodeRequired  = infraerrors.BadRequest("INVITATION_CODE_REQUIRED", "invitation code is required")
	ErrInvitationCodeInvalid   = infraerrors.BadRequest("INVITATION_CODE_INVALID", "invalid or used invitation code")
	ErrOAuthInvitationRequired = infraerrors.Forbidden("OAUTH_INVITATION_REQUIRED", "invitation code required to complete oauth registration")
	// ErrLoginTOTPRequired 表示已有账号启用了 TOTP：第三方邮箱 OAuth 登录与密码登录
	// 同一策略，必须先完成动态码校验，不得直接签发会话。
	ErrLoginTOTPRequired       = infraerrors.Forbidden("LOGIN_TOTP_REQUIRED", "two-factor verification required")
	ErrCaptchaProviderConflict = infraerrors.ServiceUnavailable("CAPTCHA_PROVIDER_CONFLICT", "multiple captcha providers are enabled")
)

// ErrRefreshTokenCacheNotConfigured 表示没有可用的 refresh token 存储：这是配置问题不是瞬时故障，
// 调用方（如登录发令牌）不该为它重试。
var ErrRefreshTokenCacheNotConfigured = errors.New("refresh token cache not configured")

// maxTokenLength 限制 token 大小，避免超长 header 触发解析时的异常内存分配。
const maxTokenLength = 8192

// refreshTokenPrefix is the prefix for refresh tokens to distinguish them from access tokens.
const refreshTokenPrefix = "rt_"

// refreshTokenReuseWindow 是"已消费 Token 墓碑"的保留上限：在此窗口内重放旧
// Refresh Token 会被识别为复用并撤销整个 family；超过窗口后旧 Token 仍被拒绝
// （查不到记录），只是不再连带撤销 family，避免墓碑长期占用 Redis。
// 窗口内又分两段：消费后 jwt.refresh_token_reuse_leeway_seconds 以内的再次出现是
// 「响应丢失后的合法重试」（重发新令牌、不撤销）；更晚的才算重放。
const refreshTokenReuseWindow = 24 * time.Hour

// maxRefreshLeewayReissues 是每个已消费 Token 在宽限期内最多被「重发」新令牌的次数：
// 合法客户端最多重试一两次；超过说明有人在拿同一个旧令牌批量换新令牌，按重放处理。
const maxRefreshLeewayReissues = 3

// JWTClaims JWT载荷数据
type JWTClaims struct {
	UserID       int64  `json:"user_id"`
	Email        string `json:"email"`
	Role         string `json:"role"`
	TokenVersion int64  `json:"token_version"` // Used to invalidate tokens on password change
	// SessionID 会话 ID（与 refresh token family 对应），用于单会话撤销与 step-up 授权绑定。
	SessionID string `json:"sid,omitempty"`
	// BindingHash 会话指纹哈希（IP+UA），会话绑定开启时校验；空值表示旧 token（平滑升级）。
	BindingHash string `json:"bnd,omitempty"`
	// BindingVersion 会话指纹版本。0/缺失表示本特性上线前签发的旧 token，中间件
	// 不做绑定校验（否则升级瞬间所有既有会话会因指纹算法差异被踢下线）；
	// >=1 表示按 security.session_binding_mode 计算的指纹，需要强制校验。
	BindingVersion int `json:"bfv,omitempty"`
	// BindingCoarse 粗粒度指纹（浏览器家族|系统家族|IP 家族|网段短哈希），与 BindingHash 并存；
	// loose 模式下优先用它比较（忽略版本号、IPv4<->IPv6 切换）。旧 token 没有该字段。
	BindingCoarse string `json:"bcs,omitempty"`
	jwt.RegisteredClaims
}

// AuthService 认证服务
// AccessTokenRevocationStore is optionally implemented by the refresh-token
// cache. It records the instant before which access tokens must be rejected,
// so "revoke all sessions" also invalidates stateless JWTs instead of only
// dropping refresh tokens.
type AccessTokenRevocationStore interface {
	RevokeAccessTokensBefore(ctx context.Context, userID int64, before time.Time, ttl time.Duration) error
	AccessTokensRevokedBefore(ctx context.Context, userID int64) (time.Time, error)
}

const accessTokenRevocationTTL = 48 * time.Hour

type AuthService struct {
	entClient             *dbent.Client
	userRepo              UserRepository
	redeemRepo            RedeemCodeRepository
	refreshTokenCache     RefreshTokenCache
	cfg                   *config.Config
	settingService        *SettingService
	emailService          *subemail.EmailService
	turnstileService      *captcha.TurnstileService
	tencentCaptchaService *captcha.TencentCaptchaService
	aliyunCaptchaService  *captcha.AliyunCaptchaService
	emailQueueService     *subemail.EmailQueueService
	promoService          *PromoService
	affiliateService      *AffiliateService
	defaultSubAssigner    DefaultSubscriptionAssigner
	userPlatformQuotaRepo UserPlatformQuotaRepository
	billingCacheService   *BillingCacheService
	authCacheInvalidator  APIKeyAuthCacheInvalidator
	personalAPIKeyRevoker PersonalAPIKeyRevoker
	loginTwoFactorPolicy  LoginTwoFactorPolicy
	subsiteService        *SubsiteService
	loginLockout          LoginLockoutStore
	passwordLimiter       APIKeyPasswordAttemptLimiter

	// passwordTimingEqualizer 仅供单测注入，用来断言「账号不存在」等分支确实做了
	// 等成本比对；为 nil 时走默认的占位哈希 bcrypt 比对。
	passwordTimingEqualizer func(password string)

	// stats 是登录会话的进程内计数（refresh 结果、会话绑定、登录发令牌兜底），按需创建。
	statsOnce sync.Once
	stats     *authSessionStats
}

type CaptchaProof struct {
	// TurnstileToken 承载 Cloudflare Turnstile token；阿里云验证码复用该字段承载 captchaVerifyParam
	TurnstileToken string
	TencentTicket  string
	TencentRandstr string
}

type DefaultSubscriptionAssigner interface {
	AssignOrExtendSubscription(ctx context.Context, input *AssignSubscriptionInput) (*UserSubscription, bool, error)
}

type PersonalAPIKeyRevoker interface {
	Delete(ctx context.Context, userID int64) (bool, error)
}

// LoginTwoFactorPolicy 提供登录所需二次验证因子列表（唯一真相源：TotpService.LoginRequiredFactors）。
type LoginTwoFactorPolicy interface {
	LoginRequiredFactors(ctx context.Context, user *User) ([]Factor, error)
}

type signupGrantPlan struct {
	Balance        float64
	Concurrency    int
	Subscriptions  []DefaultSubscriptionSetting
	PlatformQuotas map[string]*DefaultPlatformQuotaSetting
}

// NewAuthService 创建认证服务实例
func NewAuthService(
	entClient *dbent.Client,
	userRepo UserRepository,
	redeemRepo RedeemCodeRepository,
	refreshTokenCache RefreshTokenCache,
	cfg *config.Config,
	settingService *SettingService,
	emailService *subemail.EmailService,
	turnstileService *captcha.TurnstileService,
	emailQueueService *subemail.EmailQueueService,
	promoService *PromoService,
	defaultSubAssigner DefaultSubscriptionAssigner,
	affiliateService *AffiliateService,
	userPlatformQuotaRepo UserPlatformQuotaRepository,
) *AuthService {
	return &AuthService{
		entClient:             entClient,
		userRepo:              userRepo,
		redeemRepo:            redeemRepo,
		refreshTokenCache:     refreshTokenCache,
		cfg:                   cfg,
		settingService:        settingService,
		emailService:          emailService,
		turnstileService:      turnstileService,
		emailQueueService:     emailQueueService,
		promoService:          promoService,
		affiliateService:      affiliateService,
		defaultSubAssigner:    defaultSubAssigner,
		userPlatformQuotaRepo: userPlatformQuotaRepo,
	}
}

func (s *AuthService) EntClient() *dbent.Client {
	if s == nil {
		return nil
	}
	return s.entClient
}

func (s *AuthService) SetTencentCaptchaService(tencentCaptchaService *captcha.TencentCaptchaService) {
	s.tencentCaptchaService = tencentCaptchaService
}

func (s *AuthService) SetAliyunCaptchaService(aliyunCaptchaService *captcha.AliyunCaptchaService) {
	s.aliyunCaptchaService = aliyunCaptchaService
}

func (s *AuthService) SetBillingCacheService(billingCacheService *BillingCacheService) {
	s.billingCacheService = billingCacheService
}

func (s *AuthService) SetAuthCacheInvalidator(invalidator APIKeyAuthCacheInvalidator) {
	if s == nil {
		return
	}
	s.authCacheInvalidator = invalidator
}

func (s *AuthService) invalidateAuthCacheForUser(ctx context.Context, userID int64) {
	if s == nil || userID <= 0 {
		return
	}
	var invalidator APIKeyAuthCacheInvalidator
	switch {
	case s.authCacheInvalidator != nil:
		invalidator = s.authCacheInvalidator
	case s.affiliateService != nil && s.affiliateService.authCacheInvalidator != nil:
		invalidator = s.affiliateService.authCacheInvalidator
	case s.promoService != nil && s.promoService.authCacheInvalidator != nil:
		invalidator = s.promoService.authCacheInvalidator
	}
	if invalidator == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cacheCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), liveBalanceAdjustmentTimeout)
	defer cancel()
	invalidator.InvalidateAuthCacheByUserID(cacheCtx, userID)
}

func (s *AuthService) SetPersonalAPIKeyRevoker(revoker PersonalAPIKeyRevoker) {
	s.personalAPIKeyRevoker = revoker
}

func (s *AuthService) PersonalAPIKeyRevoker() PersonalAPIKeyRevoker {
	if s == nil {
		return nil
	}
	return s.personalAPIKeyRevoker
}

func (s *AuthService) SetLoginTwoFactorPolicy(policy LoginTwoFactorPolicy) {
	if s == nil {
		return
	}
	s.loginTwoFactorPolicy = policy
}

func (s *AuthService) SetSubsiteService(subsiteService *SubsiteService) {
	if s == nil {
		return
	}
	s.subsiteService = subsiteService
}

// applySubsiteAttributionOnNewUser sets user.SubsiteID before persisting a brand-new user
// when the request context carries an active subsite tenant.
func applySubsiteAttributionOnNewUser(ctx context.Context, user *User) {
	if user == nil || user.SubsiteID != nil {
		return
	}
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		id := tenant.ID
		user.SubsiteID = &id
	}
}

// resolveAutoBindSubsiteByAffiliateCode checks whether a main-host registration carrying
// affiliateCode should be attributed to the inviter's active subsite (when that subsite
// opts into main_site_aff_policy == "auto_bind_subsite").
func (s *AuthService) resolveAutoBindSubsiteByAffiliateCode(ctx context.Context, affiliateCode string) (*Subsite, bool) {
	if s == nil || s.affiliateService == nil || s.subsiteService == nil {
		return nil, false
	}
	if !s.affiliateService.IsEnabled(ctx) {
		return nil, false
	}
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		return nil, false
	}
	code := strings.TrimSpace(affiliateCode)
	if code == "" {
		return nil, false
	}
	inviterID, err := s.affiliateService.ResolveAffiliateInviterIDByCode(ctx, code)
	if err != nil || inviterID <= 0 {
		return nil, false
	}
	ownedSubsiteID, err := s.subsiteService.GetOwnedSubsiteIDCached(ctx, inviterID)
	if err != nil || ownedSubsiteID == nil || *ownedSubsiteID <= 0 {
		return nil, false
	}
	sub, _, ok := s.subsiteService.GetSubsiteForUserProfile(ctx, *ownedSubsiteID)
	if !ok || sub == nil || sub.Status != SubsiteStatusActive {
		return nil, false
	}
	if sub.EffectiveMainSiteAffPolicy() != SubsiteMainSiteAffPolicyAutoBindSubsite {
		return nil, false
	}
	return sub, true
}

// applySubsiteAttributionForRegistration sets user.SubsiteID (and SubsiteBoundAt for
// main-host affiliate auto-bind) before persisting a brand-new user and before
// granting any main-site default subscriptions.
func (s *AuthService) applySubsiteAttributionForRegistration(ctx context.Context, user *User, affiliateCode string) *Subsite {
	applySubsiteAttributionOnNewUser(ctx, user)
	if user == nil || user.SubsiteID != nil {
		return nil
	}
	sub, ok := s.resolveAutoBindSubsiteByAffiliateCode(ctx, affiliateCode)
	if !ok || sub == nil {
		return nil
	}
	id := sub.ID
	now := time.Now().UTC()
	user.SubsiteID = &id
	user.SubsiteBoundAt = &now
	return sub
}

func (s *AuthService) bindSubsitePostRegistrationWithAutoBound(ctx context.Context, user *User, affiliateCode string, autoBoundSubsite *Subsite) bool {
	if s == nil || user == nil || user.ID <= 0 {
		return false
	}
	tenant, ok := SubsiteTenantFromContext(ctx)
	if !ok || tenant == nil || !tenant.IsActive() {
		// On main host, honor ONLY the single pre-registration auto-bind decision resolved
		// before main-site default subscriptions were granted; never re-resolve or trigger a
		// second auto-bind after assignSubscriptions has already run.
		if autoBoundSubsite == nil || autoBoundSubsite.OwnerUserID == user.ID {
			return false
		}
		if user.SubsiteID == nil || *user.SubsiteID != autoBoundSubsite.ID {
			return false
		}
		if s.subsiteService != nil {
			s.subsiteService.InvalidateUserSubsiteCache(user.ID)
			if repo := s.subsiteService.Repository(); repo != nil {
				_ = repo.IncrementDailyNewUsers(ctx, autoBoundSubsite.ID, time.Now().UTC(), 1)
			}
			s.subsiteService.BindAffiliateInviterForSubsite(ctx, user.ID, autoBoundSubsite.OwnerUserID)
		} else if s.affiliateService != nil {
			_, _ = s.affiliateService.BindInviterIfEmpty(ctx, user.ID, autoBoundSubsite.OwnerUserID)
		}
		return true
	}
	if tenant.OwnerUserID == user.ID {
		return false
	}
	code := strings.TrimSpace(affiliateCode)
	bindInviter := func() {
		if code != "" && s.affiliateService != nil {
			if err := s.affiliateService.BindInviterByCode(ctx, user.ID, code); err != nil {
				logger.LegacyPrintf("service.auth", "[Auth] Failed to bind explicit affiliate inviter for subsite user %d: %v", user.ID, err)
			}
		}
		if s.subsiteService != nil {
			s.subsiteService.BindAffiliateInviterForSubsite(ctx, user.ID, tenant.OwnerUserID)
		} else if s.affiliateService != nil {
			_, _ = s.affiliateService.BindInviterIfEmpty(ctx, user.ID, tenant.OwnerUserID)
		}
	}
	// If user.SubsiteID was already persisted atomically during userRepo.Create, record stats & affiliate inviter;
	// otherwise fall back to BindUserSubsiteIfEmpty (which atomically enforces WHERE subsite_id IS NULL).
	if user.SubsiteID != nil && *user.SubsiteID == tenant.ID {
		if s.subsiteService != nil {
			if repo := s.subsiteService.Repository(); repo != nil {
				_ = repo.IncrementDailyNewUsers(ctx, tenant.ID, time.Now().UTC(), 1)
			}
		}
		bindInviter()
		return true
	}
	if s.subsiteService != nil {
		if repo := s.subsiteService.Repository(); repo != nil {
			bound, err := repo.BindUserSubsiteIfEmpty(ctx, user.ID, tenant.ID)
			if err != nil {
				logger.LegacyPrintf("service.auth", "[Auth] Failed to bind user %d to subsite %d: %v", user.ID, tenant.ID, err)
				return false
			}
			if bound {
				id := tenant.ID
				user.SubsiteID = &id
				s.subsiteService.InvalidateUserSubsiteCache(user.ID)
				_ = repo.IncrementDailyNewUsers(ctx, tenant.ID, time.Now().UTC(), 1)
				bindInviter()
				return true
			}
			return false
		}
		bound, err := s.subsiteService.BindUserToSubsiteIfEmpty(ctx, user.ID, tenant.ID)
		if err != nil {
			logger.LegacyPrintf("service.auth", "[Auth] Failed to bind user %d to subsite %d: %v", user.ID, tenant.ID, err)
			return false
		}
		if bound {
			id := tenant.ID
			user.SubsiteID = &id
			return true
		}
	}
	return false
}

type unconditionalPersonalAPIKeyRevoker interface {
	Revoke(ctx context.Context, userID int64) (bool, error)
}

// RevokePersonalAPIKeyQuietly 尽力吊销目标用户的个人接口密钥（uak_），失败仅记录日志不回滚已完成的安全状态变更。
func (s *AuthService) RevokePersonalAPIKeyQuietly(ctx context.Context, userID int64, reason string) {
	if s == nil || s.personalAPIKeyRevoker == nil || userID <= 0 {
		return
	}
	var err error
	if revoker, ok := s.personalAPIKeyRevoker.(unconditionalPersonalAPIKeyRevoker); ok {
		_, err = revoker.Revoke(ctx, userID)
	} else {
		_, err = s.personalAPIKeyRevoker.Delete(ctx, userID)
	}
	if err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to revoke personal API key after %s for user %d: %v", reason, userID, err)
	}
}

// Register 用户注册，返回token和用户
func (s *AuthService) Register(ctx context.Context, email, password string) (string, *User, error) {
	return s.RegisterWithVerification(ctx, email, password, "", "", "", "")
}

// RegisterWithVerification 用户注册（支持邮件验证、优惠码、邀请码和邀请返利码），返回token和用户。
func (s *AuthService) RegisterWithVerification(ctx context.Context, email, password, verifyCode, promoCode, invitationCode, affiliateCode string) (string, *User, error) {
	// 检查是否开放注册（默认关闭：settingService 未配置时不允许注册）
	if s.settingService == nil || !s.settingService.IsRegistrationEnabled(ctx) {
		return "", nil, ErrRegDisabled
	}

	// 防止用户注册 LinuxDo OAuth 合成邮箱，避免第三方登录与本地账号发生碰撞。
	if isReservedEmail(email) {
		return "", nil, ErrEmailReserved
	}
	// 注册邮箱结构校验（长度 / 字符集 / 多级域名），与前端预检同口径。
	if err := ValidateRegistrationEmailFormat(email); err != nil {
		return "", nil, err
	}
	// 检查是否需要邀请码
	var invitationRedeemCode *RedeemCode
	if s.settingService != nil && s.settingService.IsInvitationCodeEnabled(ctx) {
		if invitationCode == "" {
			return "", nil, ErrInvitationCodeRequired
		}
		// 验证邀请码
		redeemCode, err := s.redeemRepo.GetByCode(ctx, invitationCode)
		if err != nil {
			// 日志只记哈希前缀：卡密是可兑现凭据，明文进日志等于换了个库继续泄露。
			logger.LegacyPrintf("service.auth", "[Auth] Invalid invitation code: hash_prefix=%s, error: %v", redeemCodeLogRef(invitationCode), err)
			return "", nil, ErrInvitationCodeInvalid
		}
		// 检查类型和状态
		if redeemCode.Type != RedeemTypeInvitation || !redeemCode.CanUse() {
			logger.LegacyPrintf("service.auth", "[Auth] Invitation code invalid: type=%s, status=%s", redeemCode.Type, redeemCode.Status)
			return "", nil, ErrInvitationCodeInvalid
		}
		invitationRedeemCode = redeemCode
	}

	// 检查是否需要邮件验证（读取分站策略失败时 fail-closed 拒绝注册，避免绕过验证）
	if s.settingService != nil {
		emailVerifyRequired, verifyCheckErr := s.settingService.IsEmailVerifyEnabledChecked(ctx)
		if verifyCheckErr != nil {
			logger.LegacyPrintf("service.auth", "[Auth] Failed to check email verification policy, rejecting registration: %v", verifyCheckErr)
			return "", nil, ErrServiceUnavailable
		}
		if emailVerifyRequired {
			// 如果邮件验证已开启但邮件服务未配置，拒绝注册
			// 这是一个配置错误，不应该允许绕过验证
			if s.emailService == nil {
				logger.LegacyPrintf("service.auth", "%s", "[Auth] Email verification enabled but email service not configured, rejecting registration")
				return "", nil, ErrServiceUnavailable
			}
			if verifyCode == "" {
				return "", nil, ErrEmailVerifyRequired
			}
			// 验证邮箱验证码
			if err := s.emailService.VerifyCode(ctx, email, verifyCode); err != nil {
				return "", nil, fmt.Errorf("verify code: %w", err)
			}
		}
	}

	// 检查邮箱是否已存在（含 +别名 / Gmail 点号变体归一化，防止单个收件箱批量派生注册）
	existsEmail, err := s.existsByEmailOrAlias(ctx, email)
	if err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Database error checking email exists: %v", err)
		return "", nil, ErrServiceUnavailable
	}
	if existsEmail {
		return "", nil, ErrEmailExists
	}
	if err := s.validateRegistrationEmailQuota(ctx, email); err != nil {
		return "", nil, err
	}
	if err := s.validateRegistrationIPLimit(ctx); err != nil {
		return "", nil, err
	}

	// 密码哈希
	hashedPassword, err := s.HashPassword(password)
	if err != nil {
		return "", nil, fmt.Errorf("hash password: %w", err)
	}

	grantPlan := s.resolveSignupGrantPlan(ctx, "email")

	// 新用户默认 RPM（0 = 不限制）。注册时写入，后续作为用户级兜底。
	var defaultRPMLimit int
	if s.settingService != nil {
		defaultRPMLimit = s.settingService.GetDefaultUserRPMLimit(ctx)
	}

	// 创建用户
	user := &User{
		Email:        email,
		PasswordHash: hashedPassword,
		Role:         RoleUser,
		Balance:      grantPlan.Balance,
		Concurrency:  grantPlan.Concurrency,
		RPMLimit:     defaultRPMLimit,
		Status:       StatusActive,
	}
	autoBoundSubsite := s.applySubsiteAttributionForRegistration(ctx, user, affiliateCode)

	if err := s.createUserAndClaimInvitation(ctx, user, invitationRedeemCode); err != nil {
		// 优先检查邮箱冲突错误（竞态条件下可能发生）
		switch {
		case errors.Is(err, ErrEmailExists):
			return "", nil, ErrEmailExists
		case errors.Is(err, ErrEmailSuffixNotAllowed):
			return "", nil, err
		case errors.Is(err, ErrEmailDomainRegistrationLimit):
			return "", nil, ErrEmailDomainRegistrationLimit
		case errors.Is(err, ErrRegistrationIPLimitExceeded):
			return "", nil, ErrRegistrationIPLimitExceeded
		case errors.Is(err, ErrInvitationCodeInvalid):
			return "", nil, ErrInvitationCodeInvalid
		default:
			logger.LegacyPrintf("service.auth", "[Auth] Database error creating user: %v", err)
			return "", nil, ErrServiceUnavailable
		}
	}
	s.postAuthUserBootstrap(ctx, user, "email", true)
	if autoBoundSubsite == nil {
		s.assignSubscriptions(ctx, user.ID, grantPlan.Subscriptions, "auto assigned by signup defaults")
	}
	// snapshot user × platform quota（fail-open）
	_ = s.snapshotPlatformQuotaDefaults(ctx, user.ID, &grantPlan)
	if s.affiliateService != nil {
		if _, err := s.affiliateService.EnsureUserAffiliate(ctx, user.ID); err != nil {
			logger.LegacyPrintf("service.auth", "[Auth] Failed to initialize affiliate profile for user %d: %v", user.ID, err)
		}
	}
	if !s.bindSubsitePostRegistrationWithAutoBound(ctx, user, affiliateCode, autoBoundSubsite) && s.affiliateService != nil {
		if code := strings.TrimSpace(affiliateCode); code != "" {
			if err := s.affiliateService.BindInviterByCode(ctx, user.ID, code); err != nil {
				// 邀请返利码绑定失败不影响注册，只记录日志
				logger.LegacyPrintf("service.auth", "[Auth] Failed to bind affiliate inviter for user %d: %v", user.ID, err)
			}
		}
	}

	// 邀请码占用已由 createUserAndClaimInvitation 在“用户创建 + 邀请码占用”的
	// 同一个数据库事务内原子完成（一次性约束，见函数注释），此处不再单独标记。
	// 应用优惠码（如果提供且功能已启用；活跃分站注册或已归属分站含 auto_bind_subsite 严禁使用主站优惠码）
	if strings.TrimSpace(promoCode) != "" && autoBoundSubsite == nil && !isSignupPromoCodeBlockedForUser(ctx, user) && s.promoService != nil && s.settingService != nil && s.settingService.IsPromoCodeEnabled(ctx) {
		if err := s.promoService.ApplyPromoCode(ctx, user.ID, promoCode); err != nil {
			// 优惠码应用失败不影响注册，只记录日志
			logger.LegacyPrintf("service.auth", "[Auth] Failed to apply promo code for user %d: %v", user.ID, err)
		} else {
			// 重新获取用户信息以获取更新后的余额
			if updatedUser, err := s.userRepo.GetByID(ctx, user.ID); err == nil {
				user = updatedUser
			}
		}
	}

	// 生成token
	token, err := s.GenerateToken(ctx, user)
	if err != nil {
		return "", nil, fmt.Errorf("generate token: %w", err)
	}

	return token, user, nil
}

// SendVerifyCodeResult 发送验证码返回结果
type SendVerifyCodeResult struct {
	Countdown int `json:"countdown"` // 倒计时秒数
}

// SendVerifyCode 发送邮箱验证码（同步方式）
func (s *AuthService) SendVerifyCode(ctx context.Context, email string, locale ...string) error {
	// 检查是否开放注册（默认关闭）
	if s.settingService == nil || !s.settingService.IsRegistrationEnabled(ctx) {
		return ErrRegDisabled
	}

	if isReservedEmail(email) {
		return ErrEmailReserved
	}
	if err := ValidateRegistrationEmailFormat(email); err != nil {
		return err
	}
	// 检查邮箱是否已存在（含 +别名 / Gmail 点号变体归一化，防止单个收件箱批量派生注册）
	existsEmail, err := s.existsByEmailOrAlias(ctx, email)
	if err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Database error checking email exists: %v", err)
		return ErrServiceUnavailable
	}
	if existsEmail {
		// Do not disclose registration state from this unauthenticated endpoint:
		// an attacker could enumerate accounts. Pretend the code was sent and
		// skip the actual mail (the address owner can use login/password reset).
		logger.LegacyPrintf("service.auth", "[Auth] Verification code suppressed for existing email")
		return nil
	}
	if err := s.validateRegistrationEmailQuota(ctx, email); err != nil {
		return err
	}

	// 发送验证码
	if s.emailService == nil {
		return errors.New("email service not configured")
	}

	// 获取网站名称
	siteName := defaultSiteName
	if s.settingService != nil {
		siteName = s.settingService.GetSiteName(ctx)
	}

	return s.emailService.SendVerifyCode(ctx, email, siteName, subemail.FirstEmailLocale(locale))
}

// SendVerifyCodeAsync 异步发送邮箱验证码并返回倒计时
func (s *AuthService) SendVerifyCodeAsync(ctx context.Context, email string, locale ...string) (*SendVerifyCodeResult, error) {
	logger.LegacyPrintf("service.auth", "[Auth] SendVerifyCodeAsync called for email: %s", logredact.MaskEmail(email))

	// 检查是否开放注册（默认关闭）
	if s.settingService == nil || !s.settingService.IsRegistrationEnabled(ctx) {
		logger.LegacyPrintf("service.auth", "%s", "[Auth] Registration is disabled")
		return nil, ErrRegDisabled
	}

	if isReservedEmail(email) {
		return nil, ErrEmailReserved
	}
	if err := ValidateRegistrationEmailFormat(email); err != nil {
		return nil, err
	}
	// Fail fast before per-email checks when email delivery is explicitly
	// unconfigured/disabled for this tenant (tenant-level gate -> zero enumeration).
	if s.emailService != nil && s.emailService.SettingRepo() != nil {
		if _, cfgErr := s.emailService.GetSMTPConfig(ctx); cfgErr != nil {
			if errors.Is(cfgErr, subemail.ErrEmailNotConfigured) {
				return nil, subemail.ErrEmailNotConfigured
			}
			logger.LegacyPrintf("service.auth", "[Auth] Failed to check email delivery configuration: %v", cfgErr)
			return nil, ErrServiceUnavailable
		}
	}
	// 检查邮箱是否已存在（含 +别名 / Gmail 点号变体归一化；在发信前拦截，避免批量脚本消耗发信配额）
	existsEmail, err := s.existsByEmailOrAlias(ctx, email)
	if err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Database error checking email exists: %v", err)
		return nil, ErrServiceUnavailable
	}
	if existsEmail {
		// Same anti-enumeration rule as SendVerifyCode: answer success without
		// sending, so registered and unregistered addresses are indistinguishable.
		logger.LegacyPrintf("service.auth", "[Auth] Verification code suppressed for existing email")
		return &SendVerifyCodeResult{Countdown: 60}, nil
	}
	if err := s.validateRegistrationEmailQuota(ctx, email); err != nil {
		return nil, err
	}

	// 检查邮件队列服务是否配置
	if s.emailQueueService == nil {
		logger.LegacyPrintf("service.auth", "%s", "[Auth] Email queue service not configured")
		return nil, errors.New("email queue service not configured")
	}

	// 获取网站名称
	siteName := defaultSiteName
	if s.settingService != nil {
		siteName = s.settingService.GetSiteName(ctx)
	}

	// 异步发送
	var subsiteID int64
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		subsiteID = tenant.ID
	}
	logger.LegacyPrintf("service.auth", "[Auth] Enqueueing verify code for: %s", logredact.MaskEmail(email))
	if err := s.emailQueueService.EnqueueVerifyCodeWithSubsite(subsiteID, email, siteName, subemail.FirstEmailLocale(locale)); err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to enqueue: %v", err)
		return nil, fmt.Errorf("enqueue verify code: %w", err)
	}

	logger.LegacyPrintf("service.auth", "[Auth] Verify code enqueued successfully for: %s", logredact.MaskEmail(email))
	return &SendVerifyCodeResult{
		Countdown: 60, // 60秒倒计时
	}, nil
}

// VerifyCaptchaForRegister 在注册场景下验证当前启用的验证码。
// 当邮箱验证开启且已提交验证码时，说明验证码发送阶段已完成验证码校验，
// 此处跳过二次校验，避免一次性 token 在注册提交时重复使用导致误报失败。
func (s *AuthService) VerifyCaptchaForRegister(ctx context.Context, proof CaptchaProof, remoteIP, verifyCode string) error {
	if strings.TrimSpace(verifyCode) != "" && s.settingService != nil {
		enabled, err := s.settingService.IsEmailVerifyEnabledChecked(ctx)
		if err != nil {
			logger.LegacyPrintf("service.auth", "[Auth] Failed to check email verification policy for register captcha: %v", err)
			return ErrServiceUnavailable
		}
		if enabled {
			logger.LegacyPrintf("service.auth", "%s", "[Auth] Email verify flow detected, skip duplicate captcha check on register")
			return nil
		}
	}
	return s.VerifyCaptcha(ctx, proof, remoteIP)
}

func (s *AuthService) VerifyCaptcha(ctx context.Context, proof CaptchaProof, remoteIP string) error {
	isSubsite := false
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		isSubsite = true
	}
	required := !isSubsite && s.cfg != nil && s.cfg.Server.Mode == "release" && s.cfg.Turnstile.Required
	if s.settingService == nil {
		if required {
			return captcha.ErrTurnstileNotConfigured
		}
		return nil
	}

	providerConfig, err := s.settingService.GetCaptchaProviderConfig(ctx)
	if err != nil {
		logger.LegacyPrintf("service.auth", "%s", "[Auth] Failed to read captcha provider settings")
		return ErrServiceUnavailable
	}
	turnstileEnabled := providerConfig.TurnstileEnabled
	tencentEnabled := providerConfig.Tencent.Enabled
	aliyunEnabled := providerConfig.Aliyun.Enabled
	if captchaProvidersConflict(turnstileEnabled, tencentEnabled, aliyunEnabled) {
		return ErrCaptchaProviderConflict
	}
	if tencentEnabled {
		if s.tencentCaptchaService == nil {
			return captcha.ErrTencentCaptchaNotConfigured
		}
		return s.tencentCaptchaService.VerifyTicketWithConfig(ctx, providerConfig.Tencent, proof.TencentTicket, proof.TencentRandstr, remoteIP)
	}
	if aliyunEnabled {
		if s.aliyunCaptchaService == nil {
			return captcha.ErrAliyunCaptchaNotConfigured
		}
		return s.aliyunCaptchaService.VerifyParamWithConfig(ctx, providerConfig.Aliyun, proof.TurnstileToken)
	}
	if turnstileEnabled {
		if s.turnstileService == nil || strings.TrimSpace(providerConfig.TurnstileSecretKey) == "" {
			return captcha.ErrTurnstileNotConfigured
		}
		return s.turnstileService.VerifyTokenWithSecret(ctx, providerConfig.TurnstileSecretKey, proof.TurnstileToken, remoteIP)
	}
	if required {
		return captcha.ErrTurnstileNotConfigured
	}
	return nil
}

// captchaProvidersConflict 同一时间仅允许启用一家人机验证服务商
func captchaProvidersConflict(enabled ...bool) bool {
	count := 0
	for _, e := range enabled {
		if e {
			count++
		}
	}
	return count > 1
}

// VerifyActionCaptchaIfEnabled 仅保护动作触发的扩展入口（OAuth 登录启动、passkey 登录），
// 腾讯天御与阿里云验证码启用时拦截；不扩大 Cloudflare Turnstile 的既有覆盖范围。
func (s *AuthService) VerifyActionCaptchaIfEnabled(ctx context.Context, proof CaptchaProof, remoteIP string) error {
	if s == nil || s.settingService == nil {
		return ErrServiceUnavailable
	}

	providerConfig, err := s.settingService.GetCaptchaProviderConfig(ctx)
	if err != nil {
		logger.LegacyPrintf("service.auth", "%s", "[Auth] Failed to read captcha provider settings")
		return ErrServiceUnavailable
	}
	tencentEnabled := providerConfig.Tencent.Enabled
	aliyunEnabled := providerConfig.Aliyun.Enabled
	if !tencentEnabled && !aliyunEnabled {
		return nil
	}
	if captchaProvidersConflict(providerConfig.TurnstileEnabled, tencentEnabled, aliyunEnabled) {
		return ErrCaptchaProviderConflict
	}
	if aliyunEnabled {
		if s.aliyunCaptchaService == nil {
			return captcha.ErrAliyunCaptchaNotConfigured
		}
		return s.aliyunCaptchaService.VerifyParamWithConfig(ctx, providerConfig.Aliyun, proof.TurnstileToken)
	}
	if s.tencentCaptchaService == nil {
		return captcha.ErrTencentCaptchaNotConfigured
	}
	return s.tencentCaptchaService.VerifyTicketWithConfig(
		ctx,
		providerConfig.Tencent,
		proof.TencentTicket,
		proof.TencentRandstr,
		remoteIP,
	)
}

// VerifyTurnstileForRegister 保留旧内部接口，生产 handler 使用 VerifyCaptchaForRegister。
func (s *AuthService) VerifyTurnstileForRegister(ctx context.Context, token, remoteIP, verifyCode string) error {
	return s.VerifyCaptchaForRegister(ctx, CaptchaProof{TurnstileToken: token}, remoteIP, verifyCode)
}

// VerifyTurnstile 保留旧内部接口，生产 handler 使用 VerifyCaptcha。
func (s *AuthService) VerifyTurnstile(ctx context.Context, token string, remoteIP string) error {
	return s.VerifyCaptcha(ctx, CaptchaProof{TurnstileToken: token}, remoteIP)
}

// IsTurnstileEnabled 检查是否启用Turnstile验证
func (s *AuthService) IsTurnstileEnabled(ctx context.Context) bool {
	if s.turnstileService == nil {
		return false
	}
	return s.turnstileService.IsEnabled(ctx)
}

// IsRegistrationEnabled 检查是否开放注册
func (s *AuthService) IsRegistrationEnabled(ctx context.Context) bool {
	if s.settingService == nil {
		return false // 安全默认：settingService 未配置时关闭注册
	}
	return s.settingService.IsRegistrationEnabled(ctx)
}

// IsEmailVerifyEnabled 检查是否开启邮件验证
func (s *AuthService) IsEmailVerifyEnabled(ctx context.Context) bool {
	if s.settingService == nil {
		return false
	}
	return s.settingService.IsEmailVerifyEnabled(ctx)
}

// passwordHashCost 是 HashPassword 与登录防枚举占位哈希共用的 bcrypt cost。
// 二者必须一致，否则「账号不存在」与「密码错误」的响应耗时会重新拉开差距。
const passwordHashCost = bcrypt.DefaultCost

// loginTimingFallbackHash 仅在进程内生成占位哈希失败时兜底（cost 与
// passwordHashCost 一致，由单测校验）。它不属于任何账号，比对结果总被丢弃。
const loginTimingFallbackHash = "$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"

var (
	loginTimingDummyHashOnce  sync.Once
	loginTimingDummyHashValue []byte
)

// loginTimingDummyHash 返回进程级占位 bcrypt 哈希：首次调用时用随机口令按
// passwordHashCost 生成一次并缓存，之后每次请求只做比对、绝不重新生成。
func loginTimingDummyHash() []byte {
	loginTimingDummyHashOnce.Do(func() {
		loginTimingDummyHashValue = []byte(loginTimingFallbackHash)
		secret := make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return
		}
		hashed, err := bcrypt.GenerateFromPassword(secret, passwordHashCost)
		if err != nil {
			return
		}
		loginTimingDummyHashValue = hashed
	})
	return loginTimingDummyHashValue
}

// Login 用户登录，返回JWT token
func (s *AuthService) Login(ctx context.Context, email, password string) (string, *User, error) {
	// 查找用户
	user, err := s.userRepo.GetByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			// 防时序枚举：账号不存在时也执行一次与真实校验等成本的 bcrypt，
			// 响应时间不随账号是否存在变化（登录响应体已统一，见 handler.Login）。
			s.EqualizePasswordTiming(password)
			return "", nil, ErrInvalidCredentials
		}
		// 记录数据库错误但不暴露给用户
		logger.LegacyPrintf("service.auth", "[Auth] Database error during login: %v", err)
		return "", nil, ErrServiceUnavailable
	}

	// 验证密码
	if !s.checkPasswordWithTimingEqualization(password, user.PasswordHash) {
		return "", nil, ErrInvalidCredentials
	}

	// 检查用户状态
	if !user.IsActive() {
		return "", nil, ErrUserNotActive
	}

	// 生成JWT token
	token, err := s.GenerateToken(ctx, user)
	if err != nil {
		return "", nil, fmt.Errorf("generate token: %w", err)
	}

	return token, user, nil
}

// canBypassRegistrationDisabledForOAuth 在钉钉企业模式（internal_only）且
// dingtalk_connect_bypass_registration=true 时，允许跳过全局 registration_enabled 检查。
func (s *AuthService) canBypassRegistrationDisabledForOAuth(ctx context.Context, signupSource string) bool {
	if signupSource != "dingtalk" {
		return false
	}
	cfg, err := s.settingService.GetDingTalkConnectOAuthConfig(ctx)
	if err != nil || !cfg.Enabled || !cfg.BypassRegistration {
		return false
	}
	return cfg.CorpRestrictionPolicy == "internal_only"
}

// LoginOrRegisterOAuthWithTokenPair 用于第三方 OAuth/SSO 登录，返回完整的 TokenPair。
// invitationCode 仅在邀请码注册模式下新用户注册时使用；已有账号登录时忽略。
// affiliateCode 用于邀请返利绑定，仅在新用户注册时使用。
// signupSource 标识来源渠道（"dingtalk"/"linuxdo"/"wechat"/"oidc" 等），仅用于豁免检查。
func (s *AuthService) LoginOrRegisterOAuthWithTokenPair(ctx context.Context, email, username, invitationCode, affiliateCode, signupSource string) (*TokenPair, *User, error) {
	tokenPair, user, _, err := s.loginOrRegisterOAuthWithTokenPair(ctx, email, username, invitationCode, affiliateCode, "", signupSource)
	return tokenPair, user, err
}

// LoginOrRegisterOAuthWithTokenPairAndPromoCode behaves like
// LoginOrRegisterOAuthWithTokenPair and applies promoCode only when a new user
// is created.
func (s *AuthService) LoginOrRegisterOAuthWithTokenPairAndPromoCode(ctx context.Context, email, username, invitationCode, affiliateCode, promoCode, signupSource string) (*TokenPair, *User, error) {
	tokenPair, user, _, err := s.loginOrRegisterOAuthWithTokenPair(ctx, email, username, invitationCode, affiliateCode, promoCode, signupSource)
	return tokenPair, user, err
}

// LoginOrRegisterOAuthWithTokenPairAndPromoCodeWithCreated behaves like
// LoginOrRegisterOAuthWithTokenPairAndPromoCode and additionally reports whether
// this call created the returned user record (false when an existing user was
// matched or recovered after a concurrent create conflict).
func (s *AuthService) LoginOrRegisterOAuthWithTokenPairAndPromoCodeWithCreated(ctx context.Context, email, username, invitationCode, affiliateCode, promoCode, signupSource string) (*TokenPair, *User, bool, error) {
	return s.loginOrRegisterOAuthWithTokenPair(ctx, email, username, invitationCode, affiliateCode, promoCode, signupSource)
}

func (s *AuthService) loginOrRegisterOAuthWithTokenPair(ctx context.Context, email, username, invitationCode, affiliateCode, promoCode, signupSource string) (*TokenPair, *User, bool, error) {
	// 检查 refreshTokenCache 是否可用
	if s.refreshTokenCache == nil {
		return nil, nil, false, errors.New("refresh token cache not configured")
	}

	email = strings.TrimSpace(email)
	if email == "" || len(email) > 255 {
		return nil, nil, false, infraerrors.BadRequest("INVALID_EMAIL", "invalid email")
	}
	if _, err := mail.ParseAddress(email); err != nil {
		return nil, nil, false, infraerrors.BadRequest("INVALID_EMAIL", "invalid email")
	}

	// 第三方显示名先过滤再截断：用户名会进入管理面、邮件与通知，禁止携带标记字符。
	username = SanitizeUsername(username)

	user, err := s.userRepo.GetByEmail(ctx, email)
	created := false
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			// OAuth 首次登录视为注册
			if s.settingService == nil || (!s.settingService.IsRegistrationEnabled(ctx) && !s.canBypassRegistrationDisabledForOAuth(ctx, signupSource)) {
				return nil, nil, false, ErrRegDisabled
			}

			// 第三方直登注册同样必须遵守注册邮箱策略：精确黑名单（含收件箱别名归一）、
			// 别名去重/禁止、邮箱域名白名单与域名限量。此前这条路径只检查注册总开关，
			// 导致 LinuxDo/钉钉/OIDC 等渠道可以绕过邮箱黑名单/域名额度批量建号。
			// 合成邮箱是内部占位（渠道没返回真实邮箱时使用），不参与真实邮箱策略。
			if !isReservedEmail(email) {
				if err := s.validateRegistrationEmailQuota(ctx, email); err != nil {
					return nil, nil, false, err
				}
			}
			if err := s.validateRegistrationIPLimit(ctx); err != nil {
				return nil, nil, false, err
			}

			// 检查是否需要邀请码
			var invitationRedeemCode *RedeemCode
			if s.settingService != nil && s.settingService.IsInvitationCodeEnabled(ctx) {
				if invitationCode == "" {
					return nil, nil, false, ErrOAuthInvitationRequired
				}
				redeemCode, err := s.redeemRepo.GetByCode(ctx, invitationCode)
				if err != nil {
					return nil, nil, false, ErrInvitationCodeInvalid
				}
				if redeemCode.Type != RedeemTypeInvitation || !redeemCode.CanUse() {
					return nil, nil, false, ErrInvitationCodeInvalid
				}
				invitationRedeemCode = redeemCode
			}

			randomPassword, err := randomHexString(32)
			if err != nil {
				logger.LegacyPrintf("service.auth", "[Auth] Failed to generate random password for oauth signup: %v", err)
				return nil, nil, false, ErrServiceUnavailable
			}
			hashedPassword, err := s.HashPassword(randomPassword)
			if err != nil {
				return nil, nil, false, fmt.Errorf("hash password: %w", err)
			}

			// 优先用 caller 显式传入的 signupSource（如 "dingtalk" / "linuxdo" / "oidc" / "wechat"），
			// 否则才按邮箱后缀推断——避免有真实邮箱的 OAuth 用户被推断为 "email" 渠道，导致渠道授权错读。
			if strings.TrimSpace(signupSource) == "" {
				signupSource = inferLegacySignupSource(email)
			}
			grantPlan := s.resolveSignupGrantPlan(ctx, signupSource)
			var defaultRPMLimit int
			if s.settingService != nil {
				defaultRPMLimit = s.settingService.GetDefaultUserRPMLimit(ctx)
			}

			newUser := &User{
				Email:        email,
				Username:     username,
				PasswordHash: hashedPassword,
				Role:         RoleUser,
				Balance:      grantPlan.Balance,
				Concurrency:  grantPlan.Concurrency,
				RPMLimit:     defaultRPMLimit,
				Status:       StatusActive,
				SignupSource: signupSource,
			}
			autoBoundSubsite := s.applySubsiteAttributionForRegistration(ctx, newUser, affiliateCode)

			if s.entClient != nil && invitationRedeemCode != nil {
				tx, err := s.entClient.Tx(ctx)
				if err != nil {
					logger.LegacyPrintf("service.auth", "[Auth] Failed to begin transaction for oauth registration: %v", err)
					return nil, nil, false, ErrServiceUnavailable
				}
				defer func() { _ = tx.Rollback() }()
				txCtx := dbent.NewTxContext(ctx, tx)

				if err := s.createOAuthRegisteredUser(txCtx, newUser); err != nil {
					switch {
					case errors.Is(err, ErrEmailExists):
						user, err = s.userRepo.GetByEmail(ctx, email)
						if err != nil {
							logger.LegacyPrintf("service.auth", "[Auth] Database error getting user after conflict: %v", err)
							return nil, nil, false, ErrServiceUnavailable
						}
					case errors.Is(err, ErrRegistrationIPLimitExceeded):
						return nil, nil, false, ErrRegistrationIPLimitExceeded
					case errors.Is(err, ErrEmailDomainRegistrationLimit):
						return nil, nil, false, ErrEmailDomainRegistrationLimit
					case errors.Is(err, ErrEmailSuffixNotAllowed):
						return nil, nil, false, err
					default:
						logger.LegacyPrintf("service.auth", "[Auth] Database error creating oauth user: %v", err)
						return nil, nil, false, ErrServiceUnavailable
					}
				} else {
					if err := s.redeemRepo.Use(txCtx, invitationRedeemCode.ID, newUser.ID); err != nil {
						return nil, nil, false, ErrInvitationCodeInvalid
					}
					if err := tx.Commit(); err != nil {
						logger.LegacyPrintf("service.auth", "[Auth] Failed to commit oauth registration transaction: %v", err)
						return nil, nil, false, ErrServiceUnavailable
					}
					user = newUser
					created = true
					s.postAuthUserBootstrap(ctx, user, signupSource, false)
					if autoBoundSubsite == nil {
						s.assignSubscriptions(ctx, user.ID, grantPlan.Subscriptions, "auto assigned by signup defaults")
					}
					// snapshot user × platform quota（fail-open）
					_ = s.snapshotPlatformQuotaDefaults(ctx, user.ID, &grantPlan)
					s.bindOAuthAffiliate(ctx, user, affiliateCode, autoBoundSubsite)
				}
			} else {
				if err := s.createOAuthRegisteredUser(ctx, newUser); err != nil {
					switch {
					case errors.Is(err, ErrEmailExists):
						user, err = s.userRepo.GetByEmail(ctx, email)
						if err != nil {
							logger.LegacyPrintf("service.auth", "[Auth] Database error getting user after conflict: %v", err)
							return nil, nil, false, ErrServiceUnavailable
						}
					case errors.Is(err, ErrRegistrationIPLimitExceeded):
						return nil, nil, false, ErrRegistrationIPLimitExceeded
					case errors.Is(err, ErrEmailDomainRegistrationLimit):
						return nil, nil, false, ErrEmailDomainRegistrationLimit
					case errors.Is(err, ErrEmailSuffixNotAllowed):
						return nil, nil, false, err
					default:
						logger.LegacyPrintf("service.auth", "[Auth] Database error creating oauth user: %v", err)
						return nil, nil, false, ErrServiceUnavailable
					}
				} else {
					user = newUser
					created = true
					s.postAuthUserBootstrap(ctx, user, signupSource, false)
					if autoBoundSubsite == nil {
						s.assignSubscriptions(ctx, user.ID, grantPlan.Subscriptions, "auto assigned by signup defaults")
					}
					// snapshot user × platform quota（fail-open）
					_ = s.snapshotPlatformQuotaDefaults(ctx, user.ID, &grantPlan)
					s.bindOAuthAffiliate(ctx, user, affiliateCode, autoBoundSubsite)
					if invitationRedeemCode != nil {
						if err := s.redeemRepo.Use(ctx, invitationRedeemCode.ID, user.ID); err != nil {
							return nil, nil, false, ErrInvitationCodeInvalid
						}
					}
				}
			}
		} else {
			logger.LegacyPrintf("service.auth", "[Auth] Database error during oauth login: %v", err)
			return nil, nil, false, ErrServiceUnavailable
		}
	}

	if !user.IsActive() {
		return nil, nil, false, ErrUserNotActive
	}

	// 已有账号启用了任一登录 2FA 因子（TOTP / Passkey / 两者）时，严禁直接签发令牌或修改用户名，
	// 必须返回 ErrLoginTOTPRequired 交由上层进入 2FA 挑战流程。
	if !created {
		factors, factorErr := s.loginRequiredFactors(ctx, user)
		if factorErr != nil {
			return nil, nil, false, factorErr
		}
		if len(factors) > 0 {
			return nil, user, false, ErrLoginTOTPRequired
		}
	}

	if user.Username == "" && username != "" {
		user.Username = username
		if err := s.userRepo.Update(ctx, user, UserUpdateFields{Username: true}); err != nil {
			logger.LegacyPrintf("service.auth", "[Auth] Failed to update username after oauth login: %v", err)
		}
	}
	if created {
		user = s.applyOAuthSignupPromoCode(ctx, user, promoCode)
	}
	tokenPair, err := s.GenerateTokenPair(ctx, user, "")
	if err != nil {
		return nil, nil, false, fmt.Errorf("generate token pair: %w", err)
	}
	return tokenPair, user, created, nil
}

// isSignupPromoCodeBlockedForUser reports whether main-site signup promo codes must
// be blocked for this registration: either the request is in an active subsite context
// or the user is already bound to a subsite (including main-host auto_bind_subsite).
func isSignupPromoCodeBlockedForUser(ctx context.Context, user *User) bool {
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		return true
	}
	if user != nil && user.SubsiteID != nil {
		return true
	}
	return false
}

func (s *AuthService) ApplyOAuthSignupPromoCode(ctx context.Context, userID int64, promoCode string) {
	promoCode = strings.TrimSpace(promoCode)
	if s == nil || userID <= 0 || promoCode == "" || s.userRepo == nil || s.promoService == nil || s.settingService == nil || !s.settingService.IsPromoCodeEnabled(ctx) {
		return
	}
	if isSignupPromoCodeBlockedForUser(ctx, nil) {
		return
	}
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil || user == nil {
		logger.LegacyPrintf("service.auth", "[Auth] Skip oauth signup promo code for user %d: failed to inspect user subsite attribution: %v", userID, err)
		return
	}
	s.applyOAuthSignupPromoCode(ctx, user, promoCode)
}

func (s *AuthService) applyOAuthSignupPromoCode(ctx context.Context, user *User, promoCode string) *User {
	promoCode = strings.TrimSpace(promoCode)
	if user == nil || user.ID <= 0 || promoCode == "" || isSignupPromoCodeBlockedForUser(ctx, user) || s.promoService == nil || s.settingService == nil || !s.settingService.IsPromoCodeEnabled(ctx) {
		return user
	}
	if err := s.promoService.ApplyPromoCode(ctx, user.ID, promoCode); err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to apply promo code for oauth user %d: %v", user.ID, err)
		return user
	}
	if updatedUser, err := s.userRepo.GetByID(ctx, user.ID); err == nil {
		return updatedUser
	}
	return user
}

func (s *AuthService) assignSubscriptions(ctx context.Context, userID int64, items []DefaultSubscriptionSetting, notes string) {
	if s.settingService == nil || s.defaultSubAssigner == nil || userID <= 0 {
		return
	}
	for _, item := range items {
		if _, _, err := s.defaultSubAssigner.AssignOrExtendSubscription(ctx, &AssignSubscriptionInput{
			UserID:       userID,
			GroupID:      item.GroupID,
			ValidityDays: item.ValidityDays,
			Notes:        notes,
		}); err != nil {
			logger.LegacyPrintf("service.auth", "[Auth] Failed to assign default subscription: user_id=%d group_id=%d err=%v", userID, item.GroupID, err)
		}
	}
}

func (s *AuthService) resolveSignupGrantPlan(ctx context.Context, signupSource string) signupGrantPlan {
	plan := signupGrantPlan{}
	if s != nil && s.cfg != nil {
		plan.Balance = s.cfg.Default.UserBalance
		plan.Concurrency = NormalizeUserConcurrency(s.cfg.Default.UserConcurrency)
	}
	if s == nil || s.settingService == nil {
		return plan
	}

	plan.Balance = s.settingService.GetDefaultBalance(ctx)
	plan.Concurrency = s.settingService.GetDefaultConcurrency(ctx)
	plan.Subscriptions = s.settingService.GetDefaultSubscriptions(ctx)

	// ============ 全局 quota 装载（必须在 ResolveAuthSourceGrantSettings 之前） ============
	// 无论 auth source 是否 enabled，全局层都要先装载，确保 !enabled 早退路径也携带全局 quota。
	if quotas, err := s.settingService.GetDefaultPlatformQuotas(ctx); err == nil {
		plan.PlatformQuotas = quotas
	} else {
		logger.LegacyPrintf("service.auth", "[Auth] Warning: load default platform quotas failed: %v (fail-open)", err)
	}
	// ============================================================================================

	resolved, enabled, err := s.settingService.ResolveAuthSourceGrantSettings(ctx, signupSource, false)
	if err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to load auth source signup defaults for %s: %v", signupSource, err)
		return plan
	}
	if !enabled {
		return plan // plan.PlatformQuotas 已含全局层
	}

	plan.Balance = resolved.Balance
	plan.Concurrency = resolved.Concurrency
	plan.Subscriptions = resolved.Subscriptions

	// ============ auth source quota merge（仅在 enabled 分支内） ============
	asQuotas := s.settingService.GetAuthSourcePlatformQuotas(ctx, signupSource)
	if plan.PlatformQuotas != nil {
		for platform, patch := range asQuotas {
			if dst := plan.PlatformQuotas[platform]; dst != nil {
				mergePlatformQuotaDefaults(dst, patch)
			}
		}
	}
	// ==============================================================================

	return plan
}

func authSourceSignupSettings(defaults *AuthSourceDefaultSettings, signupSource string) (ProviderDefaultGrantSettings, bool) {
	if defaults == nil {
		return ProviderDefaultGrantSettings{}, false
	}

	switch strings.ToLower(strings.TrimSpace(signupSource)) {
	case "email":
		return defaults.Email, true
	case "linuxdo":
		return defaults.LinuxDo, true
	case "oidc":
		return defaults.OIDC, true
	case "wechat":
		return defaults.WeChat, true
	case "github":
		return defaults.GitHub, true
	case "google":
		return defaults.Google, true
	case "dingtalk":
		return defaults.DingTalk, true
	default:
		return ProviderDefaultGrantSettings{}, false
	}
}

// bindOAuthAffiliate initializes the affiliate profile and binds subsite attribution /
// inviter for an OAuth-registered user. Failures are logged but never block registration.
func (s *AuthService) bindOAuthAffiliate(ctx context.Context, user *User, affiliateCode string, autoBoundSubsite *Subsite) {
	if user == nil || user.ID <= 0 {
		return
	}
	if s.affiliateService != nil {
		if _, err := s.affiliateService.EnsureUserAffiliate(ctx, user.ID); err != nil {
			logger.LegacyPrintf("service.auth", "[Auth] Failed to initialize affiliate profile for user %d: %v", user.ID, err)
		}
	}
	if s.bindSubsitePostRegistrationWithAutoBound(ctx, user, affiliateCode, autoBoundSubsite) {
		return
	}
	if s.affiliateService == nil {
		return
	}
	if code := strings.TrimSpace(affiliateCode); code != "" {
		if err := s.affiliateService.BindInviterByCode(ctx, user.ID, code); err != nil {
			logger.LegacyPrintf("service.auth", "[Auth] Failed to bind affiliate inviter for user %d: %v", user.ID, err)
		}
	}
}

func (s *AuthService) postAuthUserBootstrap(ctx context.Context, user *User, signupSource string, touchLogin bool) {
	if user == nil || user.ID <= 0 {
		return
	}

	if strings.TrimSpace(signupSource) == "" {
		signupSource = "email"
	}
	s.updateUserSignupSource(ctx, user.ID, signupSource)

	if touchLogin {
		s.touchUserLogin(ctx, user.ID)
	}
}

func (s *AuthService) updateUserSignupSource(ctx context.Context, userID int64, signupSource string) {
	if s == nil || s.entClient == nil || userID <= 0 {
		return
	}
	if strings.TrimSpace(signupSource) == "" {
		return
	}
	if err := UpdateUserSignupSourceSQL(ctx, s.entClient, userID, signupSource); err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to update signup source: user_id=%d source=%s err=%v", userID, signupSource, err)
	}
}

func (s *AuthService) touchUserLogin(ctx context.Context, userID int64) {
	if s == nil || s.entClient == nil || userID <= 0 {
		return
	}
	now := time.Now().UTC()
	if err := TouchUserLoginSQL(ctx, s.entClient, userID, now); err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to touch login timestamps: user_id=%d err=%v", userID, err)
	}
}

func (s *AuthService) backfillEmailIdentityOnSuccessfulLogin(ctx context.Context, user *User) {
	if s == nil || user == nil || user.ID <= 0 {
		return
	}
	identity, created := s.ensureEmailAuthIdentity(ctx, user, "auth_service_login_backfill")
	if s.shouldApplyEmailFirstBindDefaults(ctx, user.ID, identity, created) {
		if err := s.ApplyProviderDefaultSettingsOnFirstBind(ctx, user.ID, "email"); err != nil {
			logger.LegacyPrintf("service.auth", "[Auth] Failed to apply email first bind defaults: user_id=%d err=%v", user.ID, err)
		}
	}
}

func (s *AuthService) shouldApplyEmailFirstBindDefaults(
	ctx context.Context,
	userID int64,
	identity *AuthIdentity,
	created bool,
) bool {
	// ensureEmailAuthIdentity 在没有 ent client / 保留邮箱时返回 (nil,false)；
	// 这里必须先挡住 nil，否则成功登录的回填路径会空指针。
	if identity == nil {
		return false
	}
	source := emailAuthIdentitySource(identity.Metadata)
	if source == "auth_service_login_backfill" {
		return false
	}
	if created {
		return true
	}
	if s == nil || s.entClient == nil || userID <= 0 || identity == nil || identity.UserID != userID {
		return false
	}
	if source != "auth_service_dual_write" {
		return false
	}

	hasGrant, err := s.hasProviderGrantRecord(ctx, userID, "email", "first_bind")
	if err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to inspect email first bind grant state: user_id=%d err=%v", userID, err)
		return false
	}
	return !hasGrant
}

func emailAuthIdentitySource(metadata map[string]any) string {
	if len(metadata) == 0 {
		return ""
	}
	raw, ok := metadata["source"]
	if !ok {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(raw))
}

func (s *AuthService) hasProviderGrantRecord(
	ctx context.Context,
	userID int64,
	providerType string,
	grantReason string,
) (bool, error) {
	if s == nil || s.entClient == nil || userID <= 0 {
		return false, nil
	}

	rows, err := s.entClient.QueryContext(
		ctx,
		`SELECT 1 FROM user_provider_default_grants WHERE user_id = $1 AND provider_type = $2 AND grant_reason = $3 LIMIT 1`,
		userID,
		strings.TrimSpace(providerType),
		strings.TrimSpace(grantReason),
	)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	return rows.Next(), rows.Err()
}

func (s *AuthService) ensureEmailAuthIdentity(ctx context.Context, user *User, source string) (*AuthIdentity, bool) {
	if s == nil || s.entClient == nil || user == nil || user.ID <= 0 {
		return nil, false
	}

	email := strings.ToLower(strings.TrimSpace(user.Email))
	if email == "" || isReservedEmail(email) {
		return nil, false
	}
	if strings.TrimSpace(source) == "" {
		source = "auth_service_dual_write"
	}

	client := s.entClient
	if tx := dbent.TxFromContext(ctx); tx != nil {
		client = tx.Client()
	}

	identity, created, err := ensureEmailAuthIdentityWithClient(ctx, client, user.ID, email, source)
	if err != nil {
		if errors.Is(err, ErrEmailExists) {
			logger.LegacyPrintf("service.auth", "[Auth] Email auth identity ownership mismatch: user_id=%d email=%s", user.ID, MaskEmail(email))
		} else {
			logger.LegacyPrintf("service.auth", "[Auth] Failed to ensure email auth identity: user_id=%d email=%s err=%v", user.ID, MaskEmail(email), err)
		}
		return nil, false
	}
	return identity, created
}

func inferLegacySignupSource(email string) string {
	normalized := strings.ToLower(strings.TrimSpace(email))
	switch {
	case strings.HasSuffix(normalized, DingTalkConnectSyntheticEmailDomain):
		return "dingtalk"
	case strings.HasSuffix(normalized, LinuxDoConnectSyntheticEmailDomain):
		return "linuxdo"
	case strings.HasSuffix(normalized, OIDCConnectSyntheticEmailDomain):
		return "oidc"
	case strings.HasSuffix(normalized, WeChatConnectSyntheticEmailDomain):
		return "wechat"
	default:
		return "email"
	}
}

// validateRegistrationEmailPolicy 校验邮箱能否用于新建账号或绑定为账号邮箱：精确黑名单与域名白名单。
func (s *AuthService) validateRegistrationEmailPolicy(ctx context.Context, email string) error {
	if s.settingService == nil {
		return nil
	}
	if s.settingService.IsRegistrationEmailBlacklisted(ctx, email) {
		return ErrEmailBlocked
	}
	return s.validateRegistrationEmailSuffixPolicy(ctx, email)
}

// validateRegistrationEmailSuffixPolicy 只校验域名白名单。
func (s *AuthService) validateRegistrationEmailSuffixPolicy(ctx context.Context, email string) error {
	if s.settingService == nil {
		return nil
	}
	whitelist := s.settingService.GetRegistrationEmailSuffixWhitelist(ctx)
	if !IsRegistrationEmailSuffixAllowed(email, whitelist) {
		return buildEmailSuffixNotAllowedError(whitelist)
	}
	return nil
}

// validateRegistrationEmailQuota 精确黑名单命中直接拒绝；保留白名单为空时的全放行行为；
// 配置白名单后，非白名单域名默认直接拒绝（严格白名单模式）；仅当域名限量注册开关开启
// 且当前租户有效开启了注册邮箱验证时，非白名单域名才允许每域名最多注册一个账户
// （关闭邮箱验证时跳过限量豁免，严格执行白名单，防止随机未验证域名绕过注册）。
func (s *AuthService) validateRegistrationEmailQuota(ctx context.Context, email string) error {
	if err := s.validateRegistrationEmailAlias(ctx, email); err != nil {
		return err
	}
	if s.settingService == nil {
		return nil
	}
	if s.settingService.IsRegistrationEmailBlacklisted(ctx, email) {
		return ErrEmailBlocked
	}
	whitelist := s.settingService.GetRegistrationEmailSuffixWhitelist(ctx)
	if !IsRegistrationEmailSuffixLimited(email, whitelist) {
		return nil
	}
	if !s.settingService.IsRegistrationEmailDomainQuotaEnabled(ctx) {
		return buildEmailSuffixNotAllowedError(whitelist)
	}
	emailVerifyEnabled, verifyErr := s.settingService.IsEmailVerifyEnabledChecked(ctx)
	if verifyErr != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to check email verification policy for domain quota: %v", verifyErr)
		return ErrServiceUnavailable
	}
	if !emailVerifyEnabled {
		return buildEmailSuffixNotAllowedError(whitelist)
	}

	domain := RegistrationEmailDomain(email)
	if domain == "" {
		return buildEmailSuffixNotAllowedError(whitelist)
	}
	quotaRepo, ok := s.userRepo.(RegistrationEmailDomainRepository)
	if !ok {
		// 生产装配必须提供原子仓储能力；没有数据库的 unit 测试桩保留旧路径，
		// 避免无关测试被注册专用依赖干扰。
		if s.entClient != nil {
			return ErrServiceUnavailable
		}
		return nil
	}
	count, err := quotaRepo.CountUsersByEmailDomain(ctx, domain)
	if err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to count registration email domain %s: %v", domain, err)
		return ErrServiceUnavailable
	}
	if count > 0 {
		return ErrEmailDomainRegistrationLimit
	}
	return nil
}

// createOAuthRegisteredUser 创建第三方登录/注册产生的新账号。
// 真实邮箱必须走与邮箱注册相同的原子守卫（别名去重 + 域名限量 + 同 IP 限制），
// 渠道合成邮箱是内部占位，不参与真实邮箱策略，但仍受同 IP 注册数量限制约束。
func (s *AuthService) createOAuthRegisteredUser(ctx context.Context, user *User) error {
	if user == nil {
		return ErrServiceUnavailable
	}
	applySubsiteAttributionOnNewUser(ctx, user)
	if isReservedEmail(user.Email) {
		return s.createUserWithRegistrationGuards(ctx, user, false, "")
	}
	return s.createUserWithRegistrationEmailGuard(ctx, user)
}

func (s *AuthService) createUserWithRegistrationEmailGuard(ctx context.Context, user *User) error {
	if s == nil || s.userRepo == nil {
		return ErrServiceUnavailable
	}
	applySubsiteAttributionOnNewUser(ctx, user)
	whitelist := []string{}
	if s.settingService != nil {
		whitelist = s.settingService.GetRegistrationEmailSuffixWhitelist(ctx)
	}
	domain := RegistrationEmailDomain(user.Email)
	if !IsRegistrationEmailSuffixLimited(user.Email, whitelist) {
		return s.createUserWithRegistrationGuards(ctx, user, true, "")
	}
	// 开关关闭或邮箱验证关闭时非白名单域名在校验阶段已被拒绝；此处兜底防御设置竞态变更。
	if s.settingService == nil || !s.settingService.IsRegistrationEmailDomainQuotaEnabled(ctx) {
		return buildEmailSuffixNotAllowedError(whitelist)
	}
	emailVerifyEnabled, verifyErr := s.settingService.IsEmailVerifyEnabledChecked(ctx)
	if verifyErr != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to check email verification policy during user creation: %v", verifyErr)
		return ErrServiceUnavailable
	}
	if !emailVerifyEnabled {
		return buildEmailSuffixNotAllowedError(whitelist)
	}
	if domain == "" {
		return buildEmailSuffixNotAllowedError(whitelist)
	}
	return s.createUserWithRegistrationGuards(ctx, user, true, domain)
}

func (s *AuthService) createUserWithRegistrationGuards(ctx context.Context, user *User, guardEmailAlias bool, domain string) error {
	if s == nil || s.userRepo == nil {
		return ErrServiceUnavailable
	}
	ipGuard, err := s.resolveRegistrationIPGuard(ctx)
	if err != nil {
		return err
	}
	if ipGuard != nil {
		ipRepo, ok := s.userRepo.(RegistrationIPRepository)
		if ok {
			return ipRepo.CreateWithRegistrationGuards(ctx, user, RegistrationGuardOptions{
				GuardEmailAlias: guardEmailAlias,
				DomainLimit:     domain,
				IPLimit:         ipGuard,
			})
		}
		if s.entClient != nil {
			return ErrServiceUnavailable
		}
	}
	if domain != "" {
		quotaRepo, ok := s.userRepo.(RegistrationEmailDomainRepository)
		if !ok {
			if s.entClient != nil {
				return ErrServiceUnavailable
			}
			return s.userRepo.CreateWithEmailAliasGuard(ctx, user)
		}
		return quotaRepo.CreateWithEmailAliasGuardAndDomainLimit(ctx, user, domain)
	}
	if guardEmailAlias {
		return s.userRepo.CreateWithEmailAliasGuard(ctx, user)
	}
	return s.userRepo.Create(ctx, user)
}

// createUserAndClaimInvitation 原子化完成“用户创建 + 邀请码占用”。
//
// 背景：邀请码属于一次性凭证，必须保证“一个邀请码最多注册一个账号”。旧实现先检查
// CanUse()、再创建用户、最后才 redeemRepo.Use()（且失败仅记日志），检查与消耗分离且
// 不在同一事务，并发注册可在同一邀请码上同时通过检查并各自创建账号（TOCTOU 竞态）。
//
// 本实现把两者放入同一个数据库事务：
//   - 占用走 redeemRepo.Use 的条件更新（WHERE status='unused'，乐观锁）；
//   - 并发下只有一个事务能占用成功，其余事务回滚——既不产生多余账号，也不让码被烧掉；
//   - 事务回滚同时撤销用户创建，避免“账号已建、码被占用”的中间态。
//
// 无邀请码时保持原单次创建路径（不开事务）；entClient 缺失的异常配置下退化为顺序执行，
// 并发正确性仍由 Use 的条件更新兜底（可能产生孤儿用户，但不会放行第二个注册）。
func (s *AuthService) createUserAndClaimInvitation(ctx context.Context, user *User, invitation *RedeemCode) error {
	commitUser := func(execCtx context.Context) error {
		if err := s.createUserWithRegistrationEmailGuard(execCtx, user); err != nil {
			return err
		}
		if invitation == nil {
			return nil
		}
		// createUserWithRegistrationEmailGuard 会回填 user.ID（applyUserEntityToService），
		// 直接以其原子占用邀请码；占用失败即整体回滚（含用户创建，见 user_repo.create
		// 对外部事务的复用）。
		if err := s.redeemRepo.Use(execCtx, invitation.ID, user.ID); err != nil {
			// 并发下唯一的合法失败路径：另一个注册已占用该码
			logger.LegacyPrintf("service.auth",
				"[Auth] Rejected registration: invitation code %s already claimed (user_id=%d err=%v)",
				invitation.Code, user.ID, err)
			return ErrInvitationCodeInvalid
		}
		return nil
	}

	if invitation == nil {
		return commitUser(ctx)
	}
	if s.entClient == nil {
		return commitUser(ctx)
	}

	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to start registration transaction: %v", err)
		return ErrServiceUnavailable
	}
	defer func() { _ = tx.Rollback() }()
	execCtx := dbent.NewTxContext(ctx, tx)
	if err := commitUser(execCtx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to commit registration transaction: %v", err)
		return ErrServiceUnavailable
	}
	return nil
}

func buildEmailSuffixNotAllowedError(whitelist []string) error {
	if len(whitelist) == 0 {
		return ErrEmailSuffixNotAllowed
	}

	allowed := strings.Join(whitelist, ", ")
	return infraerrors.BadRequest(
		"EMAIL_SUFFIX_NOT_ALLOWED",
		fmt.Sprintf("email suffix is not allowed, allowed suffixes: %s", allowed),
	).WithMetadata(map[string]string{
		"allowed_suffixes":     strings.Join(whitelist, ","),
		"allowed_suffix_count": strconv.Itoa(len(whitelist)),
	})
}

const (
	DefaultJWTIssuer   = "sub2api"
	DefaultJWTAudience = "sub2api-api"
)

func (s *AuthService) jwtIssuer() string {
	if s != nil && s.cfg != nil {
		if iss := strings.TrimSpace(s.cfg.JWT.Issuer); iss != "" {
			return iss
		}
	}
	return DefaultJWTIssuer
}

func (s *AuthService) jwtAudience() string {
	if s != nil && s.cfg != nil {
		if aud := strings.TrimSpace(s.cfg.JWT.Audience); aud != "" {
			return aud
		}
	}
	return DefaultJWTAudience
}

func (s *AuthService) jwtRequireIssAud() bool {
	return s != nil && s.cfg != nil && s.cfg.JWT.RequireIssAud
}

// validateTokenIssAud enforces zero-logout phased iss/aud validation:
//   - Any non-empty iss/aud that does not match expected values is rejected immediately.
//   - Empty iss/aud (legacy pre-v2.4.45 tokens) is accepted while RequireIssAud is false,
//     and rejected once JWT_REQUIRE_ISS_AUD=true is enabled.
func (s *AuthService) validateTokenIssAud(claims *JWTClaims) bool {
	if claims == nil {
		return false
	}
	expectedIssuer := s.jwtIssuer()
	expectedAudience := s.jwtAudience()
	strict := s.jwtRequireIssAud()

	if claims.Issuer != "" {
		if claims.Issuer != expectedIssuer {
			return false
		}
	} else if strict {
		return false
	}

	if len(claims.Audience) > 0 {
		if !slices.Contains(claims.Audience, expectedAudience) {
			return false
		}
	} else if strict {
		return false
	}
	return true
}

// ValidateToken 验证JWT token并返回用户声明
func (s *AuthService) ValidateToken(tokenString string) (*JWTClaims, error) {
	// 先做长度校验，尽早拒绝异常超长 token，降低 DoS 风险。
	if len(tokenString) > maxTokenLength {
		return nil, ErrTokenTooLarge
	}

	// 使用解析器并限制可接受的签名算法，防止算法混淆。
	parser := jwt.NewParser(jwt.WithValidMethods([]string{
		jwt.SigningMethodHS256.Name,
		jwt.SigningMethodHS384.Name,
		jwt.SigningMethodHS512.Name,
	}))

	// 保留默认 claims 校验（exp/nbf），避免放行过期或未生效的 token。
	token, err := parser.ParseWithClaims(tokenString, &JWTClaims{}, func(token *jwt.Token) (any, error) {
		// 验证签名方法
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
		}
		return []byte(s.cfg.JWT.Secret), nil
	})

	if err != nil {
		if errors.Is(err, jwt.ErrTokenExpired) {
			// token 过期但仍返回 claims（用于 RefreshToken 等场景）
			// jwt-go 在解析时即使遇到过期错误，token.Claims 仍会被填充
			if claims, ok := token.Claims.(*JWTClaims); ok {
				if !s.validateTokenIssAud(claims) {
					return nil, ErrInvalidToken
				}
				return claims, ErrTokenExpired
			}
			return nil, ErrTokenExpired
		}
		return nil, ErrInvalidToken
	}

	if claims, ok := token.Claims.(*JWTClaims); ok && token.Valid {
		if !s.validateTokenIssAud(claims) {
			return nil, ErrInvalidToken
		}
		return claims, nil
	}

	return nil, ErrInvalidToken
}

func randomHexString(byteLength int) (string, error) {
	if byteLength <= 0 {
		byteLength = 16
	}
	buf := make([]byte, byteLength)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func isReservedEmail(email string) bool {
	normalized := strings.ToLower(strings.TrimSpace(email))
	return strings.HasSuffix(normalized, LinuxDoConnectSyntheticEmailDomain) ||
		strings.HasSuffix(normalized, OIDCConnectSyntheticEmailDomain) ||
		strings.HasSuffix(normalized, WeChatConnectSyntheticEmailDomain) ||
		strings.HasSuffix(normalized, DingTalkConnectSyntheticEmailDomain)
}

// IsSyntheticConnectEmail 报告邮箱是否为第三方 OAuth/SSO 登录时内部生成的
// 占位地址（@*-connect.invalid）。这类地址没有真实收件箱，不能用于登录或
// 密码找回，因此后台在判断「改邮箱是否等于转移账号控制权」时需要区分。
func IsSyntheticConnectEmail(email string) bool {
	return isReservedEmail(email)
}

// sessionBindingHash 按 security.session_binding_mode 计算当前请求的会话指纹哈希。
// mode=off 时返回空串（完全不绑定）；其余模式把 IP/UA 绑定写入 access/refresh token，
// 由中间件与 refresh 路径校验。配置缺失时按 strict 处理（兼容旧部署与测试）。
func (s *AuthService) sessionBindingHash(ctx context.Context) string {
	if s == nil || s.cfg == nil || s.cfg.SessionBindingDisabled() {
		return ""
	}
	return SessionBindingFromContext(ctx).HashForMode(s.cfg.Security.SessionBindingMode)
}

// sessionBindingForIssue 返回签发令牌时写入的会话指纹：旧算法的哈希 + 粗粒度指纹
// （两者都为空 = 不绑定）。哈希保持旧算法，新旧版本混跑时旧实例仍能正确比对。
func (s *AuthService) sessionBindingForIssue(ctx context.Context) (hash, coarse string) {
	hash = s.sessionBindingHash(ctx)
	if hash == "" {
		return "", ""
	}
	return hash, SessionBindingFromContext(ctx).CoarseFingerprint()
}

// GenerateToken 生成JWT access token
// 使用新的access_token_expire_minutes配置项（默认60分钟），显式配置为0时回退到expire_hour。
// 会话指纹（IP/UA）从 ctx 中提取（由 HTTP 入口中间件注入），缺失时生成不带绑定的 token。
func (s *AuthService) GenerateToken(ctx context.Context, user *User) (string, error) {
	sessionID, err := randomHexString(8)
	if err != nil {
		return "", fmt.Errorf("generate session id: %w", err)
	}
	bindingHash, bindingCoarse := s.sessionBindingForIssue(ctx)
	return s.generateAccessToken(user, sessionID, bindingHash, bindingCoarse)
}

// sessionBindingVersion 是当前签发 token 时写入的会话指纹版本。
// 老 token 没有该字段（版本 0），中间件据此跳过校验以平滑升级。
const sessionBindingVersion = 1

// generateAccessToken 生成带会话 ID 与绑定指纹的 access token：bindingHash 是旧算法的指纹哈希
// （bnd claim，新旧版本混跑时旧实例仍能比对），bindingCoarse 是粗粒度指纹（bcs claim，可为空）。
func (s *AuthService) generateAccessToken(user *User, sessionID, bindingHash, bindingCoarse string) (string, error) {
	now := time.Now()
	var expiresAt time.Time
	if s.cfg.JWT.AccessTokenExpireMinutes > 0 {
		expiresAt = now.Add(time.Duration(s.cfg.JWT.AccessTokenExpireMinutes) * time.Minute)
	} else {
		// 向后兼容：使用旧的expire_hour配置
		expiresAt = now.Add(time.Duration(s.cfg.JWT.ExpireHour) * time.Hour)
	}

	claims := &JWTClaims{
		UserID:        user.ID,
		Email:         user.Email,
		Role:          user.Role,
		TokenVersion:  resolvedTokenVersion(user),
		SessionID:     sessionID,
		BindingHash:   bindingHash,
		BindingCoarse: bindingCoarse,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    s.jwtIssuer(),
			Audience:  jwt.ClaimStrings{s.jwtAudience()},
			ExpiresAt: jwt.NewNumericDate(expiresAt),
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
		},
	}
	if bindingHash != "" {
		claims.BindingVersion = sessionBindingVersion
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	tokenString, err := token.SignedString([]byte(s.cfg.JWT.Secret))
	if err != nil {
		return "", fmt.Errorf("sign token: %w", err)
	}

	return tokenString, nil
}

// GetAccessTokenExpiresIn 返回Access Token的有效期（秒）
// 用于前端设置刷新定时器
func (s *AuthService) GetAccessTokenExpiresIn() int {
	if s.cfg.JWT.AccessTokenExpireMinutes > 0 {
		return s.cfg.JWT.AccessTokenExpireMinutes * 60
	}
	return s.cfg.JWT.ExpireHour * 3600
}

// HashPassword 使用bcrypt加密密码
func (s *AuthService) HashPassword(password string) (string, error) {
	hashedBytes, err := bcrypt.GenerateFromPassword([]byte(password), passwordHashCost)
	if err != nil {
		return "", err
	}
	return string(hashedBytes), nil
}

// CheckPassword 验证密码是否匹配
func (s *AuthService) CheckPassword(password, hashedPassword string) bool {
	err := bcrypt.CompareHashAndPassword([]byte(hashedPassword), []byte(password))
	return err == nil
}

// checkPasswordWithTimingEqualization 校验密码；失败时若库里哈希缺失/损坏（bcrypt
// 会立即返回）或 cost 低于现行值（比对明显更快），补一次等成本比对，避免据此
// 区分账号是否存在。
func (s *AuthService) checkPasswordWithTimingEqualization(password, hashedPassword string) bool {
	if s.CheckPassword(password, hashedPassword) {
		return true
	}
	if cost, costErr := bcrypt.Cost([]byte(hashedPassword)); costErr != nil || cost < passwordHashCost {
		s.EqualizePasswordTiming(password)
	}
	return false
}

// EqualizePasswordTiming 执行一次等成本的 bcrypt 比对，用于「账号不存在」分支
// 抹平响应时间差。结果固定为 false，不参与任何判断。
func (s *AuthService) EqualizePasswordTiming(password string) {
	if s != nil && s.passwordTimingEqualizer != nil {
		s.passwordTimingEqualizer(password)
		return
	}
	_ = bcrypt.CompareHashAndPassword(loginTimingDummyHash(), []byte(password))
}

// IsPasswordResetEnabled 检查是否启用密码重置功能
func (s *AuthService) IsPasswordResetEnabled(ctx context.Context) bool {
	if s.settingService == nil {
		return false
	}
	return s.settingService.IsPasswordResetEnabled(ctx)
}

// preparePasswordResetWithSubsite validates the password reset request and returns necessary data
// Returns (siteName, resetURL, subsiteTenant, shouldProceed)
// shouldProceed is false when we should silently return success (to prevent enumeration)
func (s *AuthService) preparePasswordResetWithSubsite(ctx context.Context, email, frontendBaseURL string) (string, string, *SubsiteTenant, bool) {
	// Check if user exists (but don't reveal this to the caller)
	user, err := s.userRepo.GetByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			// Security: Log but don't reveal that user doesn't exist
			logger.LegacyPrintf("service.auth", "[Auth] Password reset requested for non-existent email: %s", logredact.MaskEmail(email))
			return "", "", nil, false
		}
		logger.LegacyPrintf("service.auth", "[Auth] Database error checking email for password reset: %v", err)
		return "", "", nil, false
	}

	// Check if user is active
	if !user.IsActive() {
		logger.LegacyPrintf("service.auth", "[Auth] Password reset requested for inactive user: %s", email)
		return "", "", nil, false
	}

	// Get site name and reset URL base; ONLY resolve the user's own active subsite
	// brand/origin for non-admin subsite-attributed users. Never trust an unrelated
	// incoming request tenant context so main-site users and admins cannot receive a
	// reset link or branding from another tenant's domain. Active subsite users NEVER
	// fall back to main-site branding or main-site reset URLs; suspended/closed
	// subsites fall back to the main platform so stranded users can still recover.
	if user.SubsiteID != nil && *user.SubsiteID > 0 && !user.IsAdmin() {
		var subsiteTenant *SubsiteTenant
		if s.subsiteService != nil {
			if tenant, ok := s.subsiteService.GetActiveTenantByID(ctx, *user.SubsiteID); ok && tenant != nil && tenant.IsActive() {
				subsiteTenant = tenant
			}
		} else if reqTenant, ok := SubsiteTenantFromContext(ctx); ok && reqTenant != nil && reqTenant.IsActive() && reqTenant.ID == *user.SubsiteID {
			subsiteTenant = reqTenant
		}
		if subsiteTenant != nil {
			effectiveDomain := strings.TrimSpace(subsiteTenant.Domain)
			// If the request arrived on another verified active domain belonging to this same subsite,
			// preserve that domain for the reset link so users stay on the domain they visited.
			if reqTenant, ok := SubsiteTenantFromContext(ctx); ok && reqTenant != nil && reqTenant.IsActive() && reqTenant.ID == subsiteTenant.ID {
				if reqDom := strings.TrimSpace(reqTenant.Domain); reqDom != "" {
					effectiveDomain = reqDom
					tenantCopy := *subsiteTenant
					tenantCopy.Domain = reqDom
					subsiteTenant = &tenantCopy
				}
			}
			siteName := subsiteTenant.DisplayName()
			if siteName == "" {
				siteName = defaultSiteName
			}
			var resetURL string
			if effectiveDomain != "" {
				resetURL = fmt.Sprintf("https://%s/reset-password", effectiveDomain)
			} else {
				// Active subsite has no custom domain configured yet: fall back to the
				// main frontendBaseURL so users are never stranded, while keeping the
				// subsite's brand name and subsite email delivery context.
				effectiveBaseURL := strings.TrimSuffix(strings.TrimSpace(frontendBaseURL), "/")
				if effectiveBaseURL == "" {
					logger.LegacyPrintf("service.auth", "[Auth] Password reset suppressed for subsite user %d: active subsite %d has no active domain or fallback URL", user.ID, subsiteTenant.ID)
					return "", "", nil, false
				}
				resetURL = fmt.Sprintf("%s/reset-password", effectiveBaseURL)
			}
			return siteName, resetURL, subsiteTenant, true
		}
	}

	siteName := defaultSiteName
	if s.settingService != nil {
		siteName = s.settingService.GetSiteName(WithoutSubsiteTenant(ctx))
	}
	effectiveBaseURL := strings.TrimSuffix(strings.TrimSpace(frontendBaseURL), "/")
	if effectiveBaseURL == "" {
		return "", "", nil, false
	}

	// Build reset URL base
	resetURL := fmt.Sprintf("%s/reset-password", effectiveBaseURL)

	return siteName, resetURL, nil, true
}

// RequestPasswordResetAsync 异步请求密码重置（队列发送）
// Security: Returns the same response regardless of whether the email exists (prevent user enumeration)
func (s *AuthService) RequestPasswordResetAsync(ctx context.Context, email, frontendBaseURL string, locale ...string) error {
	if !s.IsPasswordResetEnabled(ctx) {
		return infraerrors.Forbidden("PASSWORD_RESET_DISABLED", "password reset is not enabled")
	}
	if s.emailQueueService == nil {
		return ErrServiceUnavailable
	}

	siteName, resetURL, subsiteTenant, shouldProceed := s.preparePasswordResetWithSubsite(ctx, email, frontendBaseURL)
	if !shouldProceed {
		return nil // Silent success to prevent enumeration
	}

	var subsiteID int64
	if subsiteTenant != nil {
		subsiteID = subsiteTenant.ID
	}

	if err := s.emailQueueService.EnqueuePasswordResetWithSubsite(subsiteID, email, siteName, resetURL, subemail.FirstEmailLocale(locale)); err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to enqueue password reset email for %s: %v", email, err)
		return nil // Silent success to prevent enumeration
	}

	logger.LegacyPrintf("service.auth", "[Auth] Password reset email enqueued for: %s", logredact.MaskEmail(email))
	return nil
}

// ResetPassword 重置密码
// Security: Increments TokenVersion to invalidate all existing JWT tokens
func (s *AuthService) ResetPassword(ctx context.Context, email, token, newPassword string) error {
	_, err := s.ResetPasswordForUser(ctx, email, token, newPassword)
	return err
}

// ResetPasswordForUser 重置密码并返回被重置的用户 ID，供调用方继续清理 2FA 登录凭证等关联会话态。
func (s *AuthService) ResetPasswordForUser(ctx context.Context, email, token, newPassword string) (int64, error) {
	if s.emailService == nil {
		return 0, ErrServiceUnavailable
	}

	// Validate password bounds BEFORE consuming the one-time token so an invalid
	// password (>72 bytes for bcrypt or <8 chars) never burns the user's link.
	if len([]rune(newPassword)) < 8 {
		return 0, infraerrors.BadRequest("PASSWORD_TOO_SHORT", "password must be at least 8 characters")
	}
	if len(newPassword) > 72 {
		return 0, infraerrors.BadRequest("PASSWORD_TOO_LONG", "password must not exceed 72 bytes")
	}

	allowRegular := s.IsPasswordResetEnabled(ctx)

	// Non-consuming token precheck BEFORE account lookup so unauthenticated callers
	// with an arbitrary token cannot distinguish inactive accounts (USER_NOT_ACTIVE)
	// from nonexistent emails (INVALID_RESET_TOKEN), while valid tokens remain unburned
	// if downstream validation fails.
	if err := s.emailService.VerifyPasswordResetTokenWithPolicy(ctx, email, token, allowRegular); err != nil {
		return 0, err
	}

	// Load and validate target account & tenant isolation BEFORE consuming the
	// one-time token so cross-tenant hosts or accounts promoted to admin after
	// link issuance cannot bypass policy or burn another tenant's token.
	user, err := s.userRepo.GetByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			if !allowRegular {
				return 0, subemail.ErrPasswordResetDisabled
			}
			return 0, subemail.ErrInvalidResetToken
		}
		logger.LegacyPrintf("service.auth", "[Auth] Database error getting user for password reset: %v", err)
		return 0, ErrServiceUnavailable
	}
	if !user.IsActive() {
		if !allowRegular {
			return 0, subemail.ErrPasswordResetDisabled
		}
		return 0, ErrUserNotActive
	}
	if reqTenant, ok := SubsiteTenantFromContext(ctx); ok && reqTenant != nil && reqTenant.IsActive() {
		if user.SubsiteID == nil || *user.SubsiteID != reqTenant.ID || user.IsAdmin() {
			if !allowRegular {
				return 0, subemail.ErrPasswordResetDisabled
			}
			return 0, subemail.ErrInvalidResetToken
		}
	}
	if !allowRegular && user.IsAdmin() {
		return 0, subemail.ErrPasswordResetDisabled
	}

	// Hash new password BEFORE consuming the token so bcrypt errors cannot burn it.
	hashedPassword, err := s.HashPassword(newPassword)
	if err != nil {
		return 0, fmt.Errorf("hash password: %w", err)
	}

	// Atomically verify and consume the reset token (one-time use). When public
	// self-service password reset is disabled (allowRegular=false), ONLY
	// admin/subsite-issued one-time tokens (AdminIssued=true) with an exact token
	// match are accepted; missing, non-admin, and mismatched tokens all return
	// ErrPasswordResetDisabled to prevent unauthenticated enumeration.
	if err := s.emailService.ConsumePasswordResetTokenWithPolicy(ctx, email, token, allowRegular); err != nil {
		return 0, err
	}

	// Update password and increment TokenVersion
	user.PasswordHash = hashedPassword
	user.TokenVersion++ // Invalidate all existing tokens

	// TokenVersion 无对应数据库列（见 resolvedTokenVersion：由 email+password_hash 指纹推导），
	// 写回 password_hash 本身即可让旧 token 失效。
	if err := s.userRepo.Update(ctx, user, UserUpdateFields{PasswordHash: true}); err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Database error updating password for user %d: %v", user.ID, err)
		return 0, ErrServiceUnavailable
	}

	// Bound post-commit revocations to a non-cancellable context so immediate
	// client disconnect cannot skip uak_ or Redis session revocation.
	revokeCtx, cancelRevoke := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelRevoke()

	// 忘记密码重置属于账号找回/应急恢复场景：先于 Redis 会话撤销同步吊销个人接口密钥（uak_），
	// 防止 Redis 故障或遗留 uak_ 继续持有访问权限。
	s.RevokePersonalAPIKeyQuietly(revokeCtx, user.ID, "password reset")

	// Revoke all refresh tokens & access tokens issued before now.
	if err := s.RevokeAllUserTokens(revokeCtx, user.ID); err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to revoke sessions for user %d: %v", user.ID, err)
		// Don't return error - password was already changed successfully
	}
	// 密码重置成功后解除该邮箱的登录失败锁定，避免找回密码后仍被锁在外面。
	_ = s.ClearLoginLockout(revokeCtx, email)
	if user.Email != "" && !strings.EqualFold(user.Email, email) {
		_ = s.ClearLoginLockout(revokeCtx, user.Email)
	}

	logger.LegacyPrintf("service.auth", "[Auth] Password reset successful for user: %s", email)
	return user.ID, nil
}

// ==================== Refresh Token Methods ====================

// TokenPair 包含Access Token和Refresh Token
type TokenPair struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"` // Access Token有效期（秒）
}

// TokenPairWithUser extends TokenPair with user role for backend mode checks
type TokenPairWithUser struct {
	TokenPair
	UserRole string
	// UserID 是刷新所属的用户（审计用）。
	UserID int64
	// BindingRebound 表示这次刷新发生了指纹不一致、但只是 IP 变了所以放行并重绑；
	// BindingFrom / BindingTo 是前后两端的粗粒度标签（如 chrome/windows/ipv4），不含 IP 与完整 UA。
	BindingRebound bool
	BindingFrom    string
	BindingTo      string
	// AuditRebind 表示这次重绑该写一条审计行：同一用户 + 会话家族每个窗口只放行一条（限频），
	// 超出的不写审计、只在 refresh_binding_rebind_audit_suppressed 里计数。
	AuditRebind bool
}

// RefreshGuard 在刷新确认令牌与用户都有效之后、签发新令牌和消费旧令牌之前被调用；
// 返回 error 就拒绝这次刷新，令牌原样保留（没有被消费，也没有签发任何东西）。
type RefreshGuard func(user *User) error

// GenerateTokenPair 生成Access Token和Refresh Token对（新会话）。
// familyID: 可选的Token家族ID，用于Token轮转时保持家族关系
func (s *AuthService) GenerateTokenPair(ctx context.Context, user *User, familyID string) (*TokenPair, error) {
	return s.GenerateTokenPairForSession(ctx, user, familyID, time.Time{})
}

// GenerateTokenPairForSession 生成Access Token和Refresh Token对，并显式指定
// 该登录会话的首次签发时间（sessionStartedAt）。轮换 refresh token 时必须
// 传入原会话的 SessionStart，使会话绝对寿命上限（jwt.session_max_lifetime_days）
// 不会被滑动续期绕过；传零值表示这是一次全新的登录。
func (s *AuthService) GenerateTokenPairForSession(ctx context.Context, user *User, familyID string, sessionStartedAt time.Time) (*TokenPair, error) {
	if err := EnsureSubsiteAllowsUser(ctx, user); err != nil {
		return nil, err
	}
	// 检查 refreshTokenCache 是否可用
	if s.refreshTokenCache == nil {
		return nil, ErrRefreshTokenCacheNotConfigured
	}

	// 提前确定家族ID：作为 access token 的会话ID（sid），保证同一会话的
	// access/refresh token 可以互相关联（单会话撤销、step-up 授权绑定）。
	if familyID == "" {
		familyBytes := make([]byte, 16)
		if _, err := rand.Read(familyBytes); err != nil {
			return nil, fmt.Errorf("generate family id: %w", err)
		}
		familyID = hex.EncodeToString(familyBytes)
	}

	// 生成Access Token（携带会话ID与绑定指纹）
	bindingHash, bindingCoarse := s.sessionBindingForIssue(ctx)
	accessToken, err := s.generateAccessToken(user, familyID, bindingHash, bindingCoarse)
	if err != nil {
		return nil, fmt.Errorf("generate access token: %w", err)
	}

	// 生成Refresh Token
	refreshToken, err := s.generateRefreshToken(ctx, user, familyID, sessionStartedAt)
	if err != nil {
		return nil, fmt.Errorf("generate refresh token: %w", err)
	}

	return &TokenPair{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		ExpiresIn:    s.GetAccessTokenExpiresIn(),
	}, nil
}

// refreshTokenSlidingTTL 返回每枚 refresh token 的滑动有效期（jwt.refresh_token_expire_days）。
// 配置校验保证生产环境 > 0；这里对 0 做防御性回退（默认值），避免测试或未走完整配置
// 校验的调用方生成 0 TTL 的令牌。
func (s *AuthService) refreshTokenSlidingTTL() time.Duration {
	days := config.DefaultRefreshTokenExpireDays
	if s != nil && s.cfg != nil && s.cfg.JWT.RefreshTokenExpireDays > 0 {
		days = s.cfg.JWT.RefreshTokenExpireDays
	}
	return time.Duration(days) * 24 * time.Hour
}

// sessionMaxLifetime 返回登录会话从首次登录起的绝对寿命上限（jwt.session_max_lifetime_days）。
// 轮换只延长单枚令牌的有效期，不延长这个上限。上限不会小于一枚令牌的滑动有效期
// （配置校验保证；这里对手写 Config 再兜一层，避免令牌一发出就超过会话上限）。
func (s *AuthService) sessionMaxLifetime() time.Duration {
	days := config.DefaultSessionMaxLifetimeDays
	if s != nil && s.cfg != nil && s.cfg.JWT.SessionMaxLifetimeDays > 0 {
		days = s.cfg.JWT.SessionMaxLifetimeDays
	}
	maxLifetime := time.Duration(days) * 24 * time.Hour
	if sliding := s.refreshTokenSlidingTTL(); maxLifetime < sliding {
		maxLifetime = sliding
	}
	return maxLifetime
}

// refreshTokenReuseLeeway 返回已消费 refresh token 的重试宽限；0 表示关闭（旧行为：任何重放都撤销）。
func (s *AuthService) refreshTokenReuseLeeway() time.Duration {
	if s == nil || s.cfg == nil || s.cfg.JWT.RefreshTokenReuseLeewaySeconds <= 0 {
		return 0
	}
	return time.Duration(s.cfg.JWT.RefreshTokenReuseLeewaySeconds) * time.Second
}

// generateRefreshToken 生成并存储Refresh Token。
// 有效期是滑动的：ExpiresAt = min(现在 + jwt.refresh_token_expire_days,
// 会话起点 + jwt.session_max_lifetime_days)——每次轮换从「现在」重新计时，但绝不超过会话的
// 绝对上限。sessionStartedAt 是会话首次签发时间，零值表示新会话，以当前时刻为起点。
func (s *AuthService) generateRefreshToken(ctx context.Context, user *User, familyID string, sessionStartedAt time.Time) (string, error) {
	// 生成随机Token
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return "", fmt.Errorf("generate random bytes: %w", err)
	}
	rawToken := refreshTokenPrefix + hex.EncodeToString(tokenBytes)

	// 计算Token哈希（存储哈希而非原始Token）
	tokenHash := hashToken(rawToken)

	// 如果没有提供familyID，生成新的
	if familyID == "" {
		familyBytes := make([]byte, 16)
		if _, err := rand.Read(familyBytes); err != nil {
			return "", fmt.Errorf("generate family id: %w", err)
		}
		familyID = hex.EncodeToString(familyBytes)
	}

	now := time.Now()
	if sessionStartedAt.IsZero() {
		sessionStartedAt = now
	}
	sessionDeadline := sessionStartedAt.Add(s.sessionMaxLifetime())
	if !now.Before(sessionDeadline) {
		return "", ErrRefreshTokenSessionExpired
	}
	slidingTTL := s.refreshTokenSlidingTTL()
	expiresAt := now.Add(slidingTTL)
	if expiresAt.After(sessionDeadline) {
		expiresAt = sessionDeadline
	}
	ttl := time.Until(expiresAt)

	bindingHash, bindingCoarse := s.sessionBindingForIssue(ctx)
	data := &RefreshTokenData{
		UserID:           user.ID,
		TokenVersion:     resolvedTokenVersion(user),
		FamilyID:         familyID,
		BindingHash:      bindingHash,
		BindingCoarse:    bindingCoarse,
		SessionStartedAt: sessionStartedAt,
		CreatedAt:        now,
		ExpiresAt:        expiresAt,
	}

	// 存储Token数据
	if err := s.refreshTokenCache.StoreRefreshToken(ctx, tokenHash, data, ttl); err != nil {
		return "", fmt.Errorf("store refresh token: %w", err)
	}

	// 令牌已经存好：登记进用户/家族集合是「能被撤销」的前提，必须做完——所以用脱离请求取消的 ctx
	// （客户端在这一刻断开不能让令牌留在集合之外，那样「撤销全部会话」就够不着它）。
	regCtx, cancelReg := detachedFinalizeContext(ctx)
	defer cancelReg()

	// 两个集合（用户/家族）的 TTL 取一枚令牌的完整滑动有效期，而不是这枚令牌的剩余寿命：
	// 令牌的剩余寿命可能因为接近会话上限而很短，集合若跟着缩短，就会在同一用户/家族里
	// 另一枚更长寿的令牌过期之前先消失，让「撤销全部会话 / 撤销整个家族」漏掉那枚令牌。
	// 每次写入都会把集合 TTL 重置为完整的滑动有效期，所以集合总是比它包含的任何令牌活得久。
	// 添加到用户Token集合
	if err := s.refreshTokenCache.AddToUserTokenSet(regCtx, user.ID, tokenHash, slidingTTL); err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to add token to user set: %v", err)
		// 不影响主流程
	}

	// 添加到家族Token集合
	if err := s.refreshTokenCache.AddToFamilyTokenSet(regCtx, familyID, tokenHash, slidingTTL); err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to add token to family set: %v", err)
		// 不影响主流程
	}

	return rawToken, nil
}

// refreshFinalizeTimeout 是「已经决定要发新令牌」之后各收尾阶段（存令牌、登记集合、标记已消费、
// 占宽限名额、补偿）的超时。这些步骤必须做完才能保证一致：做一半会留下撤销不到的令牌，
// 或让旧令牌继续有效，所以它们不跟随请求的取消，只受这个超时约束。
const refreshFinalizeTimeout = 2 * time.Second

// detachedFinalizeContext 返回脱离请求取消、带 refreshFinalizeTimeout 超时的 ctx（保留 ctx 里的值，如会话指纹）。
func detachedFinalizeContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), refreshFinalizeTimeout)
}

// RefreshTokenPair 使用Refresh Token刷新Token对。
//
// Token轮转：每次刷新都会签发新的 Refresh Token，旧 Token 被标记为"已消费"（留一条墓碑）。
// 顺序是「先发后消费」：先创建并存好新令牌，再原子地把旧令牌标记为已消费——新令牌存不进去时旧令牌
// 保持可用，客户端可以安全重试；撤销落在两步之间时（登出/撤销全部），标记会失败，刚发的新令牌随即被丢弃，
// 已撤销的会话不会被写回墓碑复活。
//
// 已消费的旧 Token 再次出现时：
//   - 消费之后 jwt.refresh_token_reuse_leeway_seconds 以内、由「消费它的那个客户端」出示、
//     且重发名额（原子计数，最多 3 个）未用完：视为响应丢失（弱网/超时）后的合法重试，不撤销会话，
//     再签发一对新令牌（同一家族、同一会话起点；第一次轮换签发的新令牌仍然有效）。
//     「本人」= 浏览器家族、系统家族、IP 家族、网段（v4 /24、v6 /64）与消费者的指纹全部相同，只忽略 UA 版本号；
//   - 其余情况——窗口外、指纹不一致（别的客户端、别的网段、别的 IP 家族）、名额用完、缓存没有原子存储——
//     一律视为重放，撤销整个 token family。宽限路径里指纹不一致不 rebind、不重发。
//
// 会话绑定的 rebind 只对「首次出示的当前令牌」放行，且只放行「浏览器家族 + 系统家族没变、只是 IP 变了」；
// 家族变了仍撤销。绑定是漂移检测器，不是防盗屏障。
//
// 会话有两个寿命：每枚令牌滑动 jwt.refresh_token_expire_days（每次轮换重新计时），以及会话
// 从首次登录起的绝对上限 jwt.session_max_lifetime_days（轮换不延长）。
func (s *AuthService) RefreshTokenPair(ctx context.Context, refreshToken string) (*TokenPairWithUser, error) {
	return s.RefreshTokenPairGuarded(ctx, refreshToken, nil)
}

// RefreshTokenPairGuarded 同 RefreshTokenPair，另带一个可选的 guard（见 RefreshGuard）：
// 比如后端模式只允许管理员——放在消费令牌之前拦，被拒的用户令牌不会被白白消费。
func (s *AuthService) RefreshTokenPairGuarded(ctx context.Context, refreshToken string, guard RefreshGuard) (*TokenPairWithUser, error) {
	stats := s.authStats()

	// 检查 refreshTokenCache 是否可用
	if s.refreshTokenCache == nil {
		stats.inc(statRefreshInvalid)
		return nil, ErrRefreshTokenInvalid
	}

	// 验证Token格式
	if !strings.HasPrefix(refreshToken, refreshTokenPrefix) {
		stats.inc(statRefreshInvalid)
		return nil, ErrRefreshTokenInvalid
	}

	tokenHash := hashToken(refreshToken)

	// 获取Token数据
	data, err := s.refreshTokenCache.GetRefreshToken(ctx, tokenHash)
	if err != nil {
		if errors.Is(err, ErrRefreshTokenNotFound) {
			// Token不存在：已过期、所属会话已被撤销，或是超过重放窗口的旧令牌
			stats.inc(statRefreshInvalid)
			return nil, ErrRefreshTokenInvalid
		}
		stats.inc(statRefreshUnavailable)
		if !isContextDone(err) {
			s.warnEvent("refresh_unavailable", "refresh token lookup failed", "error", err)
		}
		return nil, ErrServiceUnavailable
	}

	now := time.Now()
	leewayRetry := false
	if data.Consumed {
		// 已消费的令牌再次出现：只有宽限内、由消费它的那个客户端再次出示才算合法重试，
		// 其余一律是重放（窗口外 / 别的客户端 / 名额用完 / 没有原子存储）：撤销整个 token family，
		// 这样即使攻击者先用了被盗 Token，合法会话也会随之失效，而不是让两边长期并行持有会话。
		if reason := s.leewayReplayReason(ctx, data, now); reason != "" {
			return nil, s.revokeAsReplay(ctx, data, reason)
		}
		leewayRetry = true
	}

	// 检查Token是否过期
	if now.After(data.ExpiresAt) {
		// 删除过期Token
		_ = s.refreshTokenCache.DeleteRefreshToken(ctx, tokenHash)
		stats.inc(statRefreshExpired)
		return nil, ErrRefreshTokenExpired
	}

	// 会话绝对寿命上限：轮换不能把会话无限续期。首次签发时间（旧数据回退到
	// CreatedAt）+ jwt.session_max_lifetime_days 到期后必须重新登录。
	if now.After(data.SessionStart().Add(s.sessionMaxLifetime())) {
		s.revokeFamily(ctx, data.FamilyID)
		stats.inc(statRefreshSessionExpired)
		s.warnEvent("refresh_session_expired", "refresh session reached its absolute lifetime", "user_id", data.UserID)
		return nil, ErrRefreshTokenSessionExpired
	}

	// 获取用户信息
	user, err := s.userRepo.GetByID(ctx, data.UserID)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			// 用户已删除，撤销整个Token家族
			s.revokeFamily(ctx, data.FamilyID)
			stats.inc(statRefreshInvalid)
			return nil, ErrRefreshTokenInvalid
		}
		stats.inc(statRefreshUnavailable)
		if !isContextDone(err) {
			s.warnEvent("refresh_unavailable", "load user for token refresh failed", "user_id", data.UserID, "error", err)
		}
		return nil, ErrServiceUnavailable
	}

	// 检查用户状态
	if !user.IsActive() {
		// 用户被禁用，撤销整个Token家族
		s.revokeFamily(ctx, data.FamilyID)
		stats.inc(statRefreshRejected)
		return nil, ErrUserNotActive
	}

	// 检查TokenVersion（密码更改后所有Token失效）
	if data.TokenVersion != resolvedTokenVersion(user) {
		// TokenVersion不匹配，撤销整个Token家族
		s.revokeFamily(ctx, data.FamilyID)
		stats.inc(statRefreshRejected)
		return nil, ErrTokenRevoked
	}

	// 调用方的准入检查（如后端模式只允许管理员）：在签发/消费任何东西之前拦，被拒的令牌原样保留。
	if guard != nil {
		if err := guard(user); err != nil {
			stats.inc(statRefreshRejected)
			return nil, err
		}
	}

	// 会话绑定检查（只对「首次出示的当前令牌」；宽限重试已在上面按「消费者的指纹」比过）：
	// 指纹不一致时的处置由 security.session_binding_on_mismatch 决定——
	//   - revoke：撤销整个会话家族（升级前的旧行为）；
	//   - rebind（默认）：只放行「浏览器家族 + 系统家族没变、只是 IP 变了」，下面签发的新令牌带当前指纹
	//     （即「重绑」），并留一条限频 WARN（粗粒度标签，不含 IP/完整 UA）；家族变了（换了浏览器/系统，
	//     或是别的程序拿着令牌）仍然撤销。
	// refresh 路径始终校验绑定（不再受后台 session_binding_enabled 开关控制），
	// 只有 security.session_binding_mode=off 才整体关闭；mode=loose（默认）只比较粗粒度指纹。
	rebind, ipFamilySwitch := false, false
	if !leewayRetry {
		mismatch, switched := s.refreshBindingState(ctx, data)
		ipFamilySwitch = switched
		if mismatch {
			if reason := s.rebindRefusal(ctx, data); reason != "" {
				s.revokeFamily(ctx, data.FamilyID)
				stats.inc(statRefreshBindingRevoke)
				s.warnEvent("refresh_binding_revoke", "session binding mismatch on refresh: session family revoked",
					"user_id", data.UserID, "reason", reason,
					"from", BindingLabel(data.BindingCoarse), "to", BindingLabel(SessionBindingFromContext(ctx).CoarseFingerprint()))
				return nil, ErrSessionBindingMismatch
			}
			rebind = true
		}
	}

	// 宽限重试的重发名额在新令牌发出之后才原子地占（见 reserveLeewayReissue）：发令牌失败不白占名额。

	// 先发后消费：先创建并存好新令牌（同一个家族ID与会话起点，绝对寿命上限不随轮换延长）。
	// 存不进去时旧令牌原样保留——客户端可以安全重试，不会被锁在外面。
	// 已经决定要发令牌之后，存令牌与登记集合都不跟随请求的取消（见 refreshFinalizeTimeout）。
	issueCtx, cancelIssue := detachedFinalizeContext(ctx)
	pair, err := s.GenerateTokenPairForSession(issueCtx, user, data.FamilyID, data.SessionStart())
	cancelIssue()
	if err != nil {
		if errors.Is(err, ErrRefreshTokenSessionExpired) {
			s.revokeFamily(ctx, data.FamilyID)
			stats.inc(statRefreshSessionExpired)
			return nil, ErrRefreshTokenSessionExpired
		}
		stats.inc(statRefreshUnavailable)
		if !isContextDone(err) {
			s.warnEvent("refresh_unavailable", "issuing the new refresh token failed; the old token stays valid so the client can retry",
				"user_id", data.UserID, "error", err)
		}
		return nil, ErrServiceUnavailable
	}

	// 新令牌已就位，收尾：首次轮换 → 原子地把旧令牌换成墓碑；宽限内的重试 → 原子地占重发名额（同时确认会话没有在途中被撤销）。
	// 收尾失败（会话已被撤销 / 无法确认 / 名额用完）时丢弃刚发的新令牌，不把凭证交给已被撤销的会话。
	leewayRetry, err = s.finalizeRefreshRotation(ctx, tokenHash, data, pair, leewayRetry)
	if err != nil {
		return nil, err
	}

	stats.inc(statRefreshOK)
	if leewayRetry {
		stats.inc(statRefreshReuseLeewayRetry)
		s.warnEvent("refresh_leeway_retry", "refresh token retried within the leeway window: a new token pair was issued and the session kept",
			"user_id", data.UserID, "reissues", data.LeewayReissues)
	}
	result := &TokenPairWithUser{
		TokenPair: *pair,
		UserRole:  user.Role,
		UserID:    user.ID,
	}
	if rebind {
		stats.inc(statRefreshBindingRebind)
		from := BindingLabel(data.BindingCoarse)
		to := BindingLabel(SessionBindingFromContext(ctx).CoarseFingerprint())
		s.warnEvent("refresh_binding_rebind", "session binding mismatch on refresh: session kept and re-bound to the current client",
			"user_id", data.UserID, "from", from, "to", to)
		result.BindingRebound, result.BindingFrom, result.BindingTo = true, from, to
		// 审计限频：同一用户 + 会话家族每个窗口一条；多出来的只计数。
		if stats.allowRebindAudit(strconv.FormatInt(user.ID, 10)+":"+data.FamilyID, now) {
			result.AuditRebind = true
		} else {
			stats.inc(statRefreshBindingRebindAuditSuppressed)
		}
	}
	if ipFamilySwitch {
		stats.inc(statRefreshIPFamilySwitch)
	}
	return result, nil
}

// maxLeewayClockSkew 是容忍的实例间时钟偏差：墓碑的 ConsumedAt 由消费它的那个实例的时钟写入，
// 比本实例的「现在」晚这么多以内按「现在」处理（elapsed = 0）；晚得更多说明时钟不同步或记录不可信，
// 不给宽限（按重放处理），避免偏差把宽限窗口等量拉长。宽限依赖各实例做了 NTP 校时。
const maxLeewayClockSkew = 5 * time.Second

// atomicRefreshStore 返回缓存的原子能力（Redis 实现提供）；测试替身等没有它。
func (s *AuthService) atomicRefreshStore() (RefreshTokenAtomicStore, bool) {
	if s == nil || s.refreshTokenCache == nil {
		return nil, false
	}
	store, ok := s.refreshTokenCache.(RefreshTokenAtomicStore)
	return store, ok
}

// refreshReuseWithinLeeway 报告一个已消费的 Token 此刻再次出现是否还在重试宽限窗口里。
// 宽限为 0（关闭）、旧墓碑没有 ConsumedAt、缓存没有原子存储（无法原子地占名额）、
// ConsumedAt 在未来太远、超过宽限，都不算（按重放处理）。
func (s *AuthService) refreshReuseWithinLeeway(data *RefreshTokenData, now time.Time) bool {
	leeway := s.refreshTokenReuseLeeway()
	if leeway <= 0 || data.ConsumedAt.IsZero() {
		return false
	}
	if _, ok := s.atomicRefreshStore(); !ok {
		return false
	}
	elapsed := now.Sub(data.ConsumedAt)
	if elapsed < 0 {
		if -elapsed > maxLeewayClockSkew {
			return false
		}
		elapsed = 0
	}
	return elapsed <= leeway
}

// leewayReplayReason 判断一个已消费的令牌此刻再次出现是否该按重放处理；返回空串表示是合法的宽限内重试。
// 宽限只给「消费它的那个客户端」：墓碑上记的是消费者的指纹，出示者必须和它「同一个客户端、同一个网络」——
// 浏览器家族、系统家族、IP 家族、网段全部相同，只忽略 UA 版本号（SameClientAndNetwork）；
// 不一致（包括只是 IP 家族不同）一律按重放处理，不 rebind、不重发。否则偷到当前令牌的人可以抢在受害者之前
// 换一次（换到相反的 IP 家族、UA 照抄同样的家族），受害者随后带着旧令牌回来仍落在窗口内，
// 同一个会话就分叉成两条各自轮换、永远不会互相触发重放检测的链。
// 同时给宽限路径计数：通过（refresh_leeway_fingerprint_ok）/ 因指纹拒绝（refresh_leeway_fingerprint_reject，在 revokeAsReplay 里计）。
func (s *AuthService) leewayReplayReason(ctx context.Context, tomb *RefreshTokenData, now time.Time) string {
	if !s.refreshReuseWithinLeeway(tomb, now) {
		return "outside_leeway"
	}
	if tomb.LeewayReissues >= maxRefreshLeewayReissues {
		return "reissue_cap"
	}
	if !s.leewayFingerprintMatches(ctx, tomb) {
		return "fingerprint_mismatch"
	}
	s.authStats().inc(statRefreshLeewayFingerprintOK)
	return ""
}

// leewayFingerprintMatches：当前请求是否和墓碑里记的「消费者」是同一个客户端、同一个网络（见 SameClientAndNetwork）。
// 绑定整体关闭 / 墓碑没有指纹时没有可比的东西，放行（和绑定关闭时的整体语义一致）。
func (s *AuthService) leewayFingerprintMatches(ctx context.Context, tomb *RefreshTokenData) bool {
	if s.cfg == nil || s.cfg.SessionBindingDisabled() || tomb.BindingHash == "" {
		return true
	}
	return SessionBindingFromContext(ctx).SameClientAndNetwork(s.cfg.Security.SessionBindingMode, tomb.BindingHash, tomb.BindingCoarse)
}

// revokeAsReplay 把一次令牌重放按「撤销整个会话家族」处理，并返回应交给客户端的错误。
func (s *AuthService) revokeAsReplay(ctx context.Context, rec *RefreshTokenData, reason string) error {
	s.revokeFamily(ctx, rec.FamilyID)
	stats := s.authStats()
	stats.inc(statRefreshReuse)
	if reason == "fingerprint_mismatch" {
		stats.inc(statRefreshLeewayFingerprintReject)
		s.warnEvent("refresh_leeway_fingerprint_reject", "refresh token replayed inside the leeway window by a different client or network: session family revoked",
			"user_id", rec.UserID, "consumer", BindingLabel(rec.BindingCoarse), "replayer", BindingLabel(SessionBindingFromContext(ctx).CoarseFingerprint()))
		return ErrRefreshTokenReuse
	}
	s.warnEvent("refresh_reuse", "refresh token replay detected: session family revoked", "user_id", rec.UserID, "reason", reason)
	return ErrRefreshTokenReuse
}

// revokeFamily 撤销整个会话家族。撤销是安全动作，必须做完：不跟随请求的取消，只受 refreshFinalizeTimeout 约束。
func (s *AuthService) revokeFamily(ctx context.Context, familyID string) {
	rctx, cancel := detachedFinalizeContext(ctx)
	defer cancel()
	if err := s.refreshTokenCache.DeleteTokenFamily(rctx, familyID); err != nil {
		s.warnEvent("refresh_revoke_failed", "could not revoke the session family", "error", err)
	}
}

// bindingState 比较当前请求指纹与给定的已存指纹：mismatch 表示不一致；
// ipFamilySwitch 表示一致，但只是因为两边 IP 家族不同而没有比较 IP。绑定关闭 / 没有已存指纹时放行。
func (s *AuthService) bindingState(ctx context.Context, storedHash, storedCoarse string) (mismatch, ipFamilySwitch bool) {
	if s.cfg == nil || s.cfg.SessionBindingDisabled() || storedHash == "" {
		return false, false
	}
	switch SessionBindingFromContext(ctx).Match(s.cfg.Security.SessionBindingMode, storedHash, storedCoarse) {
	case BindingMismatch:
		return true, false
	case BindingMatchedAcrossIPFamily:
		return false, true
	default:
		return false, false
	}
}

// refreshBindingState 是首次出示的当前令牌的指纹比较。
// 兼容：data.BindingHash 为空表示绑定上线前签发的旧会话，放行并在轮转时补齐绑定。
// 旧数据没有 SessionStartedAt，指纹是按升级前的严格算法写入的；升级到 loose
// 模式后直接比对会误杀全部存量会话，因此旧会话放行一次，轮换后写入新指纹。
func (s *AuthService) refreshBindingState(ctx context.Context, data *RefreshTokenData) (mismatch, ipFamilySwitch bool) {
	if data.SessionStartedAt.IsZero() {
		return false, false
	}
	return s.bindingState(ctx, data.BindingHash, data.BindingCoarse)
}

// rebindRefusal 在指纹不一致时判断能不能 rebind：返回空串表示可以放行并重绑，否则返回应该撤销的原因。
// revoke 模式一律撤销；rebind 模式只放行「浏览器家族 + 系统家族没变、只是 IP 变了」。
func (s *AuthService) rebindRefusal(ctx context.Context, data *RefreshTokenData) string {
	if s.cfg.SessionBindingRevokeOnMismatch() {
		return "revoke_mode"
	}
	if !SessionBindingFromContext(ctx).ClientFamilyMatches(data.BindingCoarse) {
		return "client_family_changed"
	}
	return ""
}

// reserveLeewayReissue 在宽限内的重试把新令牌发出去之前，原子地占一个重发名额（Redis 里计数 +1，上限
// maxRefreshLeewayReissues；同一个脚本确认墓碑还在——会话没有在途中被撤销）。
// 先发后占：新令牌已经存好才占名额，所以「发令牌失败」不会白占名额（连续失败几次之后，
// 正常的重试不会被判成名额用完、撤销整个会话）。占不到（名额用完 / 会话已撤销 / 出错）就丢弃刚发的新令牌。
func (s *AuthService) reserveLeewayReissue(ctx context.Context, tokenHash string, rec *RefreshTokenData, pair *TokenPair) error {
	stats := s.authStats()
	store, ok := s.atomicRefreshStore()
	if !ok {
		// leewayReplayReason 已经要求有原子存储；这里只是防御，按重放处理。
		s.discardIssuedRefreshToken(ctx, pair.RefreshToken)
		return s.revokeAsReplay(ctx, rec, "no_atomic_store")
	}
	rctx, cancel := detachedFinalizeContext(ctx)
	defer cancel()
	outcome, reissues, err := store.ReserveLeewayReissue(rctx, tokenHash, maxRefreshLeewayReissues)
	if err != nil {
		s.discardIssuedRefreshToken(ctx, pair.RefreshToken)
		stats.inc(statRefreshUnavailable)
		s.warnEvent("refresh_unavailable", "could not reserve a leeway reissue; the new token was discarded", "user_id", rec.UserID, "error", err)
		return ErrServiceUnavailable
	}
	switch outcome {
	case RefreshLeewayReserved:
		rec.LeewayReissues = reissues
		return nil
	case RefreshLeewayCapped:
		s.discardIssuedRefreshToken(ctx, pair.RefreshToken)
		return s.revokeAsReplay(ctx, rec, "reissue_cap")
	default:
		// 墓碑已不存在：会话在途中被撤销（或墓碑过期）。
		s.discardIssuedRefreshToken(ctx, pair.RefreshToken)
		stats.inc(statRefreshInvalid)
		return ErrRefreshTokenInvalid
	}
}

// refreshConsumeResult 是首次轮换里「把旧令牌换成墓碑」这一步的结果。
type refreshConsumeResult int

const (
	refreshConsumed       refreshConsumeResult = iota // 旧令牌已换成墓碑
	refreshConsumeRevoked                             // 旧令牌记录已不存在：会话在飞行中被撤销（或令牌过期）
	refreshConsumeLost                                // 被另一个并发请求抢先消费
)

// consumeRefreshToken 把已经换发过新令牌的旧令牌换成"已消费"墓碑：保留一条短 TTL 的墓碑，
// 使下一次重放能定位 family。墓碑上记的是「消费它的这个客户端」的指纹，宽限内的重试要和它一致。
// 有原子存储（Redis）时是「记录还在且未被消费才写」，撤销之后的写入失败，不会把墓碑写回去复活会话；
// 没有原子存储（测试替身）时退回尽力而为的写入——这时服务层不开宽限，写回的墓碑只是个死标记。
// 收尾不跟随请求的取消（refreshFinalizeTimeout）。返回 error 表示无法确认旧令牌是否已消费。
func (s *AuthService) consumeRefreshToken(ctx context.Context, tokenHash string, data *RefreshTokenData) (refreshConsumeResult, error) {
	tomb := *data
	tomb.Consumed = true
	tomb.ConsumedAt = time.Now()
	tomb.LeewayReissues = 0
	if hash, coarse := s.sessionBindingForIssue(ctx); hash != "" {
		tomb.BindingHash, tomb.BindingCoarse = hash, coarse
	}
	ttl := time.Until(tomb.ExpiresAt)
	if ttl > refreshTokenReuseWindow {
		ttl = refreshTokenReuseWindow
	}

	cctx, cancel := detachedFinalizeContext(ctx)
	defer cancel()
	if ttl <= 0 {
		// 旧令牌恰好到期：没有墓碑可留，直接删除（之后重放只会得到 invalid）。
		if err := s.refreshTokenCache.DeleteRefreshToken(cctx, tokenHash); err != nil {
			return refreshConsumed, err
		}
		return refreshConsumed, nil
	}
	if store, ok := s.atomicRefreshStore(); ok {
		outcome, err := store.ConsumeRefreshToken(cctx, tokenHash, &tomb, ttl)
		if err != nil {
			return refreshConsumed, err
		}
		switch outcome {
		case RefreshConsumeWon:
			return refreshConsumed, nil
		case RefreshConsumeAlready:
			return refreshConsumeLost, nil
		default:
			return refreshConsumeRevoked, nil
		}
	}
	if err := s.refreshTokenCache.StoreRefreshToken(cctx, tokenHash, &tomb, ttl); err != nil {
		s.warnEvent("refresh_consume_failed", "could not mark the old refresh token consumed, deleting it instead", "user_id", data.UserID, "error", err)
		if delErr := s.refreshTokenCache.DeleteRefreshToken(cctx, tokenHash); delErr != nil {
			s.warnEvent("refresh_consume_failed", "could not delete the old refresh token", "user_id", data.UserID, "error", delErr)
		}
	}
	return refreshConsumed, nil
}

// finalizeRefreshRotation 在新令牌已就位之后做收尾，返回这次刷新最终是否算「宽限内重试」。
// 任何一步发现会话已不可用，都会把刚发的新令牌丢弃——不把凭证交给已被撤销的会话。
func (s *AuthService) finalizeRefreshRotation(ctx context.Context, tokenHash string, data *RefreshTokenData, pair *TokenPair, leewayRetry bool) (bool, error) {
	stats := s.authStats()
	if leewayRetry {
		// 宽限内的重试：原子地占名额（同时确认墓碑还在）；占不到就丢掉刚发的令牌。
		return true, s.reserveLeewayReissue(ctx, tokenHash, data, pair)
	}
	res, err := s.consumeRefreshToken(ctx, tokenHash, data)
	if err != nil {
		// 无法确认旧令牌已被消费：保守起见丢弃刚发的令牌，让客户端用旧令牌安全重试（宽限内会被接受）。
		s.discardIssuedRefreshToken(ctx, pair.RefreshToken)
		stats.inc(statRefreshUnavailable)
		s.warnEvent("refresh_unavailable", "could not mark the old refresh token consumed; the new token was discarded and the client can retry",
			"user_id", data.UserID, "error", err)
		return false, ErrServiceUnavailable
	}
	switch res {
	case refreshConsumeRevoked:
		// 会话在飞行中被撤销（登出/撤销全部/家族撤销）：旧令牌记录已经不存在，不写墓碑，丢弃新令牌。
		s.discardIssuedRefreshToken(ctx, pair.RefreshToken)
		stats.inc(statRefreshInvalid)
		return false, ErrRefreshTokenInvalid
	case refreshConsumeLost:
		return s.reconcileLostConsume(ctx, tokenHash, data, pair)
	}
	return false, nil
}

// reconcileLostConsume 处理「并发的另一个请求抢先消费了这枚令牌，而这次请求已经签发了新令牌」：
// 按宽限内重试判定——同一客户端、窗口内、名额未满，就保留这枚新令牌（占一个重发名额）；否则丢弃它并按重放处理。
func (s *AuthService) reconcileLostConsume(ctx context.Context, tokenHash string, data *RefreshTokenData, pair *TokenPair) (bool, error) {
	stats := s.authStats()
	rctx, cancel := detachedFinalizeContext(ctx)
	tomb, err := s.refreshTokenCache.GetRefreshToken(rctx, tokenHash)
	cancel()
	if err != nil {
		s.discardIssuedRefreshToken(ctx, pair.RefreshToken)
		if errors.Is(err, ErrRefreshTokenNotFound) {
			stats.inc(statRefreshInvalid)
			return false, ErrRefreshTokenInvalid
		}
		stats.inc(statRefreshUnavailable)
		s.warnEvent("refresh_unavailable", "could not read the tombstone after losing the consume race", "user_id", data.UserID, "error", err)
		return false, ErrServiceUnavailable
	}
	if reason := s.leewayReplayReason(ctx, tomb, time.Now()); reason != "" {
		s.discardIssuedRefreshToken(ctx, pair.RefreshToken)
		return false, s.revokeAsReplay(ctx, tomb, reason)
	}
	if err := s.reserveLeewayReissue(ctx, tokenHash, tomb, pair); err != nil {
		return false, err
	}
	data.LeewayReissues = tomb.LeewayReissues
	return true, nil
}

// discardIssuedRefreshToken 尽力删除一枚刚发出但不会交给客户端的 refresh token。
func (s *AuthService) discardIssuedRefreshToken(ctx context.Context, rawRefreshToken string) {
	dctx, cancel := detachedFinalizeContext(ctx)
	defer cancel()
	if err := s.refreshTokenCache.DeleteRefreshToken(dctx, hashToken(rawRefreshToken)); err != nil {
		s.warnEvent("refresh_discard_failed", "could not discard an issued refresh token that was not handed out", "error", err)
	}
}

// RevokeRefreshToken 撤销单个Refresh Token
func (s *AuthService) RevokeRefreshToken(ctx context.Context, refreshToken string) error {
	if s.refreshTokenCache == nil {
		return nil // No-op if cache not configured
	}
	if !strings.HasPrefix(refreshToken, refreshTokenPrefix) {
		return ErrRefreshTokenInvalid
	}

	tokenHash := hashToken(refreshToken)
	data, err := s.refreshTokenCache.GetRefreshToken(ctx, tokenHash)
	if err != nil && !errors.Is(err, ErrRefreshTokenNotFound) {
		return err
	}
	if data != nil && data.FamilyID != "" {
		if err := s.RevokeSessionFamily(ctx, data.FamilyID); err != nil {
			return err
		}
	}
	return s.refreshTokenCache.DeleteRefreshToken(ctx, tokenHash)
}

// RevokeCryptoGrantSessionForAccessToken authenticates logout's optional access
// token before revoking its payment capability. It never changes JWT validity.
func (s *AuthService) RevokeCryptoGrantSessionForAccessToken(ctx context.Context, tokenString string) error {
	claims, err := s.ValidateToken(tokenString)
	if err != nil {
		return err
	}
	sessionID := claims.SessionID
	if sessionID == "" {
		sessionID = "jwt:" + hashToken(tokenString)
	}
	return s.RevokeSessionFamily(ctx, sessionID)
}

// RevokeSessionFamily 撤销单个会话家族（该会话的所有 refresh token）。
// 用于会话绑定失效等单会话级撤销场景，不影响用户的其他设备会话。
func (s *AuthService) RevokeSessionFamily(ctx context.Context, familyID string) error {
	if s.refreshTokenCache == nil || familyID == "" {
		return nil
	}
	return s.refreshTokenCache.DeleteTokenFamily(ctx, familyID)
}

// RevokeAllUserSessions 撤销用户的所有会话（所有Refresh Token）
// 用于密码更改或用户主动登出所有设备
func (s *AuthService) RevokeAllUserSessions(ctx context.Context, userID int64) error {
	if s.refreshTokenCache == nil {
		return nil // No-op if cache not configured
	}
	return s.refreshTokenCache.DeleteUserRefreshTokens(ctx, userID)
}

// RevokeAllUserTokens invalidates both stateless access tokens and refresh sessions.
//
// 注意：users 表没有 token_version 列（resolvedTokenVersion 由 email+password_hash
// 指纹推导），因此对 user.TokenVersion 自增只影响内存副本。之前紧跟其后的整行
// Update 不写任何有效数据，却会用旧快照覆盖并发写入的列，故已移除。
// 会话撤销由下面的 refresh session 清理承担；改密路径通过 password_hash 变化
// 改变指纹，从而使旧 token 失效。
func (s *AuthService) RevokeAllUserTokens(ctx context.Context, userID int64) error {
	if _, err := s.userRepo.GetByID(ctx, userID); err != nil {
		return fmt.Errorf("get user: %w", err)
	}

	// 个人接口密钥（uak_）吊销独立于 Redis，即使 Redis 会话吊销失败也要确保立即作废。
	s.RevokePersonalAPIKeyQuietly(ctx, userID, "revoke all tokens")

	if err := s.RevokeAllUserSessions(ctx, userID); err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to revoke refresh sessions after token invalidation for user %d: %v", userID, err)
		return fmt.Errorf("revoke user sessions: %w", err)
	}
	// Refresh tokens alone do not stop a leaked access token: JWTs stay valid
	// until they expire. Record the revocation instant so the auth middleware
	// rejects every token issued at or before now.
	if err := s.RevokeAccessTokensBefore(ctx, userID, time.Now().UTC()); err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to revoke access tokens for user %d: %v", userID, err)
		return fmt.Errorf("revoke access tokens: %w", err)
	}
	return nil
}

// RevokeAccessTokensBefore rejects access tokens issued before the given time.
// It is a no-op when the cache does not support revocation.
func (s *AuthService) RevokeAccessTokensBefore(ctx context.Context, userID int64, before time.Time) error {
	if s == nil || userID <= 0 || before.IsZero() {
		return nil
	}
	store, ok := s.refreshTokenCache.(AccessTokenRevocationStore)
	if !ok {
		return nil
	}
	return store.RevokeAccessTokensBefore(ctx, userID, before, accessTokenRevocationTTL)
}

// ActiveSessionFamilyIDs returns deduplicated active refresh-session family IDs
// owned by userID (best-effort; never scans Redis). Used when revoking per-session
// step-up grants across all active browser sessions after credential removal.
func (s *AuthService) ActiveSessionFamilyIDs(ctx context.Context, userID int64) []string {
	if s == nil || s.refreshTokenCache == nil || userID <= 0 {
		return nil
	}
	hashes, err := s.refreshTokenCache.GetUserTokenHashes(ctx, userID)
	if err != nil || len(hashes) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(hashes))
	families := make([]string, 0, len(hashes))
	for _, hash := range hashes {
		data, err := s.refreshTokenCache.GetRefreshToken(ctx, hash)
		if err != nil || data == nil || data.UserID != userID || data.FamilyID == "" {
			continue
		}
		if _, dup := seen[data.FamilyID]; dup {
			continue
		}
		seen[data.FamilyID] = struct{}{}
		families = append(families, data.FamilyID)
	}
	return families
}

// IsAccessTokenRevoked reports whether the token's iat falls at or before the
// last "revoke all sessions" instant. Read errors fail open (the token already
// passed signature/expiry/version checks); an outage must not lock everyone out.
func (s *AuthService) IsAccessTokenRevoked(ctx context.Context, userID int64, issuedAt time.Time) bool {
	if s == nil || userID <= 0 || issuedAt.IsZero() {
		return false
	}
	store, ok := s.refreshTokenCache.(AccessTokenRevocationStore)
	if !ok {
		return false
	}
	revokedBefore, err := store.AccessTokensRevokedBefore(ctx, userID)
	if err != nil || revokedBefore.IsZero() {
		return false
	}
	return !issuedAt.After(revokedBefore)
}

// hashToken 计算Token的SHA256哈希
func hashToken(token string) string {
	hash := sha256.Sum256([]byte(token))
	return hex.EncodeToString(hash[:])
}

func resolvedTokenVersion(user *User) int64 {
	if user == nil {
		return 0
	}
	if user.TokenVersionResolved {
		return user.TokenVersion
	}

	material := strings.ToLower(strings.TrimSpace(user.Email)) + "\n" + user.PasswordHash
	sum := sha256.Sum256([]byte(material))
	fingerprint := int64(binary.BigEndian.Uint64(sum[:8]) & 0x7fffffffffffffff)
	return user.TokenVersion ^ fingerprint
}

// snapshotPlatformQuotaDefaults 把 plan.PlatformQuotas 中至少配置了一档限额的平台以
// BulkInsertInitial 形式写入 user_platform_quotas 表。失败 fail-open（仅 warn log）。
func (s *AuthService) snapshotPlatformQuotaDefaults(ctx context.Context, userID int64, plan *signupGrantPlan) error {
	if plan == nil {
		return nil
	}
	if err := snapshotUserPlatformQuotaDefaults(ctx, s.userPlatformQuotaRepo, userID, plan.PlatformQuotas); err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Warning: snapshot platform quota failed user=%d: %v (fail-open)", userID, err)
	}
	return nil
}

// SnapshotDefaultPlatformQuotasForUser snapshots global default platform quotas
// for a newly created user (fail-open). Used by subsite owner manual user creation
// without inheriting platform signup balance or default subscriptions.
func (s *AuthService) SnapshotDefaultPlatformQuotasForUser(ctx context.Context, userID int64) {
	if s == nil || userID <= 0 || s.settingService == nil || s.userPlatformQuotaRepo == nil {
		return
	}
	quotas, err := s.settingService.GetDefaultPlatformQuotas(ctx)
	if err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Warning: load default platform quotas failed user=%d: %v (fail-open)", userID, err)
		return
	}
	if err := snapshotUserPlatformQuotaDefaults(ctx, s.userPlatformQuotaRepo, userID, quotas); err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Warning: snapshot platform quota failed user=%d: %v (fail-open)", userID, err)
	}
}
