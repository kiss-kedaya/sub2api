// Package rpc provides a rotating JSON-RPC client pool for the deposit
// scanners. Endpoints come from admin settings; the pool never hardcodes
// any provider.
package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"
)

// Pool routes JSON-RPC requests to the fastest healthy endpoint, failing over
// sequentially to backup endpoints only on error, rate limit, stall, or lag.
type Pool struct {
	mu               sync.RWMutex
	endpoints        []string
	client           *http.Client
	verification     *verificationPolicy
	health           *endpointHealthTracker
	chainProofs      *chainProofCache
	enforcedChainKey string
	proofClock       func() time.Time
	// autoBatch enables transparent JSON-RPC 2.0 batching in scanner verification
	// paths. Enabled by default on production NewPool; NewPoolWithHTTPClient
	// test fixtures opt in via SetAutoBatch(true) so single-object mock servers
	// are not broken while direct CallBatch calls always exercise batching.
	autoBatch atomic.Bool
	// chainID is the EIP-155 chain this pool proved it serves, 0 when no caller
	// ever verified it. GasPrice uses it to apply that chain's gas price floor.
	chainID atomic.Uint64
	// enforcedChainID, when non-zero, requires every endpoint touched by this
	// pool (including untried failover backups) to hold a fresh eth_chainId
	// proof matching enforcedChainID before any non-eth_chainId RPC is sent.
	enforcedChainID atomic.Uint64
	// gasMu guards a short-lived quote cache. A sweep run asks for the same
	// chain price once per address; sampling the whole pool for every job would
	// multiply provider quota for one number that does not move within a block.
	gasMu    sync.Mutex
	gasAt    time.Time
	gasValue *big.Int
}

// NewPool builds a pool from a comma-separated endpoint list.
func NewPool(endpoints string) *Pool {
	p := &Pool{client: NewPublicHTTPClient(perEndpointCallTimeout)}
	p.autoBatch.Store(true)
	p.SetEndpoints(endpoints)
	return p
}

// NewPoolWithHTTPClient supplies an explicit transport for trusted in-process
// fixtures. Configured endpoints always use NewPool and its public-IP checks;
// no environment variable or stored config can select this constructor.
func NewPoolWithHTTPClient(endpoints string, client *http.Client) *Pool {
	p := NewPool(endpoints)
	if client != nil {
		p.client = client
		if client.Transport != sharedPublicTransport() {
			p.autoBatch.Store(false)
		}
	}
	return p
}

// SetAutoBatch controls whether higher-level scanner helpers automatically
// combine read-only verification RPCs via CallBatch on this pool.
func (p *Pool) SetAutoBatch(enabled bool) {
	if p != nil {
		p.autoBatch.Store(enabled)
	}
}

// AutoBatchEnabled reports whether scanner verification helpers should use CallBatch.
func (p *Pool) AutoBatchEnabled() bool {
	return p != nil && p.autoBatch.Load()
}

// Snapshot atomically captures endpoints and their verification provenance.
// In-flight work cannot combine an automatic list with a newer manual policy.
func (p *Pool) Snapshot() *Pool {
	health := p.healthTracker() // before the read lock: it takes the write lock
	proofs := p.chainProofCache()
	p.mu.RLock()
	defer p.mu.RUnlock()
	snapshot := NewPoolWithHTTPClient(strings.Join(p.endpoints, ","), p.client)
	snapshot.verification = p.verification
	snapshot.health = health
	snapshot.chainProofs = proofs
	snapshot.chainID.Store(p.chainID.Load())
	snapshot.enforcedChainID.Store(p.enforcedChainID.Load())
	snapshot.enforcedChainKey = p.enforcedChainKey
	snapshot.proofClock = p.proofClock
	snapshot.autoBatch.Store(p.autoBatch.Load())
	return snapshot
}

// WithEndpoints takes an independent endpoint snapshot while retaining the
// original transport, including public-address validation and DNS pinning.
func (p *Pool) WithEndpoints(endpoints string) *Pool {
	health := p.healthTracker()
	proofs := p.chainProofCache()
	p.mu.RLock()
	policy := p.verification
	enforcedKey := p.enforcedChainKey
	proofClock := p.proofClock
	p.mu.RUnlock()
	snapshot := NewPoolWithHTTPClient(endpoints, p.client)
	snapshot.verification = policy // immutable policy, including for single-node verification
	// One health record and chain-proof cache per endpoint for the life of the
	// worker. Every scan pass derives its own pool; with a tracker per derived
	// pool a node that just proved its chain or said "daily limit reached" was
	// forgotten at the next pass (five seconds later) and asked again, and so
	// were the span limits the pool had learned.
	snapshot.health = health
	snapshot.chainProofs = proofs
	snapshot.chainID.Store(p.chainID.Load())
	snapshot.enforcedChainID.Store(p.enforcedChainID.Load())
	snapshot.enforcedChainKey = enforcedKey
	snapshot.proofClock = proofClock
	snapshot.autoBatch.Store(p.autoBatch.Load())
	return snapshot
}

// WithChainID returns a snapshot that knows which chain it serves, so GasPrice
// can apply that chain's minimum gas price. Callers that verified the chain id
// against every endpoint (ForChain) set it implicitly; this is for pools built
// directly from a per-chain configuration.
func (p *Pool) WithChainID(chainID uint64) *Pool {
	snapshot := p.Snapshot()
	snapshot.chainID.Store(chainID)
	snapshot.clearGasPriceCache()
	return snapshot
}

// ChainID reports the EIP-155 chain this pool proved it serves, 0 if unproven.
func (p *Pool) ChainID() uint64 { return p.chainID.Load() }

// SetEndpoints replaces the endpoint list (admin config change).
func (p *Pool) SetEndpoints(endpoints string) {
	// Denied hosts are dropped here so every path — the operator's configured
	// list, automatic chainlist discovery and any reload — obeys one rule.
	p.mu.Lock()
	p.endpoints = filterRPCList(endpoints)
	p.mu.Unlock()
}

// Endpoints returns the current list (for status display).
func (p *Pool) Endpoints() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return append([]string(nil), p.endpoints...)
}

