package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service/announcement"
	"github.com/stretchr/testify/require"
)

type announcementRepoStub struct {
	item         *announcement.Announcement
	activeItems  []announcement.Announcement
	lastScope    announcement.AnnouncementActiveScope
	scopedCalled bool
}

func (s *announcementRepoStub) Create(_ context.Context, a *announcement.Announcement) error {
	s.item = a
	return nil
}

func (s *announcementRepoStub) GetByID(_ context.Context, _ int64) (*announcement.Announcement, error) {
	if s.item == nil {
		return nil, announcement.ErrAnnouncementNotFound
	}
	return s.item, nil
}

func (s *announcementRepoStub) Update(_ context.Context, a *announcement.Announcement) error {
	s.item = a
	return nil
}

func (*announcementRepoStub) Delete(context.Context, int64) error { return nil }

func (*announcementRepoStub) List(context.Context, pagination.PaginationParams, announcement.AnnouncementListFilters) ([]announcement.Announcement, *pagination.PaginationResult, error) {
	return nil, nil, nil
}

func (s *announcementRepoStub) ListActive(context.Context, time.Time) ([]announcement.Announcement, error) {
	return s.activeItems, nil
}

func (s *announcementRepoStub) ListActiveForScope(_ context.Context, _ time.Time, scope announcement.AnnouncementActiveScope) ([]announcement.Announcement, error) {
	s.scopedCalled = true
	s.lastScope = scope
	var out []announcement.Announcement
	for _, a := range s.activeItems {
		if announcement.MatchesScope(scope, a) {
			out = append(out, a)
		}
	}
	return out, nil
}

type annStubUserRepo struct {
	UserRepository
	users []User
}

func (r *annStubUserRepo) GetByID(_ context.Context, id int64) (*User, error) {
	for i := range r.users {
		if r.users[i].ID == id {
			cp := r.users[i]
			return &cp, nil
		}
	}
	return nil, ErrUserNotFound
}

func (r *annStubUserRepo) ListWithFilters(_ context.Context, params pagination.PaginationParams, _ UserListFilters) ([]User, *pagination.PaginationResult, error) {
	return r.users, &pagination.PaginationResult{Total: int64(len(r.users)), Page: params.Page, PageSize: params.PageSize}, nil
}

type annStubReadRepo struct {
	announcement.AnnouncementReadRepository
}

func (*annStubReadRepo) GetReadMapByUser(context.Context, int64, []int64) (map[int64]time.Time, error) {
	return map[int64]time.Time{}, nil
}

func (*annStubReadRepo) GetReadMapByUsers(context.Context, int64, []int64) (map[int64]time.Time, error) {
	return map[int64]time.Time{}, nil
}

type wave3CountingUserSubRepo struct {
	UserSubscriptionRepository
	singleCalls atomic.Int32
	batchCalls  atomic.Int32
	byUser      map[int64]map[int64]struct{}
	barrierFn   func(context.Context) error
}

func (r *wave3CountingUserSubRepo) ListActiveByUserID(ctx context.Context, userID int64) ([]UserSubscription, error) {
	r.singleCalls.Add(1)
	if r.barrierFn != nil {
		if err := r.barrierFn(ctx); err != nil {
			return nil, err
		}
	}
	var out []UserSubscription
	for gid := range r.byUser[userID] {
		out = append(out, UserSubscription{UserID: userID, GroupID: gid})
	}
	return out, nil
}

func (r *wave3CountingUserSubRepo) ListActiveGroupIDsByUserIDs(_ context.Context, userIDs []int64) (map[int64]map[int64]struct{}, error) {
	r.batchCalls.Add(1)
	out := make(map[int64]map[int64]struct{}, len(userIDs))
	for _, uid := range userIDs {
		if set := r.byUser[uid]; len(set) > 0 {
			cp := make(map[int64]struct{}, len(set))
			for gid := range set {
				cp[gid] = struct{}{}
			}
			out[uid] = cp
		}
	}
	return out, nil
}

func TestAnnouncementService_SkipsAndBatchesSubscriptionLookups(t *testing.T) {
	ctx := context.Background()
	userRepo := &annStubUserRepo{
		users: []User{
			{ID: 1, Email: "a@example.test", Balance: 50},
			{ID: 2, Email: "b@example.test", Balance: 50},
		},
	}
	subRepo := &wave3CountingUserSubRepo{
		byUser: map[int64]map[int64]struct{}{
			1: {99: {}},
		},
	}

	// Non-subscription announcement: zero subscription queries on SummaryForUser & ListUserReadStatus.
	plainAnn := announcement.Announcement{ID: 10, Status: announcement.AnnouncementStatusActive, Title: "All Users"}
	annRepo := &announcementRepoStub{item: &plainAnn, activeItems: []announcement.Announcement{plainAnn}}
	svc := NewAnnouncementService(annRepo, &annStubReadRepo{}, userRepo, subRepo)

	total, unread, err := svc.SummaryForUser(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, 1, unread)
	require.Zero(t, subRepo.singleCalls.Load(), "SummaryForUser must skip subscription lookup when no announcement targets subscriptions")

	rows, _, err := svc.ListUserReadStatus(ctx, 10, pagination.PaginationParams{Page: 1, PageSize: 20}, "")
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.True(t, rows[0].Eligible)
	require.True(t, rows[1].Eligible)
	require.Zero(t, subRepo.singleCalls.Load())
	require.Zero(t, subRepo.batchCalls.Load())

	// Subscription-targeted announcement: ListUserReadStatus uses single batch call instead of N+1.
	subTargeted := announcement.Announcement{
		ID:     11,
		Status: announcement.AnnouncementStatusActive,
		Title:  "Sub Only",
		Targeting: domain.AnnouncementTargeting{
			AnyOf: []domain.AnnouncementConditionGroup{
				{AllOf: []domain.AnnouncementCondition{{Type: domain.AnnouncementConditionTypeSubscription, Operator: domain.AnnouncementOperatorIn, GroupIDs: []int64{99}}}},
			},
		},
	}
	annRepo.item = &subTargeted
	rows, _, err = svc.ListUserReadStatus(ctx, 11, pagination.PaginationParams{Page: 1, PageSize: 20}, "")
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.True(t, rows[0].Eligible)
	require.False(t, rows[1].Eligible)
	require.Zero(t, subRepo.singleCalls.Load(), "batch reader must prevent per-user N+1 queries")
	require.Equal(t, int32(1), subRepo.batchCalls.Load())
}

