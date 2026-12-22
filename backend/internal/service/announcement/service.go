package announcement

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
)

type AnnouncementService struct {
	announcementRepo  AnnouncementRepository
	readRepo          AnnouncementReadRepository
	userRepo          UserReader
	userSubRepo       UserSubscriptionReader
	subsiteVisibility SubsiteVisibilityChecker
	hooks             RuntimeHooks
}

func NewAnnouncementService(
	announcementRepo AnnouncementRepository,
	readRepo AnnouncementReadRepository,
	userRepo UserReader,
	userSubRepo UserSubscriptionReader,
) *AnnouncementService {
	return &AnnouncementService{
		announcementRepo: announcementRepo,
		readRepo:         readRepo,
		userRepo:         userRepo,
		userSubRepo:      userSubRepo,
	}
}

// SetSubsiteVisibilityChecker attaches a subsite visibility reader so per-subsite
// show_main_announcements preferences are enforced even when a subsite user browses via the main domain.
func (s *AnnouncementService) SetSubsiteVisibilityChecker(checker SubsiteVisibilityChecker) {
	if s == nil {
		return
	}
	s.subsiteVisibility = checker
}

type CreateAnnouncementInput struct {
	Title          string
	Content        string
	Status         string
	NotifyMode     string
	Targeting      AnnouncementTargeting
	StartsAt       *time.Time
	EndsAt         *time.Time
	ActorID        *int64 // 管理员用户ID
	SubsiteID      *int64
	ShowOnSubsites bool
}

type UpdateAnnouncementInput struct {
	Title          *string
	Content        *string
	Status         *string
	NotifyMode     *string
	Targeting      *AnnouncementTargeting
	StartsAt       **time.Time
	EndsAt         **time.Time
	ActorID        *int64 // 管理员用户ID
	ShowOnSubsites *bool
}

type UserAnnouncement struct {
	Announcement Announcement
	ReadAt       *time.Time
}

type AnnouncementUserReadStatus struct {
	UserID   int64      `json:"user_id"`
	Email    string     `json:"email"`
	Username string     `json:"username"`
	Balance  float64    `json:"balance"`
	Eligible bool       `json:"eligible"`
	ReadAt   *time.Time `json:"read_at,omitempty"`
}

func (s *AnnouncementService) Create(ctx context.Context, input *CreateAnnouncementInput) (*Announcement, error) {
	if input == nil {
		return nil, ErrAnnouncementNilInput
	}

	if !isJSONTimeInRange(input.StartsAt) || !isJSONTimeInRange(input.EndsAt) {
		return nil, ErrAnnouncementInvalidSchedule
	}

	title := strings.TrimSpace(input.Title)
	content := strings.TrimSpace(input.Content)
	if title == "" || len(title) > 200 {
		return nil, ErrAnnouncementInvalidTitle
	}
	if content == "" {
		return nil, ErrAnnouncementContentRequired
	}

	status := strings.TrimSpace(input.Status)
	if status == "" {
		status = AnnouncementStatusDraft
	}
	if !IsValidStatus(status) {
		return nil, ErrAnnouncementInvalidStatus
	}

	targeting, err := domain.AnnouncementTargeting(input.Targeting).NormalizeAndValidate()
	if err != nil {
		return nil, err
	}

	notifyMode := strings.TrimSpace(input.NotifyMode)
	if notifyMode == "" {
		notifyMode = AnnouncementNotifyModeSilent
	}
	if !IsValidNotifyMode(notifyMode) {
		return nil, ErrAnnouncementInvalidNotifyMode
	}

	if input.StartsAt != nil && input.EndsAt != nil {
		if !input.StartsAt.Before(*input.EndsAt) {
			return nil, ErrAnnouncementInvalidSchedule
		}
	}

	a := &Announcement{
		Title:          title,
		Content:        content,
		Status:         status,
		NotifyMode:     notifyMode,
		Targeting:      targeting,
		StartsAt:       input.StartsAt,
		EndsAt:         input.EndsAt,
		SubsiteID:      input.SubsiteID,
		ShowOnSubsites: false,
	}
	if input.ActorID != nil && *input.ActorID > 0 {
		a.CreatedBy = input.ActorID
		a.UpdatedBy = input.ActorID
	}

	if err := s.announcementRepo.Create(ctx, a); err != nil {
		return nil, fmt.Errorf("create announcement: %w", err)
	}
	return a, nil
}

