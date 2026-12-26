package service

import (
	"context"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service/email"
	subtotp "github.com/Wei-Shaw/sub2api/internal/service/totp"
)

// Vertical subpackage compatibility bridge: all TOTP enrollment, verification,
// login-session, and verification-budget domain logic lives in internal/service/totp
// while preserving 100% source compatibility for callers in package service
// (two_factor_policy.go, twofa_grant.go, crypto_security.go, twofa_admin_reset.go),
// handler, repository, wire, and sibling tests.

const (
	StepUpGrantTTL  = subtotp.StepUpGrantTTL
	totpSetupTTL    = subtotp.SetupTTL
	totpAttemptsTTL = subtotp.AttemptsTTL
	maxTotpAttempts = subtotp.MaxAttempts
)

var (
	ErrTotpNotEnabled      = subtotp.ErrTotpNotEnabled
	ErrTotpAlreadyEnabled  = subtotp.ErrTotpAlreadyEnabled
	ErrTotpNotSetup        = subtotp.ErrTotpNotSetup
	ErrTotpInvalidCode     = subtotp.ErrTotpInvalidCode
	ErrTotpSetupExpired    = subtotp.ErrTotpSetupExpired
	ErrTotpTooManyAttempts = subtotp.ErrTotpTooManyAttempts
	ErrVerifyCodeRequired  = subtotp.ErrVerifyCodeRequired
	ErrPasswordRequired    = subtotp.ErrPasswordRequired
	ErrTotpUnavailable     = subtotp.ErrTotpUnavailable
	ErrTotpCodeReplayed    = subtotp.ErrTotpCodeReplayed
)

type (
	SecretEncryptor              = subtotp.SecretEncryptor
	TotpSetupSession             = subtotp.TotpSetupSession
	PendingOAuthBindLoginSession = subtotp.PendingOAuthBindLoginSession
	SubsiteOAuthHandoffSession   = subtotp.SubsiteOAuthHandoffSession
	TotpStatus                   = subtotp.TotpStatus
	TotpSetupResponse            = subtotp.TotpSetupResponse
	VerificationMethod           = subtotp.VerificationMethod
)

// TotpCache defines cache operations for TOTP service.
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

// TotpLoginSession represents a pending 2FA login session.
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

// MaskEmail delegates to totp.MaskEmail.
func MaskEmail(email string) string {
	return subtotp.MaskEmail(email)
}

func generateRandomToken(byteLength int) (string, error) {
	return subtotp.GenerateRandomToken(byteLength)
}

func validateTotpCode(code, secret string, now time.Time) (int64, bool) {
	return subtotp.ValidateTotpCode(code, secret, now)
}

// ReserveAccountTOTPAttempt delegates to totp.ReserveAccountTOTPAttempt.
func ReserveAccountTOTPAttempt(ctx context.Context, userID int64, check func(context.Context, int64) (bool, time.Duration, error)) (context.Context, bool, time.Duration, error) {
	return subtotp.ReserveAccountTOTPAttempt(ctx, userID, check)
}

// LoginSessionMissingFactors 返回登录会话还缺哪些因子（保持 required 顺序）。
func LoginSessionMissingFactors(session *TotpLoginSession) []Factor {
	if session == nil {
		return nil
	}
	return MissingFactors(session.RequiredFactors, session.PassedFactors)
}

func factorsToStrings(factors []Factor) []string {
	if factors == nil {
		return nil
	}
	out := make([]string, len(factors))
	for i, f := range factors {
		out[i] = string(f)
	}
	return out
}

func stringsToFactors(values []string) []Factor {
	if values == nil {
		return nil
	}
	out := make([]Factor, len(values))
	for i, v := range values {
		out[i] = Factor(v)
	}
	return out
}

func toTotpLoginSession(s *TotpLoginSession) *subtotp.LoginSession {
	if s == nil {
		return nil
	}
	return &subtotp.LoginSession{
		UserID:             s.UserID,
		Email:              s.Email,
		TokenExpiry:        s.TokenExpiry,
		PendingOAuthBind:   s.PendingOAuthBind,
		SubsiteHandoff:     s.SubsiteHandoff,
		RequiredFactors:    factorsToStrings(s.RequiredFactors),
		PassedFactors:      factorsToStrings(s.PassedFactors),
		Decoy:              s.Decoy,
		DecoyPasswordProbe: s.DecoyPasswordProbe,
		DecoyScope:         s.DecoyScope,
		DecoyAccountID:     s.DecoyAccountID,
	}
}

