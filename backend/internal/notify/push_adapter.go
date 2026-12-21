package notify

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/notify/bark"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// PushAdapter implements the service layer's PushNotifier. It no longer owns a
// send loop of its own: messages are published to the shared notification hub,
// which holds the single Bark transport (and, later, any other channel).
type PushAdapter struct {
	svc      *UserBarkService
	webhooks *UserWebhookService
}

func NewPushAdapter(svc *UserBarkService) *PushAdapter {
	// Registering here keeps the wiring in one place and makes every caller of
	// NewPushAdapter share the same transport.
	RegisterDefaultChannels(svc)
	return &PushAdapter{svc: svc}
}

// SetWebhookService attaches per-user webhook channels (Feishu / WeCom) to the
// shared notification hub so user-targeted pushes fan out automatically.
func (a *PushAdapter) SetWebhookService(webhooks *UserWebhookService) {
	if a == nil {
		return
	}
	a.webhooks = webhooks
	RegisterDefaultWebhookChannels(webhooks)
}

func (a *PushAdapter) PushToUser(ctx context.Context, userID int64, title, body, group string) error {
	return a.publishWithLevel(ctx, service.NotificationUserTarget(userID), title, body, group, service.NotificationLevelWarning)
}

// PushToUserWithLevel delivers a user-targeted notification through the shared hub
// using an explicit urgency level (info/warning/critical).
func (a *PushAdapter) PushToUserWithLevel(ctx context.Context, userID int64, title, body, group, level string) error {
	if level == "" {
		level = service.NotificationLevelInfo
	}
	return a.publishWithLevel(ctx, service.NotificationUserTarget(userID), title, body, group, level)
}

// PushBarkToUser delivers a Bark-only push to one user without fanning out to
// personal Feishu/WeCom webhooks. Used for operational upstream-account alerts
// (e.g. subsite upstream balance alerts) that carry account-level telemetry.
func (a *PushAdapter) PushBarkToUser(ctx context.Context, userID int64, title, body, group string) error {
	if a == nil || a.svc == nil || userID <= 0 {
		return nil
	}
	return a.svc.SendToUser(ctx, userID, bark.Notification{
		Title: title,
		Body:  body,
		Group: group,
		Level: "timeSensitive",
	})
}

func (a *PushAdapter) PushToAdmins(ctx context.Context, title, body, group string) error {
	return a.publishWithLevel(ctx, service.NotificationTargetAdmins, title, body, group, service.NotificationLevelWarning)
}

// BarkReadyForUser reports whether the target user has an active, configured Bark device key
// and user-targeted Bark push notifications are globally enabled.
// Intentionally excludes personal Feishu/WeCom webhooks so operational upstream alerts stay Bark-only.
func (a *PushAdapter) BarkReadyForUser(ctx context.Context, userID int64) bool {
	if a == nil || a.svc == nil || userID <= 0 {
		return false
	}
	globalEnabled, err := a.svc.IsUserPushEnabled(ctx)
	if err != nil || !globalEnabled {
		return false
	}
	configured, enabled, err := a.svc.Status(ctx, userID)
	return err == nil && configured && enabled
}

// BarkReadyForAdmins reports whether the primary administrator has an active, configured Bark device key.
func (a *PushAdapter) BarkReadyForAdmins(ctx context.Context) bool {
	if a == nil || a.svc == nil {
		return false
	}
	configured, enabled, err := a.svc.Status(ctx, 1)
	return err == nil && configured && enabled
}

// publishWithLevel keeps the historical contract: no dedupe key, so every call is
// delivered exactly like before. Errors from any channel are folded into one
// error so callers still log a failed delivery.
func (a *PushAdapter) publishWithLevel(ctx context.Context, target, title, body, group, level string) error {
	if a == nil || (a.svc == nil && a.webhooks == nil) {
		return nil
	}
	result := service.DefaultNotificationHub().Publish(ctx, service.NotificationMessage{
		EventKind: "ops.push",
		Title:     title,
		Body:      body,
		Group:     group,
		Level:     level,
		Target:    target,
	})
	if !result.HasFailure() {
		return nil
	}
	names := make([]string, 0, len(result.Failed))
	for name := range result.Failed {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, name+": "+result.Failed[name])
	}
	return fmt.Errorf("push delivery failed (%s)", strings.Join(parts, "; "))
}

// OwnerPushAdapter routes private wallet alerts exclusively to the primary
// administrator and requires a real delivery attempt to succeed.
type OwnerPushAdapter struct {
	svc     *UserBarkService
	ownerID int64
}

func NewOwnerPushAdapter(svc *UserBarkService, ownerID int64) *OwnerPushAdapter {
	return &OwnerPushAdapter{svc: svc, ownerID: ownerID}
}

func (a *OwnerPushAdapter) PushToAdmins(ctx context.Context, title, body, group string) error {
	if a == nil || a.svc == nil || a.ownerID <= 0 {
		return ErrBarkNotConfigured
	}
	return a.svc.SendToUserRequired(ctx, a.ownerID, bark.Notification{
		Title: title, Body: body, Group: group, Level: "timeSensitive",
	})
}

func (a *OwnerPushAdapter) WalletOperationNotificationsEnabled(ctx context.Context) (bool, error) {
	if a == nil || a.svc == nil || a.ownerID <= 0 {
		return false, ErrBarkNotConfigured
	}
	return a.svc.WalletOperationNotificationsEnabled(ctx, a.ownerID)
}
