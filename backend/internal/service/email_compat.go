package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service/email"
)

// Vertical subpackage compatibility bridge: all email / SMTP relay pool /
// Cloudflare Email Sending / rate guard / email queue domain logic lives in
// internal/service/email while preserving 100% source compatibility for
// callers in package service, handler, repository, wire, and sibling tests.

const (
	EmailRelayProviderSMTP       = email.EmailRelayProviderSMTP
	EmailRelayProviderCloudflare = email.EmailRelayProviderCloudflare

	SMTPPrimaryRelayID                     = email.SMTPPrimaryRelayID
	SMTPDispatchStrategyFailover           = email.SMTPDispatchStrategyFailover
	SMTPDispatchStrategyWeightedRoundRobin = email.SMTPDispatchStrategyWeightedRoundRobin

	SubsitePayoutVerifyCodeCooldownSeconds = email.SubsitePayoutVerifyCodeCooldownSeconds
	SubsitePayoutVerifyCodeTTLSeconds      = email.SubsitePayoutVerifyCodeTTLSeconds

	TaskTypeVerifyCode    = email.TaskTypeVerifyCode
	TaskTypePasswordReset = email.TaskTypePasswordReset

	verifyCodeTTL              = email.VerifyCodeTTL
	verifyCodeCooldown         = email.VerifyCodeCooldown
	maxVerifyCodeAttempts      = email.MaxVerifyCodeAttempts
	subsitePayoutVerifyCodeTTL = email.SubsitePayoutVerifyCodeTTL

	emailGuardGlobalNonTransactionalDailyCap = email.EmailGuardGlobalNonTransactionalDailyCap
	emailGuardSubsiteAlertHourlyCap          = email.EmailGuardSubsiteAlertHourlyCap
	emailGuardSubsiteAlertDailyCap           = email.EmailGuardSubsiteAlertDailyCap
	emailGuardUpstreamBalanceAlertHourlyCap  = email.EmailGuardUpstreamBalanceAlertHourlyCap
)

var (
	ErrEmailNotConfigured       = email.ErrEmailNotConfigured
	ErrInvalidVerifyCode        = email.ErrInvalidVerifyCode
	ErrVerifyCodeTooFrequent    = email.ErrVerifyCodeTooFrequent
	ErrVerifyCodeMaxAttempts    = email.ErrVerifyCodeMaxAttempts
	ErrInvalidResetToken        = email.ErrInvalidResetToken
	ErrSMTPTargetBlocked        = email.ErrSMTPTargetBlocked
	ErrAllSMTPRelaysUnavailable = email.ErrAllSMTPRelaysUnavailable

	smtpAllowPrivateTargets = &email.SMTPAllowPrivateTargetsFlag
)

type (
	EmailCache                           = email.EmailCache
	VerificationCodeData                 = email.VerificationCodeData
	PasswordResetTokenData               = email.PasswordResetTokenData
	SMTPConfig                           = email.SMTPConfig
	SMTPRelayConfig                      = email.SMTPRelayConfig
	SMTPRelayStatus                      = email.SMTPRelayStatus
	SubsiteApplicationApprovedEmailInput = email.SubsiteApplicationApprovedEmailInput
	EmailTask                            = email.EmailTask
	templatedEmailFallback               = email.TemplatedEmailFallback
)

// SetSMTPAllowPrivateTargetsForTest delegates to email.SetSMTPAllowPrivateTargetsForTest.
func SetSMTPAllowPrivateTargetsForTest(allow bool) {
	email.SetSMTPAllowPrivateTargetsForTest(allow)
}

// SetCloudflareEmailAPIBaseURLForTest delegates to email.SetCloudflareEmailAPIBaseURLForTest.
func SetCloudflareEmailAPIBaseURLForTest(baseURL string) {
	email.SetCloudflareEmailAPIBaseURLForTest(baseURL)
}

