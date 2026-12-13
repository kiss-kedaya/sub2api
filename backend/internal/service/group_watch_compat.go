package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service/groupwatch"
)

// Vertical subpackage compatibility bridge: all group-watch subscription,
// monitor status transition evaluation, subsite tenant isolation, and alert
// fan-out domain logic lives in internal/service/groupwatch while preserving
// 100% source compatibility for callers in handler, repository, wire, and
// sibling services.

const (
	GroupWatchEventPriceChanged = groupwatch.GroupWatchEventPriceChanged
	GroupWatchEventStatusBlack  = groupwatch.GroupWatchEventStatusBlack
	GroupWatchEventStatusGreen  = groupwatch.GroupWatchEventStatusGreen

	GroupWatchStatusBlack = groupwatch.GroupWatchStatusBlack
	GroupWatchStatusGreen = groupwatch.GroupWatchStatusGreen
	GroupWatchStatusOther = groupwatch.GroupWatchStatusOther

	GroupWatchCacheBlackThresholdPct = groupwatch.GroupWatchCacheBlackThresholdPct
	GroupWatchAvailBlackThresholdPct = groupwatch.GroupWatchAvailBlackThresholdPct
	GroupWatchAvailGreenThresholdPct = groupwatch.GroupWatchAvailGreenThresholdPct
)

var (
	ErrGroupWatchInvalidGroupID        = groupwatch.ErrGroupWatchInvalidGroupID
	ErrGroupWatchGroupNotAvailable     = groupwatch.ErrGroupWatchGroupNotAvailable
	ErrGroupWatchNotificationNotFound  = groupwatch.ErrGroupWatchNotificationNotFound
	ErrGroupWatchAuthorizationRequired = groupwatch.ErrGroupWatchAuthorizationRequired
)

type (
	GroupMonitorWatchState               = groupwatch.GroupMonitorWatchState
	UserGroupWatchNotification           = groupwatch.UserGroupWatchNotification
	GroupWatchNotificationDeliveryRecord = groupwatch.GroupWatchNotificationDeliveryRecord
	GroupPriceChangeItem                 = groupwatch.GroupPriceChangeItem
	SubsiteGroupPriceChangeInput         = groupwatch.SubsiteGroupPriceChangeInput
	SubsiteGroupPriceChangeNotifier      = groupwatch.SubsiteGroupPriceChangeNotifier
	GroupMonitorWatchEvaluator           = groupwatch.GroupMonitorWatchEvaluator
	groupWatchDispatchEvent              = groupwatch.DispatchEvent
)

// GroupWatchSubscriber is one active subscribed user resolved for fan-out.
type GroupWatchSubscriber struct {
	UserID              int64
	Email               string
	Username            string
	Role                string
	PrimaryEmailBlocked bool
	ExtraNotifyEmails   []NotifyEmailEntry
}

