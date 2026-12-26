package totp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/pquerna/otp"
	otptotp "github.com/pquerna/otp/totp"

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

// SecretEncryptor defines encryption operations for TOTP secrets.
type SecretEncryptor interface {
	Encrypt(plaintext string) (string, error)
	Decrypt(ciphertext string) (string, error)
}

// PasswordAttemptLimiter bounds per-user password verification attempts on
// TOTP setup using an isolated bucket (never shared with 2fa:verify:user:).
type PasswordAttemptLimiter interface {
	Check(ctx context.Context, userID int64) (allowed bool, retryAfter time.Duration, err error)
	Reset(ctx context.Context, userID int64)
}

// TotpSetupSession represents a TOTP setup session.
type TotpSetupSession struct {
	Secret     string // Plain text TOTP secret (not encrypted yet)
	SetupToken string // Random token to verify setup request
	CreatedAt  time.Time
	// CryptoSession binds payment enrollment to the authenticated JWT session.
	CryptoSession   string
	SecretEncrypted bool
}

// PendingOAuthBindLoginSession stores pending OAuth bind state across 2FA login steps.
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

// TotpStatus represents the TOTP status for a user.
type TotpStatus struct {
	Enabled        bool       `json:"enabled"`
	EnabledAt      *time.Time `json:"enabled_at,omitempty"`
	FeatureEnabled bool       `json:"feature_enabled"`
}

// TotpSetupResponse represents the response for initiating TOTP setup.
type TotpSetupResponse struct {
	Secret     string `json:"secret"`
	QRCodeURL  string `json:"qr_code_url"`
	SetupToken string `json:"setup_token"`
	Countdown  int    `json:"countdown"` // seconds until setup expires
}

// VerificationMethod represents the method required for TOTP operations.
type VerificationMethod struct {
	Method string `json:"method"` // "email" or "password" or "totp"
}

const (
	SetupTTL    = 5 * time.Minute
	LoginTTL    = 5 * time.Minute
	AttemptsTTL = 15 * time.Minute
	MaxAttempts = 5
	totpIssuer  = "AI API Gateway"
	// totpLoginReplayTTL 覆盖 TOTP 校验窗口（±1 个 30s 步长 = 90s）并留出余量：
	// 窗口内同一个码第二次用于登录会被拒绝。
	totpLoginReplayTTL = 5 * time.Minute

	// StepUpGrantTTL 敏感操作 step-up 验证的有效窗口。
	//
	// 与链上充值的 crypto grant 对齐（cryptoGrantTTL = 5 * time.Minute）：一次 TOTP
	// 验证后 5 分钟内重复敏感操作不再要求验证码。窗口缩短不是唯一改动——每次
	// 「因为还在窗口内而跳过验证码」的响应都必须回传跳过标记与剩余秒数
	// （middleware.StepUpSkippedHeader / StepUpRemainingHeader），前端右下角持续
	// 展示倒计时，不允许再出现「静默跳过 2FA」的体验。
	StepUpGrantTTL = 5 * time.Minute
)

// TotpService handles TOTP enrollment, verification, step-up grants, and 2FA login sessions.
type TotpService struct {
	userRepo              UserReader
	encryptor             SecretEncryptor
	cache                 Cache
	settings              SettingsReader
	emailVerifier         EmailVerifier
	emailQueue            EmailQueue
	cryptoSecurity        CryptoSecurity
	personalAPIKeyRevoker PersonalAPIKeyRevoker
	subsiteResolver       SubsiteResolver
	passwordLimiter       PasswordAttemptLimiter
	hooks                 RuntimeHooks
}

// NewTotpService creates a new TOTP service.
func NewTotpService(
	userRepo UserReader,
	encryptor SecretEncryptor,
	cache Cache,
	settings SettingsReader,
	emailVerifier EmailVerifier,
	emailQueue EmailQueue,
) *TotpService {
	return &TotpService{
		userRepo:      userRepo,
		encryptor:     encryptor,
		cache:         cache,
		settings:      settings,
		emailVerifier: emailVerifier,
		emailQueue:    emailQueue,
	}
}

