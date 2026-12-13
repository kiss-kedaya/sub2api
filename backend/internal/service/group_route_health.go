package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// Real-time health and exponential cooldown for smart-routing groups.
//
// ChannelMonitorV2 snapshots aggregate over a 1h window with a 2m cache TTL,
// which is too slow to react when a cheap upstream group suddenly starts failing
// (or when the monitor is disabled). This lightweight in-memory tracker catches
// live failures per (group, model), demotes cooling groups behind healthy ones,
// and lets a single half-open probe verify recovery once cooldown expires.
const (
	routeHealthWindow          = 60 * time.Second
	routeHealthConsecutiveTrip = 3
	routeHealthRatioMinSamples = 6
	routeHealthRatioTrip       = 0.50
	routeHealthCooldownBase    = 15 * time.Second
	routeHealthCooldownCap     = 300 * time.Second
	routeHealthProbeTimeout    = 60 * time.Second
	routeHealthMaxEntries      = 5000
	routeHealthMaxWindowEvents = 64
	routeHealthMaxModelLen     = 256
)

type routeGroupHealthKey struct {
	groupID int64
	model   string
}

func normalizeRouteHealthModel(model string) string {
	m := normalizeRouteModel(model)
	if len(m) > routeHealthMaxModelLen {
		sum := sha256.Sum256([]byte(m))
		return "sha256:" + hex.EncodeToString(sum[:16])
	}
	return m
}

type routeHealthEvent struct {
	at      time.Time
	success bool
}

type routeGroupHealthState uint8

const (
	routeGroupHealthy routeGroupHealthState = iota
	routeGroupCooling
	routeGroupProbeOccupied
)

// RouteHealthOutcome classifies how a completed forward result affects
// smart-routing group health without coupling health to billing eligibility.
type RouteHealthOutcome uint8

const (
	RouteHealthOutcomeSuccess RouteHealthOutcome = iota
	// RouteHealthOutcomeNeutral resolves any claimed half-open probe without
	// clearing cooldown or recording an upstream provider failure (e.g.
	// cyber_policy refusal, request-scoped rejection, zero-output disconnect).
	RouteHealthOutcomeNeutral
	// RouteHealthOutcomeFailure records an upstream provider failure (and
	// escalates backoff if this request owns the active half-open probe),
	// e.g. Gemini HTTP 200 INTERNAL/UNAVAILABLE error envelopes.
	RouteHealthOutcomeFailure
)

type routeGroupHealthEntry struct {
	cooldownLevel  int
	cooldownUntil  time.Time
	probeInFlight  bool
	probeStartedAt time.Time
	probeGen       uint64
	lastTouched    time.Time
	events         []routeHealthEvent
}

// RouteGroupHealthTracker tracks short-term per-(group, model) failures and
// exponential cooldowns for smart-routing failover.
type RouteGroupHealthTracker struct {
	mu           sync.Mutex
	entries      map[routeGroupHealthKey]*routeGroupHealthEntry
	nextProbeGen uint64
	now          func() time.Time
}

func NewRouteGroupHealthTracker() *RouteGroupHealthTracker {
	return &RouteGroupHealthTracker{
		entries: make(map[routeGroupHealthKey]*routeGroupHealthEntry),
		now:     time.Now,
	}
}

func (t *RouteGroupHealthTracker) clock() time.Time {
	if t != nil && t.now != nil {
		return t.now()
	}
	return time.Now()
}

func (e *routeGroupHealthEntry) hasActiveCooldownOrProbe(now time.Time) bool {
	if !e.cooldownUntil.IsZero() && now.Before(e.cooldownUntil) {
		return true
	}
	return e.probeInFlight && now.Sub(e.probeStartedAt) < routeHealthProbeTimeout
}

func (t *RouteGroupHealthTracker) getOrCreateLocked(key routeGroupHealthKey, now time.Time) *routeGroupHealthEntry {
	if t.entries == nil {
		t.entries = make(map[routeGroupHealthKey]*routeGroupHealthEntry)
	}
	if entry, ok := t.entries[key]; ok {
		entry.lastTouched = now
		return entry
	}
	if len(t.entries) >= routeHealthMaxEntries && !t.evictOldestLocked(now) {
		return nil
	}
	// Detach inserted map key from any large caller request buffer.
	ownedKey := routeGroupHealthKey{
		groupID: key.groupID,
		model:   strings.Clone(key.model),
	}
	entry := &routeGroupHealthEntry{lastTouched: now}
	t.entries[ownedKey] = entry
	return entry
}

