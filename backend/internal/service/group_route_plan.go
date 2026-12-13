package service

import (
	"context"
	"log/slog"
	"math"
	"sort"
	"time"
)

// Smart routing: which of a key's groups is tried first.
//
// A key with several groups used to try them in the order the owner listed them,
// and (2.3.153 on) in the order of the monitor's quality score. Both changed the
// order under a running conversation, and every change moved it onto another
// upstream account whose prompt cache was cold: the user paid for the same prefix
// again and again.
//
// The rules now:
//
//  1. Every candidate group is scored for the requested model with price-first
//     weighting across five signals: effective rate multiplier (cost), success
//     rate (with a multiplicative reliability soft gate so a cheap failing group
//     never outranks a healthy one), cache rate, first-token time, and the
//     owner's list order as tie-breaker.
//  2. Live failover layers strictly separate groups without dropping any:
//     healthy untried groups come first, cooling groups come next (earliest
//     recovery first, with single-flight half-open probes), and groups that
//     already failed in this request are demoted to the back so retries
//     immediately fail over across groups.
//  3. A session is bound to the group that served it (per API key + model + session).
//     A bound session goes to its group first. It is judged again only when
//     - that group cannot supply an account for this request (an error),
//     - this request has already failed upstream once (the failover retry),
//     - the real-time health tracker has put that group into cooldown, or
//     - the monitor shows that group failing most of its requests.
//     A session without a binding (a new one) is judged by the score, and bound to
//     whichever group then serves it.
//  4. Scoring and binding only reorder the candidates. Authorization, allow-lists,
//     platform fit and billing admission are still enforced per candidate by the
//     route iterator, exactly as before.
const (
	routeWeightCost     = 0.48
	routeWeightSuccess  = 0.30
	routeWeightCache    = 0.12
	routeWeightTTFT     = 0.08
	routeWeightPriority = 0.02

	// Scores closer than this are a tie, and a tie goes to the owner's order. It
	// keeps small, noisy differences in the monitor numbers from reshuffling groups.
	routeScoreResolution = 0.02

	// When a free group (rate <= 0) competes with paid groups, discount paid
	// groups so the free group strictly leads while preserving paid ratios.
	routePaidVsFreeFactor = 0.85

	// Multiplicative reliability soft gate (Akhub-style): healthy groups
	// (>= 75% success) take no penalty, while degraded groups are smoothly
	// suppressed so low price cannot mask high failure rates.
	routeReliabilityGateKnee  = 0.75
	routeReliabilityGatePower = 1.5

	// A bound group whose success rate over the monitor window is below this (with
	// enough samples) counts as failing, and its sessions are judged again.
	routeBoundMinSuccessRate = 0.5

	// Redis is consulted on the request path: never wait long, never fail a request
	// because of it. Allow enough headroom for cross-region replicas (~70ms RTT)
	// while still failing open well under a second when Redis stalls.
	routeGroupBindingTimeout = 250 * time.Millisecond
)

// RouteGroupBindingCache remembers which of a key's groups served a session. The
// Redis gateway cache implements it; a cache that does not simply disables the
// binding and groups are judged by score alone.
type RouteGroupBindingCache interface {
	// GetRouteGroup returns the bound group, or ErrStickySessionNotFound.
	GetRouteGroup(ctx context.Context, apiKeyID int64, model, sessionHash string) (int64, error)
	SetRouteGroup(ctx context.Context, apiKeyID int64, model, sessionHash string, groupID int64, ttl time.Duration) error
}

// RouteGroupBindingDeleter optionally removes a session's route group binding
// on upstream failure, only when it still points to expectedGroupID.
type RouteGroupBindingDeleter interface {
	DeleteRouteGroup(ctx context.Context, apiKeyID int64, model, sessionHash string, expectedGroupID int64) error
}

// routeGroupDeps is what planning needs from a gateway service. Every field may
// be nil: the plan then simply knows less and scores those things neutral.
type routeGroupDeps struct {
	quality  map[int64]GroupRouteQualitySnapshot
	health   *RouteGroupHealthTracker
	bindings RouteGroupBindingCache
	ttl      time.Duration
	// group is a cheap, in-process lookup; nil means unknown.
	group func(id int64) *Group
	// rate resolves the user's effective multiplier from warm local state only.
	rate func(userID, groupID int64, groupDefault float64) float64
}

