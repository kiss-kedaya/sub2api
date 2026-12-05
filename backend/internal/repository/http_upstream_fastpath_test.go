package repository

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"weak"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestBuildUpstreamTransports_BufferSizesAndTLSHandshakeTimeout(t *testing.T) {
	settings := defaultPoolSettings(nil)

	tr, err := buildUpstreamTransport(settings, nil, upstreamProtocolModeDefault)
	require.NoError(t, err)
	require.Equal(t, 32*1024, tr.ReadBufferSize)
	require.Equal(t, 32*1024, tr.WriteBufferSize)
	require.Equal(t, defaultUpstreamTLSHandshakeTimeout, tr.TLSHandshakeTimeout)

	tlsTr, err := buildUpstreamTransportWithTLSFingerprint(settings, nil, &tlsfingerprint.Profile{Name: "chrome_120"})
	require.NoError(t, err)
	require.Equal(t, 32*1024, tlsTr.ReadBufferSize)
	require.Equal(t, 32*1024, tlsTr.WriteBufferSize)
	require.Equal(t, defaultUpstreamTLSHandshakeTimeout, tlsTr.TLSHandshakeTimeout)
}

func TestBuildUpstreamTransportWithTLSFingerprint_EnforcesHandshakeTimeout(t *testing.T) {
	// Blackhole TCP listener: accepts connections and stalls forever during TLS handshake.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()

	var acceptedConns sync.Mutex
	var openConns []net.Conn
	defer func() {
		acceptedConns.Lock()
		for _, c := range openConns {
			_ = c.Close()
		}
		acceptedConns.Unlock()
	}()
	go func() {
		for {
			c, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			acceptedConns.Lock()
			openConns = append(openConns, c)
			acceptedConns.Unlock()
		}
	}()

	settings := defaultPoolSettings(nil)
	profile := &tlsfingerprint.Profile{Name: "chrome_120"}
	const shortTimeout = 150 * time.Millisecond

	t.Run("direct DialTLSContext times out on stalled TLS peer", func(t *testing.T) {
		tr, err := buildUpstreamTransportWithTLSFingerprintTimeout(settings, nil, profile, shortTimeout)
		require.NoError(t, err)
		require.NotNil(t, tr.DialTLSContext)

		start := time.Now()
		conn, dialErr := tr.DialTLSContext(context.Background(), "tcp", ln.Addr().String())
		elapsed := time.Since(start)
		if conn != nil {
			_ = conn.Close()
		}
		require.Error(t, dialErr)
		require.Less(t, elapsed, 2*time.Second, "stalled TLS handshake should abort near TLSHandshakeTimeout")
	})

	t.Run("http proxy DialTLSContext times out on stalled TLS peer", func(t *testing.T) {
		// Minimal CONNECT tunnel that forwards to the blackhole TLS listener.
		proxyLn, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		defer func() { _ = proxyLn.Close() }()
		go func() {
			for {
				pc, acceptErr := proxyLn.Accept()
				if acceptErr != nil {
					return
				}
				acceptedConns.Lock()
				openConns = append(openConns, pc)
				acceptedConns.Unlock()
				go func(c net.Conn) {
					buf := make([]byte, 1024)
					_, _ = c.Read(buf)
					_, _ = io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
					// Keep tunnel open without speaking TLS.
				}(pc)
			}
		}()

		proxyURL, err := url.Parse("http://" + proxyLn.Addr().String())
		require.NoError(t, err)
		tr, err := buildUpstreamTransportWithTLSFingerprintTimeout(settings, proxyURL, profile, shortTimeout)
		require.NoError(t, err)
		require.NotNil(t, tr.DialTLSContext)

		start := time.Now()
		conn, dialErr := tr.DialTLSContext(context.Background(), "tcp", "example.com:443")
		elapsed := time.Since(start)
		if conn != nil {
			_ = conn.Close()
		}
		require.Error(t, dialErr)
		require.Less(t, elapsed, 2*time.Second, "proxied stalled TLS handshake should abort near TLSHandshakeTimeout")
	})

	t.Run("wrapDialTLSWithHandshakeTimeout releases timeout after dial returns", func(t *testing.T) {
		clientConn, serverConn := net.Pipe()
		defer func() { _ = clientConn.Close() }()
		defer func() { _ = serverConn.Close() }()

		wrapped := wrapDialTLSWithHandshakeTimeout(func(ctx context.Context, _, _ string) (net.Conn, error) {
			_, hasDeadline := ctx.Deadline()
			require.True(t, hasDeadline, "handshake context must carry timeout deadline")
			return clientConn, nil
		}, 40*time.Millisecond)

		gotConn, err := wrapped(context.Background(), "tcp", "example.com:443")
		require.NoError(t, err)
		// Wait past the handshake timeout and verify the returned conn still streams freely.
		time.Sleep(70 * time.Millisecond)
		go func() { _, _ = io.WriteString(serverConn, "stream-chunk") }()
		buf := make([]byte, 32)
		n, readErr := gotConn.Read(buf)
		require.NoError(t, readErr)
		require.Equal(t, "stream-chunk", string(buf[:n]))
	})
}