func (t *RouteGroupHealthTracker) evictOldestLocked(now time.Time) bool {
	cutoff := now.Add(-routeHealthCooldownCap * 2)
	removed := 0
	for k, e := range t.entries {
		if e.lastTouched.Before(cutoff) && !e.hasActiveCooldownOrProbe(now) {
			delete(t.entries, k)
			removed++
		}
	}
	if removed > 0 || len(t.entries) < routeHealthMaxEntries {
		return true
	}
	var oldestKey routeGroupHealthKey
	var oldestAt time.Time
	found := false
	for k, e := range t.entries {
		if e.hasActiveCooldownOrProbe(now) {
			continue
		}
		if !found || e.lastTouched.Before(oldestAt) {
			oldestKey = k
			oldestAt = e.lastTouched
			found = true
		}
	}
	if !found {
		return false
	}
	delete(t.entries, oldestKey)
	return true
}

func (e *routeGroupHealthEntry) pruneEvents(now time.Time) {
	if len(e.events) == 0 {
		return
	}
	cutoff := now.Add(-routeHealthWindow)
	keep := 0
	for keep < len(e.events) && e.events[keep].at.Before(cutoff) {
		keep++
	}
	if keep > 0 {
		copy(e.events, e.events[keep:])
		e.events = e.events[:len(e.events)-keep]
	}
}

func (e *routeGroupHealthEntry) appendEvent(now time.Time, success bool) {
	e.pruneEvents(now)
	if len(e.events) >= routeHealthMaxWindowEvents {
		copy(e.events, e.events[1:])
		e.events[len(e.events)-1] = routeHealthEvent{at: now, success: success}
		return
	}
	e.events = append(e.events, routeHealthEvent{at: now, success: success})
}

func (e *routeGroupHealthEntry) trailingConsecutiveFailures() int {
	count := 0
	for i := len(e.events) - 1; i >= 0; i-- {
		if e.events[i].success {
			break
		}
		count++
	}
	return count
}

func (e *routeGroupHealthEntry) windowFailureRatio() (total int, ratio float64) {
	total = len(e.events)
	if total == 0 {
		return 0, 0
	}
	failed := 0
	for _, ev := range e.events {
		if !ev.success {
			failed++
		}
	}
	return total, float64(failed) / float64(total)
}

func routeHealthBackoff(level int) time.Duration {
	if level <= 1 {
		return routeHealthCooldownBase
	}
	d := routeHealthCooldownBase
	for i := 1; i < level; i++ {
		if d >= routeHealthCooldownCap/2 {
			return routeHealthCooldownCap
		}
		d *= 2
	}
	if d > routeHealthCooldownCap {
		return routeHealthCooldownCap
	}
	return d
}

// RecordSuccess clears any active cooldown or half-open probe for (groupID, model)
// so traffic can return immediately to the recovered group. It also retains
// successes in the bounded sliding window so an isolated cluster of errors after
// many successes does not falsely trip the failure-ratio threshold.
func (t *RouteGroupHealthTracker) RecordSuccess(groupID int64, model string) {
	t.RecordSuccessWithProbeGen(groupID, model, 0)
}

// RecordSuccessWithProbeGen records a successful forward for (groupID, model).
// When probeGen is non-zero (a half-open probe completion), cooldown/probe state
// is cleared only if probeGen still matches the live probe (or no replacement
// cooldown/probe is active), preventing a delayed probe completion from clearing
// a newer replacement probe or fresh cooldown. When probeGen is zero (a normal
// non-probe success), any live in-flight probe owned by another request is left
// intact while ordinary cooldown fallback successes still heal immediately.
func (t *RouteGroupHealthTracker) RecordSuccessWithProbeGen(groupID int64, model string, probeGen uint64) {
	if t == nil || groupID <= 0 {
		return
	}
	key := routeGroupHealthKey{groupID: groupID, model: normalizeRouteHealthModel(model)}

	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.clock()
	entry := t.getOrCreateLocked(key, now)
	if entry == nil {
		return
	}
	entry.appendEvent(now, true)
	liveProbe := entry.probeInFlight && now.Sub(entry.probeStartedAt) < routeHealthProbeTimeout
	if probeGen > 0 {
		if entry.probeInFlight && entry.probeGen == probeGen {
			entry.cooldownLevel = 0
			entry.cooldownUntil = time.Time{}
			entry.probeInFlight = false
			entry.probeStartedAt = time.Time{}
			entry.probeGen = 0
			return
		}
		if entry.hasActiveCooldownOrProbe(now) {
			return
		}
	} else if liveProbe {
		// Do not let an unrelated non-probe success (e.g. a long stream started
		// before cooldown) clear another request's in-flight half-open probe.
		return
	}
	entry.cooldownLevel = 0
	entry.cooldownUntil = time.Time{}
	entry.probeInFlight = false
	entry.probeStartedAt = time.Time{}
	entry.probeGen = 0
}

