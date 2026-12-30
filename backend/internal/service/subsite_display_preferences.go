package service

import (
	"context"
	"errors"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
)

const (
	SubsiteAPIKeyPlatformAnthropic = "anthropic"
	SubsiteAPIKeyPlatformOpenAI    = "openai"
	SubsiteAPIKeyPlatformCN        = "cn"
	SubsiteAPIKeyPlatformOther     = "other"

	SubsiteMaxAPIKeyPlatformOrderInput = 16
	SubsiteMaxChannelStatusGroupOrder  = 200
)

var (
	ErrSubsiteInvalidAPIKeyPlatformOrder = infraerrors.BadRequest(
		"INVALID_API_KEY_PLATFORM_ORDER",
		"api_key_platform_order may only contain values from anthropic, openai, cn, other",
	)
	ErrSubsiteInvalidChannelStatusGroupOrder = infraerrors.BadRequest(
		"INVALID_CHANNEL_STATUS_GROUP_ORDER",
		"channel_status_group_order must contain up to 200 unique positive group IDs",
	)
)

// SubsiteDisplayPreferences captures a subsite's customizable display & onboarding
// preferences surfaced to the subsite admin console.
type SubsiteDisplayPreferences struct {
	APIKeyPlatformOrder        []string `json:"api_key_platform_order"`
	ChannelStatusGroupOrder    []int64  `json:"channel_status_group_order"`
	DefaultSmartRoutingEnabled bool     `json:"default_smart_routing_enabled"`
}

// SubsiteDisplayPreferencesUpdateInput carries optional partial updates for a
// subsite's display & onboarding preferences.
type SubsiteDisplayPreferencesUpdateInput struct {
	APIKeyPlatformOrder        *[]string
	ChannelStatusGroupOrder    *[]int64
	DefaultSmartRoutingEnabled *bool
}

type subsiteDisplayPreferencesRepository interface {
	UpdateSubsiteDisplayPreferences(ctx context.Context, id int64, input SubsiteDisplayPreferencesUpdateInput) (*Subsite, error)
}

func isAllowedSubsiteAPIKeyPlatform(key string) bool {
	switch key {
	case SubsiteAPIKeyPlatformAnthropic,
		SubsiteAPIKeyPlatformOpenAI,
		SubsiteAPIKeyPlatformCN,
		SubsiteAPIKeyPlatformOther:
		return true
	default:
		return false
	}
}

