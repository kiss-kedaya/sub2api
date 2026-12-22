package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
)

var (
	ErrTeamSubscriptionNotSupported = infraerrors.Forbidden("TEAM_SUBSCRIPTION_NOT_SUPPORTED", "subscription groups are not supported for team API keys")
	ErrTeamAPIKeyLimitReached       = infraerrors.Forbidden("TEAM_API_KEY_LIMIT_REACHED", "team API key limit reached")
)

func (s *APIKeyService) ensureTeamsEnabledForKeys(ctx context.Context) error {
	if s == nil || s.apiKeyRepo == nil || s.teamRepo == nil {
		return ErrServiceUnavailable
	}
	if s.settingService != nil {
		enabled, err := s.settingService.IsTeamsEnabled(ctx)
		if err != nil {
			return err
		}
		if !enabled {
			return ErrTeamsDisabled
		}
	}
	return nil
}

func (s *APIKeyService) teamKeyRepository() (TeamAPIKeyRepository, error) {
	if s == nil || s.apiKeyRepo == nil {
		return nil, ErrServiceUnavailable
	}
	repo, ok := s.apiKeyRepo.(TeamAPIKeyRepository)
	if !ok {
		return nil, ErrServiceUnavailable
	}
	return repo, nil
}

func (s *APIKeyService) loadActiveTeamAndMember(ctx context.Context, teamID, userID int64) (*Team, *TeamMember, error) {
	if err := s.ensureTeamsEnabledForKeys(ctx); err != nil {
		return nil, nil, err
	}
	if teamID <= 0 {
		return nil, nil, ErrTeamNotFound
	}
	if userID <= 0 {
		return nil, nil, ErrTeamForbidden
	}
	team, err := s.teamRepo.GetTeamByID(ctx, teamID)
	if err != nil {
		return nil, nil, err
	}
	member, err := s.teamRepo.GetMember(ctx, teamID, userID)
	if err != nil {
		return nil, nil, err
	}
	if member.Status != TeamMemberStatusActive {
		return nil, nil, ErrTeamNotMember
	}
	return team, member, nil
}

func (s *APIKeyService) overlaySubsiteGroupForTeam(ctx context.Context, subsiteID *int64, key *APIKey) {
	if key == nil || key.Group == nil {
		return
	}
	if subsiteID == nil || *subsiteID <= 0 {
		projectGroupStatusForSubsiteID(nil, key)
		return
	}
	if s == nil || s.subsiteService == nil {
		return
	}
	proj := s.subsiteService.ProjectSubsiteGroupForUser(ctx, 0, subsiteID, key.Group.ID, key.Group.Name, key.Group.Description, key.Group.RateMultiplier)
	if !proj.Applied {
		return
	}
	cloned := *key.Group
	if cloned.OriginalName == "" && proj.DisplayName != cloned.Name {
		cloned.OriginalName = cloned.Name
	}
	cloned.Name = proj.DisplayName
	cloned.Description = proj.Description
	cloned.RateMultiplier = proj.L1Rate
	if proj.CCSPreferredModel != "" {
		cloned.CCSPreferredModel = proj.CCSPreferredModel
	}
	key.Group = &cloned
}

func (s *APIKeyService) overlaySubsiteGroupsForTeam(ctx context.Context, subsiteID *int64, keys []APIKey) {
	if len(keys) == 0 {
		return
	}
	if subsiteID == nil || *subsiteID <= 0 {
		for i := range keys {
			projectGroupStatusForSubsiteID(nil, &keys[i])
		}
		return
	}
	if s == nil || s.subsiteService == nil {
		return
	}
	for i := range keys {
		if keys[i].Group != nil {
			s.overlaySubsiteGroupForTeam(ctx, subsiteID, &keys[i])
		}
	}
}