type lockCheckingRoundTripper struct {
	mu           *sync.RWMutex
	closeCalls   atomic.Int32
	unlockedSeen atomic.Bool
}

func (rt *lockCheckingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}, nil
}

func (rt *lockCheckingRoundTripper) CloseIdleConnections() {
	rt.closeCalls.Add(1)
	if rt.mu.TryLock() {
		rt.unlockedSeen.Store(true)
		rt.mu.Unlock()
	}
}

func TestHTTPUpstreamEviction_ClosesIdleConnectionsOutsideGlobalLock(t *testing.T) {
	svc, ok := NewHTTPUpstream(&config.Config{
		Gateway: config.GatewayConfig{
			ConnectionPoolIsolation: config.ConnectionPoolIsolationAccount,
			MaxUpstreamClients:      2,
			ClientIdleTTLSeconds:    1,
		},
	}).(*httpUpstreamService)
	require.True(t, ok)

	rt := &lockCheckingRoundTripper{mu: &svc.mu}
	stale := &upstreamClientEntry{
		client:   &http.Client{Transport: rt},
		proxyKey: directProxyKey,
		poolKey:  "stale",
	}
	atomic.StoreInt64(&stale.lastUsed, time.Now().Add(-10*time.Second).UnixNano())

	svc.mu.Lock()
	svc.clients["stale-key"] = stale
	svc.mu.Unlock()

	entry, err := svc.acquireClient("", 1, 1)
	require.NoError(t, err)
	require.NotNil(t, entry)
	atomic.AddInt64(&entry.inFlight, -1)

	require.Equal(t, int32(1), rt.closeCalls.Load(), "evicted client must have CloseIdleConnections called")
	require.True(t, rt.unlockedSeen.Load(), "CloseIdleConnections must run outside s.mu.Lock()")
}

type fastpathRoundTripFunc func(*http.Request) (*http.Response, error)

func (f fastpathRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestHTTPUpstreamDo_WrapsGrokFallbackTransportOnlyForGrokCLIHost(t *testing.T) {
	nonGrokReq := httptest.NewRequest(http.MethodPost, "https://api.openai.com/v1/responses", nil)
	require.False(t, isGrokCLIProxyRequest(nonGrokReq))

	grokReq := httptest.NewRequest(http.MethodPost, "https://"+grokCLIProxyHost+"/v1/responses", nil)
	require.True(t, isGrokCLIProxyRequest(grokReq))

	baseClient := &http.Client{Transport: fastpathRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}, nil
	})}
	svc, ok := NewHTTPUpstream(nil).(*httpUpstreamService)
	require.True(t, ok)

	// Non-Grok request must keep baseClient directly without allocating a fallback wrapper.
	gotNonGrok := svc.httpClientForUpstreamRequest(baseClient, nonGrokReq)
	require.Same(t, baseClient, gotNonGrok)

	// Grok CLI host request gets wrapped directly by httpClientForUpstreamRequest (used by Do & DoWithTLS).
	gotGrok := svc.httpClientForUpstreamRequest(baseClient, grokReq)
	require.NotSame(t, baseClient, gotGrok)
	_, isFallback := gotGrok.Transport.(*grokAccessDeniedFallbackTransport)
	require.True(t, isFallback)

	// Combining redirect-disable context with Grok host applies both in one clone.
	grokNoRedirectReq := grokReq.WithContext(service.WithHTTPUpstreamRedirectsDisabled(grokReq.Context()))
	gotGrokNoRedirect := svc.httpClientForUpstreamRequest(baseClient, grokNoRedirectReq)
	require.NotNil(t, gotGrokNoRedirect.CheckRedirect)
	require.ErrorIs(t, gotGrokNoRedirect.CheckRedirect(grokNoRedirectReq, nil), http.ErrUseLastResponse)
	_, isFallback = gotGrokNoRedirect.Transport.(*grokAccessDeniedFallbackTransport)
	require.True(t, isFallback)
}