func fromTotpLoginSession(s *subtotp.LoginSession) *TotpLoginSession {
	if s == nil {
		return nil
	}
	return &TotpLoginSession{
		UserID:             s.UserID,
		Email:              s.Email,
		TokenExpiry:        s.TokenExpiry,
		PendingOAuthBind:   s.PendingOAuthBind,
		SubsiteHandoff:     s.SubsiteHandoff,
		RequiredFactors:    stringsToFactors(s.RequiredFactors),
		PassedFactors:      stringsToFactors(s.PassedFactors),
		Decoy:              s.Decoy,
		DecoyPasswordProbe: s.DecoyPasswordProbe,
		DecoyScope:         s.DecoyScope,
		DecoyAccountID:     s.DecoyAccountID,
	}
}

func toTotpUserAccount(u *User) *subtotp.UserAccount {
	if u == nil {
		return nil
	}
	return &subtotp.UserAccount{
		ID:                  u.ID,
		Email:               u.Email,
		Role:                u.Role,
		Active:              u.IsActive(),
		Admin:               u.IsAdmin(),
		Deleted:             u.DeletedAt != nil,
		SubsiteID:           u.SubsiteID,
		OAuthVerifiedEmail:  IsOAuthVerifiedEmailUser(u),
		TotpEnabled:         u.TotpEnabled,
		TotpEnabledAt:       u.TotpEnabledAt,
		TotpSecretEncrypted: u.TotpSecretEncrypted,
		CheckPassword:       u.CheckPassword,
		Original:            u,
	}
}

func toTotpSubsiteTenantInfo(t *SubsiteTenant) *subtotp.SubsiteTenantInfo {
	if t == nil {
		return nil
	}
	tenant := t
	return &subtotp.SubsiteTenantInfo{
		ID:          tenant.ID,
		DisplayName: tenant.DisplayName(),
		Active:      tenant.IsActive(),
		AttachToContext: func(ctx context.Context) context.Context {
			return WithSubsiteTenant(ctx, tenant)
		},
	}
}

type totpUserRepoAdapter struct {
	repo UserRepository
}

func (a *totpUserRepoAdapter) GetByID(ctx context.Context, id int64) (*subtotp.UserAccount, error) {
	u, err := a.repo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return toTotpUserAccount(u), nil
}

type totpUserRepoBinderAdapter struct {
	totpUserRepoAdapter
	binder TotpAtomicBinder
}

func (a *totpUserRepoBinderAdapter) BindTotpIfDisabled(ctx context.Context, userID int64, encryptedSecret string) error {
	return a.binder.BindTotpIfDisabled(ctx, userID, encryptedSecret)
}

type totpUserRepoDisablerAdapter struct {
	totpUserRepoAdapter
	disabler TotpRoleConditionalDisabler
}

func (a *totpUserRepoDisablerAdapter) DisableTotpWithExpectedRole(ctx context.Context, userID int64, expectedRole string, expectedSecret *string) error {
	return a.disabler.DisableTotpWithExpectedRole(ctx, userID, expectedRole, expectedSecret)
}

type totpUserRepoFullAdapter struct {
	totpUserRepoAdapter
	binder   TotpAtomicBinder
	disabler TotpRoleConditionalDisabler
}

func (a *totpUserRepoFullAdapter) BindTotpIfDisabled(ctx context.Context, userID int64, encryptedSecret string) error {
	return a.binder.BindTotpIfDisabled(ctx, userID, encryptedSecret)
}

func (a *totpUserRepoFullAdapter) DisableTotpWithExpectedRole(ctx context.Context, userID int64, expectedRole string, expectedSecret *string) error {
	return a.disabler.DisableTotpWithExpectedRole(ctx, userID, expectedRole, expectedSecret)
}