// routeGroupPlan is the order to try a key's groups in, plus what is needed to
// remember the group that finally served the request.
type routeGroupPlan struct {
	Order []int64
	// Bound is the group the session was bound to and still is (0 when the
	// session is new or is being judged again).
	Bound int64

	health       *RouteGroupHealthTracker
	probedGroups map[int64]uint64
	bindings     RouteGroupBindingCache
	ttl          time.Duration
	apiKeyID     int64
	model        string
	session      string
}

// planRouteGroups orders `groupIDs` (the owner's priority order) for one request.
func planRouteGroups(ctx context.Context, deps routeGroupDeps, apiKey *APIKey, groupIDs []int64, model, sessionHash string) routeGroupPlan {
	plan := routeGroupPlan{Order: groupIDs}
	if apiKey == nil || len(groupIDs) < 2 {
		return plan
	}
	model = normalizeRouteModel(model)
	plan.health = deps.health
	plan.model = model
	userID := apiKey.UserID
	if userID <= 0 && apiKey.User != nil {
		userID = apiKey.User.ID
	}

	groups := make(map[int64]*Group, len(groupIDs))
	rates := make(map[int64]float64, len(groupIDs))
	for _, id := range groupIDs {
		if deps.group == nil {
			break
		}
		group := deps.group(id)
		if group == nil {
			continue
		}
		groups[id] = group
		if deps.rate != nil {
			if rate := deps.rate(userID, id, group.RateMultiplier); rate >= 0 && !math.IsNaN(rate) && !math.IsInf(rate, 0) {
				rates[id] = rate
			}
		}
	}

	failedInRequest := requestFailedRouteGroups(ctx)
	cooling := make(map[int64]bool, len(groupIDs))
	probeOccupied := make(map[int64]bool, len(groupIDs))
	retryAfter := make(map[int64]time.Time, len(groupIDs))
	excludedFromBaseline := make(map[int64]bool, len(groupIDs))
	for _, id := range groupIDs {
		if failedInRequest[id] > 0 {
			excludedFromBaseline[id] = true
			if deps.health != nil && deps.health.IsCooling(id, model) {
				cooling[id] = true
			}
		} else if deps.health != nil {
			state, until, gen := deps.health.Evaluate(id, model)
			switch state {
			case routeGroupCooling:
				cooling[id] = true
				retryAfter[id] = until
				excludedFromBaseline[id] = true
			case routeGroupProbeOccupied:
				probeOccupied[id] = true
				retryAfter[id] = until
				excludedFromBaseline[id] = true
			default:
				if gen > 0 {
					if plan.probedGroups == nil {
						plan.probedGroups = make(map[int64]uint64)
					}
					plan.probedGroups[id] = gen
				}
			}
		}
		if routeBoundGroupFailing(deps.quality, id, model) {
			excludedFromBaseline[id] = true
		}
	}

	cost := routeCostTermsWithExcluded(groupIDs, groups, rates, model, excludedFromBaseline, apiKey.EffectiveSubsiteID())
	scores := make(map[int64]float64, len(groupIDs))
	last := float64(len(groupIDs) - 1)
	for i, id := range groupIDs {
		quality, known := deps.quality[id].lookup(model)
		success, cache, ttft := routeQualityTerms(quality, known)
		priority := 1 - float64(i)/last
		raw := routeWeightSuccess*success + routeWeightCache*cache + routeWeightTTFT*ttft +
			routeWeightCost*cost[id] + routeWeightPriority*priority
		scores[id] = raw * routeReliabilityGate(quality, known)
	}
	plan.Order = rankRouteGroupsWithTiers(groupIDs, scores, cooling, probeOccupied, retryAfter, failedInRequest)

	// No session to bind (no client session signal, or no Redis): the score decides.
	if deps.bindings == nil || sessionHash == "" || apiKey.ID <= 0 {
		return plan
	}
	plan.bindings, plan.ttl = deps.bindings, deps.ttl
	plan.apiKeyID, plan.model, plan.session = apiKey.ID, model, sessionHash

	// This request already failed upstream once: that is the "error" that allows a
	// new judgement, so the binding is not consulted.
	if requestHasUpstreamFailure(ctx) {
		return plan
	}
	bound := plan.readBinding(ctx)
	if bound <= 0 || !containsGroupID(groupIDs, bound) {
		return plan
	}
	if cooling[bound] || probeOccupied[bound] || routeBoundGroupFailing(deps.quality, bound, model) {
		// Best-effort CAS delete so a stale binding to a cooling/failing group
		// is cleared even if no replacement group succeeds in this request.
		plan.clearBinding(ctx, bound)
		return plan
	}
	if boundGroup := groups[bound]; boundGroup != nil && !boundGroup.IsActiveForSubsiteID(apiKey.EffectiveSubsiteID()) {
		return plan
	}
	plan.Bound = bound
	plan.Order = moveGroupToFront(plan.Order, bound)
	return plan
}

