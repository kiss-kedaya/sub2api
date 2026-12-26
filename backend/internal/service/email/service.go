package email

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"math/big"
	"net"
	"net/smtp"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
)

var (
	ErrEmailNotConfigured    = infraerrors.ServiceUnavailable("EMAIL_NOT_CONFIGURED", "email service not configured")
	ErrInvalidVerifyCode     = infraerrors.BadRequest("INVALID_VERIFY_CODE", "invalid or expired verification code")
	ErrVerifyCodeTooFrequent = infraerrors.TooManyRequests("VERIFY_CODE_TOO_FREQUENT", "please wait before requesting a new code")
	ErrVerifyCodeMaxAttempts = infraerrors.TooManyRequests("VERIFY_CODE_MAX_ATTEMPTS", "too many failed attempts, please request a new code")

	// Password reset errors
	ErrInvalidResetToken          = infraerrors.BadRequest("INVALID_RESET_TOKEN", "invalid or expired password reset token")
	ErrPasswordResetDisabled      = infraerrors.Forbidden("PASSWORD_RESET_DISABLED", "password reset is not enabled")
	ErrPayoutVerifyPurposeInvalid = infraerrors.BadRequest("PAYOUT_VERIFY_PURPOSE_INVALID", "invalid payout verification purpose")
	ErrPayoutEmailUnavailable     = ErrSubsitePayoutEmailUnavailable
)

// EmailCache defines cache operations for email service
type EmailCache interface {
	GetVerificationCode(ctx context.Context, email string) (*VerificationCodeData, error)
	SetVerificationCode(ctx context.Context, email string, data *VerificationCodeData, ttl time.Duration) error
	DeleteVerificationCode(ctx context.Context, email string) error

	// Notify email verification code methods
	GetNotifyVerifyCode(ctx context.Context, email string) (*VerificationCodeData, error)
	SetNotifyVerifyCode(ctx context.Context, email string, data *VerificationCodeData, ttl time.Duration) error
	DeleteNotifyVerifyCode(ctx context.Context, email string) error

	// Password reset token methods
	GetPasswordResetToken(ctx context.Context, email string) (*PasswordResetTokenData, error)
	SetPasswordResetToken(ctx context.Context, email string, data *PasswordResetTokenData, ttl time.Duration) error
	DeletePasswordResetToken(ctx context.Context, email string) error

	// Password reset email cooldown methods
	// Returns true if in cooldown period (email was sent recently)
	IsPasswordResetEmailInCooldown(ctx context.Context, email string) bool
	SetPasswordResetEmailCooldown(ctx context.Context, email string, ttl time.Duration) error

	// Notify code rate limiting per user
	IncrNotifyCodeUserRate(ctx context.Context, userID int64, window time.Duration) (int64, error)
	GetNotifyCodeUserRate(ctx context.Context, userID int64) (int64, error)
}

// VerificationCodeData represents verification code data
type VerificationCodeData struct {
	Code          string
	Attempts      int
	CreatedAt     time.Time
	ExpiresAt     time.Time // absolute expiry; used to preserve remaining TTL when updating attempts
	TriedRelayIDs []string  `json:"tried_relay_ids,omitempty"`
}

// PasswordResetTokenData represents password reset token data
type PasswordResetTokenData struct {
	Token         string
	CreatedAt     time.Time
	TriedRelayIDs []string `json:"tried_relay_ids,omitempty"`
	// AdminIssued marks tokens minted by an authenticated platform admin or
	// subsite owner so /reset-password can consume them even when public
	// self-service password reset is disabled (email_verify_enabled=false).
	AdminIssued bool `json:"admin_issued,omitempty"`
}

// maxTrackedTriedRelays covers the full supported relay pool (20 additional
// relays plus Primary SMTP) so resends exhaust all untried relays before wrapping.
const (
	maxTrackedTriedRelays    = maxSMTPRelaysCount + 1
	emailCacheCleanupTimeout = 5 * time.Second
)

// triedRelayHistoryUpdater is optionally implemented by caches that can
// atomically record a delivered relay ID on an active credential entry ONLY
// while the stored credential still matches (preserving Attempts and TTL, and
// never recreating a deleted/consumed entry).
type triedRelayHistoryUpdater interface {
	AppendVerificationCodeTriedRelay(ctx context.Context, email, expectedCode, relayID string, maxTracked int) error
	AppendPasswordResetTokenTriedRelay(ctx context.Context, email, expectedToken, relayID string, maxTracked int) error
}

func (s *EmailService) rollbackVerificationCodeOnSendFailure(ctx context.Context, cacheKey string, existing *VerificationCodeData, sendErr error) {
	if s == nil || s.cache == nil || sendErr == nil || IsAmbiguousSMTPSubmissionError(sendErr) {
		return
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), emailCacheCleanupTimeout)
	defer cancel()
	if existing != nil {
		if remaining := time.Until(existing.ExpiresAt); remaining > 0 {
			_ = s.cache.SetVerificationCode(cleanupCtx, cacheKey, existing, remaining)
			return
		}
	}
	_ = s.cache.DeleteVerificationCode(cleanupCtx, cacheKey)
}

func (s *EmailService) recordVerificationCodeDeliveredRelay(ctx context.Context, cacheKey, expectedCode, deliveredRelayID string) {
	normRelay := strings.ToLower(strings.TrimSpace(deliveredRelayID))
	if s == nil || s.cache == nil || expectedCode == "" || normRelay == "" {
		return
	}
	updater, ok := s.cache.(triedRelayHistoryUpdater)
	if !ok {
		return
	}
	updateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), emailCacheCleanupTimeout)
	defer cancel()
	_ = updater.AppendVerificationCodeTriedRelay(updateCtx, cacheKey, expectedCode, normRelay, maxTrackedTriedRelays)
}

func (s *EmailService) recordPasswordResetTokenDeliveredRelay(ctx context.Context, email, expectedToken, deliveredRelayID string) {
	normRelay := strings.ToLower(strings.TrimSpace(deliveredRelayID))
	if s == nil || s.cache == nil || expectedToken == "" || normRelay == "" {
		return
	}
	updater, ok := s.cache.(triedRelayHistoryUpdater)
	if !ok {
		return
	}
	updateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), emailCacheCleanupTimeout)
	defer cancel()
	_ = updater.AppendPasswordResetTokenTriedRelay(updateCtx, email, expectedToken, normRelay, maxTrackedTriedRelays)
}

const (
	VerifyCodeTTL                   = 15 * time.Minute
	VerifyCodeCooldown              = 1 * time.Minute
	MaxVerifyCodeAttempts           = 5
	SubsitePayoutVerifyCodeTTL      = 10 * time.Minute
	subsitePayoutVerifyCodeCooldown = 1 * time.Minute

	SubsitePayoutVerifyCodeCooldownSeconds = int(subsitePayoutVerifyCodeCooldown / time.Second)
	SubsitePayoutVerifyCodeTTLSeconds      = int(SubsitePayoutVerifyCodeTTL / time.Second)

	PayoutVerifyCodeTTL             = SubsitePayoutVerifyCodeTTL
	PayoutVerifyCodeCooldownSeconds = SubsitePayoutVerifyCodeCooldownSeconds
	PayoutVerifyCodeTTLSeconds      = SubsitePayoutVerifyCodeTTLSeconds

	PayoutVerifyPurposeAccount  = "payout_account"
	PayoutVerifyPurposeWithdraw = "payout_withdraw"

	// Password reset token settings
	passwordResetTokenTTL = 30 * time.Minute

	// Password reset email cooldown (prevent email bombing)
	passwordResetEmailCooldown = 30 * time.Second
)

// SMTPConfig SMTP/邮件通道配置（支持标准 SMTP 与 Cloudflare Email Service REST API）
type SMTPConfig struct {
	Provider  string
	AccountID string
	Host      string
	Port      int
	Username  string
	Password  string
	From      string
	FromName  string
	UseTLS    bool
}

// EmailService 邮件服务
type EmailService struct {
	settingRepo           SettingRepository
	cache                 EmailCache
	notificationSender    NotificationSender
	subsiteSecurityReader SubsiteSMTPConfigReader
	subsiteResolver       SubsiteTenantResolver
	hooks                 HostHooks

	configCacheMu  sync.RWMutex
	configCache    *smtpPoolSnapshot
	configCacheGen uint64
	relayPoolOnce  sync.Once
	relayPool      *smtpRelayPool
	rateGuardOnce  sync.Once
	rateGuard      *RateGuard
}

// NewEmailService 创建邮件服务实例
func NewEmailService(settingRepo SettingRepository, cache EmailCache) *EmailService {
	return &EmailService{
		settingRepo: settingRepo,
		cache:       cache,
	}
}

// SetHostHooks attaches host-level context adapters.
func (s *EmailService) SetHostHooks(hooks HostHooks) {
	if s == nil {
		return
	}
	s.hooks = hooks
}

// SetNotificationSender attaches template-based notification email delivery.
func (s *EmailService) SetNotificationSender(sender NotificationSender) {
	if s == nil {
		return
	}
	s.notificationSender = sender
}

// SetSubsiteSecurityReader attaches per-subsite SMTP configuration lookup.
func (s *EmailService) SetSubsiteSecurityReader(reader SubsiteSMTPConfigReader) {
	if s == nil {
		return
	}
	s.subsiteSecurityReader = reader
}

// SetSubsiteTenantResolver attaches active subsite tenant resolution.
func (s *EmailService) SetSubsiteTenantResolver(resolver SubsiteTenantResolver) {
	if s == nil {
		return
	}
	s.subsiteResolver = resolver
}

// SettingRepo returns the configured SettingRepository, or nil when s is nil.
func (s *EmailService) SettingRepo() SettingRepository {
	if s == nil {
		return nil
	}
	return s.settingRepo
}

// Cache returns the configured EmailCache, or nil when s is nil.
func (s *EmailService) Cache() EmailCache {
	if s == nil {
		return nil
	}
	return s.cache
}

// SubsiteSecurityReader returns the attached per-subsite SMTP reader, or nil.
func (s *EmailService) SubsiteSecurityReader() SubsiteSMTPConfigReader {
	if s == nil {
		return nil
	}
	return s.subsiteSecurityReader
}

// NotificationSender returns the attached notification email sender, or nil.
func (s *EmailService) NotificationSender() NotificationSender {
	if s == nil {
		return nil
	}
	return s.notificationSender
}

// SubsiteTenantResolver returns the effective active subsite tenant resolver, or nil.
func (s *EmailService) SubsiteTenantResolver() SubsiteTenantResolver {
	return s.resolveSubsiteTenantResolver()
}