// NormalizeEmailRelayProvider delegates to email.NormalizeEmailRelayProvider.
func NormalizeEmailRelayProvider(raw string) string {
	return email.NormalizeEmailRelayProvider(raw)
}

// IsValidEmailRelayProvider delegates to email.IsValidEmailRelayProvider.
func IsValidEmailRelayProvider(raw string) bool {
	return email.IsValidEmailRelayProvider(raw)
}

// IsValidCloudflareAccountID delegates to email.IsValidCloudflareAccountID.
func IsValidCloudflareAccountID(raw string) bool {
	return email.IsValidCloudflareAccountID(raw)
}

// CloudflareEmailPublicTestMessage delegates to email.CloudflareEmailPublicTestMessage.
func CloudflareEmailPublicTestMessage(err error) string {
	return email.CloudflareEmailPublicTestMessage(err)
}

// NormalizeSMTPDispatchStrategy delegates to email.NormalizeSMTPDispatchStrategy.
func NormalizeSMTPDispatchStrategy(raw string) string {
	return email.NormalizeSMTPDispatchStrategy(raw)
}

// IsValidSMTPDispatchStrategy delegates to email.IsValidSMTPDispatchStrategy.
func IsValidSMTPDispatchStrategy(raw string) bool {
	return email.IsValidSMTPDispatchStrategy(raw)
}

// SameSMTPOrigin delegates to email.SameSMTPOrigin.
func SameSMTPOrigin(hostA string, portA int, hostB string, portB int) bool {
	return email.SameSMTPOrigin(hostA, portA, hostB, portB)
}

// SameSMTPRelayOrigin delegates to email.SameSMTPRelayOrigin.
func SameSMTPRelayOrigin(a, b SMTPRelayConfig) bool {
	return email.SameSMTPRelayOrigin(a, b)
}

// GenerateSMTPRelayID delegates to email.GenerateSMTPRelayID.
func GenerateSMTPRelayID() string {
	return email.GenerateSMTPRelayID()
}

// ParseSMTPRelays delegates to email.ParseSMTPRelays.
func ParseSMTPRelays(raw string) []SMTPRelayConfig {
	return email.ParseSMTPRelays(raw)
}

// ParseSMTPRelaysStrict delegates to email.ParseSMTPRelaysStrict.
func ParseSMTPRelaysStrict(raw string) ([]SMTPRelayConfig, error) {
	return email.ParseSMTPRelaysStrict(raw)
}

// ParseSMTPRelaysForAdmin delegates to email.ParseSMTPRelaysForAdmin.
func ParseSMTPRelaysForAdmin(raw string) []SMTPRelayConfig {
	return email.ParseSMTPRelaysForAdmin(raw)
}

// MarshalSMTPRelaysForStorage delegates to email.MarshalSMTPRelaysForStorage.
func MarshalSMTPRelaysForStorage(relays []SMTPRelayConfig) (string, error) {
	return email.MarshalSMTPRelaysForStorage(relays)
}

// CloneSMTPRelaysMasked delegates to email.CloneSMTPRelaysMasked.
func CloneSMTPRelaysMasked(relays []SMTPRelayConfig) []SMTPRelayConfig {
	return email.CloneSMTPRelaysMasked(relays)
}

// WithTransactionalEmail delegates to email.WithTransactionalEmail.
func WithTransactionalEmail(ctx context.Context) context.Context {
	return email.WithTransactionalEmail(ctx)
}

// WithCloudflareEligibleEmail delegates to email.WithCloudflareEligibleEmail.
func WithCloudflareEligibleEmail(ctx context.Context) context.Context {
	return email.WithCloudflareEligibleEmail(ctx)
}

// IsCloudflareEligibleEmailEvent delegates to email.IsCloudflareEligibleEmailEvent.
func IsCloudflareEligibleEmailEvent(event string) bool {
	return email.IsCloudflareEligibleEmailEvent(event)
}