// RecordFailure records an upstream failure for (groupID, model) and opens or
// escalates an exponential cooldown when the failure threshold is reached.
func (t *RouteGroupHealthTracker) RecordFailure(groupID int64, model string) {
	t.RecordFailureWithProbeGen(groupID, model, 0)
}

// RecordFailureWithProbeGen records an upstream failure for (groupID, model).
// Half-open probe escalation is applied only when probeGen matches the live
// probe claim so an unrelated or stale failure cannot clear another request's
// active probe or prematurely double its cooldown.
func (t *RouteGroupHealthTracker) RecordFailureWithProbeGen(groupID int64, model string, probeGen uint64) {
	if t == nil || groupID <= 0 {
		return
	}
	key := routeGroupHealthKey{groupID: groupID, model: normalizeRouteHealthModel(model)}

	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.clock()
	entry := t.getOrCreateLocked(key, now)
	if entry == nil {
		return
	}
	entry.appendEvent(now, false)

	// A failed half-open probe immediately re-enters cooldown with doubled duration,
	// but only when the failing attempt owns the active probe generation.
	if probeGen > 0 && entry.probeInFlight && entry.probeGen == probeGen {
		entry.probeInFlight = false
		entry.probeStartedAt = time.Time{}
		entry.probeGen = 0
		entry.cooldownLevel++
		entry.cooldownUntil = now.Add(routeHealthBackoff(entry.cooldownLevel))
		return
	}

	// Another request currently owns a live half-open probe: retain this failure
	// in the sliding window without clearing or escalating the live probe.
	if entry.probeInFlight && now.Sub(entry.probeStartedAt) < routeHealthProbeTimeout {
		return
	}

	// Already in active cooldown: leave the current deadline intact.
	if !entry.cooldownUntil.IsZero() && now.Before(entry.cooldownUntil) {
		return
	}

	consecutive := entry.trailingConsecutiveFailures()
	total, ratio := entry.windowFailureRatio()
	tripped := consecutive >= routeHealthConsecutiveTrip ||
		(total >= routeHealthRatioMinSamples && ratio >= routeHealthRatioTrip)
	if !tripped {
		return
	}
	if entry.cooldownLevel <= 0 {
		entry.cooldownLevel = 1
	} else {
		entry.cooldownLevel++
	}
	entry.cooldownUntil = now.Add(routeHealthBackoff(entry.cooldownLevel))
}

// IsCooling reports whether (groupID, model) is currently cooling down or has a
// half-open probe already in flight, without mutating probe state.
func (t *RouteGroupHealthTracker) IsCooling(groupID int64, model string) bool {
	if t == nil || groupID <= 0 {
		return false
	}
	key := routeGroupHealthKey{groupID: groupID, model: normalizeRouteHealthModel(model)}

	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.clock()
	entry, ok := t.entries[key]
	if !ok || entry.cooldownUntil.IsZero() {
		return false
	}
	if now.Before(entry.cooldownUntil) {
		return true
	}
	return entry.probeInFlight && now.Sub(entry.probeStartedAt) < routeHealthProbeTimeout
}