func TestDecompressResponseBody_PooledDecodersReuseRecoverAndRelease(t *testing.T) {
	payloadA := []byte(strings.Repeat(`{"chunk":"alpha-1234567890"}`, 128))
	payloadB := []byte(strings.Repeat(`{"chunk":"beta-abcdefghij"}`, 128))

	encodings := []struct {
		name     string
		encoding string
		compress func(*testing.T, []byte) []byte
	}{
		{"gzip", "gzip", compressGzip},
		{"br", "br", compressBrotli},
		{"deflate", "deflate", compressDeflate},
		{"zstd", "zstd", compressZstd},
	}

	for _, enc := range encodings {
		t.Run(enc.name, func(t *testing.T) {
			compA := enc.compress(t, payloadA)
			compB := enc.compress(t, payloadB)

			// Run concurrent decompressions + corrupt payload recovery to verify pool safety.
			var wg sync.WaitGroup
			for g := 0; g < 8; g++ {
				wg.Add(1)
				go func(id int) {
					defer wg.Done()
					for i := 0; i < 20; i++ {
						want := payloadA
						packed := compA
						if (id+i)%2 == 1 {
							want = payloadB
							packed = compB
						}
						resp := newEncodedResponse(enc.encoding, packed)
						decompressResponseBody(resp)
						got, err := io.ReadAll(resp.Body)
						require.NoError(t, err)
						require.Equal(t, want, got)
						require.NoError(t, resp.Body.Close())
						// Second Close must be a safe no-op (no double-Put).
						require.NoError(t, resp.Body.Close())
					}
				}(g)
			}
			wg.Wait()

			// Corrupt payload followed by valid payload must still succeed cleanly.
			badResp := newEncodedResponse(enc.encoding, []byte("corrupt-stream-bytes"))
			decompressResponseBody(badResp)
			_, _ = io.ReadAll(badResp.Body)
			require.NoError(t, badResp.Body.Close())

			goodResp := newEncodedResponse(enc.encoding, compA)
			decompressResponseBody(goodResp)
			got, err := io.ReadAll(goodResp.Body)
			require.NoError(t, err)
			require.Equal(t, payloadA, got)
			require.NoError(t, goodResp.Body.Close())
		})
	}
}

func TestDecompressResponseBody_ZstdConcurrencyOneDoesNotLeakGoroutines(t *testing.T) {
	payload := []byte(strings.Repeat("hello zstd pooled decoder ", 64))
	packed := compressZstd(t, payload)

	// Warm up pool.
	for i := 0; i < 4; i++ {
		resp := newEncodedResponse("zstd", packed)
		decompressResponseBody(resp)
		_, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
	}
	runtime.GC()
	before := runtime.NumGoroutine()

	for i := 0; i < 50; i++ {
		resp := newEncodedResponse("zstd", packed)
		decompressResponseBody(resp)
		got, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, payload, got)
		require.NoError(t, resp.Body.Close())
	}

	after := runtime.NumGoroutine()
	require.LessOrEqual(t, after, before+4, "zstd WithDecoderConcurrency(1) must not spawn persistent worker goroutines")
}

