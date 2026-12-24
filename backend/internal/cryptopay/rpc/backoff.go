package rpc

import (
	"context"
	"errors"
	"math/rand"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Public RPC providers rate-limit and time out under the scanner's batch load.
// The pool therefore remembers recent endpoint failures: a node that just
// failed is skipped for a short cooldown, and a transient failure of the whole
// rotation is retried with exponential backoff instead of failing the batch
// immediately (which used to happen on every scan cycle).
const (
	transientEndpointCooldown = 3 * time.Second
	authEndpointCooldown      = 5 * time.Minute
	maxEndpointCooldown       = 2 * time.Minute
	// quotaEndpointCooldown keeps an endpoint whose daily/monthly allowance or
	// prepaid balance is used up out of rotation. Allowances reset at most once a
	// day, so probing every few seconds only burns requests and hides the nodes
	// that still work behind a wall of identical refusals.
	quotaEndpointCooldown = 15 * time.Minute
	maxCallRounds         = 3
)

var (
	// Variables so tests can shrink the delays without sleeping for seconds.
	callRetryBaseDelay = 200 * time.Millisecond
	callRetryMaxDelay  = 2 * time.Second
	// hardCooldownProbeInterval bounds how often a pool whose endpoints are ALL
	// cooling down from CategoryAuthConfig (401/403) or provider Quota exhaustion
	// may issue a single recovery probe to its earliest-expiring endpoint.
	hardCooldownProbeInterval = 2 * time.Minute
	nowFunc                   = time.Now
)

type endpointHealth struct {
	failures int
	until    time.Time
	// hardCooldown marks auth/config (401/403) or exhausted-quota cooldowns,
	// which must not be bypassed by eligible() when all endpoints are cooling.
	hardCooldown bool
	lastProbeAt  time.Time
	cooldownErr  *Failure
	// maxSpan is the largest eth_getLogs block span this endpoint said it
	// accepts, valid until spanUntil. It is independent of the failure cooldown:
	// a node that refuses wide queries is healthy for narrow ones.
	maxSpan   uint64
	spanUntil time.Time
	// maxTopics is the largest eth_getLogs address/topic filter list this
	// endpoint said it accepts, valid until topicsUntil.
	maxTopics   int
	topicsUntil time.Time
	// lastHead caches the most recent eth_blockNumber observed directly from
	// this endpoint so pass-level syncWitness checks do not repeat redundant
	// eth_blockNumber probes within a short window. headAdvancedAt records when
	// lastHead strictly increased so MaxBlockNumber can detect a stalled primary
	// without fanning out to all backup endpoints on every tick.
	lastHead       uint64
	headAt         time.Time
	headAdvancedAt time.Time
	// ewmaLatencyNS tracks the smoothed response latency of this endpoint so
	// the fastest healthy endpoint is always selected first.
	ewmaLatencyNS float64
	latencyAt     time.Time
	// batchUnsupportedUntil remembers an endpoint that rejected a JSON-RPC batch
	// array so CallBatch transparently falls back to single calls without
	// repeating rejected batch probes or cooling down a healthy node.
	batchUnsupportedUntil time.Time
	// unfilteredUnsupportedUntil remembers an endpoint that rejected or truncated
	// an unfiltered (topic0-only) eth_getLogs query so subsequent scans skip
	// straight to sharded address batches until TTL expiry.
	unfilteredUnsupportedUntil time.Time
}

// endpointHeadRetainTTL caps how long an observed endpoint head stays cached
// on the shared health tracker.
const (
	endpointHeadRetainTTL    = time.Minute
	poolBestHeadRetainTTL    = 2 * time.Minute
	poolBestTagRetainTTL     = 10 * time.Minute
	endpointLatencyRetainTTL = 10 * time.Minute
	batchUnsupportedTTL      = 10 * time.Minute
	unfilteredUnsupportedTTL = 10 * time.Minute
	tagUnsupportedTTL        = 10 * time.Minute
	ewmaLatencyAlpha         = 0.3
)

// Variables so tests can shrink staleness windows without sleeping.
var (
	// headLagFailoverBlocks is how many blocks behind the pool's recent
	// high-water mark a primary may report before MaxBlockNumber/MaxBlockTagHeight
	// fails over to the next healthy peer. Small 1-4 block propagation skew or
	// minor reorgs do not trigger unnecessary backup quota usage.
	headLagFailoverBlocks uint64 = 4
	// headStallFailoverWindow is how long a primary may report the same
	// eth_blockNumber without advancing before MaxBlockNumber probes the next
	// healthy peer to check whether the primary is stuck.
	headStallFailoverWindow = 45 * time.Second
	// tagStallFailoverWindow is how long a finality tag height ("finalized" /
	// "safe") may stay unchanged on primary before MaxBlockTagHeight probes the
	// next peer. Ethereum finalized epochs advance every ~6.4-12.8 minutes, so
	// this window must exceed one epoch to avoid false failover spam.
	tagStallFailoverWindow = 15 * time.Minute
)

// learnedSpanTTL bounds how long a node's stated block-range limit is trusted.
// Operators upgrade plans, so a limit must expire rather than pin a node to a
// narrow window forever.
const learnedSpanTTL = 30 * time.Minute

// methodRefusalThreshold and methodRefusalTTL govern a node that serves some
// methods and rejects another outright. The BNB Chain public seeds answer blocks
// in ~100 ms, 16 at a time, and every eth_getLogs with -32005 "limit exceeded":
// good for reading blocks, useless for logs. Sending each log query to such a node
// first costs a round trip (and a slice of its limit) before the rotation moves
// on, so after methodRefusalThreshold refusals in a row with no success in between
// the node is left out of that method for methodRefusalTTL, then asked again.
const (
	methodRefusalThreshold = 3
	methodRefusalTTL       = 10 * time.Minute
	// methodRefusalEventWindow makes the count one per EVENT, not one per call: the
	// concurrent calls of one scan pass that hit the same node within a moment (and
	// a node answering -32005 in words we do not recognise as a rate limit does that
	// to all of them at once) are one refusal. Three calls in flight at the same
	// instant must not leave a healthy node out of log queries for ten minutes.
	methodRefusalEventWindow = 3 * time.Second
)

type methodRefusal struct {
	refusals int
	until    time.Time
	// last is when the last counted refusal happened.
	last time.Time
}

type tagHeadState struct {
	height           uint64
	observedAt       time.Time
	advancedAt       time.Time
	unsupportedUntil time.Time
}

type bestTagState struct {
	height     uint64
	observedAt time.Time
}

type endpointHealthTracker struct {
	mu     sync.Mutex
	states map[string]*endpointHealth
	// lastHardProbeAt tracks the latest hard-cooldown failure or recovery probe
	// across the entire tracker (independent of any method-filtered subset) so
	// probes on endpoints excluded by one method still throttle recovery probes
	// on other methods.
	lastHardProbeAt time.Time
	// methods is kept apart from states on purpose: succeed() forgets an endpoint's
	// state on any success, and a node that answers blocks fine must not be
	// forgiven for refusing logs.
	methods map[string]map[string]*methodRefusal
	// bestHead / bestTags remember the pool-wide high-water mark observed across
	// healthy endpoints so a lagging primary triggers failover without blasting
	// all backups on every tick.
	bestHead   uint64
	bestHeadAt time.Time
	tagStates  map[string]map[string]*tagHeadState
	bestTags   map[string]bestTagState
	// fallbackCursor rotates the starting point of bounded observation windows
	// so a fixed-size prefix of a stable latency order cannot starve later peers.
	fallbackCursor atomic.Uint64
}

func newEndpointHealthTracker() *endpointHealthTracker {
	return &endpointHealthTracker{
		states:    make(map[string]*endpointHealth),
		methods:   make(map[string]map[string]*methodRefusal),
		tagStates: make(map[string]map[string]*tagHeadState),
		bestTags:  make(map[string]bestTagState),
	}
}

// isMethodRefusal reports a node rejecting a log query outright rather than for
// its size or because it is busy: a JSON-RPC error with no reason we recognise
// (those are range, rate, auth and the like, each with its own handling) and one of
// the two codes a node uses for "not available here" ("method not found", and
// -32005 "limit exceeded").
func isMethodRefusal(method string, err error) bool {
	if method != "eth_getLogs" {
		return false
	}
	var failure *Failure
	if !errors.As(err, &failure) || failure.Kind != "remote" || failure.Reason != "" || failure.SpanLimit != 0 {
		return false
	}
	return failure.RPCCode == -32005 || failure.RPCCode == -32601
}

// noteMethodFailure counts a refusal of method by endpoint. Any other failure
// leaves the count alone: a timeout says nothing about whether the node serves logs.
func (t *endpointHealthTracker) noteMethodFailure(endpoint, method string, err error) {
	if !isMethodRefusal(method, err) {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.methods == nil {
		t.methods = make(map[string]map[string]*methodRefusal)
	}
	byMethod := t.methods[endpoint]
	if byMethod == nil {
		byMethod = make(map[string]*methodRefusal)
		t.methods[endpoint] = byMethod
	}
	state := byMethod[method]
	if state == nil {
		state = &methodRefusal{}
		byMethod[method] = state
	}
	now := nowFunc()
	if now.Before(state.until) {
		return // already left out: this refusal belongs to a call that started before
	}
	if !state.last.IsZero() && now.Sub(state.last) < methodRefusalEventWindow {
		return // the same event as the refusal already counted
	}
	state.last = now
	state.refusals++
	if state.refusals >= methodRefusalThreshold {
		state.until = now.Add(methodRefusalTTL)
		// On probation afterwards: one more refusal once the cooldown is over leaves
		// the node out again, so a node that keeps refusing costs one probe per
		// cooldown, not a fresh run of them. A success forgives it entirely.
		state.refusals = methodRefusalThreshold - 1
	}
}

// noteMethodSuccess forgives the refusals of method by endpoint: one answer proves
// the node serves it, so a node that refused a single oversized query is never
// left out.
func (t *endpointHealthTracker) noteMethodSuccess(endpoint, method string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if byMethod := t.methods[endpoint]; byMethod != nil {
		delete(byMethod, method)
		if len(byMethod) == 0 {
			delete(t.methods, endpoint)
		}
	}
}

// servingMethod drops the endpoints currently left out of method. When that would
// leave none it returns them all: asking a node that probably refuses is better
// than not asking, exactly as eligible() does for cooldowns.
func (t *endpointHealthTracker) servingMethod(endpoints []string, method string) []string {
	if method != "eth_getLogs" {
		return endpoints
	}
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.methods) == 0 {
		return endpoints
	}
	out := make([]string, 0, len(endpoints))
	for _, endpoint := range endpoints {
		if state := t.methods[endpoint][method]; state != nil && now.Before(state.until) {
			continue
		}
		out = append(out, endpoint)
	}
	if len(out) == 0 {
		return endpoints
	}
	return out
}

// candidatesForCall selects the endpoints for a call of method (with optional
// eth_getLogs block span filtering). In the all-hard-cooling recovery-probe
// path, span-capable endpoints are filtered BEFORE consuming lastHardProbeAt
// so a non-capable earliest-expiring endpoint never wastes the recovery probe
// slot, and normal span splitting is preserved when healthy/transient nodes
// only accept narrower spans.
func (t *endpointHealthTracker) candidatesForCall(endpoints []string, method string, span uint64, hasSpan bool) (candidates []string, widestLimit uint64, splitRequired bool) {
	candidates, widestLimit, _, _, splitRequired = t.candidatesForCallFiltered(endpoints, method, span, hasSpan, 0, false)
	return candidates, widestLimit, splitRequired
}

// candidatesForCallFiltered selects endpoints for method while respecting learned
// eth_getLogs block-span and topic-list limits. Limit capability checks run
// BEFORE consuming hard-cooldown probe slots so an incapable node never wastes
// a recovery probe and topic-list rejections split addresses before blocks.
func (t *endpointHealthTracker) candidatesForCallFiltered(
	endpoints []string,
	method string,
	span uint64,
	hasSpan bool,
	topicCount int,
	hasTopics bool,
) (candidates []string, widestSpan uint64, widestTopics int, splitReason string, splitRequired bool) {
	if len(endpoints) == 0 {
		return nil, 0, 0, "", false
	}
	serving := t.servingMethod(endpoints, method)
	var capableTopics, capableSpan []string
	if hasTopics {
		capableTopics = t.capableOfTopics(endpoints, topicCount)
		if len(capableTopics) == 0 {
			return nil, 0, t.widestTopicLimit(endpoints), ReasonTopicLimit, true
		}
	}
	if hasSpan {
		capableSpan = t.capableOfSpan(endpoints, span)
		if len(capableSpan) == 0 {
			return nil, t.widestLimit(endpoints), 0, ReasonRangeLimit, true
		}
	}

	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()

	narrowForLimits := func(pool []string) (narrowed []string, spanLim uint64, topicLim int, reason string, needSplit bool) {
		narrowed = pool
		if hasTopics {
			byTopics := intersectEndpoints(narrowed, capableTopics)
			if len(byTopics) == 0 {
				return nil, 0, t.widestTopicLimitLocked(narrowed, now), ReasonTopicLimit, true
			}
			narrowed = byTopics
		}
		if hasSpan {
			bySpan := intersectEndpoints(narrowed, capableSpan)
			if len(bySpan) == 0 {
				// Disjoint capabilities: one split dimension is not automatically
				// cheaper than the other. Compare the leaf call counts required to
				// fit the other dimension's strongest endpoint and pick the smaller.
				if hasTopics {
					if spanOnly := intersectEndpoints(pool, capableSpan); len(spanOnly) > 0 {
						topicCap := t.widestTopicLimitLocked(spanOnly, now)
						spanCap := t.widestLimitLocked(narrowed, now)
						if topicCap <= 0 {
							return nil, spanCap, 0, ReasonRangeLimit, true
						}
						if spanCap > 0 && splitChunks(span, spanCap) < splitChunks(uint64(topicCount), uint64(topicCap)) {
							return nil, spanCap, 0, ReasonRangeLimit, true
						}
						return nil, 0, topicCap, ReasonTopicLimit, true
					}
				}
				return nil, t.widestLimitLocked(narrowed, now), 0, ReasonRangeLimit, true
			}
			narrowed = bySpan
		}
		return narrowed, 0, 0, "", false
	}

	out := make([]string, 0, len(serving))
	nonHard := make([]string, 0, len(serving))
	for _, endpoint := range serving {
		state := t.states[endpoint]
		if state == nil || !now.Before(state.until) {
			out = append(out, endpoint)
		} else if !state.hardCooldown {
			nonHard = append(nonHard, endpoint)
		}
	}
	if len(out) > 0 || len(nonHard) > 0 {
		base := out
		if len(base) == 0 {
			base = nonHard
		}
		if hasTopics || hasSpan {
			return narrowForLimits(base)
		}
		return base, 0, 0, "", false
	}

	probePool := serving
	if hasTopics || hasSpan {
		var reason string
		var needSplit bool
		probePool, widestSpan, widestTopics, reason, needSplit = narrowForLimits(serving)
		if needSplit {
			return nil, widestSpan, widestTopics, reason, true
		}
	}
	probe := t.selectHardCooldownProbeLocked(probePool, now)
	if probe == "" {
		return nil, 0, 0, "", false
	}
	return []string{probe}, 0, 0, "", false
}

// selectHardCooldownProbeLocked picks at most 1 earliest-expiring endpoint from
// probePool when the tracker-wide hardCooldownProbeInterval has elapsed, updating
// lastHardProbeAt only when a probe is actually granted. Caller holds t.mu.
func (t *endpointHealthTracker) selectHardCooldownProbeLocked(probePool []string, now time.Time) string {
	var earliest string
	var earliestUntil time.Time
	latestProbe := t.lastHardProbeAt
	for _, endpoint := range probePool {
		state := t.states[endpoint]
		if state == nil {
			continue
		}
		if !state.lastProbeAt.IsZero() && state.lastProbeAt.After(latestProbe) {
			latestProbe = state.lastProbeAt
		}
		if earliest == "" || state.until.Before(earliestUntil) {
			earliest = endpoint
			earliestUntil = state.until
		}
	}
	if earliest == "" {
		return ""
	}
	if !latestProbe.IsZero() && now.Sub(latestProbe) < hardCooldownProbeInterval {
		return ""
	}
	t.lastHardProbeAt = now
	t.states[earliest].lastProbeAt = now
	return earliest
}

// eligible drops endpoints inside their cooldown window. When every endpoint
// is cooling down:
//   - If at least one endpoint is only in short transient cooldown, return only
//     those transient endpoints (leaving hard auth/quota nodes cooling).
//   - If EVERY endpoint is in CategoryAuthConfig or Quota cooldown with
//     remaining cooldown > 0, never release all of them: allow at most 1
//     earliest-expiring endpoint as a rate-limited recovery probe (at most once
//     per hardCooldownProbeInterval across the tracker), returning nil otherwise.
func (t *endpointHealthTracker) eligible(endpoints []string) []string {
	return t.eligibleAt(endpoints, nowFunc())
}

func (t *endpointHealthTracker) eligibleAt(endpoints []string, now time.Time) []string {
	if len(endpoints) == 0 {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]string, 0, len(endpoints))
	nonHard := make([]string, 0, len(endpoints))
	for _, endpoint := range endpoints {
		state := t.states[endpoint]
		if state == nil || !now.Before(state.until) {
			out = append(out, endpoint)
		} else if !state.hardCooldown {
			nonHard = append(nonHard, endpoint)
		}
	}
	if len(out) > 0 {
		return out
	}
	if len(nonHard) > 0 {
		return nonHard
	}
	probe := t.selectHardCooldownProbeLocked(endpoints, now)
	if probe == "" {
		return nil
	}
	return []string{probe}
}