// GroupWatchRepository persists subscriptions, state transitions, and in-app notifications.
type GroupWatchRepository interface {
	ListSubscribedGroupIDs(ctx context.Context, userID int64) ([]int64, error)
	Subscribe(ctx context.Context, userID, groupID int64) error
	Unsubscribe(ctx context.Context, userID, groupID int64) error
	ListWatchedGroupIDs(ctx context.Context) ([]int64, error)
	ListSubscriberUsersByGroupID(ctx context.Context, groupID int64) ([]GroupWatchSubscriber, error)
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

// GroupWatchGroupAuthorizer checks which groups a non-admin viewer may access.
type GroupWatchGroupAuthorizer interface {
	GetAvailableGroups(ctx context.Context, userID int64) ([]Group, error)
}

// GroupPriceChangeNotifier notifies subscribed users after a group pricing update commits.
type GroupPriceChangeNotifier interface {
	NotifyGroupPriceChanged(ctx context.Context, before, after GroupPricingSnapshot)
}

// GroupPricingSnapshot captures all user-visible pricing fields of a group by value
// so UpdateGroup can diff before/after cleanly without pointer aliasing.
type GroupPricingSnapshot struct {
	ID                           int64
	Name                         string
	Platform                     string
	Status                       string
	RateMultiplier               float64
	PeakRateEnabled              bool
	PeakStart                    string
	PeakEnd                      string
	PeakRateMultiplier           float64
	ImageRateIndependent         bool
	ImageRateMultiplier          float64
	ImagePrice1K                 *float64
	ImagePrice2K                 *float64
	ImagePrice4K                 *float64
	BatchImageDiscountMultiplier float64
	VideoRateIndependent         bool
	VideoRateMultiplier          float64
	VideoPrice480P               *float64
	VideoPrice720P               *float64
	VideoPrice1080P              *float64
	VideoModelPrices             map[string]map[string]float64
	WebSearchPricePerCall        *float64
	ToolRateIndependent          bool
	ToolRateMultiplier           float64
	SearchPricePer1k             *float64
	FetchPricePer1k              *float64
	OCRPricePer1kPages           *float64
	GrokModerationRefusalPrice   *float64
	AudioRealtimePricePerMin     *float64
	AudioTTSPricePerMillionChars *float64
	AudioSTTPricePerHour         *float64
	FreeOpenAIFast               bool
	ForceOpenAIFast              bool
	OpenAIFastMultiplier         *float64
	OpenAIUltrafastMultiplier    *float64
	LongContextPricingEnabled    bool
	ModelPricing                 []ChannelModelPricing
	UpdatedAt                    time.Time
}

func toGroupWatchPricingSnapshot(s GroupPricingSnapshot) groupwatch.PricingSnapshot {
	return groupwatch.PricingSnapshot{
		ID:                           s.ID,
		Name:                         s.Name,
		Platform:                     s.Platform,
		Status:                       s.Status,
		RateMultiplier:               s.RateMultiplier,
		PeakRateEnabled:              s.PeakRateEnabled,
		PeakStart:                    s.PeakStart,
		PeakEnd:                      s.PeakEnd,
		PeakRateMultiplier:           s.PeakRateMultiplier,
		ImageRateIndependent:         s.ImageRateIndependent,
		ImageRateMultiplier:          s.ImageRateMultiplier,
		ImagePrice1K:                 s.ImagePrice1K,
		ImagePrice2K:                 s.ImagePrice2K,
		ImagePrice4K:                 s.ImagePrice4K,
		BatchImageDiscountMultiplier: s.BatchImageDiscountMultiplier,
		VideoRateIndependent:         s.VideoRateIndependent,
		VideoRateMultiplier:          s.VideoRateMultiplier,
		VideoPrice480P:               s.VideoPrice480P,
		VideoPrice720P:               s.VideoPrice720P,
		VideoPrice1080P:              s.VideoPrice1080P,
		VideoModelPrices:             s.VideoModelPrices,
		WebSearchPricePerCall:        s.WebSearchPricePerCall,
		ToolRateIndependent:          s.ToolRateIndependent,
		ToolRateMultiplier:           s.ToolRateMultiplier,
		SearchPricePer1k:             s.SearchPricePer1k,
		FetchPricePer1k:              s.FetchPricePer1k,
		OCRPricePer1kPages:           s.OCRPricePer1kPages,
		GrokModerationRefusalPrice:   s.GrokModerationRefusalPrice,
		AudioRealtimePricePerMin:     s.AudioRealtimePricePerMin,
		AudioTTSPricePerMillionChars: s.AudioTTSPricePerMillionChars,
		AudioSTTPricePerHour:         s.AudioSTTPricePerHour,
		FreeOpenAIFast:               s.FreeOpenAIFast,
		ForceOpenAIFast:              s.ForceOpenAIFast,
		OpenAIFastMultiplier:         s.OpenAIFastMultiplier,
		OpenAIUltrafastMultiplier:    s.OpenAIUltrafastMultiplier,
		LongContextPricingEnabled:    s.LongContextPricingEnabled,
		ModelPricing:                 s.ModelPricing,
		UpdatedAt:                    s.UpdatedAt,
	}
}

// SnapshotGroupPricing takes a deep value snapshot of pricing fields from a Group.
func SnapshotGroupPricing(g *Group) GroupPricingSnapshot {
	if g == nil {
		return GroupPricingSnapshot{}
	}
	snap := GroupPricingSnapshot{
		ID:                           g.ID,
		Name:                         g.Name,
		Platform:                     g.Platform,
		Status:                       g.Status,
		RateMultiplier:               g.RateMultiplier,
		PeakRateEnabled:              g.PeakRateEnabled,
		PeakStart:                    g.PeakStart,
		PeakEnd:                      g.PeakEnd,
		PeakRateMultiplier:           g.PeakRateMultiplier,
		ImageRateIndependent:         g.ImageRateIndependent,
		ImageRateMultiplier:          g.ImageRateMultiplier,
		ImagePrice1K:                 groupwatch.CloneFloat64Ptr(g.ImagePrice1K),
		ImagePrice2K:                 groupwatch.CloneFloat64Ptr(g.ImagePrice2K),
		ImagePrice4K:                 groupwatch.CloneFloat64Ptr(g.ImagePrice4K),
		BatchImageDiscountMultiplier: g.BatchImageDiscountMultiplier,
		VideoRateIndependent:         g.VideoRateIndependent,
		VideoRateMultiplier:          g.VideoRateMultiplier,
		VideoPrice480P:               groupwatch.CloneFloat64Ptr(g.VideoPrice480P),
		VideoPrice720P:               groupwatch.CloneFloat64Ptr(g.VideoPrice720P),
		VideoPrice1080P:              groupwatch.CloneFloat64Ptr(g.VideoPrice1080P),
		WebSearchPricePerCall:        groupwatch.CloneFloat64Ptr(g.WebSearchPricePerCall),
		ToolRateIndependent:          g.ToolRateIndependent,
		ToolRateMultiplier:           g.ToolRateMultiplier,
		SearchPricePer1k:             groupwatch.CloneFloat64Ptr(g.SearchPricePer1k),
		FetchPricePer1k:              groupwatch.CloneFloat64Ptr(g.FetchPricePer1k),
		OCRPricePer1kPages:           groupwatch.CloneFloat64Ptr(g.OCRPricePer1kPages),
		GrokModerationRefusalPrice:   groupwatch.CloneFloat64Ptr(g.GrokModerationRefusalPrice),
		AudioRealtimePricePerMin:     groupwatch.CloneFloat64Ptr(g.AudioRealtimePricePerMin),
		AudioTTSPricePerMillionChars: groupwatch.CloneFloat64Ptr(g.AudioTTSPricePerMillionChars),
		AudioSTTPricePerHour:         groupwatch.CloneFloat64Ptr(g.AudioSTTPricePerHour),
		FreeOpenAIFast:               g.FreeOpenAIFast,
		ForceOpenAIFast:              g.ForceOpenAIFast,
		OpenAIFastMultiplier:         groupwatch.CloneFloat64Ptr(g.OpenAIFastMultiplier),
		OpenAIUltrafastMultiplier:    groupwatch.CloneFloat64Ptr(g.OpenAIUltrafastMultiplier),
		LongContextPricingEnabled:    g.LongContextPricingEnabled,
		UpdatedAt:                    g.UpdatedAt,
	}
	if len(g.VideoModelPrices) > 0 {
		snap.VideoModelPrices = make(map[string]map[string]float64, len(g.VideoModelPrices))
		for family, resMap := range g.VideoModelPrices {
			copied := make(map[string]float64, len(resMap))
			for res, price := range resMap {
				copied[res] = price
			}
			snap.VideoModelPrices[family] = copied
		}
	}
	if len(g.ModelPricing) > 0 {
		if raw, err := json.Marshal(g.ModelPricing); err == nil {
			var cloned []ChannelModelPricing
			if json.Unmarshal(raw, &cloned) == nil {
				snap.ModelPricing = cloned
			}
		}
	}
	return snap
}

func cloneFloat64Ptr(v *float64) *float64 {
	return groupwatch.CloneFloat64Ptr(v)
}

func floatDiffers(a, b float64) bool {
	return groupwatch.FloatDiffers(a, b)
}

// DiffGroupPricing delegates to groupwatch.DiffPricing.
func DiffGroupPricing(before, after GroupPricingSnapshot) []GroupPriceChangeItem {
	return groupwatch.DiffPricing(toGroupWatchPricingSnapshot(before), toGroupWatchPricingSnapshot(after))
}

// ClassifyMonitorBucketStatus delegates to groupwatch.ClassifyMonitorBucketStatus.
func ClassifyMonitorBucketStatus(bucket ChannelMonitorV2TrendPoint) (status string, cachePct float64, availPct float64, valid bool) {
	return groupwatch.ClassifyMonitorBucketStatus(groupwatch.MonitorBucket{
		BucketStart:   bucket.BucketStart,
		HealthOverall: bucket.Health.Overall,
		CacheRate:     bucket.Metrics.CacheRate,
		ErrorRate:     bucket.Metrics.ErrorRate,
	})
}

func toGroupWatchSubscriber(sub GroupWatchSubscriber) groupwatch.Subscriber {
	var extras []groupwatch.NotifyEmailEntry
	if len(sub.ExtraNotifyEmails) > 0 {
		extras = make([]groupwatch.NotifyEmailEntry, len(sub.ExtraNotifyEmails))
		for i, e := range sub.ExtraNotifyEmails {
			extras[i] = groupwatch.NotifyEmailEntry{
				Email:    e.Email,
				Disabled: e.Disabled,
				Verified: e.Verified,
				Primary:  e.Primary,
			}
		}
	}
	return groupwatch.Subscriber{
		UserID:              sub.UserID,
		Email:               sub.Email,
		Username:            sub.Username,
		Role:                sub.Role,
		PrimaryEmailBlocked: sub.PrimaryEmailBlocked,
		ExtraNotifyEmails:   extras,
	}
}

type groupWatchRepoAdapter struct {
	repo GroupWatchRepository
}

func (a *groupWatchRepoAdapter) ListSubscribedGroupIDs(ctx context.Context, userID int64) ([]int64, error) {
	return a.repo.ListSubscribedGroupIDs(ctx, userID)
}

func (a *groupWatchRepoAdapter) Subscribe(ctx context.Context, userID, groupID int64) error {
	return a.repo.Subscribe(ctx, userID, groupID)
}

func (a *groupWatchRepoAdapter) Unsubscribe(ctx context.Context, userID, groupID int64) error {
	return a.repo.Unsubscribe(ctx, userID, groupID)
}

func (a *groupWatchRepoAdapter) ListWatchedGroupIDs(ctx context.Context) ([]int64, error) {
	return a.repo.ListWatchedGroupIDs(ctx)
}

func (a *groupWatchRepoAdapter) ListSubscriberUsersByGroupID(ctx context.Context, groupID int64) ([]groupwatch.Subscriber, error) {
	subs, err := a.repo.ListSubscriberUsersByGroupID(ctx, groupID)
	if err != nil {
		return nil, err
	}
	out := make([]groupwatch.Subscriber, len(subs))
	for i := range subs {
		out[i] = toGroupWatchSubscriber(subs[i])
	}
	return out, nil
}

func (a *groupWatchRepoAdapter) GetGroupWatchStates(ctx context.Context, groupIDs []int64) (map[int64]GroupMonitorWatchState, error) {
	return a.repo.GetGroupWatchStates(ctx, groupIDs)
}

func (a *groupWatchRepoAdapter) SeedGroupWatchStateIfMissing(ctx context.Context, state GroupMonitorWatchState) error {
	return a.repo.SeedGroupWatchStateIfMissing(ctx, state)
}

func (a *groupWatchRepoAdapter) UpsertGroupWatchState(ctx context.Context, state GroupMonitorWatchState) error {
	return a.repo.UpsertGroupWatchState(ctx, state)
}

func (a *groupWatchRepoAdapter) UpsertNotificationForDelivery(ctx context.Context, notif UserGroupWatchNotification) (GroupWatchNotificationDeliveryRecord, error) {
	return a.repo.UpsertNotificationForDelivery(ctx, notif)
}

func (a *groupWatchRepoAdapter) MarkNotificationChannelDelivered(ctx context.Context, notificationID int64, channelKey string) error {
	return a.repo.MarkNotificationChannelDelivered(ctx, notificationID, channelKey)
}

func (a *groupWatchRepoAdapter) SummaryNotifications(ctx context.Context, userID int64) (int, int, error) {
	return a.repo.SummaryNotifications(ctx, userID)
}

func (a *groupWatchRepoAdapter) ListNotifications(ctx context.Context, userID int64, unreadOnly bool, limit int) ([]UserGroupWatchNotification, error) {
	return a.repo.ListNotifications(ctx, userID, unreadOnly, limit)
}

func (a *groupWatchRepoAdapter) MarkNotificationRead(ctx context.Context, userID, notificationID int64, readAt time.Time) (bool, error) {
	return a.repo.MarkNotificationRead(ctx, userID, notificationID, readAt)
}

func (a *groupWatchRepoAdapter) MarkAllNotificationsRead(ctx context.Context, userID int64, readAt time.Time) error {
	return a.repo.MarkAllNotificationsRead(ctx, userID, readAt)
}

func (a *groupWatchRepoAdapter) PruneOldNotifications(ctx context.Context, before time.Time, maxRows int) (int64, error) {
	return a.repo.PruneOldNotifications(ctx, before, maxRows)
}

type groupWatchAuthorizerAdapter struct {
	authz GroupWatchGroupAuthorizer
}

func (a *groupWatchAuthorizerAdapter) GetAvailableGroupIDs(ctx context.Context, userID int64) ([]int64, error) {
	groups, err := a.authz.GetAvailableGroups(ctx, userID)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(groups))
	for i := range groups {
		ids[i] = groups[i].ID
	}
	return ids, nil
}