// WithDeprioritizedRelayIDs delegates to email.WithDeprioritizedRelayIDs.
func WithDeprioritizedRelayIDs(ctx context.Context, relayIDs []string) context.Context {
	return email.WithDeprioritizedRelayIDs(ctx, relayIDs)
}

// WithDeliveredRelayRecorder delegates to email.WithDeliveredRelayRecorder.
func WithDeliveredRelayRecorder(ctx context.Context, dst *string) context.Context {
	return email.WithDeliveredRelayRecorder(ctx, dst)
}

// IsTransactionalEmailEvent delegates to email.IsTransactionalEmailEvent.
func IsTransactionalEmailEvent(event string) bool {
	return email.IsTransactionalEmailEvent(event)
}

// ValidateSMTPNoCRLF delegates to email.ValidateSMTPNoCRLF.
func ValidateSMTPNoCRLF(host, username, from, fromName, to, subject string) error {
	return email.ValidateSMTPNoCRLF(host, username, from, fromName, to, subject)
}

func containsSMTPUnsafeChars(v string) bool {
	return email.ContainsSMTPUnsafeChars(v)
}

func parseSMTPAddress(value, field string) (*mail.Address, error) {
	return email.ParseSMTPAddress(value, field)
}

func isSMTPSecurityRejection(err error) bool {
	return email.IsSMTPSecurityRejection(err)
}

func isAmbiguousSMTPSubmissionError(err error) bool {
	return email.IsAmbiguousSMTPSubmissionError(err)
}

func smtpSafeDial(ctx context.Context, addr string) (net.Conn, error) {
	return email.SMTPSafeDial(ctx, addr)
}

func isUnroutableSyntheticEmailDomain(recipient string) bool {
	return email.IsUnroutableSyntheticEmailDomain(recipient)
}

func firstEmailLocale(locales []string) string {
	return email.FirstEmailLocale(locales)
}

func emailRecipientName(addr string) string {
	return email.EmailRecipientName(addr)
}

func sanitizeSubsiteConsoleNoticeURL(raw string) string {
	return email.SanitizeSubsiteConsoleNoticeURL(raw)
}

func subsitePayoutVerifyCodeCacheKey(userID int64, addr string) string {
	return email.SubsitePayoutVerifyCodeCacheKey(userID, addr)
}

func subsiteTenantInfoFromService(tenant *SubsiteTenant) email.SubsiteTenantInfo {
	if tenant == nil {
		return email.SubsiteTenantInfo{}
	}
	return email.SubsiteTenantInfo{
		ID:          tenant.ID,
		DisplayName: tenant.DisplayName(),
		Active:      tenant.IsActive(),
	}
}

func applySubsiteSMTPFromName(ctx context.Context, cfg *SMTPConfig, forceOverride bool) *SMTPConfig {
	tenant, ok := SubsiteTenantFromContext(ctx)
	return email.ApplySubsiteSMTPFromName(subsiteTenantInfoFromService(tenant), ok && tenant != nil, cfg, forceOverride)
}

func emailHostHooks() email.HostHooks {
	return email.HostHooks{
		SubsiteTenantFromContext: func(ctx context.Context) (email.SubsiteTenantInfo, bool) {
			tenant, ok := SubsiteTenantFromContext(ctx)
			if !ok || tenant == nil {
				return email.SubsiteTenantInfo{}, false
			}
			return subsiteTenantInfoFromService(tenant), true
		},
		WithoutSubsiteTenant: WithoutSubsiteTenant,
	}
}

type subsiteTenantResolverAdapter struct {
	svc *SubsiteService
}

func newSubsiteTenantResolverAdapter(svc *SubsiteService) email.SubsiteTenantResolver {
	if svc == nil {
		return nil
	}
	return &subsiteTenantResolverAdapter{svc: svc}
}