// cooldownFailure returns a sanitized copy of the failure that placed endpoints
// into hard cooldown so callers can fail closed without issuing an HTTP call.
func (t *endpointHealthTracker) cooldownFailure(endpoints []string) *Failure {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, endpoint := range endpoints {
		if state := t.states[endpoint]; state != nil && state.cooldownErr != nil {
			cp := *state.cooldownErr
			return &cp
		}
	}
	return &Failure{Kind: "http", HTTPStatus: 429, Quota: true}
}

func isHardCooldownError(err error) bool {
	var failure *Failure
	if errors.As(err, &failure) && failure.Quota {
		return true
	}
	return CategoryOf(err) == CategoryAuthConfig
}

func sanitizeCooldownFailure(err error) *Failure {
	var failure *Failure
	if errors.As(err, &failure) && failure != nil {
		return &Failure{
			Kind:       failure.Kind,
			HTTPStatus: failure.HTTPStatus,
			RPCCode:    failure.RPCCode,
			Reason:     failure.Reason,
			Message:    failure.Message,
			Host:       failure.Host,
			Quota:      failure.Quota,
		}
	}
	return &Failure{Kind: "http", HTTPStatus: 403}
}

func (t *endpointHealthTracker) fail(endpoint string, err error) {
	t.failAt(endpoint, err, nowFunc())
}

