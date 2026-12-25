package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"golang.org/x/sync/singleflight"
)

// ErrCompositeRouteCacheNotReady indicates that the immutable route projection
// has not been published yet.  Callers should return a retryable readiness
// response rather than silently selecting a detector route (which could ignore
// an explicit administrator mapping).
var ErrCompositeRouteCacheNotReady = errors.New("composite route cache not ready")

// Keep the old package-local name for service tests and compatibility helpers.
var errCompositeRouteCacheNotReady = ErrCompositeRouteCacheNotReady

type CompositeRouteResolver struct {
	repo CompositeModelRouteRepository

	// routesCache is a process-local immutable projection of enabled routes.
	// Composite routing is consulted before account selection, so a repository
	// read here would put a SQL query on every model request. Admin mutations
	// call InvalidateGroup; the TTL is a cross-instance safety bound.
	mu                     sync.RWMutex
	routesCache            map[int64]compositeRouteCacheEntry
	generations            map[int64]uint64
	loadSF                 singleflight.Group
	refreshStateMu         sync.Mutex
	refreshState           map[int64]compositeRouteRefreshState
	modelOwnershipResolver CompositeModelOwnershipResolver
}

const compositeRouteCacheTTL = 60 * time.Second

type compositeRouteCacheEntry struct {
	routes    []CompositeModelRoute
	expiresAt time.Time
}

type compositeRouteRefreshState struct {
	generation uint64
	failures   int
	nextTry    time.Time
}

const (
	compositeRouteRefreshRetryBase = 5 * time.Second
	compositeRouteRefreshRetryMax  = time.Minute
)

func NewCompositeRouteResolver(repo CompositeModelRouteRepository) *CompositeRouteResolver {
	return &CompositeRouteResolver{
		repo:         repo,
		routesCache:  make(map[int64]compositeRouteCacheEntry),
		generations:  make(map[int64]uint64),
		refreshState: make(map[int64]compositeRouteRefreshState),
	}
}

func (r *CompositeRouteResolver) SetModelOwnershipResolver(resolver CompositeModelOwnershipResolver) {
	if r != nil {
		r.modelOwnershipResolver = resolver
	}
}

func (r *CompositeRouteResolver) Resolve(ctx context.Context, groupID int64, model, endpoint string) (CompositeRouteDecision, error) {
	model = strings.TrimSpace(model)
	endpoint = normalizeCompositeRouteEndpoint(endpoint)
	decision := CompositeRouteDecision{
		GroupID:     groupID,
		PublicModel: model,
		Endpoint:    endpoint,
	}
	if model == "" {
		decision.Reason = "model is required"
		return decision, nil
	}
	normalizedModel := normalizeClaudeCodeLongContextModel(model)

	if r != nil && groupID > 0 {
		routes, err := r.routesForGroup(ctx, groupID)
		if err != nil {
			return decision, fmt.Errorf("list composite routes: %w", err)
		}
		route, ok := matchCompositeRoute(routes, model, endpoint)
		if !ok && normalizedModel != model {
			route, ok = matchCompositeRoute(routes, normalizedModel, endpoint)
		}
		if ok {
			upstreamModel := strings.TrimSpace(route.UpstreamModel)
			if upstreamModel == "" {
				upstreamModel = model
			}
			return CompositeRouteDecision{
				Matched:        true,
				Source:         CompositeRouteSourceExplicit,
				GroupID:        groupID,
				PublicModel:    model,
				TargetPlatform: route.TargetPlatform,
				UpstreamModel:  upstreamModel,
				Endpoint:       endpoint,
				Route:          &route,
			}, nil
		}
	}

	if r != nil && r.modelOwnershipResolver != nil && groupID > 0 {
		ownership, err := r.modelOwnershipResolver(ctx, groupID, model)
		if err == nil && !ownership.Ambiguous && !ownership.Matched && normalizedModel != model {
			ownership, err = r.modelOwnershipResolver(ctx, groupID, normalizedModel)
		}
		if err != nil {
			// A recognizable model can still use the existing detector when the
			// account catalog is temporarily unavailable. Unknown aliases cannot.
			_, detectable := DetectModelPlatform(model)
			if !detectable && normalizedModel != model {
				_, detectable = DetectModelPlatform(normalizedModel)
			}
			if !detectable {
				return decision, fmt.Errorf("resolve account model ownership: %w", err)
			}
		} else if ownership.Ambiguous {
			decision.Reason = "model is exposed by multiple provider platforms"
			return decision, nil
		} else if ownership.Matched {
			platform := strings.TrimSpace(ownership.TargetPlatform)
			if !isConcreteRequestPlatform(platform) {
				decision.Reason = "account model ownership has no concrete target platform"
				return decision, nil
			}
			return CompositeRouteDecision{
				Matched:        true,
				Source:         CompositeRouteSourceAccount,
				GroupID:        groupID,
				PublicModel:    model,
				TargetPlatform: platform,
				UpstreamModel:  model,
				Endpoint:       endpoint,
			}, nil
		}
	}

	platform, ok := DetectModelPlatform(model)
	if !ok && normalizedModel != model {
		platform, ok = DetectModelPlatform(normalizedModel)
	}
	if ok {
		return CompositeRouteDecision{
			Matched:        true,
			Source:         CompositeRouteSourceDetector,
			GroupID:        groupID,
			PublicModel:    model,
			TargetPlatform: platform,
			UpstreamModel:  model,
			Endpoint:       endpoint,
		}, nil
	}
	decision.Reason = "no explicit route or built-in detector match"
	return decision, nil
}

