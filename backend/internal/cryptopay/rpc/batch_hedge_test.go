package rpc

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func shrinkHedgeDelay(t *testing.T, d time.Duration) {
	t.Helper()
	prev := hedgedRaceDelay
	hedgedRaceDelay = d
	t.Cleanup(func() { hedgedRaceDelay = prev })
}

func TestCallBatchSingleHTTPAndOutOfOrderIDMatching(t *testing.T) {
	var httpCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpCalls.Add(1)
		var reqs []rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&reqs); err != nil {
			t.Errorf("expected JSON-RPC batch array, got decode error: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(reqs) != 3 {
			t.Errorf("batch len = %d, want 3", len(reqs))
		}
		// Reply out of order to prove ID matching is strict.
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"jsonrpc": "2.0", "id": reqs[2].ID, "result": "0x30"},
			{"jsonrpc": "2.0", "id": reqs[0].ID, "result": "0x10"},
			{"jsonrpc": "2.0", "id": reqs[1].ID, "result": "0x20"},
		})
	}))
	t.Cleanup(srv.Close)

	pool := NewPoolWithHTTPClient(srv.URL, srv.Client())
	res, err := pool.CallBatch(t.Context(), []BatchRequest{
		{Method: "eth_blockNumber"},
		{Method: "eth_chainId"},
		{Method: "eth_gasPrice"},
	})
	if err != nil {
		t.Fatalf("CallBatch failed: %v", err)
	}
	if got := httpCalls.Load(); got != 1 {
		t.Fatalf("HTTP calls = %d, want 1", got)
	}
	want := []string{`"0x10"`, `"0x20"`, `"0x30"`}
	for i, w := range want {
		if res[i].Error != nil || string(res[i].Result) != w {
			t.Fatalf("item %d = (%s, %v), want (%s, nil)", i, string(res[i].Result), res[i].Error, w)
		}
	}
}

func TestCallBatchTransparentFallbackWhenNodeRejectsBatch(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply func(w http.ResponseWriter)
	}{
		{
			name:  "http 400",
			reply: func(w http.ResponseWriter) { http.Error(w, "batch not supported", http.StatusBadRequest) },
		},
		{
			name: "single object -32600",
			reply: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32600,"message":"batch disabled"}}`))
			},
		},
		{
			name: "duplicate response ID",
			reply: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`[{"jsonrpc":"2.0","id":1,"result":"0x1"},{"jsonrpc":"2.0","id":1,"result":"0x2"}]`))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var batchAttempts, singleCalls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var raw json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if len(raw) > 0 && raw[0] == '[' {
					batchAttempts.Add(1)
					tc.reply(w)
					return
				}
				singleCalls.Add(1)
				var req rpcRequest
				_ = json.Unmarshal(raw, &req)
				w.Header().Set("Content-Type", "application/json")
				switch req.Method {
				case "eth_blockNumber":
					_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x99"}`))
				case "eth_chainId":
					_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x38"}`))
				default:
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			t.Cleanup(srv.Close)

			pool := NewPoolWithHTTPClient(srv.URL, srv.Client())
			for round := 0; round < 2; round++ {
				res, err := pool.CallBatch(t.Context(), []BatchRequest{
					{Method: "eth_blockNumber"},
					{Method: "eth_chainId"},
				})
				if err != nil {
					t.Fatalf("round %d fallback failed: %v", round, err)
				}
				if len(res) != 2 || string(res[0].Result) != `"0x99"` || string(res[1].Result) != `"0x38"` {
					t.Fatalf("round %d unexpected results: %+v", round, res)
				}
			}
			// Endpoint must be remembered as batch-unsupported after the first probe,
			// without being cooled down for single calls.
			if got := batchAttempts.Load(); got != 1 {
				t.Fatalf("batchAttempts = %d, want 1 (must remember batch unsupported)", got)
			}
			if got := singleCalls.Load(); got != 4 {
				t.Fatalf("singleCalls = %d, want 4", got)
			}
		})
	}
}

func TestCallBatchNonReadOnlyFallsBackWithoutBatching(t *testing.T) {
	var sawBatch atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&raw)
		if len(raw) > 0 && raw[0] == '[' {
			sawBatch.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0xabc"}`))
	}))
	t.Cleanup(srv.Close)

	pool := NewPoolWithHTTPClient(srv.URL, srv.Client())
	res, err := pool.CallBatch(t.Context(), []BatchRequest{
		{Method: "eth_blockNumber"},
		{Method: "eth_sendRawTransaction", Params: []any{"0x01"}},
	})
	if err != nil || len(res) != 2 {
		t.Fatalf("CallBatch non-read-only failed: res=%+v err=%v", res, err)
	}
	if sawBatch.Load() != 0 {
		t.Fatal("non-read-only method must never be sent in a JSON-RPC batch")
	}
}

