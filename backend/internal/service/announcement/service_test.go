package announcement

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
		if MatchesScope(scope, a) {
			out = append(out, a)
		}
	}
	return out, nil
}

type annStubUserRepo struct {
	users []UserAccount
}

func (r *annStubUserRepo) GetByID(_ context.Context, id int64) (*UserAccount, error) {
	for i := range r.users {
		if r.users[i].ID == id {
			cp := r.users[i]
			return &cp, nil
		}
	}
	return nil, ErrUserNotFound
}

func (r *annStubUserRepo) ListWithFilters(_ context.Context, params pagination.PaginationParams, _ UserListFilters) ([]UserAccount, *pagination.PaginationResult, error) {
	return r.users, &pagination.PaginationResult{Total: int64(len(r.users)), Page: params.Page, PageSize: params.PageSize}, nil
}

type annStubUserSubRepo struct{}

func (*annStubUserSubRepo) ListActiveByUserID(context.Context, int64) ([]ActiveSubscription, error) {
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

type annStubSubsiteVisibility map[int64]bool

func (m annStubSubsiteVisibility) ShouldShowMainAnnouncementsForSubsite(_ context.Context, subsiteID int64) bool {
	return m[subsiteID]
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
		users: []UserAccount{
			{ID: 1, SubsiteID: nil},
			{ID: 2, SubsiteID: &subA},
			{ID: 3, SubsiteID: &subB},
		},
	}
	svc := NewAnnouncementService(annRepo, &annStubReadRepo{}, userRepo, &annStubUserSubRepo{})
	svc.SetSubsiteVisibilityChecker(annStubSubsiteVisibility{
		subA: true,
		subB: false,
	})

	// Main-site user -> ListActiveForScope receives SubsiteID == 0 and sees main announcements only
	gotMain, err := svc.ListForUser(ctx, 1, false)
	require.NoError(t, err)
	require.True(t, annRepo.scopedCalled)
	require.Equal(t, int64(0), annRepo.lastScope.SubsiteID)
	require.Len(t, gotMain, 2)

	// Subsite A user -> strictly isolated to Subsite A (never sees main announcements even if ShowOnSubsites=true)
	gotA, err := svc.ListForUser(ctx, 2, false)
	require.NoError(t, err)
	require.Equal(t, AnnouncementActiveScope{SubsiteID: subA, ShowMainAnnouncements: false}, annRepo.lastScope)
	require.Len(t, gotA, 1)
	require.Equal(t, int64(3), gotA[0].Announcement.ID)

	// Subsite B user -> strictly isolated to Subsite B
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
		users: []UserAccount{
			{ID: 1, Email: "main@example.test", Balance: 100, SubsiteID: nil},
			{ID: 2, Email: "suba@example.test", Balance: 100, SubsiteID: &subA},
			{ID: 3, Email: "subb@example.test", Balance: 100, SubsiteID: &subB},
		},
	}
	subVisibility := annStubSubsiteVisibility{
		subA: true,
		subB: false,
	}

	// Case 1: Main-site announcement with ShowOnSubsites=false -> only main user eligible
	annRepo := &announcementRepoStub{
		item: &Announcement{ID: 101, Status: AnnouncementStatusActive, SubsiteID: nil, ShowOnSubsites: false},
	}
	svc := NewAnnouncementService(annRepo, &annStubReadRepo{}, userRepo, &annStubUserSubRepo{})
	svc.SetSubsiteVisibilityChecker(subVisibility)
	rows, _, err := svc.ListUserReadStatus(ctx, 101, pagination.PaginationParams{Page: 1, PageSize: 20}, "")
	require.NoError(t, err)
	require.Len(t, rows, 3)
	require.True(t, rows[0].Eligible, "main user eligible for main-only announcement")
	require.False(t, rows[1].Eligible, "subsite A user NOT eligible for main-only announcement")
	require.False(t, rows[2].Eligible, "subsite B user NOT eligible for main-only announcement")

	// Case 2: Main-site announcement with legacy ShowOnSubsites=true -> still ONLY main user eligible (strict isolation)
	annRepo.item = &Announcement{ID: 102, Status: AnnouncementStatusActive, SubsiteID: nil, ShowOnSubsites: true}
	rows, _, err = svc.ListUserReadStatus(ctx, 102, pagination.PaginationParams{Page: 1, PageSize: 20}, "")
	require.NoError(t, err)
	require.True(t, rows[0].Eligible)
	require.False(t, rows[1].Eligible)
	require.False(t, rows[2].Eligible)

	// Case 3: Subsite A announcement -> ONLY subsite A user eligible
	annRepo.item = &Announcement{ID: 103, Status: AnnouncementStatusActive, SubsiteID: &subA}
	rows, _, err = svc.ListUserReadStatus(ctx, 103, pagination.PaginationParams{Page: 1, PageSize: 20}, "")
	require.NoError(t, err)
	require.False(t, rows[0].Eligible)
	require.True(t, rows[1].Eligible)
	require.False(t, rows[2].Eligible)
}

