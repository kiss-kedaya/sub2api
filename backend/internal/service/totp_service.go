package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
)

var (
	ErrTotpNotEnabled      = infraerrors.BadRequest("TOTP_NOT_ENABLED", "totp feature is not enabled")
	ErrTotpAlreadyEnabled  = infraerrors.BadRequest("TOTP_ALREADY_ENABLED", "totp is already enabled for this account")
	ErrTotpNotSetup        = infraerrors.BadRequest("TOTP_NOT_SETUP", "totp is not set up for this account")
	ErrTotpInvalidCode     = infraerrors.BadRequest("TOTP_INVALID_CODE", "invalid totp code")
	ErrTotpSetupExpired    = infraerrors.BadRequest("TOTP_SETUP_EXPIRED", "totp setup session expired")
	ErrTotpTooManyAttempts = infraerrors.TooManyRequests("TOTP_TOO_MANY_ATTEMPTS", "too many verification attempts, please try again later")
	ErrVerifyCodeRequired  = infraerrors.BadRequest("VERIFY_CODE_REQUIRED", "email verification code is required")
	ErrPasswordRequired    = infraerrors.BadRequest("PASSWORD_REQUIRED", "password is required")
	ErrTotpUnavailable     = infraerrors.ServiceUnavailable("TOTP_UNAVAILABLE", "totp verification unavailable")
)

// TotpCache defines cache operations for TOTP service
type TotpCache interface {
	// Setup session methods
	GetSetupSession(ctx context.Context, userID int64) (*TotpSetupSession, error)
	SetSetupSession(ctx context.Context, userID int64, session *TotpSetupSession, ttl time.Duration) error
	DeleteSetupSession(ctx context.Context, userID int64) error

	// Login session methods (for 2FA login flow)
	GetLoginSession(ctx context.Context, tempToken string) (*TotpLoginSession, error)
	SetLoginSession(ctx context.Context, tempToken string, session *TotpLoginSession, ttl time.Duration) error
	DeleteLoginSession(ctx context.Context, tempToken string) error

	// Rate limiting
	IncrementVerifyAttempts(ctx context.Context, userID int64) (int, error)
	GetVerifyAttempts(ctx context.Context, userID int64) (int, error)
	ClearVerifyAttempts(ctx context.Context, userID int64) error

	// Step-up grant methods (敏感操作免授权窗口)，按因子隔离：
	// 每个因子（totp / passkey）各自一枚 5 分钟授权；任一已绑定因子的授权有效即可放行
	// （见 StepUpSatisfiedFactors）。
	SetStepUpGrant(ctx context.Context, userID int64, sessionKey string, factor Factor, ttl time.Duration) error
	HasStepUpGrant(ctx context.Context, userID int64, sessionKey string, factor Factor) (bool, error)
	// StepUpGrantRemaining 返回当前会话某因子 step-up 授权的剩余有效期。
	// 第二个返回值为 false 表示没有有效授权（key 不存在或已过期）。
	StepUpGrantRemaining(ctx context.Context, userID int64, sessionKey string, factor Factor) (time.Duration, bool, error)

	// MarkLoginCodeUsed 记录一次成功登录使用的 TOTP 码（独立于支付/敏感操作
	// 重放标记）。返回 false 表示该码已被使用过（重放）。codeDigest 是
	// userID+counter+code 的不可逆摘要，缓存层不需要看到原始验证码。
	MarkLoginCodeUsed(ctx context.Context, userID int64, codeDigest string, ttl time.Duration) (bool, error)
}

// SecretEncryptor defines encryption operations for TOTP secrets
type SecretEncryptor interface {
	Encrypt(plaintext string) (string, error)
	Decrypt(ciphertext string) (string, error)
}

// TotpSetupSession represents a TOTP setup session
type TotpSetupSession struct {
	Secret     string // Plain text TOTP secret (not encrypted yet)
	SetupToken string // Random token to verify setup request
	CreatedAt  time.Time
	// CryptoSession binds payment enrollment to the authenticated JWT session.
	CryptoSession   string
	SecretEncrypted bool
}

// TotpLoginSession represents a pending 2FA login session
type TotpLoginSession struct {
	UserID           int64
	Email            string
	TokenExpiry      time.Time
	PendingOAuthBind *PendingOAuthBindLoginSession `json:"pending_oauth_bind,omitempty"`
	// SubsiteHandoff 记录本次 2FA 登录完成后需要回跳的活跃分站（仅在全部必需因子通过后签发 30s 一次性票据）。
	SubsiteHandoff *SubsiteOAuthHandoffSession `json:"subsite_handoff,omitempty"`
	// RequiredFactors / PassedFactors 记录本次登录必须完成的因子与已经完成的因子。
	// 空值表示历史流程（OAuth pending 兑换等）仍按「只校验 TOTP」处理。
	RequiredFactors []Factor `json:"required_factors,omitempty"`
	PassedFactors   []Factor `json:"passed_factors,omitempty"`
	// Decoy 标记「凭据无效」时下发的伪装挑战会话（只在 login_shape_disguise_enabled 打开时产生）。
	// 它的 UserID 永远是 0，永远不会放行；第二步按 RequiredFactors 表现得和真实会话一样，
	// 详见 login_shape_disguise.go。老实例读到未知字段会忽略，仍按 UserID<=0 走旧诱饵分支。
	Decoy bool `json:"decoy,omitempty"`
	// DecoyPasswordProbe 是诱饵会话里第一步所提交密码的 HMAC 指纹，只用于让第二步的
	// 「密码是否与第一步一致」判断和真实会话的「密码对不对」判断表现一致。
	DecoyPasswordProbe string `json:"decoy_password_probe,omitempty"`
	// DecoyScope 是这个邮箱的伪装 Passkey ceremony 所用的用户 ID 段，对应真实会话里的 UserID：
	// 第二步只接受用户 ID 段相同的 ceremony，其余与真实会话一样返回会话无效。
	DecoyScope int64 `json:"decoy_scope,omitempty"`
	// DecoyAccountID 是这个伪装会话镜像的真实账号的用户 ID（邮箱没有可镜像的真实账号时为 0）。第二步用它让伪装会话
	// 与真实会话落在同一个「账号 + 客户端 IP」限速桶里（审计 AUD-6）。它只用来选限速键：伪装会话的 UserID 仍恒为 0。
	DecoyAccountID int64 `json:"decoy_account_id,omitempty"`
}