//go:noinline
func decompressAndReleaseUpstreamDecoder(t *testing.T, encoding string) (weak.Pointer[byte], any) {
	t.Helper()
	payload := []byte(strings.Repeat("release-check-payload-", 256))
	var packed []byte
	switch encoding {
	case "gzip":
		packed = compressGzip(t, payload)
	case "br":
		packed = compressBrotli(t, payload)
	case "deflate":
		packed = compressDeflate(t, payload)
	case "zstd":
		packed = compressZstd(t, payload)
	default:
		t.Fatalf("unexpected encoding %q", encoding)
	}
	raw := append([]byte(nil), packed...)
	wp := weak.Make(&raw[0])
	src := bytes.NewReader(raw)

	// Acquire, read, and release directly so we can return the released pooled
	// decoder and keep it strongly reachable across runtime.GC() via KeepAlive.
	switch encoding {
	case "gzip":
		p, err := acquireUpstreamGzipReader(src)
		require.NoError(t, err)
		got, err := io.ReadAll(p.gr)
		require.NoError(t, err)
		require.Equal(t, payload, got)
		releaseUpstreamGzipReader(p)
		return wp, p
	case "br":
		br := acquireUpstreamBrotliReader(src)
		got, err := io.ReadAll(br)
		require.NoError(t, err)
		require.Equal(t, payload, got)
		releaseUpstreamBrotliReader(br)
		return wp, br
	case "deflate":
		fr := acquireUpstreamFlateReader(src)
		got, err := io.ReadAll(fr)
		require.NoError(t, err)
		require.Equal(t, payload, got)
		releaseUpstreamFlateReader(fr)
		return wp, fr
	case "zstd":
		bufReader := acquireUpstreamBufioReader(src)
		zr, err := acquireUpstreamZstdDecoder(bufReader)
		require.NoError(t, err)
		got, err := io.ReadAll(zr)
		require.NoError(t, err)
		require.Equal(t, payload, got)
		releaseUpstreamZstdDecoder(zr)
		releaseUpstreamBufioReader(bufReader)
		return wp, []any{zr, bufReader}
	default:
		return weak.Pointer[byte]{}, nil
	}
}

func TestDecompressResponseBody_PooledDecodersReleaseUnderlyingBodyReference(t *testing.T) {
	for _, encoding := range []string{"gzip", "br", "deflate", "zstd"} {
		t.Run(encoding, func(t *testing.T) {
			wp, holder := decompressAndReleaseUpstreamDecoder(t, encoding)
			defer runtime.KeepAlive(holder)
			require.Eventually(t, func() bool {
				runtime.GC()
				return wp.Value() == nil
			}, 2*time.Second, 5*time.Millisecond, "pooled %s reader must not retain closed response body bytes", encoding)
			runtime.KeepAlive(holder)
		})
	}
}

func TestDecompressResponseBody_MidStreamEarlyCloseReusesPoolCleanly(t *testing.T) {
	payloadLarge := []byte(strings.Repeat(`{"chunk":"mid-stream-early-close-1234567890"}`, 512))
	payloadNext := []byte(strings.Repeat(`{"chunk":"subsequent-clean-payload-abcdef"}`, 128))

	encodings := []struct {
		name     string
		encoding string
		compress func(*testing.T, []byte) []byte
	}{
		{"gzip", "gzip", compressGzip},
		{"br", "br", compressBrotli},
		{"deflate", "deflate", compressDeflate},
		{"zstd", "zstd", compressZstd},
	}

	for _, enc := range encodings {
		t.Run(enc.name, func(t *testing.T) {
			packedLarge := enc.compress(t, payloadLarge)
			packedNext := enc.compress(t, payloadNext)

			// Partially read and close mid-stream (before EOF) multiple times, then
			// confirm subsequent full reads from pooled decoders decode cleanly.
			for i := 0; i < 8; i++ {
				resp := newEncodedResponse(enc.encoding, packedLarge)
				decompressResponseBody(resp)
				var partial [16]byte
				n, err := io.ReadFull(resp.Body, partial[:])
				require.NoError(t, err)
				require.Equal(t, 16, n)
				require.Equal(t, payloadLarge[:16], partial[:])
				require.NoError(t, resp.Body.Close())

				nextResp := newEncodedResponse(enc.encoding, packedNext)
				decompressResponseBody(nextResp)
				got, err := io.ReadAll(nextResp.Body)
				require.NoError(t, err)
				require.Equal(t, payloadNext, got)
				require.NoError(t, nextResp.Body.Close())
			}
		})
	}
}

func assertUpstreamLRUIntegrity(t *testing.T, svc *httpUpstreamService) {
	t.Helper()
	svc.mu.Lock()
	defer svc.mu.Unlock()

	require.Equal(t, len(svc.clients), len(svc.lruHeap), "lruHeap len must equal len(clients)")
	seen := make(map[*upstreamClientEntry]struct{}, len(svc.lruHeap))
	for i, cur := range svc.lruHeap {
		require.NotNil(t, cur)
		require.True(t, cur.inHeap)
		require.Equal(t, i, cur.heapIdx)
		require.Same(t, cur, svc.clients[cur.cacheKey])
		_, dup := seen[cur]
		require.False(t, dup, "min-heap must not contain duplicate entries")
		seen[cur] = struct{}{}
		if i > 0 {
			parent := (i - 1) / 2
			require.LessOrEqual(t, svc.lruHeap[parent].lruEnqueued, cur.lruEnqueued, "min-heap ordering invariant must hold")
		}
	}
	require.Len(t, seen, len(svc.clients))
}