func (s *EmailService) resolveSubsiteTenantResolver() SubsiteTenantResolver {
	if s == nil {
		return nil
	}
	if s.subsiteResolver != nil {
		return s.subsiteResolver
	}
	if s.notificationSender != nil {
		return s.notificationSender.SubsiteTenantResolver()
	}
	return nil
}

// ResolveSiteNameForUser resolves the display site name for userID (preferring
// active subsite branding when the user belongs to a subsite).
func (s *EmailService) ResolveSiteNameForUser(ctx context.Context, userID int64, fallbackSettingRepo SettingRepository) string {
	var subResolver SubsiteTenantResolver
	var ownRepo SettingRepository
	if s != nil {
		subResolver = s.resolveSubsiteTenantResolver()
		ownRepo = s.settingRepo
	}
	if userID > 0 && subResolver != nil {
		if _, tenant, ok := subResolver.ResolveActiveTenantByUserID(ctx, userID); ok && tenant.Active {
			if name := strings.TrimSpace(tenant.DisplayName); name != "" {
				return name
			}
			return DefaultSiteName
		}
		return resolveMainSiteNameFromRepo(s.withoutSubsiteTenant(ctx), firstNonNilSettingRepo(fallbackSettingRepo, ownRepo))
	}
	if tenant, ok := s.subsiteTenantFromContext(ctx); ok && tenant.Active {
		if name := strings.TrimSpace(tenant.DisplayName); name != "" {
			return name
		}
		return DefaultSiteName
	}
	return resolveMainSiteNameFromRepo(ctx, firstNonNilSettingRepo(fallbackSettingRepo, ownRepo))
}

func firstNonNilSettingRepo(repos ...SettingRepository) SettingRepository {
	for _, r := range repos {
		if r != nil {
			return r
		}
	}
	return nil
}

func resolveMainSiteNameFromRepo(ctx context.Context, repo SettingRepository) string {
	if repo == nil {
		return DefaultSiteName
	}
	if name, err := repo.GetValue(ctx, SettingKeySiteName); err == nil && strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	return DefaultSiteName
}

// ApplySubsiteSMTPFromName clones cfg and overrides/defaults FromName with the
// active subsite tenant's brand name (or domain) so emails sent to subsite users
// never expose the main platform's SMTP From display name.
func ApplySubsiteSMTPFromName(tenant SubsiteTenantInfo, ok bool, cfg *SMTPConfig, forceOverride bool) *SMTPConfig {
	if cfg == nil {
		return nil
	}
	if !ok || !tenant.Active {
		return cfg
	}
	subsiteDisplay := SanitizeEmailHeader(tenant.DisplayName)
	if !forceOverride {
		if strings.TrimSpace(cfg.FromName) != "" || subsiteDisplay == "" {
			return cfg
		}
		cp := *cfg
		cp.FromName = subsiteDisplay
		return &cp
	}
	cp := *cfg
	cp.FromName = subsiteDisplay
	if subsiteDisplay == "" {
		if parsed, err := ParseSMTPAddress(cp.From, "from"); err == nil && parsed != nil {
			cp.From = parsed.Address
		}
	}
	return &cp
}

func (s *EmailService) applySubsiteSMTPFromName(ctx context.Context, cfg *SMTPConfig, forceOverride bool) *SMTPConfig {
	tenant, ok := s.subsiteTenantFromContext(ctx)
	return ApplySubsiteSMTPFromName(tenant, ok, cfg, forceOverride)
}

// FirstEmailLocale returns the first trimmed locale hint from locales, if any.
func FirstEmailLocale(locales []string) string {
	if len(locales) == 0 {
		return ""
	}
	return strings.TrimSpace(locales[0])
}

// EmailRecipientName extracts the local-part display name from an email address.
func EmailRecipientName(email string) string {
	trimmed := strings.TrimSpace(email)
	if trimmed == "" {
		return ""
	}
	if at := strings.Index(trimmed, "@"); at > 0 {
		return trimmed[:at]
	}
	return trimmed
}

// IsConfigured reports whether this email transport config has the minimum fields
// required to send mail (either SMTP host or Cloudflare Account ID + API token + sender).
func (c *SMTPConfig) IsConfigured() bool {
	if c == nil {
		return false
	}
	if NormalizeEmailRelayProvider(c.Provider) == EmailRelayProviderCloudflare {
		return IsValidCloudflareAccountID(c.AccountID) &&
			strings.TrimSpace(c.Password) != "" &&
			strings.TrimSpace(c.From) != ""
	}
	return strings.TrimSpace(c.Host) != ""
}

// GetSMTPConfig 从数据库获取SMTP配置（分站上下文下优先解析分站自定义配置，未配置或被超管禁用时回退平台默认 SMTP）
func (s *EmailService) GetSMTPConfig(ctx context.Context) (*SMTPConfig, error) {
	if tenant, ok := s.subsiteTenantFromContext(ctx); ok && tenant.Active && s != nil && s.subsiteSecurityReader != nil {
		mode, subCfg, adminDisabled, err := s.subsiteSecurityReader.GetSMTPConfig(ctx, tenant.ID)
		if err != nil {
			return nil, fmt.Errorf("get subsite smtp settings: %w", err)
		}
		if !adminDisabled {
			switch mode {
			case SubsiteSMTPModeDisabled:
				return nil, ErrEmailNotConfigured
			case SubsiteSMTPModeCustom:
				if subCfg.IsConfigured() {
					return s.applySubsiteSMTPFromName(ctx, subCfg, false), nil
				}
			}
		}
	}
	cfg, err := s.getPlatformSMTPConfig(ctx)
	if err != nil {
		return nil, err
	}
	return s.applySubsiteSMTPFromName(ctx, cfg, true), nil
}

func (s *EmailService) getPlatformSMTPConfig(ctx context.Context) (*SMTPConfig, error) {
	snap, err := s.getPlatformSMTPPool(ctx)
	if err != nil {
		return nil, err
	}
	if snap.primary != nil && strings.TrimSpace(snap.primary.Host) != "" {
		cp := *snap.primary
		return &cp, nil
	}
	effective := buildEffectiveSMTPRelays(snap, false)
	if len(effective) > 0 {
		return effective[0].toSMTPConfig(snap.primary), nil
	}
	return nil, ErrEmailNotConfigured
}

// IsPlatformEmailDeliveryConfigured reports whether at least one platform email
// delivery channel (primary SMTP, enabled SMTP relay, or Cloudflare auth relay)
// is configured and usable for sending verification codes.
func (s *EmailService) IsPlatformEmailDeliveryConfigured(ctx context.Context) bool {
	if s == nil || s.cache == nil {
		return false
	}
	if s.settingRepo == nil {
		return s.notificationSender != nil
	}
	snap, err := s.getPlatformSMTPPool(s.withoutSubsiteTenant(ctx))
	if err != nil || snap == nil {
		return false
	}
	if snap.primary != nil && strings.TrimSpace(snap.primary.Host) != "" {
		return true
	}
	return len(buildEffectiveSMTPRelays(snap, false)) > 0
}

// SendEmail 发送邮件（使用数据库中保存的配置；平台默认路径走多 SMTP 中继池调度与自动故障转移）
func (s *EmailService) SendEmail(ctx context.Context, to, subject, body string) error {
	if tenant, ok := s.subsiteTenantFromContext(ctx); ok && tenant.Active && s != nil && s.subsiteSecurityReader != nil {
		mode, subCfg, adminDisabled, err := s.subsiteSecurityReader.GetSMTPConfig(ctx, tenant.ID)
		if err != nil {
			return fmt.Errorf("get subsite smtp settings: %w", err)
		}
		if !adminDisabled {
			switch mode {
			case SubsiteSMTPModeDisabled:
				return ErrEmailNotConfigured
			case SubsiteSMTPModeCustom:
				if subCfg.IsConfigured() {
					return s.SendEmailWithConfigContext(ctx, s.applySubsiteSMTPFromName(ctx, subCfg, false), to, subject, body)
				}
			}
		}
	}
	return s.SendViaPlatformPool(ctx, to, subject, body)
}

const smtpDialTimeout = 10 * time.Second
const smtpIOTimeout = 20 * time.Second

// ErrSMTPTargetBlocked 表示目标命中了 SMTP 出站的 SSRF 策略。
// 对外只回一句固定文案，绝不透出源端口 / 目标地址 / 失败细节。
var ErrSMTPTargetBlocked = errors.New("smtp target blocked by outbound policy")

// errSMTPSecurityBlocked 保留包内短名，内部判定用。
var errSMTPSecurityBlocked = ErrSMTPTargetBlocked

// SMTPAllowPrivateTargetsFlag 只由测试打开（见 SetSMTPAllowPrivateTargetsForTest）。
// 生产恒为 false：SMTP 测试/发信必须走公网主机，否则等于给了一个
// 任意 host:port 的 TCP 探测原语。
var SMTPAllowPrivateTargetsFlag atomic.Bool

// SetSMTPAllowPrivateTargetsForTest 仅供单元测试放行 127.0.0.1 上的假 SMTP 服务器。
func SetSMTPAllowPrivateTargetsForTest(allow bool) {
	SMTPAllowPrivateTargetsFlag.Store(allow)
}

// SendEmailWithConfig 使用指定配置发送邮件
func (s *EmailService) SendEmailWithConfig(config *SMTPConfig, to, subject, body string) error {
	return s.SendEmailWithConfigContext(context.Background(), config, to, subject, body)
}