// Evaluate checks (groupID, model) for routing. When cooldown has expired and no
// probe is active, it atomically claims a single-flight half-open probe and
// returns its non-zero generation token so cleanup only releases its own claim.
// When another probe is already active, it reports routeGroupProbeOccupied with
// that probe's expiration time so callers know when the next claim can proceed.
func (t *RouteGroupHealthTracker) Evaluate(groupID int64, model string) (state routeGroupHealthState, retryAfter time.Time, probeGen uint64) {
	if t == nil || groupID <= 0 {
		return routeGroupHealthy, time.Time{}, 0
	}
	key := routeGroupHealthKey{groupID: groupID, model: normalizeRouteHealthModel(model)}

	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.clock()
	entry, ok := t.entries[key]
	if !ok || entry.cooldownUntil.IsZero() {
		return routeGroupHealthy, time.Time{}, 0
	}
	entry.lastTouched = now
	if now.Before(entry.cooldownUntil) {
		return routeGroupCooling, entry.cooldownUntil, 0
	}
	if entry.probeInFlight && now.Sub(entry.probeStartedAt) < routeHealthProbeTimeout {
		return routeGroupProbeOccupied, entry.probeStartedAt.Add(routeHealthProbeTimeout), 0
	}
	t.nextProbeGen++
	entry.probeInFlight = true
	entry.probeStartedAt = now
	entry.probeGen = t.nextProbeGen
	return routeGroupHealthy, time.Time{}, entry.probeGen
}

// ReleaseProbe releases a previously claimed half-open probe only when gen
// still matches the active probe generation, preventing a late cleanup from
// clearing a newer caller's probe slot.
func (t *RouteGroupHealthTracker) ReleaseProbe(groupID int64, model string, gen uint64) {
	if t == nil || groupID <= 0 || gen == 0 {
		return
	}
	key := routeGroupHealthKey{groupID: groupID, model: normalizeRouteHealthModel(model)}

	t.mu.Lock()
	defer t.mu.Unlock()
	if entry, ok := t.entries[key]; ok && entry.probeInFlight && entry.probeGen == gen {
		entry.probeInFlight = false
		entry.probeStartedAt = time.Time{}
		entry.probeGen = 0
	}
}

var (
	defaultRouteHealthMu      sync.RWMutex
	defaultRouteHealthTracker = NewRouteGroupHealthTracker()
)

// DefaultRouteGroupHealthTracker returns the process-wide smart-routing health tracker.
func DefaultRouteGroupHealthTracker() *RouteGroupHealthTracker {
	defaultRouteHealthMu.RLock()
	tracker := defaultRouteHealthTracker
	defaultRouteHealthMu.RUnlock()
	return tracker
}

// SetDefaultRouteGroupHealthTracker replaces the process-wide tracker (used by tests).
func SetDefaultRouteGroupHealthTracker(tracker *RouteGroupHealthTracker) {
	defaultRouteHealthMu.Lock()
	defaultRouteHealthTracker = tracker
	defaultRouteHealthMu.Unlock()
}

// SetRouteGroupHealthTracker installs an explicit health tracker on GatewayService.
func (s *GatewayService) SetRouteGroupHealthTracker(tracker *RouteGroupHealthTracker) {
	if s == nil {
		return
	}
	s.routeHealth = tracker
}

func (s *GatewayService) routeGroupHealthTracker() *RouteGroupHealthTracker {
	if s != nil && s.routeHealth != nil {
		return s.routeHealth
	}
	return DefaultRouteGroupHealthTracker()
}

// SetRouteGroupHealthTracker installs an explicit health tracker on OpenAIGatewayService.
func (s *OpenAIGatewayService) SetRouteGroupHealthTracker(tracker *RouteGroupHealthTracker) {
	if s == nil {
		return
	}
	s.routeHealth = tracker
}

func (s *OpenAIGatewayService) routeGroupHealthTracker() *RouteGroupHealthTracker {
	if s != nil && s.routeHealth != nil {
		return s.routeHealth
	}
	return DefaultRouteGroupHealthTracker()
}

type routeHealthOutcomeContextKey struct{}
type routeHealthOutcomeSkippedContextKey struct{}

// routeHealthOutcomeSnapshot is an immutable, pointer-free snapshot carried
// across detached async usage worker contexts so route health attribution and
// failure suppression survive context detachment without retaining request state.
type routeHealthOutcomeSnapshot struct {
	sourceGroupID int64
	model         string
	failed        bool
	settled       bool
	probeGen      uint64
}

// WithRouteHealthOutcomeSkipped marks a detached billing submission (such as
// partial-usage settlement before InvalidateUpstreamAffinity or standalone
// cyber refusal billing) so async usage recording does not claim or settle the
// active route health state prematurely.
func WithRouteHealthOutcomeSkipped(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, routeHealthOutcomeSkippedContextKey{}, true)
}

