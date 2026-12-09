package notify

import (
	"context"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/notify/webhook"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// WebhookNotificationChannel adapts one personal webhook channel type (feishu or wecom)
// to the shared NotificationHub. Admin-targeted operational events are intentionally
// ignored so private operational details are never routed to personal user webhooks.
type WebhookNotificationChannel struct {
	svc         *UserWebhookService
	channelType string
}

// NewWebhookNotificationChannel wraps a UserWebhookService for one channel type.
func NewWebhookNotificationChannel(svc *UserWebhookService, channelType string) *WebhookNotificationChannel {
	return &WebhookNotificationChannel{
		svc:         svc,
		channelType: channelType,
	}
}

// Name returns the NotificationHub channel name ("feishu" or "wecom").
func (c *WebhookNotificationChannel) Name() string {
	if c == nil {
		return ""
	}
	return c.channelType
}

// SendNotification delivers user-targeted hub messages through the user's configured
// Feishu or WeCom robot webhook.
func (c *WebhookNotificationChannel) SendNotification(ctx context.Context, msg service.NotificationMessage) error {
	if c == nil || c.svc == nil || !webhook.IsSupportedProvider(c.channelType) {
		return service.ErrNotificationChannelDisabled
	}
	target := strings.TrimSpace(msg.Target)
	if target == "" || target == service.NotificationTargetAdmins {
		return service.ErrNotificationChannelDisabled
	}
	// Operational upstream-account alerts carry account telemetry and must never
	// fan out to personal Feishu/WeCom bots.
	if strings.EqualFold(strings.TrimSpace(msg.Group), "upstream-balance") ||
		strings.EqualFold(strings.TrimSpace(msg.Metadata["scope"]), "operational") {
		return service.ErrNotificationChannelDisabled
	}
	userID, ok := service.NotificationUserID(target)
	if !ok {
		return service.ErrNotificationChannelDisabled
	}
	return c.svc.SendToUser(ctx, userID, c.channelType, webhook.Message{
		Title: msg.Title,
		Body:  msg.Body,
		Level: msg.Level,
		Group: msg.Group,
	})
}

// RegisterDefaultWebhookChannels registers personal Feishu and WeCom channels on the
// process-wide NotificationHub. Safe to call multiple times (hub keys channels by name).
func RegisterDefaultWebhookChannels(webhookService *UserWebhookService) {
	if webhookService == nil {
		return
	}
	hub := service.DefaultNotificationHub()
	for _, channelType := range SupportedUserWebhookChannels {
		hub.Register(NewWebhookNotificationChannel(webhookService, channelType))
	}
}