type groupWatchMonitorAdapter struct {
	repo ChannelMonitorV2Repository
}

func buildGroupWatchMatrixFilter(now time.Time, groupIDs []int64) ChannelMonitorV2Filter {
	bucket := 5 * time.Minute
	window := 90 * time.Minute
	end := now.UTC().Truncate(bucket).Add(bucket)
	start := end.Add(-window)
	return ChannelMonitorV2Filter{
		Range:    "90m",
		GroupIDs: normalizeInt64Set(groupIDs),
		Start:    start,
		End:      end,
		Bucket:   bucket,
	}
}

func (a *groupWatchMonitorAdapter) LoadRecentMatrix(ctx context.Context, now time.Time, groupIDs []int64) (bool, []groupwatch.MonitorRow, error) {
	cfg, err := a.repo.GetConfig(ctx)
	if err != nil || cfg == nil || !cfg.Enabled {
		return false, nil, err
	}
	filter := buildGroupWatchMatrixFilter(now, groupIDs)
	matrix, err := a.repo.GetMatrix(ctx, filter, *cfg, ChannelMonitorV2GroupByPlatformGroup, true)
	if err != nil || matrix == nil {
		return true, nil, err
	}
	rows := make([]groupwatch.MonitorRow, len(matrix.Items))
	for i := range matrix.Items {
		item := &matrix.Items[i]
		buckets := make([]groupwatch.MonitorBucket, len(item.Buckets))
		for j, b := range item.Buckets {
			buckets[j] = groupwatch.MonitorBucket{
				BucketStart:   b.BucketStart,
				HealthOverall: b.Health.Overall,
				CacheRate:     b.Metrics.CacheRate,
				ErrorRate:     b.Metrics.ErrorRate,
			}
		}
		rows[i] = groupwatch.MonitorRow{
			Platform:  item.Platform,
			GroupID:   item.GroupID,
			GroupName: item.GroupName,
			Buckets:   buckets,
		}
	}
	return true, rows, nil
}