func (s *AnnouncementService) Update(ctx context.Context, id int64, input *UpdateAnnouncementInput) (*Announcement, error) {
	if input == nil {
		return nil, ErrAnnouncementNilInput
	}

	if (input.StartsAt != nil && !isJSONTimeInRange(*input.StartsAt)) ||
		(input.EndsAt != nil && !isJSONTimeInRange(*input.EndsAt)) {
		return nil, ErrAnnouncementInvalidSchedule
	}

	a, err := s.announcementRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}

	if input.Title != nil {
		title := strings.TrimSpace(*input.Title)
		if title == "" || len(title) > 200 {
			return nil, ErrAnnouncementInvalidTitle
		}
		a.Title = title
	}
	if input.Content != nil {
		content := strings.TrimSpace(*input.Content)
		if content == "" {
			return nil, ErrAnnouncementContentRequired
		}
		a.Content = content
	}
	if input.Status != nil {
		status := strings.TrimSpace(*input.Status)
		if !IsValidStatus(status) {
			return nil, ErrAnnouncementInvalidStatus
		}
		a.Status = status
	}

	if input.NotifyMode != nil {
		notifyMode := strings.TrimSpace(*input.NotifyMode)
		if !IsValidNotifyMode(notifyMode) {
			return nil, ErrAnnouncementInvalidNotifyMode
		}
		a.NotifyMode = notifyMode
	}

	if input.Targeting != nil {
		targeting, err := domain.AnnouncementTargeting(*input.Targeting).NormalizeAndValidate()
		if err != nil {
			return nil, err
		}
		a.Targeting = targeting
	}

	if input.StartsAt != nil {
		a.StartsAt = *input.StartsAt
	}
	if input.EndsAt != nil {
		a.EndsAt = *input.EndsAt
	}
	// Main-site announcements are strictly isolated from subsites.
	a.ShowOnSubsites = false

	if a.StartsAt != nil && a.EndsAt != nil {
		if !a.StartsAt.Before(*a.EndsAt) {
			return nil, ErrAnnouncementInvalidSchedule
		}
	}

	if input.ActorID != nil && *input.ActorID > 0 {
		a.UpdatedBy = input.ActorID
	}

	if err := s.announcementRepo.Update(ctx, a); err != nil {
		return nil, fmt.Errorf("update announcement: %w", err)
	}
	return a, nil
}

func (s *AnnouncementService) Delete(ctx context.Context, id int64) error {
	if err := s.announcementRepo.Delete(ctx, id); err != nil {
		return fmt.Errorf("delete announcement: %w", err)
	}
	return nil
}

func (s *AnnouncementService) GetByID(ctx context.Context, id int64) (*Announcement, error) {
	return s.announcementRepo.GetByID(ctx, id)
}

func (s *AnnouncementService) List(ctx context.Context, params pagination.PaginationParams, filters AnnouncementListFilters) ([]Announcement, *pagination.PaginationResult, error) {
	return s.announcementRepo.List(ctx, params, filters)
}

// visibleForUser resolves the announcements a user may see plus their read map.
// The list, the popup bootstrap, the unread summary, the detail view and
// mark-all-read all go through it so the tenant and targeting rules live in
// exactly one place.
func (s *AnnouncementService) visibleForUser(ctx context.Context, userID int64) ([]Announcement, map[int64]time.Time, error) {
	return s.visibleForUserAt(ctx, userID, time.Now())
}

