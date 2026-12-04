package rpc

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func shrinkRetryDelays(t *testing.T) {
	t.Helper()
	base, maxDelay := callRetryBaseDelay, callRetryMaxDelay
	callRetryBaseDelay = time.Millisecond
	callRetryMaxDelay = 2 * time.Millisecond
	t.Cleanup(func() {
		callRetryBaseDelay = base
		callRetryMaxDelay = maxDelay
	})
}

func jsonRPCSuccess(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x1"}`))
}

// scriptedTransport fails the first failN round trips at the transport layer
// (dial errors), which is the case the scanner sees as "RPC connection failed".
type scriptedTransport struct {
	calls atomic.Int32
	failN int
	base  http.RoundTripper
}

func (t *scriptedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if int(t.calls.Add(1)) <= t.failN {
		return nil, errors.New("dial tcp: connection refused")
	}
	return t.base.RoundTrip(req)
}

func TestPoolCallRetriesTransientFailureBeforeGivingUp(t *testing.T) {
	shrinkRetryDelays(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonRPCSuccess(w)
	}))
	defer srv.Close()
	transport := &scriptedTransport{failN: 2, base: srv.Client().Transport}
	pool := NewPoolWithHTTPClient(srv.URL, &http.Client{Transport: transport})
	if _, err := pool.Call(context.Background(), "eth_blockNumber", nil); err != nil {
		t.Fatalf("expected the third attempt to succeed, got %v", err)
	}
	if got := transport.calls.Load(); got != 3 {
		t.Fatalf("expected 3 attempts, got %d", got)
	}
}

func TestPoolCallStopsAfterMaxRounds(t *testing.T) {
	shrinkRetryDelays(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	transport := &scriptedTransport{failN: 99, base: srv.Client().Transport}
	pool := NewPoolWithHTTPClient(srv.URL, &http.Client{Transport: transport})
	_, err := pool.Call(context.Background(), "eth_blockNumber", nil)
	if err == nil || !strings.Contains(err.Error(), "all rpc endpoints failed") {
		t.Fatalf("expected all-endpoints-failed error, got %v", err)
	}
	if got := transport.calls.Load(); got != maxCallRounds {
		t.Fatalf("expected %d attempts, got %d", maxCallRounds, got)
	}
}

func TestPoolCallSkipsCoolingEndpoint(t *testing.T) {
	shrinkRetryDelays(t)
	var badHits atomic.Int32
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		badHits.Add(1)
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonRPCSuccess(w)
	}))
	defer good.Close()

	pool := NewPoolWithHTTPClient(bad.URL+","+good.URL, bad.Client())
	if _, err := pool.Call(context.Background(), "eth_blockNumber", nil); err != nil {
		t.Fatalf("first call should fail over to the healthy endpoint: %v", err)
	}
	if got := badHits.Load(); got != 1 {
		t.Fatalf("expected one attempt on the failing endpoint, got %d", got)
	}
	if _, err := pool.Call(context.Background(), "eth_blockNumber", nil); err != nil {
		t.Fatalf("second call should succeed: %v", err)
	}
	if got := badHits.Load(); got != 1 {
		t.Fatalf("cooling endpoint must be skipped, hits=%d", got)
	}
}

func TestPoolCallDoesNotRetryAuthFailure(t *testing.T) {
	shrinkRetryDelays(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer srv.Close()

	pool := NewPoolWithHTTPClient(srv.URL, srv.Client())
	_, err := pool.Call(context.Background(), "eth_blockNumber", nil)
	if err == nil {
		t.Fatal("expected an error")
	}
	if CategoryOf(err) != CategoryAuthConfig {
		t.Fatalf("expected auth-config category, got %s", CategoryOf(err))
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("auth failures must not be retried, hits=%d", got)
	}
}

func TestEndpointCooldownByCategory(t *testing.T) {
	if got := endpointCooldown(&Failure{Kind: "http", HTTPStatus: 401}); got != authEndpointCooldown {
		t.Fatalf("auth cooldown = %v", got)
	}
	if got := endpointCooldown(&Failure{Kind: "http", HTTPStatus: 503}); got != transientEndpointCooldown {
		t.Fatalf("transport cooldown = %v", got)
	}
	if got := endpointCooldown(&Failure{Kind: "remote", Reason: ReasonAlreadyKnown}); got != 0 {
		t.Fatalf("request-specific rejection must not cool the node down, got %v", got)
	}
}

func TestEligibleDoesNotReleaseAllHardCoolingEndpoints(t *testing.T) {
	tracker := newEndpointHealthTracker()
	now := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return now }
	t.Cleanup(func() { nowFunc = time.Now })

	eps := []string{"https://a.example", "https://b.example", "https://c.example"}
	// a & c get 5m auth cooldown; b gets 15m quota cooldown.
	tracker.fail(eps[0], &Failure{Kind: "http", HTTPStatus: 403})
	tracker.fail(eps[1], &Failure{Kind: "http", HTTPStatus: 429, Quota: true})
	now = now.Add(time.Second) // make eps[0] strictly earliest-expiring
	tracker.fail(eps[2], &Failure{Kind: "http", HTTPStatus: 403})

	// Within the 2-minute probe window: must return empty instead of releasing all 3.
	now = now.Add(30 * time.Second)
	if got := tracker.eligible(eps); len(got) != 0 {
		t.Fatalf("expected no eligible endpoints within hard-cooldown probe window, got %v", got)
	}

	// After hardCooldownProbeInterval (2m): allow at most 1 earliest-expiring endpoint.
	now = now.Add(hardCooldownProbeInterval)
	got := tracker.eligible(eps)
	if len(got) != 1 || got[0] != eps[0] {
		t.Fatalf("expected single earliest-expiring probe [%s], got %v", eps[0], got)
	}

	// Immediately after issuing the 1 probe: must return empty again for another 2m.
	now = now.Add(time.Second)
	if got2 := tracker.eligible(eps); len(got2) != 0 {
		t.Fatalf("second probe within window must be suppressed, got %v", got2)
	}
}