// SendEmailWithConfigContext 使用指定配置与上下文发送邮件（SMTP 强制走 urlvalidator.NewSafeDialContext，Cloudflare 走官方 REST API）
func (s *EmailService) SendEmailWithConfigContext(ctx context.Context, config *SMTPConfig, to, subject, body string) error {
	if config != nil && NormalizeEmailRelayProvider(config.Provider) == EmailRelayProviderCloudflare {
		return s.sendViaCloudflareEmailAPI(ctx, config, to, subject, body)
	}
	if config != nil {
		if tenant, ok := s.subsiteTenantFromContext(ctx); ok && tenant.Active {
			if err := ValidateSMTPNoCRLF(config.Host, config.Username, config.From, config.FromName, to, subject); err != nil {
				return err
			}
		}
	}
	message, err := buildSMTPMessage(config, to, subject, body)
	if err != nil {
		return err
	}

	client, err := s.connectSMTP(ctx, config)
	if err != nil {
		if IsSMTPSecurityRejection(err) {
			return ErrSMTPTargetBlocked
		}
		return err
	}
	defer func() { _ = client.Close() }()

	auth := smtp.PlainAuth("", config.Username, config.Password, config.Host)
	if err = client.Auth(auth); err != nil {
		return fmt.Errorf("smtp auth: %w", err)
	}
	if err = client.Mail(message.envelopeFrom); err != nil {
		return fmt.Errorf("smtp mail: %w", err)
	}
	if err = client.Rcpt(message.envelopeTo); err != nil {
		return fmt.Errorf("smtp rcpt: %w", err)
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp data: %w", err)
	}
	if _, err = w.Write(message.data); err != nil {
		return fmt.Errorf("write msg: %w", err)
	}
	if err = w.Close(); err != nil {
		// Only an explicit negative SMTP completion reply (4xx/5xx) confirms the
		// message was rejected and makes failover safe. Transport errors (EOF/timeout/reset)
		// or unexpected positive 2xx/3xx codes remain ambiguous because the relay may
		// already have queued the message (preventing duplicate delivery).
		var tpErr *textproto.Error
		if errors.As(err, &tpErr) && tpErr != nil && tpErr.Code >= 400 && tpErr.Code < 600 {
			return fmt.Errorf("close writer: %w", err)
		}
		return smtpAmbiguousSubmissionError{err: fmt.Errorf("close writer: %w", err)}
	}
	// Email is sent successfully after w.Close(), ignore Quit errors
	// Some SMTP servers return non-standard responses on QUIT
	_ = client.Quit()
	return nil
}

// smtpTestRootCAs 仅供单元测试注入自签 CA，生产环境始终为 nil（走系统信任链）。
var smtpTestRootCAs *x509.CertPool

// SetSMTPTestRootCAsForTest replaces the SMTP TLS test root CA pool and returns the previous value.
func SetSMTPTestRootCAsForTest(pool *x509.CertPool) *x509.CertPool {
	prev := smtpTestRootCAs
	smtpTestRootCAs = pool
	return prev
}

func smtpTLSConfig(host string) *tls.Config {
	return &tls.Config{
		ServerName: host,
		// 强制 TLS 1.2+，避免协议降级导致的弱加密风险。
		MinVersion: tls.VersionTLS12,
		RootCAs:    smtpTestRootCAs,
	}
}

// smtpTestDialHook is an optional test-only dial override used by unit tests
// to redirect well-known ports (such as 587/25) to local ephemeral fake SMTP listeners.
var (
	smtpTestDialHookMu sync.RWMutex
	smtpTestDialHook   func(ctx context.Context, addr string) (net.Conn, error)
)

var (
	errSMTPStartTLSNotSupported = errors.New("smtp server does not support STARTTLS")
	// smtpGreetingProbeTimeout bounds the initial plaintext banner read when probing
	// STARTTLS-first on ports 587/25 so an implicit-TLS server waiting for ClientHello
	// fails over quickly instead of blocking for the full smtpIOTimeout.
	smtpGreetingProbeTimeout = 3 * time.Second
)

type smtpGreetingError struct {
	err error
}

func (e smtpGreetingError) Error() string { return e.err.Error() }
func (e smtpGreetingError) Unwrap() error { return e.err }

type smtpAmbiguousSubmissionError struct {
	err error
}

func (e smtpAmbiguousSubmissionError) Error() string { return e.err.Error() }
func (e smtpAmbiguousSubmissionError) Unwrap() error { return e.err }

// IsAmbiguousSMTPSubmissionError reports whether err represents a post-DATA
// submission error where the relay may already have queued the email.
func IsAmbiguousSMTPSubmissionError(err error) bool {
	var amb smtpAmbiguousSubmissionError
	return errors.As(err, &amb)
}

// connectSMTP 按配置建立 SMTP 会话，发送与测试连接共用此路径，
// 保证"测试连接成功 ⇔ 实际发信可用"：
//   - UseTLS=true 且端口为 587/25：优先明文建连 + 强制 STARTTLS（避免向提交端口先发
//     TLS ClientHello 触发 improper command pipelining）；初始问候使用短超时探测，
//     仅在读取明文问候语失败时回落隐式 TLS。服务器明确不支持 STARTTLS 时直接报错，绝不明文继续。
//   - UseTLS=true 且端口为 465 或其他端口：先尝试隐式 TLS；若服务器以明文应答
//     （RecordHeaderError），自动改走"明文连接 + 强制 STARTTLS"。
//   - UseTLS=false：明文连接后若服务器支持 STARTTLS 则机会式升级，
//     与 smtp.SendMail 的默认行为一致。
func (s *EmailService) connectSMTP(ctx context.Context, config *SMTPConfig) (*smtp.Client, error) {
	addr := fmt.Sprintf("%s:%d", config.Host, config.Port)
	tlsConfig := smtpTLSConfig(config.Host)

	if config.UseTLS {
		if config.Port == 587 || config.Port == 25 {
			client, err := s.connectSMTPStartTLS(ctx, addr, config.Host, tlsConfig, true, smtpGreetingProbeTimeout)
			if err == nil {
				return client, nil
			}
			if IsSMTPSecurityRejection(err) {
				return nil, ErrSMTPTargetBlocked
			}
			// Only fall back to implicit TLS if reading the plaintext SMTP banner failed
			// (e.g. a server on port 587 configured for implicit TLS). Never fall back
			// when the server spoke plaintext SMTP without STARTTLS or when dial/STARTTLS failed.
			var greetErr smtpGreetingError
			if !errors.As(err, &greetErr) {
				return nil, err
			}
			conn, tlsErr := smtpDialTLS(ctx, addr, config.Host, tlsConfig)
			if tlsErr == nil {
				return newSMTPClient(conn, config.Host)
			}
			if IsSMTPSecurityRejection(tlsErr) {
				return nil, ErrSMTPTargetBlocked
			}
			// If the implicit-TLS retry received a plaintext banner (RecordHeaderError),
			// the endpoint really speaks plaintext+STARTTLS with a slow greeting banner
			// (> smtpGreetingProbeTimeout). Retry mandatory STARTTLS with the normal I/O deadline.
			var recordErr tls.RecordHeaderError
			if errors.As(tlsErr, &recordErr) {
				return s.connectSMTPStartTLS(ctx, addr, config.Host, tlsConfig, true, 0)
			}
			return nil, err
		}

		conn, err := smtpDialTLS(ctx, addr, config.Host, tlsConfig)
		if err == nil {
			return newSMTPClient(conn, config.Host)
		}
		// 拨号层拒绝（私网/黑名单）直接返回，不要回落明文重连，
		// 否则一次探测会向被拒目标发出两次连接。
		if IsSMTPSecurityRejection(err) {
			return nil, ErrSMTPTargetBlocked
		}
		// 非 TLS 拒绝（如 SMTP 先发问候语导致的 RecordHeaderError）才回落 STARTTLS。
		var recordErr tls.RecordHeaderError
		if !errors.As(err, &recordErr) {
			return nil, fmt.Errorf("tls dial: %w", err)
		}
		return s.connectSMTPStartTLS(ctx, addr, config.Host, tlsConfig, true, 0)
	}

	return s.connectSMTPStartTLS(ctx, addr, config.Host, tlsConfig, false, 0)
}

// SMTPSafeDial dials addr through the outbound SSRF policy (unless a test hook is installed).
func SMTPSafeDial(ctx context.Context, addr string) (net.Conn, error) {
	smtpTestDialHookMu.RLock()
	hook := smtpTestDialHook
	smtpTestDialHookMu.RUnlock()
	if hook != nil {
		return hook(ctx, addr)
	}

	safeDial := urlvalidator.NewSafeDialContext(urlvalidator.OutboundPolicy{
		AllowPrivate: SMTPAllowPrivateTargetsFlag.Load(),
	})
	dialCtx := ctx
	if dialCtx == nil {
		dialCtx = context.Background()
	}
	dialCtx, cancel := context.WithTimeout(dialCtx, smtpDialTimeout)
	defer cancel()
	conn, err := safeDial(dialCtx, "tcp", addr)
	if err != nil {
		if urlvalidator.IsOutboundTargetRejected(err) || IsSMTPSecurityRejection(err) {
			return nil, ErrSMTPTargetBlocked
		}
		return nil, err
	}
	return conn, nil
}

// smtpDialTLS 做隐式 TLS（465 语义）。先通过 urlvalidator.NewSafeDialContext 建底层连接，再手工握手。
func smtpDialTLS(ctx context.Context, addr, host string, tlsConfig *tls.Config) (net.Conn, error) {
	conn, err := SMTPSafeDial(ctx, addr)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(smtpDialTimeout))
	tlsConn := tls.Client(conn, tlsConfig)
	hsCtx := ctx
	if hsCtx == nil {
		hsCtx = context.Background()
	}
	hsCtx, cancel := context.WithTimeout(hsCtx, smtpDialTimeout)
	defer cancel()
	if err := tlsConn.HandshakeContext(hsCtx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return tlsConn, nil
}

// IsSMTPSecurityRejection 判断错误是否来自 SSRF 策略拒绝。
func IsSMTPSecurityRejection(err error) bool {
	return errors.Is(err, errSMTPSecurityBlocked) || urlvalidator.IsOutboundTargetRejected(err)
}

// connectSMTPStartTLS 建立明文连接并按需升级 STARTTLS。
// mandatory 为 true 时服务器必须支持 STARTTLS，否则报错。
// greetingTimeout > 0 时仅用于初始 220 问候探测，收到问候后立即恢复正常 smtpIOTimeout。
func (s *EmailService) connectSMTPStartTLS(ctx context.Context, addr, host string, tlsConfig *tls.Config, mandatory bool, greetingTimeout time.Duration) (*smtp.Client, error) {
	conn, err := SMTPSafeDial(ctx, addr)
	if err != nil {
		if IsSMTPSecurityRejection(err) {
			return nil, ErrSMTPTargetBlocked
		}
		return nil, fmt.Errorf("smtp dial: %w", err)
	}
	client, err := newSMTPClientWithGreetingTimeout(conn, host, greetingTimeout)
	if err != nil {
		return nil, smtpGreetingError{err: err}
	}
	// Explicitly run EHLO/HELO before checking STARTTLS extension so temporary
	// greeting negotiation failures (e.g. 421/451) are preserved instead of
	// being misreported as STARTTLS unsupported.
	if err := client.Hello("localhost"); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("smtp hello: %w", err)
	}
	if ok, _ := client.Extension("STARTTLS"); !ok {
		if mandatory {
			_ = client.Close()
			return nil, errSMTPStartTLSNotSupported
		}
		return client, nil
	}
	if err := client.StartTLS(tlsConfig); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("starttls: %w", err)
	}
	return client, nil
}