func (a *subsiteTenantResolverAdapter) AttachActiveTenantByID(ctx context.Context, subsiteID int64) context.Context {
	if a == nil || a.svc == nil || subsiteID <= 0 {
		return ctx
	}
	if tenant, ok := a.svc.GetActiveTenantByID(ctx, subsiteID); ok && tenant != nil {
		return WithSubsiteTenant(ctx, tenant)
	}
	return ctx
}

func (a *subsiteTenantResolverAdapter) ResolveActiveTenantByUserID(ctx context.Context, userID int64) (context.Context, email.SubsiteTenantInfo, bool) {
	if a == nil || a.svc == nil || userID <= 0 {
		return ctx, email.SubsiteTenantInfo{}, false
	}
	tenant, ok := a.svc.ResolveActiveTenantByUserID(ctx, userID)
	if !ok || tenant == nil {
		return ctx, email.SubsiteTenantInfo{}, false
	}
	return WithSubsiteTenant(ctx, tenant), subsiteTenantInfoFromService(tenant), true
}

func toEmailNotificationInput(input NotificationEmailSendInput) email.NotificationSendInput {
	return email.NotificationSendInput{
		Event:            input.Event,
		Locale:           input.Locale,
		RecipientEmail:   input.RecipientEmail,
		RecipientName:    input.RecipientName,
		UserID:           input.UserID,
		SourceType:       input.SourceType,
		SourceID:         input.SourceID,
		ReminderKey:      input.ReminderKey,
		CooldownScope:    input.CooldownScope,
		CooldownOverride: input.CooldownOverride,
		Variables:        input.Variables,
		RawHTMLVariables: input.RawHTMLVariables,
	}
}

func fromEmailNotificationInput(input email.NotificationSendInput) NotificationEmailSendInput {
	return NotificationEmailSendInput{
		Event:            input.Event,
		Locale:           input.Locale,
		RecipientEmail:   input.RecipientEmail,
		RecipientName:    input.RecipientName,
		UserID:           input.UserID,
		SourceType:       input.SourceType,
		SourceID:         input.SourceID,
		ReminderKey:      input.ReminderKey,
		CooldownScope:    input.CooldownScope,
		CooldownOverride: input.CooldownOverride,
		Variables:        input.Variables,
		RawHTMLVariables: input.RawHTMLVariables,
	}
}

type notificationEmailSenderAdapter struct {
	svc *NotificationEmailService
}

func newNotificationEmailSenderAdapter(svc *NotificationEmailService) email.NotificationSender {
	if svc == nil {
		return nil
	}
	return &notificationEmailSenderAdapter{svc: svc}
}

func (a *notificationEmailSenderAdapter) Send(ctx context.Context, input email.NotificationSendInput) error {
	return a.svc.Send(ctx, fromEmailNotificationInput(input))
}

func (a *notificationEmailSenderAdapter) SendDetailed(ctx context.Context, input email.NotificationSendInput) (bool, error) {
	return a.svc.SendDetailed(ctx, fromEmailNotificationInput(input))
}

func (a *notificationEmailSenderAdapter) ResolveRecipientLocale(ctx context.Context, userID int64, addr string) string {
	return a.svc.ResolveRecipientLocale(ctx, userID, addr)
}

func (a *notificationEmailSenderAdapter) ShouldFallback(err error) bool {
	return shouldFallbackNotificationEmail(err)
}

func (a *notificationEmailSenderAdapter) IsReceiptError(err error) bool {
	var receiptErr notificationEmailReceiptError
	return errors.As(err, &receiptErr)
}

func (a *notificationEmailSenderAdapter) SettingRepo() email.SettingRepository {
	if a == nil || a.svc == nil || a.svc.settingRepo == nil {
		return nil
	}
	return a.svc.settingRepo
}

func (a *notificationEmailSenderAdapter) SubsiteTenantResolver() email.SubsiteTenantResolver {
	if a == nil || a.svc == nil || a.svc.subsiteService == nil {
		return nil
	}
	return newSubsiteTenantResolverAdapter(a.svc.subsiteService)
}