type PendingOAuthBindLoginSession struct {
	PendingSessionToken string `json:"pending_session_token,omitempty"`
	BrowserSessionKey   string `json:"browser_session_key,omitempty"`
}

// SubsiteOAuthHandoffSession binds a pending 2FA login challenge to an active subsite
// custom domain so that once all required 2FA factors pass, the broker mints a 30s
// single-use cross-domain ticket back to the originating subsite.
type SubsiteOAuthHandoffSession struct {
	SubsiteID  int64  `json:"subsite_id,omitempty"`
	Domain     string `json:"domain,omitempty"`
	RedirectTo string `json:"redirect_to,omitempty"`
	Provider   string `json:"provider,omitempty"`
}

// TotpStatus represents the TOTP status for a user
type TotpStatus struct {
	Enabled        bool       `json:"enabled"`
	EnabledAt      *time.Time `json:"enabled_at,omitempty"`
	FeatureEnabled bool       `json:"feature_enabled"`
}

// TotpSetupResponse represents the response for initiating TOTP setup
type TotpSetupResponse struct {
	Secret     string `json:"secret"`
	QRCodeURL  string `json:"qr_code_url"`
	SetupToken string `json:"setup_token"`
	Countdown  int    `json:"countdown"` // seconds until setup expires
}

const (
	totpSetupTTL    = 5 * time.Minute
	totpLoginTTL    = 5 * time.Minute
	totpAttemptsTTL = 15 * time.Minute
	maxTotpAttempts = 5
	totpIssuer      = "AI API Gateway"
	// totpLoginReplayTTL 覆盖 TOTP 校验窗口（±1 个 30s 步长 = 90s）并留出余量：
	// 窗口内同一个码第二次用于登录会被拒绝。
	totpLoginReplayTTL = 5 * time.Minute
)

// TotpService handles TOTP operations
type TotpService struct {
	userRepo          UserRepository
	encryptor         SecretEncryptor
	cache             TotpCache
	settingService    *SettingService
	emailService      *EmailService
	emailQueueService *EmailQueueService
	cryptoSecurity    *CryptoSecurityService
	// passkeys 用于判定「用户是否绑定了 Passkey 因子」。装配缺失时为 nil：
	// 视为该部署没有 Passkey 因子（旧部署行为），登录/step-up 只要求 TOTP。
	passkeys PasskeyRepository
	// personalAPIKeyRevoker 在关闭/重置 2FA 等高危安全状态变更时同步吊销个人接口密钥（uak_）。
	personalAPIKeyRevoker PersonalAPIKeyRevoker
	// subsiteService 用于在 TOTP 绑定二维码与验证码邮件中解析分站品牌与发信路由。
	subsiteService *SubsiteService
}

// SetSubsiteService attaches SubsiteService for subsite TOTP issuer and verify-code routing.
func (s *TotpService) SetSubsiteService(subsiteService *SubsiteService) {
	if s == nil {
		return
	}
	s.subsiteService = subsiteService
}

func (s *TotpService) resolveSubsiteService() *SubsiteService {
	if s == nil {
		return nil
	}
	if s.subsiteService != nil {
		return s.subsiteService
	}
	if s.emailQueueService != nil && s.emailQueueService.subsiteService != nil {
		return s.emailQueueService.subsiteService
	}
	if s.emailService != nil {
		return s.emailService.resolveSubsiteService()
	}
	return nil
}

func (s *TotpService) resolveActiveSubsiteTenant(ctx context.Context, user *User) *SubsiteTenant {
	if user != nil && user.IsAdmin() {
		return nil
	}
	if user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 {
		if subSvc := s.resolveSubsiteService(); subSvc != nil {
			if tenant, ok := subSvc.GetActiveTenantByID(ctx, *user.SubsiteID); ok && tenant != nil && tenant.IsActive() {
				return tenant
			}
			return nil
		}
		if reqTenant, ok := SubsiteTenantFromContext(ctx); ok && reqTenant != nil && reqTenant.IsActive() && reqTenant.ID == *user.SubsiteID {
			return reqTenant
		}
		return nil
	}
	if reqTenant, ok := SubsiteTenantFromContext(ctx); ok && reqTenant != nil && reqTenant.IsActive() {
		return reqTenant
	}
	return nil
}

// resolveTotpIssuer resolves the authenticator issuer label:
//   - Subsite users & active subsite domains use the subsite's SiteName (falling back
//     to its custom Domain, then default totpIssuer) and NEVER leak the main site name.
//   - Main-site users & admins use the platform site_name (falling back to totpIssuer).
func (s *TotpService) resolveTotpIssuer(ctx context.Context, user *User) string {
	if user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 && !user.IsAdmin() {
		if tenant := s.resolveActiveSubsiteTenant(ctx, user); tenant != nil {
			if issuer := sanitizeTotpIssuer(tenant.DisplayName()); issuer != "" {
				return issuer
			}
		}
		return totpIssuer
	}
	if user == nil || !user.IsAdmin() {
		if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
			if issuer := sanitizeTotpIssuer(tenant.DisplayName()); issuer != "" {
				return issuer
			}
			return totpIssuer
		}
	}
	if s != nil && s.settingService != nil {
		if issuer := sanitizeTotpIssuer(s.settingService.GetSiteName(WithoutSubsiteTenant(ctx))); issuer != "" {
			return issuer
		}
	}
	return totpIssuer
}

// sanitizeTotpIssuer normalizes the otpauth:// issuer label by stripping ASCII
// control characters and replacing ':' (which separates issuer:account in Key URI Format).
func sanitizeTotpIssuer(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			continue
		}
		if r == ':' {
			_, _ = b.WriteRune('-')
			continue
		}
		_, _ = b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// SetPersonalAPIKeyRevoker 注入个人接口密钥吊销器，供 2FA 关闭/重置路径同步吊销 uak_。
