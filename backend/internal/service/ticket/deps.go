package ticket

import (
	"context"
	"fmt"
	"net/mail"
	"os"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// Domain-local setting constants and error matching the shared ApplicationError wire code.
const (
	SettingKeyFrontendURL      = "frontend_url"
	SettingKeyAPIBaseURL       = "api_base_url"
	SettingKeyTicketAdminEmail = "ticket_admin_email"
	SettingKeyTicketMinBalance = "ticket_min_balance"

	EmailEventTicketReply       = "ticket.reply"
	EmailEventTicketAdminNotify = "ticket.admin_notify"
	EmailLocaleChinese          = "zh"

	disableBackgroundJobsEnv = "SUB2API_DISABLE_BACKGROUND_JOBS"
)

var ErrSettingNotFound = infraerrors.NotFound("SETTING_NOT_FOUND", "setting not found")

// UserAccount holds the minimal user fields required for ticket authorization and notifications.
type UserAccount struct {
	ID        int64
	Email     string
	Username  string
	Balance   float64
	Active    bool
	Admin     bool
	Deleted   bool
	SubsiteID *int64
}

// UserReader is the narrow user lookup port required by TicketService.
type UserReader interface {
	GetByID(ctx context.Context, id int64) (*UserAccount, error)
	GetFirstAdmin(ctx context.Context) (*UserAccount, error)
}

// SettingReader is the narrow settings lookup port required by TicketService.
type SettingReader interface {
	GetValue(ctx context.Context, key string) (string, error)
}

// EmailSendInput is the decoupled payload delivered through EmailSender.
type EmailSendInput struct {
	Event            string
	Locale           string
	RecipientEmail   string
	RecipientName    string
	UserID           int64
	SourceType       string
	SourceID         string
	Variables        map[string]string
	RawHTMLVariables map[string]string
}

// EmailSender is the narrow notification-email port required by TicketService so
// package ticket stays decoupled from package service and package email.
type EmailSender interface {
	ResolveRecipientLocale(ctx context.Context, userID int64, email string) string
	HasSubsiteResolver() bool
	ResolveSubsiteOriginByUserID(ctx context.Context, userID int64) (string, bool)
	SettingReader() SettingReader
	Send(ctx context.Context, input EmailSendInput) error
	IsReceiptError(err error) bool
}

// SubsiteTenantInfo captures the minimal tenant fields read from request context.
type SubsiteTenantInfo struct {
	ID     int64
	Active bool
	Origin string
}

// RuntimeHooks injects host-level process switches and subsite tenant lookup.
type RuntimeHooks struct {
	BackgroundJobsDisabled func() bool
	ResolveTenant          func(ctx context.Context) (*SubsiteTenantInfo, bool)
}

// SetRuntimeHooks attaches optional host runtime hooks to TicketService.
func (s *TicketService) SetRuntimeHooks(hooks RuntimeHooks) {
	if s == nil {
		return
	}
	s.hooks = hooks
}

func (s *TicketService) backgroundJobsDisabled() bool {
	if s != nil && s.hooks.BackgroundJobsDisabled != nil {
		return s.hooks.BackgroundJobsDisabled()
	}
	v := strings.ToLower(strings.TrimSpace(os.Getenv(disableBackgroundJobsEnv)))
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

func (s *TicketService) resolveTenant(ctx context.Context) (*SubsiteTenantInfo, bool) {
	if s != nil && s.hooks.ResolveTenant != nil {
		return s.hooks.ResolveTenant(ctx)
	}
	return nil, false
}

func parseEmailAddress(value, field string) (*mail.Address, error) {
	if strings.ContainsAny(value, "\r\n") {
		return nil, fmt.Errorf("invalid SMTP %s address: contains a line break", field)
	}
	cleaned := strings.TrimSpace(value)
	address, err := mail.ParseAddress(cleaned)
	if err != nil || strings.TrimSpace(address.Address) == "" {
		if err == nil {
			err = fmt.Errorf("address is empty")
		}
		return nil, fmt.Errorf("invalid SMTP %s address: %w", field, err)
	}
	return address, nil
}