// probeGenFor returns the half-open probe generation token claimed for groupID (0 if none).
func (p routeGroupPlan) probeGenFor(groupID int64) uint64 {
	if len(p.probedGroups) == 0 {
		return 0
	}
	return p.probedGroups[groupID]
}

// releaseUnusedProbes releases any half-open probe slot claimed during planning
// for groups that were not selected to handle the request.
func (p routeGroupPlan) releaseUnusedProbes(selectedGroupID int64) {
	if p.health == nil || len(p.probedGroups) == 0 {
		return
	}
	for gid, gen := range p.probedGroups {
		if gid != selectedGroupID && gen > 0 {
			p.health.ReleaseProbe(gid, p.model, gen)
		}
	}
}

func (p *routeGroupPlan) readBinding(ctx context.Context) int64 {
	readCtx, cancel := context.WithTimeout(ctx, routeGroupBindingTimeout)
	defer cancel()
	id, err := p.bindings.GetRouteGroup(readCtx, p.apiKeyID, p.model, p.session)
	if err != nil {
		// A miss is the normal new-session case; anything else is Redis trouble, and
		// the request must not depend on it.
		return 0
	}
	return id
}

func (p routeGroupPlan) clearBinding(ctx context.Context, expectedGroupID int64) {
	if p.bindings == nil || p.session == "" || p.apiKeyID <= 0 || expectedGroupID <= 0 {
		return
	}
	deleter, ok := p.bindings.(RouteGroupBindingDeleter)
	if !ok {
		return
	}
	deleteCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), routeGroupBindingTimeout)
	defer cancel()
	if err := deleter.DeleteRouteGroup(deleteCtx, p.apiKeyID, p.model, p.session, expectedGroupID); err != nil {
		slog.Debug("route_group.clear_binding_failed", "api_key_id", p.apiKeyID, "group_id", expectedGroupID, "error", err)
	}
}

// remember binds the session to the group that served this request. `groupID` is
// the group's place in the key's own list, not a Claude fallback group it may have
// been redirected to, so the same list entry comes first next time.
func (p routeGroupPlan) remember(ctx context.Context, groupID int64) {
	if p.bindings == nil || p.session == "" || groupID <= 0 {
		return
	}
	// The request may already be finished or cancelled; the binding is still worth writing.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*routeGroupBindingTimeout)
	defer cancel()
	if err := p.bindings.SetRouteGroup(writeCtx, p.apiKeyID, p.model, p.session, groupID, p.ttl); err != nil {
		slog.Debug("route_group.bind_failed", "api_key_id", p.apiKeyID, "group_id", groupID, "error", err)
		return
	}
	if p.Bound != 0 && p.Bound != groupID {
		slog.Debug("route_group.rebound", "api_key_id", p.apiKeyID, "from", p.Bound, "to", groupID)
	}
}

// routeQualityTerms turns monitor numbers into 0..1 terms; unknown is neutral.
func routeQualityTerms(q GroupRouteQuality, known bool) (success, cache, ttft float64) {
	if !known {
		return groupRouteQualityNeutralScore, groupRouteQualityNeutralScore, groupRouteQualityNeutralScore
	}
	success, cache = clampUnit(q.SuccessRate), clampUnit(q.CacheRate)
	ttft = groupRouteQualityNeutralScore
	if q.TTFTMs > 0 {
		ttft = clampUnit(1 - q.TTFTMs/groupRouteQualityTTFTTargetMs)
	}
	return success, cache, ttft
}