func (t *endpointHealthTracker) failAt(endpoint string, err error, now time.Time) {
	cooldown := endpointCooldown(err)
	if cooldown <= 0 {
		// Request-specific rejections (nonce too low, already known, ...) say
		// nothing about node health; only transport/auth categories cool down.
		return
	}
	isHard := isHardCooldownError(err)
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.states[endpoint]
	if state == nil {
		state = &endpointHealth{}
		t.states[endpoint] = state
	}
	if now.Before(state.until) {
		if isHard && !state.hardCooldown {
			state.hardCooldown = true
			state.lastProbeAt = now
			if now.After(t.lastHardProbeAt) {
				t.lastHardProbeAt = now
			}
			state.cooldownErr = sanitizeCooldownFailure(err)
			if hardUntil := now.Add(cooldown); hardUntil.After(state.until) {
				state.until = hardUntil
			}
		} else if isHard {
			state.cooldownErr = sanitizeCooldownFailure(err)
		}
		// The endpoint is already cooling down: this failure belongs to a call that
		// started before the cooldown. A burst of N concurrent calls hitting one
		// rate limit is one event, not N, and counting it N times would push the
		// cooldown from seconds to the two minute cap in a single burst.
		return
	}
	state.failures++
	limit := maxEndpointCooldown
	if cooldown > limit {
		limit = cooldown
	}
	delay := cooldown
	for i := 1; i < state.failures && delay < limit; i++ {
		delay *= 2
	}
	if delay > limit {
		delay = limit
	}
	state.until = now.Add(delay)
	state.hardCooldown = isHard
	if isHard {
		state.lastProbeAt = now
		if now.After(t.lastHardProbeAt) {
			t.lastHardProbeAt = now
		}
		state.cooldownErr = sanitizeCooldownFailure(err)
	} else {
		state.lastProbeAt = time.Time{}
		state.cooldownErr = nil
	}
}

