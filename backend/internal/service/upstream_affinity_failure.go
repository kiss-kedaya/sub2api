package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
)

// Failed affinity is a preference, never authorization or global account health.
// Keep it shared across gateway processes so the next request can use another node.
type upstreamFailureCache interface {
	InvalidateFailedSession(context.Context, int64, int64, string, int64) error
	FailedUserAccounts(context.Context, int64, int64) ([]int64, error)
}

type stickyPrefetchKey struct {
	groupID int64
	key     string
}

type activeRouteSelection struct {
	seq              uint64
	apiKeyID         int64
	model            string
	session          string
	sourceGroupID    int64
	effectiveGroupID int64
	failed           bool
	outcomeRecorded  bool
	probePending     bool
	probeGen         uint64
	probeTracker     *RouteGroupHealthTracker
	stopProbeCleanup func() bool
}

type upstreamAttemptContextKey struct{}
type upstreamAttempts struct {
	mu                  sync.Mutex
	failed              map[int64]bool // value: eligible for one fallback after alternatives exhaust
	requestScopedFailed map[int64]struct{}
	failedGroups        map[int64]int // sourceGroupID -> upstream failure count in this request
	routeSeq            uint64
	activeRoute         activeRouteSelection
	fallbackUsed        bool
	historical          map[int64][]int64
	deadlines           map[int64]time.Time
	sticky              map[stickyPrefetchKey]int64
}

func withUpstreamAttempts(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts); ok {
		return ctx
	}
	return context.WithValue(ctx, upstreamAttemptContextKey{}, &upstreamAttempts{
		failed:              make(map[int64]bool),
		requestScopedFailed: make(map[int64]struct{}),
		failedGroups:        make(map[int64]int),
		historical:          make(map[int64][]int64),
		deadlines:           make(map[int64]time.Time),
		sticky:              make(map[stickyPrefetchKey]int64),
	})
}

func recordRequestScopedFailedAccount(ctx context.Context, account *Account) {
	if ctx == nil || account == nil || account.ID <= 0 {
		return
	}
	state, ok := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	if !ok || state == nil {
		return
	}
	state.mu.Lock()
	if state.requestScopedFailed == nil {
		state.requestScopedFailed = make(map[int64]struct{})
	}
	state.requestScopedFailed[account.ID] = struct{}{}
	state.mu.Unlock()
}