func TestHedgedRacingEscapesSlowBlackholeAndPromotesFastEndpoint(t *testing.T) {
	shrinkHedgeDelay(t, 40*time.Millisecond)
	var slowCanceled atomic.Bool
	var slowHits, fastHits atomic.Int32
	releaseSlow := make(chan struct{})

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rpcRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		slowHits.Add(1)
		select {
		case <-r.Context().Done():
			slowCanceled.Store(true)
		case <-releaseSlow:
		case <-time.After(5 * time.Second):
		}
	}))
	t.Cleanup(slow.Close)
	t.Cleanup(func() { close(releaseSlow) })

	fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fastHits.Add(1)
		jsonRPCSuccess(w)
	}))
	t.Cleanup(fast.Close)

	pool := NewPoolWithHTTPClient(slow.URL+","+fast.URL, fast.Client())
	start := time.Now()
	res, ep, err := pool.CallEndpoint(t.Context(), "eth_blockNumber", nil)
	elapsed := time.Since(start)
	if err != nil || ep != fast.URL || string(res) != `"0x1"` {
		t.Fatalf("hedged call failed: ep=%q res=%s err=%v", ep, string(res), err)
	}
	if elapsed > time.Second {
		t.Fatalf("hedged call took %v, expected ~40ms escape from blackhole", elapsed)
	}
	// Wait briefly for the canceled primary handler to observe context cancellation.
	deadline := time.Now().Add(time.Second)
	for !slowCanceled.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !slowCanceled.Load() {
		t.Fatal("winning hedge did not cancel slow primary request context")
	}

	// Subsequent calls must prefer fast directly via EWMA ordering without hitting slow!
	slowBefore := slowHits.Load()
	for i := 0; i < 5; i++ {
		if _, ep, err := pool.CallEndpoint(t.Context(), "eth_blockNumber", nil); err != nil || ep != fast.URL {
			t.Fatalf("call %d went to %q (err=%v), want fast %q", i, ep, err, fast.URL)
		}
	}
	if slowHits.Load() != slowBefore {
		t.Fatalf("EWMA ordering did not demote slow endpoint: extra slow hits=%d", slowHits.Load()-slowBefore)
	}
}

func TestHedgedRacingNeverHedgesWriteMethod(t *testing.T) {
	shrinkHedgeDelay(t, 20*time.Millisecond)
	var firstHits, secondHits atomic.Int32
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		firstHits.Add(1)
		time.Sleep(60 * time.Millisecond)
		jsonRPCSuccess(w)
	}))
	t.Cleanup(first.Close)
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		secondHits.Add(1)
		jsonRPCSuccess(w)
	}))
	t.Cleanup(second.Close)

	pool := NewPoolWithHTTPClient(first.URL+","+second.URL, first.Client())
	if _, err := pool.Call(t.Context(), "eth_sendRawTransaction", []any{"0xdead"}); err != nil {
		t.Fatalf("write call failed: %v", err)
	}
	if firstHits.Load() != 1 || secondHits.Load() != 0 {
		t.Fatalf("write method was hedged: first=%d second=%d", firstHits.Load(), secondHits.Load())
	}
}

func TestHedgedRacingDoesNotTriggerWhenPrimaryIsFast(t *testing.T) {
	shrinkHedgeDelay(t, 150*time.Millisecond)
	var firstHits, secondHits atomic.Int32
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		firstHits.Add(1)
		jsonRPCSuccess(w)
	}))
	t.Cleanup(first.Close)
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		secondHits.Add(1)
		jsonRPCSuccess(w)
	}))
	t.Cleanup(second.Close)

	pool := NewPoolWithHTTPClient(first.URL+","+second.URL, first.Client())
	if _, ep, err := pool.CallEndpoint(t.Context(), "eth_blockNumber", nil); err != nil || ep != first.URL {
		t.Fatalf("fast primary failed: ep=%q err=%v", ep, err)
	}
	if firstHits.Load() != 1 || secondHits.Load() != 0 {
		t.Fatalf("fast primary should not trigger hedge: first=%d second=%d", firstHits.Load(), secondHits.Load())
	}
}

