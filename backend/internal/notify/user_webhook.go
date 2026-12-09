package notify

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/Wei-Shaw/sub2api/internal/notify/webhook"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

var (
	// ErrWebhookInvalidChannel indicates an unsupported personal notification channel.
	ErrWebhookInvalidChannel = errors.New("unsupported notification channel")
	// ErrWebhookInvalidURL indicates the submitted webhook URL failed validation.
	ErrWebhookInvalidURL = errors.New("invalid official webhook HTTPS URL")
	// ErrWebhookInvalidSecret indicates the submitted signing secret is invalid or unsupported for this channel.
	ErrWebhookInvalidSecret = errors.New("invalid webhook signing secret")
	// ErrWebhookSecretConflict indicates both a new secret and clear_secret=true were supplied.
	ErrWebhookSecretConflict = errors.New("cannot provide secret and clear_secret at the same time")
	// ErrWebhookURLRequired indicates enabling or attaching a secret requires a saved webhook URL.
	ErrWebhookURLRequired = errors.New("configure a webhook URL before enabling notifications")
	// ErrWebhookNotConfigured indicates no webhook URL is saved for the user and channel.
	ErrWebhookNotConfigured = errors.New("webhook notification channel is not configured")
	// ErrWebhookEncryptionUnavailable indicates the installation encryption key is not configured.
	ErrWebhookEncryptionUnavailable = errors.New("notification credential encryption unavailable")
	// ErrWebhookTestFailed indicates outbound test delivery failed without exposing upstream response details.
	ErrWebhookTestFailed = errors.New("webhook test delivery failed")
)

// SupportedUserWebhookChannels lists the supported personal webhook channel types in display order.
var SupportedUserWebhookChannels = []string{
	webhook.ProviderFeishu,
	webhook.ProviderWeCom,
}

// UserWebhookChannelStatus describes one personal webhook channel without ever exposing credentials.
type UserWebhookChannelStatus struct {
	ChannelType      string `json:"channel_type"`
	Configured       bool   `json:"configured"`
	SecretConfigured bool   `json:"secret_configured"`
	Enabled          bool   `json:"enabled"`
}

// UserWebhookService manages encrypted per-user webhook notification channels (Feishu / WeCom)
// and delivers user-targeted notifications via SSRF-safe outbound HTTP clients.
type UserWebhookService struct {
	db        *sql.DB
	encryptor DeviceKeyEncryptor
	sender    *webhook.Sender

	checkerMu       sync.RWMutex
	channelCheckers map[string]func(context.Context) (bool, error)
	brandMu         sync.RWMutex
	brandResolver   func(context.Context, int64) string
}

// NewUserWebhookService creates a UserWebhookService backed by PostgreSQL and AES encryption.
func NewUserWebhookService(db *sql.DB, encryptor DeviceKeyEncryptor) *UserWebhookService {
	return &UserWebhookService{
		db:              db,
		encryptor:       encryptor,
		sender:          webhook.NewSender(nil),
		channelCheckers: make(map[string]func(context.Context) (bool, error)),
	}
}

// SetChannelEnabledChecker wires an optional global admin feature toggle checker for a channel type.
func (s *UserWebhookService) SetChannelEnabledChecker(channelType string, checker func(context.Context) (bool, error)) {
	if s == nil || !webhook.IsSupportedProvider(channelType) {
		return
	}
	s.checkerMu.Lock()
	if s.channelCheckers == nil {
		s.channelCheckers = make(map[string]func(context.Context) (bool, error))
	}
	s.channelCheckers[channelType] = checker
	s.checkerMu.Unlock()
}

// SetBrandResolver wires a dynamic site/subsite brand resolver so outbound Feishu/WeCom
// notifications use the active subsite name (for subsite users) or dynamic site_name
// (for main-site users) without ever hardcoding an operator name or leaking main-site branding.
func (s *UserWebhookService) SetBrandResolver(resolver func(context.Context, int64) string) {
	if s == nil {
		return
	}
	s.brandMu.Lock()
	s.brandResolver = resolver
	s.brandMu.Unlock()
}

