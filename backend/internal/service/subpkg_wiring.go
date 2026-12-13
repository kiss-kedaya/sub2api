package service

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service/announcement"
	"github.com/Wei-Shaw/sub2api/internal/service/backup"
	"github.com/Wei-Shaw/sub2api/internal/service/captcha"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	subinvoice "github.com/Wei-Shaw/sub2api/internal/service/invoice"
	"github.com/Wei-Shaw/sub2api/internal/service/ticket"
)

// Host-level constructors and adapters wiring package-service runtime hooks
// (subsite context resolution, leader locks, settings broadcast, user repos)
// directly into vertical subpackage services without wrapper structs.

// --- Backup ---

// NewBackupService constructs backup.BackupService and binds host runtime hooks.
func NewBackupService(
	settingRepo SettingRepository,
	cfg *config.Config,
	encryptor SecretEncryptor,
	storeFactory backup.BackupObjectStoreFactory,
	dumper backup.DBDumper,
) *backup.BackupService {
	svc := backup.NewBackupService(settingRepo, cfg, encryptor, storeFactory, dumper)
	svc.SetRuntimeHooks(backup.RuntimeHooks{
		BackgroundJobsDisabled: BackgroundJobsDisabled,
		AcquireLeaderLock: func(ctx context.Context, cache backup.LeaderLockCache, db *sql.DB, key, owner string, ttl time.Duration) (func(), bool) {
			return tryAcquireSingletonLeaderLock(ctx, cache, db, key, owner, ttl)
		},
	})
	return svc
}

// --- Announcement ---

func announcementTenantFromContext(ctx context.Context) (*announcement.SubsiteTenantInfo, bool) {
	tenant, ok := SubsiteTenantFromContext(ctx)
	if !ok || tenant == nil {
		return nil, false
	}
	return &announcement.SubsiteTenantInfo{
		ID:                    tenant.ID,
		Active:                tenant.IsActive(),
		ShowMainAnnouncements: tenant.ShowMainAnnouncements,
	}, true
}

func toAnnouncementUserAccount(u *User) *announcement.UserAccount {
	if u == nil {
		return nil
	}
	return &announcement.UserAccount{
		ID:        u.ID,
		Email:     u.Email,
		Username:  u.Username,
		Balance:   u.Balance,
		SubsiteID: u.SubsiteID,
	}
}

type announcementUserRepoAdapter struct {
	repo UserRepository
}

func (a *announcementUserRepoAdapter) GetByID(ctx context.Context, id int64) (*announcement.UserAccount, error) {
	u, err := a.repo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return toAnnouncementUserAccount(u), nil
}

func (a *announcementUserRepoAdapter) ListWithFilters(
	ctx context.Context,
	params pagination.PaginationParams,
	filters announcement.UserListFilters,
) ([]announcement.UserAccount, *pagination.PaginationResult, error) {
	users, page, err := a.repo.ListWithFilters(ctx, params, UserListFilters{
		Search:               filters.Search,
		IncludeSubscriptions: filters.IncludeSubscriptions,
		IncludeAllowedGroups: filters.IncludeAllowedGroups,
		IncludeLastUsedAt:    filters.IncludeLastUsedAt,
	})
	if err != nil {
		return nil, nil, err
	}
	out := make([]announcement.UserAccount, len(users))
	for i := range users {
		out[i] = *toAnnouncementUserAccount(&users[i])
	}
	return out, page, nil
}

type announcementUserSubRepoAdapter struct {
	repo UserSubscriptionRepository
}

func (a *announcementUserSubRepoAdapter) ListActiveByUserID(ctx context.Context, userID int64) ([]announcement.ActiveSubscription, error) {
	subs, err := a.repo.ListActiveByUserID(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]announcement.ActiveSubscription, len(subs))
	for i := range subs {
		out[i] = announcement.ActiveSubscription{GroupID: subs[i].GroupID}
	}
	return out, nil
}

type announcementUserSubBatchRepoAdapter struct {
	announcementUserSubRepoAdapter
	batch announcement.UserSubActiveGroupBatchReader
}

func (a *announcementUserSubBatchRepoAdapter) ListActiveGroupIDsByUserIDs(ctx context.Context, userIDs []int64) (map[int64]map[int64]struct{}, error) {
	return a.batch.ListActiveGroupIDsByUserIDs(ctx, userIDs)
}

func wrapAnnouncementUserSubRepo(repo UserSubscriptionRepository) announcement.UserSubscriptionReader {
	if repo == nil {
		return nil
	}
	base := announcementUserSubRepoAdapter{repo: repo}
	if batch, ok := repo.(announcement.UserSubActiveGroupBatchReader); ok {
		return &announcementUserSubBatchRepoAdapter{
			announcementUserSubRepoAdapter: base,
			batch:                          batch,
		}
	}
	return &base
}

