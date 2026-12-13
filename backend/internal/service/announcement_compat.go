package service

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service/announcement"
)

// Vertical subpackage compatibility aliases: all announcement domain logic lives
// in internal/service/announcement while preserving 100% source compatibility for
// existing callers in handler, repository, wire, and sibling services.
const (
	AnnouncementStatusDraft    = announcement.AnnouncementStatusDraft
	AnnouncementStatusActive   = announcement.AnnouncementStatusActive
	AnnouncementStatusArchived = announcement.AnnouncementStatusArchived

	AnnouncementNotifyModeSilent = announcement.AnnouncementNotifyModeSilent
	AnnouncementNotifyModePopup  = announcement.AnnouncementNotifyModePopup

	AnnouncementConditionTypeSubscription = announcement.AnnouncementConditionTypeSubscription
	AnnouncementConditionTypeBalance      = announcement.AnnouncementConditionTypeBalance

	AnnouncementOperatorIn  = announcement.AnnouncementOperatorIn
	AnnouncementOperatorGT  = announcement.AnnouncementOperatorGT
	AnnouncementOperatorGTE = announcement.AnnouncementOperatorGTE
	AnnouncementOperatorLT  = announcement.AnnouncementOperatorLT
	AnnouncementOperatorLTE = announcement.AnnouncementOperatorLTE
	AnnouncementOperatorEQ  = announcement.AnnouncementOperatorEQ

	UserAnnouncementPopupLimit = announcement.UserAnnouncementPopupLimit
)

var (
	ErrAnnouncementNotFound          = announcement.ErrAnnouncementNotFound
	ErrAnnouncementInvalidTarget     = announcement.ErrAnnouncementInvalidTarget
	ErrAnnouncementNilInput          = announcement.ErrAnnouncementNilInput
	ErrAnnouncementInvalidTitle      = announcement.ErrAnnouncementInvalidTitle
	ErrAnnouncementContentRequired   = announcement.ErrAnnouncementContentRequired
	ErrAnnouncementInvalidStatus     = announcement.ErrAnnouncementInvalidStatus
	ErrAnnouncementInvalidNotifyMode = announcement.ErrAnnouncementInvalidNotifyMode
	ErrAnnouncementInvalidSchedule   = announcement.ErrAnnouncementInvalidSchedule
)

type (
	AnnouncementTargeting              = announcement.AnnouncementTargeting
	AnnouncementConditionGroup         = announcement.AnnouncementConditionGroup
	AnnouncementCondition              = announcement.AnnouncementCondition
	Announcement                       = announcement.Announcement
	AnnouncementListFilters            = announcement.AnnouncementListFilters
	AnnouncementActiveScope            = announcement.AnnouncementActiveScope
	AnnouncementRepository             = announcement.AnnouncementRepository
	SubsiteBatchAnnouncementRepository = announcement.SubsiteBatchAnnouncementRepository
	AnnouncementReadRepository         = announcement.AnnouncementReadRepository
	CreateAnnouncementInput            = announcement.CreateAnnouncementInput
	UpdateAnnouncementInput            = announcement.UpdateAnnouncementInput
	UserAnnouncement                   = announcement.UserAnnouncement
	AnnouncementUserReadStatus         = announcement.AnnouncementUserReadStatus
)

func isValidAnnouncementStatus(status string) bool {
	return announcement.IsValidStatus(status)
}

func announcementMatchesScope(scope AnnouncementActiveScope, a Announcement) bool {
	return announcement.MatchesScope(scope, a)
}

func announcementTenantFromContext(ctx context.Context) (*announcement.SubsiteTenantInfo, bool) {
	tenant, ok := SubsiteTenantFromContext(ctx)
	if !ok || tenant == nil {
		return nil, false
	}
	return &announcement.SubsiteTenantInfo{
		ID:                    tenant.ID,
		Active:                tenant.IsActive(),
		ShowMainAnnouncements: tenant.ShowMainAnnouncements,
	}, true
}

func toAnnouncementUserAccount(u *User) *announcement.UserAccount {
	if u == nil {
		return nil
	}
	return &announcement.UserAccount{
		ID:        u.ID,
		Email:     u.Email,
		Username:  u.Username,
		Balance:   u.Balance,
		SubsiteID: u.SubsiteID,
	}
}

func announcementVisibleForUserSubsite(ctx context.Context, user *User, a Announcement) bool {
	tenant, _ := announcementTenantFromContext(ctx)
	return announcement.VisibleForUserSubsite(tenant, toAnnouncementUserAccount(user), a)
}

type announcementUserRepoAdapter struct {
	repo UserRepository
}

func (a *announcementUserRepoAdapter) GetByID(ctx context.Context, id int64) (*announcement.UserAccount, error) {
	u, err := a.repo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return toAnnouncementUserAccount(u), nil
}

