package rpc

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestPoolChainProofCacheIsolatesIndependentPoolsAndSharesLineage(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	const ep = "http://127.0.0.1:41234"
	wantErr := errors.New("RPC chain mismatch for bsc: got 1, want 56")

	poolA := NewPoolWithHTTPClient(ep, nil)
	poolB := NewPoolWithHTTPClient(ep, nil)

	// Storing a failure on poolA must be visible on poolA and its derivatives,
	// and completely invisible on independent poolB sharing the same URL.
	poolA.StoreChainProof("bsc", ep, wantErr, now, 10*time.Second)

	if err, ok := poolB.CachedChainProof("bsc", ep, now.Add(time.Second)); ok || err != nil {
		t.Fatalf("independent poolB leaked poolA proof: ok=%v err=%v", ok, err)
	}

	for name, derived := range map[string]*Pool{
		"self":          poolA,
		"snapshot":      poolA.Snapshot(),
		"withEndpoints": poolA.WithEndpoints(ep),
		"withChainID":   poolA.WithChainID(56),
	} {
		err, ok := derived.CachedChainProof("bsc", ep, now.Add(5*time.Second))
		if !ok || !errors.Is(err, wantErr) {
			t.Fatalf("%s did not inherit poolA chain proof: ok=%v err=%v", name, ok, err)
		}
	}

	// Expiry boundary: valid strictly before until, expired at until.
	if _, ok := poolA.CachedChainProof("bsc", ep, now.Add(10*time.Second)); ok {
		t.Fatal("proof should expire at exact TTL boundary")
	}

	// Nil pool and non-positive TTL are safe no-ops.
	var nilPool *Pool
	nilPool.StoreChainProof("bsc", ep, nil, now, time.Minute)
	if _, ok := nilPool.CachedChainProof("bsc", ep, now); ok {
		t.Fatal("nil pool must never report a cached proof")
	}
	poolB.StoreChainProof("bsc", ep, nil, now, 0)
	if _, ok := poolB.CachedChainProof("bsc", ep, now); ok {
		t.Fatal("non-positive TTL must not cache a proof")
	}
}

func TestPoolChainProofCachePrunesExpiredBeforeEviction(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	pool := NewPoolWithHTTPClient("http://127.0.0.1:1", nil)

	// Store one long-lived entry and fill up to maxChainProofCacheEntries with
	// short-lived entries (1 + (max-1) == max).
	pool.StoreChainProof("bsc", "http://127.0.0.1:keep", nil, now, 10*time.Minute)
	for i := 0; i < maxChainProofCacheEntries-1; i++ {
		pool.StoreChainProof("bsc", fmt.Sprintf("http://127.0.0.1:%d", 1000+i), nil, now, time.Second)
	}

	// After the short-lived entries expire, inserting a new key must prune the
	// expired ones instead of wiping the still-valid long-lived entry.
	later := now.Add(5 * time.Second)
	pool.StoreChainProof("bsc", "http://127.0.0.1:fresh", nil, later, time.Minute)

	if err, ok := pool.CachedChainProof("bsc", "http://127.0.0.1:keep", later); !ok || err != nil {
		t.Fatalf("still-valid entry should survive expired-entry pruning: ok=%v err=%v", ok, err)
	}
	if err, ok := pool.CachedChainProof("bsc", "http://127.0.0.1:fresh", later); !ok || err != nil {
		t.Fatalf("freshly inserted entry missing: ok=%v err=%v", ok, err)
	}
}