// NewAnnouncementService constructs announcement.AnnouncementService with host adapters and runtime hooks.
func NewAnnouncementService(
	announcementRepo announcement.AnnouncementRepository,
	readRepo announcement.AnnouncementReadRepository,
	userRepo UserRepository,
	userSubRepo UserSubscriptionRepository,
) *announcement.AnnouncementService {
	var users announcement.UserReader
	if userRepo != nil {
		users = &announcementUserRepoAdapter{repo: userRepo}
	}
	svc := announcement.NewAnnouncementService(
		announcementRepo,
		readRepo,
		users,
		wrapAnnouncementUserSubRepo(userSubRepo),
	)
	svc.SetRuntimeHooks(announcement.RuntimeHooks{
		ResolveTenant: announcementTenantFromContext,
	})
	return svc
}

// --- Ticket ---

type ticketUserRepoAdapter struct {
	repo UserRepository
}

func toTicketUserAccount(u *User) *ticket.UserAccount {
	if u == nil {
		return nil
	}
	return &ticket.UserAccount{
		ID:        u.ID,
		Email:     u.Email,
		Username:  u.Username,
		Balance:   u.Balance,
		Active:    u.IsActive(),
		Admin:     u.IsAdmin(),
		Deleted:   u.DeletedAt != nil,
		SubsiteID: u.SubsiteID,
	}
}

func (a *ticketUserRepoAdapter) GetByID(ctx context.Context, id int64) (*ticket.UserAccount, error) {
	u, err := a.repo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return toTicketUserAccount(u), nil
}

func (a *ticketUserRepoAdapter) GetFirstAdmin(ctx context.Context) (*ticket.UserAccount, error) {
	u, err := a.repo.GetFirstAdmin(ctx)
	if err != nil {
		return nil, err
	}
	return toTicketUserAccount(u), nil
}

type ticketNotificationEmailAdapter struct {
	svc *NotificationEmailService
}

func (a *ticketNotificationEmailAdapter) ResolveRecipientLocale(ctx context.Context, userID int64, addr string) string {
	if a == nil || a.svc == nil {
		return ""
	}
	return a.svc.ResolveRecipientLocale(ctx, userID, addr)
}

func (a *ticketNotificationEmailAdapter) HasSubsiteResolver() bool {
	return a != nil && a.svc != nil && a.svc.subsiteService != nil
}

func (a *ticketNotificationEmailAdapter) ResolveSubsiteOriginByUserID(ctx context.Context, userID int64) (string, bool) {
	if a == nil || a.svc == nil || a.svc.subsiteService == nil {
		return "", false
	}
	tenant, ok := a.svc.subsiteService.ResolveActiveTenantByUserID(ctx, userID)
	if !ok || tenant == nil || !tenant.IsActive() {
		return "", false
	}
	origin := tenant.Origin()
	return origin, origin != ""
}

func (a *ticketNotificationEmailAdapter) SettingReader() ticket.SettingReader {
	if a == nil || a.svc == nil || a.svc.settingRepo == nil {
		return nil
	}
	return a.svc.settingRepo
}

func (a *ticketNotificationEmailAdapter) Send(ctx context.Context, input ticket.EmailSendInput) error {
	if a == nil || a.svc == nil {
		return errors.New("notification email service is not configured")
	}
	return a.svc.Send(ctx, NotificationEmailSendInput{
		Event:            input.Event,
		Locale:           input.Locale,
		RecipientEmail:   input.RecipientEmail,
		RecipientName:    input.RecipientName,
		UserID:           input.UserID,
		SourceType:       input.SourceType,
		SourceID:         input.SourceID,
		Variables:        input.Variables,
		RawHTMLVariables: input.RawHTMLVariables,
	})
}

func (*ticketNotificationEmailAdapter) IsReceiptError(err error) bool {
	var receiptErr notificationEmailReceiptError
	return errors.As(err, &receiptErr)
}

// NewTicketService constructs ticket.TicketService with host adapters and runtime hooks.
func NewTicketService(repo ticket.TicketRepository, users UserRepository) *ticket.TicketService {
	var userReader ticket.UserReader
	if users != nil {
		userReader = &ticketUserRepoAdapter{repo: users}
	}
	svc := ticket.NewTicketService(repo, userReader)
	svc.SetRuntimeHooks(ticket.RuntimeHooks{
		BackgroundJobsDisabled: BackgroundJobsDisabled,
		ResolveTenant: func(ctx context.Context) (*ticket.SubsiteTenantInfo, bool) {
			tenant, ok := SubsiteTenantFromContext(ctx)
			if !ok || tenant == nil {
				return nil, false
			}
			return &ticket.SubsiteTenantInfo{
				ID:     tenant.ID,
				Active: tenant.IsActive(),
				Origin: tenant.Origin(),
			}, true
		},
	})
	return svc
}