func (s *TotpService) SetPersonalAPIKeyRevoker(revoker PersonalAPIKeyRevoker) {
	if s == nil {
		return
	}
	s.personalAPIKeyRevoker = revoker
}

func (s *TotpService) revokePersonalAPIKeyQuietly(ctx context.Context, userID int64, reason string) {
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
		logger.LegacyPrintf("service.totp",
			"revoke personal api key after %s failed: user_id=%d err=%v", reason, userID, err)
	}
}

// NewTotpService creates a new TOTP service
func NewTotpService(
	userRepo UserRepository,
	encryptor SecretEncryptor,
	cache TotpCache,
	settingService *SettingService,
	emailService *EmailService,
	emailQueueService *EmailQueueService,
) *TotpService {
	return &TotpService{
		userRepo:          userRepo,
		encryptor:         encryptor,
		cache:             cache,
		settingService:    settingService,
		emailService:      emailService,
		emailQueueService: emailQueueService,
	}
}

// GetStatus returns the TOTP status for a user
func (s *TotpService) GetStatus(ctx context.Context, userID int64) (*TotpStatus, error) {
	featureEnabled := s.settingService.IsTotpEnabled(ctx)

	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("get user: %w", err)
	}

	return &TotpStatus{
		Enabled:        user.TotpEnabled,
		EnabledAt:      user.TotpEnabledAt,
		FeatureEnabled: featureEnabled,
	}, nil
}

// usesEmailVerification 判断 TOTP 启用/停用时的身份校验方式。
// 管理员一律使用密码校验：管理员账号的邮箱常为占位地址收不到验证码，
// 且管理员凭证失守时攻击者往往同时控制通知邮箱，邮箱验证码不构成有效防线。
// 普通用户维持原有行为：开启邮箱验证时用邮箱验证码，否则用密码。
func (s *TotpService) usesEmailVerification(ctx context.Context, user *User) bool {
	return user.Role != RoleAdmin && s.settingService.IsEmailVerifyEnabled(ctx)
}

// verifyIdentity 按 usesEmailVerification 的结果校验邮箱验证码或密码。
func (s *TotpService) verifyIdentity(ctx context.Context, user *User, emailCode, password string) error {
	if s.usesEmailVerification(ctx, user) {
		if emailCode == "" {
			return ErrVerifyCodeRequired
		}
		return s.emailService.VerifyCode(ctx, user.Email, emailCode)
	}
	if password == "" {
		return ErrPasswordRequired
	}
	if !user.CheckPassword(password) {
		return ErrPasswordIncorrect
	}
	return nil
}

// InitiateSetup starts the TOTP setup process
// If email verification is enabled, emailCode is required; otherwise password is required
func (s *TotpService) InitiateSetup(ctx context.Context, userID int64, emailCode, password string) (*TotpSetupResponse, error) {
	// Check if TOTP feature is enabled globally
	if !s.settingService.IsTotpEnabled(ctx) {
		return nil, ErrTotpNotEnabled
	}
	unlock, err := s.lockEnrollment(ctx, userID, "setup", 5)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return s.initiateSetup(ctx, userID, emailCode, password, "", false)
}

// InitiateSetupForSession binds administrator enrollment to the validated JWT
// session when payment verification is configured, while retaining the normal
// email/password identity check for the general TOTP flow.
func (s *TotpService) InitiateSetupForSession(ctx context.Context, userID int64, emailCode, password, sessionID string) (*TotpSetupResponse, error) {
	if !s.settingService.IsTotpEnabled(ctx) {
		return nil, ErrTotpNotEnabled
	}
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil || user == nil {
		return nil, ErrTotpUnavailable
	}
	binding := ""
	if user.IsAdmin() && s.cryptoSecurity != nil && s.cryptoSecurity.ready() {
		if sessionID == "" {
			return nil, ErrCryptoAdminRequired
		}
		binding = s.cryptoSecurity.digest("session", userID, sessionID)
	}
	unlock, err := s.lockEnrollment(ctx, userID, "setup", 5)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return s.initiateSetup(ctx, userID, emailCode, password, binding, false)
}

// General and payment endpoints mutate the same user secret. Use the same
// distributed lock and administrator attempt budgets on both entry points.
func (s *TotpService) lockEnrollment(ctx context.Context, userID int64, action string, max int) (func(), error) {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil || user == nil {
		return nil, ErrTotpUnavailable
	}
	if s.cryptoSecurity == nil || !s.cryptoSecurity.ready() {
		// A site without payment verification must retain ordinary login TOTP.
		// Payment operations themselves still fail closed in VerifyRisk.
		return func() {}, nil
	}
	if user.IsAdmin() {
		if _, err := s.cryptoSecurity.CurrentAdmin(ctx, userID); err != nil {
			return nil, err
		}
		if err := s.cryptoSecurity.limit(ctx, userID, action, max, totpAttemptsTTL); err != nil {
			return nil, err
		}
	}
	return s.cryptoSecurity.lockSetup(ctx, userID)
}

func (s *TotpService) initiateSetup(ctx context.Context, userID int64, emailCode, password, cryptoSession string, skipIdentity bool) (*TotpSetupResponse, error) {
	// Get user and check if TOTP is already enabled
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("get user: %w", err)
	}

	if user.TotpEnabled {
		return nil, ErrTotpAlreadyEnabled
	}
	if cryptoSession != "" && (!user.IsAdmin() || !user.IsActive() || user.DeletedAt != nil) {
		return nil, ErrCryptoAdminRequired
	}

	if !skipIdentity {
		if err := s.verifyIdentity(ctx, user, emailCode, password); err != nil {
			return nil, err
		}
	}

	// Generate a new TOTP key
	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      s.resolveTotpIssuer(ctx, user),
		AccountName: user.Email,
	})
	if err != nil {
		return nil, fmt.Errorf("generate totp key: %w", err)
	}

	// Generate a random setup token
	setupToken, err := generateRandomToken(32)
	if err != nil {
		return nil, fmt.Errorf("generate setup token: %w", err)
	}

	// Store the setup session in cache
	session := &TotpSetupSession{
		Secret:        key.Secret(),
		SetupToken:    setupToken,
		CreatedAt:     time.Now(),
		CryptoSession: cryptoSession,
	}
	if cryptoSession != "" || user.IsAdmin() {
		// Both enrollment endpoints establish the payment factor for admins.
		if s.encryptor == nil {
			return nil, ErrTotpUnavailable
		}
		session.Secret, err = s.encryptor.Encrypt(session.Secret)
		if err != nil {
			return nil, ErrTotpUnavailable
		}
		session.SecretEncrypted = true
	}

	if err := s.cache.SetSetupSession(ctx, userID, session, totpSetupTTL); err != nil {
		return nil, fmt.Errorf("store setup session: %w", err)
	}

	return &TotpSetupResponse{
		Secret:     key.Secret(),
		QRCodeURL:  key.URL(),
		SetupToken: setupToken,
		Countdown:  int(totpSetupTTL.Seconds()),
	}, nil
}