func TestHTTPUpstreamLRU_PromotesRLockHitAndEvictsTrueOldestIdle(t *testing.T) {
	svc, ok := NewHTTPUpstream(&config.Config{
		Gateway: config.GatewayConfig{
			ConnectionPoolIsolation: config.ConnectionPoolIsolationAccount,
			MaxUpstreamClients:      2,
			ClientIdleTTLSeconds:    900,
		},
	}).(*httpUpstreamService)
	require.True(t, ok)

	entry1, err := svc.acquireClient("", 1, 1)
	require.NoError(t, err)
	releaseUpstreamClientEntry(entry1)

	entry2, err := svc.acquireClient("", 2, 1)
	require.NoError(t, err)
	releaseUpstreamClientEntry(entry2)

	// Attach a lock-checking transport to entry2 so we also verify CloseIdleConnections runs unlocked.
	rt2 := &lockCheckingRoundTripper{mu: &svc.mu}
	svc.mu.Lock()
	entry2.client.Transport = rt2
	svc.mu.Unlock()

	// Ensure entry1 has a strictly newer timestamp on the RLock fast path than entry2,
	// even though entry1 is sitting at the LRU tail.
	time.Sleep(2 * time.Millisecond)
	reused, err := svc.acquireClient("", 1, 1)
	require.NoError(t, err)
	require.Same(t, entry1, reused)
	releaseUpstreamClientEntry(reused)

	// Cache miss for account 3 must lazily promote entry1 and evict entry2 (the true oldest idle).
	entry3, err := svc.acquireClient("", 3, 1)
	require.NoError(t, err)
	releaseUpstreamClientEntry(entry3)

	require.True(t, hasEntry(svc, entry1), "hot entry refreshed on RLock fast path must survive")
	require.False(t, hasEntry(svc, entry2), "oldest unrefreshed idle entry must be evicted")
	require.True(t, hasEntry(svc, entry3))
	require.Equal(t, int32(1), rt2.closeCalls.Load())
	require.True(t, rt2.unlockedSeen.Load(), "CloseIdleConnections must run outside s.mu.Lock()")
	assertUpstreamLRUIntegrity(t, svc)
}

func TestHTTPUpstreamLRU_WithoutReacquireEvictsFirstAcquiredIdle(t *testing.T) {
	svc, ok := NewHTTPUpstream(&config.Config{
		Gateway: config.GatewayConfig{
			ConnectionPoolIsolation: config.ConnectionPoolIsolationAccount,
			MaxUpstreamClients:      2,
			ClientIdleTTLSeconds:    900,
		},
	}).(*httpUpstreamService)
	require.True(t, ok)

	entry1, err := svc.acquireClient("", 1, 1)
	require.NoError(t, err)
	releaseUpstreamClientEntry(entry1)

	time.Sleep(2 * time.Millisecond)
	entry2, err := svc.acquireClient("", 2, 1)
	require.NoError(t, err)
	releaseUpstreamClientEntry(entry2)

	// Without reacquiring entry1, entry1 is the true oldest idle client and must be evicted.
	entry3, err := svc.acquireClient("", 3, 1)
	require.NoError(t, err)
	releaseUpstreamClientEntry(entry3)

	require.False(t, hasEntry(svc, entry1), "oldest idle client A must be evicted when not reacquired")
	require.True(t, hasEntry(svc, entry2), "newer idle client B must survive")
	require.True(t, hasEntry(svc, entry3))
	assertUpstreamLRUIntegrity(t, svc)
}