// ProvideTicketService constructs ticket.TicketService with email notification wiring and background worker.
func ProvideTicketService(repo ticket.TicketRepository, users UserRepository, queue *email.EmailQueueService, notifications *NotificationEmailService) *ticket.TicketService {
	svc := NewTicketService(repo, users)
	if notifications != nil {
		svc.SetEmailSender(&ticketNotificationEmailAdapter{svc: notifications})
		if notifications.settingRepo != nil {
			svc.SetSettingRepository(notifications.settingRepo)
		}
	}
	svc.EnableEmailWake()
	if queue != nil && notifications != nil && !BackgroundJobsDisabled() {
		wg := queue.WaitGroup()
		stopCh := queue.StopChan()
		if wg != nil && stopCh != nil {
			wg.Add(1)
			go func() {
				defer wg.Done()
				svc.RunEmailWorker(stopCh)
			}()
		}
	}
	return svc
}

// --- Captcha ---

type turnstileSettingsAdapter struct {
	settingService *SettingService
}

func (a *turnstileSettingsAdapter) IsTurnstileEnabled(ctx context.Context) bool {
	if a == nil || a.settingService == nil {
		return false
	}
	return a.settingService.IsTurnstileEnabled(ctx)
}

func (a *turnstileSettingsAdapter) GetTurnstileSecretKey(ctx context.Context) string {
	if a == nil || a.settingService == nil {
		return ""
	}
	return a.settingService.GetTurnstileSecretKey(ctx)
}

func (a *turnstileSettingsAdapter) LoadMainSiteHostSettings(ctx context.Context) (frontendURL, apiBaseURL string, cfg *config.Config, err error) {
	if a == nil || a.settingService == nil {
		return "", "", nil, nil
	}
	if a.settingService.settingRepo != nil {
		rawFrontend, readErr := a.settingService.settingRepo.GetValue(ctx, SettingKeyFrontendURL)
		if readErr != nil {
			if !errors.Is(readErr, ErrSettingNotFound) {
				return "", "", nil, readErr
			}
		} else {
			frontendURL = rawFrontend
		}
		rawAPIBase, readErr := a.settingService.settingRepo.GetValue(ctx, SettingKeyAPIBaseURL)
		if readErr != nil {
			if !errors.Is(readErr, ErrSettingNotFound) {
				return "", "", nil, readErr
			}
		} else {
			apiBaseURL = rawAPIBase
		}
	}
	return frontendURL, apiBaseURL, a.settingService.cfg, nil
}

// NewTurnstileService constructs captcha.TurnstileService with host subsite/domain runtime hooks.
func NewTurnstileService(settingService *SettingService, verifier captcha.TurnstileVerifier) *captcha.TurnstileService {
	var settings captcha.TurnstileSettings
	if settingService != nil {
		settings = &turnstileSettingsAdapter{settingService: settingService}
	}
	svc := captcha.NewTurnstileService(settings, verifier)
	svc.SetRuntimeHooks(captcha.TurnstileRuntimeHooks{
		ResolveTenant: func(ctx context.Context) (*captcha.SubsiteTenantInfo, bool) {
			tenant, ok := SubsiteTenantFromContext(ctx)
			if !ok || tenant == nil {
				return nil, false
			}
			return &captcha.SubsiteTenantInfo{
				Domain: tenant.Domain,
				Active: tenant.IsActive(),
			}, true
		},
		HasUnsafeChars:        hasUnsafeSubsiteChars,
		StripHostPort:         StripHostPort,
		NormalizePublicDomain: NormalizeSubsiteDomain,
	})
	return svc
}

// NewAliyunCaptchaService constructs captcha.AliyunCaptchaService.
func NewAliyunCaptchaService(_ *SettingService, verifier captcha.AliyunCaptchaVerifier) *captcha.AliyunCaptchaService {
	return captcha.NewAliyunCaptchaService(verifier)
}

// NewTencentCaptchaService constructs captcha.TencentCaptchaService.
func NewTencentCaptchaService(settingService *SettingService, verifier captcha.TencentCaptchaVerifier) *captcha.TencentCaptchaService {
	var settings captcha.TencentCaptchaSettings
	if settingService != nil {
		settings = settingService
	}
	return captcha.NewTencentCaptchaService(settings, verifier)
}

// --- Invoice ---