func (s *AnnouncementService) visibleForUserAt(ctx context.Context, userID int64, now time.Time) ([]Announcement, map[int64]time.Time, error) {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return nil, nil, fmt.Errorf("get user: %w", err)
	}

	scope := s.resolveAnnouncementScopeForUser(ctx, user)
	anns, err := s.announcementRepo.ListActiveForScope(ctx, now, scope)
	if err != nil {
		return nil, nil, fmt.Errorf("list active announcements: %w", err)
	}

	needSubs := false
	for i := range anns {
		if anns[i].IsActiveAt(now) && MatchesScope(scope, anns[i]) && domain.AnnouncementTargeting(anns[i].Targeting).NeedsActiveSubscriptions() {
			needSubs = true
			break
		}
	}

	var activeGroupIDs map[int64]struct{}
	if needSubs {
		if s.userSubRepo == nil {
			return nil, nil, ErrServiceUnavailable
		}
		activeSubs, err := s.userSubRepo.ListActiveByUserID(ctx, userID)
		if err != nil {
			return nil, nil, fmt.Errorf("list active subscriptions: %w", err)
		}
		activeGroupIDs = make(map[int64]struct{}, len(activeSubs))
		for i := range activeSubs {
			activeGroupIDs[activeSubs[i].GroupID] = struct{}{}
		}
	}

	visible := make([]Announcement, 0, len(anns))
	ids := make([]int64, 0, len(anns))
	for i := range anns {
		a := anns[i]
		if !a.IsActiveAt(now) {
			continue
		}
		if !MatchesScope(scope, a) {
			continue
		}
		if !a.Targeting.Matches(user.Balance, activeGroupIDs) {
			continue
		}
		visible = append(visible, a)
		ids = append(ids, a.ID)
	}

	if len(visible) == 0 {
		return visible, map[int64]time.Time{}, nil
	}

	readMap, err := s.readRepo.GetReadMapByUser(ctx, userID, ids)
	if err != nil {
		return nil, nil, fmt.Errorf("get read map: %w", err)
	}
	return visible, readMap, nil
}

// SummaryForUser returns the badge counts only, so the first paint never has to
// download announcement bodies or the full timeline.
func (s *AnnouncementService) SummaryForUser(ctx context.Context, userID int64) (total int, unread int, err error) {
	visible, readMap, err := s.visibleForUser(ctx, userID)
	if err != nil {
		return 0, 0, err
	}
	for i := range visible {
		if _, read := readMap[visible[i].ID]; !read {
			unread++
		}
	}
	return len(visible), unread, nil
}

// UserAnnouncementPopupLimit caps the popup bootstrap payload. Unread popups are
// rare, and the client acknowledges them one at a time.
const UserAnnouncementPopupLimit = 5

// PopupsForUser returns the unread popup announcements with their bodies, newest
// first. It is the only first-paint call that carries content, and it is bounded.
func (s *AnnouncementService) PopupsForUser(ctx context.Context, userID int64) ([]UserAnnouncement, error) {
	visible, readMap, err := s.visibleForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]UserAnnouncement, 0, UserAnnouncementPopupLimit)
	for i := range visible {
		a := visible[i]
		if a.NotifyMode != AnnouncementNotifyModePopup {
			continue
		}
		if _, read := readMap[a.ID]; read {
			continue
		}
		out = append(out, UserAnnouncement{Announcement: a})
		if len(out) >= UserAnnouncementPopupLimit {
			break
		}
	}
	return out, nil
}

// GetForUser returns one visible announcement with its body.
func (s *AnnouncementService) GetForUser(ctx context.Context, userID, announcementID int64) (*UserAnnouncement, error) {
	if announcementID <= 0 {
		return nil, ErrAnnouncementNotFound
	}
	visible, readMap, err := s.visibleForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	for i := range visible {
		if visible[i].ID != announcementID {
			continue
		}
		out := &UserAnnouncement{Announcement: visible[i]}
		if readAt, ok := readMap[announcementID]; ok {
			t := readAt
			out.ReadAt = &t
		}
		return out, nil
	}
	return nil, ErrAnnouncementNotFound
}