func routeHealthOutcomeSkipped(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	skipped, _ := ctx.Value(routeHealthOutcomeSkippedContextKey{}).(bool)
	return skipped
}

// WithRouteHealthOutcomeContext captures the active route selection and attempt
// outcome from parent onto base before detaching for async usage billing. When
// forwarding already settled health synchronously, the snapshot records
// settled=true so the queued billing worker never mutates health later.
func WithRouteHealthOutcomeContext(parent, base context.Context) context.Context {
	if base == nil {
		base = context.Background()
	}
	if parent == nil {
		return base
	}
	if routeHealthOutcomeSkipped(parent) {
		return context.WithValue(base, routeHealthOutcomeContextKey{}, routeHealthOutcomeSnapshot{settled: true})
	}
	if snap, ok := parent.Value(routeHealthOutcomeContextKey{}).(routeHealthOutcomeSnapshot); ok {
		return context.WithValue(base, routeHealthOutcomeContextKey{}, snap)
	}
	state, _ := parent.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	if state == nil {
		return base
	}
	var snap routeHealthOutcomeSnapshot
	var stopCleanup func() bool

	state.mu.Lock()
	route := state.activeRoute
	if route.sourceGroupID > 0 {
		snap = routeHealthOutcomeSnapshot{
			sourceGroupID: route.sourceGroupID,
			model:         route.model,
			failed:        route.failed,
			settled:       route.outcomeRecorded,
			probeGen:      route.probeGen,
		}
		if !route.failed && !route.outcomeRecorded {
			state.activeRoute.outcomeRecorded = true
			state.activeRoute.probePending = false
			stopCleanup = state.activeRoute.stopProbeCleanup
			state.activeRoute.stopProbeCleanup = nil
		}
	}
	state.mu.Unlock()

	if stopCleanup != nil {
		stopCleanup()
	}
	if snap.sourceGroupID > 0 || snap.settled {
		return context.WithValue(base, routeHealthOutcomeContextKey{}, snap)
	}
	return base
}

func opsStreamErrorsCountTowardsSLA(c *gin.Context) bool {
	if c == nil {
		return false
	}
	for _, ev := range GetOpsStreamErrors(c) {
		if ev.CountTowardsSLA {
			return true
		}
	}
	return false
}

// SettleRouteGroupForwardResult records the route health outcome synchronously
// upon forwarding completion (independently of the async billing queue) so
// completed half-open probes do not stay occupied while billing waits in queue,
// and non-Go-error upstream error envelopes (e.g. Gemini HTTP 200 INTERNAL) are
// classified accurately using ops stream error signals.
func (s *GatewayService) SettleRouteGroupForwardResult(ctx context.Context, c *gin.Context, apiKey *APIKey, clientRequestedModel string, result *ForwardResult) {
	if s == nil || result == nil {
		return
	}
	outcome := classifyGatewayForwardRouteOutcome(c, result)
	settleRouteGroupOutcome(ctx, s.routeGroupHealthTracker(), apiKey, clientRequestedModel, result.Model, outcome)
}

func classifyGatewayForwardRouteOutcome(c *gin.Context, result *ForwardResult) RouteHealthOutcome {
	if result == nil {
		return RouteHealthOutcomeNeutral
	}
	if result.NonBillableUpstreamError {
		if opsStreamErrorsCountTowardsSLA(c) {
			return RouteHealthOutcomeFailure
		}
		return RouteHealthOutcomeNeutral
	}
	if result.IncompleteStream && !result.ClientDisconnect {
		return RouteHealthOutcomeFailure
	}
	if result.ClientDisconnect && result.Usage.OutputTokens == 0 {
		return RouteHealthOutcomeNeutral
	}
	return RouteHealthOutcomeSuccess
}

// SettleRouteGroupForwardResult records the route health outcome synchronously
// upon OpenAI-compatible forwarding completion, excluding cyber_policy refusals
// and non-billable upstream errors from route recovery.
func (s *OpenAIGatewayService) SettleRouteGroupForwardResult(ctx context.Context, c *gin.Context, apiKey *APIKey, clientRequestedModel string, result *OpenAIForwardResult, cyberBlocked bool) {
	if s == nil || result == nil {
		return
	}
	outcome := classifyOpenAIForwardRouteOutcome(c, result, cyberBlocked)
	settleRouteGroupOutcome(ctx, s.routeGroupHealthTracker(), apiKey, clientRequestedModel, result.Model, outcome)
}