// requestScopedFailedAccounts returns accounts that failed only this request
// for a request/model/capability-scoped reason. They must not replace a healthy
// sticky binding belonging to the session.
func requestScopedFailedAccounts(ctx context.Context) map[int64]struct{} {
	if ctx == nil {
		return nil
	}
	state, ok := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	if !ok || state == nil {
		return nil
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if len(state.requestScopedFailed) == 0 {
		return nil
	}
	out := make(map[int64]struct{}, len(state.requestScopedFailed))
	for id := range state.requestScopedFailed {
		out[id] = struct{}{}
	}
	return out
}

func recordActiveRouteSelection(ctx context.Context, apiKeyID int64, model, session string, sourceGroupID, effectiveGroupID int64, tracker *RouteGroupHealthTracker, probeGen uint64) func() {
	normalizedModel := normalizeRouteModel(model)
	if sourceGroupID <= 0 {
		return nil
	}
	probed := probeGen > 0 && tracker != nil
	var state *upstreamAttempts
	if ctx != nil {
		state, _ = ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	}
	if state == nil {
		if !probed {
			return nil
		}
		var once sync.Once
		release := func() {
			once.Do(func() {
				tracker.ReleaseProbe(sourceGroupID, normalizedModel, probeGen)
			})
		}
		if ctx != nil && ctx.Done() != nil {
			context.AfterFunc(ctx, release)
		}
		return release
	}

	var prevTracker *RouteGroupHealthTracker
	var prevGroupID int64
	var prevModel string
	var prevGen uint64
	var prevStop func() bool

	state.mu.Lock()
	if state.activeRoute.probePending && state.activeRoute.probeTracker != nil && state.activeRoute.probeGen > 0 {
		prevTracker = state.activeRoute.probeTracker
		prevGroupID = state.activeRoute.sourceGroupID
		prevModel = state.activeRoute.model
		prevGen = state.activeRoute.probeGen
	}
	prevStop = state.activeRoute.stopProbeCleanup
	state.routeSeq++
	seq := state.routeSeq
	state.activeRoute = activeRouteSelection{
		seq:              seq,
		apiKeyID:         apiKeyID,
		model:            normalizedModel,
		session:          session,
		sourceGroupID:    sourceGroupID,
		effectiveGroupID: effectiveGroupID,
		probePending:     probed,
		probeGen:         probeGen,
		probeTracker:     tracker,
	}
	state.mu.Unlock()

	if prevStop != nil {
		prevStop()
	}
	if prevTracker != nil && prevGroupID > 0 && prevGen > 0 {
		prevTracker.ReleaseProbe(prevGroupID, prevModel, prevGen)
	}

	if !probed {
		return nil
	}

	release := func() {
		releasePendingRouteProbe(state, seq)
	}
	if ctx.Done() != nil {
		stop := context.AfterFunc(ctx, release)
		state.mu.Lock()
		if state.activeRoute.seq == seq && state.activeRoute.probePending && !state.activeRoute.outcomeRecorded {
			state.activeRoute.stopProbeCleanup = stop
			state.mu.Unlock()
		} else {
			state.mu.Unlock()
			stop()
		}
	}
	return release
}

func releasePendingRouteProbe(state *upstreamAttempts, seq uint64) {
	if state == nil {
		return
	}
	var tracker *RouteGroupHealthTracker
	var groupID int64
	var model string
	var gen uint64
	var stopCleanup func() bool

	state.mu.Lock()
	if state.activeRoute.seq == seq && state.activeRoute.probePending && !state.activeRoute.outcomeRecorded {
		state.activeRoute.probePending = false
		tracker = state.activeRoute.probeTracker
		groupID = state.activeRoute.sourceGroupID
		model = state.activeRoute.model
		gen = state.activeRoute.probeGen
		stopCleanup = state.activeRoute.stopProbeCleanup
		state.activeRoute.stopProbeCleanup = nil
	}
	state.mu.Unlock()

	if stopCleanup != nil {
		stopCleanup()
	}
	if tracker != nil && groupID > 0 && gen > 0 {
		tracker.ReleaseProbe(groupID, model, gen)
	}
}

// RecordDirectRouteSelection records model and group attribution for direct
// account selection paths (such as Gemini cached-content pinning) that bypass
// SelectAccountAlongKeyRoutes, so subsequent upstream failures update the
// matching (group, model) health entry.
func RecordDirectRouteSelection(ctx context.Context, apiKeyID int64, model, session string, groupID int64) {
	if groupID <= 0 {
		return
	}
	_ = recordActiveRouteSelection(ctx, apiKeyID, model, session, groupID, groupID, nil, 0)
}

// ResetActiveRouteAttemptOutcome starts a fresh outcome scope for the current
// route selection before a same-account retry or subsequent WebSocket turn,
// allowing the new attempt to record its own genuine success or failure without
// inheriting the previous attempt's failed/outcomeRecorded flags.
func ResetActiveRouteAttemptOutcome(ctx context.Context) {
	if ctx == nil {
		return
	}
	state, _ := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	if state == nil {
		return
	}
	var prevTracker *RouteGroupHealthTracker
	var prevGroupID int64
	var prevModel string
	var prevGen uint64
	var prevStop func() bool

	state.mu.Lock()
	if state.activeRoute.sourceGroupID > 0 {
		if state.activeRoute.probePending && state.activeRoute.probeTracker != nil && state.activeRoute.probeGen > 0 {
			prevTracker = state.activeRoute.probeTracker
			prevGroupID = state.activeRoute.sourceGroupID
			prevModel = state.activeRoute.model
			prevGen = state.activeRoute.probeGen
		}
		prevStop = state.activeRoute.stopProbeCleanup
		state.routeSeq++
		state.activeRoute.seq = state.routeSeq
		state.activeRoute.failed = false
		state.activeRoute.outcomeRecorded = false
		state.activeRoute.probePending = false
		state.activeRoute.probeGen = 0
		state.activeRoute.probeTracker = nil
		state.activeRoute.stopProbeCleanup = nil
	}
	state.mu.Unlock()

	if prevStop != nil {
		prevStop()
	}
	if prevTracker != nil && prevGroupID > 0 && prevGen > 0 {
		prevTracker.ReleaseProbe(prevGroupID, prevModel, prevGen)
	}
}

func releaseActiveRouteProbe(ctx context.Context) {
	if ctx == nil {
		return
	}
	state, _ := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	if state == nil {
		return
	}
	state.mu.Lock()
	seq := state.activeRoute.seq
	pending := state.activeRoute.probePending
	state.mu.Unlock()
	if pending {
		releasePendingRouteProbe(state, seq)
	}
}

func isOpenAICyberPolicyError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errOpenAICyberPolicyForwarded) {
		return true
	}
	return strings.HasPrefix(err.Error(), "openai cyber_policy:")
}

