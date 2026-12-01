package rpc

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestEndpointTrafficTracksMethodCountsWithoutChangingJSONContract(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	et := newEndpointTraffic("rpc.example", 40, func() time.Time { return now }, nil)

	et.sentMethod(false, "eth_blockNumber")
	et.sentMethod(false, "eth_blockNumber")
	et.sentMethod(false, "eth_getLogs")
	et.sentMethod(true, "eth_getBlockByNumber")
	// Exercise label-cardinality cap (> trafficMaxMethodLabels distinct names).
	for i := 0; i < trafficMaxMethodLabels+5; i++ {
		et.sentMethod(false, fmt.Sprintf("custom_method_%d", i))
	}

	snap := et.snapshot()
	if snap.Methods["eth_blockNumber"] != 2 || snap.Methods["eth_getLogs"] != 1 || snap.Methods["eth_getBlockByNumber"] != 1 {
		t.Fatalf("unexpected method counts: %+v", snap.Methods)
	}
	if len(snap.Methods) > trafficMaxMethodLabels {
		t.Fatalf("method label count %d exceeded cap %d", len(snap.Methods), trafficMaxMethodLabels)
	}
	// JSON serialization MUST omit Methods to preserve the numeric-only admin status contract.
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	for k, v := range decoded {
		if strings.EqualFold(k, "methods") {
			t.Fatalf("EndpointTraffic JSON must not expose %q field: %s", k, string(raw))
		}
		if _, isNum := v.(float64); !isNum {
			t.Fatalf("EndpointTraffic JSON field %q must be numeric, got %T: %s", k, v, string(raw))
		}
	}
}

func TestBlockNumberEndpointAndCachedEndpointHeadTTL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "eth_blockNumber":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x1f4"}`)) // 500
		case "eth_getLogs":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":[]}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)

	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	prevNow := nowFunc
	nowFunc = func() time.Time { return now }
	t.Cleanup(func() { nowFunc = prevNow })
	pool := NewPoolWithHTTPClient(srv.URL, srv.Client())

	head, ep, err := pool.BlockNumberEndpoint(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if head != 500 || ep != srv.URL {
		t.Fatalf("BlockNumberEndpoint = (%d, %q), want (500, %q)", head, ep, srv.URL)
	}

	// Fresh cached head is returned immediately.
	if cached, ok := pool.CachedEndpointHead(ep, 5*time.Second); !ok || cached != 500 {
		t.Fatalf("CachedEndpointHead fresh = (%d, %v), want (500, true)", cached, ok)
	}

	// A subsequent non-head call (succeed) must NOT erase the remembered head.
	if _, _, err := pool.CallEndpoint(t.Context(), "eth_getLogs", []any{map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if cached, ok := pool.CachedEndpointHead(ep, 5*time.Second); !ok || cached != 500 {
		t.Fatalf("CachedEndpointHead lost after succeed(): (%d, %v)", cached, ok)
	}

	// Advancing past maxAge expires the fresh window while keeping the longer historical window valid.
	now = now.Add(10 * time.Second)
	if _, ok := pool.CachedEndpointHead(ep, 5*time.Second); ok {
		t.Fatal("CachedEndpointHead(5s) did not expire at +10s")
	}
	if cached, ok := pool.CachedEndpointHead(ep, 60*time.Second); !ok || cached != 500 {
		t.Fatalf("CachedEndpointHead(60s) = (%d, %v), want (500, true)", cached, ok)
	}

	// Past retention TTL (endpointHeadRetainTTL), cached head expires even for 60s callers.
	now = now.Add(endpointHeadRetainTTL + time.Second)
	if _, ok := pool.CachedEndpointHead(ep, 2*endpointHeadRetainTTL); ok {
		t.Fatal("CachedEndpointHead did not expire after endpointHeadRetainTTL")
	}

	// Pool snapshot shares the same health tracker & cached head.
	now = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	if _, _, err := pool.BlockNumberEndpoint(t.Context()); err != nil {
		t.Fatal(err)
	}
	snap := pool.Snapshot()
	if cached, ok := snap.CachedEndpointHead(ep, 5*time.Second); !ok || cached != 500 {
		t.Fatalf("Snapshot CachedEndpointHead = (%d, %v), want (500, true)", cached, ok)
	}
}