type wave3ConcurrentBarrier struct {
	arrived chan struct{}
	release chan struct{}
	once    sync.Once
}

func newWave3Barrier(parties int) *wave3ConcurrentBarrier {
	b := &wave3ConcurrentBarrier{
		arrived: make(chan struct{}, parties),
		release: make(chan struct{}),
	}
	go func() {
		for range parties {
			<-b.arrived
		}
		b.once.Do(func() { close(b.release) })
	}()
	return b
}

func (b *wave3ConcurrentBarrier) wait(ctx context.Context) error {
	b.arrived <- struct{}{}
	select {
	case <-b.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type wave3LiteGroupRepoStub struct {
	GroupRepository
	liteCalls atomic.Int32
	fullCalls atomic.Int32
	groups    []Group
	barrier   *wave3ConcurrentBarrier
}

func (r *wave3LiteGroupRepoStub) ListActive(_ context.Context) ([]Group, error) {
	r.fullCalls.Add(1)
	return r.groups, nil
}

func (r *wave3LiteGroupRepoStub) ListActiveLite(ctx context.Context) ([]Group, error) {
	r.liteCalls.Add(1)
	if r.barrier != nil {
		if err := r.barrier.wait(ctx); err != nil {
			return nil, err
		}
	}
	return r.groups, nil
}

type wave3BarrierUserRepoStub struct {
	UserRepository
	user    *User
	barrier *wave3ConcurrentBarrier
}

func (r *wave3BarrierUserRepoStub) GetByID(ctx context.Context, _ int64) (*User, error) {
	if r.barrier != nil {
		if err := r.barrier.wait(ctx); err != nil {
			return nil, err
		}
	}
	cp := *r.user
	return &cp, nil
}

type wave3BarrierChannelRepoStub struct {
	ChannelRepository
	channels []Channel
	barrier  *wave3ConcurrentBarrier
}

func (r *wave3BarrierChannelRepoStub) ListAll(ctx context.Context) ([]Channel, error) {
	if r.barrier != nil {
		if err := r.barrier.wait(ctx); err != nil {
			return nil, err
		}
	}
	return r.channels, nil
}

func TestAPIKeyService_GetAvailableGroups_UsesLiteAndRunsConcurrently(t *testing.T) {
	barrier := newWave3Barrier(3)
	groupRepo := &wave3LiteGroupRepoStub{
		groups:  []Group{{ID: 1, Name: "public", Platform: PlatformOpenAI, Status: StatusActive}},
		barrier: barrier,
	}
	userRepo := &wave3BarrierUserRepoStub{
		user:    &User{ID: 7, Status: StatusActive},
		barrier: barrier,
	}
	subRepo := &wave3CountingUserSubRepo{barrierFn: barrier.wait}

	svc := &APIKeyService{
		userRepo:    userRepo,
		groupRepo:   groupRepo,
		userSubRepo: subRepo,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	groups, err := svc.GetAvailableGroups(ctx, 7)
	require.NoError(t, err)
	require.Len(t, groups, 1)
	require.Equal(t, int32(1), groupRepo.liteCalls.Load())
	require.Zero(t, groupRepo.fullCalls.Load(), "GetAvailableGroups must use ListActiveLite to skip account_groups counts")
}

func TestModelPlazaAndChannelAvailable_UseLiteAndRunConcurrently(t *testing.T) {
	t.Run("model_plaza", func(t *testing.T) {
		barrier := newWave3Barrier(2)
		groupRepo := &wave3LiteGroupRepoStub{
			groups:  []Group{{ID: 1, Name: "g1", Platform: PlatformOpenAI, Status: StatusActive}},
			barrier: barrier,
		}
		channelRepo := &wave3BarrierChannelRepoStub{barrier: barrier}
		svc := NewModelPlazaService(channelRepo, groupRepo, nil, nil, nil)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		_, err := svc.ListGroups(ctx)
		require.NoError(t, err)
		require.Equal(t, int32(1), groupRepo.liteCalls.Load())
		require.Zero(t, groupRepo.fullCalls.Load())
	})

	t.Run("channel_available", func(t *testing.T) {
		barrier := newWave3Barrier(2)
		groupRepo := &wave3LiteGroupRepoStub{
			groups:  []Group{{ID: 1, Name: "g1", Platform: PlatformOpenAI, Status: StatusActive}},
			barrier: barrier,
		}
		channelRepo := &wave3BarrierChannelRepoStub{barrier: barrier}
		svc := &ChannelService{repo: channelRepo, groupRepo: groupRepo}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		_, err := svc.ListAvailable(ctx)
		require.NoError(t, err)
		require.Equal(t, int32(1), groupRepo.liteCalls.Load())
		require.Zero(t, groupRepo.fullCalls.Load())
	})
}