// CompleteSetup completes normal enrollment. Crypto sessions cannot be completed
// through the general endpoint, even if the global feature is later enabled.
func (s *TotpService) CompleteSetup(ctx context.Context, userID int64, totpCode, setupToken string) error {
	if !s.settingService.IsTotpEnabled(ctx) {
		return ErrTotpNotEnabled
	}
	unlock, err := s.lockEnrollment(ctx, userID, "enable", 10)
	if err != nil {
		return err
	}
	defer unlock()
	return s.completeSetup(ctx, userID, totpCode, setupToken, "", nil)
}

// CompleteSetupForSession rejects attempts to finish an administrator's setup
// from a different JWT session than the one that generated its QR code.
func (s *TotpService) CompleteSetupForSession(ctx context.Context, userID int64, totpCode, setupToken, sessionID string) error {
	if !s.settingService.IsTotpEnabled(ctx) {
		return ErrTotpNotEnabled
	}
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil || user == nil {
		return ErrTotpUnavailable
	}
	binding := ""
	var consume func(int64) error
	if user.IsAdmin() && s.cryptoSecurity != nil && s.cryptoSecurity.ready() {
		if sessionID == "" {
			return ErrCryptoAdminRequired
		}
		binding = s.cryptoSecurity.digest("session", userID, sessionID)
		consume = func(counter int64) error { return s.cryptoSecurity.consume(ctx, userID, counter, totpCode) }
	}
	unlock, err := s.lockEnrollment(ctx, userID, "enable", 10)
	if err != nil {
		return err
	}
	defer unlock()
	return s.completeSetup(ctx, userID, totpCode, setupToken, binding, consume)
}

func (s *TotpService) completeSetup(ctx context.Context, userID int64, code, token, binding string, consume func(int64) error) error {
	legacy, err := s.reserveVerifyAttempt(ctx, userID)
	if err != nil {
		return err
	}
	session, err := s.cache.GetSetupSession(ctx, userID)
	if err != nil {
		return ErrTotpUnavailable
	}
	if session == nil || time.Since(session.CreatedAt) >= totpSetupTTL || session.CreatedAt.After(time.Now().Add(time.Minute)) ||
		session.CryptoSession != binding || subtle.ConstantTimeCompare([]byte(session.SetupToken), []byte(token)) != 1 {
		return ErrTotpSetupExpired
	}
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil || user == nil {
		return ErrTotpUnavailable
	}
	if user.TotpEnabled {
		return ErrTotpAlreadyEnabled
	}
	if (binding != "" || user.IsAdmin()) && (!user.IsAdmin() || !user.IsActive() || user.DeletedAt != nil) {
		return ErrCryptoAdminRequired
	}
	if user.IsAdmin() && consume == nil && s.cryptoSecurity != nil && s.cryptoSecurity.ready() {
		consume = func(counter int64) error { return s.cryptoSecurity.consume(ctx, userID, counter, code) }
	}
	secret := session.Secret
	if session.SecretEncrypted {
		secret, err = s.encryptor.Decrypt(secret)
		if err != nil {
			return ErrTotpUnavailable
		}
	}
	counter, valid := validateTotpCode(code, secret, time.Now())
	if !valid {
		return ErrTotpInvalidCode
	}
	if consume != nil {
		if err := consume(counter); err != nil {
			return err
		}
	}
	encrypted, err := s.encryptor.Encrypt(secret)
	if err != nil {
		return ErrTotpUnavailable
	}
	// Commit the encrypted secret and enabled state together, conditional on
	// there still being no authenticator. The distributed lock alone cannot
	// protect against a delayed request after its lease expires.
	binder, ok := s.userRepo.(TotpAtomicBinder)
	if !ok {
		return ErrUserSecurityStateChanged
	}
	// Delete before writing so a cache failure cannot enable enrollment.
	if err := s.cache.DeleteSetupSession(ctx, userID); err != nil {
		return ErrTotpUnavailable
	}
	if legacy {
		if err := s.cache.ClearVerifyAttempts(ctx, userID); err != nil {
			return ErrTotpUnavailable
		}
	}
	if err := binder.BindTotpIfDisabled(ctx, userID, encrypted); err != nil {
		return fmt.Errorf("enable totp: %w", err)
	}
	return nil
}