func (s *AnnouncementService) ListForUser(ctx context.Context, userID int64, unreadOnly bool) ([]UserAnnouncement, error) {
	visible, readMap, err := s.visibleForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(visible) == 0 {
		return []UserAnnouncement{}, nil
	}

	out := make([]UserAnnouncement, 0, len(visible))
	for i := range visible {
		a := visible[i]
		readAt, ok := readMap[a.ID]
		if unreadOnly && ok {
			continue
		}
		var ptr *time.Time
		if ok {
			t := readAt
			ptr = &t
		}
		out = append(out, UserAnnouncement{
			Announcement: a,
			ReadAt:       ptr,
		})
	}

	// 未读优先、同状态按创建时间倒序
	sort.Slice(out, func(i, j int) bool {
		ai, aj := out[i], out[j]
		if (ai.ReadAt == nil) != (aj.ReadAt == nil) {
			return ai.ReadAt == nil
		}
		return ai.Announcement.ID > aj.Announcement.ID
	})

	return out, nil
}

func (s *AnnouncementService) MarkRead(ctx context.Context, userID, announcementID int64) error {
	// 安全：仅允许标记当前用户“可见”的公告
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return fmt.Errorf("get user: %w", err)
	}

	a, err := s.announcementRepo.GetByID(ctx, announcementID)
	if err != nil {
		return err
	}

	now := time.Now()
	if !a.IsActiveAt(now) {
		return ErrAnnouncementNotFound
	}
	if !s.IsVisibleForUser(ctx, user, *a) {
		return ErrAnnouncementNotFound
	}

	var activeGroupIDs map[int64]struct{}
	if domain.AnnouncementTargeting(a.Targeting).NeedsActiveSubscriptions() {
		activeSubs, err := s.userSubRepo.ListActiveByUserID(ctx, userID)
		if err != nil {
			return fmt.Errorf("list active subscriptions: %w", err)
		}
		activeGroupIDs = make(map[int64]struct{}, len(activeSubs))
		for i := range activeSubs {
			activeGroupIDs[activeSubs[i].GroupID] = struct{}{}
		}
	}

	if !a.Targeting.Matches(user.Balance, activeGroupIDs) {
		return ErrAnnouncementNotFound
	}

	if err := s.readRepo.MarkRead(ctx, announcementID, userID, now); err != nil {
		return fmt.Errorf("mark read: %w", err)
	}
	return nil
}

// MarkAllRead marks every active, tenant-visible, targeting-matched unread
// announcement for userID as read. It strictly reuses visibleForUserAt so a
// caller can never mark announcements outside their exact tenant scope.
func (s *AnnouncementService) MarkAllRead(ctx context.Context, userID int64) error {
	if s == nil || s.announcementRepo == nil || s.readRepo == nil || s.userRepo == nil {
		return ErrServiceUnavailable
	}
	now := time.Now()
	visible, readMap, err := s.visibleForUserAt(ctx, userID, now)
	if err != nil {
		return err
	}
	if len(visible) == 0 {
		return nil
	}

	unreadIDs := make([]int64, 0, len(visible))
	for i := range visible {
		if _, alreadyRead := readMap[visible[i].ID]; !alreadyRead {
			unreadIDs = append(unreadIDs, visible[i].ID)
		}
	}
	if len(unreadIDs) == 0 {
		return nil
	}

	if batchRepo, ok := s.readRepo.(AnnouncementReadBatchRepository); ok {
		if err := batchRepo.MarkReadBatch(ctx, userID, unreadIDs, now); err != nil {
			return fmt.Errorf("mark all read: %w", err)
		}
		return nil
	}
	for _, id := range unreadIDs {
		if err := s.readRepo.MarkRead(ctx, id, userID, now); err != nil {
			return fmt.Errorf("mark all read: %w", err)
		}
	}
	return nil
}