func (t *endpointHealthTracker) succeed(endpoint string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.states[endpoint]
	if state == nil {
		return
	}
	// Recovery clears the failure streak only. A stated block-range limit or a
	// recent observed head is not a fault, and one narrow success must not erase it.
	state.failures = 0
	state.until = time.Time{}
	state.hardCooldown = false
	state.lastProbeAt = time.Time{}
	state.cooldownErr = nil
	now := nowFunc()
	hasSpan := state.maxSpan != 0 && now.Before(state.spanUntil)
	hasTopics := state.maxTopics != 0 && now.Before(state.topicsUntil)
	hasHead := !state.headAt.IsZero() && now.Sub(state.headAt) < endpointHeadRetainTTL
	hasLatency := !state.latencyAt.IsZero() && now.Sub(state.latencyAt) < endpointLatencyRetainTTL
	hasBatchFlag := now.Before(state.batchUnsupportedUntil)
	hasUnfilteredFlag := now.Before(state.unfilteredUnsupportedUntil)
	if !hasSpan && !hasTopics && !hasHead && !hasLatency && !hasBatchFlag && !hasUnfilteredFlag {
		delete(t.states, endpoint)
	}
}

// recordLatency updates the EWMA latency estimate for endpoint.
func (t *endpointHealthTracker) recordLatency(endpoint string, elapsed time.Duration) {
	if endpoint == "" || elapsed < 0 {
		return
	}
	sample := float64(elapsed.Nanoseconds())
	if sample < 1 {
		sample = 1
	}
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.states[endpoint]
	if state == nil {
		state = &endpointHealth{}
		t.states[endpoint] = state
	}
	if state.latencyAt.IsZero() || now.Sub(state.latencyAt) >= endpointLatencyRetainTTL || state.ewmaLatencyNS <= 0 {
		state.ewmaLatencyNS = sample
	} else {
		state.ewmaLatencyNS = ewmaLatencyAlpha*sample + (1-ewmaLatencyAlpha)*state.ewmaLatencyNS
	}
	state.latencyAt = now
}

