package sweeper

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
)

// Every tried endpoint counts toward maxObservationAttempts, including one
// that errored: an all-failing peer set must not be scanned end to end.
func TestReadReceiptBoundsPeersWhenTheyError(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":null}`))
	}))
	t.Cleanup(primary.Close)
	var peerHits atomic.Int64
	urls := []string{primary.URL}
	for i := 0; i < 4; i++ {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			peerHits.Add(1)
			http.Error(w, "boom", http.StatusServiceUnavailable)
		}))
		t.Cleanup(srv.Close)
		urls = append(urls, srv.URL)
	}
	pool := rpc.NewPoolWithHTTPClient(strings.Join(urls, ","), primary.Client())
	pool.SeedEndpointLatency(primary.URL, time.Millisecond)
	for _, u := range urls[1:] {
		pool.SeedEndpointLatency(u, time.Second)
	}
	if _, _, _, err := readReceipt(context.Background(), pool, "bsc", "0xabc"); err == nil {
		t.Fatal("expected an error when every peer fails")
	}
	if got := peerHits.Load(); got > maxObservationAttempts-1 {
		t.Fatalf("readReceipt queried %d erroring peers, want at most %d", got, maxObservationAttempts-1)
	}
}

// Same bound applies to canonicalBlock when the peer set fails.
func TestCanonicalBlockBoundsPeersWhenTheyError(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"hash":"0xbbbb"}}`))
	}))
	t.Cleanup(primary.Close)
	var peerHits atomic.Int64
	urls := []string{primary.URL}
	for i := 0; i < 4; i++ {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			peerHits.Add(1)
			http.Error(w, "boom", http.StatusServiceUnavailable)
		}))
		t.Cleanup(srv.Close)
		urls = append(urls, srv.URL)
	}
	pool := rpc.NewPoolWithHTTPClient(strings.Join(urls, ","), primary.Client())
	pool.SeedEndpointLatency(primary.URL, time.Millisecond)
	for _, u := range urls[1:] {
		pool.SeedEndpointLatency(u, time.Second)
	}
	receipt := receiptFields{BlockNumber: "0x1", BlockHash: testBlockHash}
	if _, err := canonicalBlock(context.Background(), pool, "bsc", "0xtest", receipt, 1); err == nil {
		t.Fatal("expected an error when every peer fails")
	}
	if got := peerHits.Load(); got > maxObservationAttempts-1 {
		t.Fatalf("canonicalBlock queried %d erroring peers, want at most %d", got, maxObservationAttempts-1)
	}
}

// A bounded fallback window must not starve a healthy peer sitting behind
// peers that fail without cooldown (e.g. JSON-RPC -32601 method not found):
// the window rotates across observations so a later poll reaches it.
func TestReadReceiptRotatesWindowPastNonCoolingRefusingPeers(t *testing.T) {
	nullSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":null}`))
	}))
	t.Cleanup(nullSrv.Close)
	reject := func() *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"method not found"}}`))
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"transactionHash":"0xabc","status":"0x1","blockNumber":"0x10","blockHash":"0x` + strings.Repeat("a", 64) + `"}}`))
	}))
	t.Cleanup(healthy.Close)
	urls := []string{nullSrv.URL, reject().URL, reject().URL, healthy.URL}
	pool := rpc.NewPoolWithHTTPClient(strings.Join(urls, ","), nullSrv.Client())
	for i, u := range urls {
		pool.SeedEndpointLatency(u, time.Duration(i+1)*time.Millisecond)
	}
	reached := false
	for attempt := 0; attempt < 4; attempt++ {
		if _, found, _, err := readReceipt(context.Background(), pool, "bsc", "0xabc"); err == nil && found {
			reached = true
			break
		}
	}
	if !reached {
		t.Fatal("healthy fallback behind non-cooling refusing peers was never reached across rotated observations")
	}
}
