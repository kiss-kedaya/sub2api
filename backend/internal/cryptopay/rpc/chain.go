package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"
)

const (
	maxChainProofCacheEntries = 4096
	defaultChainProofTTL      = 5 * time.Minute
	defaultChainProofFailTTL  = 10 * time.Second
	forChainProbeTimeout      = 1500 * time.Millisecond
)

// chainMismatchError preserves the human-readable chain-mismatch wording while
// wrapping an auth-config *Failure so endpointCooldown / isHardCooldownError
// place wrong-chain endpoints into authEndpointCooldown (5m) and exclude them
// from eligible(), hasAtLeastTwoHealthy(), and raceHedgedPair().
type chainMismatchError struct {
	label string
	got   uint64
	want  uint64
	cause *Failure
}

func (e *chainMismatchError) Error() string {
	return fmt.Sprintf("RPC chain mismatch for %s: got %d, want %d", e.label, e.got, e.want)
}

func (e *chainMismatchError) Unwrap() error { return e.cause }

func isChainMismatchError(err error) bool {
	var mismatch *chainMismatchError
	return errors.As(err, &mismatch)
}

func chainProofFailureTTL(err error) time.Duration {
	if isChainMismatchError(err) {
		return authEndpointCooldown
	}
	return defaultChainProofFailTTL
}

var configuredChainProofTTL atomic.Int64 // nanoseconds; 0 uses defaultChainProofTTL

// SetChainProofTTL overrides the cache TTL of successful eth_chainId proofs
// used by lazy per-endpoint chain verification. Zero or negative restores 5m.
func SetChainProofTTL(ttl time.Duration) {
	if ttl <= 0 {
		configuredChainProofTTL.Store(0)
		return
	}
	configuredChainProofTTL.Store(int64(ttl))
}

func effectiveChainProofTTL() time.Duration {
	if ns := configuredChainProofTTL.Load(); ns > 0 {
		return time.Duration(ns)
	}
	return defaultChainProofTTL
}

type chainProofEntry struct {
	err   error
	until time.Time
}

// chainProofCache remembers per-endpoint eth_chainId verification outcomes for
// one Pool lineage (shared across Snapshot/WithEndpoints derivatives and
// isolated from independent pools). Scoping proofs to the pool prevents
// unrelated tests or temporary pools from poisoning one another when ephemeral
// localhost ports are reused, while keeping long-lived production pools cached
// across scan passes and endpoint reloads.
type chainProofCache struct {
	mu    sync.Mutex
	byKey map[string]chainProofEntry
}

func newChainProofCache() *chainProofCache {
	return &chainProofCache{byKey: make(map[string]chainProofEntry)}
}

func chainProofKey(chain, endpoint string) string { return chain + "|" + endpoint }

func canonicalChainProofName(chainName string, chainID uint64) string {
	if trimmed := strings.TrimSpace(chainName); trimmed != "" {
		return trimmed
	}
	switch chainID {
	case 1:
		return "ethereum"
	case 56:
		return "bsc"
	case 137:
		return "polygon"
	case 42161:
		return "arbitrum"
	case 8453:
		return "base"
	case 196:
		return "xlayer"
	case 9745:
		return "plasma"
	default:
		return fmt.Sprintf("eip155:%d", chainID)
	}
}

// CachedChainProof returns a non-expired chain verification outcome cached on
// this pool lineage for (chain, endpoint) at now.
func (p *Pool) CachedChainProof(chain, endpoint string, now time.Time) (error, bool) {
	if p == nil {
		return nil, false
	}
	cache := p.chainProofCache()
	cache.mu.Lock()
	defer cache.mu.Unlock()
	entry, ok := cache.byKey[chainProofKey(chain, endpoint)]
	if !ok || !now.Before(entry.until) {
		return nil, false
	}
	return entry.err, true
}