func TestEligiblePrefersTransientOverHardCoolingEndpoints(t *testing.T) {
	tracker := newEndpointHealthTracker()
	now := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return now }
	t.Cleanup(func() { nowFunc = time.Now })

	eps := []string{"https://auth-dead.example", "https://blip.example"}
	tracker.fail(eps[0], &Failure{Kind: "http", HTTPStatus: 403})
	tracker.fail(eps[1], &Failure{Kind: "http", HTTPStatus: 503})

	got := tracker.eligible(eps)
	if len(got) != 1 || got[0] != eps[1] {
		t.Fatalf("expected only transient-cooling endpoint [%s], got %v", eps[1], got)
	}
}

func TestPoolHardCooldownSuppressesHTTPStormAndProbesSingleEndpointAfterInterval(t *testing.T) {
	shrinkRetryDelays(t)
	now := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return now }
	t.Cleanup(func() { nowFunc = time.Now })

	var hitsA, hitsB atomic.Int32
	var recoverA atomic.Bool
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsA.Add(1)
		if recoverA.Load() {
			jsonRPCSuccess(w)
			return
		}
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer srvA.Close()
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsB.Add(1)
		http.Error(w, "daily quota exhausted", http.StatusTooManyRequests)
	}))
	defer srvB.Close()

	pool := NewPoolWithHTTPClient(srvA.URL+","+srvB.URL, srvA.Client())

	// 1. First call tries both endpoints and places both into hard cooldown.
	_, err := pool.Call(context.Background(), "eth_blockNumber", nil)
	if err == nil {
		t.Fatal("expected initial failure")
	}
	if hitsA.Load() != 1 || hitsB.Load() != 1 {
		t.Fatalf("initial call hits = (%d, %d), want (1, 1)", hitsA.Load(), hitsB.Load())
	}

	// 2. Subsequent calls (Call, MaxBlockNumber, MaxBlockTagHeight, robustGasPrice)
	// within 2m make ZERO HTTP requests and fail closed cleanly.
	now = now.Add(10 * time.Second)
	for i := 0; i < 5; i++ {
		if _, err := pool.Call(context.Background(), "eth_blockNumber", nil); err == nil {
			t.Fatal("expected cooldown failure")
		}
	}
	if _, err := pool.MaxBlockNumber(context.Background()); err == nil {
		t.Fatal("MaxBlockNumber must fail when all endpoints are hard-cooling")
	}
	if _, _, err := pool.MaxBlockTagHeight(context.Background(), "finalized"); err == nil {
		t.Fatal("MaxBlockTagHeight must fail when all endpoints are hard-cooling")
	}
	if _, err := pool.robustGasPrice(context.Background()); err == nil {
		t.Fatal("robustGasPrice must fail when all endpoints are hard-cooling")
	}
	if hitsA.Load() != 1 || hitsB.Load() != 1 {
		t.Fatalf("hard cooldown must suppress HTTP storm; hits=(%d,%d), want (1,1)", hitsA.Load(), hitsB.Load())
	}

	// 3. After hardCooldownProbeInterval (2m), exactly 1 probe hits earliest-expiring srvA (5m vs 15m).
	now = now.Add(hardCooldownProbeInterval)
	recoverA.Store(true)
	if _, err := pool.Call(context.Background(), "eth_blockNumber", nil); err != nil {
		t.Fatalf("expected recovery probe on srvA to succeed, got %v", err)
	}
	if hitsA.Load() != 2 || hitsB.Load() != 1 {
		t.Fatalf("expected single probe on earliest-expiring srvA only; hits=(%d,%d)", hitsA.Load(), hitsB.Load())
	}
}