// emailRateGuard adapts email.RateGuard for package-internal callers and tests
// that mutate guard.now directly.
type emailRateGuard struct {
	inner *email.RateGuard
	now   func() time.Time
}

func newEmailRateGuard() *emailRateGuard {
	return wrapEmailRateGuard(email.NewRateGuard())
}

func wrapEmailRateGuard(inner *email.RateGuard) *emailRateGuard {
	if inner == nil {
		inner = email.NewRateGuard()
	}
	g := &emailRateGuard{
		inner: inner,
		now:   time.Now,
	}
	g.inner.SetNowFunc(func() time.Time {
		if g.now != nil {
			return g.now()
		}
		return time.Now()
	})
	return g
}

func (g *emailRateGuard) allow(ctx context.Context, cache EmailCache, input NotificationEmailSendInput) (bool, string) {
	if g == nil {
		return true, "ok"
	}
	return g.inner.Allow(ctx, cache, toEmailNotificationInput(input))
}

func (g *emailRateGuard) allowSubsiteQuota(
	ctx context.Context,
	cache EmailCache,
	event string,
	subsiteID int64,
	hourlyCap int,
	dailyCap int,
) (bool, string) {
	if g == nil {
		return true, "ok"
	}
	return g.inner.AllowSubsiteQuota(ctx, cache, event, subsiteID, hourlyCap, dailyCap)
}

func (g *emailRateGuard) hasLocalCooldown(key string) bool {
	if g == nil {
		return false
	}
	return g.inner.HasLocalCooldown(key)
}

func (g *emailRateGuard) setLocalCooldown(key string, ttl time.Duration) {
	if g == nil {
		return
	}
	g.inner.SetLocalCooldown(key, ttl)
}

func (g *emailRateGuard) acquireLocalCooldown(key string, ttl time.Duration) bool {
	if g == nil {
		return true
	}
	return g.inner.AcquireLocalCooldown(key, ttl)
}

func (g *emailRateGuard) releaseLocalCooldown(key string) {
	if g == nil {
		return
	}
	g.inner.ReleaseLocalCooldown(key)
}

func sendTemplatedOrFallbackEmail(
	ctx context.Context,
	emailSvc *EmailService,
	notifSvc *NotificationEmailService,
	input NotificationEmailSendInput,
	fallback templatedEmailFallback,
) (bool, error) {
	return email.SendTemplatedOrFallback(
		ctx,
		emailSvc.core(),
		newNotificationEmailSenderAdapter(notifSvc),
		toEmailNotificationInput(input),
		fallback,
	)
}

// EmailService wraps email.EmailService while preserving package-internal
// compatibility fields and setter signatures for sibling services and tests.
type EmailService struct {
	innerMu sync.Mutex
	inner   *email.EmailService

	settingRepo              SettingRepository
	cache                    EmailCache
	notificationEmailService *NotificationEmailService
	subsiteSecurityReader    SubsiteSecurityReader
	subsiteService           *SubsiteService

	rateGuardOnce sync.Once
	rateGuard     *emailRateGuard
}

// NewEmailService creates an EmailService backed by internal/service/email.
func NewEmailService(settingRepo SettingRepository, cache EmailCache) *EmailService {
	var repo email.SettingRepository
	if settingRepo != nil {
		repo = settingRepo
	}
	inner := email.NewEmailService(repo, cache)
	inner.SetHostHooks(emailHostHooks())
	return &EmailService{
		inner:       inner,
		settingRepo: settingRepo,
		cache:       cache,
	}
}