func requestFailedRouteGroups(ctx context.Context) map[int64]int {
	if ctx == nil {
		return nil
	}
	state, _ := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	if state == nil {
		return nil
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if len(state.failedGroups) == 0 {
		return nil
	}
	out := make(map[int64]int, len(state.failedGroups))
	for gid, count := range state.failedGroups {
		if count > 0 {
			out[gid] = count
		}
	}
	return out
}

func lookupPrefetchedStickyAccount(ctx context.Context, groupID int64, key string) (int64, bool) {
	if ctx == nil || key == "" {
		return 0, false
	}
	state, _ := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	if state == nil {
		return 0, false
	}
	state.mu.Lock()
	id, ok := state.sticky[stickyPrefetchKey{groupID: groupID, key: key}]
	state.mu.Unlock()
	return id, ok
}

func setPrefetchedStickyAccount(ctx context.Context, groupID int64, key string, accountID int64) {
	if ctx == nil || key == "" {
		return
	}
	state, _ := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	if state == nil {
		return
	}
	state.mu.Lock()
	if state.sticky == nil {
		state.sticky = make(map[stickyPrefetchKey]int64)
	}
	state.sticky[stickyPrefetchKey{groupID: groupID, key: key}] = accountID
	state.mu.Unlock()
}

func invalidatePrefetchedStickyKeys(ctx context.Context, groupID int64, keys ...string) {
	if ctx == nil || len(keys) == 0 {
		return
	}
	state, _ := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	if state == nil {
		return
	}
	state.mu.Lock()
	if state.sticky == nil {
		state.sticky = make(map[stickyPrefetchKey]int64, len(keys))
	}
	for _, key := range keys {
		if key == "" {
			continue
		}
		// Record explicit 0 (cleared) rather than deleting the entry so a retry
		// within the same request neither falls back to stale immutable
		// RequestMetadata nor re-reads a pre-delete binding from Redis while
		// the asynchronous delete is still in flight.
		state.sticky[stickyPrefetchKey{groupID: groupID, key: key}] = 0
	}
	state.mu.Unlock()
}

// resetPrefetchedStickyCache clears request-scoped sticky lookup cache entries
// when starting a new turn on a long-lived WebSocket connection.
func resetPrefetchedStickyCache(ctx context.Context) {
	if ctx == nil {
		return
	}
	state, _ := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	if state == nil {
		return
	}
	state.mu.Lock()
	clear(state.sticky)
	clear(state.requestScopedFailed)
	state.mu.Unlock()
}

// prefetchStickyAndFailedAccounts pipelines sticky-session lookup(s) together
// with historical failed-user-account reads into a single Redis round-trip and
// stores the results in the request-scoped upstreamAttempts state.
func prefetchStickyAndFailedAccounts(
	ctx context.Context,
	cache GatewayCache,
	stickyGroupID int64,
	sessionKeys []string,
	failedGroupIDs []int64,
) (map[string]int64, bool, error) {
	if ctx == nil || cache == nil {
		return nil, false, nil
	}
	prefetcher, ok := cache.(gatewayPrefetchCache)
	if !ok {
		return nil, false, nil
	}
	state, _ := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	uid, _ := ctx.Value(ctxkey.UserID).(int64)

	var missingSessions []string
	var missingGroups []int64
	if state != nil {
		state.mu.Lock()
		for _, k := range sessionKeys {
			if k == "" {
				continue
			}
			if _, exists := state.sticky[stickyPrefetchKey{groupID: stickyGroupID, key: k}]; !exists {
				missingSessions = append(missingSessions, k)
			}
		}
		if uid > 0 {
			for _, gid := range failedGroupIDs {
				if _, exists := state.historical[gid]; !exists {
					missingGroups = append(missingGroups, gid)
				}
			}
		}
		state.mu.Unlock()
	} else {
		for _, k := range sessionKeys {
			if k != "" {
				missingSessions = append(missingSessions, k)
			}
		}
		if uid > 0 {
			missingGroups = failedGroupIDs
		}
	}

	if len(missingSessions) == 0 && len(missingGroups) == 0 {
		if state == nil {
			return nil, true, nil
		}
		out := make(map[string]int64, len(sessionKeys))
		state.mu.Lock()
		for _, k := range sessionKeys {
			if k == "" {
				continue
			}
			out[k] = state.sticky[stickyPrefetchKey{groupID: stickyGroupID, key: k}]
		}
		state.mu.Unlock()
		return out, true, nil
	}

	readCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	sessions, failed, err := prefetcher.PrefetchSessionAndFailedAccounts(readCtx, stickyGroupID, missingSessions, missingGroups, uid)
	cancel()

	if state != nil {
		var merged map[string]int64
		state.mu.Lock()
		if err == nil {
			if state.sticky == nil {
				state.sticky = make(map[stickyPrefetchKey]int64, len(missingSessions))
			}
			for _, k := range missingSessions {
				state.sticky[stickyPrefetchKey{groupID: stickyGroupID, key: k}] = sessions[k]
			}
			if len(sessionKeys) > 0 {
				merged = make(map[string]int64, len(sessionKeys))
				for _, k := range sessionKeys {
					if k == "" {
						continue
					}
					merged[k] = state.sticky[stickyPrefetchKey{groupID: stickyGroupID, key: k}]
				}
			}
		}
		if len(missingGroups) > 0 {
			if state.historical == nil {
				state.historical = make(map[int64][]int64, len(missingGroups))
			}
			for _, gid := range missingGroups {
				if ids, exists := failed[gid]; exists {
					state.historical[gid] = ids
				}
			}
		}
		state.mu.Unlock()
		if err == nil && merged != nil {
			return merged, true, nil
		}
	}
	return sessions, true, err
}

// PreferAlternativeUpstream disables eager in-place retries in production loops.
// Selection performs the bounded fallback only after all unused candidates exhaust.
func PreferAlternativeUpstream(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	_, ok := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	return ok
}

func invalidateUpstreamAffinity(ctx context.Context, cache GatewayCache, groupID *int64, keys []string, account *Account, err error) {
	invalidateUpstreamAffinityWithCircuit(ctx, cache, groupID, keys, account, err, false)
}

// invalidateUpstreamAffinityWithCircuit 清理失败账号的会话粘连，并记下「本请求里这个账号失败过」。
// circuitOpen 为 true（账号刚被错误率断路器停掉）时，该账号不再具备「选号层同账号再试一次」的资格：
// 否则一个已经被摘掉的账号会在候选耗尽后被兜底逻辑重新选中（快照还没来得及更新的那几毫秒里）。
func invalidateUpstreamAffinityWithCircuit(ctx context.Context, cache GatewayCache, groupID *int64, keys []string, account *Account, err error, circuitOpen bool) {
	invalidateUpstreamAffinityWithHealth(ctx, cache, nil, nil, groupID, keys, account, err, circuitOpen)
}

// isOpsRequestScopedErrorForCurrentTurn reports whether the current request/turn
// failure was explicitly marked as a request-scoped client error. On multi-turn
// WebSocket connections it ignores a stale RequestScoped OpsStreamError left on
// OpsStreamErrorKey by an earlier turn.
func isOpsRequestScopedErrorForCurrentTurn(c *gin.Context) bool {
	if c == nil {
		return false
	}
	if v, ok := c.Get(OpsRequestScopedErrorKey); ok {
		if marked, ok := v.(bool); ok && marked {
			return true
		}
	}
	if value, ok := c.Get(OpsStreamErrorKey); ok {
		if record, ok := value.(OpsStreamError); ok && record.RequestScoped {
			if turnVal, hasTurn := c.Get(OpsStreamTurnKey); hasTurn {
				if currentTurn, ok := turnVal.(int); ok && currentTurn > 0 && record.Turn > 0 && record.Turn != currentTurn {
					return false
				}
			}
			return true
		}
	}
	return false
}

func invalidateUpstreamAffinityWithHealth(ctx context.Context, cache GatewayCache, pool *gatewayAsyncWritePool, routeHealth *RouteGroupHealthTracker, groupID *int64, keys []string, account *Account, err error, circuitOpen bool) {
	invalidateUpstreamAffinityWithHealthForContext(ctx, nil, cache, pool, routeHealth, groupID, keys, account, err, circuitOpen)
}

func invalidateUpstreamAffinityWithHealthForContext(ctx context.Context, c *gin.Context, cache GatewayCache, pool *gatewayAsyncWritePool, routeHealth *RouteGroupHealthTracker, groupID *int64, keys []string, account *Account, err error, circuitOpen bool) {
	if account == nil || err == nil || ctx == nil {
		return
	}
	var upstreamErr *UpstreamFailoverError
	hasUpstreamErr := errors.As(err, &upstreamErr)
	// Request/model/capability-scoped failures need a current-request retry at
	// most; they must not evict another session's healthy sticky binding or write
	// a group+user failure record that suppresses the account for 60 seconds.
	requestScopedFailover := hasUpstreamErr && upstreamErr != nil &&
		!upstreamErr.RequestScopedTransient &&
		(upstreamErr.Scope == GatewayFailureScopeRequest ||
			upstreamErr.Stage == GatewayFailureStageRequestCompatibility)
	requestScopedClientError := !hasUpstreamErr && isOpsRequestScopedErrorForCurrentTurn(c)
	// Local policy, client balance hold abort, request-scoped client 4xx, DeepSeek input moderation 400, a canceled client, and a downstream-canceled stream close are not an upstream failure.
	var policyErr *BetaBlockedError
	if errors.As(err, &policyErr) ||
		isBalanceHoldTopUpError(err) ||
		IsDeepSeekContentExistsRiskError(err) ||
		requestScopedClientError ||
		requestScopedFailover ||
		IsClientStreamDisconnectError(err) ||
		(errors.Is(err, context.Canceled) && ctx.Err() != nil) {
		if requestScopedClientError || requestScopedFailover {
			recordRequestScopedFailedAccount(ctx, account)
		}
		releaseActiveRouteProbe(ctx)
		return
	}
	// Neither is a provider that went silent on this one request.
	if hasUpstreamErr && upstreamErr.IsUpstreamWaitLimit() {
		releaseActiveRouteProbe(ctx)
		return
	}
	isLocalSkip := hasUpstreamErr && upstreamErr.LocalSkipWithoutUpstream
	isNeutralPolicy := isLocalSkip || isOpenAICyberPolicyError(err)
	gid := derefGroupID(groupID)
	var failedRoute activeRouteSelection
	var stopCleanup func() bool
	alreadyFailed := false
	if state, ok := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts); ok {
		retry := hasUpstreamErr && upstreamErr.ShouldRetryNextAccount() &&
			upstreamErr.RetryableOnSameAccount && account.GetPoolModeRetryCount() > 0 && !circuitOpen
		state.mu.Lock()
		state.failed[account.ID] = retry
		if retry {
			state.deadlines[account.ID] = upstreamErr.SameAccountRetryDeadline
		}
		if state.activeRoute.sourceGroupID > 0 &&
			(gid == 0 || gid == state.activeRoute.effectiveGroupID || gid == state.activeRoute.sourceGroupID) {
			failedRoute = state.activeRoute
			alreadyFailed = state.activeRoute.failed
			state.activeRoute.failed = true
			state.activeRoute.outcomeRecorded = true
			state.activeRoute.probePending = false
			stopCleanup = state.activeRoute.stopProbeCleanup
			state.activeRoute.stopProbeCleanup = nil
		} else if gid > 0 {
			failedRoute.sourceGroupID = gid
			state.activeRoute = activeRouteSelection{
				sourceGroupID:    gid,
				effectiveGroupID: gid,
				failed:           true,
				outcomeRecorded:  true,
			}
		}
		if failedRoute.sourceGroupID > 0 && !alreadyFailed && !isNeutralPolicy {
			if state.failedGroups == nil {
				state.failedGroups = make(map[int64]int)
			}
			state.failedGroups[failedRoute.sourceGroupID]++
		}
		state.mu.Unlock()
	} else if gid > 0 {
		failedRoute.sourceGroupID = gid
	}
	if stopCleanup != nil {
		stopCleanup()
	}
	if routeHealth != nil && failedRoute.sourceGroupID > 0 && !alreadyFailed {
		if isNeutralPolicy {
			// Local capability skips and content-policy refusals are not upstream
			// outages: release any claimed half-open probe without penalizing health.
			if failedRoute.probePending && failedRoute.probeGen > 0 {
				routeHealth.ReleaseProbe(failedRoute.sourceGroupID, failedRoute.model, failedRoute.probeGen)
			}
		} else {
			var probeGen uint64
			if failedRoute.probePending {
				probeGen = failedRoute.probeGen
			}
			routeHealth.RecordFailureWithProbeGen(failedRoute.sourceGroupID, failedRoute.model, probeGen)
		}
	}
	invalidatePrefetchedStickyKeys(ctx, gid, keys...)
	if cache == nil {
		return
	}
	uid, _ := ctx.Value(ctxkey.UserID).(int64)
	accountID := account.ID
	keysCopy := append([]string(nil), keys...)
	runCleanup := func(cleanup context.Context) {
		if failedRoute.apiKeyID > 0 && failedRoute.session != "" && failedRoute.sourceGroupID > 0 {
			if deleter, ok := cache.(RouteGroupBindingDeleter); ok {
				_ = deleter.DeleteRouteGroup(cleanup, failedRoute.apiKeyID, failedRoute.model, failedRoute.session, failedRoute.sourceGroupID)
			}
		}
		if batch, ok := cache.(gatewayFailedSessionsBatchCache); ok && len(keysCopy) > 1 {
			_ = batch.InvalidateFailedSessionsBatch(cleanup, gid, uid, keysCopy, accountID)
			return
		}
		for _, key := range keysCopy {
			if shared, ok := cache.(upstreamFailureCache); ok {
				_ = shared.InvalidateFailedSession(cleanup, gid, uid, key, accountID)
			} else if key != "" {
				// Compatibility with non-Redis caches. Redis uses atomic compare/delete.
				if bound, e := cache.GetSessionAccountID(cleanup, gid, key); e == nil && bound == accountID {
					_ = cache.DeleteSessionAccountID(cleanup, gid, key)
				}
			}
		}
	}
	if pool != nil {
		shardKey := ""
		if len(keysCopy) > 0 && keysCopy[0] != "" {
			shardKey = stickySessionShardKey(gid, keysCopy[0])
		}
		_ = pool.DispatchOrSyncKeyed(ctx, shardKey, "invalidate_failed_session", func(opCtx context.Context) error {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(opCtx), gatewayAsyncWriteTimeout)
			defer cancel()
			runCleanup(cleanup)
			return nil
		})
		return
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), gatewayAsyncWriteTimeout)
	defer cancel()
	runCleanup(cleanup)
}