func classifyOpenAIForwardRouteOutcome(c *gin.Context, result *OpenAIForwardResult, cyberBlocked bool) RouteHealthOutcome {
	if result == nil || cyberBlocked {
		return RouteHealthOutcomeNeutral
	}
	if result.NonBillableUpstreamError {
		if opsStreamErrorsCountTowardsSLA(c) {
			return RouteHealthOutcomeFailure
		}
		return RouteHealthOutcomeNeutral
	}
	if result.IncompleteStream && !result.ClientDisconnect {
		return RouteHealthOutcomeFailure
	}
	if result.ClientDisconnect && result.Usage.OutputTokens == 0 {
		return RouteHealthOutcomeNeutral
	}
	return RouteHealthOutcomeSuccess
}

func applyRouteGroupHealthOutcome(tracker *RouteGroupHealthTracker, groupID int64, model string, probeGen uint64, outcome RouteHealthOutcome) {
	if tracker == nil || groupID <= 0 {
		return
	}
	switch outcome {
	case RouteHealthOutcomeSuccess:
		tracker.RecordSuccessWithProbeGen(groupID, model, probeGen)
	case RouteHealthOutcomeFailure:
		tracker.RecordFailureWithProbeGen(groupID, model, probeGen)
	case RouteHealthOutcomeNeutral:
		if probeGen > 0 {
			tracker.ReleaseProbe(groupID, model, probeGen)
		}
	}
}

func settleRouteGroupOutcome(ctx context.Context, tracker *RouteGroupHealthTracker, apiKey *APIKey, clientRequestedModel, fallbackModel string, outcome RouteHealthOutcome) {
	if tracker == nil {
		return
	}
	if ctx != nil {
		if routeHealthOutcomeSkipped(ctx) {
			return
		}
		if snap, ok := ctx.Value(routeHealthOutcomeContextKey{}).(routeHealthOutcomeSnapshot); ok {
			if snap.settled || snap.failed || snap.sourceGroupID <= 0 {
				return
			}
			model := snap.model
			if model == "" {
				model = firstNonEmptyModel(clientRequestedModel, fallbackModel)
			}
			applyRouteGroupHealthOutcome(tracker, snap.sourceGroupID, model, snap.probeGen, outcome)
			return
		}
		if state, ok := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts); ok && state != nil {
			var groupID int64
			var model string
			var probeGen uint64
			var stopCleanup func() bool
			var skip bool

			state.mu.Lock()
			route := state.activeRoute
			if route.sourceGroupID > 0 {
				if route.failed || route.outcomeRecorded {
					skip = true
				} else {
					state.activeRoute.outcomeRecorded = true
					state.activeRoute.probePending = false
					stopCleanup = state.activeRoute.stopProbeCleanup
					state.activeRoute.stopProbeCleanup = nil
					groupID = route.sourceGroupID
					model = route.model
					probeGen = route.probeGen
				}
			}
			state.mu.Unlock()

			if stopCleanup != nil {
				stopCleanup()
			}
			if skip {
				return
			}
			if groupID > 0 {
				if model == "" {
					model = firstNonEmptyModel(clientRequestedModel, fallbackModel)
				}
				applyRouteGroupHealthOutcome(tracker, groupID, model, probeGen, outcome)
				return
			}
		}
	}
	if outcome == RouteHealthOutcomeNeutral {
		return
	}
	var groupID int64
	if apiKey != nil && apiKey.GroupID != nil {
		groupID = *apiKey.GroupID
	}
	if groupID <= 0 {
		return
	}
	applyRouteGroupHealthOutcome(tracker, groupID, firstNonEmptyModel(clientRequestedModel, fallbackModel), 0, outcome)
}

func recordRouteGroupUsageOutcome(ctx context.Context, tracker *RouteGroupHealthTracker, apiKey *APIKey, clientRequestedModel, fallbackModel string, nonBillableUpstreamError bool) {
	outcome := RouteHealthOutcomeSuccess
	if nonBillableUpstreamError {
		outcome = RouteHealthOutcomeNeutral
	}
	settleRouteGroupOutcome(ctx, tracker, apiKey, clientRequestedModel, fallbackModel, outcome)
}

func firstNonEmptyModel(primary, fallback string) string {
	if m := strings.TrimSpace(primary); m != "" {
		return m
	}
	return strings.TrimSpace(fallback)
}