// routesForGroup returns the immutable route projection. Snapshot-only model
// requests never synchronously fall back to PostgreSQL: a cold group uses the
// built-in model detector for this request while a single background refresh
// populates the route cache for subsequent requests. Explicit/admin callers
// retain the historical synchronous load semantics.
func (r *CompositeRouteResolver) routesForGroup(ctx context.Context, groupID int64) ([]CompositeModelRoute, error) {
	if r == nil || groupID <= 0 || r.repo == nil {
		return nil, nil
	}
	now := time.Now()
	r.mu.RLock()
	entry, cached := r.routesCache[groupID]
	r.mu.RUnlock()
	if cached {
		if now.Before(entry.expiresAt) {
			return cloneCompositeRoutes(entry.routes), nil
		}
		if schedulerSnapshotOnlyFromContext(ctx) {
			r.refreshGroupAsync(groupID)
			return cloneCompositeRoutes(entry.routes), nil
		}
	}
	if schedulerSnapshotOnlyFromContext(ctx) {
		r.refreshGroupAsync(groupID)
		// Do not silently fall back to the built-in detector: an explicit route
		// can intentionally override the detected provider/model. Returning a
		// readiness error lets the handler retry after the background projection
		// is published instead of misrouting the first request.
		return nil, errCompositeRouteCacheNotReady
	}
	value, err, _ := r.loadSF.Do(fmt.Sprintf("%d", groupID), func() (any, error) {
		// Recheck after joining the flight; another caller may have published the
		// route projection while this request was waiting for the lock.
		r.mu.RLock()
		current, ok := r.routesCache[groupID]
		r.mu.RUnlock()
		if ok && time.Now().Before(current.expiresAt) {
			return cloneCompositeRoutes(current.routes), nil
		}
		r.mu.RLock()
		generation := r.generations[groupID]
		r.mu.RUnlock()
		loadCtx := context.Background()
		if ctx != nil {
			loadCtx = context.WithoutCancel(ctx)
		}
		loadCtx, cancel := context.WithTimeout(loadCtx, 5*time.Second)
		defer cancel()
		routes, loadErr := r.repo.ListByGroup(loadCtx, groupID, false)
		if loadErr != nil {
			return nil, loadErr
		}
		r.storeRoutesIfGeneration(groupID, generation, routes)
		return cloneCompositeRoutes(routes), nil
	})
	if err != nil {
		return nil, err
	}
	routes, _ := value.([]CompositeModelRoute)
	return routes, nil
}