// Disable verifies the current authenticator. Administrators may instead use
// DisableWithServerAuthorization for a one-time, server-issued recovery code.
// Passwords, email codes and earlier step-up grants cannot replace current TOTP
// for any account. Legacy identity arguments remain accepted but are unused.
func (s *TotpService) Disable(ctx context.Context, userID int64, _, _ string, totpCodes ...string) error {
	// Get user
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return fmt.Errorf("get user: %w", err)
	}

	if !user.TotpEnabled {
		if user.IsAdmin() {
			return ErrCryptoTotpNotSetup
		}
		return ErrTotpNotSetup
	}
	if len(totpCodes) != 1 || !isSixDigitTotp(totpCodes[0]) {
		if user.IsAdmin() {
			return ErrCryptoTotpRequired
		}
		return ErrTotpInvalidCode
	}
	var verifiedUser *User
	if user.IsAdmin() {
		if s.cryptoSecurity != nil && s.cryptoSecurity.ready() {
			unlock, err := s.cryptoSecurity.lockSetup(ctx, userID)
			if err != nil {
				return err
			}
			defer unlock()
			var verifyErr error
			verifiedUser, verifyErr = s.cryptoSecurity.verifyAdminRiskUser(ctx, userID, totpCodes[0])
			if verifyErr != nil {
				return verifyErr
			}
		} else {
			// Sites without payment verification still support ordinary TOTP.
			var verifyErr error
			verifiedUser, _, verifyErr = s.verifyCode(ctx, userID, totpCodes[0], nil, true)
			if verifyErr != nil {
				return cryptoTotpError(verifyErr)
			}
		}
	} else {
		var verifyErr error
		verifiedUser, _, verifyErr = s.verifyCode(ctx, userID, totpCodes[0], nil, true)
		if verifyErr != nil {
			return verifyErr
		}
	}
	if verifiedUser.Role != user.Role {
		return ErrUserSecurityStateChanged
	}
	user = verifiedUser

	// Bind the write to the exact role and secret that were verified. Concurrent
	// promotion or re-enrollment must not turn a stale code into authorization.
	disabler, ok := s.userRepo.(TotpRoleConditionalDisabler)
	if !ok {
		return ErrUserSecurityStateChanged
	}
	if err := disabler.DisableTotpWithExpectedRole(ctx, userID, user.Role, user.TotpSecretEncrypted); err != nil {
		return fmt.Errorf("disable totp: %w", err)
	}
	// 关闭 2FA 后该用户全部 5 分钟 2FA 凭证与个人接口密钥（uak_）立即作废（不能在 2FA 状态已变更后
	// 继续用旧凭证跳过本应重新验证的流程或继续使用长期管理凭据）。
	s.revokeTwoFactorGrantsQuietly(ctx, userID)

	return nil
}

// DisableWithServerAuthorization recovers an administrator's authenticator
// without knowing its current code. Only the server CLI can issue authorization;
// the cached digest is consumed once and is bound to the exact current secret.
func (s *TotpService) DisableWithServerAuthorization(ctx context.Context, userID int64, code string) error {
	if s == nil || s.userRepo == nil {
		return ErrAdmin2FAApprovalUnavailable
	}
	store, ok := s.cache.(Admin2FAApprovalStore)
	if !ok {
		return ErrAdmin2FAApprovalUnavailable
	}
	verified, err := NewAdmin2FAApprovalService(s.userRepo, store).Consume(ctx, userID, code)
	if err != nil {
		return err
	}
	disabler, ok := s.userRepo.(TotpRoleConditionalDisabler)
	if !ok {
		return ErrUserSecurityStateChanged
	}
	if err := disabler.DisableTotpWithExpectedRole(ctx, userID, verified.Role, verified.TotpSecretEncrypted); err != nil {
		return fmt.Errorf("disable totp: %w", err)
	}
	// 服务端恢复码重置 2FA 同样立即撤销全部 5 分钟凭证与个人接口密钥（uak_）。
	s.revokeTwoFactorGrantsQuietly(ctx, userID)
	return nil
}

// VerifyCode verifies a code using the existing encrypted user secret.
func (s *TotpService) VerifyCode(ctx context.Context, userID int64, code string) error {
	_, _, err := s.verifyCode(ctx, userID, code, nil, true)
	return err
}

// VerifyLoginCode validates a login code without consuming the shared
// payment/security replay marker. Login handlers consume it only after all
// downstream account and session checks pass.
func (s *TotpService) VerifyLoginCode(ctx context.Context, userID int64, code string) (int64, error) {
	_, counter, err := s.verifyCode(ctx, userID, code, nil, false)
	return counter, err
}

// ConsumeLoginCode records a successful login code so the same code cannot be
// replayed for another login inside the TOTP window. The login replay marker is
// independent of payment/security configuration: previously it was skipped
// entirely on deployments without payment verification, leaving a 90s replay
// window for password+TOTP logins.
//
// 支付/敏感操作的安全重放标记（cryptoSecurity）仍然单独消费，避免同一个码
// 既完成登录又完成资金操作。
func (s *TotpService) ConsumeLoginCode(ctx context.Context, userID, counter int64, code string) error {
	if s == nil || s.cache == nil || userID <= 0 {
		return ErrTotpUnavailable
	}
	digest := loginCodeReplayDigest(userID, counter, code)
	ok, err := s.cache.MarkLoginCodeUsed(ctx, userID, digest, totpLoginReplayTTL)
	if err != nil {
		return ErrTotpUnavailable
	}
	if !ok {
		return ErrTotpCodeReplayed
	}
	if s.cryptoSecurity == nil || !s.cryptoSecurity.ready() {
		return nil
	}
	return s.cryptoSecurity.consume(ctx, userID, counter, code)
}

// loginCodeReplayDigest 生成登录动态码的重放键摘要：绑定用户、时间步与验证码，
// 缓存层只保存不可逆摘要。
func loginCodeReplayDigest(userID, counter int64, code string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d:%d:%s", userID, counter, strings.TrimSpace(code))))
	return hex.EncodeToString(sum[:])
}

// VerifyCodeOnce adds an atomic, shared consumption step to ordinary verification.
// The consumer receives the matched TOTP counter, rather than the request clock
// bucket, so crossing a 30-second boundary cannot allow the same code twice.
func (s *TotpService) VerifyCodeOnce(ctx context.Context, userID int64, code string, consume func(int64) error) error {
	if consume == nil {
		return ErrTotpUnavailable
	}
	_, _, err := s.verifyCode(ctx, userID, code, consume, false)
	return err
}

// reserveVerifyAttempt reports which budget was reserved, so success clears
// only the counter associated with this verification.
func (s *TotpService) reserveVerifyAttempt(ctx context.Context, userID int64) (legacy bool, err error) {
	if s.cache == nil {
		return false, ErrTotpUnavailable
	}
	if attempt, ok := ctx.Value(accountTOTPAttemptKey{}).(*accountTOTPAttempt); ok {
		if attempt.userID != userID || !attempt.used.CompareAndSwap(false, true) {
			return false, ErrTotpUnavailable
		}
		return false, nil
	}
	attempts, err := s.cache.GetVerifyAttempts(ctx, userID)
	if err != nil {
		return false, ErrTotpUnavailable
	}
	if attempts >= maxTotpAttempts {
		return false, ErrTotpTooManyAttempts
	}
	// Reserve before validating; concurrent failures cannot all pass a read check.
	attempts, err = s.cache.IncrementVerifyAttempts(ctx, userID)
	if err != nil {
		return false, ErrTotpUnavailable
	}
	if attempts > maxTotpAttempts {
		return false, ErrTotpTooManyAttempts
	}
	return true, nil
}