// NewDynamicBrandResolver builds a tenant-isolated brand resolver:
//   - Active subsite request context always uses the subsite's display name (never main site).
//   - Background deliveries check user subsite attribution and use only the active subsite brand
//     (failing closed to neutral "" if subsite attribution cannot be verified or has no name).
//   - Confirmed main-site users use SettingService.GetSiteName(ctx).
func NewDynamicBrandResolver(settings *service.SettingService, subsites *service.SubsiteService) func(context.Context, int64) string {
	return func(ctx context.Context, userID int64) string {
		if tenant, ok := service.SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
			return strings.TrimSpace(tenant.DisplayName())
		}
		if subsites != nil && userID > 0 {
			subsiteID, err := subsites.GetUserSubsiteIDCached(ctx, userID)
			if err != nil {
				return ""
			}
			if subsiteID != nil && *subsiteID > 0 {
				if siteName, origin, ok := subsites.ResolveActiveBrandByUserID(ctx, userID); ok {
					if trimmed := strings.TrimSpace(siteName); trimmed != "" {
						return trimmed
					}
					trimmedOrigin := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(origin), "https://"), "http://")
					if trimmedOrigin != "" {
						return trimmedOrigin
					}
				}
				return ""
			}
		}
		if settings != nil {
			return strings.TrimSpace(settings.GetSiteName(service.WithoutSubsiteTenant(ctx)))
		}
		return ""
	}
}

func (s *UserWebhookService) resolveBrandName(ctx context.Context, userID int64) string {
	if tenant, ok := service.SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		return strings.TrimSpace(tenant.DisplayName())
	}
	if s == nil {
		return ""
	}
	s.brandMu.RLock()
	resolver := s.brandResolver
	s.brandMu.RUnlock()
	if resolver == nil {
		return ""
	}
	return strings.TrimSpace(resolver(ctx, userID))
}

func prefixTitleWithBrand(brand, title string) string {
	brand = strings.TrimSpace(brand)
	title = strings.TrimSpace(title)
	if brand == "" || title == "" || strings.Contains(title, brand) {
		return title
	}
	return fmt.Sprintf("[%s] %s", brand, title)
}

// IsChannelGloballyEnabled reports whether the given personal webhook channel is globally enabled.
func (s *UserWebhookService) IsChannelGloballyEnabled(ctx context.Context, channelType string) (bool, error) {
	if s == nil || !webhook.IsSupportedProvider(channelType) {
		return false, nil
	}
	s.checkerMu.RLock()
	checker := s.channelCheckers[channelType]
	s.checkerMu.RUnlock()
	if checker == nil {
		return true, nil
	}
	return checker(ctx)
}

// ListStatuses returns configuration status for all supported personal webhook channels.
// Plaintext URLs and secrets are never returned.
func (s *UserWebhookService) ListStatuses(ctx context.Context, userID int64) ([]UserWebhookChannelStatus, error) {
	if s == nil || s.db == nil {
		return nil, ErrWebhookEncryptionUnavailable
	}
	byType := make(map[string]UserWebhookChannelStatus, len(SupportedUserWebhookChannels))
	for _, ch := range SupportedUserWebhookChannels {
		byType[ch] = UserWebhookChannelStatus{ChannelType: ch}
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT channel_type, webhook_url_encrypted, secret_encrypted, enabled
		FROM user_notification_channels
		WHERE user_id = $1`, userID)
	if err != nil {
		return nil, fmt.Errorf("read notification channels: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var channelType, urlCipher, secretCipher string
		var enabled bool
		if err := rows.Scan(&channelType, &urlCipher, &secretCipher, &enabled); err != nil {
			return nil, fmt.Errorf("scan notification channel: %w", err)
		}
		if !webhook.IsSupportedProvider(channelType) {
			continue
		}
		configured := strings.TrimSpace(urlCipher) != ""
		byType[channelType] = UserWebhookChannelStatus{
			ChannelType:      channelType,
			Configured:       configured,
			SecretConfigured: configured && strings.TrimSpace(secretCipher) != "",
			Enabled:          configured && enabled,
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate notification channels: %w", err)
	}

	out := make([]UserWebhookChannelStatus, 0, len(SupportedUserWebhookChannels))
	for _, ch := range SupportedUserWebhookChannels {
		out = append(out, byType[ch])
	}
	return out, nil
}

// Status returns the configuration status for one channel without ever returning credentials.
func (s *UserWebhookService) Status(ctx context.Context, userID int64, channelType string) (UserWebhookChannelStatus, error) {
	if !webhook.IsSupportedProvider(channelType) {
		return UserWebhookChannelStatus{}, ErrWebhookInvalidChannel
	}
	if s == nil || s.db == nil {
		return UserWebhookChannelStatus{}, ErrWebhookEncryptionUnavailable
	}
	var urlCipher, secretCipher string
	var enabled bool
	err := s.db.QueryRowContext(ctx, `
		SELECT webhook_url_encrypted, secret_encrypted, enabled
		FROM user_notification_channels
		WHERE user_id = $1 AND channel_type = $2`, userID, channelType).Scan(&urlCipher, &secretCipher, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return UserWebhookChannelStatus{ChannelType: channelType}, nil
	}
	if err != nil {
		return UserWebhookChannelStatus{}, fmt.Errorf("read notification channel: %w", err)
	}
	configured := strings.TrimSpace(urlCipher) != ""
	return UserWebhookChannelStatus{
		ChannelType:      channelType,
		Configured:       configured,
		SecretConfigured: configured && strings.TrimSpace(secretCipher) != "",
		Enabled:          configured && enabled,
	}, nil
}

// HasEnabledChannel reports whether the user has at least one globally enabled and user-enabled webhook channel.
func (s *UserWebhookService) HasEnabledChannel(ctx context.Context, userID int64) bool {
	if s == nil || s.db == nil || userID <= 0 {
		return false
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT channel_type
		FROM user_notification_channels
		WHERE user_id = $1 AND enabled = TRUE AND webhook_url_encrypted <> ''`, userID)
	if err != nil {
		return false
	}
	var channelTypes []string
	for rows.Next() {
		var channelType string
		if err := rows.Scan(&channelType); err != nil {
			continue
		}
		channelTypes = append(channelTypes, channelType)
	}
	_ = rows.Close()
	for _, channelType := range channelTypes {
		if globalEnabled, err := s.IsChannelGloballyEnabled(ctx, channelType); err == nil && globalEnabled {
			return true
		}
	}
	return false
}

