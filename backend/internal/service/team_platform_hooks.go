package service

import (
	"context"
	"database/sql"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
)

// TeamAPIKeyRepository defines the team-scoped persistence operations on api_keys.
// Kept as a narrow extension interface so unrelated APIKeyRepository test stubs
// remain unaffected.
type TeamAPIKeyRepository interface {
	ListByTeamID(ctx context.Context, teamID int64, onlyUserID *int64, params pagination.PaginationParams, filters APIKeyListFilters) ([]APIKey, *pagination.PaginationResult, error)
	CountActiveByTeamID(ctx context.Context, teamID int64) (int64, error)
	DisableTeamKeysByTeamID(ctx context.Context, teamID int64) error
	DisableTeamKeysByTeamAndUserID(ctx context.Context, teamID, userID int64) error
	DisableTeamKeysByTeamIDTx(ctx context.Context, tx *sql.Tx, teamID int64) error
	DisableTeamKeysByTeamAndUserIDTx(ctx context.Context, tx *sql.Tx, teamID, userID int64) error
	ListKeyHashesByTeamID(ctx context.Context, teamID int64) ([]string, error)
	ListKeyHashesByTeamAndUserID(ctx context.Context, teamID, userID int64) ([]string, error)
}

type teamBalanceCacheInvalidator interface {
	InvalidateTeamBalance(ctx context.Context, teamID int64) error
}

type teamPlatformHooksImpl struct {
	apiKeySvc   *APIKeyService
	teamKeyRepo TeamAPIKeyRepository
	balCache    teamBalanceCacheInvalidator
}

// NewTeamPlatformHooks constructs M2-A's TeamPlatformHooks implementation for TeamService.
func NewTeamPlatformHooks(apiKeySvc *APIKeyService, billingCache *BillingCacheService) TeamPlatformHooks {
	var teamKeyRepo TeamAPIKeyRepository
	if apiKeySvc != nil && apiKeySvc.apiKeyRepo != nil {
		if repo, ok := apiKeySvc.apiKeyRepo.(TeamAPIKeyRepository); ok {
			teamKeyRepo = repo
		}
	}
	var balCache teamBalanceCacheInvalidator
	if billingCache != nil {
		if inv, ok := any(billingCache).(teamBalanceCacheInvalidator); ok {
			balCache = inv
		}
	}
	return &teamPlatformHooksImpl{
		apiKeySvc:   apiKeySvc,
		teamKeyRepo: teamKeyRepo,
		balCache:    balCache,
	}
}

func (h *teamPlatformHooksImpl) OnTeamDissolvedTx(ctx context.Context, tx *sql.Tx, teamID int64) error {
	if h == nil || h.teamKeyRepo == nil || teamID <= 0 {
		return nil
	}
	if tx != nil {
		return h.teamKeyRepo.DisableTeamKeysByTeamIDTx(ctx, tx, teamID)
	}
	return h.teamKeyRepo.DisableTeamKeysByTeamID(ctx, teamID)
}

func (h *teamPlatformHooksImpl) AfterTeamDissolved(ctx context.Context, teamID int64) {
	if h == nil || teamID <= 0 {
		return
	}
	if h.apiKeySvc != nil {
		h.apiKeySvc.InvalidateAuthCacheByTeamID(ctx, teamID)
	}
	if h.balCache != nil {
		_ = h.balCache.InvalidateTeamBalance(ctx, teamID)
	}
}

func (h *teamPlatformHooksImpl) OnMemberDeactivatedTx(ctx context.Context, tx *sql.Tx, teamID, userID int64) error {
	if h == nil || h.teamKeyRepo == nil || teamID <= 0 || userID <= 0 {
		return nil
	}
	if tx != nil {
		return h.teamKeyRepo.DisableTeamKeysByTeamAndUserIDTx(ctx, tx, teamID, userID)
	}
	return h.teamKeyRepo.DisableTeamKeysByTeamAndUserID(ctx, teamID, userID)
}

func (h *teamPlatformHooksImpl) AfterMemberDeactivated(ctx context.Context, teamID, userID int64) {
	if h == nil || h.apiKeySvc == nil || teamID <= 0 || userID <= 0 {
		return
	}
	h.apiKeySvc.InvalidateAuthCacheByTeamAndUserID(ctx, teamID, userID)
}

func (h *teamPlatformHooksImpl) OnTeamBalanceOrStatusChanged(ctx context.Context, teamID int64) {
	if h == nil || teamID <= 0 {
		return
	}
	if h.apiKeySvc != nil {
		h.apiKeySvc.InvalidateAuthCacheByTeamID(ctx, teamID)
	}
	if h.balCache != nil {
		_ = h.balCache.InvalidateTeamBalance(ctx, teamID)
	}
}
