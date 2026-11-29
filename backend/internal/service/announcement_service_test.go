package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type announcementRepoStub struct {
	item         *Announcement
	activeItems  []Announcement
	lastScope    AnnouncementActiveScope
	scopedCalled bool
}

func (s *announcementRepoStub) Create(_ context.Context, a *Announcement) error {
	s.item = a
	return nil
}

func (s *announcementRepoStub) GetByID(_ context.Context, _ int64) (*Announcement, error) {
	if s.item == nil {
		return nil, ErrAnnouncementNotFound
	}
	return s.item, nil
}

func (s *announcementRepoStub) Update(_ context.Context, a *Announcement) error {
	s.item = a
	return nil
}

func (*announcementRepoStub) Delete(context.Context, int64) error {
	return nil
}

func (*announcementRepoStub) List(context.Context, pagination.PaginationParams, AnnouncementListFilters) ([]Announcement, *pagination.PaginationResult, error) {
	return nil, nil, nil
}

func (s *announcementRepoStub) ListActive(context.Context, time.Time) ([]Announcement, error) {
	return s.activeItems, nil
}

func (s *announcementRepoStub) ListActiveForScope(_ context.Context, _ time.Time, scope AnnouncementActiveScope) ([]Announcement, error) {
	s.scopedCalled = true
	s.lastScope = scope
	var out []Announcement
	for _, a := range s.activeItems {
		if announcementMatchesScope(scope, a) {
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

type annStubUserSubRepo struct {
	UserSubscriptionRepository
}

func (*annStubUserSubRepo) ListActiveByUserID(context.Context, int64) ([]UserSubscription, error) {
	return nil, nil
}

type annStubReadRepo struct {
	AnnouncementReadRepository
}

func (*annStubReadRepo) GetReadMapByUser(context.Context, int64, []int64) (map[int64]time.Time, error) {
	return map[int64]time.Time{}, nil
}

func (*annStubReadRepo) GetReadMapByUsers(context.Context, int64, []int64) (map[int64]time.Time, error) {
	return map[int64]time.Time{}, nil
}

type annStubSubsiteRepo struct {
	SubsiteRepository
	subsites map[int64]*Subsite
}

func (r *annStubSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*Subsite, error) {
	if s, ok := r.subsites[id]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, ErrSubsiteNotFound
}

func (*annStubSubsiteRepo) ListGroupConfigsBySubsiteID(context.Context, int64) ([]SubsiteGroupConfig, error) {
	return nil, nil
}

func (*annStubSubsiteRepo) ListUserGroupRatesBySubsiteID(context.Context, int64) ([]SubsiteUserGroupRate, error) {
	return nil, nil
}

func TestAnnouncementServiceCreateRejectsEqualStartEndTimes(t *testing.T) {
	repo := &announcementRepoStub{}
	svc := NewAnnouncementService(repo, nil, nil, nil)
	now := time.Unix(1776790020, 0)

	_, err := svc.Create(context.Background(), &CreateAnnouncementInput{
		Title:      "公告",
		Content:    "内容",
		Status:     AnnouncementStatusActive,
		NotifyMode: AnnouncementNotifyModePopup,
		StartsAt:   &now,
		EndsAt:     &now,
	})
	require.ErrorIs(t, err, ErrAnnouncementInvalidSchedule)
}

func TestAnnouncementServiceUpdateRejectsEqualStartEndTimes(t *testing.T) {
	repo := &announcementRepoStub{
		item: &Announcement{
			ID:         1,
			Title:      "公告",
			Content:    "内容",
			Status:     AnnouncementStatusActive,
			NotifyMode: AnnouncementNotifyModePopup,
		},
	}
	svc := NewAnnouncementService(repo, nil, nil, nil)
	now := time.Unix(1776790020, 0)
	startsAt := &now
	endsAt := &now

	_, err := svc.Update(context.Background(), 1, &UpdateAnnouncementInput{
		StartsAt: &startsAt,
		EndsAt:   &endsAt,
	})
	require.ErrorIs(t, err, ErrAnnouncementInvalidSchedule)
}

func TestAnnouncementService_VisibleForUserScopesQueryBeforeLimit(t *testing.T) {
	ctx := context.Background()
	subA := int64(10)
	subB := int64(20)
	annRepo := &announcementRepoStub{
		activeItems: []Announcement{
			{ID: 1, Status: AnnouncementStatusActive, SubsiteID: nil, ShowOnSubsites: false, Title: "Main Only"},
			{ID: 2, Status: AnnouncementStatusActive, SubsiteID: nil, ShowOnSubsites: true, Title: "Main Broadcast"},
			{ID: 3, Status: AnnouncementStatusActive, SubsiteID: &subA, Title: "Sub A"},
			{ID: 4, Status: AnnouncementStatusActive, SubsiteID: &subB, Title: "Sub B"},
		},
	}
	userRepo := &annStubUserRepo{
		users: []User{
			{ID: 1, SubsiteID: nil},
			{ID: 2, SubsiteID: &subA},
			{ID: 3, SubsiteID: &subB},
		},
	}
	subSvc := NewSubsiteService(&annStubSubsiteRepo{
		subsites: map[int64]*Subsite{
			subA: {ID: subA, Status: SubsiteStatusActive, ShowMainAnnouncements: true},
			subB: {ID: subB, Status: SubsiteStatusActive, ShowMainAnnouncements: false},
		},
	}, nil, nil, nil, nil, nil)
	svc := NewAnnouncementService(annRepo, &annStubReadRepo{}, userRepo, &annStubUserSubRepo{})
	svc.SetSubsiteService(subSvc)

	// Main-site user -> ListActiveForScope receives SubsiteID == 0
	gotMain, err := svc.ListForUser(ctx, 1, false)
	require.NoError(t, err)
	require.True(t, annRepo.scopedCalled)
	require.Equal(t, int64(0), annRepo.lastScope.SubsiteID)
	require.Len(t, gotMain, 2)

	// Subsite A user (show_main_announcements = true) -> receives SubsiteID=10, ShowMainAnnouncements=true
	gotA, err := svc.ListForUser(ctx, 2, false)
	require.NoError(t, err)
	require.Equal(t, AnnouncementActiveScope{SubsiteID: subA, ShowMainAnnouncements: true}, annRepo.lastScope)
	require.Len(t, gotA, 2)

	// Subsite B user (show_main_announcements = false) -> receives SubsiteID=20, ShowMainAnnouncements=false
	gotB, err := svc.ListForUser(ctx, 3, false)
	require.NoError(t, err)
	require.Equal(t, AnnouncementActiveScope{SubsiteID: subB, ShowMainAnnouncements: false}, annRepo.lastScope)
	require.Len(t, gotB, 1)
	require.Equal(t, int64(4), gotB[0].Announcement.ID)
}

func TestAnnouncementService_ListUserReadStatusIncludesSubsiteEligibility(t *testing.T) {
	ctx := context.Background()
	subA := int64(10)
	subB := int64(20)
	userRepo := &annStubUserRepo{
		users: []User{
			{ID: 1, Email: "main@example.test", Balance: 100, SubsiteID: nil},
			{ID: 2, Email: "suba@example.test", Balance: 100, SubsiteID: &subA},
			{ID: 3, Email: "subb@example.test", Balance: 100, SubsiteID: &subB},
		},
	}
	subSvc := NewSubsiteService(&annStubSubsiteRepo{
		subsites: map[int64]*Subsite{
			subA: {ID: subA, Status: SubsiteStatusActive, ShowMainAnnouncements: true},
			subB: {ID: subB, Status: SubsiteStatusActive, ShowMainAnnouncements: false},
		},
	}, nil, nil, nil, nil, nil)

	// Case 1: Main-site announcement with ShowOnSubsites=false -> only main user eligible
	annRepo := &announcementRepoStub{
		item: &Announcement{ID: 101, Status: AnnouncementStatusActive, SubsiteID: nil, ShowOnSubsites: false},
	}
	svc := NewAnnouncementService(annRepo, &annStubReadRepo{}, userRepo, &annStubUserSubRepo{})
	svc.SetSubsiteService(subSvc)
	rows, _, err := svc.ListUserReadStatus(ctx, 101, pagination.PaginationParams{Page: 1, PageSize: 20}, "")
	require.NoError(t, err)
	require.Len(t, rows, 3)
	require.True(t, rows[0].Eligible, "main user eligible for main-only announcement")
	require.False(t, rows[1].Eligible, "subsite A user NOT eligible for main-only announcement")
	require.False(t, rows[2].Eligible, "subsite B user NOT eligible for main-only announcement")

	// Case 2: Main-site broadcast (ShowOnSubsites=true) -> main + subsite A (show_main=true), NOT subsite B (show_main=false)
	annRepo.item = &Announcement{ID: 102, Status: AnnouncementStatusActive, SubsiteID: nil, ShowOnSubsites: true}
	rows, _, err = svc.ListUserReadStatus(ctx, 102, pagination.PaginationParams{Page: 1, PageSize: 20}, "")
	require.NoError(t, err)
	require.True(t, rows[0].Eligible)
	require.True(t, rows[1].Eligible)
	require.False(t, rows[2].Eligible)

	// Case 3: Subsite A announcement -> ONLY subsite A user eligible
	annRepo.item = &Announcement{ID: 103, Status: AnnouncementStatusActive, SubsiteID: &subA}
	rows, _, err = svc.ListUserReadStatus(ctx, 103, pagination.PaginationParams{Page: 1, PageSize: 20}, "")
	require.NoError(t, err)
	require.False(t, rows[0].Eligible)
	require.True(t, rows[1].Eligible)
	require.False(t, rows[2].Eligible)
}