// SetCryptoSecurity attaches optional payment/risk TOTP controls.
func (s *TotpService) SetCryptoSecurity(cs CryptoSecurity) {
	if s == nil {
		return
	}
	s.cryptoSecurity = cs
}

// SetPersonalAPIKeyRevoker 注入个人接口密钥吊销器，供 2FA 关闭/重置路径同步吊销 uak_。
func (s *TotpService) SetPersonalAPIKeyRevoker(revoker PersonalAPIKeyRevoker) {
	if s == nil {
		return
	}
	s.personalAPIKeyRevoker = revoker
}

// SetSubsiteResolver attaches a SubsiteResolver for subsite TOTP issuer and verify-code routing.
func (s *TotpService) SetSubsiteResolver(resolver SubsiteResolver) {
	if s == nil {
		return
	}
	s.subsiteResolver = resolver
}

// SetPasswordAttemptLimiter attaches an isolated per-user password-attempt limiter
// for POST /user/totp/setup password verification (never shared with 2fa:verify:user:).
func (s *TotpService) SetPasswordAttemptLimiter(limiter PasswordAttemptLimiter) {
	if s == nil {
		return
	}
	s.passwordLimiter = limiter
}

func (s *TotpService) resolveSubsite() SubsiteResolver {
	if s == nil {
		return nil
	}
	if s.subsiteResolver != nil {
		return s.subsiteResolver
	}
	if s.hooks.ResolveSubsite != nil {
		return s.hooks.ResolveSubsite()
	}
	return nil
}

func (s *TotpService) subsiteTenantFromContext(ctx context.Context) (*SubsiteTenantInfo, bool) {
	if s != nil && s.hooks.SubsiteTenantFromContext != nil {
		return s.hooks.SubsiteTenantFromContext(ctx)
	}
	return nil, false
}

func (s *TotpService) withoutSubsiteTenant(ctx context.Context) context.Context {
	if s != nil && s.hooks.WithoutSubsiteTenant != nil {
		return s.hooks.WithoutSubsiteTenant(ctx)
	}
	return ctx
}

func (s *TotpService) resolveActiveSubsiteTenant(ctx context.Context, user *UserAccount) *SubsiteTenantInfo {
	if user != nil && user.IsAdmin() {
		return nil
	}
	if user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 {
		if subSvc := s.resolveSubsite(); subSvc != nil {
			if tenant, ok := subSvc.GetActiveTenantByID(ctx, *user.SubsiteID); ok && tenant != nil && tenant.Active {
				return tenant
			}
			return nil
		}
		if reqTenant, ok := s.subsiteTenantFromContext(ctx); ok && reqTenant != nil && reqTenant.Active && reqTenant.ID == *user.SubsiteID {
			return reqTenant
		}
		return nil
	}
	if reqTenant, ok := s.subsiteTenantFromContext(ctx); ok && reqTenant != nil && reqTenant.Active {
		return reqTenant
	}
	return nil
}