// routeReliabilityGate applies a smooth multiplicative penalty when monitor
// evidence shows a group's success rate falling below routeReliabilityGateKnee,
// preventing a cheap failing group from outranking a healthy one.
func routeReliabilityGate(q GroupRouteQuality, known bool) float64 {
	if !known {
		return 1
	}
	sr := clampUnit(q.SuccessRate)
	if sr >= routeReliabilityGateKnee {
		return 1
	}
	return math.Pow(sr/routeReliabilityGateKnee, routeReliabilityGatePower)
}

// routeGroupComparableByRate reports whether a group's multiplier says something
// about what this request would cost: a complete, active, token-priced group that
// is allowed to serve the model. Subscription groups are paid for up front and an
// incomplete group has no trustworthy multiplier, so both stay neutral.
func routeGroupComparableByRate(group *Group, model string, userSubsiteID *int64) bool {
	return group != nil && group.Hydrated && group.IsActiveForSubsiteID(userSubsiteID) && !group.IsSubscriptionType() &&
		groupAllowsRequestedModel(group, model)
}

// routeCostTerms scores price: the cheapest comparable group gets 1 and a group that
// costs k times as much gets 1/k; when a free group competes with paid groups, paid
// groups are discounted by routePaidVsFreeFactor so free strictly leads. With fewer
// than two comparable groups there is nothing to compare and everyone stays neutral.
func routeCostTerms(groupIDs []int64, groups map[int64]*Group, rates map[int64]float64, model string, userSubsiteIDs ...*int64) map[int64]float64 {
	var userSubsiteID *int64
	if len(userSubsiteIDs) > 0 {
		userSubsiteID = userSubsiteIDs[0]
	}
	return routeCostTermsWithExcluded(groupIDs, groups, rates, model, nil, userSubsiteID)
}

// routeCostTermsWithExcluded excludes failing/cooling groups from setting the
// price baseline unless every comparable group is excluded, so a cheap broken
// group does not compress the price spread among healthy alternatives.
func routeCostTermsWithExcluded(groupIDs []int64, groups map[int64]*Group, rates map[int64]float64, model string, excluded map[int64]bool, userSubsiteID *int64) map[int64]float64 {
	terms := make(map[int64]float64, len(groupIDs))
	comparableIDs := make([]int64, 0, len(groupIDs))
	baselineIDs := make([]int64, 0, len(groupIDs))
	for _, id := range groupIDs {
		terms[id] = groupRouteQualityNeutralScore
		if _, ok := rates[id]; !ok || !routeGroupComparableByRate(groups[id], model, userSubsiteID) {
			continue
		}
		comparableIDs = append(comparableIDs, id)
		if !excluded[id] {
			baselineIDs = append(baselineIDs, id)
		}
	}
	if len(comparableIDs) < 2 {
		return terms
	}
	if len(baselineIDs) == 0 {
		baselineIDs = comparableIDs
	}
	hasFree := false
	minPaid := math.Inf(1)
	for _, id := range baselineIDs {
		rate := rates[id]
		if rate <= 0 {
			hasFree = true
			continue
		}
		if rate < minPaid {
			minPaid = rate
		}
	}
	if math.IsInf(minPaid, 1) {
		// When all healthy baseline groups are free, keep relative price ordering
		// among cooling paid fallback groups using the cheapest paid rate overall.
		for _, id := range comparableIDs {
			rate := rates[id]
			if rate > 0 && rate < minPaid {
				minPaid = rate
			}
		}
	}
	for _, id := range comparableIDs {
		rate := rates[id]
		if rate <= 0 {
			terms[id] = 1
			continue
		}
		if hasFree {
			if math.IsInf(minPaid, 1) {
				terms[id] = 0
				continue
			}
			terms[id] = clampUnit((minPaid / rate) * routePaidVsFreeFactor)
			continue
		}
		if math.IsInf(minPaid, 1) {
			terms[id] = 1
			continue
		}
		terms[id] = clampUnit(minPaid / rate)
	}
	return terms
}

