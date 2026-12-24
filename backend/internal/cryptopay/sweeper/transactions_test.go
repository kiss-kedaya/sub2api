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
