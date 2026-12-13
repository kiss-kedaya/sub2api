package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Shared test fixtures retained in package service for sibling tests
// (group_subsite_only_test.go, subsite_groupwatch_ticket_test.go,
// subsite_security_fixes_test.go).
type memoryGroupWatchRepo struct {
	mu                sync.Mutex
	subs              map[int64]map[int64]struct{} // userID -> groupIDs
	subscribers       map[int64][]GroupWatchSubscriber
	states            map[int64]GroupMonitorWatchState
	notifications     []UserGroupWatchNotification
	notifByKey        map[string]int64
	deliveredChannels map[int64]map[string]bool
	attemptsByID      map[int64]int
	nextID            int64
}

func newMemoryGroupWatchRepo() *memoryGroupWatchRepo {
	return &memoryGroupWatchRepo{
		subs:              map[int64]map[int64]struct{}{},
		subscribers:       map[int64][]GroupWatchSubscriber{},
		states:            map[int64]GroupMonitorWatchState{},
		notifByKey:        map[string]int64{},
		deliveredChannels: map[int64]map[string]bool{},
		attemptsByID:      map[int64]int{},
		nextID:            1,
	}
}

func (r *memoryGroupWatchRepo) ListSubscribedGroupIDs(_ context.Context, userID int64) ([]int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]int64, 0, len(r.subs[userID]))
	for gid := range r.subs[userID] {
		out = append(out, gid)
	}
	return out, nil
}

func (r *memoryGroupWatchRepo) Subscribe(_ context.Context, userID, groupID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.subs[userID] == nil {
		r.subs[userID] = map[int64]struct{}{}
	}
	r.subs[userID][groupID] = struct{}{}
	return nil
}

func (r *memoryGroupWatchRepo) Unsubscribe(_ context.Context, userID, groupID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.subs[userID], groupID)
	return nil
}

func (r *memoryGroupWatchRepo) ListWatchedGroupIDs(_ context.Context) ([]int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := map[int64]struct{}{}
	for _, gmap := range r.subs {
		for gid := range gmap {
			seen[gid] = struct{}{}
		}
	}
	for gid, list := range r.subscribers {
		if len(list) > 0 {
			seen[gid] = struct{}{}
		}
	}
	out := make([]int64, 0, len(seen))
	for gid := range seen {
		out = append(out, gid)
	}
	return out, nil
}

func (r *memoryGroupWatchRepo) ListSubscriberUsersByGroupID(_ context.Context, groupID int64) ([]GroupWatchSubscriber, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]GroupWatchSubscriber(nil), r.subscribers[groupID]...), nil
}

func (r *memoryGroupWatchRepo) GetGroupWatchStates(_ context.Context, groupIDs []int64) (map[int64]GroupMonitorWatchState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[int64]GroupMonitorWatchState, len(groupIDs))
	for _, gid := range groupIDs {
		if st, ok := r.states[gid]; ok {
			out[gid] = st
		}
	}
	return out, nil
}

func (r *memoryGroupWatchRepo) SeedGroupWatchStateIfMissing(_ context.Context, state GroupMonitorWatchState) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.states[state.GroupID]; exists {
		return nil
	}
	r.states[state.GroupID] = state
	return nil
}

func (r *memoryGroupWatchRepo) UpsertGroupWatchState(_ context.Context, state GroupMonitorWatchState) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.states[state.GroupID]; ok && state.LastBucketStart.Before(existing.LastBucketStart) {
		return nil
	}
	r.states[state.GroupID] = state
	return nil
}

func (r *memoryGroupWatchRepo) UpsertNotificationForDelivery(_ context.Context, notif UserGroupWatchNotification) (GroupWatchNotificationDeliveryRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := notif.DedupeKey + "#" + string(rune(notif.UserID))
	if id, exists := r.notifByKey[key]; exists {
		r.attemptsByID[id]++
		copied := make(map[string]bool, len(r.deliveredChannels[id]))
		for k, v := range r.deliveredChannels[id] {
			copied[k] = v
		}
		return GroupWatchNotificationDeliveryRecord{
			ID:                id,
			DeliveredChannels: copied,
			Attempts:          r.attemptsByID[id],
		}, nil
	}
	id := r.nextID
	r.nextID++
	notif.ID = id
	r.notifByKey[key] = id
	r.deliveredChannels[id] = map[string]bool{}
	r.attemptsByID[id] = 1
	r.notifications = append(r.notifications, notif)
	return GroupWatchNotificationDeliveryRecord{
		ID:                id,
		DeliveredChannels: map[string]bool{},
		Attempts:          1,
	}, nil
}

func (r *memoryGroupWatchRepo) MarkNotificationChannelDelivered(_ context.Context, notificationID int64, channelKey string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.deliveredChannels[notificationID] == nil {
		r.deliveredChannels[notificationID] = map[string]bool{}
	}
	r.deliveredChannels[notificationID][channelKey] = true
	return nil
}

func (r *memoryGroupWatchRepo) SummaryNotifications(_ context.Context, userID int64) (int, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	total, unread := 0, 0
	for _, n := range r.notifications {
		if n.UserID != userID {
			continue
		}
		total++
		if n.ReadAt == nil {
			unread++
		}
	}
	return total, unread, nil
}