// rankRouteGroupsWithTiers applies strict failover layering on top of score
// ranking without ever dropping a candidate group:
//
//  1. Healthy groups (including a half-open probe claimed by this request) not
//     yet failed in this request (price-first score order).
//  2. Ordinary cooling groups not yet failed in this request (earliest recovery
//     first, then score) so all-cooling pools fall back cleanly.
//  3. Probe-occupied groups (another request currently holds the single-flight
//     half-open probe), ordered by earliest probe expiry first, strictly behind
//     ordinary cooling groups so concurrent callers do not pile onto an active
//     probe.
//  4. Groups that already failed in this request (fewest failures first,
//     non-cooling before cooling, then score) so retries immediately fail over
//     to untried groups before cycling back.
func rankRouteGroupsWithTiers(groupIDs []int64, scores map[int64]float64, cooling, probeOccupied map[int64]bool, retryAfter map[int64]time.Time, failedInRequest map[int64]int) []int64 {
	if len(cooling) == 0 && len(probeOccupied) == 0 && len(failedInRequest) == 0 {
		return rankRouteGroups(groupIDs, scores)
	}
	healthy := make([]int64, 0, len(groupIDs))
	coolingIDs := make([]int64, 0)
	occupiedIDs := make([]int64, 0)
	failedByCount := make(map[int][]int64)
	for _, id := range groupIDs {
		if n := failedInRequest[id]; n > 0 {
			failedByCount[n] = append(failedByCount[n], id)
			continue
		}
		if cooling[id] {
			coolingIDs = append(coolingIDs, id)
			continue
		}
		if probeOccupied[id] {
			occupiedIDs = append(occupiedIDs, id)
			continue
		}
		healthy = append(healthy, id)
	}

	sortByRetryAfter := func(ids []int64) []int64 {
		ranked := rankRouteGroups(ids, scores)
		sort.SliceStable(ranked, func(i, j int) bool {
			ti, tj := retryAfter[ranked[i]], retryAfter[ranked[j]]
			if ti.IsZero() || tj.IsZero() {
				return !ti.IsZero() && tj.IsZero()
			}
			return ti.Before(tj)
		})
		return ranked
	}

	out := make([]int64, 0, len(groupIDs))
	if len(healthy) > 0 {
		out = append(out, rankRouteGroups(healthy, scores)...)
	}
	if len(coolingIDs) > 0 {
		out = append(out, sortByRetryAfter(coolingIDs)...)
	}
	if len(occupiedIDs) > 0 {
		out = append(out, sortByRetryAfter(occupiedIDs)...)
	}
	if len(failedByCount) > 0 {
		counts := make([]int, 0, len(failedByCount))
		for n := range failedByCount {
			counts = append(counts, n)
		}
		sort.Ints(counts)
		for _, n := range counts {
			bucket := failedByCount[n]
			nonCooling := make([]int64, 0, len(bucket))
			bucketCooling := make([]int64, 0)
			for _, id := range bucket {
				if cooling[id] || probeOccupied[id] {
					bucketCooling = append(bucketCooling, id)
				} else {
					nonCooling = append(nonCooling, id)
				}
			}
			if len(nonCooling) > 0 {
				out = append(out, rankRouteGroups(nonCooling, scores)...)
			}
			if len(bucketCooling) > 0 {
				out = append(out, rankRouteGroups(bucketCooling, scores)...)
			}
		}
	}
	return out
}

// rankRouteGroups orders groups by score, highest first. Scores within
// routeScoreResolution of the best remaining one are a tie, and the tie goes to the
// group the owner listed first. It never drops a group.
func rankRouteGroups(groupIDs []int64, scores map[int64]float64) []int64 {
	remaining := append([]int64(nil), groupIDs...)
	out := make([]int64, 0, len(groupIDs))
	for len(remaining) > 0 {
		best := math.Inf(-1)
		for _, id := range remaining {
			if scores[id] > best {
				best = scores[id]
			}
		}
		pick := 0
		for i, id := range remaining {
			if scores[id] >= best-routeScoreResolution {
				pick = i
				break
			}
		}
		out = append(out, remaining[pick])
		remaining = append(remaining[:pick], remaining[pick+1:]...)
	}
	return out
}

func routeBoundGroupFailing(quality map[int64]GroupRouteQualitySnapshot, groupID int64, model string) bool {
	q, known := quality[groupID].lookup(model)
	return known && q.SuccessRate < routeBoundMinSuccessRate
}