// noteBatchUnsupported remembers that endpoint rejected JSON-RPC batch arrays.
func (t *endpointHealthTracker) noteBatchUnsupported(endpoint string) {
	if endpoint == "" {
		return
	}
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.states[endpoint]
	if state == nil {
		state = &endpointHealth{}
		t.states[endpoint] = state
	}
	state.batchUnsupportedUntil = now.Add(batchUnsupportedTTL)
}

// supportsBatch reports whether endpoint is eligible for JSON-RPC batch calls.
func (t *endpointHealthTracker) supportsBatch(endpoint string) bool {
	if endpoint == "" {
		return false
	}
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.states[endpoint]
	return state == nil || !now.Before(state.batchUnsupportedUntil)
}

// noteUnfilteredUnsupported remembers that endpoint rejected or truncated an
// unfiltered topic0-only eth_getLogs query without cooling it down for sharded calls.
func (t *endpointHealthTracker) noteUnfilteredUnsupported(endpoint string) {
	if endpoint == "" {
		return
	}
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.states[endpoint]
	if state == nil {
		state = &endpointHealth{}
		t.states[endpoint] = state
	}
	state.unfilteredUnsupportedUntil = now.Add(unfilteredUnsupportedTTL)
}

// supportsUnfiltered reports whether endpoint may be tried for unfiltered eth_getLogs.
func (t *endpointHealthTracker) supportsUnfiltered(endpoint string) bool {
	if endpoint == "" {
		return false
	}
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.states[endpoint]
	return state == nil || !now.Before(state.unfilteredUnsupportedUntil)
}

// isHardCoolingAt reports whether endpoint is currently inside an active hard
// (auth/config or quota) cooldown window at now.
func (t *endpointHealthTracker) isHardCoolingAt(endpoint string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.states[endpoint]
	return state != nil && state.hardCooldown && now.Before(state.until)
}

// hasAtLeastTwoHealthy reports whether at least two endpoints in candidates are
// outside any active failure cooldown window (prerequisite for hedged racing).
func (t *endpointHealthTracker) hasAtLeastTwoHealthy(candidates []string) bool {
	if len(candidates) < 2 {
		return false
	}
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	healthy := 0
	for _, endpoint := range candidates {
		state := t.states[endpoint]
		if state == nil || !now.Before(state.until) {
			healthy++
			if healthy >= 2 {
				return true
			}
		}
	}
	return false
}

// seedLatency records an initial EWMA latency for endpoint ONLY when no fresh
// real-traffic latency is currently recorded. Used by passive/on-demand health
// probes to teach the pool which configured endpoint is fastest without
// perturbing live traffic EWMA.
func (t *endpointHealthTracker) seedLatency(endpoint string, elapsed time.Duration) {
	if endpoint == "" || elapsed <= 0 {
		return
	}
	sample := float64(elapsed.Nanoseconds())
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.states[endpoint]
	if state != nil && !state.latencyAt.IsZero() && now.Sub(state.latencyAt) < endpointLatencyRetainTTL && state.ewmaLatencyNS > 0 {
		return
	}
	if state == nil {
		state = &endpointHealth{}
		t.states[endpoint] = state
	}
	state.ewmaLatencyNS = sample
	state.latencyAt = now
}

func (t *endpointHealthTracker) clearLatency(endpoint string) {
	if endpoint == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if state := t.states[endpoint]; state != nil {
		state.ewmaLatencyNS = 0
		state.latencyAt = time.Time{}
	}
}

// EndpointTelemetrySnapshot is a read-only view of an endpoint's recent real-
// traffic head and EWMA latency recorded on a Pool's health tracker.
type EndpointTelemetrySnapshot struct {
	Head       uint64
	HeadAt     time.Time
	HasHead    bool
	Latency    time.Duration
	LatencyAt  time.Time
	HasLatency bool
	Cooling    bool
}