func TestMaxBlockNumberAndTagHeightUsePrimaryOnlyAndFailoverOnError(t *testing.T) {
	var hits1, hits2, hits3 atomic.Int32
	var fail1 atomic.Bool
	mkNode := func(head, tagNum string, hits *atomic.Int32, fail *atomic.Bool) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			if fail != nil && fail.Load() {
				http.Error(w, "boom", http.StatusInternalServerError)
				return
			}
			var req rpcRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			if req.Method == "eth_blockNumber" {
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": head})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"number": tagNum}})
		}))
		t.Cleanup(srv.Close)
		return srv
	}

	s1 := mkNode("0x10", "0xa", &hits1, &fail1)
	s2 := mkNode("0x20", "0x18", &hits2, nil)
	s3 := mkNode("0x30", "0x25", &hits3, nil)
	pool := NewPoolWithHTTPClient(s1.URL+","+s2.URL+","+s3.URL, s1.Client())

	// Steady state: queries ONLY primary (1 RPC call, NOT 3!).
	head, err := pool.MaxBlockNumber(t.Context())
	if err != nil || head != 0x10 {
		t.Fatalf("MaxBlockNumber = (%d, %v), want (0x10, nil)", head, err)
	}
	if hits1.Load() != 1 || hits2.Load() != 0 || hits3.Load() != 0 {
		t.Fatalf("MaxBlockNumber fanned out to backups: hits=(%d,%d,%d), want (1,0,0)", hits1.Load(), hits2.Load(), hits3.Load())
	}

	tagH, ok, err := pool.MaxBlockTagHeight(t.Context(), "safe")
	if err != nil || !ok || tagH != 0xa {
		t.Fatalf("MaxBlockTagHeight = (%d, %t, %v), want (0xa, true, nil)", tagH, ok, err)
	}
	if hits1.Load() != 2 || hits2.Load() != 0 || hits3.Load() != 0 {
		t.Fatalf("MaxBlockTagHeight fanned out to backups: hits=(%d,%d,%d), want (2,0,0)", hits1.Load(), hits2.Load(), hits3.Load())
	}

	// Primary fails -> seamlessly fails over to s2 (without touching s3!).
	fail1.Store(true)
	head, err = pool.MaxBlockNumber(t.Context())
	if err != nil || head != 0x20 {
		t.Fatalf("failover MaxBlockNumber = (%d, %v), want (0x20, nil)", head, err)
	}
	tagH, ok, err = pool.MaxBlockTagHeight(t.Context(), "safe")
	if err != nil || !ok || tagH != 0x18 {
		t.Fatalf("failover MaxBlockTagHeight = (%d, %t, %v), want (0x18, true, nil)", tagH, ok, err)
	}
	if hits3.Load() != 0 {
		t.Fatalf("unused backup s3 should not be queried when s2 succeeds: hits3=%d", hits3.Load())
	}
}

func TestAIMDFloorAndIdleRecoveryPreventSelfThrottleLockout(t *testing.T) {
	if rateFloor < 2.0 {
		t.Fatalf("rateFloor = %v, want >= 2.0 to avoid local 429 deadlock under 2s budgets", rateFloor)
	}
	clock := newFakeClock()
	e := newTestEndpoint(clock, defaultRatePerSec)
	for i := 0; i < 20; i++ {
		clock.Advance(time.Second)
		e.rateLimited(clock.Now(), clock.Now(), 0)
	}
	e.mu.Lock()
	floored := e.rate
	e.mu.Unlock()
	if floored != rateFloor {
		t.Fatalf("rate = %v, want %v", floored, rateFloor)
	}
	// Even at rateFloor, a single call fits inside half of a 2s reconcile budget (1s).
	if wait, ok := e.reserve(clock.Now(), time.Second); !ok || wait > time.Second {
		t.Fatalf("rateFloor endpoint cannot be probed within 1s: wait=%v ok=%v", wait, ok)
	}
	// After an extended quiet stretch (> idleRateRecoveryDelay) without any calls,
	// idle recovery lifts the rate back above rateFloor instead of pinning it forever.
	clock.Advance(idleRateRecoveryDelay + 20*time.Second)
	_, _ = e.reserve(clock.Now(), time.Second)
	e.mu.Lock()
	recovered := e.rate
	e.mu.Unlock()
	if recovered <= rateFloor {
		t.Fatalf("idle recovery did not lift rate above floor: %v <= %v", recovered, rateFloor)
	}
}

func TestThrottleWaitBoundedSkipsBusyEndpoint(t *testing.T) {
	throttle := NewEndpointThrottle(200 * time.Millisecond)
	if err := throttle.WaitBounded(t.Context(), 50*time.Millisecond); err != nil {
		t.Fatalf("first slot should proceed immediately: %v", err)
	}
	// Second slot would wait ~200ms > 50ms bound: must return errLocalRateLimit immediately.
	start := time.Now()
	err := throttle.WaitBounded(t.Context(), 50*time.Millisecond)
	if !errors.Is(err, errLocalRateLimit) {
		t.Fatalf("WaitBounded = %v, want errLocalRateLimit", err)
	}
	if time.Since(start) > 50*time.Millisecond {
		t.Fatalf("WaitBounded slept instead of skipping immediately: %v", time.Since(start))
	}
}