type annMemoryReadRepo struct {
	reads         map[int64]map[int64]time.Time // userID -> announcementID -> readAt
	singleCalls   int
	batchCalls    int
	supportsBatch bool
}

func newAnnMemoryReadRepo(supportsBatch bool) *annMemoryReadRepo {
	return &annMemoryReadRepo{
		reads:         make(map[int64]map[int64]time.Time),
		supportsBatch: supportsBatch,
	}
}

func (r *annMemoryReadRepo) record(userID, announcementID int64, readAt time.Time) {
	if r.reads[userID] == nil {
		r.reads[userID] = make(map[int64]time.Time)
	}
	if _, exists := r.reads[userID][announcementID]; !exists {
		r.reads[userID][announcementID] = readAt
	}
}

func (r *annMemoryReadRepo) MarkRead(_ context.Context, announcementID, userID int64, readAt time.Time) error {
	r.singleCalls++
	r.record(userID, announcementID, readAt)
	return nil
}

func (r *annMemoryReadRepo) GetReadMapByUser(_ context.Context, userID int64, announcementIDs []int64) (map[int64]time.Time, error) {
	out := make(map[int64]time.Time)
	userReads := r.reads[userID]
	for _, id := range announcementIDs {
		if ts, ok := userReads[id]; ok {
			out[id] = ts
		}
	}
	return out, nil
}

func (r *annMemoryReadRepo) GetReadMapByUsers(_ context.Context, announcementID int64, userIDs []int64) (map[int64]time.Time, error) {
	out := make(map[int64]time.Time)
	for _, uid := range userIDs {
		if ts, ok := r.reads[uid][announcementID]; ok {
			out[uid] = ts
		}
	}
	return out, nil
}

func (r *annMemoryReadRepo) CountByAnnouncementID(_ context.Context, announcementID int64) (int64, error) {
	var cnt int64
	for _, m := range r.reads {
		if _, ok := m[announcementID]; ok {
			cnt++
		}
	}
	return cnt, nil
}

type annMemoryBatchReadRepo struct {
	*annMemoryReadRepo
}

func (r *annMemoryBatchReadRepo) MarkReadBatch(_ context.Context, userID int64, announcementIDs []int64, readAt time.Time) error {
	r.batchCalls++
	for _, id := range announcementIDs {
		r.record(userID, id, readAt)
	}
	return nil
}

