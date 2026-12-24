package scanner

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
)

// withProofClock installs clock for one test and puts the previous one back.
func withProofClock(t *testing.T, clock func() time.Time) {
	t.Helper()
	previous := setProofClock(clock)
	t.Cleanup(func() { setProofClock(previous) })
}

// What an earlier test that was handed this very address would have left behind
// on its own Pool must not vouch for a later Pool whose server serves another chain.
func TestStaleChainProofDoesNotVouchForALaterServerOnTheSameAddress(t *testing.T) {
	fixture := newRPCFixture(testTransfer())
	fixture.chainID = "0x1" // an Ethereum node answering for BSC
	pool := fixture.pool(t)
	endpoint := pool.Endpoints()[0]

	earlierPool := rpc.NewPoolWithHTTPClient(endpoint, nil)
	storeChainProof(earlierPool, "bsc", endpoint, nil)

	if _, err := verifiedChainPool(t.Context(), pool, "bsc"); err == nil {
		t.Fatal("a proof left behind by an earlier pool vouched for a server on another chain")
	}
	if fixture.callCount("eth_chainId") == 0 {
		t.Fatal("the endpoint was not probed: a cached proof was trusted")
	}
}

// Reproduces the Linux ephemeral-port reuse flake: an earlier test caches a 10s
// chain-mismatch failure for 127.0.0.1:<port>, then a later test starts a fresh
// Pool against the exact same address serving the right chain. The earlier Pool
// must keep its 10s anti-storm failure cache while the later Pool probes fresh.
func TestStaleChainProofFailureDoesNotPoisonALaterPoolOnTheSameAddress(t *testing.T) {
	var chainID atomic.Value
	chainID.Store("0x1") // Ethereum (wrong chain for BSC)
	var chainIDCalls atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Method != "eth_chainId" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		chainIDCalls.Add(1)
		curChainID, _ := chainID.Load().(string)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"result":  curChainID,
		})
	}))
	t.Cleanup(server.Close)

	// Earlier test's pool observes wrong chain and caches the 10s failure.
	earlierPool := rpc.NewPoolWithHTTPClient(server.URL, server.Client())
	_, err := verifiedChainPool(t.Context(), earlierPool, "bsc")
	if err == nil || !strings.Contains(err.Error(), "chain mismatch") {
		t.Fatalf("expected chain mismatch from earlier pool, got %v", err)
	}
	callsAfterFirst := chainIDCalls.Load()
	if callsAfterFirst == 0 {
		t.Fatal("expected initial eth_chainId probe on earlier pool")
	}

	// Simulate a new server bound to the exact same URL now serving BSC.
	chainID.Store("0x38")

	// Earlier pool still honours its own 10s failure cache (production anti-storm).
	if _, err := verifiedChainPool(t.Context(), earlierPool, "bsc"); err == nil {
		t.Fatal("earlier pool should still remember its recent failure within 10s")
	}
	if got := chainIDCalls.Load(); got != callsAfterFirst {
		t.Fatalf("earlier pool re-probed within 10s failure TTL: %d -> %d", callsAfterFirst, got)
	}

	// Later test builds an independent Pool for the exact same endpoint URL:
	// it must NOT inherit earlierPool's cached chain mismatch failure.
	laterPool := rpc.NewPoolWithHTTPClient(server.URL, server.Client())
	verified, err := verifiedChainPool(t.Context(), laterPool, "bsc")
	if err != nil {
		t.Fatalf("later independent pool was poisoned by earlier pool's cached failure: %v", err)
	}
	if got := verified.Endpoints(); len(got) != 1 || got[0] != server.URL {
		t.Fatalf("unexpected verified endpoints: %v", got)
	}
	if got := chainIDCalls.Load(); got <= callsAfterFirst {
		t.Fatalf("later pool did not probe eth_chainId: calls stayed %d", got)
	}
}

// Reproduces the clock-skew amplification bug: an earlier test installing a
// future proofClock (e.g. 2099) must not leave behind a long-lived entry that
// poisons a later pool once proofClock is restored to time.Now.
func TestChainProofClockSkewFromEarlierTestDoesNotPoisonLaterPool(t *testing.T) {
	var chainID atomic.Value
	chainID.Store("0x1")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		curChainID, _ := chainID.Load().(string)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"result":  curChainID,
		})
	}))
	t.Cleanup(server.Close)

	t.Run("earlier_future_clock_failure", func(t *testing.T) {
		future := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
		withProofClock(t, func() time.Time { return future })
		pool := rpc.NewPoolWithHTTPClient(server.URL, server.Client())
		if _, err := verifiedChainPool(t.Context(), pool, "bsc"); err == nil {
			t.Fatal("expected chain mismatch")
		}
	})

	chainID.Store("0x38")
	t.Run("later_real_clock_fresh_pool", func(t *testing.T) {
		pool := rpc.NewPoolWithHTTPClient(server.URL, server.Client())
		if _, err := verifiedChainPool(t.Context(), pool, "bsc"); err != nil {
			t.Fatalf("fresh pool poisoned after future-clock test cleanup: %v", err)
		}
	})
}