func newSMTPClient(conn net.Conn, host string) (*smtp.Client, error) {
	return newSMTPClientWithGreetingTimeout(conn, host, 0)
}

func newSMTPClientWithGreetingTimeout(conn net.Conn, host string, greetingTimeout time.Duration) (*smtp.Client, error) {
	probeTimeout := smtpIOTimeout
	if greetingTimeout > 0 && greetingTimeout < probeTimeout {
		probeTimeout = greetingTimeout
	}
	_ = conn.SetDeadline(time.Now().Add(probeTimeout))
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("new smtp client: %w", err)
	}
	if probeTimeout != smtpIOTimeout {
		_ = conn.SetDeadline(time.Now().Add(smtpIOTimeout))
	}
	return client, nil
}

// GenerateVerifyCode 生成6位数字验证码
func (s *EmailService) GenerateVerifyCode() (string, error) {
	const digits = "0123456789"
	code := make([]byte, 6)
	for i := range code {
		num, err := rand.Int(rand.Reader, big.NewInt(int64(len(digits))))
		if err != nil {
			return "", err
		}
		code[i] = digits[num.Int64()]
	}
	return string(code), nil
}

// SendVerifyCode 发送验证码邮件
func (s *EmailService) SendVerifyCode(ctx context.Context, email, siteName string, locale ...string) error {
	// 检查是否在冷却期内
	existing, err := s.cache.GetVerificationCode(ctx, email)
	if err == nil && existing != nil {
		if time.Since(existing.CreatedAt) < VerifyCodeCooldown {
			return ErrVerifyCodeTooFrequent
		}
	} else {
		existing = nil
	}

	// 生成验证码
	code, err := s.GenerateVerifyCode()
	if err != nil {
		return fmt.Errorf("generate code: %w", err)
	}

	var prevTried []string
	if existing != nil && len(existing.TriedRelayIDs) > 0 {
		prevTried = append([]string(nil), existing.TriedRelayIDs...)
	}

	// 保存验证码到 Redis
	now := time.Now()
	data := &VerificationCodeData{
		Code:          code,
		Attempts:      0,
		CreatedAt:     now,
		ExpiresAt:     now.Add(VerifyCodeTTL),
		TriedRelayIDs: prevTried,
	}
	if err := s.cache.SetVerificationCode(ctx, email, data, VerifyCodeTTL); err != nil {
		return fmt.Errorf("save verify code: %w", err)
	}

	fallbackSiteName := strings.TrimSpace(siteName)
	if fallbackSiteName == "" {
		if tenant, ok := s.subsiteTenantFromContext(ctx); ok && tenant.Active {
			fallbackSiteName = strings.TrimSpace(tenant.DisplayName)
		}
	}
	if fallbackSiteName == "" {
		fallbackSiteName = DefaultSiteName
	}

	var deliveredRelayID string
	sendCtx := WithDeliveredRelayRecorder(WithDeprioritizedRelayIDs(WithCloudflareEligibleEmail(ctx), prevTried), &deliveredRelayID)
	if _, err := SendTemplatedOrFallback(sendCtx, s, s.notificationSender, NotificationSendInput{
		Event:          NotificationEmailEventAuthVerifyCode,
		Locale:         FirstEmailLocale(locale),
		RecipientEmail: email,
		RecipientName:  EmailRecipientName(email),
		Variables: map[string]string{
			"verification_code":  code,
			"expires_in_minutes": strconv.Itoa(int(VerifyCodeTTL / time.Minute)),
		},
	}, TemplatedEmailFallback{
		LogMsg: "failed to send templated verification email, falling back to legacy template",
		Build: func() (string, string) {
			return fmt.Sprintf("[%s] Email Verification Code", SanitizeEmailHeader(fallbackSiteName)), s.buildVerifyCodeEmailBody(code, fallbackSiteName)
		},
	}); err != nil {
		s.rollbackVerificationCodeOnSendFailure(ctx, email, existing, err)
		return fmt.Errorf("send email: %w", err)
	}
	s.recordVerificationCodeDeliveredRelay(ctx, email, code, deliveredRelayID)

	return nil
}

// verificationCodeAtomicConsumer is optionally implemented by caches that can
// compare-and-increment atomically. Falling back to the legacy read-modify-write
// keeps test fakes and alternative caches working.
type verificationCodeAtomicConsumer interface {
	ConsumeVerificationCode(ctx context.Context, email, code string, maxAttempts int) (status int, attempts int, err error)
}

// VerifyCode 验证验证码
func (s *EmailService) VerifyCode(ctx context.Context, email, code string) error {
	return s.verifyCodeWithCacheKey(ctx, email, email, code)
}

// PasswordSetVerifyCodeCacheKey returns a purpose-isolated Redis cache key
// bound to (userID, normalizedEmail) so registration/TOTP/binding codes can
// never be replayed to set or reset a logged-in user's password.
func PasswordSetVerifyCodeCacheKey(userID int64, email string) string {
	return "password_set:" + strconv.FormatInt(userID, 10) + ":" + strings.ToLower(strings.TrimSpace(email))
}

// SendPasswordSetVerifyCode sends a 6-digit email verification code bound to
// (userID, email) under the isolated password_set namespace.
func (s *EmailService) SendPasswordSetVerifyCode(ctx context.Context, userID int64, email, siteName string, locale ...string) error {
	if s == nil || s.cache == nil {
		return ErrEmailNotConfigured
	}
	cleanEmail := strings.TrimSpace(email)
	if userID <= 0 || cleanEmail == "" {
		return ErrInvalidVerifyCode
	}
	cacheKey := PasswordSetVerifyCodeCacheKey(userID, cleanEmail)

	existing, err := s.cache.GetVerificationCode(ctx, cacheKey)
	if err == nil && existing != nil {
		if time.Since(existing.CreatedAt) < VerifyCodeCooldown {
			return ErrVerifyCodeTooFrequent
		}
	} else {
		existing = nil
	}

	code, err := s.GenerateVerifyCode()
	if err != nil {
		return fmt.Errorf("generate code: %w", err)
	}

	var prevTried []string
	if existing != nil && len(existing.TriedRelayIDs) > 0 {
		prevTried = append([]string(nil), existing.TriedRelayIDs...)
	}

	now := time.Now()
	data := &VerificationCodeData{
		Code:          code,
		Attempts:      0,
		CreatedAt:     now,
		ExpiresAt:     now.Add(VerifyCodeTTL),
		TriedRelayIDs: prevTried,
	}
	if err := s.cache.SetVerificationCode(ctx, cacheKey, data, VerifyCodeTTL); err != nil {
		return fmt.Errorf("save verify code: %w", err)
	}

	fallbackSiteName := strings.TrimSpace(siteName)
	if fallbackSiteName == "" {
		fallbackSiteName = resolveMainSiteNameFromRepo(s.withoutSubsiteTenant(ctx), s.settingRepo)
	}
	if fallbackSiteName == "" {
		fallbackSiteName = DefaultSiteName
	}

	expiresMinutes := int(VerifyCodeTTL / time.Minute)
	var deliveredRelayID string
	sendCtx := WithDeliveredRelayRecorder(WithDeprioritizedRelayIDs(WithCloudflareEligibleEmail(s.withoutSubsiteTenant(ctx)), prevTried), &deliveredRelayID)
	if _, err := SendTemplatedOrFallback(sendCtx, s, s.notificationSender, NotificationSendInput{
		Event:          NotificationEmailEventAuthVerifyCode,
		Locale:         FirstEmailLocale(locale),
		UserID:         userID,
		RecipientEmail: cleanEmail,
		RecipientName:  EmailRecipientName(cleanEmail),
		Variables: map[string]string{
			"verification_code":  code,
			"expires_in_minutes": strconv.Itoa(expiresMinutes),
		},
	}, TemplatedEmailFallback{
		LogMsg: "failed to send templated password-set verification email, falling back to legacy template",
		Build: func() (string, string) {
			return fmt.Sprintf("[%s] Password Verification Code", SanitizeEmailHeader(fallbackSiteName)),
				s.buildVerifyCodeEmailBodyWithMinutes(code, fallbackSiteName, expiresMinutes)
		},
	}); err != nil {
		s.rollbackVerificationCodeOnSendFailure(ctx, cacheKey, existing, err)
		return fmt.Errorf("send email: %w", err)
	}
	s.recordVerificationCodeDeliveredRelay(ctx, cacheKey, code, deliveredRelayID)
	return nil
}

// VerifyPasswordSetCode verifies and atomically consumes a purpose-isolated
// password-set verification code bound to (userID, email).
func (s *EmailService) VerifyPasswordSetCode(ctx context.Context, userID int64, email, code string) error {
	if s == nil || s.cache == nil {
		return ErrEmailNotConfigured
	}
	cleanEmail := strings.TrimSpace(email)
	cleanCode := strings.TrimSpace(code)
	if userID <= 0 || cleanEmail == "" || cleanCode == "" {
		return ErrInvalidVerifyCode
	}
	return s.verifyCodeWithCacheKey(ctx, PasswordSetVerifyCodeCacheKey(userID, cleanEmail), cleanEmail, cleanCode)
}

// NormalizePayoutVerifyPurpose validates and normalizes a payout verification
// purpose ("payout_account" or "payout_withdraw"). Empty input defaults to
// PayoutVerifyPurposeAccount for backward compatibility.
func NormalizePayoutVerifyPurpose(purpose string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(purpose)) {
	case "", PayoutVerifyPurposeAccount:
		return PayoutVerifyPurposeAccount, true
	case PayoutVerifyPurposeWithdraw:
		return PayoutVerifyPurposeWithdraw, true
	default:
		return "", false
	}
}

// PayoutVerifyCodeCacheKey returns the purpose-isolated cache key for payout
// security verification codes. "payout_account" preserves the legacy
// "subsite_payout:<uid>:<email>" namespace for zero-disruption compatibility
// while "payout_withdraw" uses an isolated "payout:payout_withdraw:<uid>:<email>"
// namespace so codes can never cross-replay between account edits and withdrawals.
func PayoutVerifyCodeCacheKey(purpose string, userID int64, email string) string {
	normPurpose := strings.ToLower(strings.TrimSpace(purpose))
	normEmail := strings.ToLower(strings.TrimSpace(email))
	if normPurpose == "" || normPurpose == PayoutVerifyPurposeAccount {
		return "subsite_payout:" + strconv.FormatInt(userID, 10) + ":" + normEmail
	}
	return "payout:" + normPurpose + ":" + strconv.FormatInt(userID, 10) + ":" + normEmail
}