// OrderedEndpoints returns eligible endpoints sorted strictly by EWMA latency
// (fastest healthy primary first, ties broken deterministically by configured
// order) while respecting cooldown windows. Returns an error if no endpoints
// are configured or all endpoints are currently in hard cooldown.
func (p *Pool) OrderedEndpoints() ([]string, error) {
	p.mu.RLock()
	endpoints := append([]string(nil), p.endpoints...)
	p.mu.RUnlock()
	if len(endpoints) == 0 {
		return nil, fmt.Errorf("no rpc endpoints configured")
	}
	health := p.healthTracker()
	candidates := health.eligible(endpoints)
	if len(candidates) == 0 {
		return nil, fmt.Errorf("all rpc endpoints failed: %w", health.cooldownFailure(endpoints))
	}
	return health.orderByLatency(candidates), nil
}

// NextFallbackRotation returns a rotating offset in [0,n) shared by every
// snapshot of this pool. Bounded observation searches (receipt/block header
// lookups) use it to vary the fixed-size window of fallback peers they try, so
// a healthy peer behind persistently failing ones is reached on a later poll
// instead of being starved by the same prefix every time.
func (p *Pool) NextFallbackRotation(n int) int {
	if p == nil || n <= 1 {
		return 0
	}
	return int((p.healthTracker().fallbackCursor.Add(1) - 1) % uint64(n))
}

// PrimaryEndpoint returns the current fastest healthy endpoint without
// mutating cooldown or probe state (falling back to the first configured
// endpoint when all endpoints are cooling, or "" when unconfigured).
func (p *Pool) PrimaryEndpoint() string {
	if p == nil {
		return ""
	}
	p.mu.RLock()
	endpoints := append([]string(nil), p.endpoints...)
	p.mu.RUnlock()
	if len(endpoints) == 0 {
		return ""
	}
	health := p.healthTracker()
	now := nowFunc()
	health.mu.Lock()
	active := make([]string, 0, len(endpoints))
	for _, ep := range endpoints {
		state := health.states[ep]
		if state == nil || !now.Before(state.until) {
			active = append(active, ep)
		}
	}
	health.mu.Unlock()
	if len(active) == 0 {
		return endpoints[0]
	}
	ordered := health.orderByLatency(active)
	return ordered[0]
}

// SeedEndpointLatency seeds an initial latency sample for endpoint ONLY when
// no fresh real-traffic EWMA latency is recorded yet.
func (p *Pool) SeedEndpointLatency(endpoint string, latency time.Duration) {
	if p == nil {
		return
	}
	p.healthTracker().seedLatency(endpoint, latency)
}

// EndpointTelemetry returns the recent passive head and EWMA latency recorded
// on this pool's shared health tracker for endpoint.
func (p *Pool) EndpointTelemetry(endpoint string) (EndpointTelemetrySnapshot, bool) {
	if p == nil {
		return EndpointTelemetrySnapshot{}, false
	}
	return p.healthTracker().telemetry(endpoint)
}

// CallSingle executes one JSON-RPC call against a specific endpoint using the
// pool's SSRF-safe transport, pacing and timeouts without rotating or mutating
// endpoint cooldown state. Callers own success/failure recording (used by
// adaptive Solana getMultipleAccounts batch sizing).
func (p *Pool) CallSingle(ctx context.Context, endpoint, method string, params any) (json.RawMessage, error) {
	return p.callOne(ctx, endpoint, method, params)
}

// CallEndpointOnce runs a single non-retrying JSON-RPC call against one exact
// endpoint while preserving enforcedChainID lazy verification, independent
// reference verification (verificationPolicy), and endpoint health/latency
// tracking. Used by sweeper positive-evidence follow-ups on distinct peers
// without incurring maxCallRounds retries on a stalled endpoint.
func (p *Pool) CallEndpointOnce(ctx context.Context, endpoint, method string, params any) (json.RawMessage, error) {
	p.mu.RLock()
	policy := p.verification
	p.mu.RUnlock()
	health := p.healthTracker()
	started := time.Now()
	result, err := p.callOneBounded(ctx, endpoint, method, params, rotationMaxWait)
	if err == nil && policy != nil && needsIndependentEvidence(method) {
		result, err = p.verifyIndependentEvidence(ctx, policy, endpoint, method, params, result)
	}
	if err != nil {
		health.fail(endpoint, err)
		health.noteMethodFailure(endpoint, method, err)
		return nil, err
	}
	health.succeed(endpoint)
	health.noteMethodSuccess(endpoint, method)
	health.recordLatency(endpoint, time.Since(started))
	return result, nil
}

// RecordEndpointSuccess marks endpoint healthy with the observed latency.
func (p *Pool) RecordEndpointSuccess(endpoint string, latency time.Duration) {
	health := p.healthTracker()
	health.succeed(endpoint)
	health.recordLatency(endpoint, latency)
}

// RecordEndpointFailure records an endpoint failure for cooldown backoff.
func (p *Pool) RecordEndpointFailure(endpoint string, err error) {
	p.healthTracker().fail(endpoint, err)
}

// maxLagCorroborationPeers caps how many backup peers MaxBlockNumber /
// MaxBlockTagHeight may probe when the primary (and potentially the first
// backup) looks visibly stalled/behind/zero, keeping worst-case calls bounded
// at 3 even on an 8-RPC pool.
const maxLagCorroborationPeers = 2