func (s *APIKeyService) validateTeamAPIKeyGroupRoutes(
	ctx context.Context,
	user *User,
	team *Team,
	groupID *int64,
	groupIDs []int64,
) ([]int64, *int64, *Group, error) {
	routeIDs, primary, err := normalizeAPIKeyGroupIDs(groupID, groupIDs)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(routeIDs) == 0 {
		return nil, primary, nil, nil
	}
	var primaryGroup *Group
	for _, id := range routeIDs {
		group, err := s.groupRepo.GetByID(ctx, id)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("get group: %w", err)
		}
		if group == nil {
			return nil, nil, nil, ErrGroupNotAllowed
		}
		if group.IsSelfOperated() {
			return nil, nil, nil, ErrTeamSelfOperatedNotSupported
		}
		var teamSubsiteID *int64
		if team != nil && team.SubsiteID != nil && *team.SubsiteID > 0 {
			teamSubsiteID = team.SubsiteID
		}
		if !group.IsActiveForSubsiteID(teamSubsiteID) {
			return nil, nil, nil, ErrGroupNotAllowed
		}
		if group.IsSubscriptionType() {
			return nil, nil, nil, ErrTeamSubscriptionNotSupported
		}
		if !user.CanBindGroup(group.ID, group.IsExclusive) {
			return nil, nil, nil, ErrGroupNotAllowed
		}
		if s.subsiteService != nil && team != nil && team.SubsiteID != nil && *team.SubsiteID > 0 {
			checkUser := *user
			checkUser.SubsiteID = cloneInt64Pointer(team.SubsiteID)
			if !s.subsiteService.IsGroupAllowedForSubsiteUser(ctx, &checkUser, group) {
				return nil, nil, nil, ErrGroupNotAllowed
			}
		}
		if primary != nil && *primary == id {
			primaryGroup = group
		}
	}
	return routeIDs, primary, primaryGroup, nil
}

// ListTeamAPIKeys returns team-scoped API keys visible to the caller.
// Owner/Admin see all team keys; regular members see only their own keys.
func (s *APIKeyService) ListTeamAPIKeys(
	ctx context.Context,
	teamID, callerUserID int64,
	params pagination.PaginationParams,
	filters APIKeyListFilters,
) ([]APIKey, *pagination.PaginationResult, error) {
	team, member, err := s.loadActiveTeamAndMember(ctx, teamID, callerUserID)
	if err != nil {
		return nil, nil, err
	}
	repo, err := s.teamKeyRepository()
	if err != nil {
		return nil, nil, err
	}
	var onlyUserID *int64
	if member.Role != TeamRoleOwner && member.Role != TeamRoleAdmin {
		uid := callerUserID
		onlyUserID = &uid
	}
	keys, pageResult, err := repo.ListByTeamID(ctx, teamID, onlyUserID, params, filters)
	if err != nil {
		return nil, nil, fmt.Errorf("list team api keys: %w", err)
	}
	if len(keys) > 0 && s.concurrencyService != nil && s.subsiteService != nil && team.SubsiteID != nil {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			s.fillCurrentConcurrency(ctx, keys)
		}()
		go func() {
			defer wg.Done()
			s.overlaySubsiteGroupsForTeam(ctx, team.SubsiteID, keys)
		}()
		wg.Wait()
	} else {
		s.fillCurrentConcurrency(ctx, keys)
		s.overlaySubsiteGroupsForTeam(ctx, team.SubsiteID, keys)
	}
	return keys, pageResult, nil
}

// AuthorizeTeamAPIKeyEdit verifies that callerUserID is authorized to inspect/edit keyID inside teamID.
// Editing/updating a team key always requires the key's creator to still be an active team member.
func (s *APIKeyService) AuthorizeTeamAPIKeyEdit(ctx context.Context, teamID, keyID, callerUserID int64) (*Team, *TeamMember, *APIKey, error) {
	return s.authorizeTeamAPIKeyMutation(ctx, teamID, keyID, callerUserID, false)
}