func wrapTotpUserRepo(repo UserRepository) subtotp.UserReader {
	if repo == nil {
		return nil
	}
	base := totpUserRepoAdapter{repo: repo}
	binder, hasBinder := repo.(TotpAtomicBinder)
	disabler, hasDisabler := repo.(TotpRoleConditionalDisabler)
	switch {
	case hasBinder && hasDisabler:
		return &totpUserRepoFullAdapter{totpUserRepoAdapter: base, binder: binder, disabler: disabler}
	case hasBinder:
		return &totpUserRepoBinderAdapter{totpUserRepoAdapter: base, binder: binder}
	case hasDisabler:
		return &totpUserRepoDisablerAdapter{totpUserRepoAdapter: base, disabler: disabler}
	default:
		return &base
	}
}

type totpCacheAdapter struct {
	cache TotpCache
}

func (a *totpCacheAdapter) GetSetupSession(ctx context.Context, userID int64) (*TotpSetupSession, error) {
	return a.cache.GetSetupSession(ctx, userID)
}

func (a *totpCacheAdapter) SetSetupSession(ctx context.Context, userID int64, session *TotpSetupSession, ttl time.Duration) error {
	return a.cache.SetSetupSession(ctx, userID, session, ttl)
}

func (a *totpCacheAdapter) DeleteSetupSession(ctx context.Context, userID int64) error {
	return a.cache.DeleteSetupSession(ctx, userID)
}

func (a *totpCacheAdapter) GetLoginSession(ctx context.Context, tempToken string) (*subtotp.LoginSession, error) {
	sess, err := a.cache.GetLoginSession(ctx, tempToken)
	if err != nil {
		return nil, err
	}
	return toTotpLoginSession(sess), nil
}

func (a *totpCacheAdapter) SetLoginSession(ctx context.Context, tempToken string, session *subtotp.LoginSession, ttl time.Duration) error {
	return a.cache.SetLoginSession(ctx, tempToken, fromTotpLoginSession(session), ttl)
}

func (a *totpCacheAdapter) DeleteLoginSession(ctx context.Context, tempToken string) error {
	return a.cache.DeleteLoginSession(ctx, tempToken)
}

func (a *totpCacheAdapter) IncrementVerifyAttempts(ctx context.Context, userID int64) (int, error) {
	return a.cache.IncrementVerifyAttempts(ctx, userID)
}

func (a *totpCacheAdapter) GetVerifyAttempts(ctx context.Context, userID int64) (int, error) {
	return a.cache.GetVerifyAttempts(ctx, userID)
}

func (a *totpCacheAdapter) ClearVerifyAttempts(ctx context.Context, userID int64) error {
	return a.cache.ClearVerifyAttempts(ctx, userID)
}

func (a *totpCacheAdapter) SetStepUpGrant(ctx context.Context, userID int64, sessionKey string, factor string, ttl time.Duration) error {
	return a.cache.SetStepUpGrant(ctx, userID, sessionKey, Factor(factor), ttl)
}

func (a *totpCacheAdapter) HasStepUpGrant(ctx context.Context, userID int64, sessionKey string, factor string) (bool, error) {
	return a.cache.HasStepUpGrant(ctx, userID, sessionKey, Factor(factor))
}

func (a *totpCacheAdapter) StepUpGrantRemaining(ctx context.Context, userID int64, sessionKey string, factor string) (time.Duration, bool, error) {
	return a.cache.StepUpGrantRemaining(ctx, userID, sessionKey, Factor(factor))
}

func (a *totpCacheAdapter) MarkLoginCodeUsed(ctx context.Context, userID int64, codeDigest string, ttl time.Duration) (bool, error) {
	return a.cache.MarkLoginCodeUsed(ctx, userID, codeDigest, ttl)
}

type totpCacheWithRevokerAdapter struct {
	totpCacheAdapter
	revoker StepUpGrantRevoker
}

func (a *totpCacheWithRevokerAdapter) RevokeStepUpGrantsForUser(ctx context.Context, userID int64, sessionKeys []string) (int64, error) {
	return a.revoker.RevokeStepUpGrantsForUser(ctx, userID, sessionKeys)
}