func TestHTTPUpstreamLRU_IdleCheckDoesNotInvertOrderWhenMultipleEntriesDirty(t *testing.T) {
	svc, ok := NewHTTPUpstream(&config.Config{
		Gateway: config.GatewayConfig{
			ConnectionPoolIsolation: config.ConnectionPoolIsolationAccount,
			MaxUpstreamClients:      2,
			ClientIdleTTLSeconds:    900,
		},
	}).(*httpUpstreamService)
	require.True(t, ok)

	// Force both A and B to have lastUsed > lruEnqueued with A newer than B,
	// reproducing the exact sequence that previously inverted a doubly-linked list.
	entryA, err := svc.acquireClient("", 1, 1)
	require.NoError(t, err)
	time.Sleep(2 * time.Millisecond)
	releaseUpstreamClientEntry(entryA)

	entryB, err := svc.acquireClient("", 2, 1)
	require.NoError(t, err)
	time.Sleep(2 * time.Millisecond)
	releaseUpstreamClientEntry(entryB)

	time.Sleep(2 * time.Millisecond)
	reusedA, err := svc.acquireClient("", 1, 1)
	require.NoError(t, err)
	require.Same(t, entryA, reusedA)
	releaseUpstreamClientEntry(reusedA)

	entryC, err := svc.acquireClient("", 3, 1)
	require.NoError(t, err)
	releaseUpstreamClientEntry(entryC)

	require.True(t, hasEntry(svc, entryA), "reacquired entry A must survive")
	require.False(t, hasEntry(svc, entryB), "older entry B must be evicted")
	require.True(t, hasEntry(svc, entryC))
	assertUpstreamLRUIntegrity(t, svc)
}

func TestHTTPUpstreamLRU_IdleTTLReconciliationPreservesTrueOrder(t *testing.T) {
	svc, ok := NewHTTPUpstream(&config.Config{
		Gateway: config.GatewayConfig{
			ConnectionPoolIsolation: config.ConnectionPoolIsolationAccount,
			MaxUpstreamClients:      2,
			ClientIdleTTLSeconds:    60,
		},
	}).(*httpUpstreamService)
	require.True(t, ok)

	entryA, err := svc.acquireClient("", 1, 1)
	require.NoError(t, err)
	releaseUpstreamClientEntry(entryA)

	entryB, err := svc.acquireClient("", 2, 1)
	require.NoError(t, err)
	releaseUpstreamClientEntry(entryB)

	fixedNow := time.Date(2026, 12, 5, 17, 0, 0, 0, time.UTC)
	oldEnqA := fixedNow.Add(-120 * time.Second).UnixNano()
	oldEnqB := fixedNow.Add(-110 * time.Second).UnixNano()
	freshUsedB := fixedNow.Add(-20 * time.Second).UnixNano()
	freshUsedA := fixedNow.Add(-10 * time.Second).UnixNano()

	svc.mu.Lock()
	svc.heapUpdateLocked(entryA, oldEnqA)
	svc.heapUpdateLocked(entryB, oldEnqB)
	atomic.StoreInt64(&entryB.lastUsed, freshUsedB)
	atomic.StoreInt64(&entryA.lastUsed, freshUsedA)

	evicted := svc.evictIdleLocked(nil, fixedNow)
	require.Empty(t, evicted, "neither refreshed entry is expired")
	require.Equal(t, freshUsedA, entryA.lruEnqueued, "evictIdleLocked must reconcile entryA to its lastUsed")
	require.Equal(t, freshUsedB, entryB.lruEnqueued, "evictIdleLocked must reconcile entryB to its lastUsed")
	require.Same(t, entryB, svc.lruHeap[0], "older entryB must remain at min-heap root after reconciliation")

	evicted, evictedOK := svc.evictOldestIdleLocked(nil)
	svc.mu.Unlock()
	closeIdleClients(evicted)

	require.True(t, evictedOK)
	require.True(t, hasEntry(svc, entryA), "newer entryA must survive capacity eviction")
	require.False(t, hasEntry(svc, entryB), "older entryB must be evicted")
	assertUpstreamLRUIntegrity(t, svc)
}