// MaxBlockNumber returns the chain head using ONLY the fastest healthy primary
// (1 RPC call in steady state). It fails over sequentially to the next healthy
// peer ONLY when the primary errors, returns invalid/zero data, lags behind the
// pool's recent high-water mark, or has not advanced past headStallFailoverWindow.
func (p *Pool) MaxBlockNumber(ctx context.Context) (uint64, error) {
	p.mu.RLock()
	endpoints := append([]string(nil), p.endpoints...)
	p.mu.RUnlock()
	if len(endpoints) == 0 {
		return 0, fmt.Errorf("no rpc endpoints configured")
	}
	health := p.healthTracker()
	candidates := health.eligible(endpoints)
	if len(candidates) == 0 {
		return 0, fmt.Errorf("all rpc endpoints failed: %w", health.cooldownFailure(endpoints))
	}
	ordered := health.orderByLatency(candidates)

	type headSample struct {
		endpoint string
		head     uint64
		elapsed  time.Duration
		lagging  bool
	}
	var (
		samples []headSample
		lastErr error
	)

	for i, endpoint := range ordered {
		if ctx.Err() != nil {
			if len(samples) > 0 {
				break
			}
			return 0, ctx.Err()
		}
		var maxWait time.Duration
		if i < len(ordered)-1 {
			maxWait = rotationMaxWait
		}
		started := time.Now()
		result, err := p.callOneBounded(ctx, endpoint, "eth_blockNumber", nil, maxWait)
		if err != nil {
			health.fail(endpoint, err)
			lastErr = err
			continue
		}
		var raw string
		if err := json.Unmarshal(result, &raw); err != nil {
			respErr := &Failure{Kind: "response", Host: endpointHost(endpoint)}
			health.fail(endpoint, respErr)
			lastErr = respErr
			continue
		}
		head, err := hexutil.DecodeUint64(raw)
		if err != nil {
			respErr := &Failure{Kind: "response", Host: endpointHost(endpoint)}
			health.fail(endpoint, respErr)
			lastErr = respErr
			continue
		}
		elapsed := time.Since(started)
		// Check lag BEFORE health.succeed so a persistently lagging primary
		// cannot reset its failure streak to 0 and get trapped in a 3s loop.
		laggingOrStalled := health.observeHeadAndCheckLag(endpoint, head)
		if len(samples) == 0 && !laggingOrStalled {
			health.succeed(endpoint)
			health.recordLatency(endpoint, elapsed)
			return head, nil
		}
		samples = append(samples, headSample{
			endpoint: endpoint,
			head:     head,
			elapsed:  elapsed,
			lagging:  laggingOrStalled,
		})
		// Stop corroborating as soon as a peer answers cleanly without lag, OR
		// once we have checked up to maxLagCorroborationPeers backups.
		if len(samples) >= 2 && (!laggingOrStalled || len(samples) >= 1+maxLagCorroborationPeers) {
			break
		}
	}

	if len(samples) == 0 {
		if lastErr != nil {
			return 0, lastErr
		}
		return 0, fmt.Errorf("all rpc endpoints failed")
	}

	bestIdx := 0
	for i := 1; i < len(samples); i++ {
		if samples[i].head > samples[bestIdx].head {
			bestIdx = i
		}
	}
	best := samples[bestIdx]
	for i, s := range samples {
		if i == bestIdx {
			if s.head == 0 {
				health.fail(s.endpoint, &Failure{Kind: "stale", Host: endpointHost(s.endpoint)})
			} else if !s.lagging || len(samples) > 1 {
				health.succeed(s.endpoint)
				health.recordLatency(s.endpoint, s.elapsed)
				if s.lagging {
					// Corroboration peer(s) did not exceed this height: chain is quiet,
					// so refresh stall anchor to avoid re-probing backups every tick.
					health.refreshHeadAdvancedAt(s.endpoint)
				}
			}
			continue
		}
		if s.head < best.head || s.head == 0 {
			health.fail(s.endpoint, &Failure{Kind: "stale", Host: endpointHost(s.endpoint)})
		} else {
			health.succeed(s.endpoint)
			health.recordLatency(s.endpoint, s.elapsed)
			health.refreshHeadAdvancedAt(s.endpoint)
		}
	}
	return best.head, nil
}

// MaxBlockTagHeight returns the height for a finality tag ("finalized"/"safe")
// using ONLY the fastest healthy tag-capable primary (1 RPC call in steady
// state). It fails over sequentially ONLY when the primary errors, returns
// null/malformed data, lags behind the pool's recent tag high-water mark, or
// stalls past tagStallFailoverWindow. When every eligible endpoint is currently
// remembered as returning null for tag within tagUnsupportedTTL, it returns
// (0, false, nil) immediately with 0 RPC calls.
//
// The boolean is false when no configured endpoint serves the tag at all: JSON
// null, an explicit rejection, an HTTP error, or an answer that is not a block
// header. A returned error is always a *Failure.
func (p *Pool) MaxBlockTagHeight(ctx context.Context, tag string) (uint64, bool, error) {
	p.mu.RLock()
	endpoints := append([]string(nil), p.endpoints...)
	p.mu.RUnlock()
	if len(endpoints) == 0 {
		return 0, false, &Failure{Kind: "request"}
	}
	health := p.healthTracker()
	candidates := health.eligible(endpoints)
	if len(candidates) == 0 {
		return 0, false, health.cooldownFailure(endpoints)
	}
	ordered := health.orderByLatency(candidates)
	supported := make([]string, 0, len(ordered))
	for _, ep := range ordered {
		if health.supportsTag(ep, tag) {
			supported = append(supported, ep)
		}
	}
	if len(supported) == 0 {
		// Every eligible endpoint already returned null for this tag within
		// tagUnsupportedTTL: do not fan out across all N nodes on every check.
		return 0, false, nil
	}
	ordered = supported

	type tagSample struct {
		endpoint string
		height   uint64
		elapsed  time.Duration
		lagging  bool
	}
	var (
		samples      []tagSample
		firstFailure *Failure
	)

	for i, endpoint := range ordered {
		if ctx.Err() != nil {
			if len(samples) > 0 {
				break
			}
			return 0, false, NewTransportFailure(ctx.Err())
		}
		var maxWait time.Duration
		if i < len(ordered)-1 {
			maxWait = rotationMaxWait
		}
		started := time.Now()
		result, err := p.callOneBounded(ctx, endpoint, "eth_getBlockByNumber", []any{tag, false}, maxWait)
		if err != nil {
			health.fail(endpoint, err)
			if firstFailure == nil {
				var observed *Failure
				if errors.As(err, &observed) {
					firstFailure = observed
				} else {
					firstFailure = &Failure{Kind: "response", Host: endpointHost(endpoint)}
				}
			}
			continue
		}
		trimmed := bytes.TrimSpace(result)
		if len(trimmed) == 0 || string(trimmed) == "null" {
			health.noteTagUnsupported(endpoint, tag)
			continue
		}
		var header struct {
			Number string `json:"number"`
		}
		if err := json.Unmarshal(trimmed, &header); err != nil || header.Number == "" {
			if firstFailure == nil {
				firstFailure = &Failure{Kind: "response", Host: endpointHost(endpoint)}
			}
			continue
		}
		height, err := hexutil.DecodeUint64(header.Number)
		if err != nil {
			if firstFailure == nil {
				firstFailure = &Failure{Kind: "response", Host: endpointHost(endpoint)}
			}
			continue
		}
		elapsed := time.Since(started)
		laggingOrStalled := health.observeTagAndCheckLag(endpoint, tag, height)
		if len(samples) == 0 && !laggingOrStalled {
			health.succeed(endpoint)
			health.recordLatency(endpoint, elapsed)
			return height, true, nil
		}
		samples = append(samples, tagSample{
			endpoint: endpoint,
			height:   height,
			elapsed:  elapsed,
			lagging:  laggingOrStalled,
		})
		if len(samples) >= 2 && (!laggingOrStalled || len(samples) >= 1+maxLagCorroborationPeers) {
			break
		}
	}

	if len(samples) > 0 {
		bestIdx := 0
		for i := 1; i < len(samples); i++ {
			if samples[i].height > samples[bestIdx].height {
				bestIdx = i
			}
		}
		best := samples[bestIdx]
		for i, s := range samples {
			if i == bestIdx {
				if s.height == 0 {
					health.fail(s.endpoint, &Failure{Kind: "stale", Host: endpointHost(s.endpoint)})
				} else if !s.lagging || len(samples) > 1 {
					health.succeed(s.endpoint)
					health.recordLatency(s.endpoint, s.elapsed)
					if s.lagging {
						health.refreshTagAdvancedAt(s.endpoint, tag)
					}
				}
				continue
			}
			if s.height < best.height || s.height == 0 {
				health.fail(s.endpoint, &Failure{Kind: "stale", Host: endpointHost(s.endpoint)})
			} else {
				health.succeed(s.endpoint)
				health.recordLatency(s.endpoint, s.elapsed)
				health.refreshTagAdvancedAt(s.endpoint, tag)
			}
		}
		return best.height, true, nil
	}
	if ctx.Err() != nil {
		return 0, false, NewTransportFailure(ctx.Err())
	}
	if firstFailure != nil {
		return 0, false, firstFailure
	}
	return 0, false, nil
}