// UpdateSettings creates, updates, or clears one personal webhook channel for an active user.
// Omitting webhookURL retains the stored encrypted URL; supplying an empty string clears the channel.
// Changing the webhook URL without supplying a new secret automatically clears any previous signing secret
// so an old bot's secret is never silently sent to a different endpoint.
func (s *UserWebhookService) UpdateSettings(
	ctx context.Context,
	userID int64,
	channelType string,
	webhookURL *string,
	secret *string,
	clearSecret bool,
	enabled bool,
) (UserWebhookChannelStatus, error) {
	if !webhook.IsSupportedProvider(channelType) {
		return UserWebhookChannelStatus{}, ErrWebhookInvalidChannel
	}
	if s == nil || s.db == nil || s.encryptor == nil {
		return UserWebhookChannelStatus{}, ErrWebhookEncryptionUnavailable
	}

	var trimmedURL string
	if webhookURL != nil {
		trimmedURL = strings.TrimSpace(*webhookURL)
		if trimmedURL != "" {
			if err := webhook.ValidateOfficialURL(channelType, trimmedURL); err != nil {
				return UserWebhookChannelStatus{}, ErrWebhookInvalidURL
			}
		}
	}

	var trimmedSecret string
	if secret != nil {
		trimmedSecret = strings.TrimSpace(*secret)
	}
	if channelType != webhook.ProviderFeishu && (clearSecret || trimmedSecret != "") {
		return UserWebhookChannelStatus{}, ErrWebhookInvalidSecret
	}
	if clearSecret && trimmedSecret != "" {
		return UserWebhookChannelStatus{}, ErrWebhookSecretConflict
	}
	if trimmedSecret != "" {
		if err := webhook.ValidateSecret(channelType, trimmedSecret); err != nil {
			return UserWebhookChannelStatus{}, ErrWebhookInvalidSecret
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return UserWebhookChannelStatus{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var activeUserID int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id = $1 AND status = 'active' AND deleted_at IS NULL`, userID).Scan(&activeUserID); err != nil {
		return UserWebhookChannelStatus{}, err
	}

	var existingURLCipher, existingSecretCipher string
	var existingEnabled bool
	err = tx.QueryRowContext(ctx, `
		SELECT webhook_url_encrypted, secret_encrypted, enabled
		FROM user_notification_channels
		WHERE user_id = $1 AND channel_type = $2
		FOR UPDATE`, userID, channelType).Scan(&existingURLCipher, &existingSecretCipher, &existingEnabled)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return UserWebhookChannelStatus{}, err
	}

	// Explicit clear when webhook_url is supplied as empty string.
	if webhookURL != nil && trimmedURL == "" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_notification_channels WHERE user_id = $1 AND channel_type = $2`, userID, channelType); err != nil {
			return UserWebhookChannelStatus{}, err
		}
		if err := tx.Commit(); err != nil {
			return UserWebhookChannelStatus{}, err
		}
		return UserWebhookChannelStatus{ChannelType: channelType}, nil
	}

	nextURLCipher := existingURLCipher
	nextSecretCipher := existingSecretCipher

	if webhookURL != nil {
		nextURLCipher, err = s.encryptor.EncryptString(trimmedURL)
		if err != nil {
			return UserWebhookChannelStatus{}, ErrWebhookEncryptionUnavailable
		}
		switch {
		case clearSecret:
			nextSecretCipher = ""
		case secret != nil:
			if trimmedSecret == "" {
				nextSecretCipher = ""
			} else {
				nextSecretCipher, err = s.encryptor.EncryptString(trimmedSecret)
				if err != nil {
					return UserWebhookChannelStatus{}, ErrWebhookEncryptionUnavailable
				}
			}
		case existingURLCipher != "" && existingSecretCipher != "":
			// Only retain the existing signing secret when resubmitting the exact same URL.
			oldURL, decryptErr := s.encryptor.DecryptString(existingURLCipher)
			if decryptErr != nil || oldURL != trimmedURL {
				nextSecretCipher = ""
			}
		default:
			nextSecretCipher = ""
		}
	} else {
		if strings.TrimSpace(nextURLCipher) == "" {
			if enabled || trimmedSecret != "" {
				return UserWebhookChannelStatus{}, ErrWebhookURLRequired
			}
			return UserWebhookChannelStatus{ChannelType: channelType}, nil
		}
		if clearSecret {
			nextSecretCipher = ""
		} else if secret != nil {
			if trimmedSecret == "" {
				nextSecretCipher = ""
			} else {
				nextSecretCipher, err = s.encryptor.EncryptString(trimmedSecret)
				if err != nil {
					return UserWebhookChannelStatus{}, ErrWebhookEncryptionUnavailable
				}
			}
		}
	}

	if channelType != webhook.ProviderFeishu {
		nextSecretCipher = ""
	}
	if enabled && strings.TrimSpace(nextURLCipher) == "" {
		return UserWebhookChannelStatus{}, ErrWebhookURLRequired
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO user_notification_channels (
			user_id, channel_type, webhook_url_encrypted, secret_encrypted, enabled, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, NOW(), NOW())
		ON CONFLICT (user_id, channel_type) DO UPDATE SET
			webhook_url_encrypted = EXCLUDED.webhook_url_encrypted,
			secret_encrypted = EXCLUDED.secret_encrypted,
			enabled = EXCLUDED.enabled,
			updated_at = NOW()`,
		userID, channelType, nextURLCipher, nextSecretCipher, enabled)
	if err != nil {
		return UserWebhookChannelStatus{}, err
	}
	if err := tx.Commit(); err != nil {
		return UserWebhookChannelStatus{}, err
	}

	return UserWebhookChannelStatus{
		ChannelType:      channelType,
		Configured:       strings.TrimSpace(nextURLCipher) != "",
		SecretConfigured: strings.TrimSpace(nextSecretCipher) != "",
		Enabled:          enabled,
	}, nil
}

// DeleteChannel removes the saved configuration for a user's personal webhook channel.
func (s *UserWebhookService) DeleteChannel(ctx context.Context, userID int64, channelType string) error {
	if !webhook.IsSupportedProvider(channelType) {
		return ErrWebhookInvalidChannel
	}
	if s == nil || s.db == nil {
		return ErrWebhookEncryptionUnavailable
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM user_notification_channels WHERE user_id = $1 AND channel_type = $2`, userID, channelType)
	return err
}

// TestSend sends a neutral test notification to the user's saved webhook channel.
// It validates the stored URL with urlvalidator, never returns raw upstream response details,
// and allows testing a configured channel even before enabling production alerts.
func (s *UserWebhookService) TestSend(ctx context.Context, userID int64, channelType string) error {
	if !webhook.IsSupportedProvider(channelType) {
		return ErrWebhookInvalidChannel
	}
	if s == nil || s.db == nil || s.encryptor == nil || s.sender == nil {
		return ErrWebhookEncryptionUnavailable
	}

	var urlCipher, secretCipher string
	err := s.db.QueryRowContext(ctx, `
		SELECT c.webhook_url_encrypted, c.secret_encrypted
		FROM user_notification_channels c
		INNER JOIN users u ON u.id = c.user_id
		WHERE c.user_id = $1 AND c.channel_type = $2
		  AND u.status = 'active' AND u.deleted_at IS NULL`, userID, channelType).Scan(&urlCipher, &secretCipher)
	if errors.Is(err, sql.ErrNoRows) || strings.TrimSpace(urlCipher) == "" {
		return ErrWebhookNotConfigured
	}
	if err != nil {
		return fmt.Errorf("read notification channel: %w", err)
	}

	rawURL, err := s.encryptor.DecryptString(urlCipher)
	if err != nil || strings.TrimSpace(rawURL) == "" {
		return ErrWebhookEncryptionUnavailable
	}
	secret := ""
	if channelType == webhook.ProviderFeishu && strings.TrimSpace(secretCipher) != "" {
		secret, err = s.encryptor.DecryptString(secretCipher)
		if err != nil {
			return ErrWebhookEncryptionUnavailable
		}
	}

	sendCtx, cancel := context.WithTimeout(ctx, webhook.DefaultTimeout)
	defer cancel()

	brand := s.resolveBrandName(ctx, userID)
	title := "通知渠道测试 / Notification Test"
	body := "这是一条来自个人消息通知设置的测试消息，说明当前机器人配置正常，可正常接收余额与订阅提醒。"
	if brand != "" {
		title = prefixTitleWithBrand(brand, title)
		body = fmt.Sprintf("这是一条来自 %s 个人消息通知设置的测试消息，说明当前机器人配置正常，可正常接收余额与订阅提醒。", brand)
	}

	err = s.sender.Send(sendCtx, channelType, rawURL, secret, webhook.Message{
		Title: title,
		Body:  body,
		Level: service.NotificationLevelInfo,
		Group: "test",
	})
	if err != nil {
		if errors.Is(err, webhook.ErrInvalidWebhookURL) {
			return ErrWebhookInvalidURL
		}
		return ErrWebhookTestFailed
	}
	return nil
}

// SendToUser delivers a user-targeted notification through the specified webhook channel.
// Returns service.ErrNotificationChannelDisabled when the global toggle or user channel is off/unconfigured.
func (s *UserWebhookService) SendToUser(ctx context.Context, userID int64, channelType string, msg webhook.Message) error {
	if !webhook.IsSupportedProvider(channelType) {
		return service.ErrNotificationChannelDisabled
	}
	if s == nil || s.db == nil || s.encryptor == nil || s.sender == nil {
		return service.ErrNotificationChannelDisabled
	}
	globalEnabled, err := s.IsChannelGloballyEnabled(ctx, channelType)
	if err != nil {
		return err
	}
	if !globalEnabled {
		return service.ErrNotificationChannelDisabled
	}

	var urlCipher, secretCipher string
	var enabled bool
	err = s.db.QueryRowContext(ctx, `
		SELECT c.webhook_url_encrypted, c.secret_encrypted, c.enabled
		FROM user_notification_channels c
		INNER JOIN users u ON u.id = c.user_id
		WHERE c.user_id = $1 AND c.channel_type = $2
		  AND u.status = 'active' AND u.deleted_at IS NULL`, userID, channelType).Scan(&urlCipher, &secretCipher, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return service.ErrNotificationChannelDisabled
	}
	if err != nil {
		return fmt.Errorf("read notification channel: %w", err)
	}
	if !enabled || strings.TrimSpace(urlCipher) == "" {
		return service.ErrNotificationChannelDisabled
	}

	rawURL, err := s.encryptor.DecryptString(urlCipher)
	if err != nil || strings.TrimSpace(rawURL) == "" {
		return ErrWebhookEncryptionUnavailable
	}
	secret := ""
	if channelType == webhook.ProviderFeishu && strings.TrimSpace(secretCipher) != "" {
		secret, err = s.encryptor.DecryptString(secretCipher)
		if err != nil {
			return ErrWebhookEncryptionUnavailable
		}
	}
	if brand := s.resolveBrandName(ctx, userID); brand != "" {
		msg.Title = prefixTitleWithBrand(brand, msg.Title)
	}
	return s.sender.Send(ctx, channelType, rawURL, secret, msg)
}