func (a *announcementUserRepoAdapter) ListWithFilters(
	ctx context.Context,
	params pagination.PaginationParams,
	filters announcement.UserListFilters,
) ([]announcement.UserAccount, *pagination.PaginationResult, error) {
	users, page, err := a.repo.ListWithFilters(ctx, params, UserListFilters{
		Search:               filters.Search,
		IncludeSubscriptions: filters.IncludeSubscriptions,
		IncludeAllowedGroups: filters.IncludeAllowedGroups,
		IncludeLastUsedAt:    filters.IncludeLastUsedAt,
	})
	if err != nil {
		return nil, nil, err
	}
	out := make([]announcement.UserAccount, len(users))
	for i := range users {
		out[i] = *toAnnouncementUserAccount(&users[i])
	}
	return out, page, nil
}

type announcementUserSubRepoAdapter struct {
	repo UserSubscriptionRepository
}

func (a *announcementUserSubRepoAdapter) ListActiveByUserID(ctx context.Context, userID int64) ([]announcement.ActiveSubscription, error) {
	subs, err := a.repo.ListActiveByUserID(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]announcement.ActiveSubscription, len(subs))
	for i := range subs {
		out[i] = announcement.ActiveSubscription{GroupID: subs[i].GroupID}
	}
	return out, nil
}

type announcementUserSubBatchRepoAdapter struct {
	announcementUserSubRepoAdapter
	batch announcement.UserSubActiveGroupBatchReader
}

func (a *announcementUserSubBatchRepoAdapter) ListActiveGroupIDsByUserIDs(ctx context.Context, userIDs []int64) (map[int64]map[int64]struct{}, error) {
	return a.batch.ListActiveGroupIDsByUserIDs(ctx, userIDs)
}

func wrapAnnouncementUserSubRepo(repo UserSubscriptionRepository) announcement.UserSubscriptionReader {
	if repo == nil {
		return nil
	}
	base := announcementUserSubRepoAdapter{repo: repo}
	if batch, ok := repo.(announcement.UserSubActiveGroupBatchReader); ok {
		return &announcementUserSubBatchRepoAdapter{
			announcementUserSubRepoAdapter: base,
			batch:                          batch,
		}
	}
	return &base
}

// AnnouncementService wraps announcement.AnnouncementService while keeping
// package-level source compatibility for existing callers and tests.
type AnnouncementService struct {
	*announcement.AnnouncementService
}

// NewAnnouncementService constructs an AnnouncementService backed by internal/service/announcement.
func NewAnnouncementService(
	announcementRepo AnnouncementRepository,
	readRepo AnnouncementReadRepository,
	userRepo UserRepository,
	userSubRepo UserSubscriptionRepository,
) *AnnouncementService {
	var users announcement.UserReader
	if userRepo != nil {
		users = &announcementUserRepoAdapter{repo: userRepo}
	}
	inner := announcement.NewAnnouncementService(
		announcementRepo,
		readRepo,
		users,
		wrapAnnouncementUserSubRepo(userSubRepo),
	)
	inner.SetRuntimeHooks(announcement.RuntimeHooks{
		ResolveTenant: announcementTenantFromContext,
	})
	return &AnnouncementService{AnnouncementService: inner}
}

// SetSubsiteService attaches SubsiteService so per-subsite show_main_announcements
// preferences are enforced even when a subsite user browses via the main domain.
func (s *AnnouncementService) SetSubsiteService(subsiteService *SubsiteService) {
	if s == nil || s.AnnouncementService == nil {
		return
	}
	if subsiteService == nil {
		s.SetSubsiteVisibilityChecker(nil)
		return
	}
	s.SetSubsiteVisibilityChecker(subsiteService)
}

func (s *AnnouncementService) announcementVisibleForUser(ctx context.Context, user *User, a Announcement) bool {
	if s == nil || s.AnnouncementService == nil {
		return announcementVisibleForUserSubsite(ctx, user, a)
	}
	return s.IsVisibleForUser(ctx, toAnnouncementUserAccount(user), a)
}

// BatchUpdateStatusForSubsite delegates to announcement.AnnouncementService with nil-receiver safety.
func (s *AnnouncementService) BatchUpdateStatusForSubsite(ctx context.Context, subsiteID, actorID int64, ids []int64, status string) ([]int64, error) {
	if s == nil || s.AnnouncementService == nil {
		return nil, ErrServiceUnavailable
	}
	return s.AnnouncementService.BatchUpdateStatusForSubsite(ctx, subsiteID, actorID, ids, status)
}

// BatchDeleteForSubsite delegates to announcement.AnnouncementService with nil-receiver safety.
func (s *AnnouncementService) BatchDeleteForSubsite(ctx context.Context, subsiteID int64, ids []int64) ([]int64, error) {
	if s == nil || s.AnnouncementService == nil {
		return nil, ErrServiceUnavailable
	}
	return s.AnnouncementService.BatchDeleteForSubsite(ctx, subsiteID, ids)
}