// healthTracker lazily initialises the endpoint health state so pools built
// before this field existed keep working (and tests can construct literals).
func (p *Pool) healthTracker() *endpointHealthTracker {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.health == nil {
		p.health = newEndpointHealthTracker()
	}
	return p.health
}

// chainProofCache lazily initialises the pool-scoped eth_chainId proof cache so
// derived snapshots share proofs for the life of one pool lineage while
// independent pools stay isolated.
func (p *Pool) chainProofCache() *chainProofCache {
	p.mu.RLock()
	cache := p.chainProofs
	p.mu.RUnlock()
	if cache != nil {
		return cache
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.chainProofs == nil {
		p.chainProofs = newChainProofCache()
	}
	return p.chainProofs
}

// Call runs one JSON-RPC method, rotating endpoints on transport, RPC, or
// response-contract failure. A successful HTTP exchange alone does not prove
// that the endpoint supplied usable data for the requested method.
//
// Endpoints inside a cooldown window are skipped, and a transient failure of
// the whole rotation is retried with exponential backoff (up to maxCallRounds
// rounds) before the batch reports "all rpc endpoints failed".
func (p *Pool) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	result, _, err := p.CallEndpoint(ctx, method, params)
	return result, err
}

// CallEndpoint is Call plus the endpoint that supplied the result. A caller
// that must not trust an answer from a node that has not caught up can then ask
// that exact node instead of guessing which member of the rotation replied.
const perEndpointCallTimeout = 15 * time.Second

func (p *Pool) CallEndpoint(ctx context.Context, method string, params any) (json.RawMessage, string, error) {
	p.mu.RLock()
	endpoints := append([]string(nil), p.endpoints...)
	policy := p.verification
	p.mu.RUnlock()
	if len(endpoints) == 0 {
		return nil, "", fmt.Errorf("no rpc endpoints configured")
	}
	health := p.healthTracker()
	// An eth_getLogs span some endpoints are known to refuse. Public providers cap
	// it differently (50, 100, 1000 blocks) and answer with HTTP 400 or a JSON-RPC
	// error; sending the same oversized query to each of them in turn costs a
	// full round-trip per node and, once the healthy ones are rate limited, ends
	// the call on whichever refused last. Remember the limits, route around them.
	span, hasSpan, topicCount, hasTopics := getLogsFilterShape(method, params)
	// lastHardErr is the last failure that is not a range/topic rejection: an outage,
	// a rate limit, a quota. It is what the caller must see when the call fails, so
	// a node's "range too wide" can never mask the real reason nobody answered.
	var lastErr, lastHardErr, alreadyKnownErr error
	sawRangeLimit := false
	sawTopicLimit := false
	readOnly := isReadOnlyMethod(method)
	attempts := 0
	sawNonDefiniteRejection := false
	wrapWriteErr := func(err error) error {
		if readOnly {
			return err
		}
		if alreadyKnownErr != nil {
			return alreadyKnownErr
		}
		if sawNonDefiniteRejection || attempts == 0 {
			return &AmbiguousError{Err: err}
		}
		return err
	}
	for round := 0; round < maxCallRounds; round++ {
		candidates, splitLimit, splitTopicLimit, splitReason, splitRequired := health.candidatesForCallFiltered(endpoints, method, span, hasSpan, topicCount, hasTopics)
		if splitRequired {
			if splitReason == ReasonTopicLimit {
				return nil, "", fmt.Errorf("all rpc endpoints failed: %w", topicLimitFailure(splitTopicLimit))
			}
			return nil, "", fmt.Errorf("all rpc endpoints failed: %w", rangeLimitFailure(splitLimit))
		}
		if len(candidates) == 0 {
			return nil, "", fmt.Errorf("all rpc endpoints failed: %w", wrapWriteErr(health.cooldownFailure(endpoints)))
		}
		ordered := health.orderByLatency(candidates)
		recordFailure := func(endpoint string, err error) {
			attempts++
			if !readOnly {
				if IsAlreadyKnown(err) {
					if alreadyKnownErr == nil {
						alreadyKnownErr = err
					}
					sawNonDefiniteRejection = true
				} else if !IsRejectedKnown(err) {
					sawNonDefiniteRejection = true
				}
			}
			health.fail(endpoint, err)
			health.noteMethodFailure(endpoint, method, err)
			switch {
			case isTopicLimitFailure(err):
				sawTopicLimit = true
				if limit := TopicLimitOf(err); hasTopics && limit > 0 && limit < topicCount {
					health.learnTopicLimit(endpoint, limit)
				}
			case isRangeLimitFailure(err):
				sawRangeLimit = true
				if limit := SpanLimitOf(err); hasSpan && limit > 0 && limit < span {
					health.learnSpan(endpoint, limit)
				}
			default:
				lastHardErr = err
			}
			lastErr = err
		}
		startIdx := 0
		if hedgeDelay, ok := hedgeDelayForMethod(method); ok && (policy == nil || !needsIndependentEvidence(method)) && len(ordered) >= 2 && health.hasAtLeastTwoHealthy(ordered) {
			secondaryMaxWait := time.Duration(0)
			if len(ordered) > 2 {
				secondaryMaxWait = rotationMaxWait
			}
			res, ep, won, failed := p.raceHedgedPair(ctx, policy, health, ordered[0], ordered[1], rotationMaxWait, secondaryMaxWait, hedgeDelay, method, params)
			if won {
				return res, ep, nil
			}
			for _, f := range failed {
				recordFailure(f.endpoint, f.err)
			}
			if ctx.Err() != nil {
				return nil, "", fmt.Errorf("all rpc endpoints failed: %w", wrapWriteErr(lastErr))
			}
			// If only primary failed before hedge launched, fall through starting at ordered[1].
			// If both primary and secondary failed during the race, continue at ordered[2].
			startIdx = len(failed)
		}
		for i := startIdx; i < len(ordered); i++ {
			endpoint := ordered[i]
			// While another endpoint is left to try, a busy one is skipped rather
			// than waited for: the pacing of one throttled endpoint must not set
			// the pace of the whole pool. The last candidate waits its full turn.
			var maxWait time.Duration
			if i < len(ordered)-1 {
				maxWait = rotationMaxWait
			}
			started := time.Now()
			result, err := p.callOneBounded(ctx, endpoint, method, params, maxWait)
			if err == nil && policy != nil && needsIndependentEvidence(method) {
				result, err = p.verifyIndependentEvidence(ctx, policy, endpoint, method, params, result)
			}
			if err == nil {
				health.succeed(endpoint)
				health.noteMethodSuccess(endpoint, method)
				health.recordLatency(endpoint, time.Since(started))
				return result, endpoint, nil
			}
			recordFailure(endpoint, err)
			if ctx.Err() != nil {
				return nil, "", fmt.Errorf("all rpc endpoints failed: %w", wrapWriteErr(lastErr))
			}
		}
		if !isRetryableWithoutResponse(lastErr) || round == maxCallRounds-1 {
			break
		}
		if err := sleepWithContext(ctx, callRetryDelay(round)); err != nil {
			break
		}
	}
	if !readOnly {
		if alreadyKnownErr != nil {
			return nil, "", fmt.Errorf("all rpc endpoints failed: %w", alreadyKnownErr)
		}
		finalErr := lastErr
		if lastHardErr != nil {
			finalErr = lastHardErr
		}
		return nil, "", fmt.Errorf("all rpc endpoints failed: %w", wrapWriteErr(finalErr))
	}
	switch {
	case lastHardErr != nil:
		return nil, "", fmt.Errorf("all rpc endpoints failed: %w", lastHardErr)
	case sawTopicLimit && hasTopics:
		return nil, "", fmt.Errorf("all rpc endpoints failed: %w", topicLimitFailure(health.widestTopicLimitActive(endpoints)))
	case sawRangeLimit && hasSpan:
		// Nobody answered and every refusal was about the query's size: a
		// narrower query can succeed, so report the splittable cause.
		return nil, "", fmt.Errorf("all rpc endpoints failed: %w", rangeLimitFailure(health.widestSpanLimitActive(endpoints)))
	}
	return nil, "", fmt.Errorf("all rpc endpoints failed: %w", lastErr)
}