func (s *GatewayService) InvalidateUpstreamAffinity(ctx context.Context, c *gin.Context, groupID *int64, session string, account *Account, err error) {
	if s != nil {
		invalidateUpstreamAffinityWithHealthForContext(ctx, c, s.cache, &s.asyncSessionWrites, s.routeGroupHealthTracker(), groupID, []string{session}, account, err, account != nil && account.IsCircuitBreakerEnabled() && s.rateLimitService.AccountCircuitOpen(account.ID))
	}
}

func (s *OpenAIGatewayService) InvalidateUpstreamAffinity(ctx context.Context, c *gin.Context, groupID *int64, session string, account *Account, err error) {
	if s == nil {
		return
	}
	keys := []string{s.openAISessionCacheKey(session)}
	if legacy := s.openAILegacySessionCacheKey(ctx, session); legacy != "" {
		keys = append(keys, legacy)
	}
	invalidateUpstreamAffinityWithHealthForContext(ctx, c, s.cache, &s.asyncSessionWrites, s.routeGroupHealthTracker(), groupID, keys, account, err, account != nil && account.IsCircuitBreakerEnabled() && s.rateLimitService.AccountCircuitOpen(account.ID))
}

// selectWithUpstreamPreferences preserves all caller exclusions (profit veto,
// busy slots, failed attempts). A second pass relaxes only historical preference;
// a final pass permits at most one explicitly retryable failure for this request.
func selectWithUpstreamPreferences(ctx context.Context, cache GatewayCache, key *APIKey, excluded map[int64]struct{}, selectOne func(map[int64]struct{}) (*AccountSelectionResult, OpenAIAccountScheduleDecision, *APIKey, error)) (*AccountSelectionResult, OpenAIAccountScheduleDecision, *APIKey, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	strict := make(map[int64]struct{}, len(excluded))
	for id := range excluded {
		strict[id] = struct{}{}
	}
	state, _ := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	if state != nil {
		state.mu.Lock()
		for id := range state.failed {
			strict[id] = struct{}{}
		}
		state.mu.Unlock()
	}
	preferred := make(map[int64]struct{}, len(strict))
	for id := range strict {
		preferred[id] = struct{}{}
	}
	if shared, ok := cache.(upstreamFailureCache); ok && key != nil {
		uid, _ := ctx.Value(ctxkey.UserID).(int64)
		if uid > 0 {
			candidateGroupIDs := key.CandidateGroupIDs()
			var uncachedGroupIDs []int64
			if state != nil {
				state.mu.Lock()
				for _, gid := range candidateGroupIDs {
					if ids, cached := state.historical[gid]; cached {
						for _, id := range ids {
							preferred[id] = struct{}{}
						}
					} else {
						uncachedGroupIDs = append(uncachedGroupIDs, gid)
					}
				}
				state.mu.Unlock()
			} else {
				uncachedGroupIDs = candidateGroupIDs
			}

			if len(uncachedGroupIDs) > 1 {
				if batch, hasBatch := cache.(gatewayFailedUserAccountsBatchCache); hasBatch {
					readCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
					batchResult, _ := batch.FailedUserAccountsBatch(readCtx, uncachedGroupIDs, uid)
					cancel()
					if state != nil {
						state.mu.Lock()
						for _, gid := range uncachedGroupIDs {
							if ids, exists := batchResult[gid]; exists {
								state.historical[gid] = ids
								for _, id := range ids {
									preferred[id] = struct{}{}
								}
							}
						}
						state.mu.Unlock()
					} else {
						for _, gid := range uncachedGroupIDs {
							for _, id := range batchResult[gid] {
								preferred[id] = struct{}{}
							}
						}
					}
					uncachedGroupIDs = nil
				}
			}

			for _, gid := range uncachedGroupIDs {
				var ids []int64
				if state != nil {
					readCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
					ids, _ = shared.FailedUserAccounts(readCtx, gid, uid)
					cancel()
					state.mu.Lock()
					state.historical[gid] = ids
					state.mu.Unlock()
				} else {
					ids, _ = shared.FailedUserAccounts(ctx, gid, uid)
				}
				for _, id := range ids {
					preferred[id] = struct{}{}
				}
			}
		}
	}
	result, decision, routed, err := selectOne(preferred)
	if err == nil || !shouldContinueAlongKeyRoutes(err) {
		return result, decision, routed, err
	}
	if len(preferred) > len(strict) {
		result, decision, routed, err = selectOne(strict)
		if err == nil || !shouldContinueAlongKeyRoutes(err) {
			return result, decision, routed, err
		}
	}
	if state == nil {
		return result, decision, routed, err
	}
	state.mu.Lock()
	canRetry := false
	if !state.fallbackUsed {
		for id, retry := range state.failed {
			deadline := state.deadlines[id]
			if retry && (deadline.IsZero() || time.Now().Before(deadline)) {
				delete(strict, id)
				canRetry = true
			}
		}
		if canRetry {
			state.fallbackUsed = true
		}
	}
	state.mu.Unlock()
	if canRetry {
		// Reserve the request's single fallback without holding mu across selection.
		// A cooldown-only rejection must leave that reservation for the bypass pass.
		if ctx.Err() == nil {
			result, decision, routed, err = selectOne(strict)
		}
		if err != nil || result == nil || result.Account == nil {
			state.mu.Lock()
			state.fallbackUsed = false
			state.mu.Unlock()
		}
	}
	return result, decision, routed, err
}