func (t *endpointHealthTracker) telemetry(endpoint string) (EndpointTelemetrySnapshot, bool) {
	if endpoint == "" {
		return EndpointTelemetrySnapshot{}, false
	}
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.states[endpoint]
	if state == nil {
		return EndpointTelemetrySnapshot{}, false
	}
	var out EndpointTelemetrySnapshot
	if !state.headAt.IsZero() && now.Sub(state.headAt) < endpointHeadRetainTTL {
		out.Head = state.lastHead
		out.HeadAt = state.headAt
		out.HasHead = true
	}
	if !state.latencyAt.IsZero() && now.Sub(state.latencyAt) < endpointLatencyRetainTTL && state.ewmaLatencyNS > 0 {
		out.Latency = time.Duration(state.ewmaLatencyNS)
		out.LatencyAt = state.latencyAt
		out.HasLatency = true
	}
	out.Cooling = now.Before(state.until)
	if !out.HasHead && !out.HasLatency && !out.Cooling {
		return EndpointTelemetrySnapshot{}, false
	}
	return out, true
}

// orderByLatency strictly prefers the fastest healthy measured endpoint first,
// breaking ties deterministically by configured order, followed by unmeasured
// endpoints in configured order. It NEVER round-robins across healthy backups:
// steady-state traffic sticks to ordered[0] and only advances to ordered[1..]
// when primary fails, cools down, stalls, or rejects a query capability.
func (t *endpointHealthTracker) orderByLatency(candidates []string) []string {
	if len(candidates) <= 1 {
		return candidates
	}
	type scored struct {
		endpoint string
		ewma     float64
		measured bool
	}
	now := nowFunc()
	items := make([]scored, len(candidates))
	hasMeasured := false
	t.mu.Lock()
	for i, ep := range candidates {
		s := scored{endpoint: ep}
		if state := t.states[ep]; state != nil && !state.latencyAt.IsZero() && now.Sub(state.latencyAt) < endpointLatencyRetainTTL && state.ewmaLatencyNS > 0 {
			s.ewma = state.ewmaLatencyNS
			s.measured = true
			hasMeasured = true
		}
		items[i] = s
	}
	t.mu.Unlock()

	if !hasMeasured {
		out := make([]string, len(candidates))
		copy(out, candidates)
		return out
	}

	sort.SliceStable(items, func(i, j int) bool {
		if items[i].measured != items[j].measured {
			return items[i].measured
		}
		if items[i].measured && items[j].measured {
			return items[i].ewma < items[j].ewma
		}
		return false
	})

	out := make([]string, len(candidates))
	for i, item := range items {
		out[i] = item.endpoint
	}
	return out
}

// noteHead records a valid block height directly observed from endpoint.
// Reorgs and load-balanced replicas can regress an endpoint's head, so every
// fresh observation overwrites both the height and timestamp.
func (t *endpointHealthTracker) noteHead(endpoint string, head uint64) {
	if endpoint == "" {
		return
	}
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.noteHeadLocked(endpoint, head, now)
}

func (t *endpointHealthTracker) noteHeadLocked(endpoint string, head uint64, now time.Time) {
	state := t.states[endpoint]
	if state == nil {
		state = &endpointHealth{}
		t.states[endpoint] = state
	}
	if state.headAdvancedAt.IsZero() || head > state.lastHead {
		state.headAdvancedAt = now
	}
	state.lastHead = head
	state.headAt = now
	if head > 0 && (t.bestHeadAt.IsZero() || now.Sub(t.bestHeadAt) >= poolBestHeadRetainTTL || head >= t.bestHead) {
		t.bestHead = head
		t.bestHeadAt = now
	}
}

// observeHeadAndCheckLag records head for endpoint and reports whether endpoint
// looks visibly lagging behind the pool's recent high-water mark or stalled at
// the same height for at least headStallFailoverWindow.
func (t *endpointHealthTracker) observeHeadAndCheckLag(endpoint string, head uint64) bool {
	if endpoint == "" {
		return false
	}
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	if head == 0 {
		t.noteHeadLocked(endpoint, head, now)
		return true
	}
	behindPool := !t.bestHeadAt.IsZero() && now.Sub(t.bestHeadAt) < poolBestHeadRetainTTL &&
		t.bestHead > head && t.bestHead-head > headLagFailoverBlocks
	stalled := false
	if state := t.states[endpoint]; state != nil && !state.headAdvancedAt.IsZero() &&
		head <= state.lastHead && now.Sub(state.headAdvancedAt) >= headStallFailoverWindow {
		stalled = true
	}
	t.noteHeadLocked(endpoint, head, now)
	return behindPool || stalled
}

// refreshHeadAdvancedAt resets endpoint's stall anchor after a failover peer
// confirmed the chain tip itself has not advanced past endpoint's height.
func (t *endpointHealthTracker) refreshHeadAdvancedAt(endpoint string) {
	if endpoint == "" {
		return
	}
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	if state := t.states[endpoint]; state != nil {
		state.headAdvancedAt = now
	}
}

func (t *endpointHealthTracker) tagStateLocked(endpoint, tag string) *tagHeadState {
	if t.tagStates == nil {
		t.tagStates = make(map[string]map[string]*tagHeadState)
	}
	byTag := t.tagStates[endpoint]
	if byTag == nil {
		byTag = make(map[string]*tagHeadState)
		t.tagStates[endpoint] = byTag
	}
	st := byTag[tag]
	if st == nil {
		st = &tagHeadState{}
		byTag[tag] = st
	}
	return st
}

