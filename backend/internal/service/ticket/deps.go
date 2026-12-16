package ticket

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/mail"
	"os"
	"strconv"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// Domain-local setting constants and error matching the shared ApplicationError wire code.
const (
	SettingKeyFrontendURL      = "frontend_url"
	SettingKeyAPIBaseURL       = "api_base_url"
	SettingKeyTicketAdminEmail = "ticket_admin_email"
	SettingKeyTicketMinBalance = "ticket_min_balance"
	SettingKeyTicketDailyLimit = "ticket_daily_limit"

	MaxTicketMinCreateBalance = 100000.0
	DefaultTicketDailyLimit   = 1
	MaxTicketDailyLimit       = 100

	EmailEventTicketReply       = "ticket.reply"
	EmailEventTicketAdminNotify = "ticket.admin_notify"
	EmailLocaleChinese          = "zh"

	disableBackgroundJobsEnv = "SUB2API_DISABLE_BACKGROUND_JOBS"
)

// SubsiteTicketSettings stores per-subsite optional overrides for ticket gates.
// Nil fields inherit the platform global setting; 0 explicitly disables the gate.
type SubsiteTicketSettings struct {
	MinBalance *float64 `json:"min_balance"`
	DailyLimit *int     `json:"daily_limit"`
}

// SubsiteTicketSettingsKey returns the settings-table key for a subsite's ticket policy.
func SubsiteTicketSettingsKey(subsiteID int64) string {
	return fmt.Sprintf("subsite:%d:ticket_settings", subsiteID)
}

// ValidateTicketMinBalance validates ticket_min_balance bounds (0..MaxTicketMinCreateBalance).
func ValidateTicketMinBalance(v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > MaxTicketMinCreateBalance {
		return infraerrors.BadRequest(
			"INVALID_TICKET_MIN_BALANCE",
			fmt.Sprintf("ticket_min_balance must be between 0 and %.0f", MaxTicketMinCreateBalance),
		)
	}
	return nil
}

// ValidateTicketDailyLimit validates ticket_daily_limit bounds (0..MaxTicketDailyLimit).
func ValidateTicketDailyLimit(v int) error {
	if v < 0 || v > MaxTicketDailyLimit {
		return infraerrors.BadRequest(
			"INVALID_TICKET_DAILY_LIMIT",
			fmt.Sprintf("ticket_daily_limit must be between 0 and %d", MaxTicketDailyLimit),
		)
	}
	return nil
}

// ParseTicketMinBalance parses a stored setting value, returning DefaultTicketMinCreateBalance on blank/invalid values.
func ParseTicketMinBalance(raw string) float64 {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultTicketMinCreateBalance
	}
	parsed, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
		return DefaultTicketMinCreateBalance
	}
	if parsed <= 0 {
		return 0
	}
	if parsed > MaxTicketMinCreateBalance {
		return MaxTicketMinCreateBalance
	}
	return parsed
}

// ParseTicketDailyLimit parses a stored setting value, returning DefaultTicketDailyLimit on blank/invalid values.
func ParseTicketDailyLimit(raw string) int {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultTicketDailyLimit
	}
	parsed, err := strconv.Atoi(trimmed)
	if err != nil {
		return DefaultTicketDailyLimit
	}
	if parsed <= 0 {
		return 0
	}
	if parsed > MaxTicketDailyLimit {
		return MaxTicketDailyLimit
	}
	return parsed
}

// ParseSubsiteTicketSettings decodes stored JSON override; invalid JSON falls back to nil overrides.
func ParseSubsiteTicketSettings(raw string) SubsiteTicketSettings {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return SubsiteTicketSettings{}
	}
	var cfg SubsiteTicketSettings
	if err := json.Unmarshal([]byte(trimmed), &cfg); err != nil {
		return SubsiteTicketSettings{}
	}
	if cfg.MinBalance != nil {
		if err := ValidateTicketMinBalance(*cfg.MinBalance); err != nil {
			cfg.MinBalance = nil
		}
	}
	if cfg.DailyLimit != nil {
		if err := ValidateTicketDailyLimit(*cfg.DailyLimit); err != nil {
			cfg.DailyLimit = nil
		}
	}
	return cfg
}

type ticketDailyLimitContextKey struct{}

// WithTicketDailyLimit attaches the resolved per-user daily ticket cap to ctx
// for repository create paths that do not take CreateTicketInput.
func WithTicketDailyLimit(ctx context.Context, limit int) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ticketDailyLimitContextKey{}, limit)
}

// TicketDailyLimitFromContext returns the resolved daily ticket cap from ctx if set.
func TicketDailyLimitFromContext(ctx context.Context) (int, bool) {
	if ctx == nil {
		return 0, false
	}
	v, ok := ctx.Value(ticketDailyLimitContextKey{}).(int)
	return v, ok
}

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