// NormalizeSubsiteAPIKeyPlatformOrder validates and deduplicates a subsite's
// Create API Key modal platform/vendor tab order.
// Empty slice means "follow default order". Any unknown/empty entry is rejected.
func NormalizeSubsiteAPIKeyPlatformOrder(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return []string{}, nil
	}
	if len(raw) > SubsiteMaxAPIKeyPlatformOrderInput {
		return nil, ErrSubsiteInvalidAPIKeyPlatformOrder
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, entry := range raw {
		key := strings.ToLower(strings.TrimSpace(entry))
		if !isAllowedSubsiteAPIKeyPlatform(key) {
			return nil, ErrSubsiteInvalidAPIKeyPlatformOrder
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}
	return out, nil
}

// NormalizeSubsiteAPIKeyPlatformOrderForRead defensively filters persisted values
// to allowlisted unique platform keys, returning nil when unset/empty so public
// payloads can omit the field cleanly.
func NormalizeSubsiteAPIKeyPlatformOrderForRead(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, min(len(raw), 4))
	seen := make(map[string]struct{}, 4)
	for _, entry := range raw {
		key := strings.ToLower(strings.TrimSpace(entry))
		if !isAllowedSubsiteAPIKeyPlatform(key) {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// NormalizeSubsiteChannelStatusGroupOrder validates a subsite's custom Channel
// Status page group ordering: up to 200 unique positive group IDs (empty = follow
// default group sort_order).
func NormalizeSubsiteChannelStatusGroupOrder(raw []int64) ([]int64, error) {
	if len(raw) == 0 {
		return []int64{}, nil
	}
	if len(raw) > SubsiteMaxChannelStatusGroupOrder {
		return nil, ErrSubsiteInvalidChannelStatusGroupOrder
	}
	out := make([]int64, 0, len(raw))
	seen := make(map[int64]struct{}, len(raw))
	for _, id := range raw {
		if id <= 0 {
			return nil, ErrSubsiteInvalidChannelStatusGroupOrder
		}
		if _, dup := seen[id]; dup {
			return nil, ErrSubsiteInvalidChannelStatusGroupOrder
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

// NormalizeSubsiteChannelStatusGroupOrderForRead defensively filters persisted
// group IDs to unique positive IDs (capped at SubsiteMaxChannelStatusGroupOrder),
// returning nil when empty.
func NormalizeSubsiteChannelStatusGroupOrderForRead(raw []int64) []int64 {
	if len(raw) == 0 {
		return nil
	}
	limit := min(len(raw), SubsiteMaxChannelStatusGroupOrder)
	out := make([]int64, 0, limit)
	seen := make(map[int64]struct{}, limit)
	for _, id := range raw {
		if id <= 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
		if len(out) >= SubsiteMaxChannelStatusGroupOrder {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cloneSubsiteInt64Slice(in []int64) []int64 {
	if len(in) == 0 {
		return nil
	}
	out := make([]int64, len(in))
	copy(out, in)
	return out
}

// DisplayPreferences returns the normalized subsite display preferences with
// non-nil slices suitable for admin API responses.
func (s *Subsite) DisplayPreferences() SubsiteDisplayPreferences {
	if s == nil {
		return SubsiteDisplayPreferences{
			APIKeyPlatformOrder:        []string{},
			ChannelStatusGroupOrder:    []int64{},
			DefaultSmartRoutingEnabled: false,
		}
	}
	platformOrder := NormalizeSubsiteAPIKeyPlatformOrderForRead(s.APIKeyPlatformOrder)
	if platformOrder == nil {
		platformOrder = []string{}
	}
	groupOrder := NormalizeSubsiteChannelStatusGroupOrderForRead(s.ChannelStatusGroupOrder)
	if groupOrder == nil {
		groupOrder = []int64{}
	}
	return SubsiteDisplayPreferences{
		APIKeyPlatformOrder:        platformOrder,
		ChannelStatusGroupOrder:    groupOrder,
		DefaultSmartRoutingEnabled: s.DefaultSmartRoutingEnabled,
	}
}

// GetChannelStatusGroupOrderForSubsite returns the cached custom channel-status
// group order for an active subsite (fails closed to nil on errors or inactive subsites).
func (s *SubsiteService) GetChannelStatusGroupOrderForSubsite(ctx context.Context, subsiteID int64) []int64 {
	if s == nil || subsiteID <= 0 {
		return nil
	}
	snap, err := s.loadPricingSnapshot(ctx, subsiteID)
	if err != nil || snap == nil || !snap.found || snap.subsite == nil || snap.subsite.Status != SubsiteStatusActive {
		return nil
	}
	return NormalizeSubsiteChannelStatusGroupOrderForRead(snap.subsite.ChannelStatusGroupOrder)
}

// UpdateSubsiteDisplayPreferences validates and persists display preference
// updates on subsites, then immediately invalidates local & cross-replica caches.
func (s *SubsiteService) UpdateSubsiteDisplayPreferences(
	ctx context.Context,
	subsiteID int64,
	input SubsiteDisplayPreferencesUpdateInput,
) (*Subsite, error) {
	if s == nil || s.repo == nil {
		return nil, ErrServiceUnavailable
	}
	prefRepo, ok := s.repo.(subsiteDisplayPreferencesRepository)
	if !ok || prefRepo == nil {
		return nil, ErrServiceUnavailable
	}

	sanitized := SubsiteDisplayPreferencesUpdateInput{}
	if input.APIKeyPlatformOrder != nil {
		normalized, err := NormalizeSubsiteAPIKeyPlatformOrder(*input.APIKeyPlatformOrder)
		if err != nil {
			return nil, err
		}
		sanitized.APIKeyPlatformOrder = &normalized
	}
	if input.ChannelStatusGroupOrder != nil {
		normalized, err := NormalizeSubsiteChannelStatusGroupOrder(*input.ChannelStatusGroupOrder)
		if err != nil {
			return nil, err
		}
		sanitized.ChannelStatusGroupOrder = &normalized
	}
	if input.DefaultSmartRoutingEnabled != nil {
		v := *input.DefaultSmartRoutingEnabled
		sanitized.DefaultSmartRoutingEnabled = &v
	}

	sub, err := prefRepo.UpdateSubsiteDisplayPreferences(ctx, subsiteID, sanitized)
	if err != nil {
		if !errors.Is(err, ErrSubsiteNotFound) {
			// Defensively flush caches in case the UPDATE committed before a transient read-back error.
			s.InvalidateCaches(ctx)
		}
		return nil, err
	}
	s.InvalidateCaches(ctx)
	return sub, nil
}

// GetOwnerDisplayPreferences returns the current display preferences for subsite.
func (s *SubsiteConsoleService) GetOwnerDisplayPreferences(subsite *Subsite) SubsiteDisplayPreferences {
	return subsite.DisplayPreferences()
}

// UpdateOwnerDisplayPreferences validates owner-level group authorization for
// channel_status_group_order and persists the subsite's display preferences.
func (s *SubsiteConsoleService) UpdateOwnerDisplayPreferences(
	ctx context.Context,
	subsite *Subsite,
	input SubsiteDisplayPreferencesUpdateInput,
) (*Subsite, error) {
	if s == nil || s.subsiteService == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}

	sanitized := SubsiteDisplayPreferencesUpdateInput{}
	if input.APIKeyPlatformOrder != nil {
		normalized, err := NormalizeSubsiteAPIKeyPlatformOrder(*input.APIKeyPlatformOrder)
		if err != nil {
			return nil, err
		}
		sanitized.APIKeyPlatformOrder = &normalized
	}
	if input.ChannelStatusGroupOrder != nil {
		normalized, err := NormalizeSubsiteChannelStatusGroupOrder(*input.ChannelStatusGroupOrder)
		if err != nil {
			return nil, err
		}
		if len(normalized) > 0 {
			if err := s.validateOwnerChannelStatusGroupOrder(ctx, subsite, normalized); err != nil {
				return nil, err
			}
		}
		sanitized.ChannelStatusGroupOrder = &normalized
	}
	if input.DefaultSmartRoutingEnabled != nil {
		v := *input.DefaultSmartRoutingEnabled
		sanitized.DefaultSmartRoutingEnabled = &v
	}

	return s.subsiteService.UpdateSubsiteDisplayPreferences(ctx, subsite.ID, sanitized)
}

func (s *SubsiteConsoleService) validateOwnerChannelStatusGroupOrder(
	ctx context.Context,
	subsite *Subsite,
	groupIDs []int64,
) error {
	distGroups, err := s.listOwnerAuthorizedDistributableGroups(ctx, subsite)
	if err != nil {
		return err
	}
	distByID := make(map[int64]struct{}, len(distGroups))
	for _, dg := range distGroups {
		distByID[dg.ID] = struct{}{}
	}

	var (
		selfGroupsLoaded bool
		selfGroupIDs     map[int64]struct{}
	)
	loadSelfGroups := func() error {
		if selfGroupsLoaded {
			return nil
		}
		selfGroupsLoaded = true
		selfGroupIDs = make(map[int64]struct{})
		scoped := s.scopedGroupRepo()
		if scoped == nil {
			return nil
		}
		for page := 1; page <= 20; page++ {
			pageItems, pageRes, listErr := scoped.ListBySubsiteID(
				ctx,
				subsite.ID,
				pagination.PaginationParams{Page: page, PageSize: 100},
				"", "", "",
			)
			if listErr != nil {
				return listErr
			}
			for _, g := range pageItems {
				if g.ID > 0 && g.SubsiteID != nil && *g.SubsiteID == subsite.ID {
					selfGroupIDs[g.ID] = struct{}{}
				}
			}
			if len(pageItems) == 0 || pageRes == nil || page >= pageRes.Pages {
				break
			}
		}
		return nil
	}

	for _, gid := range groupIDs {
		if _, isHosted := distByID[gid]; isHosted {
			continue
		}
		if err := loadSelfGroups(); err != nil {
			return err
		}
		if _, isSelfOp := selfGroupIDs[gid]; isSelfOp {
			continue
		}
		return ErrSubsiteGroupNotDistributable
	}
	return nil
}