func (t *endpointHealthTracker) noteTagUnsupported(endpoint, tag string) {
	if endpoint == "" || tag == "" {
		return
	}
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.tagStateLocked(endpoint, tag).unsupportedUntil = now.Add(tagUnsupportedTTL)
}

func (t *endpointHealthTracker) supportsTag(endpoint, tag string) bool {
	if endpoint == "" || tag == "" {
		return true
	}
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	if byTag := t.tagStates[endpoint]; byTag != nil {
		if st := byTag[tag]; st != nil && now.Before(st.unsupportedUntil) {
			return false
		}
	}
	return true
}

func (t *endpointHealthTracker) observeTagAndCheckLag(endpoint, tag string, height uint64) bool {
	if endpoint == "" || tag == "" {
		return false
	}
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.bestTags == nil {
		t.bestTags = make(map[string]bestTagState)
	}
	st := t.tagStateLocked(endpoint, tag)
	st.unsupportedUntil = time.Time{}
	if height == 0 {
		st.height = 0
		st.observedAt = now
		return true
	}
	best := t.bestTags[tag]
	behindPool := !best.observedAt.IsZero() && now.Sub(best.observedAt) < poolBestTagRetainTTL &&
		best.height > height && best.height-height > headLagFailoverBlocks
	stalled := !st.advancedAt.IsZero() && height <= st.height && now.Sub(st.advancedAt) >= tagStallFailoverWindow
	if st.advancedAt.IsZero() || height > st.height {
		st.advancedAt = now
	}
	st.height = height
	st.observedAt = now
	if best.observedAt.IsZero() || now.Sub(best.observedAt) >= poolBestTagRetainTTL || height >= best.height {
		t.bestTags[tag] = bestTagState{height: height, observedAt: now}
	}
	return behindPool || stalled
}

func (t *endpointHealthTracker) refreshTagAdvancedAt(endpoint, tag string) {
	if endpoint == "" || tag == "" {
		return
	}
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	if byTag := t.tagStates[endpoint]; byTag != nil {
		if st := byTag[tag]; st != nil {
			st.advancedAt = now
		}
	}
}

// cachedHead returns the last height observed directly from endpoint if it is
// no older than maxAge.
func (t *endpointHealthTracker) cachedHead(endpoint string, maxAge time.Duration) (uint64, bool) {
	if endpoint == "" || maxAge <= 0 {
		return 0, false
	}
	if maxAge > endpointHeadRetainTTL {
		maxAge = endpointHeadRetainTTL
	}
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.states[endpoint]
	if state == nil || state.headAt.IsZero() {
		return 0, false
	}
	age := now.Sub(state.headAt)
	if age < 0 || age >= maxAge {
		return 0, false
	}
	return state.lastHead, true
}

// learnSpan records the block span an endpoint said it accepts.
func (t *endpointHealthTracker) learnSpan(endpoint string, limit uint64) {
	if limit == 0 {
		return
	}
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.states[endpoint]
	if state == nil {
		state = &endpointHealth{}
		t.states[endpoint] = state
	}
	if state.maxSpan == 0 || !now.Before(state.spanUntil) || limit < state.maxSpan {
		state.maxSpan = limit
	}
	state.spanUntil = now.Add(learnedSpanTTL)
}

// spanAllowedLocked reports whether endpoint may be asked for span blocks.
func (t *endpointHealthTracker) spanAllowedLocked(endpoint string, span uint64, now time.Time) bool {
	state := t.states[endpoint]
	if state == nil || state.maxSpan == 0 || !now.Before(state.spanUntil) {
		return true
	}
	return span <= state.maxSpan
}

// capableOfSpan keeps the endpoints not known to refuse a query of span blocks,
// ignoring cooldowns: whether to wait for a cooling node is the caller's call.
func (t *endpointHealthTracker) capableOfSpan(endpoints []string, span uint64) []string {
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]string, 0, len(endpoints))
	for _, endpoint := range endpoints {
		if t.spanAllowedLocked(endpoint, span, now) {
			out = append(out, endpoint)
		}
	}
	return out
}

// widestLimit is the largest stated block-span limit among the endpoints, i.e.
// the widest query any of them still accepts. It is only a hint for the failure
// that asks the caller to split; zero when any endpoint stated no limit.
func (t *endpointHealthTracker) widestLimit(endpoints []string) uint64 {
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.widestLimitLocked(endpoints, now)
}

func (t *endpointHealthTracker) widestLimitLocked(endpoints []string, now time.Time) uint64 {
	var widest uint64
	for _, endpoint := range endpoints {
		state := t.states[endpoint]
		if state == nil || state.maxSpan == 0 || !now.Before(state.spanUntil) {
			// An endpoint without a stated limit has none to report.
			return 0
		}
		if state.maxSpan > widest {
			widest = state.maxSpan
		}
	}
	return widest
}

// learnTopicLimit records the largest eth_getLogs address/topic list an endpoint accepts.
func (t *endpointHealthTracker) learnTopicLimit(endpoint string, limit int) {
	if limit <= 0 {
		return
	}
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.states[endpoint]
	if state == nil {
		state = &endpointHealth{}
		t.states[endpoint] = state
	}
	if state.maxTopics == 0 || !now.Before(state.topicsUntil) || limit < state.maxTopics {
		state.maxTopics = limit
	}
	state.topicsUntil = now.Add(learnedSpanTTL)
}

