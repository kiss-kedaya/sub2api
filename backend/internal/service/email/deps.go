package email

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	SettingKeySMTPHost             = "smtp_host"
	SettingKeySMTPPort             = "smtp_port"
	SettingKeySMTPUsername         = "smtp_username"
	SettingKeySMTPPassword         = "smtp_password"
	SettingKeySMTPFrom             = "smtp_from"
	SettingKeySMTPFromName         = "smtp_from_name"
	SettingKeySMTPUseTLS           = "smtp_use_tls"
	SettingKeySMTPRelays           = "smtp_relays"
	SettingKeySMTPDispatchStrategy = "smtp_dispatch_strategy"
	SettingKeySiteName             = "site_name"
	SettingKeyFrontendURL          = "frontend_url"
	SettingKeyAPIBaseURL           = "api_base_url"

	SubsiteSMTPModeCustom   = "custom"
	SubsiteSMTPModeDisabled = "disabled"

	DefaultSiteName = "AI API Gateway"

	NotificationEmailEventAuthVerifyCode              = "auth.verify_code"
	NotificationEmailEventAuthPasswordReset           = "auth.password_reset"
	NotificationEmailEventNotificationEmailVerifyCode = "notification_email.verify_code"
	NotificationEmailEventSubscriptionPurchaseSuccess = "subscription.purchase_success"
	NotificationEmailEventBalanceLow                  = "balance.low"
	NotificationEmailEventBalanceRunway               = "balance.runway"
	NotificationEmailEventBalanceRechargeSuccess      = "balance.recharge_success"
	NotificationEmailEventUpstreamBalanceAlert        = "account.upstream_balance_alert"
	NotificationEmailEventContentModerationViolation  = "content_moderation.violation_notice"
	NotificationEmailEventContentModerationDisabled   = "content_moderation.account_disabled"
	NotificationEmailEventCyberPolicyNotice           = "content_moderation.cyber_policy_notice"
	NotificationEmailEventOpsAlert                    = "ops.alert"
	NotificationEmailEventTicketReply                 = "ticket.reply"
	NotificationEmailEventTicketAdminNotify           = "ticket.admin_notify"
	NotificationEmailEventAdminSecurityTwoFactorReset = "admin.security.two_factor_reset"
	NotificationEmailEventGroupWatchPriceChanged      = "group.watch_price_changed"
	NotificationEmailEventGroupWatchStatusBlack       = "group.watch_status_black"
	NotificationEmailEventGroupWatchStatusGreen       = "group.watch_status_green"
	NotificationEmailEventSubsiteApplicationApproved  = "subsite.application_approved"

	notificationEmailDeliveryKeyPrefix = "notification_email_delivery:"
	notificationEmailDefaultLocale     = "en"
	notificationEmailLocaleChinese     = "zh"
)

// Domain-local error definitions matching the shared ApplicationError wire
// codes so errors.Is checks match seamlessly across package boundaries.
var (
	ErrSettingNotFound               = infraerrors.NotFound("SETTING_NOT_FOUND", "setting not found")
	ErrServiceUnavailable            = infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "service temporarily unavailable")
	ErrSubsitePasswordResetCooldown  = infraerrors.TooManyRequests("SUBSITE_PASSWORD_RESET_COOLDOWN", "password reset email was recently sent; please wait before retrying")
	ErrSubsitePayoutEmailUnavailable = infraerrors.BadRequest("PAYOUT_EMAIL_UNAVAILABLE", "account email is not configured for verification")
	ErrSubsiteSMTPHeaderInjection    = infraerrors.BadRequest("SMTP_HEADER_INJECTION_REJECTED", "smtp field contains disallowed control characters")
)

// SettingRepository is the narrow settings persistence port required by EmailService.
type SettingRepository interface {
	GetValue(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key, value string) error
	GetMultiple(ctx context.Context, keys []string) (map[string]string, error)
}

// SubsiteSMTPConfigReader reads per-subsite SMTP configuration.
type SubsiteSMTPConfigReader interface {
	GetSMTPConfig(ctx context.Context, subsiteID int64) (mode string, cfg *SMTPConfig, adminDisabled bool, err error)
}