// SubsitePayoutVerifyCodeCacheKey returns the purpose-isolated cache key for subsite payout codes.
func SubsitePayoutVerifyCodeCacheKey(userID int64, email string) string {
	return PayoutVerifyCodeCacheKey(PayoutVerifyPurposeAccount, userID, email)
}

// SendPayoutVerifyCode sends a 6-digit email verification code bound to
// (purpose, userID, email) using a purpose-isolated Redis cache key so
// registration/login codes and cross-purpose payout codes can never replay.
func (s *EmailService) SendPayoutVerifyCode(ctx context.Context, purpose string, userID int64, email, siteName string, locale ...string) error {
	if s == nil || s.cache == nil {
		return ErrEmailNotConfigured
	}
	normPurpose, ok := NormalizePayoutVerifyPurpose(purpose)
	if !ok {
		return ErrPayoutVerifyPurposeInvalid
	}
	cleanEmail := strings.TrimSpace(email)
	if userID <= 0 || cleanEmail == "" {
		return ErrPayoutEmailUnavailable
	}
	cacheKey := PayoutVerifyCodeCacheKey(normPurpose, userID, cleanEmail)

	existing, err := s.cache.GetVerificationCode(ctx, cacheKey)
	if err == nil && existing != nil {
		if time.Since(existing.CreatedAt) < subsitePayoutVerifyCodeCooldown {
			return ErrVerifyCodeTooFrequent
		}
	} else {
		existing = nil
	}

	code, err := s.GenerateVerifyCode()
	if err != nil {
		return fmt.Errorf("generate code: %w", err)
	}

	var prevTried []string
	if existing != nil && len(existing.TriedRelayIDs) > 0 {
		prevTried = append([]string(nil), existing.TriedRelayIDs...)
	}

	now := time.Now()
	data := &VerificationCodeData{
		Code:          code,
		Attempts:      0,
		CreatedAt:     now,
		ExpiresAt:     now.Add(PayoutVerifyCodeTTL),
		TriedRelayIDs: prevTried,
	}
	if err := s.cache.SetVerificationCode(ctx, cacheKey, data, PayoutVerifyCodeTTL); err != nil {
		return fmt.Errorf("save verify code: %w", err)
	}

	fallbackSiteName := strings.TrimSpace(siteName)
	if fallbackSiteName == "" {
		fallbackSiteName = resolveMainSiteNameFromRepo(s.withoutSubsiteTenant(ctx), s.settingRepo)
	}
	if fallbackSiteName == "" {
		fallbackSiteName = DefaultSiteName
	}

	expiresMinutes := int(PayoutVerifyCodeTTL / time.Minute)
	var deliveredRelayID string
	sendCtx := WithDeliveredRelayRecorder(WithDeprioritizedRelayIDs(WithCloudflareEligibleEmail(s.withoutSubsiteTenant(ctx)), prevTried), &deliveredRelayID)
	fallbackSubject := fmt.Sprintf("[%s] Payout Security Verification Code", SanitizeEmailHeader(fallbackSiteName))
	if normPurpose == PayoutVerifyPurposeWithdraw {
		fallbackSubject = fmt.Sprintf("[%s] Withdrawal Confirmation Code", SanitizeEmailHeader(fallbackSiteName))
	}
	if _, err := SendTemplatedOrFallback(sendCtx, s, s.notificationSender, NotificationSendInput{
		Event:          NotificationEmailEventAuthVerifyCode,
		Locale:         FirstEmailLocale(locale),
		RecipientEmail: cleanEmail,
		RecipientName:  EmailRecipientName(cleanEmail),
		Variables: map[string]string{
			"verification_code":  code,
			"expires_in_minutes": strconv.Itoa(expiresMinutes),
		},
	}, TemplatedEmailFallback{
		LogMsg: "failed to send templated payout verification email, falling back to legacy template",
		Build: func() (string, string) {
			return fallbackSubject,
				s.buildVerifyCodeEmailBodyWithMinutes(code, fallbackSiteName, expiresMinutes)
		},
	}); err != nil {
		s.rollbackVerificationCodeOnSendFailure(ctx, cacheKey, existing, err)
		return fmt.Errorf("send email: %w", err)
	}
	s.recordVerificationCodeDeliveredRelay(ctx, cacheKey, code, deliveredRelayID)

	return nil
}

// VerifyPayoutCode verifies and atomically consumes a purpose-isolated payout
// verification code bound to (purpose, userID, email).
func (s *EmailService) VerifyPayoutCode(ctx context.Context, purpose string, userID int64, email, code string) error {
	if s == nil || s.cache == nil {
		return ErrEmailNotConfigured
	}
	normPurpose, ok := NormalizePayoutVerifyPurpose(purpose)
	if !ok {
		return ErrPayoutVerifyPurposeInvalid
	}
	cleanEmail := strings.TrimSpace(email)
	cleanCode := strings.TrimSpace(code)
	if userID <= 0 || cleanEmail == "" || cleanCode == "" {
		return ErrInvalidVerifyCode
	}
	cacheKey := PayoutVerifyCodeCacheKey(normPurpose, userID, cleanEmail)
	return s.verifyCodeWithCacheKey(ctx, cacheKey, cleanEmail, cleanCode)
}

// SendSubsitePayoutVerifyCode sends a 6-digit email verification code bound to
// the owner's userID and email using the payout_account purpose namespace.
func (s *EmailService) SendSubsitePayoutVerifyCode(ctx context.Context, userID int64, email, siteName string, locale ...string) error {
	return s.SendPayoutVerifyCode(ctx, PayoutVerifyPurposeAccount, userID, email, siteName, locale...)
}

// VerifySubsitePayoutCode verifies and atomically consumes a subsite payout
// verification code bound to userID + email under the payout_account purpose namespace.
func (s *EmailService) VerifySubsitePayoutCode(ctx context.Context, userID int64, email, code string) error {
	return s.VerifyPayoutCode(ctx, PayoutVerifyPurposeAccount, userID, email, code)
}

func (s *EmailService) verifyCodeWithCacheKey(ctx context.Context, cacheKey, logEmail, code string) error {
	if atomic, ok := s.cache.(verificationCodeAtomicConsumer); ok {
		status, _, err := atomic.ConsumeVerificationCode(ctx, cacheKey, code, MaxVerifyCodeAttempts)
		if err != nil {
			slog.Error("failed to consume verification code", "email", logredact.MaskEmail(logEmail), "error", err)
			return ErrInvalidVerifyCode
		}
		switch status {
		case 1:
			return nil
		case -2:
			return ErrVerifyCodeMaxAttempts
		default:
			return ErrInvalidVerifyCode
		}
	}
	data, err := s.cache.GetVerificationCode(ctx, cacheKey)
	if err != nil || data == nil {
		return ErrInvalidVerifyCode
	}

	// 检查是否已达到最大尝试次数
	if data.Attempts >= MaxVerifyCodeAttempts {
		return ErrVerifyCodeMaxAttempts
	}

	// 验证码不匹配 (constant-time comparison to prevent timing attacks)
	if subtle.ConstantTimeCompare([]byte(data.Code), []byte(code)) != 1 {
		data.Attempts++
		remaining := time.Until(data.ExpiresAt)
		if remaining <= 0 {
			return ErrInvalidVerifyCode
		}
		if err := s.cache.SetVerificationCode(ctx, cacheKey, data, remaining); err != nil {
			slog.Error("failed to update verification attempt count", "email", logredact.MaskEmail(logEmail), "error", err)
		}
		if data.Attempts >= MaxVerifyCodeAttempts {
			return ErrVerifyCodeMaxAttempts
		}
		return ErrInvalidVerifyCode
	}

	// 验证成功，删除验证码
	if err := s.cache.DeleteVerificationCode(ctx, cacheKey); err != nil {
		slog.Error("failed to delete verification code after success", "email", logredact.MaskEmail(logEmail), "error", err)
	}
	return nil
}

// buildVerifyCodeEmailBody 构建验证码邮件HTML内容
func (s *EmailService) buildVerifyCodeEmailBody(code, siteName string) string {
	return s.buildVerifyCodeEmailBodyWithMinutes(code, siteName, int(VerifyCodeTTL/time.Minute))
}

func (s *EmailService) buildVerifyCodeEmailBodyWithMinutes(code, siteName string, expiresMinutes int) string {
	if expiresMinutes <= 0 {
		expiresMinutes = int(VerifyCodeTTL / time.Minute)
	}
	return fmt.Sprintf(`
<!DOCTYPE html>
<html>
<head>
    <meta charset="UTF-8">
    <style>
        body { font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, Oxygen, Ubuntu, sans-serif; background-color: #f5f5f5; margin: 0; padding: 20px; }
        .container { max-width: 600px; margin: 0 auto; background-color: #ffffff; border-radius: 8px; overflow: hidden; box-shadow: 0 2px 8px rgba(0,0,0,0.1); }
        .header { background: linear-gradient(135deg, #667eea 0%%, #764ba2 100%%); color: white; padding: 30px; text-align: center; }
        .header h1 { margin: 0; font-size: 24px; }
        .content { padding: 40px 30px; text-align: center; }
        .code { font-size: 36px; font-weight: bold; letter-spacing: 8px; color: #333; background-color: #f8f9fa; padding: 20px 30px; border-radius: 8px; display: inline-block; margin: 20px 0; font-family: monospace; }
        .info { color: #666; font-size: 14px; line-height: 1.6; margin-top: 20px; }
        .footer { background-color: #f8f9fa; padding: 20px; text-align: center; color: #999; font-size: 12px; }
    </style>
</head>
<body>
    <div class="container">
        <div class="header">
            <h1>%s</h1>
        </div>
        <div class="content">
            <p style="font-size: 18px; color: #333;">Your verification code is:</p>
            <div class="code">%s</div>
            <div class="info">
                <p>This code will expire in <strong>%d minutes</strong>.</p>
                <p>If you did not request this code, please ignore this email.</p>
            </div>
        </div>
        <div class="footer">
            <p>This is an automated message, please do not reply.</p>
        </div>
    </div>
</body>
</html>
`, html.EscapeString(siteName), code, expiresMinutes)
}

// TestSMTPConnectionWithConfig 使用指定配置测试SMTP连接。
// 与 SendEmailWithConfig 共用 connectSMTP 建连（含 STARTTLS 升级逻辑），
// 避免出现"测试连接失败但实际发信成功"的不一致。
func (s *EmailService) TestSMTPConnectionWithConfig(config *SMTPConfig) error {
	return s.TestSMTPConnectionWithConfigContext(context.Background(), config)
}

