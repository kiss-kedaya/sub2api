package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"
)

const maxChainProofCacheEntries = 4096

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

// ForChain verifies EACH endpoint before it may serve a money-moving job.
// A successful probe on one rotating endpoint cannot authorize the others.
func (p *Pool) ForChain(ctx context.Context, chainID uint64) (*Pool, error) {
	p = p.Snapshot()
	if chainID == 0 {
		return nil, fmt.Errorf("missing expected RPC chain id")
	}
	var endpoints []string
	for _, endpoint := range p.Endpoints() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		raw, err := p.WithEndpoints(endpoint).Call(ctx, "eth_chainId", nil)
		if err != nil {
			continue
		}
		var quantity string
		if json.Unmarshal(raw, &quantity) != nil {
			continue
		}
		got, err := hexutil.DecodeUint64(quantity)
		if err == nil && got == chainID {
			endpoints = append(endpoints, endpoint)
		}
	}
	if len(endpoints) == 0 {
		return nil, fmt.Errorf("no RPC endpoints verified for chain id %d", chainID)
	}
	verified := p.WithEndpoints(strings.Join(endpoints, ","))
	// Only verified endpoints survive into the snapshot, and every one of them
	// answered this exact chain id: the gas price floor is now a proven fact
	// about the pool rather than a configured guess.
	verified.chainID.Store(chainID)
	verified.clearGasPriceCache()
	return verified, nil
}