func (s *EmailService) core() *email.EmailService {
	if s == nil {
		return nil
	}
	s.innerMu.Lock()
	defer s.innerMu.Unlock()
	if s.inner == nil {
		var repo email.SettingRepository
		if s.settingRepo != nil {
			repo = s.settingRepo
		}
		inner := email.NewEmailService(repo, s.cache)
		inner.SetHostHooks(emailHostHooks())
		if s.notificationEmailService != nil {
			inner.SetNotificationSender(newNotificationEmailSenderAdapter(s.notificationEmailService))
		}
		if s.subsiteSecurityReader != nil {
			inner.SetSubsiteSecurityReader(s.subsiteSecurityReader)
		}
		if s.subsiteService != nil {
			inner.SetSubsiteTenantResolver(newSubsiteTenantResolverAdapter(s.subsiteService))
		}
		s.inner = inner
	}
	return s.inner
}

func (s *EmailService) SetNotificationEmailService(notificationEmailService *NotificationEmailService) {
	if s == nil {
		return
	}
	s.notificationEmailService = notificationEmailService
	s.core().SetNotificationSender(newNotificationEmailSenderAdapter(notificationEmailService))
}

func (s *EmailService) SetSubsiteSecurityReader(reader SubsiteSecurityReader) {
	if s == nil {
		return
	}
	s.subsiteSecurityReader = reader
	var port email.SubsiteSMTPConfigReader
	if reader != nil {
		port = reader
	}
	s.core().SetSubsiteSecurityReader(port)
}

func (s *EmailService) SetSubsiteService(subsiteService *SubsiteService) {
	if s == nil {
		return
	}
	s.subsiteService = subsiteService
	s.core().SetSubsiteTenantResolver(newSubsiteTenantResolverAdapter(subsiteService))
}

func (s *EmailService) resolveSubsiteService() *SubsiteService {
	if s == nil {
		return nil
	}
	if s.subsiteService != nil {
		return s.subsiteService
	}
	if s.notificationEmailService != nil && s.notificationEmailService.subsiteService != nil {
		return s.notificationEmailService.subsiteService
	}
	return nil
}

func (s *EmailService) resolveSiteNameForUser(ctx context.Context, userID int64, fallbackSettingRepo SettingRepository) string {
	var fallback email.SettingRepository
	if fallbackSettingRepo != nil {
		fallback = fallbackSettingRepo
	}
	if s == nil {
		return (*email.EmailService)(nil).ResolveSiteNameForUser(ctx, userID, fallback)
	}
	return s.core().ResolveSiteNameForUser(ctx, userID, fallback)
}

func (s *EmailService) ensureRateGuard() *emailRateGuard {
	s.rateGuardOnce.Do(func() {
		s.rateGuard = wrapEmailRateGuard(s.core().EnsureRateGuard())
	})
	return s.rateGuard
}

func (s *EmailService) checkEmailRateGuard(ctx context.Context, input NotificationEmailSendInput) (bool, string) {
	if s == nil {
		return true, "ok"
	}
	return s.core().CheckEmailRateGuard(ctx, toEmailNotificationInput(input))
}

func (s *EmailService) sendViaPlatformPool(ctx context.Context, to, subject, body string) error {
	return s.core().SendViaPlatformPool(ctx, to, subject, body)
}

func (s *EmailService) GetSMTPConfig(ctx context.Context) (*SMTPConfig, error) {
	return s.core().GetSMTPConfig(ctx)
}

func (s *EmailService) IsPlatformEmailDeliveryConfigured(ctx context.Context) bool {
	return s.core().IsPlatformEmailDeliveryConfigured(ctx)
}

func (s *EmailService) SendEmail(ctx context.Context, to, subject, body string) error {
	return s.core().SendEmail(ctx, to, subject, body)
}

func (s *EmailService) SendEmailWithConfig(config *SMTPConfig, to, subject, body string) error {
	return s.core().SendEmailWithConfig(config, to, subject, body)
}

func (s *EmailService) SendEmailWithConfigContext(ctx context.Context, config *SMTPConfig, to, subject, body string) error {
	return s.core().SendEmailWithConfigContext(ctx, config, to, subject, body)
}

func (s *EmailService) GenerateVerifyCode() (string, error) {
	return s.core().GenerateVerifyCode()
}

