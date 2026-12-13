package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
)

func (s *GatewayService) hydrateAPIKeyGroup(ctx context.Context, apiKey *APIKey, groupID int64) (*APIKey, error) {
	if s != nil && s.schedulerSnapshot != nil {
		return hydrateAPIKeyGroup(ctx, apiKey, groupID, s.schedulerSnapshot.GetGroupByIDLite)
	}
	if s == nil || s.groupRepo == nil {
		return hydrateAPIKeyGroup(ctx, apiKey, groupID, nil)
	}
	return hydrateAPIKeyGroup(ctx, apiKey, groupID, func(ctx context.Context, id int64) (*Group, error) {
		if s == nil {
			return nil, ErrSchedulerCacheNotReady
		}
		group := s.GroupPolicyForRequest(ctx, id)
		if group == nil {
			return nil, ErrSchedulerCacheNotReady
		}
		return group, nil
	})
}

// resolveAPIKeyRouteCandidate applies the same group-level fallback that the
// official scheduler applies inside SelectAccountWithLoadAwareness. The
// returned key must carry the effective group so forwarding and billing use
// the group that actually supplied the account.
func (s *GatewayService) resolveAPIKeyRouteCandidate(ctx context.Context, key *APIKey) (*APIKey, error) {
	if s == nil || key == nil || key.GroupID == nil || key.Group == nil {
		return key, nil
	}
	if forcePlatform, ok := ctx.Value(ctxkey.ForcePlatform).(string); ok && forcePlatform != "" {
		return key, nil
	}
	resolveCtx := ctx
	if subID := key.EffectiveSubsiteID(); subID != nil && *subID > 0 {
		resolveCtx = context.WithValue(resolveCtx, ctxkey.CallerSubsiteID, *subID)
	}
	if _, hasUserID := resolveCtx.Value(ctxkey.UserID).(int64); !hasUserID && key.UserID > 0 {
		resolveCtx = context.WithValue(resolveCtx, ctxkey.UserID, key.UserID)
	}
	group, resolvedID, err := s.resolveGatewayGroup(resolveCtx, key.GroupID)
	if err != nil {
		return nil, err
	}
	if group == nil || resolvedID == nil || *resolvedID == *key.GroupID {
		return key, nil
	}
	if !group.IsActiveForSubsiteID(key.EffectiveSubsiteID()) {
		return nil, ErrNoAvailableAccounts
	}
	return cloneAPIKeyWithGroupID(key, group), nil
}

// SelectAccountAlongKeyRoutes tries the key's ordered groups one by one.
// ErrNoAvailableAccounts and other per-group unavailability errors continue to
// the next group. Protocol-incompatible groups are skipped so an OpenAI account
// is never returned to an Anthropic/Gemini forwarder. Billing uses the hydrated
// group returned with a successful selection, not the primary group.
func (s *GatewayService) SelectAccountAlongKeyRoutes(
	ctx context.Context,
	apiKey *APIKey,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	metadataUserID string,
	sub2apiUserID int64,
	requestPlatform ...string,
) (*AccountSelectionResult, *APIKey, error) {
	if s == nil || apiKey == nil {
		return nil, apiKey, ErrNoAvailableAccounts
	}
	type routeSelection struct {
		result *AccountSelectionResult
		key    *APIKey
	}
	selected, err := withModelTransientFallback(ctx, func(ctx context.Context) (routeSelection, error) {
		result, _, routed, err := selectWithUpstreamPreferences(ctx, s.cache, apiKey, excludedIDs, func(excluded map[int64]struct{}) (*AccountSelectionResult, OpenAIAccountScheduleDecision, *APIKey, error) {
			result, routed, err := s.selectAccountAlongKeyRoutesOnce(ctx, apiKey, sessionHash, requestedModel, excluded, metadataUserID, sub2apiUserID, requestPlatform...)
			return result, OpenAIAccountScheduleDecision{}, routed, err
		})
		return routeSelection{result: result, key: routed}, err
	})
	return selected.result, selected.key, err
}