// SubsiteTenantInfo describes the active subsite tenant fields needed by email delivery.
type SubsiteTenantInfo struct {
	ID          int64
	DisplayName string
	Active      bool
}

// SubsiteTenantResolver attaches or resolves active subsite tenants for queued and user-bound emails.
type SubsiteTenantResolver interface {
	AttachActiveTenantByID(ctx context.Context, subsiteID int64) context.Context
	ResolveActiveTenantByUserID(ctx context.Context, userID int64) (context.Context, SubsiteTenantInfo, bool)
}

// NotificationSendInput carries templated notification email parameters across package boundaries.
type NotificationSendInput struct {
	Event            string
	Locale           string
	RecipientEmail   string
	RecipientName    string
	UserID           int64
	SourceType       string
	SourceID         string
	ReminderKey      string
	CooldownScope    string
	CooldownOverride time.Duration
	Variables        map[string]string
	RawHTMLVariables map[string]string
}

// NotificationSender abstracts template-based notification email rendering and delivery.
type NotificationSender interface {
	Send(ctx context.Context, input NotificationSendInput) error
	SendDetailed(ctx context.Context, input NotificationSendInput) (bool, error)
	ResolveRecipientLocale(ctx context.Context, userID int64, email string) string
	ShouldFallback(err error) bool
	IsReceiptError(err error) bool
	SettingRepo() SettingRepository
	SubsiteTenantResolver() SubsiteTenantResolver
}

// HostHooks injects host-level context adapters so package email stays decoupled from package service.
type HostHooks struct {
	SubsiteTenantFromContext func(ctx context.Context) (SubsiteTenantInfo, bool)
	WithoutSubsiteTenant     func(ctx context.Context) context.Context
}

type localSubsiteTenantContextKey struct{}

// WithSubsiteTenantInfo attaches a local SubsiteTenantInfo to ctx (primarily for
// unit tests in package email when host hooks are not installed).
func WithSubsiteTenantInfo(ctx context.Context, info SubsiteTenantInfo) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	cp := info
	return context.WithValue(ctx, localSubsiteTenantContextKey{}, &cp)
}

// WithoutSubsiteTenantInfo clears any local SubsiteTenantInfo from ctx.
func WithoutSubsiteTenantInfo(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return context.WithValue(ctx, localSubsiteTenantContextKey{}, (*SubsiteTenantInfo)(nil))
}

func localSubsiteTenantFromContext(ctx context.Context) (SubsiteTenantInfo, bool) {
	if ctx == nil {
		return SubsiteTenantInfo{}, false
	}
	info, ok := ctx.Value(localSubsiteTenantContextKey{}).(*SubsiteTenantInfo)
	if !ok || info == nil || info.ID <= 0 {
		return SubsiteTenantInfo{}, false
	}
	return *info, true
}

func (s *EmailService) subsiteTenantFromContext(ctx context.Context) (SubsiteTenantInfo, bool) {
	if s != nil && s.hooks.SubsiteTenantFromContext != nil {
		return s.hooks.SubsiteTenantFromContext(ctx)
	}
	return localSubsiteTenantFromContext(ctx)
}

func (s *EmailService) withoutSubsiteTenant(ctx context.Context) context.Context {
	if s != nil && s.hooks.WithoutSubsiteTenant != nil {
		return s.hooks.WithoutSubsiteTenant(ctx)
	}
	return WithoutSubsiteTenantInfo(ctx)
}

// SanitizeEmailHeader strips CR/LF characters from email header values.
func SanitizeEmailHeader(s string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(s)
}

func notificationEmailHash(value string) string {
	trimmed := strings.ToLower(strings.TrimSpace(value))
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(trimmed))
	return hex.EncodeToString(sum[:])
}

func safeNotificationEmailKeyPart(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var builder strings.Builder
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			_, _ = builder.WriteRune(r)
		} else {
			_, _ = builder.WriteRune('_')
		}
	}
	return builder.String()
}