// ResolveTotpIssuer resolves the authenticator issuer label:
//   - Subsite users & active subsite domains use the subsite's SiteName (falling back
//     to its custom Domain, then default totpIssuer) and NEVER leak the main site name.
//   - Main-site users & admins use the platform site_name (falling back to totpIssuer).
func (s *TotpService) ResolveTotpIssuer(ctx context.Context, user *UserAccount) string {
	if user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 && !user.IsAdmin() {
		if tenant := s.resolveActiveSubsiteTenant(ctx, user); tenant != nil {
			if issuer := sanitizeTotpIssuer(tenant.DisplayName); issuer != "" {
				return issuer
			}
		}
		return totpIssuer
	}
	if user == nil || !user.IsAdmin() {
		if tenant, ok := s.subsiteTenantFromContext(ctx); ok && tenant != nil && tenant.Active {
			if issuer := sanitizeTotpIssuer(tenant.DisplayName); issuer != "" {
				return issuer
			}
			return totpIssuer
		}
	}
	if s != nil && s.settings != nil {
		if issuer := sanitizeTotpIssuer(s.settings.GetSiteName(s.withoutSubsiteTenant(ctx))); issuer != "" {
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

// RevokePersonalAPIKeyQuietly revokes the user's personal API key (uak_) without failing the caller.
func (s *TotpService) RevokePersonalAPIKeyQuietly(ctx context.Context, userID int64, reason string) {
	if s == nil || s.personalAPIKeyRevoker == nil || userID <= 0 {
		return
	}
	var err error
	if revoker, ok := s.personalAPIKeyRevoker.(UnconditionalPersonalAPIKeyRevoker); ok {
		_, err = revoker.Revoke(ctx, userID)
	} else {
		_, err = s.personalAPIKeyRevoker.Delete(ctx, userID)
	}
	if err != nil {
		logger.LegacyPrintf("service.totp",
			"revoke personal api key after %s failed: user_id=%d err=%v", reason, userID, err)
	}
}

func (s *TotpService) revokeTwoFactorGrantsQuietly(ctx context.Context, userID int64) {
	if s == nil || userID <= 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	revokeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if s.hooks.RevokeTwoFactorGrantsQuietly != nil {
		s.hooks.RevokeTwoFactorGrantsQuietly(revokeCtx, userID)
	} else {
		s.RevokePersonalAPIKeyQuietly(revokeCtx, userID, "two-factor grants revoke")
	}
	var sessionKeys []string
	if s.hooks.ActiveSessionFamilyIDs != nil {
		sessionKeys = s.hooks.ActiveSessionFamilyIDs(revokeCtx, userID)
	}
	if err := s.RevokeStepUpGrantsForSessions(revokeCtx, userID, sessionKeys); err != nil {
		logger.LegacyPrintf("service.totp",
			"revoke step-up grants after security change failed: user_id=%d err=%v", userID, err)
	}
}

// GetStatus returns the TOTP status for a user.
func (s *TotpService) GetStatus(ctx context.Context, userID int64) (*TotpStatus, error) {
	featureEnabled := s.settings != nil && s.settings.IsTotpEnabled(ctx)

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

// isOAuthEmailEligibleForTOTP reports whether a main-site non-admin active user
// holds an OAuth-provider-verified real email and may use email OTP for TOTP setup
// even while registration email verification is turned off.
func isOAuthEmailEligibleForTOTP(user *UserAccount) bool {
	if user == nil || user.IsAdmin() || !user.IsActive() || user.Deleted || !user.OAuthVerifiedEmail {
		return false
	}
	if user.SubsiteID != nil && *user.SubsiteID > 0 {
		return false
	}
	return strings.TrimSpace(user.Email) != ""
}

func (s *TotpService) canUseOAuthEmailVerification(ctx context.Context, user *UserAccount) bool {
	if !isOAuthEmailEligibleForTOTP(user) {
		return false
	}
	if s.emailVerifier == nil || s.emailQueue == nil {
		return false
	}
	if s.emailVerifier.HasSMTPConfigCheck() {
		if err := s.emailVerifier.CheckSMTPConfig(s.withoutSubsiteTenant(ctx)); err != nil {
			return false
		}
	}
	return true
}

// usesEmailVerification 判断 TOTP 启用/停用时的身份校验方式。
// 管理员一律使用密码校验：管理员账号的邮箱常为占位地址收不到验证码，
// 且管理员凭证失守时攻击者往往同时控制通知邮箱，邮箱验证码不构成有效防线。
// 普通用户：开启邮箱验证时用邮箱验证码；关闭注册邮箱验证时，主站 OAuth 实名校验邮箱账号
// 在平台发信可用前提下也可走邮箱验证码（避免第三方登录随机口令账号被 2FA 死锁）。
func (s *TotpService) usesEmailVerification(ctx context.Context, user *UserAccount) bool {
	if user == nil || user.IsAdmin() || s.settings == nil {
		return false
	}
	if s.settings.IsEmailVerifyEnabled(ctx) {
		return true
	}
	return s.canUseOAuthEmailVerification(ctx, user)
}

// verifyIdentity 按 usesEmailVerification 的结果校验邮箱验证码或密码。
func (s *TotpService) verifyIdentity(ctx context.Context, user *UserAccount, emailCode, password string) error {
	if s.usesEmailVerification(ctx, user) {
		if emailCode == "" {
			return ErrVerifyCodeRequired
		}
		if s.emailVerifier == nil {
			return ErrServiceUnavailable
		}
		return s.emailVerifier.VerifyCode(ctx, user.Email, emailCode)
	}
	if password == "" {
		return ErrPasswordRequired
	}
	if s.passwordLimiter != nil {
		allowed, retryAfter, err := s.passwordLimiter.Check(ctx, user.ID)
		if err != nil {
			return ErrTotpUnavailable
		}
		if !allowed {
			return totpPasswordRateLimited(retryAfter)
		}
	}
	if !user.VerifyPassword(password) {
		return ErrPasswordIncorrect
	}
	if s.passwordLimiter != nil {
		s.passwordLimiter.Reset(ctx, user.ID)
	}
	return nil
}

func totpPasswordRateLimited(retryAfter time.Duration) error {
	if retryAfter <= 0 {
		retryAfter = time.Minute
	}
	seconds := int64(retryAfter / time.Second)
	if retryAfter%time.Second > 0 {
		seconds++
	}
	return ErrTotpTooManyAttempts.WithMetadata(map[string]string{"retry_after": strconv.FormatInt(seconds, 10)})
}

// InitiateSetup starts the TOTP setup process.
// If email verification is enabled, emailCode is required; otherwise password is required.
func (s *TotpService) InitiateSetup(ctx context.Context, userID int64, emailCode, password string) (*TotpSetupResponse, error) {
	if s.settings == nil || !s.settings.IsTotpEnabled(ctx) {
		return nil, ErrTotpNotEnabled
	}
	unlock, err := s.lockEnrollment(ctx, userID, "setup", 5)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return s.InitiateSetupInternal(ctx, userID, emailCode, password, "", false)
}

// InitiateSetupForSession binds administrator enrollment to the validated JWT
// session when payment verification is configured, while retaining the normal
// email/password identity check for the general TOTP flow.
func (s *TotpService) InitiateSetupForSession(ctx context.Context, userID int64, emailCode, password, sessionID string) (*TotpSetupResponse, error) {
	if s.settings == nil || !s.settings.IsTotpEnabled(ctx) {
		return nil, ErrTotpNotEnabled
	}
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil || user == nil {
		return nil, ErrTotpUnavailable
	}
	binding := ""
	if user.IsAdmin() && s.cryptoSecurity != nil && s.cryptoSecurity.Ready() {
		if sessionID == "" {
			return nil, ErrCryptoAdminRequired
		}
		binding = s.cryptoSecurity.Digest("session", userID, sessionID)
	}
	unlock, err := s.lockEnrollment(ctx, userID, "setup", 5)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return s.InitiateSetupInternal(ctx, userID, emailCode, password, binding, false)
}

// General and payment endpoints mutate the same user secret. Use the same
// distributed lock and administrator attempt budgets on both entry points.
func (s *TotpService) lockEnrollment(ctx context.Context, userID int64, action string, max int) (func(), error) {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil || user == nil {
		return nil, ErrTotpUnavailable
	}
	if s.cryptoSecurity == nil || !s.cryptoSecurity.Ready() {
		// A site without payment verification must retain ordinary login TOTP.
		// Payment operations themselves still fail closed in VerifyRisk.
		return func() {}, nil
	}
	if user.IsAdmin() {
		if _, err := s.cryptoSecurity.CurrentAdmin(ctx, userID); err != nil {
			return nil, err
		}
		if err := s.cryptoSecurity.Limit(ctx, userID, action, max, AttemptsTTL); err != nil {
			return nil, err
		}
	}
	return s.cryptoSecurity.LockSetup(ctx, userID)
}

// InitiateSetupInternal executes TOTP setup with optional crypto session binding and identity skip.
func (s *TotpService) InitiateSetupInternal(ctx context.Context, userID int64, emailCode, password, cryptoSession string, skipIdentity bool) (*TotpSetupResponse, error) {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("get user: %w", err)
	}

	if user.TotpEnabled {
		return nil, ErrTotpAlreadyEnabled
	}
	if cryptoSession != "" && (!user.IsAdmin() || !user.IsActive() || user.Deleted) {
		return nil, ErrCryptoAdminRequired
	}

	if !skipIdentity {
		if err := s.verifyIdentity(ctx, user, emailCode, password); err != nil {
			return nil, err
		}
	}

	key, err := otptotp.Generate(otptotp.GenerateOpts{
		Issuer:      s.ResolveTotpIssuer(ctx, user),
		AccountName: user.Email,
	})
	if err != nil {
		return nil, fmt.Errorf("generate totp key: %w", err)
	}

	setupToken, err := GenerateRandomToken(32)
	if err != nil {
		return nil, fmt.Errorf("generate setup token: %w", err)
	}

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

	if err := s.cache.SetSetupSession(ctx, userID, session, SetupTTL); err != nil {
		return nil, fmt.Errorf("store setup session: %w", err)
	}

	return &TotpSetupResponse{
		Secret:     key.Secret(),
		QRCodeURL:  key.URL(),
		SetupToken: setupToken,
		Countdown:  int(SetupTTL.Seconds()),
	}, nil
}

// CompleteSetup completes normal enrollment. Crypto sessions cannot be completed
// through the general endpoint, even if the global feature is later enabled.
func (s *TotpService) CompleteSetup(ctx context.Context, userID int64, totpCode, setupToken string) error {
	if s.settings == nil || !s.settings.IsTotpEnabled(ctx) {
		return ErrTotpNotEnabled
	}
	unlock, err := s.lockEnrollment(ctx, userID, "enable", 10)
	if err != nil {
		return err
	}
	defer unlock()
	return s.CompleteSetupInternal(ctx, userID, totpCode, setupToken, "", nil)
}

// CompleteSetupForSession rejects attempts to finish an administrator's setup
// from a different JWT session than the one that generated its QR code.
func (s *TotpService) CompleteSetupForSession(ctx context.Context, userID int64, totpCode, setupToken, sessionID string) error {
	if s.settings == nil || !s.settings.IsTotpEnabled(ctx) {
		return ErrTotpNotEnabled
	}
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil || user == nil {
		return ErrTotpUnavailable
	}
	binding := ""
	if user.IsAdmin() && s.cryptoSecurity != nil && s.cryptoSecurity.Ready() {
		if sessionID == "" {
			return ErrCryptoAdminRequired
		}
		binding = s.cryptoSecurity.Digest("session", userID, sessionID)
	}
	unlock, err := s.lockEnrollment(ctx, userID, "enable", 10)
	if err != nil {
		return err
	}
	defer unlock()
	return s.CompleteSetupInternal(ctx, userID, totpCode, setupToken, binding, nil)
}

// CompleteSetupInternal commits an enrollment after validating session binding, TOTP code, and atomic DB preconditions.
func (s *TotpService) CompleteSetupInternal(ctx context.Context, userID int64, code, token, binding string, consume func(int64) error) error {
	legacy, err := s.reserveVerifyAttempt(ctx, userID)
	if err != nil {
		return err
	}
	session, err := s.cache.GetSetupSession(ctx, userID)
	if err != nil {
		return ErrTotpUnavailable
	}
	if session == nil || time.Since(session.CreatedAt) >= SetupTTL || session.CreatedAt.After(time.Now().Add(time.Minute)) ||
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
	if (binding != "" || user.IsAdmin()) && (!user.IsAdmin() || !user.IsActive() || user.Deleted) {
		return ErrCryptoAdminRequired
	}
	if consume == nil {
		consume = func(counter int64) error { return s.consumeCode(ctx, userID, counter, code) }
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
	binder, ok := s.userRepo.(AtomicBinder)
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
	// 绑定或重绑 TOTP 属于 2FA 状态变更：同步吊销旧的 5 分钟 2FA 凭证、step-up 授权与个人接口密钥。
	s.revokeTwoFactorGrantsQuietly(ctx, userID)
	return nil
}

// Disable verifies the current authenticator. Administrators may instead use
// DisableWithServerAuthorization for a one-time, server-issued recovery code.
// Passwords, email codes and earlier step-up grants cannot replace current TOTP
// for any account. Legacy identity arguments remain accepted but are unused.
func (s *TotpService) Disable(ctx context.Context, userID int64, _, _ string, totpCodes ...string) error {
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
	var verifiedUser *UserAccount
	if user.IsAdmin() {
		if s.cryptoSecurity != nil && s.cryptoSecurity.Ready() {
			unlock, err := s.cryptoSecurity.LockSetup(ctx, userID)
			if err != nil {
				return err
			}
			defer unlock()
			var verifyErr error
			verifiedUser, verifyErr = s.cryptoSecurity.VerifyAdminRiskUser(ctx, userID, totpCodes[0])
			if verifyErr != nil {
				return verifyErr
			}
		} else {
			// Sites without payment verification still support ordinary TOTP.
			var verifyErr error
			verifiedUser, _, verifyErr = s.verifyCode(ctx, userID, totpCodes[0], nil, true)
			if verifyErr != nil {
				return mapCryptoTotpError(verifyErr)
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
	disabler, ok := s.userRepo.(RoleConditionalDisabler)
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
	if s == nil || s.userRepo == nil || s.hooks.ConsumeAdminApproval == nil {
		return ErrAdmin2FAApprovalUnavailable
	}
	verified, err := s.hooks.ConsumeAdminApproval(ctx, userID, code)
	if err != nil {
		return err
	}
	disabler, ok := s.userRepo.(RoleConditionalDisabler)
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
	return s.consumeCode(ctx, userID, counter, code)
}

// consumeCode enforces single-use (userID, counter, code) replay prevention for ALL users,
// independent of role and whether payment cryptoSecurity is configured. When cryptoSecurity
// is ready, it also marks the payment replay key so a code cannot be reused across flows.
func (s *TotpService) consumeCode(ctx context.Context, userID, counter int64, code string) error {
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
	if s.cryptoSecurity == nil || !s.cryptoSecurity.Ready() {
		return nil
	}
	return s.cryptoSecurity.Consume(ctx, userID, counter, code)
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

// VerifyCodeInternal exposes internal verification returning the exact verified user snapshot.
func (s *TotpService) VerifyCodeInternal(ctx context.Context, userID int64, code string, consume func(int64) error, consumeAdminCode bool) (*UserAccount, int64, error) {
	return s.verifyCode(ctx, userID, code, consume, consumeAdminCode)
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
	if attempts >= MaxAttempts {
		return false, ErrTotpTooManyAttempts
	}
	// Reserve before validating; concurrent failures cannot all pass a read check.
	attempts, err = s.cache.IncrementVerifyAttempts(ctx, userID)
	if err != nil {
		return false, ErrTotpUnavailable
	}
	if attempts > MaxAttempts {
		return false, ErrTotpTooManyAttempts
	}
	return true, nil
}

// Return the exact account snapshot whose secret was verified so security
// mutations can use it as an atomic write precondition.
func (s *TotpService) verifyCode(ctx context.Context, userID int64, code string, consume func(int64) error, consumeDefault bool) (*UserAccount, int64, error) {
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
	// Single-use replay prevention applies universally to every user and deployment
	// (not only admins or sites with payment cryptoSecurity configured) so a TOTP code
	// cannot be replayed across step-up, disable, login, or payment operations or used
	// to reset the failure budget.
	if consume == nil && consumeDefault {
		consume = func(counter int64) error { return s.consumeCode(ctx, userID, counter, code) }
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

// ValidateTotpCode validates a 6-digit TOTP code with ±1 30s skew and returns the matched counter.
func ValidateTotpCode(code, secret string, now time.Time) (int64, bool) {
	return validateTotpCode(code, secret, now)
}

func validateTotpCode(code, secret string, now time.Time) (int64, bool) {
	if !isSixDigitTotp(code) {
		return 0, false
	}
	counter := now.Unix() / 30
	for _, offset := range []int64{0, -1, 1} {
		candidate := counter + offset
		valid, err := otptotp.ValidateCustom(code, secret, time.Unix(candidate*30, 0), otptotp.ValidateOpts{
			Period: 30, Skew: 0, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1,
		})
		if err == nil && valid {
			return candidate, true
		}
	}
	return 0, false
}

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
func (s *TotpService) GrantStepUpForFactor(ctx context.Context, userID int64, sessionKey string, factor string) (time.Duration, error) {
	if s == nil || userID <= 0 || strings.TrimSpace(sessionKey) == "" || !ValidFactor(factor) {
		return 0, ErrTotpUnavailable
	}
	if err := s.cache.SetStepUpGrant(ctx, userID, sessionKey, factor, StepUpGrantTTL); err != nil {
		return 0, fmt.Errorf("store step-up grant: %w", err)
	}
	return StepUpGrantTTL, nil
}

// HasStepUpGrant 检查当前会话某因子的 step-up 授权是否仍在有效期内。
func (s *TotpService) HasStepUpGrant(ctx context.Context, userID int64, sessionKey string, factor string) (bool, error) {
	if !ValidFactor(factor) {
		return false, fmt.Errorf("invalid step-up factor")
	}
	return s.cache.HasStepUpGrant(ctx, userID, sessionKey, factor)
}

// StepUpGrantRemaining 返回当前会话某因子 step-up 授权的剩余时间，供门控在
// 「跳过验证码」时回传 X-StepUp-Remaining。无授权时第二个返回值为 false。
func (s *TotpService) StepUpGrantRemaining(ctx context.Context, userID int64, sessionKey string, factor string) (time.Duration, bool, error) {
	if !ValidFactor(factor) {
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

// CreateLoginSession creates a temporary login session for 2FA.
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
		[]string{FactorTOTP},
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
	tempToken, err := GenerateRandomToken(32)
	if err != nil {
		return "", fmt.Errorf("generate temp token: %w", err)
	}

	session := &LoginSession{
		UserID:           userID,
		Email:            email,
		TokenExpiry:      time.Now().Add(LoginTTL),
		PendingOAuthBind: pendingOAuthBind,
	}

	if err := s.cache.SetLoginSession(ctx, tempToken, session, LoginTTL); err != nil {
		return "", fmt.Errorf("store login session: %w", err)
	}

	return tempToken, nil
}

// GetLoginSession retrieves a login session.
func (s *TotpService) GetLoginSession(ctx context.Context, tempToken string) (*LoginSession, error) {
	return s.cache.GetLoginSession(ctx, tempToken)
}

// DeleteLoginSession deletes a login session.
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
	required, passed []string,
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
	tempToken, err := GenerateRandomToken(32)
	if err != nil {
		return "", fmt.Errorf("generate temp token: %w", err)
	}
	session := &LoginSession{
		UserID:           userID,
		Email:            email,
		TokenExpiry:      time.Now().Add(LoginTTL),
		PendingOAuthBind: pending,
		RequiredFactors:  SortFactorsForChallenge(required),
		PassedFactors:    append([]string(nil), SortFactorsForChallenge(passed)...),
	}
	if err := s.cache.SetLoginSession(ctx, tempToken, session, LoginTTL); err != nil {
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
	factors []string,
	passwordProbe string,
	scope int64,
	accountID int64,
) (string, error) {
	if len(factors) == 0 {
		return "", fmt.Errorf("invalid decoy login session factors")
	}
	tempToken, err := GenerateRandomToken(32)
	if err != nil {
		return "", fmt.Errorf("generate temp token: %w", err)
	}
	session := &LoginSession{
		UserID:             0,
		Email:              email,
		TokenExpiry:        time.Now().Add(LoginTTL),
		RequiredFactors:    SortFactorsForChallenge(factors),
		Decoy:              true,
		DecoyPasswordProbe: passwordProbe,
		DecoyScope:         scope,
		DecoyAccountID:     accountID,
	}
	if err := s.cache.SetLoginSession(ctx, tempToken, session, LoginTTL); err != nil {
		return "", fmt.Errorf("store login session: %w", err)
	}
	return tempToken, nil
}

// MarkLoginFactorPassed 在登录会话里记录一个因子已通过，保持绝对过期时间不变。
// 返回更新后的会话（调用方据此判断是否还缺因子）。
func (s *TotpService) MarkLoginFactorPassed(
	ctx context.Context,
	tempToken string,
	factor string,
) (*LoginSession, error) {
	if !ValidFactor(factor) {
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
func LoginSessionMissingFactors(session *LoginSession) []string {
	if session == nil {
		return nil
	}
	return MissingFactors(session.RequiredFactors, session.PassedFactors)
}

// IsTotpEnabledForUser checks if TOTP is enabled for a specific user.
func (s *TotpService) IsTotpEnabledForUser(ctx context.Context, userID int64) (bool, error) {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return false, fmt.Errorf("get user: %w", err)
	}
	return user.TotpEnabled, nil
}

// MaskEmail masks an email address for display.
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

// GenerateRandomToken generates a random hex-encoded token.
func GenerateRandomToken(byteLength int) (string, error) {
	b := make([]byte, byteLength)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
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

// SendVerifyCode sends an email verification code for TOTP operations.
func (s *TotpService) SendVerifyCode(ctx context.Context, userID int64, locale ...string) error {
	// Check if email verification is enabled (fail closed on policy read error)
	if s.settings == nil {
		return ErrServiceUnavailable
	}
	emailVerifyEnabled, err := s.settings.IsEmailVerifyEnabledChecked(ctx)
	if err != nil {
		return ErrServiceUnavailable
	}

	// Get user email (also needed to check OAuth verified-email eligibility when
	// registration email_verify_enabled is off on the main site).
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return fmt.Errorf("get user: %w", err)
	}
	if !emailVerifyEnabled && !isOAuthEmailEligibleForTOTP(user) {
		return infraerrors.BadRequest("EMAIL_VERIFY_NOT_ENABLED", "email verification is not enabled")
	}

	// Resolve subsite context & branding for non-admin subsite users; strip ambient
	// subsite tenant for main-site users and platform admins.
	var subsiteID int64
	var siteName string
	sendCtx := s.withoutSubsiteTenant(ctx)
	if user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 && !user.IsAdmin() {
		if tenant := s.resolveActiveSubsiteTenant(ctx, user); tenant != nil && tenant.Active {
			subsiteID = tenant.ID
			siteName = tenant.DisplayName
			if tenant.AttachToContext != nil {
				sendCtx = tenant.AttachToContext(ctx)
			}
		}
		if siteName == "" {
			siteName = DefaultSiteName
		}
	} else {
		siteName = s.settings.GetSiteName(sendCtx)
	}

	if s.emailQueue == nil {
		return ErrServiceUnavailable
	}
	// Fail fast when email delivery is unconfigured or disabled for the resolved tenant
	// instead of returning a misleading 200 OK while the async worker drops the send.
	if s.emailVerifier != nil && s.emailVerifier.HasSMTPConfigCheck() {
		if cfgErr := s.emailVerifier.CheckSMTPConfig(sendCtx); cfgErr != nil {
			if errors.Is(cfgErr, ErrEmailNotConfigured) {
				return ErrEmailNotConfigured
			}
			return ErrServiceUnavailable
		}
	}

	// Send verification code via queue with subsite SMTP/brand propagation
	return s.emailQueue.EnqueueVerifyCodeWithSubsite(subsiteID, user.Email, siteName, firstEmailLocale(locale))
}