func (s *AnnouncementService) ListUserReadStatus(
	ctx context.Context,
	announcementID int64,
	params pagination.PaginationParams,
	search string,
) ([]AnnouncementUserReadStatus, *pagination.PaginationResult, error) {
	ann, err := s.announcementRepo.GetByID(ctx, announcementID)
	if err != nil {
		return nil, nil, err
	}

	noExtra := false
	filters := UserListFilters{
		Search:               strings.TrimSpace(search),
		IncludeSubscriptions: &noExtra,
		IncludeAllowedGroups: &noExtra,
		IncludeLastUsedAt:    &noExtra,
	}

	users, page, err := s.userRepo.ListWithFilters(ctx, params, filters)
	if err != nil {
		return nil, nil, fmt.Errorf("list users: %w", err)
	}

	userIDs := make([]int64, 0, len(users))
	for i := range users {
		userIDs = append(userIDs, users[i].ID)
	}

	readMap, err := s.readRepo.GetReadMapByUsers(ctx, announcementID, userIDs)
	if err != nil {
		return nil, nil, fmt.Errorf("get read map: %w", err)
	}

	needSubs := domain.AnnouncementTargeting(ann.Targeting).NeedsActiveSubscriptions()
	var activeGroupsByUser map[int64]map[int64]struct{}
	if needSubs && len(userIDs) > 0 {
		if batchReader, ok := s.userSubRepo.(UserSubActiveGroupBatchReader); ok {
			activeGroupsByUser, err = batchReader.ListActiveGroupIDsByUserIDs(ctx, userIDs)
			if err != nil {
				return nil, nil, fmt.Errorf("list active subscriptions: %w", err)
			}
		} else {
			activeGroupsByUser = make(map[int64]map[int64]struct{}, len(userIDs))
			for _, uid := range userIDs {
				subs, subErr := s.userSubRepo.ListActiveByUserID(ctx, uid)
				if subErr != nil {
					return nil, nil, fmt.Errorf("list active subscriptions: %w", subErr)
				}
				set := make(map[int64]struct{}, len(subs))
				for j := range subs {
					set[subs[j].GroupID] = struct{}{}
				}
				activeGroupsByUser[uid] = set
			}
		}
	}

	out := make([]AnnouncementUserReadStatus, 0, len(users))
	for i := range users {
		u := users[i]
		var activeGroupIDs map[int64]struct{}
		if needSubs {
			activeGroupIDs = activeGroupsByUser[u.ID]
		}

		readAt, ok := readMap[u.ID]
		var ptr *time.Time
		if ok {
			t := readAt
			ptr = &t
		}

		eligible := s.isAnnouncementVisibleForUserAccount(ctx, &u, *ann) &&
			domain.AnnouncementTargeting(ann.Targeting).Matches(u.Balance, activeGroupIDs)
		out = append(out, AnnouncementUserReadStatus{
			UserID:   u.ID,
			Email:    u.Email,
			Username: u.Username,
			Balance:  u.Balance,
			Eligible: eligible,
			ReadAt:   ptr,
		})
	}

	return out, page, nil
}

// IsValidStatus reports whether status is a valid announcement lifecycle state.
func IsValidStatus(status string) bool {
	switch status {
	case AnnouncementStatusDraft, AnnouncementStatusActive, AnnouncementStatusArchived:
		return true
	default:
		return false
	}
}

// IsValidNotifyMode reports whether mode is a valid announcement notification mode.
func IsValidNotifyMode(mode string) bool {
	switch mode {
	case AnnouncementNotifyModeSilent, AnnouncementNotifyModePopup:
		return true
	default:
		return false
	}
}

// MatchesScope checks whether an announcement matches the resolved tenant scope.
// Main-site announcements (SubsiteID == nil) are strictly isolated from subsites
// and never shown to subsite users or under active subsite domains.
func MatchesScope(scope AnnouncementActiveScope, a Announcement) bool {
	if scope.SubsiteID > 0 {
		return a.SubsiteID != nil && *a.SubsiteID == scope.SubsiteID
	}
	return a.SubsiteID == nil
}

func (s *AnnouncementService) resolveAnnouncementScopeForUser(ctx context.Context, user *UserAccount) AnnouncementActiveScope {
	scope := AnnouncementActiveScope{ShowMainAnnouncements: false}
	tenant, hasTenant := s.resolveTenant(ctx)
	if user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 {
		scope.SubsiteID = *user.SubsiteID
	} else if hasTenant && tenant != nil && tenant.Active {
		scope.SubsiteID = tenant.ID
	}
	return scope
}