func (r *memoryGroupWatchRepo) ListNotifications(_ context.Context, userID int64, unreadOnly bool, limit int) ([]UserGroupWatchNotification, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]UserGroupWatchNotification, 0)
	for i := len(r.notifications) - 1; i >= 0; i-- {
		n := r.notifications[i]
		if n.UserID != userID {
			continue
		}
		if unreadOnly && n.ReadAt != nil {
			continue
		}
		out = append(out, n)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (r *memoryGroupWatchRepo) MarkNotificationRead(_ context.Context, userID, notificationID int64, readAt time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.notifications {
		if r.notifications[i].ID == notificationID && r.notifications[i].UserID == userID {
			if r.notifications[i].ReadAt == nil {
				t := readAt
				r.notifications[i].ReadAt = &t
			}
			return true, nil
		}
	}
	return false, nil
}

func (r *memoryGroupWatchRepo) MarkAllNotificationsRead(_ context.Context, userID int64, readAt time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.notifications {
		if r.notifications[i].UserID == userID && r.notifications[i].ReadAt == nil {
			t := readAt
			r.notifications[i].ReadAt = &t
		}
	}
	return nil
}

func (r *memoryGroupWatchRepo) PruneOldNotifications(_ context.Context, before time.Time, _ int) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	kept := r.notifications[:0]
	var deleted int64
	for _, n := range r.notifications {
		if n.CreatedAt.Before(before) {
			deleted++
			continue
		}
		kept = append(kept, n)
	}
	r.notifications = kept
	return deleted, nil
}

type stubGroupWatchAuthorizer struct {
	byUser map[int64][]Group
	err    error
}

func (a *stubGroupWatchAuthorizer) GetAvailableGroups(_ context.Context, userID int64) ([]Group, error) {
	if a.err != nil {
		return nil, a.err
	}
	return a.byUser[userID], nil
}

type recordingPushNotifier struct {
	mu     sync.Mutex
	pushes []struct {
		userID int64
		title  string
		body   string
		group  string
	}
	err error
}

func (p *recordingPushNotifier) PushToUser(_ context.Context, userID int64, title, body, group string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	p.pushes = append(p.pushes, struct {
		userID int64
		title  string
		body   string
		group  string
	}{userID, title, body, group})
	return nil
}

func (p *recordingPushNotifier) PushToAdmins(_ context.Context, _, _, _ string) error { return nil }

func TestGroupWatchCompatSnapshotDiffAndNotify(t *testing.T) {
	ctx := context.Background()
	gid := int64(55)
	repo := newMemoryGroupWatchRepo()
	repo.subscribers[gid] = []GroupWatchSubscriber{
		{UserID: 20, Email: "bob@example.com", Username: "bob", Role: "user"},
	}
	authz := &stubGroupWatchAuthorizer{
		byUser: map[int64][]Group{20: {{ID: gid, Name: "OpenAI Pool"}}},
	}
	push := &recordingPushNotifier{}
	svc := NewGroupWatchService(repo, nil, authz, nil, nil)
	svc.SetPushNotifier(push)
	svc.syncDispatch = true

	before := SnapshotGroupPricing(&Group{ID: gid, Name: "OpenAI Pool", Platform: PlatformOpenAI, RateMultiplier: 1.0})
	after := SnapshotGroupPricing(&Group{ID: gid, Name: "OpenAI Pool", Platform: PlatformOpenAI, RateMultiplier: 0.85})
	changes := DiffGroupPricing(before, after)
	require.Len(t, changes, 1)

	svc.NotifyGroupPriceChanged(ctx, before, after)
	require.Len(t, repo.notifications, 1)
	require.Len(t, push.pushes, 1)

	status, _, _, valid := ClassifyMonitorBucketStatus(ChannelMonitorV2TrendPoint{
		Health:  ChannelMonitorV2Health{Overall: "healthy"},
		Metrics: ChannelMonitorV2Metric{CacheRate: 0.45, ErrorRate: 0.05},
	})
	require.True(t, valid)
	require.Equal(t, GroupWatchStatusGreen, status)
}

func TestGroupWatchCompatNilAndZeroReceiverSafe(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	for _, tc := range []struct {
		name string
		svc  *GroupWatchService
	}{
		{name: "typed nil receiver", svc: (*GroupWatchService)(nil)},
		{name: "zero-value struct", svc: &GroupWatchService{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ids, err := tc.svc.ListSubscribedGroupIDs(ctx, 10)
			require.NoError(t, err)
			require.Empty(t, ids)

			require.ErrorIs(t, tc.svc.Subscribe(ctx, 10, 1, false), ErrGroupWatchAuthorizationRequired)
			require.NoError(t, tc.svc.Unsubscribe(ctx, 10, 1))

			total, unread, err := tc.svc.SummaryNotifications(ctx, 10)
			require.NoError(t, err)
			require.Zero(t, total)
			require.Zero(t, unread)

			notifs, err := tc.svc.ListNotifications(ctx, 10, false, 10)
			require.NoError(t, err)
			require.Empty(t, notifs)

			require.ErrorIs(t, tc.svc.MarkNotificationRead(ctx, 10, 1), ErrGroupWatchNotificationNotFound)
			require.NoError(t, tc.svc.MarkAllNotificationsRead(ctx, 10))

			require.NotPanics(t, func() {
				tc.svc.PruneOldNotifications(ctx, now)
				tc.svc.NotifyGroupPriceChanged(ctx, GroupPricingSnapshot{ID: 1, RateMultiplier: 1.0}, GroupPricingSnapshot{ID: 1, RateMultiplier: 1.5})
				tc.svc.NotifySubsiteGroupPriceChanged(ctx, SubsiteGroupPriceChangeInput{SubsiteID: 1, GroupID: 1, OldRate: 1.0, NewRate: 1.5})
				tc.svc.EvaluateMonitorTransitions(ctx, now)
				tc.svc.SetPushNotifier(nil)
				tc.svc.SetSubsiteService(nil)
			})
		})
	}
}