func TestCallBatchRejectsPrivateIPsViaSafeDial(t *testing.T) {
	pool := NewPool("http://127.0.0.1:8545")
	_, err := pool.CallBatch(t.Context(), []BatchRequest{
		{Method: "eth_blockNumber"},
		{Method: "eth_chainId"},
	})
	if err == nil {
		t.Fatal("CallBatch must reject loopback/private IP via publicRPCNetwork safe dial")
	}
}

// Regression test for [C5]: HTTP 200 fast-error JSON-RPC batch responses must
// cool down the bad node instead of rewarding it with succeed/recordLatency.
func TestCallBatchDoesNotPromoteFastErrorNodeAndFailsOver(t *testing.T) {
	var badCalls, goodCalls atomic.Int64
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		badCalls.Add(1)
		body, _ := io.ReadAll(r.Body)
		var batch []rpcRequest
		_ = json.Unmarshal(body, &batch)
		resp := make([]map[string]any, len(batch))
		for i, req := range batch {
			resp[i] = map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"error": map[string]any{"code": -32603, "message": "internal server error"},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(bad.Close)

	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		goodCalls.Add(1)
		time.Sleep(15 * time.Millisecond)
		body, _ := io.ReadAll(r.Body)
		var batch []rpcRequest
		_ = json.Unmarshal(body, &batch)
		resp := make([]map[string]any, len(batch))
		for i, req := range batch {
			resp[i] = map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": "0x64"}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(good.Close)

	pool := NewPoolWithHTTPClient(bad.URL+","+good.URL, bad.Client())
	reqs := []BatchRequest{
		{Method: "eth_blockNumber"},
		{Method: "eth_chainId"},
	}
	resps, err := pool.CallBatch(t.Context(), reqs)
	if err != nil {
		t.Fatalf("CallBatch failed to failover from bad fast-error node: %v", err)
	}
	if len(resps) != 2 || resps[0].Error != nil || resps[1].Error != nil {
		t.Fatalf("unexpected failover batch responses: %+v", resps)
	}
	if badCalls.Load() != 1 || goodCalls.Load() != 1 {
		t.Fatalf("expected 1 bad + 1 good call, got bad=%d good=%d", badCalls.Load(), goodCalls.Load())
	}
	// Bad node must have NO recorded fast EWMA latency and MUST be cooling down.
	health := pool.healthTracker()
	health.mu.Lock()
	badState := health.states[bad.URL]
	hasLatency := badState != nil && !badState.latencyAt.IsZero()
	cooling := badState != nil && nowFunc().Before(badState.until)
	health.mu.Unlock()
	if hasLatency {
		t.Fatal("fast-error batch node must never have EWMA latency recorded")
	}
	if !cooling {
		t.Fatal("fast-error batch node was not cooled down")
	}
	// Next CallBatch must go straight to good without hitting bad again.
	if _, err := pool.CallBatch(t.Context(), reqs); err != nil {
		t.Fatalf("second CallBatch failed: %v", err)
	}
	if badCalls.Load() != 1 || goodCalls.Load() != 2 {
		t.Fatalf("second CallBatch hit cooled bad node: bad=%d good=%d", badCalls.Load(), goodCalls.Load())
	}
}

// Regression test for [M5]: eth_getLogs uses a higher hedge delay than fast
// point lookups so normal log latency does not double-spend RPC quota.
func TestHedgedRacingUsesHigherThresholdForGetLogs(t *testing.T) {
	prevFast := hedgedRaceDelay
	prevLogs := hedgedGetLogsRaceDelay
	hedgedRaceDelay = 25 * time.Millisecond
	hedgedGetLogsRaceDelay = 200 * time.Millisecond
	t.Cleanup(func() {
		hedgedRaceDelay = prevFast
		hedgedGetLogsRaceDelay = prevLogs
	})

	var primaryCalls, secondaryCalls atomic.Int64
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryCalls.Add(1)
		_, _ = io.ReadAll(r.Body)
		time.Sleep(60 * time.Millisecond) // slower than 25ms fast hedge, faster than 200ms getLogs hedge
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":[]}`))
	}))
	t.Cleanup(primary.Close)

	secondary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondaryCalls.Add(1)
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":[]}`))
	}))
	t.Cleanup(secondary.Close)

	pool := NewPoolWithHTTPClient(primary.URL+","+secondary.URL, primary.Client())
	if _, err := pool.Call(t.Context(), "eth_getLogs", []any{map[string]any{"fromBlock": "0x1", "toBlock": "0x2"}}); err != nil {
		t.Fatalf("eth_getLogs call failed: %v", err)
	}
	if primaryCalls.Load() != 1 || secondaryCalls.Load() != 0 {
		t.Fatalf("eth_getLogs should not double-fire within higher hedge threshold: primary=%d secondary=%d",
			primaryCalls.Load(), secondaryCalls.Load())
	}
}