// Return the exact account snapshot whose secret was verified so security
// mutations can use it as an atomic write precondition.
func (s *TotpService) verifyCode(ctx context.Context, userID int64, code string, consume func(int64) error, consumeAdminCode bool) (*User, int64, error) {
	legacy, err := s.reserveVerifyAttempt(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil || user == nil {
		return nil, 0, ErrTotpUnavailable
	}
	if !user.TotpEnabled || user.TotpSecretEncrypted == nil {
		return nil, 0, ErrTotpNotSetup
	}
	if s.encryptor == nil {
		return nil, 0, ErrTotpUnavailable
	}
	secret, err := s.encryptor.Decrypt(*user.TotpSecretEncrypted)
	if err != nil {
		return nil, 0, ErrTotpUnavailable
	}
	counter, valid := validateTotpCode(code, secret, time.Now())
	if !valid {
		return nil, 0, ErrTotpInvalidCode
	}
	// Login and step-up must not provide reusable codes for payment operations,
	// or reset the failure budget by replaying an already-consumed code.
	if consume == nil && consumeAdminCode && user.IsAdmin() && s.cryptoSecurity != nil && s.cryptoSecurity.ready() {
		consume = func(counter int64) error { return s.cryptoSecurity.consume(ctx, userID, counter, code) }
	}
	if consume != nil {
		if err := consume(counter); err != nil {
			return nil, 0, err
		}
	}
	if legacy {
		if err := s.cache.ClearVerifyAttempts(ctx, userID); err != nil {
			return nil, 0, ErrTotpUnavailable
		}
	}
	return user, counter, nil
}

func isSixDigitTotp(code string) bool {
	if len(code) != 6 {
		return false
	}
	for i := range code {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

func validateTotpCode(code, secret string, now time.Time) (int64, bool) {
	if !isSixDigitTotp(code) {
		return 0, false
	}
	counter := now.Unix() / 30
	for _, offset := range []int64{0, -1, 1} {
		candidate := counter + offset
		valid, err := totp.ValidateCustom(code, secret, time.Unix(candidate*30, 0), totp.ValidateOpts{
			Period: 30, Skew: 0, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1,
		})
		if err == nil && valid {
			return candidate, true
		}
	}
	return 0, false
}

// StepUpGrantTTL 敏感操作 step-up 验证的有效窗口。
//
// 与链上充值的 crypto grant 对齐（cryptoGrantTTL = 5 * time.Minute）：一次 TOTP
// 验证后 5 分钟内重复敏感操作不再要求验证码。窗口缩短不是唯一改动——每次
// 「因为还在窗口内而跳过验证码」的响应都必须回传跳过标记与剩余秒数
// （middleware.StepUpSkippedHeader / StepUpRemainingHeader），前端右下角持续
// 展示倒计时，不允许再出现「静默跳过 2FA」的体验。
const StepUpGrantTTL = 5 * time.Minute

// VerifyStepUp 校验 TOTP 码并授予当前会话一段时间的 TOTP 因子 step-up 权限。
// 返回授权有效期，供前端展示/设置提醒。Passkey 因子走 GrantStepUpForFactor。
func (s *TotpService) VerifyStepUp(ctx context.Context, userID int64, sessionKey, code string) (time.Duration, error) {
	if err := s.VerifyCode(ctx, userID, code); err != nil {
		return 0, err
	}
	if err := s.cache.SetStepUpGrant(ctx, userID, sessionKey, FactorTOTP, StepUpGrantTTL); err != nil {
		return 0, fmt.Errorf("store step-up grant: %w", err)
	}
	return StepUpGrantTTL, nil
}

// GrantStepUpForFactor 在某个因子已完成验证后写入该因子的 5 分钟 step-up 授权。
// 目前由 Passkey step-up 断言校验成功后调用；TOTP 走 VerifyStepUp。
func (s *TotpService) GrantStepUpForFactor(ctx context.Context, userID int64, sessionKey string, factor Factor) (time.Duration, error) {
	if s == nil || userID <= 0 || strings.TrimSpace(sessionKey) == "" || !factor.Valid() {
		return 0, ErrTotpUnavailable
	}
	if err := s.cache.SetStepUpGrant(ctx, userID, sessionKey, factor, StepUpGrantTTL); err != nil {
		return 0, fmt.Errorf("store step-up grant: %w", err)
	}
	return StepUpGrantTTL, nil
}

// HasStepUpGrant 检查当前会话某因子的 step-up 授权是否仍在有效期内。
func (s *TotpService) HasStepUpGrant(ctx context.Context, userID int64, sessionKey string, factor Factor) (bool, error) {
	if !factor.Valid() {
		return false, fmt.Errorf("invalid step-up factor")
	}
	return s.cache.HasStepUpGrant(ctx, userID, sessionKey, factor)
}

// StepUpGrantRemaining 返回当前会话某因子 step-up 授权的剩余时间，供门控在
// 「跳过验证码」时回传 X-StepUp-Remaining。无授权时第二个返回值为 false。
func (s *TotpService) StepUpGrantRemaining(ctx context.Context, userID int64, sessionKey string, factor Factor) (time.Duration, bool, error) {
	if !factor.Valid() {
		return 0, false, fmt.Errorf("invalid step-up factor")
	}
	return s.cache.StepUpGrantRemaining(ctx, userID, sessionKey, factor)
}

// RevokeStepUpGrantsForSessions 撤销该用户在指定会话族（以及遗留 u<uid> 键）下的全部因子 step-up 授权。
// Passkey 删除等凭据安全状态变更后调用，防止旧会话继续使用未过期的 5 分钟 step-up 授权窗口。
func (s *TotpService) RevokeStepUpGrantsForSessions(ctx context.Context, userID int64, sessionKeys []string) error {
	if s == nil || userID <= 0 || s.cache == nil {
		return nil
	}
	revoker, ok := any(s.cache).(StepUpGrantRevoker)
	if !ok {
		return nil
	}
	if _, err := revoker.RevokeStepUpGrantsForUser(ctx, userID, sessionKeys); err != nil {
		return fmt.Errorf("revoke step-up grants: %w", err)
	}
	return nil
}

// CreateLoginSession creates a temporary login session for 2FA
func (s *TotpService) CreateLoginSession(ctx context.Context, userID int64, email string) (string, error) {
	return s.createLoginSession(ctx, userID, email, nil)
}

// CreatePendingOAuthBindLoginSession creates a temporary 2FA session that will
// finalize a pending OAuth bind after all required 2FA factors are verified.
func (s *TotpService) CreatePendingOAuthBindLoginSession(
	ctx context.Context,
	userID int64,
	email string,
	pendingSessionToken string,
	browserSessionKey string,
) (string, error) {
	return s.CreateLoginSessionForFactors(
		ctx,
		userID,
		email,
		[]Factor{FactorTOTP},
		nil,
		&PendingOAuthBindLoginSession{
			PendingSessionToken: pendingSessionToken,
			BrowserSessionKey:   browserSessionKey,
		},
	)
}

func (s *TotpService) createLoginSession(
	ctx context.Context,
	userID int64,
	email string,
	pendingOAuthBind *PendingOAuthBindLoginSession,
) (string, error) {
	// Generate a random temp token
	tempToken, err := generateRandomToken(32)
	if err != nil {
		return "", fmt.Errorf("generate temp token: %w", err)
	}

	session := &TotpLoginSession{
		UserID:           userID,
		Email:            email,
		TokenExpiry:      time.Now().Add(totpLoginTTL),
		PendingOAuthBind: pendingOAuthBind,
	}

	if err := s.cache.SetLoginSession(ctx, tempToken, session, totpLoginTTL); err != nil {
		return "", fmt.Errorf("store login session: %w", err)
	}

	return tempToken, nil
}

// GetLoginSession retrieves a login session
func (s *TotpService) GetLoginSession(ctx context.Context, tempToken string) (*TotpLoginSession, error) {
	return s.cache.GetLoginSession(ctx, tempToken)
}

// DeleteLoginSession deletes a login session
func (s *TotpService) DeleteLoginSession(ctx context.Context, tempToken string) error {
	return s.cache.DeleteLoginSession(ctx, tempToken)
}

// SetLoginSessionSubsiteHandoff attaches a verified subsite handoff target to an existing
// 2FA login session without altering its expiry or required/passed factors.
func (s *TotpService) SetLoginSessionSubsiteHandoff(ctx context.Context, tempToken string, handoff *SubsiteOAuthHandoffSession) error {
	if s == nil || s.cache == nil || strings.TrimSpace(tempToken) == "" || handoff == nil || handoff.SubsiteID <= 0 || strings.TrimSpace(handoff.Domain) == "" {
		return nil
	}
	session, err := s.cache.GetLoginSession(ctx, tempToken)
	if err != nil {
		return fmt.Errorf("load login session: %w", err)
	}
	if session == nil {
		return ErrTotpUnavailable
	}
	ttl := time.Until(session.TokenExpiry)
	if ttl <= 0 {
		return ErrTotpUnavailable
	}
	cp := *handoff
	session.SubsiteHandoff = &cp
	if err := s.cache.SetLoginSession(ctx, tempToken, session, ttl); err != nil {
		return fmt.Errorf("store login session subsite handoff: %w", err)
	}
	return nil
}

// CreateLoginSessionForFactors 创建带因子状态的临时登录会话（可选挂接 PendingOAuthBind）。
//
// required 是本次登录必须完成的因子（按 TOTP → Passkey 顺序），passed 是
// 第一步就已经用 5 分钟凭证跳过的因子。之后每完成一个因子调用
// MarkLoginFactorPassed 推进会话状态；全部 required ⊆ passed 才允许完成 OAuth 绑定并签发令牌。
func (s *TotpService) CreateLoginSessionForFactors(
	ctx context.Context,
	userID int64,
	email string,
	required, passed []Factor,
	pendingOAuthBind ...*PendingOAuthBindLoginSession,
) (string, error) {
	if userID <= 0 {
		return "", fmt.Errorf("invalid login session user")
	}
	var pending *PendingOAuthBindLoginSession
	if len(pendingOAuthBind) > 0 && pendingOAuthBind[0] != nil {
		copied := *pendingOAuthBind[0]
		pending = &copied
	}
	tempToken, err := generateRandomToken(32)
	if err != nil {
		return "", fmt.Errorf("generate temp token: %w", err)
	}
	session := &TotpLoginSession{
		UserID:           userID,
		Email:            email,
		TokenExpiry:      time.Now().Add(totpLoginTTL),
		PendingOAuthBind: pending,
		RequiredFactors:  sortFactorsForChallenge(required),
		PassedFactors:    append([]Factor(nil), sortFactorsForChallenge(passed)...),
	}
	if err := s.cache.SetLoginSession(ctx, tempToken, session, totpLoginTTL); err != nil {
		return "", fmt.Errorf("store login session: %w", err)
	}
	return tempToken, nil
}

// CreateDecoyLoginSession 创建「凭据无效」时的伪装挑战会话：UserID 恒为 0、Decoy 恒为 true，
// 永远不会签发令牌；RequiredFactors 记录它对外宣称的因子形状，第二步据此表现得和真实会话一样。
// TTL、temp_token 形态与 CreateLoginSessionForFactors 完全相同。
// accountID 是它镜像的真实账号的用户 ID（没有可镜像的账号时传 0），只用来选第二步的限速桶，不影响放行判断。
func (s *TotpService) CreateDecoyLoginSession(
	ctx context.Context,
	email string,
	factors []Factor,
	passwordProbe string,
	scope int64,
	accountID int64,
) (string, error) {
	if len(factors) == 0 {
		return "", fmt.Errorf("invalid decoy login session factors")
	}
	tempToken, err := generateRandomToken(32)
	if err != nil {
		return "", fmt.Errorf("generate temp token: %w", err)
	}
	session := &TotpLoginSession{
		UserID:             0,
		Email:              email,
		TokenExpiry:        time.Now().Add(totpLoginTTL),
		RequiredFactors:    sortFactorsForChallenge(factors),
		Decoy:              true,
		DecoyPasswordProbe: passwordProbe,
		DecoyScope:         scope,
		DecoyAccountID:     accountID,
	}
	if err := s.cache.SetLoginSession(ctx, tempToken, session, totpLoginTTL); err != nil {
		return "", fmt.Errorf("store login session: %w", err)
	}
	return tempToken, nil
}

// MarkLoginFactorPassed 在登录会话里记录一个因子已通过，保持绝对过期时间不变。
// 返回更新后的会话（调用方据此判断是否还缺因子）。
func (s *TotpService) MarkLoginFactorPassed(
	ctx context.Context,
	tempToken string,
	factor Factor,
) (*TotpLoginSession, error) {
	if !factor.Valid() {
		return nil, fmt.Errorf("invalid login session factor")
	}
	session, err := s.cache.GetLoginSession(ctx, tempToken)
	if err != nil {
		return nil, fmt.Errorf("load login session: %w", err)
	}
	if session == nil {
		return nil, ErrTotpUnavailable
	}
	if !HasFactor(session.RequiredFactors, factor) {
		return nil, fmt.Errorf("login session does not require factor %s", factor)
	}
	if !HasFactor(session.PassedFactors, factor) {
		session.PassedFactors = append(session.PassedFactors, factor)
	}
	ttl := time.Until(session.TokenExpiry)
	if ttl <= 0 {
		return nil, ErrTotpUnavailable
	}
	if err := s.cache.SetLoginSession(ctx, tempToken, session, ttl); err != nil {
		return nil, fmt.Errorf("store login session: %w", err)
	}
	return session, nil
}

// LoginSessionMissingFactors 返回登录会话还缺哪些因子（保持 required 顺序）。
func LoginSessionMissingFactors(session *TotpLoginSession) []Factor {
	if session == nil {
		return nil
	}
	return MissingFactors(session.RequiredFactors, session.PassedFactors)
}

// IsTotpEnabledForUser checks if TOTP is enabled for a specific user
func (s *TotpService) IsTotpEnabledForUser(ctx context.Context, userID int64) (bool, error) {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return false, fmt.Errorf("get user: %w", err)
	}
	return user.TotpEnabled, nil
}

// MaskEmail masks an email address for display
func MaskEmail(email string) string {
	if len(email) < 3 {
		return "***"
	}

	atIdx := -1
	for i, c := range email {
		if c == '@' {
			atIdx = i
			break
		}
	}

	if atIdx == -1 || atIdx < 1 {
		return email[:1] + "***"
	}

	localPart := email[:atIdx]
	domain := email[atIdx:]

	if len(localPart) <= 2 {
		return localPart[:1] + "***" + domain
	}

	return localPart[:1] + "***" + localPart[len(localPart)-1:] + domain
}

// generateRandomToken generates a random hex-encoded token
func generateRandomToken(byteLength int) (string, error) {
	b := make([]byte, byteLength)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// VerificationMethod represents the method required for TOTP operations
type VerificationMethod struct {
	Method string `json:"method"` // "email" or "password"
}

// GetVerificationMethod returns the verification method for TOTP operations.
// Disable always requires the current authenticator; enable retains the
// existing email/password identity verification contract.
func (s *TotpService) GetVerificationMethod(ctx context.Context, userID int64, operation ...string) (*VerificationMethod, error) {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("get user: %w", err)
	}
	if len(operation) > 0 && operation[0] == "disable" {
		return &VerificationMethod{Method: "totp"}, nil
	}
	if s.usesEmailVerification(ctx, user) {
		return &VerificationMethod{Method: "email"}, nil
	}
	return &VerificationMethod{Method: "password"}, nil
}

// SendVerifyCode sends an email verification code for TOTP operations
func (s *TotpService) SendVerifyCode(ctx context.Context, userID int64, locale ...string) error {
	// Check if email verification is enabled (fail closed on policy read error)
	emailVerifyEnabled, err := s.settingService.IsEmailVerifyEnabledChecked(ctx)
	if err != nil {
		return ErrServiceUnavailable
	}
	if !emailVerifyEnabled {
		return infraerrors.BadRequest("EMAIL_VERIFY_NOT_ENABLED", "email verification is not enabled")
	}

	// Get user email
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return fmt.Errorf("get user: %w", err)
	}

	// Resolve subsite context & branding for non-admin subsite users; strip ambient
	// subsite tenant for main-site users and platform admins.
	var subsiteID int64
	var siteName string
	sendCtx := WithoutSubsiteTenant(ctx)
	if user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 && !user.IsAdmin() {
		if tenant := s.resolveActiveSubsiteTenant(ctx, user); tenant != nil && tenant.IsActive() {
			subsiteID = tenant.ID
			siteName = tenant.DisplayName()
			sendCtx = WithSubsiteTenant(ctx, tenant)
		}
		if siteName == "" {
			siteName = defaultSiteName
		}
	} else {
		siteName = s.settingService.GetSiteName(sendCtx)
	}

	if s.emailQueueService == nil {
		return ErrServiceUnavailable
	}
	// Fail fast when email delivery is unconfigured or disabled for the resolved tenant
	// instead of returning a misleading 200 OK while the async worker drops the send.
	if s.emailService != nil && s.emailService.settingRepo != nil {
		if _, cfgErr := s.emailService.GetSMTPConfig(sendCtx); cfgErr != nil {
			if errors.Is(cfgErr, ErrEmailNotConfigured) {
				return ErrEmailNotConfigured
			}
			return ErrServiceUnavailable
		}
	}

	// Send verification code via queue with subsite SMTP/brand propagation
	return s.emailQueueService.EnqueueVerifyCodeWithSubsite(subsiteID, user.Email, siteName, firstEmailLocale(locale))
}