type groupWatchEmailAdapter struct {
	svc *NotificationEmailService
}

func (a *groupWatchEmailAdapter) Send(ctx context.Context, input groupwatch.EmailSendInput) error {
	return a.svc.Send(ctx, NotificationEmailSendInput{
		Event:          input.Event,
		RecipientEmail: input.RecipientEmail,
		RecipientName:  input.RecipientName,
		UserID:         input.UserID,
		SourceType:     input.SourceType,
		SourceID:       input.SourceID,
		ReminderKey:    input.ReminderKey,
		Variables:      input.Variables,
	})
}

func (*groupWatchEmailAdapter) IsConfigError(err error) bool {
	var cfgErr notificationEmailConfigError
	return errors.As(err, &cfgErr)
}

// GroupWatchService wraps internal/service/groupwatch.GroupWatchService while
// preserving package-level source compatibility and nil-receiver safety for
// sibling services, interfaces (GroupMonitorWatchEvaluator), and tests.
type GroupWatchService struct {
	inner           *groupwatch.GroupWatchService
	groupAuthorizer GroupWatchGroupAuthorizer
	subsiteService  *SubsiteService
	syncDispatch    bool
	now             func() time.Time
}

// NewGroupWatchService creates a GroupWatchService backed by internal/service/groupwatch.
func NewGroupWatchService(
	repo GroupWatchRepository,
	monitorRepo ChannelMonitorV2Repository,
	groupAuthorizer GroupWatchGroupAuthorizer,
	settingRepo SettingRepository,
	notificationEmailService *NotificationEmailService,
) *GroupWatchService {
	var gwRepo groupwatch.Repository
	if repo != nil {
		gwRepo = &groupWatchRepoAdapter{repo: repo}
	}
	var gwMonitor groupwatch.MonitorReader
	if monitorRepo != nil {
		gwMonitor = &groupWatchMonitorAdapter{repo: monitorRepo}
	}
	var gwAuthz groupwatch.GroupAuthorizer
	if groupAuthorizer != nil {
		gwAuthz = &groupWatchAuthorizerAdapter{authz: groupAuthorizer}
	}
	var gwSettings groupwatch.SettingReader
	if settingRepo != nil {
		gwSettings = settingRepo
	}
	var gwEmail groupwatch.EmailSender
	if notificationEmailService != nil {
		gwEmail = &groupWatchEmailAdapter{svc: notificationEmailService}
	}

	inner := groupwatch.NewGroupWatchService(gwRepo, gwMonitor, gwAuthz, gwSettings, gwEmail)
	svc := &GroupWatchService{
		inner:           inner,
		groupAuthorizer: groupAuthorizer,
		now:             func() time.Time { return time.Now().UTC() },
	}
	inner.SetRuntimeHooks(groupwatch.RuntimeHooks{
		ResolveSubsite: func() groupwatch.SubsiteResolver {
			subSvc := svc.resolveSubsiteService()
			if subSvc == nil {
				return nil
			}
			return subSvc
		},
		SyncDispatch: func() bool {
			return svc.syncDispatch
		},
		Now: func() time.Time {
			if svc.now != nil {
				return svc.now()
			}
			return time.Now().UTC()
		},
		IsValidNotifyEmail: IsValidNotifyEmail,
	})
	return svc
}