// isRangeLimitFailure reports a node refusing a query because of its size.
func isRangeLimitFailure(err error) bool {
	var failure *Failure
	return errors.As(err, &failure) && (failure.SpanLimit > 0 || failure.Reason == ReasonRangeLimit)
}

// isTopicLimitFailure reports a node refusing a query because its topic/address list is too long.
func isTopicLimitFailure(err error) bool {
	var failure *Failure
	return errors.As(err, &failure) && (failure.TopicLimit > 0 || failure.Reason == ReasonTopicLimit)
}

// rangeLimitFailure is what a pool reports when only a narrower query can
// succeed. It carries no node text, so it is safe for every durable record.
func rangeLimitFailure(limit uint64) *Failure {
	return &Failure{Kind: "remote", RPCCode: -32602, Reason: ReasonRangeLimit, SpanLimit: limit}
}

func topicLimitFailure(limit int) *Failure {
	return &Failure{Kind: "remote", RPCCode: -32602, Reason: ReasonTopicLimit, TopicLimit: limit}
}

// LearnedSpanRange reports (minSpan, maxSpan, true) when every currently
// eligible eth_getLogs-serving endpoint has a non-expired learned span limit.
func (p *Pool) LearnedSpanRange() (uint64, uint64, bool) {
	if p == nil {
		return 0, 0, false
	}
	p.mu.RLock()
	endpoints := append([]string(nil), p.endpoints...)
	p.mu.RUnlock()
	if len(endpoints) == 0 {
		return 0, 0, false
	}
	return p.healthTracker().learnedSpanRange(endpoints)
}

// LearnedTopicLimit reports the widest non-expired learned topic-list limit
// when every currently eligible eth_getLogs-serving endpoint has one.
func (p *Pool) LearnedTopicLimit() (int, bool) {
	if p == nil {
		return 0, false
	}
	p.mu.RLock()
	endpoints := append([]string(nil), p.endpoints...)
	p.mu.RUnlock()
	if len(endpoints) == 0 {
		return 0, false
	}
	return p.healthTracker().learnedTopicLimit(endpoints)
}

// intersectEndpoints keeps the members of a, in a's order, that are also in b.
func intersectEndpoints(a, b []string) []string {
	in := make(map[string]struct{}, len(b))
	for _, endpoint := range b {
		in[endpoint] = struct{}{}
	}
	out := make([]string, 0, len(a))
	for _, endpoint := range a {
		if _, ok := in[endpoint]; ok {
			out = append(out, endpoint)
		}
	}
	return out
}

// getLogsSpan returns the block span of an eth_getLogs request.
func getLogsSpan(method string, params any) (uint64, bool) {
	span, hasSpan, _, _ := getLogsFilterShape(method, params)
	return span, hasSpan
}