func (s *APIKeyService) authorizeTeamAPIKeyMutation(ctx context.Context, teamID, keyID, callerUserID int64, allowOwnerCleanupOfInactiveMember bool) (*Team, *TeamMember, *APIKey, error) {
	team, member, err := s.loadActiveTeamAndMember(ctx, teamID, callerUserID)
	if err != nil {
		return nil, nil, nil, err
	}
	apiKey, err := s.apiKeyRepo.GetByID(ctx, keyID)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("get api key: %w", err)
	}
	if apiKey == nil || apiKey.TeamID == nil || *apiKey.TeamID != teamID {
		return nil, nil, nil, ErrAPIKeyNotFound
	}
	if apiKey.UserID == callerUserID {
		if member.Role != TeamRoleOwner && member.Role != TeamRoleAdmin && !team.AllowMemberKeyCreation {
			return nil, nil, nil, ErrTeamForbidden
		}
		return team, member, apiKey, nil
	}
	if member.Role != TeamRoleOwner && member.Role != TeamRoleAdmin {
		return nil, nil, nil, ErrTeamForbidden
	}
	keyOwnerMember, err := s.teamRepo.GetMember(ctx, teamID, apiKey.UserID)
	if err != nil {
		if errors.Is(err, ErrTeamNotMember) {
			if allowOwnerCleanupOfInactiveMember && member.Role == TeamRoleOwner {
				return team, member, apiKey, nil
			}
			return nil, nil, nil, ErrTeamForbidden
		}
		return nil, nil, nil, fmt.Errorf("get team key owner membership: %w", err)
	}
	if keyOwnerMember == nil || keyOwnerMember.Status != TeamMemberStatusActive {
		if allowOwnerCleanupOfInactiveMember && member.Role == TeamRoleOwner {
			return team, member, apiKey, nil
		}
		return nil, nil, nil, ErrTeamForbidden
	}
	if member.Role == TeamRoleAdmin && keyOwnerMember.Role != TeamRoleMember {
		return nil, nil, nil, ErrTeamForbidden
	}
	return team, member, apiKey, nil
}

// CreateTeamAPIKey creates a new team-scoped API key after enforcing team RBAC,
// subsite isolation, non-subscription group binding, and max_api_keys limits.
func (s *APIKeyService) CreateTeamAPIKey(ctx context.Context, teamID, callerUserID int64, req CreateAPIKeyRequest) (*APIKey, error) {
	if err := validateCreateAPIKeyRequest(req); err != nil {
		return nil, err
	}
	team, member, err := s.loadActiveTeamAndMember(ctx, teamID, callerUserID)
	if err != nil {
		return nil, err
	}
	if team.Status != TeamStatusActive {
		return nil, ErrTeamDisabled
	}
	if member.Role != TeamRoleOwner && member.Role != TeamRoleAdmin && !team.AllowMemberKeyCreation {
		return nil, ErrTeamForbidden
	}
	repo, err := s.teamKeyRepository()
	if err != nil {
		return nil, err
	}

	user, err := s.userRepo.GetByID(ctx, callerUserID)
	if err != nil {
		return nil, fmt.Errorf("get user: %w", err)
	}
	if !int64PtrEqual(team.SubsiteID, user.SubsiteID) {
		return nil, ErrTeamSubsiteMismatch
	}

	if len(req.IPWhitelist) > 0 {
		if invalid := ip.ValidateIPPatterns(req.IPWhitelist); len(invalid) > 0 {
			return nil, fmt.Errorf("%w: %v", ErrInvalidIPPattern, invalid)
		}
	}
	if len(req.IPBlacklist) > 0 {
		if invalid := ip.ValidateIPPatterns(req.IPBlacklist); len(invalid) > 0 {
			return nil, fmt.Errorf("%w: %v", ErrInvalidIPPattern, invalid)
		}
	}

	routeIDs, primaryGroupID, primaryGroup, err := s.validateTeamAPIKeyGroupRoutes(ctx, user, team, req.GroupID, req.GroupIDs)
	if err != nil {
		return nil, err
	}
	if len(routeIDs) == 0 {
		hasGroups, err := s.instanceHasActiveGroups(ctx)
		if err != nil {
			return nil, err
		}
		if hasGroups {
			return nil, ErrAPIKeyGroupRequired
		}
	}
	req.GroupID = primaryGroupID

	count, err := repo.CountActiveByTeamID(ctx, teamID)
	if err != nil {
		return nil, fmt.Errorf("count team api keys: %w", err)
	}
	if team.MaxAPIKeys > 0 && count >= int64(team.MaxAPIKeys) {
		return nil, ErrTeamAPIKeyLimitReached
	}

	var key string
	isCustomKey := req.CustomKey != nil && *req.CustomKey != ""
	if isCustomKey {
		if err := s.checkAPIKeyRateLimit(ctx, callerUserID); err != nil {
			return nil, err
		}
		if err := s.ValidateCustomKey(*req.CustomKey); err != nil {
			slog.Info("custom_api_key_rejected", "user_id", callerUserID, "team_id", teamID, "reason", "invalid_format", "detail", err)
			return nil, ErrAPIKeyUnavailable
		}
		exists, err := s.apiKeyRepo.ExistsByKey(ctx, *req.CustomKey)
		if err != nil {
			return nil, fmt.Errorf("check key exists: %w", err)
		}
		if exists {
			s.incrementAPIKeyErrorCount(ctx, callerUserID)
			slog.Warn("custom_api_key_rejected", "user_id", callerUserID, "team_id", teamID, "reason", "already_exists")
			return nil, ErrAPIKeyUnavailable
		}
		key = *req.CustomKey
	} else {
		key, err = s.GenerateKey()
		if err != nil {
			return nil, fmt.Errorf("generate key: %w", err)
		}
	}

	tid := teamID
	apiKey := &APIKey{
		UserID:                       callerUserID,
		TeamID:                       &tid,
		Key:                          key,
		Name:                         normalizeAPIKeyName(req.Name),
		GroupID:                      req.GroupID,
		Status:                       StatusActive,
		IPWhitelist:                  req.IPWhitelist,
		IPBlacklist:                  req.IPBlacklist,
		Quota:                        req.Quota,
		ConcurrencyLimit:             req.ConcurrencyLimit,
		QuotaUsed:                    0,
		RateLimit5h:                  req.RateLimit5h,
		RateLimit1d:                  req.RateLimit1d,
		RateLimit7d:                  req.RateLimit7d,
		AnthropicCacheTTLMode:        NormalizeAnthropicCacheTTLMode(req.AnthropicCacheTTLMode),
		DeepSeekToolInjectionEnabled: req.DeepSeekToolInjectionEnabled,
		AutoBlockDatacenterIPs:       req.AutoBlockDatacenterIPs,
	}
	if req.ExpiresInDays != nil && *req.ExpiresInDays > 0 {
		expiresAt := time.Now().AddDate(0, 0, *req.ExpiresInDays)
		apiKey.ExpiresAt = &expiresAt
	}

	apiKey.EnsureKeyHash()
	if err := s.apiKeyRepo.Create(ctx, apiKey); err != nil {
		if isCustomKey && errors.Is(err, ErrAPIKeyExists) {
			s.incrementAPIKeyErrorCount(ctx, callerUserID)
			slog.Warn("custom_api_key_rejected", "user_id", callerUserID, "team_id", teamID, "reason", "already_exists")
			return nil, ErrAPIKeyUnavailable
		}
		return nil, fmt.Errorf("create team api key: %w", err)
	}
	if err := s.replaceAPIKeyGroupRoutes(ctx, apiKey.ID, routeIDs); err != nil {
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if delErr := s.apiKeyRepo.DeleteWithAudit(rollbackCtx, apiKey.ID); delErr != nil {
			return nil, fmt.Errorf("%w (also failed to roll back created team api key: %v)", err, delErr)
		}
		return nil, err
	}
	apiKey.RouteGroupIDs = persistedRouteGroupIDs(routeIDs)
	if primaryGroup != nil {
		apiKey.Group = primaryGroup
	}

	s.invalidateTeamAuthCacheByPlaintext(ctx, apiKey.Key)
	s.compileAPIKeyIPRules(apiKey)
	s.overlaySubsiteGroupForTeam(ctx, team.SubsiteID, apiKey)

	return apiKey, nil
}