// TestSMTPConnectionWithConfigContext 使用指定配置与上下文测试邮件通道连接。
func (s *EmailService) TestSMTPConnectionWithConfigContext(ctx context.Context, config *SMTPConfig) error {
	if config != nil && NormalizeEmailRelayProvider(config.Provider) == EmailRelayProviderCloudflare {
		return s.testCloudflareEmailConnection(ctx, config)
	}
	client, err := s.connectSMTP(ctx, config)
	if err != nil {
		if IsSMTPSecurityRejection(err) {
			return ErrSMTPTargetBlocked
		}
		return fmt.Errorf("smtp connection failed: %w", err)
	}
	defer func() { _ = client.Close() }()

	auth := smtp.PlainAuth("", config.Username, config.Password, config.Host)
	if err := client.Auth(auth); err != nil {
		return fmt.Errorf("smtp authentication failed: %w", err)
	}

	// 认证成功即视为连接可用；与发送路径一致，忽略 QUIT 的非标准响应。
	_ = client.Quit()
	return nil
}

// GeneratePasswordResetToken generates a secure 32-byte random token (64 hex characters)
func (s *EmailService) GeneratePasswordResetToken() (string, error) {
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes), nil
}

// SendPasswordResetEmail sends a password reset email with a reset link
func (s *EmailService) SendPasswordResetEmail(ctx context.Context, email, siteName, resetURL string, locale ...string) error {
	var token string
	var needSaveToken bool
	var prevTried []string
	var tokenCreatedAt time.Time

	// Check if token already exists
	existing, err := s.cache.GetPasswordResetToken(ctx, email)
	if err == nil && existing != nil {
		// Token exists, reuse it (allows resending email without generating new token)
		token = existing.Token
		tokenCreatedAt = existing.CreatedAt
		if len(existing.TriedRelayIDs) > 0 {
			prevTried = append([]string(nil), existing.TriedRelayIDs...)
		}
		needSaveToken = false
	} else {
		// Generate new token
		token, err = s.GeneratePasswordResetToken()
		if err != nil {
			return fmt.Errorf("generate token: %w", err)
		}
		tokenCreatedAt = time.Now()
		needSaveToken = true
	}

	// Save token to Redis (only if new token generated)
	if needSaveToken {
		data := &PasswordResetTokenData{
			Token:     token,
			CreatedAt: tokenCreatedAt,
		}
		if err := s.cache.SetPasswordResetToken(ctx, email, data, passwordResetTokenTTL); err != nil {
			return fmt.Errorf("save reset token: %w", err)
		}
	}

	// Build full reset URL with URL-encoded token and email
	fullResetURL := fmt.Sprintf("%s?email=%s&token=%s", resetURL, url.QueryEscape(email), url.QueryEscape(token))

	fallbackSiteName := strings.TrimSpace(siteName)
	if fallbackSiteName == "" {
		if tenant, ok := s.subsiteTenantFromContext(ctx); ok && tenant.Active {
			fallbackSiteName = strings.TrimSpace(tenant.DisplayName)
		}
	}
	if fallbackSiteName == "" {
		fallbackSiteName = DefaultSiteName
	}

	var deliveredRelayID string
	sendCtx := WithDeliveredRelayRecorder(WithDeprioritizedRelayIDs(WithCloudflareEligibleEmail(ctx), prevTried), &deliveredRelayID)
	if _, err := SendTemplatedOrFallback(sendCtx, s, s.notificationSender, NotificationSendInput{
		Event:          NotificationEmailEventAuthPasswordReset,
		Locale:         FirstEmailLocale(locale),
		RecipientEmail: email,
		RecipientName:  EmailRecipientName(email),
		Variables: map[string]string{
			"reset_url":          fullResetURL,
			"expires_in_minutes": strconv.Itoa(int(passwordResetTokenTTL / time.Minute)),
		},
	}, TemplatedEmailFallback{
		LogMsg: "failed to send templated password reset email, falling back to legacy template",
		Build: func() (string, string) {
			return fmt.Sprintf("[%s] 密码重置请求", SanitizeEmailHeader(fallbackSiteName)), s.buildPasswordResetEmailBody(fullResetURL, fallbackSiteName)
		},
	}); err != nil {
		if needSaveToken && !IsAmbiguousSMTPSubmissionError(err) {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), emailCacheCleanupTimeout)
			_ = s.cache.DeletePasswordResetToken(cleanupCtx, email)
			cancel()
		}
		return fmt.Errorf("send email: %w", err)
	}
	s.recordPasswordResetTokenDeliveredRelay(ctx, email, token, deliveredRelayID)

	return nil
}

// SendPasswordResetLinkForSubsiteUser mints a one-time password reset token,
// enforces the password reset email cooldown, and delivers the reset link ONLY
// via email (passing RecipientUserID so subsite email branding applies).
// It never returns the plaintext reset URL to callers.
func (s *EmailService) SendPasswordResetLinkForSubsiteUser(
	ctx context.Context,
	userID int64,
	email, siteName, resetURLBase string,
	locale ...string,
) error {
	return s.sendManagedPasswordResetLink(ctx, userID, email, siteName, resetURLBase, true, locale...)
}

// SendAdminPasswordResetLink mints a one-time admin-issued password reset token,
// enforces the password reset email cooldown, and delivers the reset link ONLY
// via email. Because AdminIssued is marked on the token, the recipient can
// complete /reset-password even while public self-service password reset is off.
func (s *EmailService) SendAdminPasswordResetLink(
	ctx context.Context,
	userID int64,
	email, siteName, resetURLBase string,
	locale ...string,
) error {
	return s.sendManagedPasswordResetLink(ctx, userID, email, siteName, resetURLBase, true, locale...)
}

// passwordResetTokenAtomicConsumer atomically verifies and deletes a one-time
// password reset token in Redis (1=consumed, 0=invalid, -1=disabled).
type passwordResetTokenAtomicConsumer interface {
	ConsumePasswordResetTokenAtomic(ctx context.Context, email, token string, allowRegular bool) (int, error)
}

// passwordResetCooldownLocker atomically claims/releases the per-email reset
// cooldown key via Redis SET NX with an ownership token before SMTP submission
// so concurrent calls cannot race and a slow failed send never releases a newer
// send's cooldown.
type passwordResetCooldownLocker interface {
	AcquirePasswordResetEmailCooldown(ctx context.Context, email, ownerID string, ttl time.Duration) (bool, error)
	ReleasePasswordResetEmailCooldown(ctx context.Context, email, ownerID string) error
}

// passwordResetTokenConditionalDeleter atomically deletes a reset token ONLY if
// the stored token still matches expectedToken, preventing a slow failed send
// from invalidating a newer successfully delivered reset link.
type passwordResetTokenConditionalDeleter interface {
	DeletePasswordResetTokenIfMatch(ctx context.Context, email, expectedToken string) error
}

func (s *EmailService) sendManagedPasswordResetLink(
	ctx context.Context,
	userID int64,
	email, siteName, resetURLBase string,
	adminIssued bool,
	locale ...string,
) error {
	if s == nil || s.cache == nil {
		return ErrServiceUnavailable
	}
	var acquiredAtomicCooldown bool
	var cooldownOwner string
	if locker, ok := s.cache.(passwordResetCooldownLocker); ok {
		ownerBytes := make([]byte, 16)
		if _, rErr := rand.Read(ownerBytes); rErr != nil {
			return fmt.Errorf("generate cooldown owner: %w", rErr)
		}
		cooldownOwner = hex.EncodeToString(ownerBytes)
		acquired, lockErr := locker.AcquirePasswordResetEmailCooldown(ctx, email, cooldownOwner, passwordResetEmailCooldown)
		if lockErr != nil {
			return fmt.Errorf("acquire password reset cooldown: %w", lockErr)
		}
		if !acquired {
			return ErrSubsitePasswordResetCooldown
		}
		acquiredAtomicCooldown = true
	} else {
		if s.cache.IsPasswordResetEmailInCooldown(ctx, email) {
			return ErrSubsitePasswordResetCooldown
		}
		if cdErr := s.cache.SetPasswordResetEmailCooldown(ctx, email, passwordResetEmailCooldown); cdErr != nil {
			slog.Error("failed to set password reset cooldown", "email", logredact.MaskEmail(email), "error", cdErr)
		}
	}
	releaseCooldownOnDefinitiveFailure := func() {
		if !acquiredAtomicCooldown {
			return
		}
		if locker, ok := s.cache.(passwordResetCooldownLocker); ok {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), emailCacheCleanupTimeout)
			_ = locker.ReleasePasswordResetEmailCooldown(cleanupCtx, email, cooldownOwner)
			cancel()
		}
	}

	token, err := s.GeneratePasswordResetToken()
	if err != nil {
		releaseCooldownOnDefinitiveFailure()
		return fmt.Errorf("generate token: %w", err)
	}
	data := &PasswordResetTokenData{
		Token:       token,
		CreatedAt:   time.Now(),
		AdminIssued: adminIssued,
	}
	if err := s.cache.SetPasswordResetToken(ctx, email, data, passwordResetTokenTTL); err != nil {
		releaseCooldownOnDefinitiveFailure()
		return fmt.Errorf("save reset token: %w", err)
	}

	fullResetURL := fmt.Sprintf("%s?email=%s&token=%s", resetURLBase, url.QueryEscape(email), url.QueryEscape(token))

	fallbackSiteName := strings.TrimSpace(siteName)
	if fallbackSiteName == "" {
		fallbackSiteName = DefaultSiteName
	}

	sendCtx := WithCloudflareEligibleEmail(ctx)
	if _, sendErr := SendTemplatedOrFallback(sendCtx, s, s.notificationSender, NotificationSendInput{
		Event:          NotificationEmailEventAuthPasswordReset,
		Locale:         FirstEmailLocale(locale),
		UserID:         userID,
		RecipientEmail: email,
		RecipientName:  EmailRecipientName(email),
		Variables: map[string]string{
			"reset_url":          fullResetURL,
			"expires_in_minutes": strconv.Itoa(int(passwordResetTokenTTL / time.Minute)),
		},
	}, TemplatedEmailFallback{
		LogMsg: "managed password reset templated email failed, falling back to legacy template",
		Build: func() (string, string) {
			return fmt.Sprintf("[%s] 密码重置通知", SanitizeEmailHeader(fallbackSiteName)), s.buildPasswordResetEmailBody(fullResetURL, fallbackSiteName)
		},
	}); sendErr != nil {
		if !IsAmbiguousSMTPSubmissionError(sendErr) {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), emailCacheCleanupTimeout)
			if condDel, ok := s.cache.(passwordResetTokenConditionalDeleter); ok {
				_ = condDel.DeletePasswordResetTokenIfMatch(cleanupCtx, email, token)
			} else if existing, gErr := s.cache.GetPasswordResetToken(cleanupCtx, email); gErr == nil && existing != nil && subtle.ConstantTimeCompare([]byte(existing.Token), []byte(token)) == 1 {
				_ = s.cache.DeletePasswordResetToken(cleanupCtx, email)
			}
			cancel()
			releaseCooldownOnDefinitiveFailure()
		}
		return fmt.Errorf("send password reset email: %w", sendErr)
	}
	return nil
}

