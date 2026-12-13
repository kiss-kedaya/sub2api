package announcement

import (
	"context"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
)

// Domain-local errors matching the shared ApplicationError wire codes so
// errors.Is checks match seamlessly across package boundaries.
var (
	ErrServiceUnavailable = infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "service temporarily unavailable")
	ErrUserNotFound       = infraerrors.NotFound("USER_NOT_FOUND", "user not found")
)

// UserAccount captures the minimal user fields required for announcement targeting and read status.
type UserAccount struct {
	ID        int64
	Email     string
	Username  string
	Balance   float64
	SubsiteID *int64
}

// UserListFilters mirrors the minimal user query filter fields used by announcement read-status reporting.
type UserListFilters struct {
	Search               string
	IncludeSubscriptions *bool
	IncludeAllowedGroups *bool
	IncludeLastUsedAt    *bool
}

// UserReader is the narrow user lookup port required by AnnouncementService.
type UserReader interface {
	GetByID(ctx context.Context, id int64) (*UserAccount, error)
	ListWithFilters(ctx context.Context, params pagination.PaginationParams, filters UserListFilters) ([]UserAccount, *pagination.PaginationResult, error)
}

// ActiveSubscription holds the minimal subscription group binding needed for announcement targeting.
type ActiveSubscription struct {
	GroupID int64
}

// UserSubscriptionReader is the narrow subscription lookup port required by AnnouncementService.
type UserSubscriptionReader interface {
	ListActiveByUserID(ctx context.Context, userID int64) ([]ActiveSubscription, error)
}

// UserSubActiveGroupBatchReader is an optional batch optimization on UserSubscriptionReader.
type UserSubActiveGroupBatchReader interface {
	ListActiveGroupIDsByUserIDs(ctx context.Context, userIDs []int64) (map[int64]map[int64]struct{}, error)
}

// SubsiteVisibilityChecker queries whether a subsite shows main-site broadcast announcements.
type SubsiteVisibilityChecker interface {
	ShouldShowMainAnnouncementsForSubsite(ctx context.Context, subsiteID int64) bool
}

// SubsiteTenantInfo captures the minimal tenant fields read from request context.
type SubsiteTenantInfo struct {
	ID                    int64
	Active                bool
	ShowMainAnnouncements *bool
}

// ShouldShowMainAnnouncements returns whether this tenant displays main-site broadcast announcements.
func (t *SubsiteTenantInfo) ShouldShowMainAnnouncements() bool {
	if t == nil || t.ShowMainAnnouncements == nil {
		return true
	}
	return *t.ShowMainAnnouncements
}

// RuntimeHooks injects host-level tenant context extraction so package announcement
// stays decoupled from package service.
type RuntimeHooks struct {
	ResolveTenant func(ctx context.Context) (*SubsiteTenantInfo, bool)
}

// SetRuntimeHooks attaches optional host runtime hooks to AnnouncementService.
func (s *AnnouncementService) SetRuntimeHooks(hooks RuntimeHooks) {
	if s == nil {
		return
	}
	s.hooks = hooks
}

func (s *AnnouncementService) resolveTenant(ctx context.Context) (*SubsiteTenantInfo, bool) {
	if s != nil && s.hooks.ResolveTenant != nil {
		return s.hooks.ResolveTenant(ctx)
	}
	return nil, false
}

// isJSONTimeInRange rejects dates that PostgreSQL can store but time.Time cannot
// serialize in API responses. Nil represents an unset schedule or expiry.
func isJSONTimeInRange(value *time.Time) bool {
	return value == nil || (value.Year() >= 0 && value.Year() <= 9999)
}