// UpdateTeamAPIKey updates or rotates a team-scoped API key.
func (s *APIKeyService) UpdateTeamAPIKey(ctx context.Context, teamID, keyID, callerUserID int64, req UpdateAPIKeyRequest) (*APIKey, error) {
	if err := validateUpdateAPIKeyRequest(req); err != nil {
		return nil, err
	}
	team, _, apiKey, err := s.AuthorizeTeamAPIKeyEdit(ctx, teamID, keyID, callerUserID)
	if err != nil {
		return nil, err
	}
	// Only the creator of a team key may rotate it and receive a fresh plaintext credential.
	if req.RegenerateKey && apiKey.UserID != callerUserID {
		return nil, ErrTeamForbidden
	}
	if team.Status != TeamStatusActive && (req.RegenerateKey || (req.Status != nil && *req.Status == StatusActive)) {
		return nil, ErrTeamDisabled
	}

	if req.IPWhitelist != nil && len(*req.IPWhitelist) > 0 {
		if invalid := ip.ValidateIPPatterns(*req.IPWhitelist); len(invalid) > 0 {
			return nil, fmt.Errorf("%w: %v", ErrInvalidIPPattern, invalid)
		}
	}
	if req.IPBlacklist != nil && len(*req.IPBlacklist) > 0 {
		if invalid := ip.ValidateIPPatterns(*req.IPBlacklist); len(invalid) > 0 {
			return nil, fmt.Errorf("%w: %v", ErrInvalidIPPattern, invalid)
		}
	}

	var fields APIKeyUpdateFields
	originalStatus := apiKey.Status

	// Keys disabled by platform admin / subsite owner / team deactivation cannot be
	// reactivated, downgraded to inactive, or rotated by ANY team role (owner/admin/member).
	if originalStatus == StatusAPIKeyDisabled {
		if req.RegenerateKey || (req.Status != nil && *req.Status != StatusAPIKeyDisabled) {
			return nil, ErrAPIKeyDisabledByAdmin
		}
	}

	rotatedFrom := ""
	rotatedFromHash := ""
	shouldClearRiskDisabled := false
	if req.RegenerateKey {
		next, err := s.regenerateAPIKeyValue(ctx)
		if err != nil {
			return nil, err
		}
		rotatedFrom = apiKey.Key
		rotatedFromHash = apiKey.KeyHash
		apiKey.Key = next
		apiKey.KeyHash = ""
		apiKey.KeyPrefix = ""
		apiKey.EnsureKeyHash()
		fields.Key = true
		if apiKey.Status == StatusAPIKeyInactive {
			apiKey.Status = StatusActive
		}
		shouldClearRiskDisabled = true
	}
	if req.ConcurrencyLimit != nil {
		apiKey.ConcurrencyLimit = *req.ConcurrencyLimit
		fields.ConcurrencyLimit = true
	}
	if req.Name != nil {
		apiKey.Name = normalizeAPIKeyName(*req.Name)
		fields.Name = true
	}

	var pendingRouteIDs []int64
	var replaceRoutes bool
	if req.GroupID != nil || req.GroupIDs != nil {
		caller, err := s.userRepo.GetByID(ctx, callerUserID)
		if err != nil {
			return nil, fmt.Errorf("get user: %w", err)
		}
		if !int64PtrEqual(team.SubsiteID, caller.SubsiteID) {
			return nil, ErrTeamSubsiteMismatch
		}
		keyOwner := caller
		if apiKey.UserID != callerUserID {
			keyOwner, err = s.userRepo.GetByID(ctx, apiKey.UserID)
			if err != nil {
				return nil, fmt.Errorf("get key owner: %w", err)
			}
			if !int64PtrEqual(team.SubsiteID, keyOwner.SubsiteID) {
				return nil, ErrTeamSubsiteMismatch
			}
		}
		if req.GroupIDs == nil && len(apiKey.RouteGroupIDs) > 1 {
			return nil, infraerrors.BadRequest("API_KEY_SMART_ROUTES_REQUIRE_GROUP_IDS", "smart-routing keys require group_ids to change groups")
		}
		incomingIDs := []int64(nil)
		if req.GroupIDs != nil {
			incomingIDs = *req.GroupIDs
		}
		routeIDs, primaryGroupID, primaryGroup, err := s.validateTeamAPIKeyGroupRoutes(ctx, keyOwner, team, req.GroupID, incomingIDs)
		if err != nil {
			return nil, err
		}
		if primaryGroupID != nil {
			apiKey.GroupID = primaryGroupID
			fields.GroupID = true
		}
		pendingRouteIDs = routeIDs
		replaceRoutes = true
		apiKey.RouteGroupIDs = persistedRouteGroupIDs(routeIDs)
		if primaryGroup != nil {
			apiKey.Group = primaryGroup
		}
	}

	if req.Status != nil {
		apiKey.Status = *req.Status
		fields.Status = true
		if *req.Status == StatusActive {
			shouldClearRiskDisabled = true
		}
	}
	if req.Quota != nil {
		apiKey.Quota = *req.Quota
		fields.Quota = true
		if team.Status == TeamStatusActive && apiKey.Status == StatusAPIKeyQuotaExhausted && (*req.Quota <= 0 || *req.Quota > apiKey.QuotaUsed) {
			apiKey.Status = StatusActive
		}
	}
	if req.ResetQuota != nil && *req.ResetQuota {
		apiKey.QuotaUsed = 0
		fields.QuotaUsed = true
		if team.Status == TeamStatusActive && apiKey.Status == StatusAPIKeyQuotaExhausted {
			apiKey.Status = StatusActive
		}
	}
	if req.ClearExpiration {
		apiKey.ExpiresAt = nil
		fields.ExpiresAt = true
		if team.Status == TeamStatusActive && apiKey.Status == StatusAPIKeyExpired {
			apiKey.Status = StatusActive
		}
	} else if req.ExpiresAt != nil {
		apiKey.ExpiresAt = req.ExpiresAt
		fields.ExpiresAt = true
		if team.Status == TeamStatusActive && apiKey.Status == StatusAPIKeyExpired && time.Now().Before(*req.ExpiresAt) {
			apiKey.Status = StatusActive
		}
	}
	if req.IPWhitelist != nil {
		apiKey.IPWhitelist = *req.IPWhitelist
		fields.IPRules = true
	}
	if req.IPBlacklist != nil {
		apiKey.IPBlacklist = *req.IPBlacklist
		fields.IPRules = true
	}
	if req.RateLimit5h != nil {
		apiKey.RateLimit5h = *req.RateLimit5h
		fields.RateLimits = true
	}
	if req.RateLimit1d != nil {
		apiKey.RateLimit1d = *req.RateLimit1d
		fields.RateLimits = true
	}
	if req.RateLimit7d != nil {
		apiKey.RateLimit7d = *req.RateLimit7d
		fields.RateLimits = true
	}
	if req.AnthropicCacheTTLMode != nil {
		apiKey.AnthropicCacheTTLMode = NormalizeAnthropicCacheTTLMode(*req.AnthropicCacheTTLMode)
		fields.AnthropicCacheTTLMode = true
	}
	if req.DeepSeekToolInjectionEnabled != nil {
		apiKey.DeepSeekToolInjectionEnabled = req.DeepSeekToolInjectionEnabled
		fields.DeepSeekToolInjectionEnabled = true
	}
	if req.AutoBlockDatacenterIPs != nil {
		apiKey.AutoBlockDatacenterIPs = *req.AutoBlockDatacenterIPs
		fields.AutoBlockDatacenterIPs = true
	}
	resetRateLimit := req.ResetRateLimitUsage != nil && *req.ResetRateLimitUsage
	if resetRateLimit {
		apiKey.Usage5h = 0
		apiKey.Usage1d = 0
		apiKey.Usage7d = 0
		apiKey.Window5hStart = nil
		apiKey.Window1dStart = nil
		apiKey.Window7dStart = nil
		fields.RateLimitUsage = true
	}
	if apiKey.Status != originalStatus {
		fields.Status = true
	}

	if replaceRoutes {
		if atomicUpdater, ok := s.apiKeyRepo.(interface {
			UpdateWithGroupRoutes(ctx context.Context, key *APIKey, fields APIKeyUpdateFields, groupIDs []int64) error
		}); ok {
			if err := atomicUpdater.UpdateWithGroupRoutes(ctx, apiKey, fields, pendingRouteIDs); err != nil {
				s.invalidateTeamAuthCacheByPlaintext(ctx, apiKey.Key)
				return nil, fmt.Errorf("update team api key: %w", err)
			}
		} else {
			if err := s.apiKeyRepo.Update(ctx, apiKey, fields); err != nil {
				s.invalidateTeamAuthCacheByPlaintext(ctx, apiKey.Key)
				return nil, fmt.Errorf("update team api key: %w", err)
			}
			if err := s.replaceAPIKeyGroupRoutes(ctx, apiKey.ID, pendingRouteIDs); err != nil {
				s.invalidateTeamAuthCacheByPlaintext(ctx, apiKey.Key)
				return nil, fmt.Errorf("update team api key routes: %w", err)
			}
		}
	} else if err := s.apiKeyRepo.Update(ctx, apiKey, fields); err != nil {
		s.invalidateTeamAuthCacheByPlaintext(ctx, apiKey.Key)
		return nil, fmt.Errorf("update team api key: %w", err)
	}

	if shouldClearRiskDisabled {
		clearAPIKeyRiskDisabled(apiKey.ID)
	}

	s.InvalidateAuthCacheForAPIKey(ctx, apiKey)
	if rotatedFrom != "" && rotatedFrom != apiKey.Key {
		s.invalidateTeamAuthCacheByPlaintext(ctx, rotatedFrom)
	}
	if fields.Key && apiKey.Key != "" {
		// Evict any cross-instance negative L1 entry cached under personal hash before rotation.
		s.invalidateTeamAuthCacheByPlaintext(ctx, apiKey.Key)
	}
	if rotatedFromHash != "" && rotatedFromHash != apiKey.KeyHash {
		s.InvalidateAuthCacheByHash(ctx, rotatedFromHash)
	}
	s.compileAPIKeyIPRules(apiKey)

	if (fields.QuotaUsed || fields.Quota) && s.rateLimitCacheInvalid != nil {
		type apiKeyQuotaUsageInvalidator interface {
			InvalidateAPIKeyQuotaUsage(ctx context.Context, keyID int64) error
		}
		if invalidator, ok := s.rateLimitCacheInvalid.(apiKeyQuotaUsageInvalidator); ok && invalidator != nil {
			_ = invalidator.InvalidateAPIKeyQuotaUsage(ctx, apiKey.ID)
		}
	}
	if resetRateLimit && s.rateLimitCacheInvalid != nil {
		_ = s.rateLimitCacheInvalid.InvalidateAPIKeyRateLimit(ctx, apiKey.ID)
	}

	s.overlaySubsiteGroupForTeam(ctx, team.SubsiteID, apiKey)
	return apiKey, nil
}