func (s *EmailService) SendVerifyCode(ctx context.Context, addr, siteName string, locale ...string) error {
	return s.core().SendVerifyCode(ctx, addr, siteName, locale...)
}

func (s *EmailService) VerifyCode(ctx context.Context, addr, code string) error {
	return s.core().VerifyCode(ctx, addr, code)
}

func (s *EmailService) SendSubsitePayoutVerifyCode(ctx context.Context, userID int64, addr, siteName string, locale ...string) error {
	return s.core().SendSubsitePayoutVerifyCode(ctx, userID, addr, siteName, locale...)
}

func (s *EmailService) VerifySubsitePayoutCode(ctx context.Context, userID int64, addr, code string) error {
	return s.core().VerifySubsitePayoutCode(ctx, userID, addr, code)
}

func (s *EmailService) TestSMTPConnectionWithConfig(config *SMTPConfig) error {
	return s.core().TestSMTPConnectionWithConfig(config)
}

func (s *EmailService) TestSMTPConnectionWithConfigContext(ctx context.Context, config *SMTPConfig) error {
	return s.core().TestSMTPConnectionWithConfigContext(ctx, config)
}

func (s *EmailService) GeneratePasswordResetToken() (string, error) {
	return s.core().GeneratePasswordResetToken()
}

func (s *EmailService) SendPasswordResetEmail(ctx context.Context, addr, siteName, resetURL string, locale ...string) error {
	return s.core().SendPasswordResetEmail(ctx, addr, siteName, resetURL, locale...)
}

func (s *EmailService) SendPasswordResetLinkForSubsiteUser(
	ctx context.Context,
	userID int64,
	addr, siteName, resetURLBase string,
	locale ...string,
) error {
	return s.core().SendPasswordResetLinkForSubsiteUser(ctx, userID, addr, siteName, resetURLBase, locale...)
}

func (s *EmailService) IssuePasswordResetLink(ctx context.Context, addr, siteName, resetURLBase string, locale ...string) (string, bool, error) {
	return s.core().IssuePasswordResetLink(ctx, addr, siteName, resetURLBase, locale...)
}

func (s *EmailService) SendSubsitePasswordResetNotice(ctx context.Context, addr, siteName, reason string) bool {
	return s.core().SendSubsitePasswordResetNotice(ctx, addr, siteName, reason)
}

func (s *EmailService) SendSubsiteApplicationApprovedNotice(ctx context.Context, input SubsiteApplicationApprovedEmailInput) bool {
	return s.core().SendSubsiteApplicationApprovedNotice(ctx, input)
}

func (s *EmailService) SendPasswordResetEmailWithCooldown(ctx context.Context, addr, siteName, resetURL string, locale ...string) error {
	return s.core().SendPasswordResetEmailWithCooldown(ctx, addr, siteName, resetURL, locale...)
}

func (s *EmailService) VerifyPasswordResetToken(ctx context.Context, addr, token string) error {
	return s.core().VerifyPasswordResetToken(ctx, addr, token)
}

func (s *EmailService) ConsumePasswordResetToken(ctx context.Context, addr, token string) error {
	return s.core().ConsumePasswordResetToken(ctx, addr, token)
}

func (s *EmailService) InvalidateConfigCache() {
	s.core().InvalidateConfigCache()
}

func (s *EmailService) GetPrimarySMTPConfig(ctx context.Context) (*SMTPConfig, error) {
	return s.core().GetPrimarySMTPConfig(ctx)
}

func (s *EmailService) GetSavedSMTPRelayByID(ctx context.Context, relayID string) (*SMTPConfig, error) {
	return s.core().GetSavedSMTPRelayByID(ctx, relayID)
}

func (s *EmailService) GetSMTPRelayStatuses(ctx context.Context) []SMTPRelayStatus {
	return s.core().GetSMTPRelayStatuses(ctx)
}