func (r *CompositeRouteResolver) storeRoutes(groupID int64, routes []CompositeModelRoute) {
	if r == nil {
		return
	}
	r.mu.RLock()
	generation := r.generations[groupID]
	r.mu.RUnlock()
	r.storeRoutesIfGeneration(groupID, generation, routes)
}

func (r *CompositeRouteResolver) storeRoutesIfGeneration(groupID int64, generation uint64, routes []CompositeModelRoute) {
	if r == nil || groupID <= 0 {
		return
	}
	cloned := cloneCompositeRoutes(routes)
	r.mu.Lock()
	if r.generations[groupID] != generation {
		r.mu.Unlock()
		return
	}
	if r.routesCache == nil {
		r.routesCache = make(map[int64]compositeRouteCacheEntry)
	}
	r.routesCache[groupID] = compositeRouteCacheEntry{routes: cloned, expiresAt: time.Now().Add(compositeRouteCacheTTL)}
	r.mu.Unlock()
}

func (r *CompositeRouteResolver) currentGeneration(groupID int64) uint64 {
	r.mu.RLock()
	gen := r.generations[groupID]
	r.mu.RUnlock()
	return gen
}

func (r *CompositeRouteResolver) advanceGeneration(groupID int64) uint64 {
	if r == nil || groupID <= 0 {
		return 0
	}
	r.mu.Lock()
	if r.generations == nil {
		r.generations = make(map[int64]uint64)
	}
	r.generations[groupID]++
	generation := r.generations[groupID]
	r.mu.Unlock()
	r.clearRefreshFailure(groupID, generation)
	return generation
}

func (r *CompositeRouteResolver) evictRoutesIfGeneration(groupID int64, generation uint64) {
	if r == nil || groupID <= 0 {
		return
	}
	r.mu.Lock()
	if r.generations[groupID] == generation {
		delete(r.routesCache, groupID)
	}
	r.mu.Unlock()
}

func (r *CompositeRouteResolver) refreshGroupAsync(groupID int64) {
	if r == nil || r.repo == nil || groupID <= 0 || !r.refreshRetryAllowed(groupID, time.Now()) {
		return
	}
	key := fmt.Sprintf("refresh:%d", groupID)
	r.loadSF.DoChan(key, func() (any, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		generation := r.currentGeneration(groupID)
		routes, err := r.repo.ListByGroup(ctx, groupID, false)
		if err != nil {
			r.recordRefreshFailure(groupID, generation)
			logger.LegacyPrintf("service.composite", "[CompositeRouteResolver] Async refresh failed: group_id=%d err=%v", groupID, err)
			return nil, err
		}
		r.storeRoutesIfGeneration(groupID, generation, routes)
		r.clearRefreshFailure(groupID, generation)
		return nil, nil
	})
}

func (r *CompositeRouteResolver) refreshRetryAllowed(groupID int64, now time.Time) bool {
	if r == nil || groupID <= 0 {
		return false
	}
	curGen := r.currentGeneration(groupID)
	r.refreshStateMu.Lock()
	defer r.refreshStateMu.Unlock()
	if r.refreshState == nil {
		r.refreshState = make(map[int64]compositeRouteRefreshState)
	}
	state, ok := r.refreshState[groupID]
	if !ok || state.generation != curGen {
		return true
	}
	return state.nextTry.IsZero() || !now.Before(state.nextTry)
}