// Production workers derive Snapshot/WithEndpoints/WithChainID pools on every
// scan pass. All derivatives of one configured Pool must share its proof cache.
func TestChainProofSharedAcrossPoolLineage(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	withProofClock(t, func() time.Time { return now })

	fixture := newRPCFixture(testTransfer())
	fixture.chainID = "0x38"
	root := fixture.pool(t)
	endpoint := root.Endpoints()[0]

	if _, err := verifiedChainPool(t.Context(), root, "bsc"); err != nil {
		t.Fatal(err)
	}
	first := fixture.callCount("eth_chainId")
	if first == 0 {
		t.Fatal("expected initial probe on root pool")
	}

	for name, derived := range map[string]*rpc.Pool{
		"snapshot":      root.Snapshot(),
		"withEndpoints": root.WithEndpoints(endpoint),
		"withChainID":   root.WithChainID(56),
	} {
		if _, err := verifiedChainPool(t.Context(), derived, "bsc"); err != nil {
			t.Fatalf("%s failed: %v", name, err)
		}
	}
	if got := fixture.callCount("eth_chainId"); got != first {
		t.Fatalf("derived pools must reuse root pool proof cache: %d -> %d calls", first, got)
	}
}

// Concurrent independent pools sharing the same endpoint URL stay isolated and
// race-free under t.Parallel().
func TestChainProofIsolationAcrossParallelPools(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"result":  "0x38",
		})
	}))
	t.Cleanup(server.Close)

	t.Run("bsc_valid", func(t *testing.T) {
		t.Parallel()
		pool := rpc.NewPoolWithHTTPClient(server.URL, server.Client())
		for range 5 {
			if _, err := verifiedChainPool(t.Context(), pool, "bsc"); err != nil {
				t.Fatalf("expected bsc verification to succeed: %v", err)
			}
		}
	})
	t.Run("ethereum_mismatch", func(t *testing.T) {
		t.Parallel()
		pool := rpc.NewPoolWithHTTPClient(server.URL, server.Client())
		for range 5 {
			if _, err := verifiedChainPool(t.Context(), pool, "ethereum"); err == nil {
				t.Fatal("expected ethereum verification to fail against BSC node")
			}
		}
	})
	t.Run("bsc_independent_pool", func(t *testing.T) {
		t.Parallel()
		pool := rpc.NewPoolWithHTTPClient(server.URL, server.Client())
		for range 5 {
			if _, err := verifiedChainPool(t.Context(), pool, "bsc"); err != nil {
				t.Fatalf("expected independent bsc pool to succeed: %v", err)
			}
		}
	})
}

// verifiedChainPool runs on every scan pass. An endpoint that already proved it
// serves the chain is not asked again for a few minutes: the answer never
// changes, and each probe counts against the provider's daily allowance.
func TestChainProofIsRememberedAndExpires(t *testing.T) {
	now := time.Date(2026, 11, 24, 3, 0, 0, 0, time.UTC)
	withProofClock(t, func() time.Time { return now })

	fixture := newRPCFixture(testTransfer())
	fixture.chainID = "0x38" // BSC
	pool := fixture.pool(t)

	if _, err := verifiedChainPool(t.Context(), pool, "bsc"); err != nil {
		t.Fatal(err)
	}
	first := fixture.callCount("eth_chainId")
	if first == 0 {
		t.Fatal("the first pass must probe the endpoint")
	}
	for i := 0; i < 5; i++ {
		now = now.Add(5 * time.Second) // five more passes
		if _, err := verifiedChainPool(t.Context(), pool, "bsc"); err != nil {
			t.Fatal(err)
		}
	}
	if got := fixture.callCount("eth_chainId"); got != first {
		t.Fatalf("a proven endpoint must not be probed again within %v: %d -> %d requests", chainProofTTL, first, got)
	}
	now = now.Add(chainProofTTL)
	if _, err := verifiedChainPool(t.Context(), pool, "bsc"); err != nil {
		t.Fatal(err)
	}
	if got := fixture.callCount("eth_chainId"); got <= first {
		t.Fatal("the proof must expire and be renewed")
	}
}

// A wrong-chain endpoint is rejected every time, enters auth-config cooldown
// (5m), and is not hammered meanwhile.
func TestWrongChainEndpointIsRejectedAndNotReprobedEveryPass(t *testing.T) {
	now := time.Date(2026, 11, 24, 3, 0, 0, 0, time.UTC)
	withProofClock(t, func() time.Time { return now })

	fixture := newRPCFixture(testTransfer())
	fixture.chainID = "0x1" // Ethereum answering for BSC
	pool := fixture.pool(t)

	if _, err := verifiedChainPool(t.Context(), pool, "bsc"); err == nil {
		t.Fatal("an endpoint serving another chain must never be accepted")
	}
	first := fixture.callCount("eth_chainId")
	now = now.Add(2 * time.Second)
	if _, err := verifiedChainPool(t.Context(), pool, "bsc"); err == nil {
		t.Fatal("still rejected from the remembered failure")
	}
	if got := fixture.callCount("eth_chainId"); got != first {
		t.Fatalf("a freshly failed endpoint must not be probed on every pass: %d -> %d", first, got)
	}
	// Still cooled down at 2 minutes; re-probed once after the 5-minute auth cooldown lapses.
	now = now.Add(5 * time.Minute)
	if _, err := verifiedChainPool(t.Context(), pool, "bsc"); err == nil {
		t.Fatal("still the wrong chain after the auth failure memory lapsed")
	}
	if got := fixture.callCount("eth_chainId"); got <= first {
		t.Fatal("after the auth failure memory lapses the endpoint is probed again")
	}
}