func (s *GroupWatchService) innerOrNil() *groupwatch.GroupWatchService {
	if s == nil {
		return nil
	}
	return s.inner
}

func (s *GroupWatchService) resolveSubsiteService() *SubsiteService {
	if s == nil {
		return nil
	}
	if s.subsiteService != nil {
		return s.subsiteService
	}
	if provider, ok := s.groupAuthorizer.(interface{ SubsiteService() *SubsiteService }); ok {
		return provider.SubsiteService()
	}
	return nil
}

// SetSubsiteService attaches SubsiteService for tenant isolation and brand/name overlays.
func (s *GroupWatchService) SetSubsiteService(subsiteService *SubsiteService) {
	if s == nil {
		return
	}
	s.subsiteService = subsiteService
	if s.inner != nil {
		if subsiteService == nil {
			s.inner.SetSubsiteResolver(nil)
		} else {
			s.inner.SetSubsiteResolver(subsiteService)
		}
	}
}

// SetPushNotifier injects an optional PushNotifier for alert fan-out.
func (s *GroupWatchService) SetPushNotifier(n PushNotifier) {
	if s == nil || s.inner == nil {
		return
	}
	var port groupwatch.PushNotifier
	if n != nil {
		port = n
	}
	s.inner.SetPushNotifier(port)
}