// NewInvoiceService constructs invoice.InvoiceService with host runtime hooks.
func NewInvoiceService(
	repo subinvoice.InvoiceRepository,
	settingRepo SettingRepository,
	settingService *SettingService,
	billingCacheService *BillingCacheService,
	authCacheInvalidator APIKeyAuthCacheInvalidator,
	encryptionKey payment.EncryptionKey,
) *subinvoice.InvoiceService {
	svc := subinvoice.NewInvoiceService(repo, settingRepo, encryptionKey)
	svc.SetRuntimeHooks(subinvoice.RuntimeHooks{
		SubsiteTenantIDFromContext: func(ctx context.Context) int64 {
			tenant, ok := SubsiteTenantFromContext(ctx)
			if ok && tenant != nil && tenant.IsActive() && tenant.ID > 0 {
				return tenant.ID
			}
			return 0
		},
		OnSettingsChanged: func(ctx context.Context) {
			if settingService != nil {
				settingService.notifySettingsChanged()
				settingService.broadcastSettingsChanged(ctx)
			}
		},
		OnCommittedBalanceChange: func(ctx context.Context, userID int64, prefix string, delta float64) {
			syncCommittedLiveBalanceAdjustment(
				billingCacheService,
				userID,
				newLiveBalanceAdjustmentEventID(prefix),
				delta,
			)
			if authCacheInvalidator != nil {
				authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, userID)
			}
		},
	})
	return svc
}

// --- Email ---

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

// NewEmailService constructs email.EmailService with host subsite context hooks.
func NewEmailService(settingRepo SettingRepository, cache email.EmailCache) *email.EmailService {
	var repo email.SettingRepository
	if settingRepo != nil {
		repo = settingRepo
	}
	svc := email.NewEmailService(repo, cache)
	svc.SetHostHooks(emailHostHooks())
	return svc
}

// NewEmailQueueService constructs email.EmailQueueService.
func NewEmailQueueService(emailService *email.EmailService, workers int) *email.EmailQueueService {
	return email.NewEmailQueueService(emailService, workers)
}

// WireEmailSubsiteService attaches SubsiteService tenant resolution to an email.EmailService.
func WireEmailSubsiteService(emailSvc *email.EmailService, subsiteSvc *SubsiteService) {
	if emailSvc == nil {
		return
	}
	emailSvc.SetSubsiteTenantResolver(newSubsiteTenantResolverAdapter(subsiteSvc))
}

// WireEmailQueueSubsiteService attaches SubsiteService tenant resolution to an email.EmailQueueService.
func WireEmailQueueSubsiteService(queueSvc *email.EmailQueueService, subsiteSvc *SubsiteService) {
	if queueSvc == nil {
		return
	}
	queueSvc.SetSubsiteTenantResolver(newSubsiteTenantResolverAdapter(subsiteSvc))
}

func resolveSubsiteServiceFromEmail(emailSvc *email.EmailService) *SubsiteService {
	if emailSvc == nil {
		return nil
	}
	if a, ok := emailSvc.SubsiteTenantResolver().(*subsiteTenantResolverAdapter); ok && a != nil {
		return a.svc
	}
	return nil
}

func resolveSubsiteServiceFromEmailQueue(queueSvc *email.EmailQueueService) *SubsiteService {
	if queueSvc == nil {
		return nil
	}
	if a, ok := queueSvc.SubsiteTenantResolver().(*subsiteTenantResolverAdapter); ok && a != nil {
		return a.svc
	}
	return nil
}

func announcementVisibleForUserSubsite(ctx context.Context, user *User, a announcement.Announcement) bool {
	tenant, _ := announcementTenantFromContext(ctx)
	return announcement.VisibleForUserSubsite(tenant, toAnnouncementUserAccount(user), a)
}

func applySubsiteSMTPFromName(ctx context.Context, cfg *email.SMTPConfig, forceOverride bool) *email.SMTPConfig {
	tenant, ok := SubsiteTenantFromContext(ctx)
	return email.ApplySubsiteSMTPFromName(subsiteTenantInfoFromService(tenant), ok && tenant != nil, cfg, forceOverride)
}

func sendTemplatedOrFallbackEmail(
	ctx context.Context,
	emailSvc *email.EmailService,
	notifSvc *NotificationEmailService,
	input NotificationEmailSendInput,
	fallback email.TemplatedEmailFallback,
) (bool, error) {
	var sender email.NotificationSender
	if notifSvc != nil {
		sender = newNotificationEmailSenderAdapter(notifSvc)
	} else if emailSvc != nil {
		sender = emailSvc.NotificationSender()
	}
	return email.SendTemplatedOrFallback(ctx, emailSvc, sender, toEmailNotificationInput(input), fallback)
}