// getLogsFilterShape returns the block span and maximum non-event topic-list
// length (topics[1:]) of an eth_getLogs request.
func getLogsFilterShape(method string, params any) (span uint64, hasSpan bool, topicCount int, hasTopics bool) {
	if method != "eth_getLogs" {
		return 0, false, 0, false
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return 0, false, 0, false
	}
	var args []struct {
		FromBlock string            `json:"fromBlock"`
		ToBlock   string            `json:"toBlock"`
		Topics    []json.RawMessage `json:"topics"`
	}
	if json.Unmarshal(raw, &args) != nil || len(args) == 0 {
		return 0, false, 0, false
	}
	from, fromErr := hexutil.DecodeUint64(args[0].FromBlock)
	to, toErr := hexutil.DecodeUint64(args[0].ToBlock)
	if fromErr == nil && toErr == nil && to >= from {
		span, hasSpan = to-from+1, true
	}
	for i := 1; i < len(args[0].Topics); i++ {
		trimmed := bytes.TrimSpace(args[0].Topics[i])
		if len(trimmed) == 0 || trimmed[0] != '[' {
			continue
		}
		var list []json.RawMessage
		if json.Unmarshal(trimmed, &list) == nil && len(list) > topicCount {
			topicCount = len(list)
			hasTopics = true
		}
	}
	return span, hasSpan, topicCount, hasTopics
}

// EndpointHead reads eth_blockNumber from exactly one endpoint, without
// rotating: the answer is evidence about that node, not about the pool's
// healthiest member.
func (p *Pool) EndpointHead(ctx context.Context, endpoint string) (uint64, error) {
	result, err := p.callOne(ctx, endpoint, "eth_blockNumber", nil)
	if err != nil {
		return 0, err
	}
	var raw string
	if err := json.Unmarshal(result, &raw); err != nil {
		return 0, &Failure{Kind: "response", Host: endpointHost(endpoint)}
	}
	head, err := hexutil.DecodeUint64(raw)
	if err != nil {
		return 0, &Failure{Kind: "response", Host: endpointHost(endpoint)}
	}
	p.healthTracker().noteHead(endpoint, head)
	return head, nil
}

// CachedEndpointHead returns a recently observed eth_blockNumber for endpoint
// from this pool's shared health tracker if it is younger than maxAge.
// Callers checking near-tip sync must not trust cached heads without a
// conservative regression margin or a live RequireSyncedTo probe, because a
// reorg or load-balanced replica can report a lower height within maxAge.
func (p *Pool) CachedEndpointHead(endpoint string, maxAge time.Duration) (uint64, bool) {
	if p == nil {
		return 0, false
	}
	return p.healthTracker().cachedHead(endpoint, maxAge)
}

// RequireSyncedTo proves the node that supplied an answer had already reached
// height when it answered, and returns that observed head.
//
// A node behind the tip reports only the blocks it has: eth_getLogs then
// returns an empty (or short) array for a range it never saw, which is
// indistinguishable from "no transfers in that range". Placing the node on the
// normal endpoint cooldown is what makes the rotation move to a peer that has
// caught up instead of failing the same batch on every pass.
func (p *Pool) RequireSyncedTo(ctx context.Context, endpoint string, height uint64) (uint64, error) {
	head, err := p.EndpointHead(ctx, endpoint)
	if err != nil {
		p.healthTracker().fail(endpoint, err)
		return 0, err
	}
	if head < height {
		failure := &Failure{Kind: "stale", Host: endpointHost(endpoint)}
		p.healthTracker().fail(endpoint, failure)
		return head, failure
	}
	return head, nil
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcResponse struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (p *Pool) callOne(ctx context.Context, endpoint, method string, params any) (json.RawMessage, error) {
	return p.callOneBounded(ctx, endpoint, method, params, 0)
}

// callOneBounded is callOne with a limit on how long the endpoint's pacing may hold
// the call (zero: the default, limiterMaxWait). When enforcedChainID is set,
// every non-eth_chainId call lazily verifies endpoint's chain ID first.
func (p *Pool) callOneBounded(ctx context.Context, endpoint, method string, params any, maxWait time.Duration) (json.RawMessage, error) {
	if method != "eth_chainId" {
		if err := p.ensureEndpointChainVerified(ctx, endpoint, maxWait); err != nil {
			return nil, err
		}
	}
	return p.callOneDirect(ctx, endpoint, method, params, maxWait)
}

// callOneDirect executes one bounded JSON-RPC request against endpoint without
// running the lazy enforcedChainID gate (used by eth_chainId probing itself and
// independent reference anchors that already verify chain ID per anchor).
func (p *Pool) callOneDirect(ctx context.Context, endpoint, method string, params any, maxWait time.Duration) (json.RawMessage, error) {
	// Every caller (rotation, EndpointHead, ConfirmedNonce, GasPrice, receipts)
	// must be bounded: a node that accepts the connection but never answers
	// otherwise holds the sweep and its advisory lock for the whole run budget.
	callCtx, cancel := context.WithTimeout(ctx, perEndpointCallTimeout)
	defer cancel()
	ctx = callCtx
	host := endpointHost(endpoint)
	// Pace per endpoint before building anything: a burst that the provider
	// answers with 429 costs a full round-trip and, because Call rotates on
	// failure, burns the next endpoint too.
	if throttle := ThrottleFor(endpoint); throttle != nil {
		if err := throttle.WaitBounded(ctx, maxWait); err != nil {
			if errors.Is(err, errLocalRateLimit) {
				return nil, &Failure{Kind: "http", HTTPStatus: http.StatusTooManyRequests, Host: host, Throttled: true}
			}
			failure := NewTransportFailure(err)
			failure.Host = host
			return nil, failure
		}
	}
	body, err := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: 1, Method: method, Params: params})
	if err != nil {
		return nil, &Failure{Kind: "request", Host: host}
	}
	resp, err := p.post(ctx, endpoint, body, method, maxWait)
	switch {
	case err == nil:
	case errors.Is(err, errBuildRequest):
		return nil, &Failure{Kind: "request", Host: host}
	case errors.Is(err, errLocalRateLimit):
		// The adaptive limiter refused the call; the node was not asked.
		return nil, &Failure{Kind: "http", HTTPStatus: http.StatusTooManyRequests, Host: host, Throttled: true}
	default:
		failure := NewTransportFailure(err)
		failure.Host = host
		return nil, failure
	}
	defer closeBody(resp.Body)
	if resp.StatusCode != http.StatusOK {
		failure := &Failure{Kind: "http", HTTPStatus: resp.StatusCode, Host: host}
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		// Providers refuse an oversized eth_getLogs with HTTP 400/413/422 and say
		// the limit in the body ("ranges over 100 blocks are not supported on
		// free plan"), and answer 402/429/503 when the daily allowance or the
		// prepaid balance is gone ("daily request limit reached", "Insufficient RU
		// balance"). Keep what they said: the pool learns limits and quota from it.
		switch resp.StatusCode {
		case http.StatusBadRequest, http.StatusPaymentRequired, http.StatusRequestEntityTooLarge,
			http.StatusUnprocessableEntity, http.StatusTooManyRequests, http.StatusServiceUnavailable:
			annotateFromErrorBody(failure, errBody)
		}
		if resp.StatusCode == http.StatusPaymentRequired {
			// 402 is "payment required": the plan's allowance or the prepaid balance
			// is spent, whatever the body (some providers send none). Waiting seconds
			// cannot help, so it gets the long quota cooldown and the rotation moves
			// on, instead of asking again at the next call.
			failure.Quota = true
		}
		return nil, failure
	}
	var decoded rpcResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&decoded); err != nil {
		return nil, &Failure{Kind: "response", Host: host}
	}
	if decoded.Error != nil {
		// Keep the node's text only as a sanitised diagnostic: Error() stays a
		// fixed phrase so a durable record can never carry endpoint credentials.
		// The node controls this text: bound it before anything runs over it.
		message := truncateNodeMessage(decoded.Error.Message)
		reason, limit, topicLimit := classifyRemoteDetails(message)
		return nil, &Failure{Kind: "remote", RPCCode: decoded.Error.Code,
			Reason: reason, Message: message, Host: host, SpanLimit: limit, TopicLimit: topicLimit}
	}
	if method == "eth_getLogs" && !validLogsResult(decoded.Result) {
		return nil, &Failure{Kind: "response", Host: host}
	}
	return decoded.Result, nil
}