func TestAnnouncementService_MarkAllRead_TenantIsolationAndOver20(t *testing.T) {
	ctx := context.Background()
	subA := int64(10)
	subB := int64(20)
	past := time.Now().Add(-time.Hour)

	activeItems := make([]Announcement, 0, 60)
	// 25 eligible main-site announcements (exceeds frontend 20-item timeline slice)
	for i := int64(1); i <= 25; i++ {
		activeItems = append(activeItems, Announcement{
			ID:             i,
			Status:         AnnouncementStatusActive,
			SubsiteID:      nil,
			ShowOnSubsites: i%2 == 0, // even legacy flag must NEVER leak to subsites
			Title:          "Main Notice",
		})
	}
	// Non-eligible main-site announcements (draft, expired, unmatched balance targeting)
	activeItems = append(activeItems,
		Announcement{ID: 1001, Status: AnnouncementStatusDraft, SubsiteID: nil, Title: "Draft"},
		Announcement{ID: 1002, Status: AnnouncementStatusActive, SubsiteID: nil, EndsAt: &past, Title: "Expired"},
		Announcement{
			ID:        1003,
			Status:    AnnouncementStatusActive,
			SubsiteID: nil,
			Title:     "High Balance Only",
			Targeting: AnnouncementTargeting{
				AnyOf: []AnnouncementConditionGroup{
					{AllOf: []AnnouncementCondition{{Type: AnnouncementConditionTypeBalance, Operator: AnnouncementOperatorGTE, Value: 500}}},
				},
			},
		},
	)
	// 25 active Subsite A announcements
	for i := int64(101); i <= 125; i++ {
		activeItems = append(activeItems, Announcement{
			ID:        i,
			Status:    AnnouncementStatusActive,
			SubsiteID: &subA,
			Title:     "Subsite A Notice",
		})
	}
	// 5 active Subsite B announcements
	for i := int64(201); i <= 205; i++ {
		activeItems = append(activeItems, Announcement{
			ID:        i,
			Status:    AnnouncementStatusActive,
			SubsiteID: &subB,
			Title:     "Subsite B Notice",
		})
	}

	annRepo := &announcementRepoStub{activeItems: activeItems}
	userRepo := &annStubUserRepo{
		users: []UserAccount{
			{ID: 1, Balance: 100, SubsiteID: nil},
			{ID: 2, Balance: 100, SubsiteID: &subA},
			{ID: 3, Balance: 100, SubsiteID: &subB},
		},
	}
	batchReadRepo := &annMemoryBatchReadRepo{annMemoryReadRepo: newAnnMemoryReadRepo(true)}
	svc := NewAnnouncementService(annRepo, batchReadRepo, userRepo, &annStubUserSubRepo{})
	svc.SetSubsiteVisibilityChecker(annStubSubsiteVisibility{subA: true, subB: true})

	// 1. Main-site user marks all read: all 25 eligible main announcements marked in 1 batch,
	//    ZERO subsite or ineligible announcements marked, unread drops 25 -> 0.
	total, unread, err := svc.SummaryForUser(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, 25, total)
	require.Equal(t, 25, unread)

	require.NoError(t, svc.MarkAllRead(ctx, 1))
	require.Equal(t, 1, batchReadRepo.batchCalls)
	require.Equal(t, 0, batchReadRepo.singleCalls)
	require.Len(t, batchReadRepo.reads[1], 25)
	for i := int64(1); i <= 25; i++ {
		require.Contains(t, batchReadRepo.reads[1], i)
	}
	require.NotContains(t, batchReadRepo.reads[1], int64(1001))
	require.NotContains(t, batchReadRepo.reads[1], int64(1002))
	require.NotContains(t, batchReadRepo.reads[1], int64(1003))
	require.NotContains(t, batchReadRepo.reads[1], int64(101))
	require.NotContains(t, batchReadRepo.reads[1], int64(201))

	total, unread, err = svc.SummaryForUser(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, 25, total)
	require.Equal(t, 0, unread)

	// Calling MarkAllRead again is a no-op (no extra writes).
	require.NoError(t, svc.MarkAllRead(ctx, 1))
	require.Equal(t, 1, batchReadRepo.batchCalls)

	// 2. Subsite A user marks all read: ONLY Subsite A's 25 announcements marked, NEVER main or Subsite B.
	total, unread, err = svc.SummaryForUser(ctx, 2)
	require.NoError(t, err)
	require.Equal(t, 25, total)
	require.Equal(t, 25, unread)

	require.NoError(t, svc.MarkAllRead(ctx, 2))
	require.Len(t, batchReadRepo.reads[2], 25)
	for i := int64(101); i <= 125; i++ {
		require.Contains(t, batchReadRepo.reads[2], i)
	}
	require.NotContains(t, batchReadRepo.reads[2], int64(1))
	require.NotContains(t, batchReadRepo.reads[2], int64(2))
	require.NotContains(t, batchReadRepo.reads[2], int64(201))

	total, unread, err = svc.SummaryForUser(ctx, 2)
	require.NoError(t, err)
	require.Equal(t, 25, total)
	require.Equal(t, 0, unread)

	// 3. Main-site user browsing an active Subsite B host: ONLY Subsite B's 5 announcements marked.
	type tenantCtxKey struct{}
	svc.SetRuntimeHooks(RuntimeHooks{
		ResolveTenant: func(c context.Context) (*SubsiteTenantInfo, bool) {
			info, ok := c.Value(tenantCtxKey{}).(*SubsiteTenantInfo)
			return info, ok && info != nil
		},
	})
	subBHostCtx := context.WithValue(ctx, tenantCtxKey{}, &SubsiteTenantInfo{ID: subB, Active: true})
	// Use a fresh main user (id=4) so reads are cleanly isolated from user 1 above.
	userRepo.users = append(userRepo.users, UserAccount{ID: 4, Balance: 100, SubsiteID: nil})
	require.NoError(t, svc.MarkAllRead(subBHostCtx, 4))
	require.Len(t, batchReadRepo.reads[4], 5)
	for i := int64(201); i <= 205; i++ {
		require.Contains(t, batchReadRepo.reads[4], i)
	}
	require.NotContains(t, batchReadRepo.reads[4], int64(1))
	require.NotContains(t, batchReadRepo.reads[4], int64(101))
}

func TestAnnouncementService_MarkAllRead_FallsBackWithoutBatchRepo(t *testing.T) {
	ctx := context.Background()
	annRepo := &announcementRepoStub{
		activeItems: []Announcement{
			{ID: 1, Status: AnnouncementStatusActive, Title: "First"},
			{ID: 2, Status: AnnouncementStatusActive, Title: "Second"},
		},
	}
	userRepo := &annStubUserRepo{
		users: []UserAccount{{ID: 9, Balance: 10}},
	}
	singleReadRepo := newAnnMemoryReadRepo(false)
	svc := NewAnnouncementService(annRepo, singleReadRepo, userRepo, &annStubUserSubRepo{})

	require.NoError(t, svc.MarkAllRead(ctx, 9))
	require.Equal(t, 2, singleReadRepo.singleCalls)
	require.Contains(t, singleReadRepo.reads[9], int64(1))
	require.Contains(t, singleReadRepo.reads[9], int64(2))

	_, unread, err := svc.SummaryForUser(ctx, 9)
	require.NoError(t, err)
	require.Equal(t, 0, unread)
}