// SendSubsitePasswordResetNotice sends a best-effort security notice after an
// administrator or subsite owner sets a temporary password. It NEVER includes
// the temporary password itself in the email body.
func (s *EmailService) SendSubsitePasswordResetNotice(ctx context.Context, email, siteName, reason string) bool {
	if s == nil {
		return false
	}
	cleanSite := strings.TrimSpace(siteName)
	if cleanSite == "" {
		if tenant, ok := s.subsiteTenantFromContext(ctx); ok && tenant.Active {
			cleanSite = strings.TrimSpace(tenant.DisplayName)
		}
	}
	if cleanSite == "" {
		cleanSite = DefaultSiteName
	}
	headerSite := SanitizeEmailHeader(cleanSite)
	safeSite := html.EscapeString(cleanSite)
	safeReason := html.EscapeString(strings.TrimSpace(reason))
	subject := fmt.Sprintf("[%s] 账户密码已被重置", headerSite)
	body := fmt.Sprintf(
		"<p>您好，您的 %s 账户密码已由站点管理员重置，所有历史登录会话与个人访问令牌已失效。</p><p>操作说明：%s</p><p>如非本人联系管理员操作，请立即重新设置密码并启用双因素认证。</p>",
		safeSite,
		safeReason,
	)
	if err := s.SendEmail(WithTransactionalEmail(ctx), email, subject, body); err != nil {
		slog.Warn("subsite password reset notice email failed", "recipient_hash", notificationEmailHash(email), "error", err)
		return false
	}
	return true
}

// SubsiteApplicationApprovedEmailInput describes the transactional notification sent
// to an applicant after their subsite application is approved by a platform admin.
type SubsiteApplicationApprovedEmailInput struct {
	ApplicationID  int64
	UserID         int64
	RecipientEmail string
	RecipientName  string
	SubsiteName    string
	ReviewNote     string
	ApprovedAt     time.Time
	ConsoleURL     string
	Locale         string
}

// SanitizeSubsiteConsoleNoticeURL validates and normalizes an http/https console URL for notice emails.
func SanitizeSubsiteConsoleNoticeURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	for i := 0; i < len(trimmed); i++ {
		b := trimmed[i]
		if b < 0x20 || b == 0x7f || b == '\\' {
			return ""
		}
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	parsed.Scheme = scheme
	return parsed.String()
}

// SendSubsiteApplicationApprovedNotice sends a best-effort transactional email to the
// applicant after their subsite application is approved. It ALWAYS strips any ambient
// subsite tenant context so delivery uses the platform main-site SMTP configuration.
func (s *EmailService) SendSubsiteApplicationApprovedNotice(ctx context.Context, input SubsiteApplicationApprovedEmailInput) bool {
	if s == nil {
		return false
	}
	mainCtx := s.withoutSubsiteTenant(ctx)
	recipient := strings.TrimSpace(input.RecipientEmail)
	if _, err := ParseSMTPAddress(recipient, "recipient"); err != nil {
		slog.Warn("subsite application approved email skipped: invalid recipient",
			"application_id", input.ApplicationID,
			"user_id", input.UserID,
			"recipient_hash", notificationEmailHash(recipient),
			"error", err,
		)
		return false
	}

	subsiteName := strings.TrimSpace(input.SubsiteName)
	if subsiteName == "" {
		subsiteName = DefaultSiteName
	}
	recipientName := strings.TrimSpace(input.RecipientName)
	if recipientName == "" {
		recipientName = EmailRecipientName(recipient)
	}
	approvedAt := input.ApprovedAt.UTC()
	if approvedAt.IsZero() {
		approvedAt = time.Now().UTC()
	}
	approvedAtStr := approvedAt.Format("2006-01-02 15:04:05 UTC")
	reviewNote := strings.TrimSpace(input.ReviewNote)
	reviewNoteDisplay := "none"
	if reviewNote != "" {
		reviewNoteDisplay = "block"
	}

	settingRepo := s.settingRepo
	if settingRepo == nil && s.notificationSender != nil {
		settingRepo = s.notificationSender.SettingRepo()
	}
	consoleURL := SanitizeSubsiteConsoleNoticeURL(input.ConsoleURL)
	if consoleURL == "" {
		consoleURL = SanitizeSubsiteConsoleNoticeURL(resolveEmailLink(mainCtx, settingRepo, "/subsite-admin"))
	}
	consoleLinkDisplay := "none"
	if consoleURL != "" {
		consoleLinkDisplay = "block"
	}

	sourceID := ""
	if input.ApplicationID > 0 {
		sourceID = strconv.FormatInt(input.ApplicationID, 10)
	}

	resolvedLocale := strings.TrimSpace(input.Locale)
	if resolvedLocale == "" && s.notificationSender != nil {
		resolvedLocale = s.notificationSender.ResolveRecipientLocale(mainCtx, input.UserID, recipient)
	}

	if s.notificationSender != nil {
		err := s.notificationSender.Send(mainCtx, NotificationSendInput{
			Event:          NotificationEmailEventSubsiteApplicationApproved,
			Locale:         resolvedLocale,
			RecipientEmail: recipient,
			RecipientName:  recipientName,
			UserID:         input.UserID,
			SourceType:     "subsite_application_approved",
			SourceID:       sourceID,
			Variables: map[string]string{
				"subsite_name":         subsiteName,
				"approved_at":          approvedAtStr,
				"review_note":          reviewNote,
				"review_note_display":  reviewNoteDisplay,
				"console_url":          consoleURL,
				"console_link_display": consoleLinkDisplay,
			},
		})
		if err == nil {
			return true
		}
		if s.notificationSender.IsReceiptError(err) {
			slog.Warn("subsite application approved email delivered without receipt",
				"application_id", input.ApplicationID,
				"user_id", input.UserID,
				"recipient_hash", notificationEmailHash(recipient),
				"error", err,
			)
			return true
		}
		if !s.notificationSender.ShouldFallback(err) {
			slog.Warn("subsite application approved templated email failed",
				"application_id", input.ApplicationID,
				"user_id", input.UserID,
				"recipient_hash", notificationEmailHash(recipient),
				"error", err,
			)
			return false
		}
		slog.Warn("subsite application approved templated email failed, falling back to legacy template",
			"application_id", input.ApplicationID,
			"user_id", input.UserID,
			"recipient_hash", notificationEmailHash(recipient),
			"error", err,
		)
	}

	deliveryKey := notificationEmailDeliveryKey(
		NotificationEmailEventSubsiteApplicationApproved,
		"subsite_application_approved",
		sourceID,
		recipient,
		"",
	)
	legacyDeliveryKey := legacyNotificationEmailDeliveryKey(
		NotificationEmailEventSubsiteApplicationApproved,
		"subsite_application_approved",
		sourceID,
		recipient,
		"",
	)
	if deliveryKey != "" && settingRepo != nil {
		delivered, checkErr := notificationEmailDeliveryExists(mainCtx, settingRepo, deliveryKey, legacyDeliveryKey)
		if checkErr != nil {
			slog.Warn("subsite application approved fallback delivery ledger check failed",
				"application_id", input.ApplicationID,
				"user_id", input.UserID,
				"recipient_hash", notificationEmailHash(recipient),
				"error", checkErr,
			)
			return false
		}
		if delivered {
			return true
		}
	}

	platformSiteName := DefaultSiteName
	if settingRepo != nil {
		if name, err := settingRepo.GetValue(mainCtx, SettingKeySiteName); err == nil && strings.TrimSpace(name) != "" {
			platformSiteName = strings.TrimSpace(name)
		}
	}
	subject, body := buildSubsiteApplicationApprovedFallbackEmail(
		resolvedLocale,
		platformSiteName,
		recipientName,
		subsiteName,
		approvedAtStr,
		reviewNote,
		consoleURL,
	)
	if err := s.SendEmail(WithTransactionalEmail(mainCtx), recipient, subject, body); err != nil {
		slog.Warn("subsite application approved fallback email failed",
			"application_id", input.ApplicationID,
			"user_id", input.UserID,
			"recipient_hash", notificationEmailHash(recipient),
			"error", err,
		)
		return false
	}
	if deliveryKey != "" && settingRepo != nil {
		if err := settingRepo.Set(mainCtx, deliveryKey, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			slog.Warn("subsite application approved fallback email delivered without receipt",
				"application_id", input.ApplicationID,
				"user_id", input.UserID,
				"recipient_hash", notificationEmailHash(recipient),
				"error", err,
			)
		}
	}
	return true
}

func notificationEmailDeliveryExists(ctx context.Context, settingRepo SettingRepository, keys ...string) (bool, error) {
	if settingRepo == nil {
		return false, nil
	}
	for _, key := range keys {
		if strings.TrimSpace(key) == "" {
			continue
		}
		_, err := settingRepo.GetValue(ctx, key)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, ErrSettingNotFound) {
			return false, err
		}
	}
	return false, nil
}