// isAnnouncementVisibleForUserAccount checks a user's intrinsic tenant visibility
// for admin read-status reporting without depending on the admin request's host.
func (s *AnnouncementService) isAnnouncementVisibleForUserAccount(_ context.Context, user *UserAccount, a Announcement) bool {
	var scope AnnouncementActiveScope
	if user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 {
		scope.SubsiteID = *user.SubsiteID
	}
	return MatchesScope(scope, a)
}

// IsVisibleForUser enforces strict announcement isolation across main site and subsites:
//   - Subsite-attributed users (user.SubsiteID != nil) ONLY see their own subsite's
//     announcements, regardless of which Host they currently visit.
//   - Main-site users (user.SubsiteID == nil) visiting the main site ONLY see global
//     announcements (subsite_id IS NULL). When visiting an active subsite domain, they
//     ONLY see that subsite's own announcements (never main-site announcements).
func (s *AnnouncementService) IsVisibleForUser(ctx context.Context, user *UserAccount, a Announcement) bool {
	if s == nil {
		return VisibleForUserSubsite(nil, user, a)
	}
	return MatchesScope(s.resolveAnnouncementScopeForUser(ctx, user), a)
}

// VisibleForUserSubsite evaluates announcement visibility using only the user account and optional tenant context.
func VisibleForUserSubsite(tenant *SubsiteTenantInfo, user *UserAccount, a Announcement) bool {
	var scopeSubsiteID int64
	hasTenant := tenant != nil && tenant.ID > 0
	if user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 {
		scopeSubsiteID = *user.SubsiteID
	} else if hasTenant && tenant.Active {
		scopeSubsiteID = tenant.ID
	}

	if scopeSubsiteID > 0 {
		return a.SubsiteID != nil && *a.SubsiteID == scopeSubsiteID
	}
	return a.SubsiteID == nil
}

func (s *AnnouncementService) BatchUpdateStatusForSubsite(ctx context.Context, subsiteID, actorID int64, ids []int64, status string) ([]int64, error) {
	if s == nil || s.announcementRepo == nil || subsiteID <= 0 {
		return nil, ErrServiceUnavailable
	}
	status = strings.TrimSpace(status)
	if !IsValidStatus(status) {
		return nil, ErrAnnouncementInvalidStatus
	}
	if len(ids) == 0 {
		return []int64{}, nil
	}
	if batchRepo, ok := s.announcementRepo.(SubsiteBatchAnnouncementRepository); ok {
		return batchRepo.BatchUpdateStatusForSubsite(ctx, subsiteID, actorID, ids, status)
	}
	updatedIDs := make([]int64, 0, len(ids))
	for _, id := range ids {
		existing, err := s.announcementRepo.GetByID(ctx, id)
		if err != nil || existing == nil || existing.SubsiteID == nil || *existing.SubsiteID != subsiteID {
			continue
		}
		var actorPtr *int64
		if actorID > 0 {
			a := actorID
			actorPtr = &a
		}
		if _, err := s.Update(ctx, id, &UpdateAnnouncementInput{
			Status:  &status,
			ActorID: actorPtr,
		}); err == nil {
			updatedIDs = append(updatedIDs, id)
		}
	}
	return updatedIDs, nil
}

func (s *AnnouncementService) BatchDeleteForSubsite(ctx context.Context, subsiteID int64, ids []int64) ([]int64, error) {
	if s == nil || s.announcementRepo == nil || subsiteID <= 0 {
		return nil, ErrServiceUnavailable
	}
	if len(ids) == 0 {
		return []int64{}, nil
	}
	if batchRepo, ok := s.announcementRepo.(SubsiteBatchAnnouncementRepository); ok {
		return batchRepo.BatchDeleteForSubsite(ctx, subsiteID, ids)
	}
	deletedIDs := make([]int64, 0, len(ids))
	for _, id := range ids {
		existing, err := s.announcementRepo.GetByID(ctx, id)
		if err != nil || existing == nil || existing.SubsiteID == nil || *existing.SubsiteID != subsiteID {
			continue
		}
		if err := s.announcementRepo.Delete(ctx, id); err == nil {
			deletedIDs = append(deletedIDs, id)
		}
	}
	return deletedIDs, nil
}
