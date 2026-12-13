package groupwatch

import (
	"context"
	"math"
	"net/mail"
	"strings"
	"time"
)

const (
	PlatformAnthropic   = "anthropic"
	PlatformOpenAI      = "openai"
	PlatformGemini      = "gemini"
	PlatformGrok        = "grok"
	PlatformAntigravity = "antigravity"
	PlatformKimi        = "kimi"
	PlatformZhipu       = "zhipu"
	PlatformDeepseek    = "deepseek"

	SettingKeyFrontendURL = "frontend_url"

	NotificationEmailEventGroupWatchPriceChanged = "group.watch_price_changed"
	NotificationEmailEventGroupWatchStatusBlack  = "group.watch_status_black"
	NotificationEmailEventGroupWatchStatusGreen  = "group.watch_status_green"

	groupRateEpsilon = 5e-5
	groupRateScale   = 1e4
	emailSendTimeout = 30 * time.Second
)

// NotifyEmailEntry holds one notification email entry for a subscriber.
type NotifyEmailEntry struct {
	Email    string `json:"email"`
	Disabled bool   `json:"disabled"`
	Verified bool   `json:"verified"`
	Primary  bool   `json:"primary,omitempty"`
}

// Subscriber is one active subscribed user resolved for fan-out.
type Subscriber struct {
	UserID              int64
	Email               string
	Username            string
	Role                string
	PrimaryEmailBlocked bool
	ExtraNotifyEmails   []NotifyEmailEntry
}

// Repository persists subscriptions, state transitions, and in-app notifications.
type Repository interface {
	ListSubscribedGroupIDs(ctx context.Context, userID int64) ([]int64, error)
	Subscribe(ctx context.Context, userID, groupID int64) error
	Unsubscribe(ctx context.Context, userID, groupID int64) error
	ListWatchedGroupIDs(ctx context.Context) ([]int64, error)
	ListSubscriberUsersByGroupID(ctx context.Context, groupID int64) ([]Subscriber, error)
	GetGroupWatchStates(ctx context.Context, groupIDs []int64) (map[int64]GroupMonitorWatchState, error)
	SeedGroupWatchStateIfMissing(ctx context.Context, state GroupMonitorWatchState) error
	UpsertGroupWatchState(ctx context.Context, state GroupMonitorWatchState) error
	UpsertNotificationForDelivery(ctx context.Context, notif UserGroupWatchNotification) (GroupWatchNotificationDeliveryRecord, error)
	MarkNotificationChannelDelivered(ctx context.Context, notificationID int64, channelKey string) error
	SummaryNotifications(ctx context.Context, userID int64) (total int, unread int, err error)
	ListNotifications(ctx context.Context, userID int64, unreadOnly bool, limit int) ([]UserGroupWatchNotification, error)
	MarkNotificationRead(ctx context.Context, userID, notificationID int64, readAt time.Time) (bool, error)
	MarkAllNotificationsRead(ctx context.Context, userID int64, readAt time.Time) error
	PruneOldNotifications(ctx context.Context, before time.Time, maxRows int) (int64, error)
}

// GroupAuthorizer returns the group IDs a non-admin viewer is allowed to access.
type GroupAuthorizer interface {
	GetAvailableGroupIDs(ctx context.Context, userID int64) ([]int64, error)
}

// MonitorBucket captures the minimal 5m bucket metrics needed by GroupWatchService.
type MonitorBucket struct {
	BucketStart   time.Time
	HealthOverall string
	CacheRate     float64
	ErrorRate     float64
}

// MonitorRow captures one platform+group row returned by the channel monitor matrix.
type MonitorRow struct {
	Platform  string
	GroupID   *int64
	GroupName string
	Buckets   []MonitorBucket
}

// MonitorReader loads recent monitor matrix rows for the requested group IDs.
type MonitorReader interface {
	LoadRecentMatrix(ctx context.Context, now time.Time, groupIDs []int64) (enabled bool, rows []MonitorRow, err error)
}

// SettingReader is the narrow settings lookup port required by GroupWatchService.
type SettingReader interface {
	GetValue(ctx context.Context, key string) (string, error)
}

// PushNotifier sends mobile/Bark push notifications to a user.
type PushNotifier interface {
	PushToUser(ctx context.Context, userID int64, title, body, group string) error
}

// EmailSendInput carries templated notification email parameters across package boundaries.
type EmailSendInput struct {
	Event          string
	RecipientEmail string
	RecipientName  string
	UserID         int64
	SourceType     string
	SourceID       string
	ReminderKey    string
	Variables      map[string]string
}

// EmailSender abstracts notification email delivery and config-skip error detection.
type EmailSender interface {
	Send(ctx context.Context, input EmailSendInput) error
	IsConfigError(err error) bool
}

// SubsiteResolver resolves subsite membership, branding origin, and custom group display names.
type SubsiteResolver interface {
	GetUserSubsiteIDCached(ctx context.Context, userID int64) (*int64, error)
	ResolveActiveBrandByUserID(ctx context.Context, userID int64) (brandName string, origin string, ok bool)
	GroupDisplayNameForUser(ctx context.Context, userID int64, subsiteID *int64, groupID int64, fallbackName string) string
}

// RuntimeHooks injects host-level subsite fallback resolution, clock, dispatch mode, and email validator.
type RuntimeHooks struct {
	ResolveSubsite     func() SubsiteResolver
	SyncDispatch       func() bool
	Now                func() time.Time
	IsValidNotifyEmail func(email string) bool
}

// SetRuntimeHooks attaches optional host runtime hooks to GroupWatchService.
func (s *GroupWatchService) SetRuntimeHooks(hooks RuntimeHooks) {
	if s == nil {
		return
	}
	s.hooks = hooks
}

func roundGroupRate(v float64) float64 {
	return math.Round(v*groupRateScale) / groupRateScale
}

func defaultIsValidNotifyEmail(email string) bool {
	email = strings.TrimSpace(email)
	if email == "" {
		return false
	}
	normalized := strings.ToLower(email)
	if strings.HasSuffix(normalized, "@linuxdo-connect.invalid") ||
		strings.HasSuffix(normalized, "@oidc-connect.invalid") ||
		strings.HasSuffix(normalized, "@wechat-connect.invalid") ||
		strings.HasSuffix(normalized, "@dingtalk-connect.invalid") {
		return false
	}
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Address != email {
		return false
	}
	at := strings.LastIndexByte(email, '@')
	return at > 0 && at < len(email)-1 && strings.Contains(email[at+1:], ".")
}