func buildSubsiteApplicationApprovedFallbackEmail(
	locale, siteName, recipientName, subsiteName, approvedAt, reviewNote, consoleURL string,
) (string, string) {
	cleanSite := SanitizeEmailHeader(strings.TrimSpace(siteName))
	if cleanSite == "" {
		cleanSite = DefaultSiteName
	}
	cleanSubsite := SanitizeEmailHeader(strings.TrimSpace(subsiteName))
	if cleanSubsite == "" {
		cleanSubsite = DefaultSiteName
	}
	safeSite := html.EscapeString(cleanSite)
	safeRecipient := html.EscapeString(strings.TrimSpace(recipientName))
	safeSubsite := html.EscapeString(cleanSubsite)
	safeApprovedAt := html.EscapeString(strings.TrimSpace(approvedAt))
	safeReviewNote := html.EscapeString(strings.TrimSpace(reviewNote))
	safeConsoleURL := html.EscapeString(SanitizeSubsiteConsoleNoticeURL(consoleURL))

	isEnglish := strings.TrimSpace(locale) != "" && normalizeNotificationLocale(locale) != notificationEmailLocaleChinese
	if isEnglish {
		subject := SanitizeEmailHeader(fmt.Sprintf(`[%s] Your subsite "%s" application has been approved`, cleanSite, cleanSubsite))
		var noteBlock string
		if safeReviewNote != "" {
			noteBlock = fmt.Sprintf(
				`<div style="margin:16px 0;padding:12px 14px;background:#eff6ff;border-left:3px solid #2563eb;border-radius:6px;"><p style="margin:0 0 4px;font-size:13px;font-weight:600;color:#1d4ed8;">Reviewer note</p><p style="margin:0;color:#1e293b;white-space:pre-wrap;">%s</p></div>`,
				safeReviewNote,
			)
		}
		var linkBlock string
		if safeConsoleURL != "" {
			linkBlock = fmt.Sprintf(
				`<p><a class="button" href="%s">Open Subsite Console</a></p><p class="muted">If the button does not work, copy this link into your browser:<br>%s</p>`,
				safeConsoleURL, safeConsoleURL,
			)
		}
		content := fmt.Sprintf(
			`<p>Hello %s,</p><p>Congratulations! Your subsite application on %s has been approved, and your subsite is now active.</p><p><strong>Subsite name:</strong> %s<br><strong>Approved at:</strong> %s</p>%s<p>Open your Subsite Console to bind a custom domain and complete <strong>DNS TXT ownership verification</strong>. Your domain will be activated automatically once TXT verification passes, with no additional manual approval required.</p>%s`,
			safeRecipient, safeSite, safeSubsite, safeApprovedAt, noteBlock, linkBlock,
		)
		htmlBody := strings.ReplaceAll(notificationEmailCard("#2563eb", "Subsite application approved", content), "{{site_name}}", safeSite)
		return subject, htmlBody
	}

	subject := SanitizeEmailHeader(fmt.Sprintf("[%s] 您的分站「%s」开通申请已通过", cleanSite, cleanSubsite))
	var noteBlock string
	if safeReviewNote != "" {
		noteBlock = fmt.Sprintf(
			`<div style="margin:16px 0;padding:12px 14px;background:#eff6ff;border-left:3px solid #2563eb;border-radius:6px;"><p style="margin:0 0 4px;font-size:13px;font-weight:600;color:#1d4ed8;">管理员审核备注</p><p style="margin:0;color:#1e293b;white-space:pre-wrap;">%s</p></div>`,
			safeReviewNote,
		)
	}
	var linkBlock string
	if safeConsoleURL != "" {
		linkBlock = fmt.Sprintf(
			`<p><a class="button" href="%s">前往分站控制台</a></p><p class="muted">如果按钮无法点击，请复制以下链接到浏览器中打开：<br>%s</p>`,
			safeConsoleURL, safeConsoleURL,
		)
	}
	content := fmt.Sprintf(
		`<p>%s，您好：</p><p>恭喜！您在 %s 提交的分站开通申请已审核通过，您的分站现已就绪。</p><p><strong>分站名称：</strong>%s<br><strong>通过时间：</strong>%s</p>%s<p>请前往分站控制台绑定您的自定义域名并完成 <strong>DNS TXT 归属验证</strong>，验证通过后域名将自动启用生效，无需二次人工审核。</p>%s`,
		safeRecipient, safeSite, safeSubsite, safeApprovedAt, noteBlock, linkBlock,
	)
	htmlBody := strings.ReplaceAll(notificationEmailCard("#2563eb", "分站开通申请已通过", content), "{{site_name}}", safeSite)
	return subject, htmlBody
}

// SendPasswordResetEmailWithCooldown sends password reset email with cooldown check (called by queue worker)
// This method wraps SendPasswordResetEmail with email cooldown to prevent email bombing
func (s *EmailService) SendPasswordResetEmailWithCooldown(ctx context.Context, email, siteName, resetURL string, locale ...string) error {
	// Check email cooldown to prevent email bombing
	if s.cache.IsPasswordResetEmailInCooldown(ctx, email) {
		slog.Info("password reset email skipped due to cooldown", "email", logredact.MaskEmail(email))
		return nil // Silent success to prevent revealing cooldown to attackers
	}

	// Send email using core method
	if err := s.SendPasswordResetEmail(ctx, email, siteName, resetURL, FirstEmailLocale(locale)); err != nil {
		return err
	}

	// Set cooldown marker (Redis TTL handles expiration)
	if err := s.cache.SetPasswordResetEmailCooldown(ctx, email, passwordResetEmailCooldown); err != nil {
		slog.Error("failed to set password reset cooldown", "email", logredact.MaskEmail(email), "error", err)
	}

	return nil
}

// VerifyPasswordResetToken verifies the password reset token without consuming it
func (s *EmailService) VerifyPasswordResetToken(ctx context.Context, email, token string) error {
	return s.VerifyPasswordResetTokenWithPolicy(ctx, email, token, true)
}

// VerifyPasswordResetTokenWithPolicy performs a non-consuming policy + constant-time
// token check matching ConsumePasswordResetTokenWithPolicy outcomes so callers
// can reject invalid/arbitrary tokens BEFORE account lookups (preventing
// inactive-account existence enumeration) without burning valid tokens.
func (s *EmailService) VerifyPasswordResetTokenWithPolicy(ctx context.Context, email, token string, allowRegular bool) error {
	if s == nil || s.cache == nil {
		return ErrServiceUnavailable
	}
	data, err := s.cache.GetPasswordResetToken(ctx, email)
	if !allowRegular {
		if err != nil || data == nil || !data.AdminIssued {
			return ErrPasswordResetDisabled
		}
		if subtle.ConstantTimeCompare([]byte(data.Token), []byte(token)) != 1 {
			return ErrPasswordResetDisabled
		}
		return nil
	}
	if err != nil || data == nil {
		return ErrInvalidResetToken
	}
	if subtle.ConstantTimeCompare([]byte(data.Token), []byte(token)) != 1 {
		return ErrInvalidResetToken
	}
	return nil
}

// ConsumePasswordResetToken verifies and deletes the token (one-time use)
func (s *EmailService) ConsumePasswordResetToken(ctx context.Context, email, token string) error {
	return s.ConsumePasswordResetTokenWithPolicy(ctx, email, token, true)
}

// ConsumePasswordResetTokenWithPolicy verifies and consumes a password reset
// token atomically. When allowRegular is false (public self-service password
// reset is off), ONLY admin-issued one-time tokens (AdminIssued=true) with an
// exact token match are accepted; missing, non-admin, and mismatched tokens ALL
// return ErrPasswordResetDisabled so unauthenticated callers cannot enumerate
// whether an email has an outstanding admin-issued reset link.
func (s *EmailService) ConsumePasswordResetTokenWithPolicy(ctx context.Context, email, token string, allowRegular bool) error {
	if s == nil || s.cache == nil {
		return ErrServiceUnavailable
	}
	if atomicCache, ok := s.cache.(passwordResetTokenAtomicConsumer); ok {
		status, err := atomicCache.ConsumePasswordResetTokenAtomic(ctx, email, token, allowRegular)
		if err != nil {
			return ErrServiceUnavailable
		}
		switch status {
		case 1:
			return nil
		case -1:
			return ErrPasswordResetDisabled
		default:
			if !allowRegular {
				return ErrPasswordResetDisabled
			}
			return ErrInvalidResetToken
		}
	}

	data, err := s.cache.GetPasswordResetToken(ctx, email)
	if !allowRegular {
		if err != nil || data == nil || !data.AdminIssued {
			return ErrPasswordResetDisabled
		}
		if subtle.ConstantTimeCompare([]byte(data.Token), []byte(token)) != 1 {
			return ErrPasswordResetDisabled
		}
	} else {
		if err != nil || data == nil {
			return ErrInvalidResetToken
		}
		if subtle.ConstantTimeCompare([]byte(data.Token), []byte(token)) != 1 {
			return ErrInvalidResetToken
		}
	}

	// Delete after verification (one-time use)
	if err := s.cache.DeletePasswordResetToken(ctx, email); err != nil {
		slog.Error("failed to delete password reset token after consumption", "email", logredact.MaskEmail(email), "error", err)
	}
	return nil
}

// buildPasswordResetEmailBody builds the HTML content for password reset email
func (s *EmailService) buildPasswordResetEmailBody(resetURL, siteName string) string {
	return fmt.Sprintf(`
<!DOCTYPE html>
<html>
<head>
    <meta charset="UTF-8">
    <style>
        body { font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, Oxygen, Ubuntu, sans-serif; background-color: #f5f5f5; margin: 0; padding: 20px; }
        .container { max-width: 600px; margin: 0 auto; background-color: #ffffff; border-radius: 8px; overflow: hidden; box-shadow: 0 2px 8px rgba(0,0,0,0.1); }
        .header { background: linear-gradient(135deg, #667eea 0%%, #764ba2 100%%); color: white; padding: 30px; text-align: center; }
        .header h1 { margin: 0; font-size: 24px; }
        .content { padding: 40px 30px; text-align: center; }
        .button { display: inline-block; background: linear-gradient(135deg, #667eea 0%%, #764ba2 100%%); color: white; padding: 14px 32px; text-decoration: none; border-radius: 8px; font-size: 16px; font-weight: 600; margin: 20px 0; }
        .button:hover { opacity: 0.9; }
        .info { color: #666; font-size: 14px; line-height: 1.6; margin-top: 20px; }
        .link-fallback { color: #666; font-size: 12px; word-break: break-all; margin-top: 20px; padding: 15px; background-color: #f8f9fa; border-radius: 4px; }
        .footer { background-color: #f8f9fa; padding: 20px; text-align: center; color: #999; font-size: 12px; }
        .warning { color: #e74c3c; font-weight: 500; }
    </style>
</head>
<body>
    <div class="container">
        <div class="header">
            <h1>%s</h1>
        </div>
        <div class="content">
            <p style="font-size: 18px; color: #333;">密码重置请求</p>
            <p style="color: #666;">您已请求重置密码。请点击下方按钮设置新密码：</p>
            <a href="%s" class="button">重置密码</a>
            <div class="info">
                <p>此链接将在 <strong>30 分钟</strong>后失效。</p>
                <p class="warning">如果您没有请求重置密码，请忽略此邮件。您的密码将保持不变。</p>
            </div>
            <div class="link-fallback">
                <p>如果按钮无法点击，请复制以下链接到浏览器中打开：</p>
                <p>%s</p>
            </div>
        </div>
        <div class="footer">
            <p>这是一封自动发送的邮件，请勿回复。</p>
        </div>
    </div>
</body>
</html>
`, html.EscapeString(siteName), html.EscapeString(resetURL), html.EscapeString(resetURL))
}