// StoreChainProof records a chain verification outcome for (chain, endpoint)
// on this pool lineage for ttl starting at now.
func (p *Pool) StoreChainProof(chain, endpoint string, err error, now time.Time, ttl time.Duration) {
	if p == nil || ttl <= 0 {
		return
	}
	cache := p.chainProofCache()
	cache.mu.Lock()
	defer cache.mu.Unlock()
	key := chainProofKey(chain, endpoint)
	if _, exists := cache.byKey[key]; !exists && len(cache.byKey) >= maxChainProofCacheEntries {
		for k, v := range cache.byKey {
			if !now.Before(v.until) {
				delete(cache.byKey, k)
			}
		}
		if len(cache.byKey) >= maxChainProofCacheEntries {
			cache.byKey = make(map[string]chainProofEntry)
		}
	}
	cache.byKey[key] = chainProofEntry{
		err:   err,
		until: now.Add(ttl),
	}
}

func (p *Pool) proofNow() time.Time {
	p.mu.RLock()
	clock := p.proofClock
	p.mu.RUnlock()
	if clock != nil {
		return clock()
	}
	return nowFunc()
}

func (p *Pool) enforcedChainProofKey(chainID uint64) string {
	p.mu.RLock()
	key := p.enforcedChainKey
	p.mu.RUnlock()
	if key != "" {
		return key
	}
	return canonicalChainProofName("", chainID)
}

func (p *Pool) probeEndpointChainID(ctx context.Context, endpoint, chainName string, wantChainID uint64, maxWait time.Duration) error {
	started := time.Now()
	raw, err := p.callOneDirect(ctx, endpoint, "eth_chainId", nil, maxWait)
	if err != nil {
		return err
	}
	var quantity string
	if err := json.Unmarshal(raw, &quantity); err != nil {
		return &Failure{Kind: "response", Host: endpointHost(endpoint)}
	}
	got, err := hexutil.DecodeUint64(quantity)
	if err != nil {
		return &Failure{Kind: "response", Host: endpointHost(endpoint)}
	}
	if got != wantChainID {
		p.healthTracker().clearLatency(endpoint)
		label := chainName
		if label == "" {
			label = fmt.Sprintf("chain %d", wantChainID)
		}
		return &chainMismatchError{
			label: label,
			got:   got,
			want:  wantChainID,
			cause: &Failure{
				Kind:       "http",
				HTTPStatus: http.StatusForbidden,
				Reason:     "wrong chain",
				Host:       endpointHost(endpoint),
			},
		}
	}
	// Seed initial latency ONLY — never call health.succeed() on eth_chainId
	// alone, because an endpoint in 15m quota/stale cooldown on real RPC methods
	// can still answer eth_chainId and must not have its failure backoff cleared.
	p.healthTracker().seedLatency(endpoint, time.Since(started))
	return nil
}

// ensureEndpointChainVerified enforces lazy per-endpoint eth_chainId
// verification whenever this Pool snapshot was bound to a chain via ForChain /
// ForChainNamed. Cached valid proofs cost 0 RPCs; untried backup endpoints are
// verified lazily on first failover BEFORE any non-eth_chainId request can ever
// reach them, preventing cross-chain confusion without eagerly probing all N
// idle backups.
func (p *Pool) ensureEndpointChainVerified(ctx context.Context, endpoint string, maxWait time.Duration) error {
	wantChainID := p.enforcedChainID.Load()
	if wantChainID == 0 {
		return nil
	}
	proofKey := p.enforcedChainProofKey(wantChainID)
	now := p.proofNow()
	if cachedErr, ok := p.CachedChainProof(proofKey, endpoint, now); ok {
		return cachedErr
	}
	err := p.probeEndpointChainID(ctx, endpoint, proofKey, wantChainID, maxWait)
	if ctx.Err() == nil {
		ttl := effectiveChainProofTTL()
		if err != nil {
			ttl = chainProofFailureTTL(err)
			p.healthTracker().failAt(endpoint, err, p.proofNow())
		}
		p.StoreChainProof(proofKey, endpoint, err, p.proofNow(), ttl)
	}
	return err
}

// ForChain returns a chain-bound Pool snapshot that verifies endpoints LAZILY
// in fastest-healthy order: it verifies only the active primary (reusing
// chainProofs cache within chainProofTTL = 0 RPCs when warm, 1 eth_chainId on
// cold start) and protects all untried failover backups with enforcedChainID so
// NO backup can ever serve a money-moving or verification RPC before proving
// eth_chainId == chainID.
func (p *Pool) ForChain(ctx context.Context, chainID uint64) (*Pool, error) {
	if chainID == 0 {
		return nil, fmt.Errorf("missing expected RPC chain id")
	}
	verified, err := p.forChainLazy(ctx, "", chainID, nil)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("no RPC endpoints verified for chain id %d", chainID)
	}
	return verified, nil
}