func (s *GroupWatchService) ListSubscribedGroupIDs(ctx context.Context, userID int64) ([]int64, error) {
	return s.innerOrNil().ListSubscribedGroupIDs(ctx, userID)
}

func (s *GroupWatchService) Subscribe(ctx context.Context, userID, groupID int64, isAdmin bool) error {
	return s.innerOrNil().Subscribe(ctx, userID, groupID, isAdmin)
}

func (s *GroupWatchService) Unsubscribe(ctx context.Context, userID, groupID int64) error {
	return s.innerOrNil().Unsubscribe(ctx, userID, groupID)
}

func (s *GroupWatchService) SummaryNotifications(ctx context.Context, userID int64) (int, int, error) {
	return s.innerOrNil().SummaryNotifications(ctx, userID)
}

func (s *GroupWatchService) ListNotifications(ctx context.Context, userID int64, unreadOnly bool, limit int) ([]UserGroupWatchNotification, error) {
	return s.innerOrNil().ListNotifications(ctx, userID, unreadOnly, limit)
}

func (s *GroupWatchService) MarkNotificationRead(ctx context.Context, userID, notificationID int64) error {
	return s.innerOrNil().MarkNotificationRead(ctx, userID, notificationID)
}

func (s *GroupWatchService) MarkAllNotificationsRead(ctx context.Context, userID int64) error {
	return s.innerOrNil().MarkAllNotificationsRead(ctx, userID)
}