func (s *GatewayService) selectAccountAlongKeyRoutesOnce(ctx context.Context, apiKey *APIKey, sessionHash, requestedModel string, excludedIDs map[int64]struct{}, metadataUserID string, sub2apiUserID int64, requestPlatform ...string) (*AccountSelectionResult, *APIKey, error) {
	if s == nil || apiKey == nil {
		return nil, apiKey, ErrNoAvailableAccounts
	}
	ctx = withSchedulerRequestMode(ctx, s.accountRepo, s.schedulerSnapshot)
	platform := ""
	if len(requestPlatform) > 0 {
		platform = requestPlatform[0]
	}
	groupIDs := apiKey.CandidateGroupIDs()
	if len(groupIDs) == 0 {
		result, err := s.SelectAccountWithLoadAwareness(ctx, apiKey.GroupID, sessionHash, requestedModel, excludedIDs, metadataUserID, sub2apiUserID)
		if err == nil && apiKey.GroupID != nil {
			RecordDirectRouteSelection(ctx, apiKey.ID, requestedModel, sessionHash, *apiKey.GroupID)
		}
		return result, apiKey, err
	}
	plan := planRouteGroups(ctx, s.routeGroupDeps(ctx, apiKey), apiKey, groupIDs, requestedModel, sessionHash)
	routes := newAPIKeyRouteIterator(ctx, apiKey, plan.Order, requestedModel, s.hydrateAPIKeyGroup, s.resolveAPIKeyRouteCandidate, s.ensureGroupModelsCatalog, s.ResolveChannelMappingAndRestrict, nil)
	routes.subsiteService = s.subsiteService
	var lastErr error
	for candidate, ok := routes.next(); ok; candidate, ok = routes.next() {
		routed := candidate.key
		if !groupUsableForRequest(routed.Group, platform, requestedModel, candidate.catalog.platforms) {
			routes.recordSkip(keyRouteSkipPlatformMismatch)
			continue
		}
		routeCtx := ContextWithAPIKeyRoute(ctx, routed)
		if _, tokenRequest := gatewayTokenRequestPricingAtFromContext(routeCtx); tokenRequest {
			// Internal composite routing may replace ctxkey.Group later; freeze
			// this candidate's billing parent while preserving the pricing instant.
			routeCtx = context.WithValue(routeCtx, gatewayTokenRequestBillingGroupCtxKey{}, routed.Group)
			routeCtx = s.withGatewayProfitControlGate(routeCtx, routed.GroupID)
		}
		result, err := s.SelectAccountWithLoadAwareness(routeCtx, routed.GroupID, sessionHash, candidate.model, excludedIDs, metadataUserID, sub2apiUserID)
		if err == nil {
			plan.releaseUnusedProbes(candidate.sourceGroupID)
			releaseProbe := recordActiveRouteSelection(ctx, apiKey.ID, requestedModel, sessionHash, candidate.sourceGroupID, derefGroupID(routed.GroupID), plan.health, plan.probeGenFor(candidate.sourceGroupID))
			if result != nil && releaseProbe != nil {
				result.releaseRouteProbe = releaseProbe
			}
			plan.remember(ctx, candidate.sourceGroupID)
			return result, routed, nil
		}
		lastErr = err
		if !shouldContinueAlongKeyRoutes(err) {
			plan.releaseUnusedProbes(0)
			return nil, apiKey, err
		}
	}
	plan.releaseUnusedProbes(0)
	if lastErr == nil {
		lastErr = routes.err
	}
	if lastErr == nil && routes.allSkippedForModelRestriction() {
		if summary := routes.skipSummary(); summary != "" {
			return nil, apiKey, fmt.Errorf("%w: %w (%s)", ErrNoAvailableAccounts, ErrGroupModelNotAllowed, summary)
		}
		return nil, apiKey, fmt.Errorf("%w: %w", ErrNoAvailableAccounts, ErrGroupModelNotAllowed)
	}
	// 路由层把候选组全部过滤时此前返回裸 ErrNoAvailableAccounts，线上只能看到
	// "No available accounts: no available accounts"。这里补上每个候选被过滤的
	// 原因摘要；selection 层返回的裸 no-available 也一并带上。摘要只进错误文本
	// （日志/ops）；用 %w 包装，lastErr 里的结构化计数（SelectionFailureCounts）
	// 仍可被 errors.As 取到，分类不依赖文本末尾的括号。
	if summary := routes.skipSummary(); summary != "" {
		if lastErr == nil {
			lastErr = fmt.Errorf("%w (%s)", ErrNoAvailableAccounts, summary)
		} else if errors.Is(lastErr, ErrNoAvailableAccounts) {
			lastErr = fmt.Errorf("%w (%s)", lastErr, summary)
		}
	}
	if lastErr == nil {
		lastErr = ErrNoAvailableAccounts
	}
	return nil, apiKey, lastErr
}