// ForChainNamed behaves like ForChain using an explicit chain proof namespace
// and optional clock seam (used by scanner.verifiedChainPool).
func (p *Pool) ForChainNamed(ctx context.Context, chainName string, chainID uint64, clock func() time.Time) (*Pool, error) {
	if chainID == 0 {
		return nil, fmt.Errorf("missing expected RPC chain id")
	}
	return p.forChainLazy(ctx, chainName, chainID, clock)
}

func (p *Pool) forChainLazy(ctx context.Context, chainName string, chainID uint64, clock func() time.Time) (*Pool, error) {
	p = p.Snapshot()
	configured := p.Endpoints()
	if len(configured) == 0 {
		return nil, fmt.Errorf("no verified RPC endpoints for %s: no rpc endpoints configured", canonicalChainProofName(chainName, chainID))
	}
	proofKey := canonicalChainProofName(chainName, chainID)
	nowFn := clock
	if nowFn == nil {
		nowFn = nowFunc
	}

	health := p.healthTracker()
	nowStart := nowFn()
	// Strictly respect health.eligibleAt so hard-cooling (401/402/403/wrong-chain)
	// endpoints are NEVER blasted past hardCooldownProbeInterval (2m).
	eligible := health.eligibleAt(configured, nowStart)
	if len(eligible) == 0 {
		return nil, fmt.Errorf("no verified RPC endpoints for %s: %w", proofKey, health.cooldownFailure(configured))
	}
	ordered := health.orderByLatency(eligible)

	var errs []error
	rejected := make(map[string]bool)
	verifiedPrimary := ""

	for _, endpoint := range ordered {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		now := nowFn()
		if cachedErr, ok := p.CachedChainProof(proofKey, endpoint, now); ok {
			if cachedErr == nil {
				verifiedPrimary = endpoint
				break
			}
			rejected[endpoint] = true
			errs = append(errs, cachedErr)
			continue
		}
		probeCtx, cancel := context.WithTimeout(ctx, forChainProbeTimeout)
		probeErr := p.probeEndpointChainID(probeCtx, endpoint, proofKey, chainID, 0)
		probeTimedOut := probeCtx.Err() != nil
		cancel()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if probeErr == nil {
			p.StoreChainProof(proofKey, endpoint, nil, nowFn(), effectiveChainProofTTL())
			verifiedPrimary = endpoint
			break
		}
		if !probeTimedOut {
			p.StoreChainProof(proofKey, endpoint, probeErr, nowFn(), chainProofFailureTTL(probeErr))
		}
		health.failAt(endpoint, probeErr, nowFn())
		rejected[endpoint] = true
		errs = append(errs, probeErr)
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if verifiedPrimary == "" {
		return nil, fmt.Errorf("no verified RPC endpoints for %s: %w", proofKey, errors.Join(append(errs, errors.New("chain verification failed"))...))
	}

	// Keep the verified primary plus untried non-hard-cooling backups (excluding
	// endpoints proven failed/wrong-chain/stalled or cached as failed). Every
	// untried backup stays strictly gated by enforcedChainID before any RPC call.
	now := nowFn()
	surviving := make([]string, 0, len(configured))
	for _, ep := range configured {
		if rejected[ep] {
			continue
		}
		if cachedErr, ok := p.CachedChainProof(proofKey, ep, now); ok && cachedErr != nil {
			continue
		}
		if ep != verifiedPrimary && health.isHardCoolingAt(ep, now) {
			continue
		}
		surviving = append(surviving, ep)
	}
	if len(surviving) == 0 {
		surviving = []string{verifiedPrimary}
	}

	verified := p.WithEndpoints(strings.Join(surviving, ","))
	verified.chainID.Store(chainID)
	verified.enforcedChainID.Store(chainID)
	verified.enforcedChainKey = proofKey
	verified.proofClock = clock
	verified.clearGasPriceCache()
	return verified, nil
}