func (s *GroupWatchService) PruneOldNotifications(ctx context.Context, now time.Time) {
	s.innerOrNil().PruneOldNotifications(ctx, now)
}

// NotifyGroupPriceChanged delegates to groupwatch.GroupWatchService.NotifyGroupPriceChanged.
func (s *GroupWatchService) NotifyGroupPriceChanged(ctx context.Context, before, after GroupPricingSnapshot) {
	s.innerOrNil().NotifyGroupPriceChanged(ctx, toGroupWatchPricingSnapshot(before), toGroupWatchPricingSnapshot(after))
}

func (s *GroupWatchService) NotifySubsiteGroupPriceChanged(ctx context.Context, change SubsiteGroupPriceChangeInput) {
	s.innerOrNil().NotifySubsiteGroupPriceChanged(ctx, change)
}

func (s *GroupWatchService) EvaluateMonitorTransitions(ctx context.Context, now time.Time) {
	s.innerOrNil().EvaluateMonitorTransitions(ctx, now)
}

func (s *GroupWatchService) deliverEventToSubscribers(ctx context.Context, event groupWatchDispatchEvent) bool {
	if s == nil || s.inner == nil {
		return false
	}
	return s.inner.DeliverEventToSubscribers(ctx, event)
}

func (s *GroupWatchService) customizeEventForSubsiteSubscriber(
	ctx context.Context,
	userID int64,
	event groupWatchDispatchEvent,
	statusURL string,
) (groupWatchDispatchEvent, string, bool, error) {
	if s == nil || s.inner == nil {
		return event, statusURL, false, nil
	}
	return s.inner.CustomizeEventForSubsiteSubscriber(ctx, userID, event, statusURL)
}

var (
	_ GroupPriceChangeNotifier        = (*GroupWatchService)(nil)
	_ SubsiteGroupPriceChangeNotifier = (*GroupWatchService)(nil)
	_ GroupMonitorWatchEvaluator      = (*GroupWatchService)(nil)
)
