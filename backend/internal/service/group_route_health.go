package service

import (
	"context"
	"strings"
	"sync"
	"time"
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
)

type routeGroupHealthKey struct {
	groupID int64
	model   string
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

type routeGroupHealthEntry struct {
	consecutiveFailures int
	cooldownLevel       int
	cooldownUntil       time.Time
	probeInFlight       bool
	probeStartedAt      time.Time
	probeGen            uint64
	lastTouched         time.Time
	events              []routeHealthEvent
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
	entry := &routeGroupHealthEntry{lastTouched: now}
	t.entries[key] = entry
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
	if t == nil || groupID <= 0 {
		return
	}
	key := routeGroupHealthKey{groupID: groupID, model: normalizeRouteModel(model)}
	now := t.clock()

	t.mu.Lock()
	defer t.mu.Unlock()
	entry := t.getOrCreateLocked(key, now)
	if entry == nil {
		return
	}
	entry.consecutiveFailures = 0
	entry.cooldownLevel = 0
	entry.cooldownUntil = time.Time{}
	entry.probeInFlight = false
	entry.probeStartedAt = time.Time{}
	entry.probeGen = 0
	entry.appendEvent(now, true)
}

// RecordFailure records an upstream failure for (groupID, model) and opens or
// escalates an exponential cooldown when the failure threshold is reached.
func (t *RouteGroupHealthTracker) RecordFailure(groupID int64, model string) {
	if t == nil || groupID <= 0 {
		return
	}
	key := routeGroupHealthKey{groupID: groupID, model: normalizeRouteModel(model)}
	now := t.clock()

	t.mu.Lock()
	defer t.mu.Unlock()
	entry := t.getOrCreateLocked(key, now)
	if entry == nil {
		return
	}
	entry.appendEvent(now, false)
	entry.consecutiveFailures++

	// A failed half-open probe immediately re-enters cooldown with doubled duration.
	if entry.probeInFlight {
		entry.probeInFlight = false
		entry.probeStartedAt = time.Time{}
		entry.probeGen = 0
		entry.cooldownLevel++
		entry.cooldownUntil = now.Add(routeHealthBackoff(entry.cooldownLevel))
		return
	}

	// Already in active cooldown: leave the current deadline intact.
	if !entry.cooldownUntil.IsZero() && now.Before(entry.cooldownUntil) {
		return
	}

	total, ratio := entry.windowFailureRatio()
	tripped := entry.consecutiveFailures >= routeHealthConsecutiveTrip ||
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
	key := routeGroupHealthKey{groupID: groupID, model: normalizeRouteModel(model)}
	now := t.clock()

	t.mu.Lock()
	defer t.mu.Unlock()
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
	key := routeGroupHealthKey{groupID: groupID, model: normalizeRouteModel(model)}
	now := t.clock()

	t.mu.Lock()
	defer t.mu.Unlock()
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
	key := routeGroupHealthKey{groupID: groupID, model: normalizeRouteModel(model)}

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

// routeHealthOutcomeSnapshot is an immutable, pointer-free snapshot carried
// across detached async usage worker contexts so route health attribution and
// failure suppression survive context detachment without retaining request state.
type routeHealthOutcomeSnapshot struct {
	sourceGroupID int64
	model         string
	failed        bool
	probeGen      uint64
}

// WithRouteHealthOutcomeContext captures the active route selection and attempt
// outcome from parent onto base before detaching for async usage billing. It
// transfers probe ownership to the usage settlement step so RecordUsage can
// inspect the final ForwardResult (including NonBillableUpstreamError) before
// deciding whether to clear cooldown or simply release the probe.
func WithRouteHealthOutcomeContext(parent, base context.Context) context.Context {
	if base == nil {
		base = context.Background()
	}
	if parent == nil {
		return base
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
	if snap.sourceGroupID > 0 {
		return context.WithValue(base, routeHealthOutcomeContextKey{}, snap)
	}
	return base
}

func recordRouteGroupUsageOutcome(ctx context.Context, tracker *RouteGroupHealthTracker, apiKey *APIKey, clientRequestedModel, fallbackModel string, nonBillableUpstreamError bool) {
	if tracker == nil {
		return
	}
	if ctx != nil {
		if snap, ok := ctx.Value(routeHealthOutcomeContextKey{}).(routeHealthOutcomeSnapshot); ok {
			if snap.failed || snap.sourceGroupID <= 0 {
				return
			}
			model := snap.model
			if model == "" {
				model = firstNonEmptyModel(clientRequestedModel, fallbackModel)
			}
			if nonBillableUpstreamError {
				if snap.probeGen > 0 {
					tracker.ReleaseProbe(snap.sourceGroupID, model, snap.probeGen)
				}
				return
			}
			tracker.RecordSuccess(snap.sourceGroupID, model)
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
				if nonBillableUpstreamError {
					if probeGen > 0 {
						tracker.ReleaseProbe(groupID, model, probeGen)
					}
					return
				}
				tracker.RecordSuccess(groupID, model)
				return
			}
		}
	}
	if nonBillableUpstreamError {
		return
	}
	var groupID int64
	if apiKey != nil && apiKey.GroupID != nil {
		groupID = *apiKey.GroupID
	}
	if groupID <= 0 {
		return
	}
	tracker.RecordSuccess(groupID, firstNonEmptyModel(clientRequestedModel, fallbackModel))
}

func firstNonEmptyModel(primary, fallback string) string {
	if m := strings.TrimSpace(primary); m != "" {
		return m
	}
	return strings.TrimSpace(fallback)
}