// maxResponseBytes bounds what one answer is read as. It applies to the
// DECOMPRESSED stream (the client asks for gzip), so a small body on the wire
// cannot expand into more memory than this. An answer that does not fit fails as
// "response", which the scanner answers by splitting the query: that is how an
// unfiltered eth_getLogs over a busy range (tens of MB) is meant to end.
const maxResponseBytes = 8 << 20

// maxDrainBytes is how much of an unread answer is discarded so its connection
// can be reused. Go keeps a connection only when the body was read to its end;
// a JSON decoder stops at the closing brace, before a chunked body's terminator.
const maxDrainBytes = 64 << 10

func closeBody(body io.ReadCloser) {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, maxDrainBytes))
	_ = body.Close()
}

// errBuildRequest is post's report that the request could not even be built.
var errBuildRequest = errors.New("rpc request could not be built")

// post sends one JSON-RPC request.
//
// A method that is not on the read-only list goes on a fresh connection and is
// never sent a second time here: it may change chain state, and "the connection
// failed" does not say whether the node saw it (that stays a question for the
// receipt check, exactly as before connections were reused).
//
// A read-only method that fails on a REUSED connection with the signature of a
// connection the server closed while it sat idle is sent once more on a new one.
// Repeating a read cannot change anything, and without it every idle-timeout race
// would surface as a failed scan batch. A failure on a connection that was new
// proves nothing about staleness and is not retried; neither is a timeout.
func (p *Pool) post(ctx context.Context, endpoint string, body []byte, method string, maxWait time.Duration) (*http.Response, error) {
	readOnly := isReadOnlyMethod(method) || method == "eth_batch"
	resp, reused, err := p.postOnce(ctx, endpoint, body, callHint{fresh: !readOnly, maxWait: maxWait, method: method})
	if err == nil || !readOnly || !reused || ctx.Err() != nil || !isStaleConnError(err) {
		return resp, err
	}
	resp, _, err = p.postOnce(ctx, endpoint, body, callHint{fresh: true, staleRetry: true, maxWait: maxWait, method: method})
	return resp, err
}

// postOnce is one attempt; it reports whether the attempt rode a reused connection.
func (p *Pool) postOnce(ctx context.Context, endpoint string, body []byte, hint callHint) (*http.Response, bool, error) {
	var reused atomic.Bool
	reqCtx := httptrace.WithClientTrace(context.WithValue(ctx, callHintKey{}, hint), &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) { reused.Store(info.Reused) },
	})
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, false, errBuildRequest
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	return resp, reused.Load(), err
}

// endpointHost extracts the hostname of a configured endpoint for safe logging.
// Anything unparsable yields the empty string rather than the raw value.
func endpointHost(endpoint string) string {
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Host == "" {
		return ""
	}
	return parsed.Hostname()
}

// eth_getLogs must return an array, including [] when no logs match. In
// particular, JSON null decodes into a nil Go slice without error and must not
// be mistaken for a successful empty scan. Validate before Call returns so an
// unhealthy endpoint cannot prevent failover to the next configured endpoint.
func validLogsResult(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return false
	}
	var logs []map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &logs); err != nil || logs == nil {
		return false
	}
	for _, log := range logs {
		if log == nil {
			return false
		}
		for _, field := range []string{"address", "data", "blockNumber", "blockHash", "transactionHash", "logIndex"} {
			var value string
			if json.Unmarshal(log[field], &value) != nil || value == "" {
				return false
			}
			switch field {
			case "address":
				decoded, err := hexutil.Decode(value)
				if err != nil || len(decoded) != 20 {
					return false
				}
			case "blockHash", "transactionHash":
				decoded, err := hexutil.Decode(value)
				if err != nil || len(decoded) != 32 {
					return false
				}
			case "blockNumber", "logIndex":
				if _, err := hexutil.DecodeUint64(value); err != nil {
					return false
				}
			case "data":
				if _, err := hexutil.Decode(value); err != nil {
					return false
				}
			}
		}
		var topics []string
		if json.Unmarshal(log["topics"], &topics) != nil || topics == nil || len(topics) > 4 {
			return false
		}
		for _, topic := range topics {
			decoded, err := hexutil.Decode(topic)
			if err != nil || len(decoded) != 32 {
				return false
			}
		}
	}
	return true
}

// BlockNumberEndpoint returns the latest block number and the endpoint that
// supplied it, seeding the pool's per-endpoint head cache for sync checks.
func (p *Pool) BlockNumberEndpoint(ctx context.Context) (uint64, string, error) {
	result, endpoint, err := p.CallEndpoint(ctx, "eth_blockNumber", nil)
	if err != nil {
		return 0, "", err
	}
	var hex string
	if err := json.Unmarshal(result, &hex); err != nil {
		return 0, "", &Failure{Kind: "response"}
	}
	number, err := hexutil.DecodeUint64(hex)
	if err != nil {
		return 0, "", &Failure{Kind: "response"}
	}
	p.healthTracker().noteHead(endpoint, number)
	return number, endpoint, nil
}