// DeleteTeamAPIKey soft-deletes a team-scoped API key and invalidates its auth cache.
// Team owners may delete orphaned/disabled keys left behind by removed or suspended members.
func (s *APIKeyService) DeleteTeamAPIKey(ctx context.Context, teamID, keyID, callerUserID int64) error {
	_, _, apiKey, err := s.authorizeTeamAPIKeyMutation(ctx, teamID, keyID, callerUserID, true)
	if err != nil {
		return err
	}
	if err := s.apiKeyRepo.DeleteWithAudit(ctx, keyID); err != nil {
		return fmt.Errorf("delete team api key: %w", err)
	}
	s.InvalidateAuthCacheForAPIKey(ctx, apiKey)
	s.lastUsedTouchL1.Delete(keyID)
	return nil
}

// GetTeamWallet reads the spendable team wallet balance (subtracting unsettled
// team settlement charges when supported) and batch-job frozen balance for /v1/sub2api/account.
func (s *APIKeyService) GetTeamWallet(ctx context.Context, teamID int64) (*AccountWallet, error) {
	if s == nil || s.teamRepo == nil || teamID <= 0 {
		return nil, fmt.Errorf("get team wallet: invalid team")
	}
	team, err := s.teamRepo.GetTeamByID(ctx, teamID)
	if err != nil {
		return nil, fmt.Errorf("get team wallet: %w", err)
	}
	if team == nil {
		return nil, fmt.Errorf("get team wallet: %w", ErrTeamNotFound)
	}
	spendable := team.Balance
	if reader, ok := s.teamRepo.(teamSpendableBalanceReader); ok {
		eff, effErr := reader.GetTeamEffectiveBalance(ctx, teamID)
		if effErr != nil {
			return nil, fmt.Errorf("get team effective wallet balance: %w", effErr)
		}
		spendable = eff
	}
	return &AccountWallet{Balance: spendable, Frozen: team.FrozenBalance}, nil
}