// emailQueueWaitGroup forwards Add/Done/Wait to the underlying email.EmailQueueService
// WaitGroup when initialized via NewEmailQueueService, while remaining zero-value
// usable for struct-literal tests (e.g. &EmailQueueService{stopChan: ...}).
type emailQueueWaitGroup struct {
	target *sync.WaitGroup
	local  sync.WaitGroup
}

func (w *emailQueueWaitGroup) Add(delta int) {
	if w.target != nil {
		w.target.Add(delta)
		return
	}
	w.local.Add(delta)
}

func (w *emailQueueWaitGroup) Done() {
	if w.target != nil {
		w.target.Done()
		return
	}
	w.local.Done()
}

func (w *emailQueueWaitGroup) Wait() {
	if w.target != nil {
		w.target.Wait()
		return
	}
	w.local.Wait()
}

// EmailQueueService wraps email.EmailQueueService while preserving
// SetSubsiteService(*SubsiteService) and package-internal test/worker lifecycle hooks.
type EmailQueueService struct {
	inner          *email.EmailQueueService
	emailService   *EmailService
	subsiteService *SubsiteService
	taskChan       chan EmailTask
	wg             emailQueueWaitGroup
	stopChan       chan struct{}
}

// NewEmailQueueService creates an EmailQueueService backed by internal/service/email.
func NewEmailQueueService(emailService *EmailService, workers int) *EmailQueueService {
	inner := email.NewEmailQueueService(emailService.core(), workers)
	return &EmailQueueService{
		inner:        inner,
		emailService: emailService,
		taskChan:     inner.TaskChan(),
		wg:           emailQueueWaitGroup{target: inner.WaitGroup()},
		stopChan:     inner.StopChan(),
	}
}

func (s *EmailQueueService) SetSubsiteService(subsiteService *SubsiteService) {
	if s == nil {
		return
	}
	s.subsiteService = subsiteService
	if s.inner != nil {
		s.inner.SetSubsiteTenantResolver(newSubsiteTenantResolverAdapter(subsiteService))
	}
}

func (s *EmailQueueService) EnqueueVerifyCode(addr, siteName string, locale ...string) error {
	return s.EnqueueVerifyCodeWithSubsite(0, addr, siteName, locale...)
}

func (s *EmailQueueService) EnqueueVerifyCodeWithSubsite(subsiteID int64, addr, siteName string, locale ...string) error {
	if s.inner != nil {
		return s.inner.EnqueueVerifyCodeWithSubsite(subsiteID, addr, siteName, locale...)
	}
	task := EmailTask{
		Email:     addr,
		SiteName:  siteName,
		TaskType:  TaskTypeVerifyCode,
		Locale:    firstEmailLocale(locale),
		SubsiteID: subsiteID,
	}
	select {
	case s.taskChan <- task:
		return nil
	default:
		return fmt.Errorf("email queue is full")
	}
}

func (s *EmailQueueService) EnqueuePasswordReset(addr, siteName, resetURL string, locale ...string) error {
	return s.EnqueuePasswordResetWithSubsite(0, addr, siteName, resetURL, locale...)
}

func (s *EmailQueueService) EnqueuePasswordResetWithSubsite(subsiteID int64, addr, siteName, resetURL string, locale ...string) error {
	if s.inner != nil {
		return s.inner.EnqueuePasswordResetWithSubsite(subsiteID, addr, siteName, resetURL, locale...)
	}
	task := EmailTask{
		Email:     addr,
		SiteName:  siteName,
		TaskType:  TaskTypePasswordReset,
		ResetURL:  resetURL,
		Locale:    firstEmailLocale(locale),
		SubsiteID: subsiteID,
	}
	select {
	case s.taskChan <- task:
		return nil
	default:
		return fmt.Errorf("email queue is full")
	}
}

func (s *EmailQueueService) Stop() {
	if s == nil || s.inner == nil {
		return
	}
	s.inner.Stop()
}