func containsGroupID(ids []int64, id int64) bool {
	for _, candidate := range ids {
		if candidate == id {
			return true
		}
	}
	return false
}

// moveGroupToFront returns a copy of ids with id first and the rest in order.
func moveGroupToFront(ids []int64, id int64) []int64 {
	out := make([]int64, 0, len(ids))
	out = append(out, id)
	for _, candidate := range ids {
		if candidate != id {
			out = append(out, candidate)
		}
	}
	return out
}

type routeSessionContextKey struct{}

// withRouteSessionHash carries the client's session hash down to group selection;
// the OpenAI-compatible entry points derive it before selection starts.
func withRouteSessionHash(ctx context.Context, sessionHash string) context.Context {
	if sessionHash == "" {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, routeSessionContextKey{}, sessionHash)
}

func routeSessionHashFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	hash, _ := ctx.Value(routeSessionContextKey{}).(string)
	return hash
}

// requestHasUpstreamFailure reports whether an upstream attempt of this request has
// already failed. The state is installed once per request by
// PrepareSchedulerRequestContext and shared by every retry.
func requestHasUpstreamFailure(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	state, _ := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	if state == nil {
		return false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return len(state.failed) > 0 || len(state.failedGroups) > 0
}

// routeGroupLookup is the cheap group lookup planning uses: the key's own group when
// it matches, else the scheduler snapshot's in-process copy. It never touches the
// database; a cold snapshot just means unknown.
func routeGroupLookup(ctx context.Context, apiKey *APIKey, snapshot *SchedulerSnapshotService) func(int64) *Group {
	return func(id int64) *Group {
		if apiKey != nil && apiKey.Group != nil && apiKey.Group.ID == id {
			return apiKey.Group
		}
		if snapshot == nil {
			return nil
		}
		group, err := snapshot.GetGroupByIDLite(ctx, id)
		if err != nil {
			return nil
		}
		return group
	}
}

// routeGroupDeps wires planning to the Claude/Gemini gateway service.
func (s *GatewayService) routeGroupDeps(ctx context.Context, apiKey *APIKey) routeGroupDeps {
	rateFn := s.getUserGroupRateMultiplierSnapshotOnly
	if apiKey != nil && apiKey.TeamID != nil && *apiKey.TeamID > 0 {
		rateFn = func(userID, groupID int64, groupDefault float64) float64 {
			return s.resolveAPIKeyRateMultiplierSnapshotOnly(apiKey, userID, groupID, groupDefault)
		}
	}
	deps := routeGroupDeps{
		quality: s.groupRouteQualityCache().Current(ctx),
		health:  s.routeGroupHealthTracker(),
		ttl:     stickySessionTTL,
		group:   routeGroupLookup(ctx, apiKey, s.schedulerSnapshot),
		rate:    rateFn,
	}
	if bindings, ok := s.cache.(RouteGroupBindingCache); ok {
		deps.bindings = bindings
	}
	return deps
}

// routeGroupDeps wires planning to the OpenAI-compatible gateway service, which
// shares the process-default quality cache.
func (s *OpenAIGatewayService) routeGroupDeps(ctx context.Context, apiKey *APIKey) routeGroupDeps {
	ttl := openaiStickySessionTTL
	if s.cfg != nil && s.cfg.Gateway.OpenAIWS.StickySessionTTLSeconds > 0 {
		ttl = time.Duration(s.cfg.Gateway.OpenAIWS.StickySessionTTLSeconds) * time.Second
	}
	rateFn := s.resolveUserGroupRateMultiplierSnapshotOnly
	if apiKey != nil && apiKey.TeamID != nil && *apiKey.TeamID > 0 {
		rateFn = func(userID, groupID int64, groupDefault float64) float64 {
			return s.resolveAPIKeyRateMultiplierSnapshotOnly(apiKey, userID, groupID, groupDefault)
		}
	}
	deps := routeGroupDeps{
		quality: DefaultGroupRouteQualityCache().Current(ctx),
		health:  s.routeGroupHealthTracker(),
		ttl:     ttl,
		group:   routeGroupLookup(ctx, apiKey, s.schedulerSnapshot),
		rate:    rateFn,
	}
	if bindings, ok := s.cache.(RouteGroupBindingCache); ok {
		deps.bindings = bindings
	}
	return deps
}