func TestHTTPUpstreamLRU_PausedReleaseActiveRootDoesNotInflateHeapStamp(t *testing.T) {
	svc, ok := NewHTTPUpstream(&config.Config{
		Gateway: config.GatewayConfig{
			ConnectionPoolIsolation: config.ConnectionPoolIsolationAccount,
			MaxUpstreamClients:      2,
			ClientIdleTTLSeconds:    60,
		},
	}).(*httpUpstreamService)
	require.True(t, ok)

	entryA, err := svc.acquireClient("", 1, 1)
	require.NoError(t, err)
	entryB, err := svc.acquireClient("", 2, 1)
	require.NoError(t, err)

	fixedNow := time.Date(2026, 12, 5, 17, 10, 0, 0, time.UTC)
	t100 := fixedNow.Add(-2 * time.Second).UnixNano()
	t101 := fixedNow.Add(-1 * time.Second).UnixNano()
	oldEnqA := fixedNow.Add(-120 * time.Second).UnixNano()

	// Simulate A pausing between storing lastUsed=t100 and decrementing inFlight,
	// while B is already idle with newer lastUsed=t101.
	svc.mu.Lock()
	svc.heapUpdateLocked(entryA, oldEnqA)
	atomic.StoreInt64(&entryA.lastUsed, t100)
	// entryA.inFlight is still 1
	atomic.StoreInt64(&entryB.lastUsed, t101)
	atomic.StoreInt64(&entryB.inFlight, 0)
	svc.heapUpdateLocked(entryB, t101)

	evicted := svc.evictIdleLocked(nil, fixedNow)
	require.Empty(t, evicted)
	require.LessOrEqual(t, entryA.lruEnqueued, t100, "active root stamp must never advance beyond lastUsed")

	// A finishes releasing and becomes idle; capacity eviction must drop older A (t100), not newer B (t101).
	atomic.StoreInt64(&entryA.inFlight, 0)
	evicted, evictedOK := svc.evictOldestIdleLocked(nil)
	svc.mu.Unlock()
	closeIdleClients(evicted)

	require.True(t, evictedOK)
	require.False(t, hasEntry(svc, entryA), "older entry A (t100) must be evicted")
	require.True(t, hasEntry(svc, entryB), "newer entry B (t101) must survive")
	assertUpstreamLRUIntegrity(t, svc)
}

func TestHTTPUpstreamLRU_ExactFallbackWhenReconcileBudgetExhaustedOrActiveRootsSaturated(t *testing.T) {
	t.Run("reconcile budget exhausted still evicts global oldest idle", func(t *testing.T) {
		const size = maxOldestIdlePromotions + 1 // 9 entries
		svc, ok := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation: config.ConnectionPoolIsolationAccount,
				MaxUpstreamClients:      size,
				ClientIdleTTLSeconds:    900,
			},
		}).(*httpUpstreamService)
		require.True(t, ok)

		entries := make([]*upstreamClientEntry, size)
		for i := 0; i < size; i++ {
			e, err := svc.acquireClient("", int64(i+1), 1)
			require.NoError(t, err)
			entries[i] = e
		}
		// Release the last-inserted entry FIRST so it has the oldest lastUsed,
		// then release entries 0..7 later so all 8 precede it in heap order and exhaust the reconcile budget.
		releaseUpstreamClientEntry(entries[size-1])
		time.Sleep(2 * time.Millisecond)
		for i := 0; i < size-1; i++ {
			releaseUpstreamClientEntry(entries[i])
			time.Sleep(time.Millisecond)
		}

		extra, err := svc.acquireClient("", int64(size+1), 1)
		require.NoError(t, err)
		releaseUpstreamClientEntry(extra)

		require.False(t, hasEntry(svc, entries[size-1]), "true oldest idle client must be evicted even beyond reconcile budget")
		for i := 0; i < size-1; i++ {
			require.True(t, hasEntry(svc, entries[i]), "newer idle client %d must survive", i)
		}
		assertUpstreamLRUIntegrity(t, svc)
	})

	t.Run("active-root cap falls back to scan without rebuilding whole heap", func(t *testing.T) {
		const activeCount = maxOldestIdleActiveSkips + 4
		const total = activeCount + 1
		svc, ok := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation: config.ConnectionPoolIsolationAccount,
				MaxUpstreamClients:      total,
				ClientIdleTTLSeconds:    900,
			},
		}).(*httpUpstreamService)
		require.True(t, ok)

		actives := make([]*upstreamClientEntry, activeCount)
		for i := 0; i < activeCount; i++ {
			e, err := svc.acquireClient("", int64(i+1), 1)
			require.NoError(t, err)
			actives[i] = e
		}
		idle, err := svc.acquireClient("", int64(total), 1)
		require.NoError(t, err)
		releaseUpstreamClientEntry(idle)

		next, err := svc.acquireClient("", int64(total+1), 1)
		require.NoError(t, err)
		require.False(t, hasEntry(svc, idle), "only idle entry behind >32 active roots must be evicted via scan fallback")
		require.True(t, hasEntry(svc, next))
		assertUpstreamLRUIntegrity(t, svc)

		// Now all entries are active; next miss must fail cleanly with limit error and intact heap.
		rejected, err := svc.acquireClient("", int64(total+2), 1)
		require.ErrorIs(t, err, errUpstreamClientLimitReached)
		require.Nil(t, rejected)
		assertUpstreamLRUIntegrity(t, svc)

		for _, e := range actives {
			releaseUpstreamClientEntry(e)
		}
		releaseUpstreamClientEntry(next)
	})
}