func TestTrackerWideHardProbeIntervalThrottlesDisjointMethodSubsets(t *testing.T) {
	tracker := newEndpointHealthTracker()
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return now }
	t.Cleanup(func() { nowFunc = time.Now })

	eps := []string{"https://a.example", "https://b.example"}
	// Both endpoints enter hard cooldown; A expires earlier than B.
	tracker.fail(eps[0], &Failure{Kind: "http", HTTPStatus: 403})
	tracker.fail(eps[1], &Failure{Kind: "http", HTTPStatus: 429, Quota: true})
	// Exclude A from serving eth_getLogs so eth_getLogs has disjoint serving subset [B].
	for i := 0; i < methodRefusalThreshold; i++ {
		now = now.Add(methodRefusalEventWindow + time.Second)
		tracker.noteMethodFailure(eps[0], "eth_getLogs", &Failure{Kind: "remote", RPCCode: -32005})
	}

	// Advance past hardCooldownProbeInterval: eth_blockNumber consumes the single probe slot on A.
	now = now.Add(hardCooldownProbeInterval)
	gotHead, _, split := tracker.candidatesForCall(eps, "eth_blockNumber", 0, false)
	if split || len(gotHead) != 1 || gotHead[0] != eps[0] {
		t.Fatalf("expected single probe on A, got candidates=%v split=%v", gotHead, split)
	}

	// Immediately afterward, eth_getLogs (serving subset [B]) must still be throttled
	// by the tracker-wide lastHardProbeAt rather than probing B right away.
	now = now.Add(time.Second)
	gotLogs, _, split := tracker.candidatesForCall(eps, "eth_getLogs", 10, true)
	if split || len(gotLogs) != 0 {
		t.Fatalf("disjoint method subset must respect tracker-wide probe interval, got candidates=%v split=%v", gotLogs, split)
	}
}

func TestCandidatesForCallChecksSpanCapabilityBeforeConsumingHardProbeSlot(t *testing.T) {
	t.Run("picks span-capable hard-cooling endpoint over narrower earliest-expiring one", func(t *testing.T) {
		tracker := newEndpointHealthTracker()
		now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
		nowFunc = func() time.Time { return now }
		t.Cleanup(func() { nowFunc = time.Now })

		eps := []string{"https://narrow.example", "https://wide.example"}
		tracker.learnSpan(eps[0], 100)
		tracker.fail(eps[0], &Failure{Kind: "http", HTTPStatus: 403})
		tracker.fail(eps[1], &Failure{Kind: "http", HTTPStatus: 429, Quota: true})

		now = now.Add(hardCooldownProbeInterval + time.Second)
		got, _, split := tracker.candidatesForCall(eps, "eth_getLogs", 500, true)
		if split || len(got) != 1 || got[0] != eps[1] {
			t.Fatalf("expected span-capable probe [%s], got candidates=%v split=%v", eps[1], got, split)
		}
	})

	t.Run("span split does not waste hard probe slot before immediate split retry", func(t *testing.T) {
		tracker := newEndpointHealthTracker()
		now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
		nowFunc = func() time.Time { return now }
		t.Cleanup(func() { nowFunc = time.Now })

		eps := []string{"https://a.example", "https://b.example"}
		tracker.learnSpan(eps[0], 100)
		tracker.learnSpan(eps[1], 100)
		tracker.fail(eps[0], &Failure{Kind: "http", HTTPStatus: 403})
		now = now.Add(time.Second)
		tracker.fail(eps[1], &Failure{Kind: "http", HTTPStatus: 403})

		// Advance past probe interval and ask for span 500 -> must request split without consuming probe slot.
		now = now.Add(hardCooldownProbeInterval)
		got, widest, split := tracker.candidatesForCall(eps, "eth_getLogs", 500, true)
		if !split || widest != 100 || len(got) != 0 {
			t.Fatalf("expected splitRequired=true widest=100, got candidates=%v widest=%d split=%v", got, widest, split)
		}

		// Immediate retry at span 100 must still get the recovery probe slot on earliest-expiring A.
		gotRetry, _, splitRetry := tracker.candidatesForCall(eps, "eth_getLogs", 100, true)
		if splitRetry || len(gotRetry) != 1 || gotRetry[0] != eps[0] {
			t.Fatalf("expected immediate split retry to still get probe [%s], got candidates=%v split=%v", eps[0], gotRetry, splitRetry)
		}
	})
}