// GetTeamDayUsageSummary reads the team's daily aggregate usage from team_usage_daily for /v1/sub2api/account.
func (s *APIKeyService) GetTeamDayUsageSummary(ctx context.Context, teamID int64, date time.Time) (*usagestats.APIKeyUsageSummary, error) {
	if s == nil || s.teamRepo == nil || teamID <= 0 {
		return nil, fmt.Errorf("get team day usage summary: invalid team")
	}
	localDate := date
	if loc := timezone.Location(); loc != nil {
		localDate = date.In(loc)
	}
	day := time.Date(localDate.Year(), localDate.Month(), localDate.Day(), 0, 0, 0, 0, time.UTC)
	summary, err := s.teamRepo.GetTeamUsageSummary(ctx, teamID, day, day, nil)
	if err != nil {
		return nil, fmt.Errorf("get team day usage summary: %w", err)
	}
	if summary == nil {
		return nil, fmt.Errorf("get team day usage summary: empty summary")
	}
	return &usagestats.APIKeyUsageSummary{
		Requests:        summary.Requests,
		InputTokens:     summary.InputTokens,
		OutputTokens:    summary.OutputTokens,
		CacheReadTokens: summary.CacheTokens,
		TotalTokens:     summary.InputTokens + summary.OutputTokens + summary.CacheTokens,
		Cost:            summary.TotalCost,
		ActualCost:      summary.ActualCost,
	}, nil
}

func int64PtrEqual(a, b *int64) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}