func wrapTotpCache(cache TotpCache) subtotp.Cache {
	if cache == nil {
		return nil
	}
	base := totpCacheAdapter{cache: cache}
	if revoker, ok := any(cache).(StepUpGrantRevoker); ok {
		return &totpCacheWithRevokerAdapter{totpCacheAdapter: base, revoker: revoker}
	}
	return &base
}

type totpEmailAdapter struct {
	svc *email.EmailService
}

func (a *totpEmailAdapter) VerifyCode(ctx context.Context, emailAddr, code string) error {
	return a.svc.VerifyCode(ctx, emailAddr, code)
}

func (a *totpEmailAdapter) HasSMTPConfigCheck() bool {
	return a != nil && a.svc != nil && a.svc.SettingRepo() != nil
}

func (a *totpEmailAdapter) CheckSMTPConfig(ctx context.Context) error {
	_, err := a.svc.GetSMTPConfig(ctx)
	return err
}

type totpCryptoSecurityAdapter struct {
	svc *CryptoSecurityService
}

func (a *totpCryptoSecurityAdapter) Ready() bool {
	return a != nil && a.svc != nil && a.svc.ready()
}

func (a *totpCryptoSecurityAdapter) Digest(purpose string, userID int64, value string) string {
	return a.svc.digest(purpose, userID, value)
}

func (a *totpCryptoSecurityAdapter) CurrentAdmin(ctx context.Context, userID int64) (*subtotp.UserAccount, error) {
	u, err := a.svc.CurrentAdmin(ctx, userID)
	if err != nil {
		return nil, err
	}
	return toTotpUserAccount(u), nil
}

func (a *totpCryptoSecurityAdapter) Limit(ctx context.Context, userID int64, action string, max int, ttl time.Duration) error {
	return a.svc.limit(ctx, userID, action, max, ttl)
}

func (a *totpCryptoSecurityAdapter) LockSetup(ctx context.Context, userID int64) (func(), error) {
	return a.svc.lockSetup(ctx, userID)
}

func (a *totpCryptoSecurityAdapter) Consume(ctx context.Context, userID int64, counter int64, code string) error {
	return a.svc.consume(ctx, userID, counter, code)
}

func (a *totpCryptoSecurityAdapter) VerifyAdminRiskUser(ctx context.Context, userID int64, code string) (*subtotp.UserAccount, error) {
	u, err := a.svc.verifyAdminRiskUser(ctx, userID, code)
	if err != nil {
		return nil, err
	}
	return toTotpUserAccount(u), nil
}

type totpSubsiteResolverAdapter struct {
	svc *SubsiteService
}

func (a *totpSubsiteResolverAdapter) GetActiveTenantByID(ctx context.Context, subsiteID int64) (*subtotp.SubsiteTenantInfo, bool) {
	if a == nil || a.svc == nil {
		return nil, false
	}
	tenant, ok := a.svc.GetActiveTenantByID(ctx, subsiteID)
	if !ok || tenant == nil {
		return nil, false
	}
	return toTotpSubsiteTenantInfo(tenant), true
}

// TotpService wraps internal/service/totp.TotpService while preserving
// package-internal fields and sibling methods defined in two_factor_policy.go,
// twofa_grant.go, crypto_security.go, twofa_admin_reset.go, and wire.go.
type TotpService struct {
	userRepo          UserRepository
	encryptor         SecretEncryptor
	cache             TotpCache
	settingService    *SettingService
	emailService      *email.EmailService
	emailQueueService *email.EmailQueueService
	cryptoSecurity    *CryptoSecurityService
	// passkeys 用于判定「用户是否绑定了 Passkey 因子」。装配缺失时为 nil：
	// 视为该部署没有 Passkey 因子（旧部署行为），登录/step-up 只要求 TOTP。
	passkeys PasskeyRepository
	// personalAPIKeyRevoker 在关闭/重置 2FA 等高危安全状态变更时同步吊销个人接口密钥（uak_）。
	personalAPIKeyRevoker PersonalAPIKeyRevoker
	// subsiteService 用于在 TOTP 绑定二维码与验证码邮件中解析分站品牌与发信路由。
	subsiteService *SubsiteService
	// sessionFamilyLister 枚举用户活跃会话族 ID，供 TOTP 关闭/重置/重绑时同步撤销各会话 step-up 授权。
	sessionFamilyLister func(ctx context.Context, userID int64) []string
	// passwordLimiter 为 POST /user/totp/setup 的密码校验分支提供独立按用户失败预算
	// （totp_setup_password:verify:user:），严禁与 2fa:verify:user: 共用。
	passwordLimiter subtotp.PasswordAttemptLimiter
}