func (t *endpointHealthTracker) topicsAllowedLocked(endpoint string, count int, now time.Time) bool {
	state := t.states[endpoint]
	if state == nil || state.maxTopics == 0 || !now.Before(state.topicsUntil) {
		return true
	}
	return count <= state.maxTopics
}

func (t *endpointHealthTracker) capableOfTopics(endpoints []string, count int) []string {
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]string, 0, len(endpoints))
	for _, endpoint := range endpoints {
		if t.topicsAllowedLocked(endpoint, count, now) {
			out = append(out, endpoint)
		}
	}
	return out
}

func (t *endpointHealthTracker) widestTopicLimit(endpoints []string) int {
	now := nowFunc()
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.widestTopicLimitLocked(endpoints, now)
}

func (t *endpointHealthTracker) widestTopicLimitLocked(endpoints []string, now time.Time) int {
	var widest int
	for _, endpoint := range endpoints {
		state := t.states[endpoint]
		if state == nil || state.maxTopics == 0 || !now.Before(state.topicsUntil) {
			return 0
		}
		if state.maxTopics > widest {
			widest = state.maxTopics
		}
	}
	return widest
}

// splitChunks returns how many leaf requests of at most limit units cover amount.
func splitChunks(amount, limit uint64) uint64 {
	if amount == 0 || limit == 0 {
		return 0
	}
	return (amount-1)/limit + 1
}

// activeServingEndpoints returns eth_getLogs-serving endpoints not currently in
// cooldown (transient or hard). Caller must NOT hold t.mu.
func (t *endpointHealthTracker) activeServingEndpoints(endpoints []string, now time.Time) []string {
	serving := t.servingMethod(endpoints, "eth_getLogs")
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]string, 0, len(serving))
	for _, ep := range serving {
		state := t.states[ep]
		if state == nil || !now.Before(state.until) {
			out = append(out, ep)
		}
	}
	return out
}

// learnedSpanRange reports (min, max, true) when every currently eligible
// eth_getLogs-serving endpoint has a non-expired learned maxSpan.
func (t *endpointHealthTracker) learnedSpanRange(endpoints []string) (uint64, uint64, bool) {
	now := nowFunc()
	active := t.activeServingEndpoints(endpoints, now)
	if len(active) == 0 {
		return 0, 0, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var minSpan, maxSpan uint64
	for _, ep := range active {
		state := t.states[ep]
		if state == nil || state.maxSpan == 0 || !now.Before(state.spanUntil) {
			return 0, 0, false
		}
		if minSpan == 0 || state.maxSpan < minSpan {
			minSpan = state.maxSpan
		}
		if state.maxSpan > maxSpan {
			maxSpan = state.maxSpan
		}
	}
	return minSpan, maxSpan, maxSpan > 0
}

// learnedTopicLimit reports the widest non-expired learned maxTopics when every
// currently eligible eth_getLogs-serving endpoint has one.
func (t *endpointHealthTracker) learnedTopicLimit(endpoints []string) (int, bool) {
	now := nowFunc()
	active := t.activeServingEndpoints(endpoints, now)
	if len(active) == 0 {
		return 0, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	widest := t.widestTopicLimitLocked(active, now)
	return widest, widest > 0
}

func (t *endpointHealthTracker) widestSpanLimitActive(endpoints []string) uint64 {
	now := nowFunc()
	active := t.activeServingEndpoints(endpoints, now)
	if len(active) == 0 {
		return t.widestLimit(endpoints)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.widestLimitLocked(active, now)
}

func (t *endpointHealthTracker) widestTopicLimitActive(endpoints []string) int {
	now := nowFunc()
	active := t.activeServingEndpoints(endpoints, now)
	if len(active) == 0 {
		return t.widestTopicLimit(endpoints)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.widestTopicLimitLocked(active, now)
}

func endpointCooldown(err error) time.Duration {
	var failure *Failure
	if errors.As(err, &failure) {
		if failure.Throttled {
			// Our own pacing refused the call; the node was never asked.
			return 0
		}
		if failure.Quota {
			return quotaEndpointCooldown
		}
		if failure.Kind == "remote" && (failure.RPCCode == 429 || failure.Reason == "rate limited") {
			return transientEndpointCooldown
		}
	}
	switch CategoryOf(err) {
	case CategoryAuthConfig:
		return authEndpointCooldown
	case CategoryTransport, CategoryTimeout, CategoryStale:
		return transientEndpointCooldown
	default:
		return 0
	}
}

// callRetryDelay is an exponential backoff with jitter in [d/2, d].
func callRetryDelay(round int) time.Duration {
	delay := callRetryBaseDelay
	for i := 0; i < round; i++ {
		delay *= 2
	}
	if delay > callRetryMaxDelay {
		delay = callRetryMaxDelay
	}
	jitter := time.Duration(rand.Int63n(int64(delay/2) + 1))
	return delay/2 + jitter
}

func sleepWithContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// isRetryableWithoutResponse reports failures where no HTTP answer arrived
// (dial errors, timeouts, broken reads). HTTP rate limits and 5xx responses
// come from a reachable node: retrying them inline only burns quota, so the
// caller (scanner) retries the batch later instead.
func isRetryableWithoutResponse(err error) bool {
	var failure *Failure
	return errors.As(err, &failure) && failure.Kind == "transport" && failure.IsTransient()
}
