package service

import (
	"context"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
)

const (
	SubsiteGroupToggleActionListed   = "listed"
	SubsiteGroupToggleActionUnlisted = "unlisted"

	SubsiteGroupToggleHistoryMaxPage        = 500
	SubsiteGroupToggleHistoryMaxPageSize    = 100
	SubsiteGroupToggleHistoryMaxSearchRunes = 100
)

var ErrSubsiteGroupToggleHistoryInvalidAction = infraerrors.BadRequest(
	"INVALID_REQUEST",
	"action must be listed or unlisted",
)

// SubsiteGroupToggleHistoryEntry is one recorded subsite group publish/hide transition.
type SubsiteGroupToggleHistoryEntry struct {
	ID          int64     `json:"id"`
	SubsiteID   int64     `json:"subsite_id"`
	GroupID     int64     `json:"group_id"`
	GroupName   string    `json:"group_name"`
	DisplayName string    `json:"display_name"`
	OldEnabled  bool      `json:"old_enabled"`
	NewEnabled  bool      `json:"new_enabled"`
	ChangedAt   time.Time `json:"changed_at"`
}

// SubsiteGroupToggleHistoryFilter narrows the owner console's toggle history query.
type SubsiteGroupToggleHistoryFilter struct {
	Action string
	Search string
	pagination.PaginationParams
}

// NormalizeSubsiteGroupToggleHistoryFilter trims and validates the query inputs.
func NormalizeSubsiteGroupToggleHistoryFilter(
	filter SubsiteGroupToggleHistoryFilter,
) (SubsiteGroupToggleHistoryFilter, error) {
	action := strings.ToLower(strings.TrimSpace(filter.Action))
	switch action {
	case "", SubsiteGroupToggleActionListed, SubsiteGroupToggleActionUnlisted:
	default:
		return SubsiteGroupToggleHistoryFilter{}, ErrSubsiteGroupToggleHistoryInvalidAction
	}
	filter.Action = action
	filter.Search = strings.TrimSpace(filter.Search)
	if runes := []rune(filter.Search); len(runes) > SubsiteGroupToggleHistoryMaxSearchRunes {
		filter.Search = string(runes[:SubsiteGroupToggleHistoryMaxSearchRunes])
	}
	if filter.Page < 1 {
		filter.Page = 1
	} else if filter.Page > SubsiteGroupToggleHistoryMaxPage {
		filter.Page = SubsiteGroupToggleHistoryMaxPage
	}
	if filter.PageSize < 1 {
		filter.PageSize = pagination.DefaultPagination().PageSize
	} else if filter.PageSize > SubsiteGroupToggleHistoryMaxPageSize {
		filter.PageSize = SubsiteGroupToggleHistoryMaxPageSize
	}
	return filter, nil
}

// ListOwnerGroupToggleHistory returns the group publish/hide transitions recorded
// for the owner's subsite, strictly scoped to subsite.ID.
func (s *SubsiteConsoleService) ListOwnerGroupToggleHistory(
	ctx context.Context,
	subsite *Subsite,
	filter SubsiteGroupToggleHistoryFilter,
) ([]SubsiteGroupToggleHistoryEntry, *pagination.PaginationResult, error) {
	if s == nil || s.subsiteService == nil || subsite == nil || subsite.ID <= 0 {
		return nil, nil, ErrServiceUnavailable
	}
	repo := s.repo()
	if repo == nil {
		return nil, nil, ErrServiceUnavailable
	}
	normalized, err := NormalizeSubsiteGroupToggleHistoryFilter(filter)
	if err != nil {
		return nil, nil, err
	}
	return repo.ListSubsiteGroupToggleHistory(ctx, subsite.ID, normalized)
}