// NewTotpService creates a new TOTP service backed by internal/service/totp.
func NewTotpService(
	userRepo UserRepository,
	encryptor SecretEncryptor,
	cache TotpCache,
	settingService *SettingService,
	emailService *email.EmailService,
	emailQueueService *email.EmailQueueService,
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

func (s *TotpService) core() *subtotp.TotpService {
	if s == nil {
		return nil
	}
	var settings subtotp.SettingsReader
	if s.settingService != nil {
		settings = s.settingService
	}
	var emailVerifier subtotp.EmailVerifier
	if s.emailService != nil {
		emailVerifier = &totpEmailAdapter{svc: s.emailService}
	}
	var emailQueue subtotp.EmailQueue
	if s.emailQueueService != nil {
		emailQueue = s.emailQueueService
	}
	inner := subtotp.NewTotpService(
		wrapTotpUserRepo(s.userRepo),
		s.encryptor,
		wrapTotpCache(s.cache),
		settings,
		emailVerifier,
		emailQueue,
	)
	if s.cryptoSecurity != nil {
		inner.SetCryptoSecurity(&totpCryptoSecurityAdapter{svc: s.cryptoSecurity})
	}
	if s.personalAPIKeyRevoker != nil {
		inner.SetPersonalAPIKeyRevoker(s.personalAPIKeyRevoker)
	}
	if subSvc := s.resolveSubsiteService(); subSvc != nil {
		inner.SetSubsiteResolver(&totpSubsiteResolverAdapter{svc: subSvc})
	}
	if s.passwordLimiter != nil {
		inner.SetPasswordAttemptLimiter(s.passwordLimiter)
	}
	inner.SetRuntimeHooks(subtotp.RuntimeHooks{
		SubsiteTenantFromContext: func(ctx context.Context) (*subtotp.SubsiteTenantInfo, bool) {
			tenant, ok := SubsiteTenantFromContext(ctx)
			if !ok || tenant == nil {
				return nil, false
			}
			return toTotpSubsiteTenantInfo(tenant), true
		},
		WithoutSubsiteTenant:         WithoutSubsiteTenant,
		RevokeTwoFactorGrantsQuietly: s.revokeTwoFactorGrantsQuietly,
		ActiveSessionFamilyIDs:       s.sessionFamilyLister,
		ConsumeAdminApproval: func(ctx context.Context, userID int64, code string) (*subtotp.UserAccount, error) {
			if s.userRepo == nil || s.cache == nil {
				return nil, ErrAdmin2FAApprovalUnavailable
			}
			store, ok := s.cache.(Admin2FAApprovalStore)
			if !ok {
				return nil, ErrAdmin2FAApprovalUnavailable
			}
			verified, err := NewAdmin2FAApprovalService(s.userRepo, store).Consume(ctx, userID, code)
			if err != nil {
				return nil, err
			}
			return toTotpUserAccount(verified), nil
		},
	})
	return inner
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
	if sub := resolveSubsiteServiceFromEmailQueue(s.emailQueueService); sub != nil {
		return sub
	}
	return resolveSubsiteServiceFromEmail(s.emailService)
}

func (s *TotpService) resolveTotpIssuer(ctx context.Context, user *User) string {
	return s.core().ResolveTotpIssuer(ctx, toTotpUserAccount(user))
}

// SetPersonalAPIKeyRevoker 注入个人接口密钥吊销器，供 2FA 关闭/重置路径同步吊销 uak_。
func (s *TotpService) SetPersonalAPIKeyRevoker(revoker PersonalAPIKeyRevoker) {
	if s == nil {
		return
	}
	s.personalAPIKeyRevoker = revoker
}

// SetSessionFamilyLister 注入活跃会话族列举器，供 TOTP 关闭/恢复码重置/重绑时撤销全部会话的 step-up 授权。
func (s *TotpService) SetSessionFamilyLister(lister func(ctx context.Context, userID int64) []string) {
	if s == nil {
		return
	}
	s.sessionFamilyLister = lister
}

// SetPasswordAttemptLimiter 注入 TOTP 绑定密码校验的独立按用户失败预算器。
func (s *TotpService) SetPasswordAttemptLimiter(limiter APIKeyPasswordAttemptLimiter) {
	if s == nil {
		return
	}
	s.passwordLimiter = limiter
}

func (s *TotpService) revokePersonalAPIKeyQuietly(ctx context.Context, userID int64, reason string) {
	s.core().RevokePersonalAPIKeyQuietly(ctx, userID, reason)
}

func (s *TotpService) GetStatus(ctx context.Context, userID int64) (*TotpStatus, error) {
	return s.core().GetStatus(ctx, userID)
}

func (s *TotpService) InitiateSetup(ctx context.Context, userID int64, emailCode, password string) (*TotpSetupResponse, error) {
	return s.core().InitiateSetup(ctx, userID, emailCode, password)
}

func (s *TotpService) InitiateSetupForSession(ctx context.Context, userID int64, emailCode, password, sessionID string) (*TotpSetupResponse, error) {
	return s.core().InitiateSetupForSession(ctx, userID, emailCode, password, sessionID)
}

func (s *TotpService) initiateSetup(ctx context.Context, userID int64, emailCode, password, cryptoSession string, skipIdentity bool) (*TotpSetupResponse, error) {
	return s.core().InitiateSetupInternal(ctx, userID, emailCode, password, cryptoSession, skipIdentity)
}

func (s *TotpService) CompleteSetup(ctx context.Context, userID int64, totpCode, setupToken string) error {
	return s.core().CompleteSetup(ctx, userID, totpCode, setupToken)
}

func (s *TotpService) CompleteSetupForSession(ctx context.Context, userID int64, totpCode, setupToken, sessionID string) error {
	return s.core().CompleteSetupForSession(ctx, userID, totpCode, setupToken, sessionID)
}

func (s *TotpService) completeSetup(ctx context.Context, userID int64, code, token, binding string, consume func(int64) error) error {
	return s.core().CompleteSetupInternal(ctx, userID, code, token, binding, consume)
}

func (s *TotpService) Disable(ctx context.Context, userID int64, emailCode, password string, totpCodes ...string) error {
	return s.core().Disable(ctx, userID, emailCode, password, totpCodes...)
}

func (s *TotpService) DisableWithServerAuthorization(ctx context.Context, userID int64, code string) error {
	return s.core().DisableWithServerAuthorization(ctx, userID, code)
}

func (s *TotpService) VerifyCode(ctx context.Context, userID int64, code string) error {
	return s.core().VerifyCode(ctx, userID, code)
}

func (s *TotpService) VerifyLoginCode(ctx context.Context, userID int64, code string) (int64, error) {
	return s.core().VerifyLoginCode(ctx, userID, code)
}

func (s *TotpService) ConsumeLoginCode(ctx context.Context, userID, counter int64, code string) error {
	return s.core().ConsumeLoginCode(ctx, userID, counter, code)
}

func (s *TotpService) VerifyCodeOnce(ctx context.Context, userID int64, code string, consume func(int64) error) error {
	return s.core().VerifyCodeOnce(ctx, userID, code, consume)
}

func (s *TotpService) verifyCode(ctx context.Context, userID int64, code string, consume func(int64) error, consumeAdminCode bool) (*User, int64, error) {
	u, counter, err := s.core().VerifyCodeInternal(ctx, userID, code, consume, consumeAdminCode)
	if err != nil {
		return nil, counter, err
	}
	if u != nil {
		if orig, ok := u.Original.(*User); ok {
			return orig, counter, nil
		}
	}
	return nil, counter, ErrTotpUnavailable
}

func (s *TotpService) VerifyFreshCode(ctx context.Context, userID int64, code string) error {
	return s.core().VerifyFreshCode(ctx, userID, code)
}

func (s *TotpService) VerifyStepUp(ctx context.Context, userID int64, sessionKey, code string) (time.Duration, error) {
	return s.core().VerifyStepUp(ctx, userID, sessionKey, code)
}

func (s *TotpService) GrantStepUpForFactor(ctx context.Context, userID int64, sessionKey string, factor Factor) (time.Duration, error) {
	return s.core().GrantStepUpForFactor(ctx, userID, sessionKey, string(factor))
}

func (s *TotpService) HasStepUpGrant(ctx context.Context, userID int64, sessionKey string, factor Factor) (bool, error) {
	return s.core().HasStepUpGrant(ctx, userID, sessionKey, string(factor))
}

func (s *TotpService) StepUpGrantRemaining(ctx context.Context, userID int64, sessionKey string, factor Factor) (time.Duration, bool, error) {
	return s.core().StepUpGrantRemaining(ctx, userID, sessionKey, string(factor))
}

func (s *TotpService) RevokeStepUpGrantsForSessions(ctx context.Context, userID int64, sessionKeys []string) error {
	return s.core().RevokeStepUpGrantsForSessions(ctx, userID, sessionKeys)
}

func (s *TotpService) CreateLoginSession(ctx context.Context, userID int64, email string) (string, error) {
	return s.core().CreateLoginSession(ctx, userID, email)
}

func (s *TotpService) CreatePendingOAuthBindLoginSession(
	ctx context.Context,
	userID int64,
	email string,
	pendingSessionToken string,
	browserSessionKey string,
) (string, error) {
	return s.core().CreatePendingOAuthBindLoginSession(ctx, userID, email, pendingSessionToken, browserSessionKey)
}

func (s *TotpService) GetLoginSession(ctx context.Context, tempToken string) (*TotpLoginSession, error) {
	sess, err := s.core().GetLoginSession(ctx, tempToken)
	if err != nil {
		return nil, err
	}
	return fromTotpLoginSession(sess), nil
}

func (s *TotpService) DeleteLoginSession(ctx context.Context, tempToken string) error {
	return s.core().DeleteLoginSession(ctx, tempToken)
}

func (s *TotpService) SetLoginSessionSubsiteHandoff(ctx context.Context, tempToken string, handoff *SubsiteOAuthHandoffSession) error {
	return s.core().SetLoginSessionSubsiteHandoff(ctx, tempToken, handoff)
}

func (s *TotpService) CreateLoginSessionForFactors(
	ctx context.Context,
	userID int64,
	email string,
	required, passed []Factor,
	pendingOAuthBind ...*PendingOAuthBindLoginSession,
) (string, error) {
	return s.core().CreateLoginSessionForFactors(ctx, userID, email, factorsToStrings(required), factorsToStrings(passed), pendingOAuthBind...)
}

func (s *TotpService) CreateDecoyLoginSession(
	ctx context.Context,
	email string,
	factors []Factor,
	passwordProbe string,
	scope int64,
	accountID int64,
) (string, error) {
	return s.core().CreateDecoyLoginSession(ctx, email, factorsToStrings(factors), passwordProbe, scope, accountID)
}

func (s *TotpService) MarkLoginFactorPassed(
	ctx context.Context,
	tempToken string,
	factor Factor,
) (*TotpLoginSession, error) {
	sess, err := s.core().MarkLoginFactorPassed(ctx, tempToken, string(factor))
	if err != nil {
		return nil, err
	}
	return fromTotpLoginSession(sess), nil
}

func (s *TotpService) IsTotpEnabledForUser(ctx context.Context, userID int64) (bool, error) {
	return s.core().IsTotpEnabledForUser(ctx, userID)
}

func (s *TotpService) GetVerificationMethod(ctx context.Context, userID int64, operation ...string) (*VerificationMethod, error) {
	return s.core().GetVerificationMethod(ctx, userID, operation...)
}

func (s *TotpService) SendVerifyCode(ctx context.Context, userID int64, locale ...string) error {
	return s.core().SendVerifyCode(ctx, userID, locale...)
}