func notificationEmailDeliveryKey(event, sourceType, sourceID, recipient, reminderKey string) string {
	if strings.TrimSpace(sourceType) == "" || strings.TrimSpace(sourceID) == "" || strings.TrimSpace(recipient) == "" {
		return ""
	}
	identity := strings.Join([]string{
		strings.ToLower(strings.TrimSpace(event)),
		safeNotificationEmailKeyPart(sourceType),
		safeNotificationEmailKeyPart(sourceID),
		strings.ToLower(strings.TrimSpace(recipient)),
		safeNotificationEmailKeyPart(reminderKey),
	}, "\x00")
	return notificationEmailDeliveryKeyPrefix + "v2:" + notificationEmailHash(identity)
}

func legacyNotificationEmailDeliveryKey(event, sourceType, sourceID, recipient, reminderKey string) string {
	if strings.TrimSpace(sourceType) == "" || strings.TrimSpace(sourceID) == "" || strings.TrimSpace(recipient) == "" {
		return ""
	}
	parts := []string{
		notificationEmailDeliveryKeyPrefix,
		event,
		":",
		safeNotificationEmailKeyPart(sourceType),
		":",
		safeNotificationEmailKeyPart(sourceID),
		":",
		notificationEmailHash(recipient),
	}
	if strings.TrimSpace(reminderKey) != "" {
		parts = append(parts, ":", safeNotificationEmailKeyPart(reminderKey))
	}
	return strings.Join(parts, "")
}

func normalizeNotificationLocale(raw string) string {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return notificationEmailDefaultLocale
	}
	for _, part := range strings.Split(trimmed, ",") {
		tag := strings.TrimSpace(strings.Split(part, ";")[0])
		if strings.HasPrefix(tag, "zh") || tag == "cn" {
			return notificationEmailLocaleChinese
		}
		if strings.HasPrefix(tag, "en") {
			return notificationEmailDefaultLocale
		}
	}
	return notificationEmailDefaultLocale
}

func notificationEmailCard(accent, title, content string) string {
	return `<!DOCTYPE html>
<html>
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width, initial-scale=1.0">
  <style>
    body { margin: 0; padding: 24px; background: #f4f4f5; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; color: #18181b; }
    .container { max-width: 640px; margin: 0 auto; background: #ffffff; border-radius: 12px; overflow: hidden; box-shadow: 0 8px 30px rgba(15, 23, 42, 0.10); }
    .header { background: ` + accent + `; color: #ffffff; padding: 28px 32px; }
    .header h1 { margin: 0; font-size: 24px; line-height: 1.25; }
    .content { padding: 32px; font-size: 15px; line-height: 1.7; }
    .button { display: inline-block; margin-top: 12px; padding: 11px 18px; border-radius: 8px; background: ` + accent + `; color: #ffffff; text-decoration: none; font-weight: 600; }
    .muted { color: #71717a; font-size: 13px; }
    .footer { padding: 18px 32px; background: #fafafa; color: #a1a1aa; font-size: 12px; }
  </style>
</head>
<body>
  <div class="container">
    <div class="header"><h1>` + title + `</h1></div>
    <div class="content">` + content + `</div>
    <div class="footer">This email was sent by {{site_name}}. Please do not reply directly.</div>
  </div>
</body>
</html>`
}

func resolveEmailLink(ctx context.Context, settings SettingRepository, path string) string {
	if settings == nil {
		return ""
	}
	for _, key := range []string{SettingKeyFrontendURL, SettingKeyAPIBaseURL} {
		value, err := settings.GetValue(ctx, key)
		if err != nil {
			continue
		}
		parsed, err := url.Parse(strings.TrimSpace(value))
		if err != nil || parsed.Host == "" || parsed.User != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
			continue
		}
		parsed.Path = strings.TrimRight(parsed.Path, "/") + path
		parsed.RawPath, parsed.RawQuery, parsed.Fragment = "", "", ""
		return parsed.String()
	}
	return ""
}