func (r *CompositeRouteResolver) recordRefreshFailure(groupID int64, generation uint64) {
	if r == nil || groupID <= 0 {
		return
	}
	if r.currentGeneration(groupID) != generation {
		return
	}
	r.refreshStateMu.Lock()
	defer r.refreshStateMu.Unlock()
	if r.refreshState == nil {
		r.refreshState = make(map[int64]compositeRouteRefreshState)
	}
	state := r.refreshState[groupID]
	if state.generation != generation {
		state = compositeRouteRefreshState{generation: generation}
	}
	state.failures++
	delay := compositeRouteRefreshRetryBase
	for i := 1; i < state.failures && delay < compositeRouteRefreshRetryMax; i++ {
		delay *= 2
		if delay >= compositeRouteRefreshRetryMax {
			delay = compositeRouteRefreshRetryMax
			break
		}
	}
	state.nextTry = time.Now().Add(delay)
	r.refreshState[groupID] = state
}

func (r *CompositeRouteResolver) clearRefreshFailure(groupID int64, generation uint64) {
	if r == nil || groupID <= 0 {
		return
	}
	r.refreshStateMu.Lock()
	if r.refreshState != nil {
		if state, ok := r.refreshState[groupID]; ok && state.generation <= generation {
			delete(r.refreshState, groupID)
		}
	}
	r.refreshStateMu.Unlock()
}

// InvalidateGroup drops a route projection after an admin mutation. It is
// safe to call even when the resolver was constructed with a nil repository.
func (r *CompositeRouteResolver) InvalidateGroup(groupID int64) {
	if r == nil || groupID <= 0 {
		return
	}
	r.mu.Lock()
	delete(r.routesCache, groupID)
	if r.generations == nil {
		r.generations = make(map[int64]uint64)
	}
	r.generations[groupID]++
	generation := r.generations[groupID]
	r.mu.Unlock()
	r.clearRefreshFailure(groupID, generation)
}

func (r *CompositeRouteResolver) refreshGroupWithContext(ctx context.Context, groupID int64, detachCancel bool) error {
	if r == nil || groupID <= 0 {
		return nil
	}
	if !detachCancel && ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if r.repo == nil {
		r.InvalidateGroup(groupID)
		return nil
	}

	// Advance generation without clearing the existing cache entry first so live
	// snapshot-only requests never experience a transient 503 gap while PG loads.
	// On load failure we explicitly evict the stale entry (fail-closed).
	generation := r.advanceGeneration(groupID)

	var baseCtx context.Context
	if detachCancel {
		baseCtx = context.Background()
		if ctx != nil {
			baseCtx = context.WithoutCancel(ctx)
		}
	} else {
		baseCtx = ctx
		if baseCtx == nil {
			baseCtx = context.Background()
		}
	}
	loadCtx, cancel := context.WithTimeout(baseCtx, 5*time.Second)
	defer cancel()

	routes, err := r.repo.ListByGroup(loadCtx, groupID, false)
	if err != nil {
		r.evictRoutesIfGeneration(groupID, generation)
		if detachCancel || ctx == nil || ctx.Err() == nil {
			r.recordRefreshFailure(groupID, generation)
		}
		return fmt.Errorf("refresh composite routes for group %d: %w", groupID, err)
	}
	r.storeRoutesIfGeneration(groupID, generation, routes)
	r.clearRefreshFailure(groupID, generation)
	return nil
}

// RefreshGroup reloads enabled routes for groupID after a committed admin
// mutation and swaps the projection atomically without introducing a cold-cache
// 503 gap during the DB query. If reloading fails, any stale projection for the
// same generation is evicted (fail-closed).
func (r *CompositeRouteResolver) RefreshGroup(ctx context.Context, groupID int64) error {
	return r.refreshGroupWithContext(ctx, groupID, true)
}

// WarmGroupIfCold populates the cache for groupID only when no projection is
// currently cached, avoiding unnecessary DB queries or eviction on ordinary
// metadata updates for an already-warm composite group.
func (r *CompositeRouteResolver) WarmGroupIfCold(ctx context.Context, groupID int64) error {
	if r == nil || r.repo == nil || groupID <= 0 {
		return nil
	}
	r.mu.RLock()
	_, cached := r.routesCache[groupID]
	r.mu.RUnlock()
	if cached {
		return nil
	}
	return r.refreshGroupWithContext(ctx, groupID, true)
}