func TestHTTPUpstreamLRU_SkipsActiveEntriesAndRespectsHardLimit(t *testing.T) {
	svc, ok := NewHTTPUpstream(&config.Config{
		Gateway: config.GatewayConfig{
			ConnectionPoolIsolation: config.ConnectionPoolIsolationAccount,
			MaxUpstreamClients:      3,
			ClientIdleTTLSeconds:    900,
		},
	}).(*httpUpstreamService)
	require.True(t, ok)

	// Account 1 & 2 stay active (inFlight=1); account 3 is idle (inFlight=0) at head.
	e1, err := svc.acquireClient("", 1, 1)
	require.NoError(t, err)
	e2, err := svc.acquireClient("", 2, 1)
	require.NoError(t, err)
	e3, err := svc.acquireClient("", 3, 1)
	require.NoError(t, err)
	releaseUpstreamClientEntry(e3)

	// Account 4 must skip active tail entries e1/e2, evict idle e3, and succeed.
	e4, err := svc.acquireClient("", 4, 1)
	require.NoError(t, err)
	require.True(t, hasEntry(svc, e1))
	require.True(t, hasEntry(svc, e2))
	require.False(t, hasEntry(svc, e3))
	require.True(t, hasEntry(svc, e4))

	// Now all 3 cached entries (e1, e2, e4) are active -> account 5 must fail with limit error.
	e5, err := svc.acquireClient("", 5, 1)
	require.ErrorIs(t, err, errUpstreamClientLimitReached)
	require.Nil(t, e5)

	// Once e1 releases, account 5 can immediately evict e1 and succeed.
	releaseUpstreamClientEntry(e1)
	e5, err = svc.acquireClient("", 5, 1)
	require.NoError(t, err)
	require.NotNil(t, e5)
	require.False(t, hasEntry(svc, e1))

	releaseUpstreamClientEntry(e2)
	releaseUpstreamClientEntry(e4)
	releaseUpstreamClientEntry(e5)
	assertUpstreamLRUIntegrity(t, svc)
}

func TestHTTPUpstreamLRU_HighConcurrencyEvictionRaceAndIntegrity(t *testing.T) {
	const maxClients = 64
	svc, ok := NewHTTPUpstream(&config.Config{
		Gateway: config.GatewayConfig{
			ConnectionPoolIsolation: config.ConnectionPoolIsolationAccount,
			MaxUpstreamClients:      maxClients,
			ClientIdleTTLSeconds:    900,
		},
	}).(*httpUpstreamService)
	require.True(t, ok)

	tlsProfile := &tlsfingerprint.Profile{Name: "race-test"}
	var wg sync.WaitGroup
	var rejected atomic.Int64

	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				accountID := int64((worker*37 + i) % 256)
				var (
					entry *upstreamClientEntry
					err   error
				)
				if i%4 == 0 {
					entry, err = svc.acquireClientWithTLS("", accountID, 2, tlsProfile, service.HTTPUpstreamProfileDefault, i%8 == 0)
				} else {
					entry, err = svc.acquireClientWithProfile("", accountID, 2, service.HTTPUpstreamProfileDefault, "", i%5 == 0)
				}
				if err != nil {
					require.ErrorIs(t, err, errUpstreamClientLimitReached)
					rejected.Add(1)
					continue
				}
				require.NotNil(t, entry)
				require.GreaterOrEqual(t, atomic.LoadInt64(&entry.inFlight), int64(1))
				releaseUpstreamClientEntry(entry)
			}
		}(g)
	}
	wg.Wait()

	svc.mu.RLock()
	size := len(svc.clients)
	svc.mu.RUnlock()
	require.LessOrEqual(t, size, maxClients)
	require.Zero(t, rejected.Load(), "with 16 goroutines and maxClients=64, idle entries must always be evictable")
	assertUpstreamLRUIntegrity(t, svc)
}
