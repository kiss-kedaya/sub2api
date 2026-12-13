package service

import (
	"context"
	"errors"

	"github.com/Wei-Shaw/sub2api/internal/service/ticket"
)

// Vertical subpackage compatibility aliases: all support ticket domain logic lives
// in internal/service/ticket while preserving 100% source compatibility for
// existing callers in handler, repository, wire, and sibling services.
const (
	TicketMessagePageSize              = ticket.TicketMessagePageSize
	DefaultTicketMinCreateBalance      = ticket.DefaultTicketMinCreateBalance
	TicketMaxAttachmentBytes           = ticket.TicketMaxAttachmentBytes
	TicketMaxAttachmentsPerMessage     = ticket.TicketMaxAttachmentsPerMessage
	TicketMaxImageDimension            = ticket.TicketMaxImageDimension
	TicketMaxImagePixels               = ticket.TicketMaxImagePixels
	TicketMaxPendingAttachmentsPerUser = ticket.TicketMaxPendingAttachmentsPerUser
	TicketImageOnlyContent             = ticket.TicketImageOnlyContent
)

var (
	ErrTicketNotFound              = ticket.ErrTicketNotFound
	ErrTicketClosed                = ticket.ErrTicketClosed
	ErrTicketClientConflict        = ticket.ErrTicketClientConflict
	ErrTicketDailyLimit            = ticket.ErrTicketDailyLimit
	ErrTicketRateLimit             = ticket.ErrTicketRateLimit
	ErrTicketReadCursor            = ticket.ErrTicketReadCursor
	ErrTicketAttachmentNotFound    = ticket.ErrTicketAttachmentNotFound
	ErrTicketAttachmentTooLarge    = ticket.ErrTicketAttachmentTooLarge
	ErrTicketAttachmentUnsupported = ticket.ErrTicketAttachmentUnsupported
	ErrTicketAttachmentInvalid     = ticket.ErrTicketAttachmentInvalid
)

type (
	Ticket                      = ticket.Ticket
	TicketMessage               = ticket.TicketMessage
	TicketDetail                = ticket.TicketDetail
	TicketRequester             = ticket.TicketRequester
	TicketStats                 = ticket.TicketStats
	TicketActor                 = ticket.TicketActor
	TicketFilter                = ticket.TicketFilter
	CreateTicketInput           = ticket.CreateTicketInput
	AdminCreateTicketInput      = ticket.AdminCreateTicketInput
	ReplyTicketInput            = ticket.ReplyTicketInput
	UpdateTicketInput           = ticket.UpdateTicketInput
	TicketChange                = ticket.TicketChange
	TicketRepository            = ticket.TicketRepository
	TicketAttachment            = ticket.TicketAttachment
	TicketAttachmentContent     = ticket.TicketAttachmentContent
	UploadTicketAttachmentInput = ticket.UploadTicketAttachmentInput
	TicketAttachmentRecord      = ticket.TicketAttachmentRecord
)

// TicketActive delegates to ticket.TicketActive.
func TicketActive(status string) bool {
	return ticket.TicketActive(status)
}

// IsAllowedTicketImageContentType delegates to ticket.IsAllowedTicketImageContentType.
func IsAllowedTicketImageContentType(value string) bool {
	return ticket.IsAllowedTicketImageContentType(value)
}

func detectTicketImage(raw []byte) (string, int, int, error) {
	return ticket.DetectImage(raw)
}

func sanitizeTicketAttachmentFileName(raw, contentType string) string {
	return ticket.SanitizeAttachmentFileName(raw, contentType)
}

func ticketNormalizeAttachmentIDs(ids []int64) ([]int64, error) {
	return ticket.NormalizeAttachmentIDs(ids)
}

func ticketInvalid(message string) error {
	return ticket.InvalidRequest(message)
}

func ticketEmailLink(ctx context.Context, settings SettingRepository, path string) string {
	return ticket.EmailLink(ctx, settings, path)
}

func ticketReplyEmailTemplate(chinese bool) string {
	return ticket.ReplyEmailTemplate(chinese)
}

func ticketAdminNotifyEmailTemplate(chinese bool) string {
	return ticket.AdminNotifyEmailTemplate(chinese)
}

func ticketEmailPreviewConversation(chinese bool) string {
	return ticket.EmailPreviewConversation(chinese)
}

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

func (a *ticketNotificationEmailAdapter) ResolveRecipientLocale(ctx context.Context, userID int64, email string) string {
	if a == nil || a.svc == nil {
		return ""
	}
	return a.svc.ResolveRecipientLocale(ctx, userID, email)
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

// TicketService wraps ticket.TicketService while keeping package-level source
// compatibility for existing callers and tests.
type TicketService struct {
	*ticket.TicketService
	notificationEmails *NotificationEmailService
}

// NewTicketService constructs a TicketService backed by internal/service/ticket.
func NewTicketService(repo TicketRepository, users UserRepository) *TicketService {
	var userReader ticket.UserReader
	if users != nil {
		userReader = &ticketUserRepoAdapter{repo: users}
	}
	inner := ticket.NewTicketService(repo, userReader)
	inner.SetRuntimeHooks(ticket.RuntimeHooks{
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
	return &TicketService{TicketService: inner}
}

// ProvideTicketService constructs TicketService with email notification wiring and background worker.
func ProvideTicketService(repo TicketRepository, users UserRepository, queue *EmailQueueService, notifications *NotificationEmailService) *TicketService {
	svc := NewTicketService(repo, users)
	svc.notificationEmails = notifications
	if notifications != nil {
		svc.SetEmailSender(&ticketNotificationEmailAdapter{svc: notifications})
		if notifications.settingRepo != nil {
			svc.SetSettingRepository(notifications.settingRepo)
		}
	}
	svc.EnableEmailWake()
	if queue != nil && notifications != nil && !BackgroundJobsDisabled() {
		queue.wg.Add(1)
		go func() {
			defer queue.wg.Done()
			svc.RunEmailWorker(queue.stopChan)
		}()
	}
	return svc
}

// SetSettingRepository delegates to ticket.TicketService.SetSettingRepository.
func (s *TicketService) SetSettingRepository(settings SettingRepository) {
	if s == nil || s.TicketService == nil {
		return
	}
	s.TicketService.SetSettingRepository(settings)
}

func (s *TicketService) syncNotificationEmails() {
	if s == nil || s.TicketService == nil || s.notificationEmails == nil {
		return
	}
	s.SetEmailSender(&ticketNotificationEmailAdapter{svc: s.notificationEmails})
}

func (s *TicketService) sendTicketUserReplyEmail(ctx context.Context, detail *TicketDetail, messageID int64) error {
	s.syncNotificationEmails()
	return s.SendUserReplyEmail(ctx, detail, messageID)
}

func (s *TicketService) runTicketEmailWorker(stop <-chan struct{}) {
	if s == nil || s.TicketService == nil {
		return
	}
	s.RunEmailWorker(stop)
}