// WarmGroups preloads enabled composite routes for each unique positive groupID
// while strictly honoring ctx's cancellation and deadline. A single group's DB
// error does not stop remaining groups while ctx is still valid.
func (r *CompositeRouteResolver) WarmGroups(ctx context.Context, groupIDs []int64) error {
	if r == nil || r.repo == nil || len(groupIDs) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	seen := make(map[int64]struct{}, len(groupIDs))
	var errs []error
	for _, groupID := range groupIDs {
		if groupID <= 0 {
			continue
		}
		if _, dup := seen[groupID]; dup {
			continue
		}
		seen[groupID] = struct{}{}
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		if err := r.refreshGroupWithContext(ctx, groupID, false); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// WarmActiveCompositeGroups discovers all active composite groups and preloads
// their route projections (including groups with zero explicit routes) within
// the caller's context deadline.
func (r *CompositeRouteResolver) WarmActiveCompositeGroups(ctx context.Context, groupRepo GroupRepository) error {
	if r == nil || r.repo == nil || groupRepo == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	groups, err := groupRepo.ListActiveByPlatform(ctx, PlatformComposite)
	if err != nil {
		return fmt.Errorf("list active composite groups: %w", err)
	}
	groupIDs := make([]int64, 0, len(groups))
	for _, group := range groups {
		if group.ID > 0 {
			groupIDs = append(groupIDs, group.ID)
		}
	}
	return r.WarmGroups(ctx, groupIDs)
}

func cloneCompositeRoutes(routes []CompositeModelRoute) []CompositeModelRoute {
	if len(routes) == 0 {
		return nil
	}
	return append([]CompositeModelRoute(nil), routes...)
}

func matchCompositeRoute(routes []CompositeModelRoute, model, endpoint string) (CompositeModelRoute, bool) {
	if len(routes) == 0 {
		return CompositeModelRoute{}, false
	}

	type candidate struct {
		route          CompositeModelRoute
		matchStrength  int
		endpointWeight int
		prefixLen      int
	}
	candidates := make([]candidate, 0, len(routes))
	for _, route := range routes {
		route.Endpoint = normalizeCompositeRouteEndpoint(route.Endpoint)
		if route.Endpoint != endpoint && route.Endpoint != CompositeRouteEndpointAny {
			continue
		}
		route.MatchType = normalizeCompositeRouteMatchType(route.MatchType)
		publicModel := strings.TrimSpace(route.PublicModel)
		if publicModel == "" {
			continue
		}

		matchStrength := 0
		prefixLen := len(publicModel)
		switch route.MatchType {
		case CompositeRouteMatchExact:
			if publicModel != model {
				continue
			}
			matchStrength = 2
		case CompositeRouteMatchPrefix:
			if !strings.HasPrefix(model, publicModel) {
				continue
			}
			matchStrength = 1
		default:
			continue
		}
		endpointWeight := 0
		if route.Endpoint == endpoint {
			endpointWeight = 1
		}
		candidates = append(candidates, candidate{
			route:          route,
			matchStrength:  matchStrength,
			endpointWeight: endpointWeight,
			prefixLen:      prefixLen,
		})
	}
	if len(candidates) == 0 {
		return CompositeModelRoute{}, false
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.matchStrength != b.matchStrength {
			return a.matchStrength > b.matchStrength
		}
		if a.endpointWeight != b.endpointWeight {
			return a.endpointWeight > b.endpointWeight
		}
		if a.prefixLen != b.prefixLen {
			return a.prefixLen > b.prefixLen
		}
		if a.route.Priority != b.route.Priority {
			return a.route.Priority < b.route.Priority
		}
		return a.route.ID < b.route.ID
	})
	return candidates[0].route, true
}
