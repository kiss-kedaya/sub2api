package cryptopayhost

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/Wei-Shaw/sub2api/internal/notify"
	"github.com/Wei-Shaw/sub2api/internal/notify/bark"
)

// UserPushAdapter routes per-user deposit credit/revocation alerts through the
// multi-channel UserPushNotifier when configured, falling back to UserBarkService
// when the primary notifier is nil (preserving legacy single-channel behavior).
type UserPushAdapter struct {
	push cryptopay.UserPushNotifier
	bark *notify.UserBarkService
}

var _ cryptopay.UserPushNotifier = (*UserPushAdapter)(nil)

func NewUserPushAdapter(push cryptopay.UserPushNotifier, barkSvc *notify.UserBarkService) *UserPushAdapter {
	return &UserPushAdapter{push: push, bark: barkSvc}
}

func (a *UserPushAdapter) PushToUser(ctx context.Context, userID int64, title, body, group string) error {
	if a == nil {
		return nil
	}
	if a.push != nil {
		return a.push.PushToUser(ctx, userID, title, body, group)
	}
	if a.bark != nil {
		return a.bark.SendToUser(ctx, userID, bark.Notification{
			Title: title,
			Body:  body,
			Group: group,
		})
	}
	return nil
}