// BlockNumber returns the latest block number (EVM chains).
func (p *Pool) BlockNumber(ctx context.Context) (uint64, error) {
	number, _, err := p.BlockNumberEndpoint(ctx)
	return number, err
}

// Balance returns an address's native balance in wei.
func (p *Pool) Balance(ctx context.Context, address string) (*big.Int, error) {
	result, err := p.Call(ctx, "eth_getBalance", []any{address, "latest"})
	if err != nil {
		return nil, err
	}
	var hex string
	if err := json.Unmarshal(result, &hex); err != nil {
		return nil, &Failure{Kind: "response"}
	}
	value, err := hexutil.DecodeBig(hex)
	if err != nil {
		return nil, &Failure{Kind: "response"}
	}
	return value, nil
}

// Nonce returns the account's next nonce including pending transactions;
// gas top-up and sweep for one address are serial, so pending is correct.
func (p *Pool) Nonce(ctx context.Context, address string) (uint64, error) {
	return p.transactionCount(ctx, address, "pending")
}

// ConfirmedNonce is the number of transactions the account has had mined. A
// transaction still waiting in a node's pool is not counted, so a reserved nonce
// below this value was used by something else and can never be mined again.
func (p *Pool) ConfirmedNonce(ctx context.Context, address string) (uint64, error) {
	return p.transactionCount(ctx, address, "latest")
}

func (p *Pool) transactionCount(ctx context.Context, address, tag string) (uint64, error) {
	result, err := p.Call(ctx, "eth_getTransactionCount", []any{address, tag})
	if err != nil {
		return 0, err
	}
	var hex string
	if err := json.Unmarshal(result, &hex); err != nil {
		return 0, &Failure{Kind: "response"}
	}
	nonce, err := hexutil.DecodeUint64(hex)
	if err != nil {
		return 0, &Failure{Kind: "response"}
	}
	return nonce, nil
}

// GasPrice returns the current gas price in wei.
//
// It is the median of what the healthy endpoints answer, clamped to the floor
// of the chain this pool proved it serves (GasPriceFloor). A single endpoint
// reporting a nonsense fee — 0x1 on BSC — can therefore neither set the price
// nor be signed: a fee below the floor is the one defect that produces a
// transaction which is valid, broadcast, and impossible to mine.
func (p *Pool) GasPrice(ctx context.Context) (*big.Int, error) {
	floor := GasPriceFloor(p.chainID.Load())
	if cached := p.cachedGasPrice(); cached != nil {
		return clampGasPrice(cached, floor), nil
	}
	quote, err := p.robustGasPrice(ctx)
	if err != nil {
		return nil, err
	}
	price := clampGasPrice(quote, floor)
	p.storeGasPrice(price)
	return price, nil
}

// EstimateGas estimates the EVM execution + L1 calldata gas limit for a transaction.
func (p *Pool) EstimateGas(ctx context.Context, from, to string, data []byte, value *big.Int) (uint64, error) {
	call := map[string]string{"to": to}
	if strings.TrimSpace(from) != "" {
		call["from"] = from
	}
	if len(data) > 0 {
		call["data"] = hexutil.Encode(data)
	}
	if value != nil && value.Sign() > 0 {
		call["value"] = hexutil.EncodeBig(value)
	}
	result, err := p.Call(ctx, "eth_estimateGas", []any{call})
	if err != nil {
		return 0, err
	}
	var hexStr string
	if err := json.Unmarshal(result, &hexStr); err != nil {
		return 0, &Failure{Kind: "response"}
	}
	gas, err := hexutil.DecodeUint64(hexStr)
	if err != nil || gas == 0 {
		return 0, &Failure{Kind: "response"}
	}
	return gas, nil
}

// SendRawTransaction broadcasts a signed transaction and returns its hash.
// A node that already has the transaction returns the same hash, so retrying
// a broadcast is safe.
func (p *Pool) SendRawTransaction(ctx context.Context, rawTx string) (string, error) {
	result, err := p.Call(ctx, "eth_sendRawTransaction", []any{rawTx})
	if err != nil {
		return "", err
	}
	var hash string
	if err := json.Unmarshal(result, &hash); err != nil {
		return "", &Failure{Kind: "response"}
	}
	if hash == "" {
		return "", fmt.Errorf("empty transaction hash")
	}
	return hash, nil
}

// TransactionByHash reports whether a node in the rotation can see the
// transaction. A JSON null is a definitive absence from that node, not an
// error; transport failures stay errors so a caller never treats "the endpoint
// timed out" as "the transaction does not exist".
func (p *Pool) TransactionByHash(ctx context.Context, hash string) (bool, error) {
	result, err := p.Call(ctx, "eth_getTransactionByHash", []any{hash})
	if err != nil {
		return false, err
	}
	trimmed := bytes.TrimSpace(result)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return false, nil
	}
	var tx struct {
		Hash string `json:"hash"`
	}
	if err := json.Unmarshal(trimmed, &tx); err != nil {
		return false, &Failure{Kind: "response"}
	}
	if !strings.EqualFold(tx.Hash, hash) {
		return false, &Failure{Kind: "response"}
	}
	return true, nil
}

// TightestLimits returns the most restrictive limits across the pool, so a
// caller can size a query that every endpoint in the rotation will accept.
// Unknown endpoints do not constrain: a pool with no configured limits keeps
// the previous behaviour exactly.
func (p *Pool) TightestLimits() (EndpointLimits, bool) {
	p.mu.RLock()
	endpoints := append([]string(nil), p.endpoints...)
	p.mu.RUnlock()
	var tight EndpointLimits
	found := false
	for _, endpoint := range endpoints {
		limits, ok := EndpointLimitsFor(endpoint)
		if !ok {
			continue
		}
		found = true
		if limits.MaxBlocks > 0 && (tight.MaxBlocks == 0 || limits.MaxBlocks < tight.MaxBlocks) {
			tight.MaxBlocks = limits.MaxBlocks
		}
		if limits.MaxAddresses > 0 && (tight.MaxAddresses == 0 || limits.MaxAddresses < tight.MaxAddresses) {
			tight.MaxAddresses = limits.MaxAddresses
		}
	}
	if !found {
		return EndpointLimits{}, false
	}
	return tight, true
}
