package httpclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestValidatedTransport_CacheHostValidation(t *testing.T) {
	originalValidate := validateResolvedIP
	defer func() { validateResolvedIP = originalValidate }()

	var validateCalls int32
	validateResolvedIP = func(host string) error {
		atomic.AddInt32(&validateCalls, 1)
		require.Equal(t, "api.openai.com", host)
		return nil
	}

	var baseCalls int32
	base := roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		atomic.AddInt32(&baseCalls, 1)
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{}`)),
			Header:     make(http.Header),
		}, nil
	})

	now := time.Unix(1730000000, 0)
	transport := newValidatedTransport(base)
	transport.now = func() time.Time { return now }

	req, err := http.NewRequest(http.MethodGet, "https://api.openai.com/v1/responses", nil)
	require.NoError(t, err)

	_, err = transport.RoundTrip(req)
	require.NoError(t, err)
	_, err = transport.RoundTrip(req)
	require.NoError(t, err)

	require.Equal(t, int32(1), atomic.LoadInt32(&validateCalls))
	require.Equal(t, int32(2), atomic.LoadInt32(&baseCalls))
}

func TestValidatedTransport_ExpiredCacheTriggersRevalidation(t *testing.T) {
	originalValidate := validateResolvedIP
	defer func() { validateResolvedIP = originalValidate }()

	var validateCalls int32
	validateResolvedIP = func(_ string) error {
		atomic.AddInt32(&validateCalls, 1)
		return nil
	}

	base := roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{}`)),
			Header:     make(http.Header),
		}, nil
	})

	now := time.Unix(1730001000, 0)
	transport := newValidatedTransport(base)
	transport.now = func() time.Time { return now }

	req, err := http.NewRequest(http.MethodGet, "https://api.openai.com/v1/responses", nil)
	require.NoError(t, err)

	_, err = transport.RoundTrip(req)
	require.NoError(t, err)

	now = now.Add(validatedHostTTL + time.Second)
	_, err = transport.RoundTrip(req)
	require.NoError(t, err)

	require.Equal(t, int32(2), atomic.LoadInt32(&validateCalls))
}

func TestValidatedTransport_ValidationErrorStopsRoundTrip(t *testing.T) {
	originalValidate := validateResolvedIP
	defer func() { validateResolvedIP = originalValidate }()

	expectedErr := errors.New("dns rebinding rejected")
	validateResolvedIP = func(_ string) error {
		return expectedErr
	}

	var baseCalls int32
	base := roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		atomic.AddInt32(&baseCalls, 1)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})

	transport := newValidatedTransport(base)
	req, err := http.NewRequest(http.MethodGet, "https://api.openai.com/v1/responses", nil)
	require.NoError(t, err)

	_, err = transport.RoundTrip(req)
	require.ErrorIs(t, err, expectedErr)
	require.Equal(t, int32(0), atomic.LoadInt32(&baseCalls))
}

func TestGetClient_DirectValidateResolvedIP_BlocksDNSRebindingAt0sAndSetsRedirectGuard(t *testing.T) {
	opts := Options{
		Timeout:            5 * time.Second,
		ValidateResolvedIP: true,
	}
	client, err := GetClient(opts)
	require.NoError(t, err)
	t.Cleanup(func() {
		client.CloseIdleConnections()
		sharedClients.Delete(buildClientKey(opts))
	})

	require.NotNil(t, client.CheckRedirect, "ValidateResolvedIP client must bind CheckRedirect")

	// Direct dial to 127.0.0.1 must be rejected immediately without caching.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	resp, err := client.Get(srv.URL)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)

	// Simulate DNS rebinding: first dial resolves to public IP (dial intercepted),
	// immediate second dial (0s later) rebinds to 127.0.0.1 and must be blocked at connect time.
	var callCount int32
	restoreDial := urlvalidator.SetDialOutboundAddrForTest(func(ctx context.Context, network, addr string) (net.Conn, error) {
		return nil, errors.New("dial stopped in test")
	})
	defer restoreDial()

	ctx := urlvalidator.WithResolver(context.Background(), func(context.Context, string) ([]netip.Addr, error) {
		if atomic.AddInt32(&callCount, 1) == 1 {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	})

	req1, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://rebind.example.com/v1", nil)
	require.NoError(t, err)
	_, err1 := client.Do(req1)
	require.Error(t, err1)
	require.NotErrorIs(t, err1, urlvalidator.ErrOutboundTargetNotAllowed)

	// Immediate second request (0s later, well inside old 30s TTL) must be rejected by SafeDialContext.
	req2, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://rebind.example.com/v1", nil)
	require.NoError(t, err)
	_, err2 := client.Do(req2)
	require.ErrorIs(t, err2, urlvalidator.ErrOutboundTargetNotAllowed)

	// CheckRedirect blocks private redirects and https -> http downgrades.
	publicCtx := urlvalidator.WithResolver(context.Background(), func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
	originReq := httptest.NewRequest(http.MethodGet, "https://api.example.com/start", nil).WithContext(publicCtx)
	privRedirect := httptest.NewRequest(http.MethodGet, "https://127.0.0.1/steal", nil).WithContext(publicCtx)
	downgradeRedirect := httptest.NewRequest(http.MethodGet, "http://api.example.com/next", nil).WithContext(publicCtx)
	require.ErrorIs(t, client.CheckRedirect(privRedirect, []*http.Request{originReq}), urlvalidator.ErrOutboundTargetNotAllowed)
	require.ErrorIs(t, client.CheckRedirect(downgradeRedirect, []*http.Request{originReq}), urlvalidator.ErrOutboundTargetNotAllowed)
}

func TestNewClient_NonPooledDoesNotCacheInSharedClients(t *testing.T) {
	opts := Options{
		ProxyURL:           "http://ephemeral-user:ephemeral-pass@93.184.216.34:18080",
		Timeout:            5 * time.Second,
		ValidateResolvedIP: true,
		AllowPrivateHosts:  false,
	}
	key := buildClientKey(opts)
	sharedClients.Delete(key)

	c1, err := NewClient(opts)
	require.NoError(t, err)
	defer c1.CloseIdleConnections()

	c2, err := NewClient(opts)
	require.NoError(t, err)
	defer c2.CloseIdleConnections()

	require.NotSame(t, c1, c2, "NewClient must return a fresh non-pooled client per call")
	_, cached := sharedClients.Load(key)
	require.False(t, cached, "NewClient must never insert secret-bearing proxy URLs into sharedClients")
	require.NotNil(t, c1.CheckRedirect, "NewClient with ValidateResolvedIP=true & AllowPrivateHosts=false must preserve redirect guard")
}

func TestGetClient_AllowPrivateHostsPermitsLocalProxyWhilePublicOnlyBlocks(t *testing.T) {
	var hits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(proxySrv.Close)

	blockedOpts := Options{
		ProxyURL:           proxySrv.URL,
		Timeout:            5 * time.Second,
		ValidateResolvedIP: true,
		AllowPrivateHosts:  false,
	}
	blockedClient, err := GetClient(blockedOpts)
	require.NoError(t, err)
	t.Cleanup(func() {
		blockedClient.CloseIdleConnections()
		sharedClients.Delete(buildClientKey(blockedOpts))
	})

	reqBlocked, err := http.NewRequest(http.MethodGet, "http://93.184.216.34/test", nil)
	require.NoError(t, err)
	resp, err := blockedClient.Do(reqBlocked)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.Zero(t, hits.Load())

	allowedOpts := Options{
		ProxyURL:           proxySrv.URL,
		Timeout:            5 * time.Second,
		ValidateResolvedIP: true,
		AllowPrivateHosts:  true,
	}
	allowedClient, err := GetClient(allowedOpts)
	require.NoError(t, err)
	t.Cleanup(func() {
		allowedClient.CloseIdleConnections()
		sharedClients.Delete(buildClientKey(allowedOpts))
	})

	reqAllowed, err := http.NewRequest(http.MethodGet, "http://93.184.216.34/test", nil)
	require.NoError(t, err)
	resp2, err := allowedClient.Do(reqAllowed)
	require.NoError(t, err)
	_ = resp2.Body.Close()
	require.Equal(t, http.StatusOK, resp2.StatusCode)
	require.Equal(t, int32(1), hits.Load())
}

func TestGetClient_AllowPrivateProxyAllowsPrivateHopButBlocksPrivateTarget(t *testing.T) {
	var hits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(proxySrv.Close)

	opts := Options{
		ProxyURL:           proxySrv.URL,
		Timeout:            5 * time.Second,
		ValidateResolvedIP: true,
		AllowPrivateHosts:  false,
		AllowPrivateProxy:  true,
	}
	client, err := GetClient(opts)
	require.NoError(t, err)
	t.Cleanup(func() {
		client.CloseIdleConnections()
		sharedClients.Delete(buildClientKey(opts))
	})

	// (a) Private proxy + public target -> succeeds.
	reqPublic, err := http.NewRequest(http.MethodGet, "http://93.184.216.34/public", nil)
	require.NoError(t, err)
	resp, err := client.Do(reqPublic)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, int32(1), hits.Load())

	// (b) Private proxy + loopback/private target -> blocked by validatedTransport before hitting proxy.
	for _, badURL := range []string{"http://127.0.0.1:9999/internal", "http://169.254.169.254/latest/meta-data"} {
		reqPrivate, reqErr := http.NewRequest(http.MethodGet, badURL, nil)
		require.NoError(t, reqErr)
		badResp, doErr := client.Do(reqPrivate)
		if badResp != nil && badResp.Body != nil {
			_ = badResp.Body.Close()
		}
		require.ErrorIs(t, doErr, urlvalidator.ErrOutboundTargetNotAllowed, "target %s must be blocked", badURL)
	}
	require.Equal(t, int32(1), hits.Load(), "blocked private target must never reach the private proxy")
}

func TestBuildClientKey_HashesProxyURLWithoutLeakingCredentials(t *testing.T) {
	opts1 := Options{
		ProxyURL: "http://proxyuser:super-secret-pass@proxy.internal.example:8080",
		Timeout:  5 * time.Second,
	}
	opts1Spaced := Options{
		ProxyURL: "  http://proxyuser:super-secret-pass@proxy.internal.example:8080  ",
		Timeout:  5 * time.Second,
	}
	opts2 := Options{
		ProxyURL: "http://proxyuser:other-pass@proxy.internal.example:8080",
		Timeout:  5 * time.Second,
	}
	optsEmpty := Options{
		Timeout: 5 * time.Second,
	}

	k1 := buildClientKey(opts1)
	k1Spaced := buildClientKey(opts1Spaced)
	k2 := buildClientKey(opts2)
	kEmpty := buildClientKey(optsEmpty)

	require.Equal(t, k1, k1Spaced, "surrounding whitespace must normalize to the same key")
	require.NotEqual(t, k1, k2, "different proxy credentials must yield distinct keys")
	require.NotEqual(t, k1, kEmpty)
	require.True(t, strings.HasPrefix(kEmpty, "|"), "empty proxy URL must leave empty prefix")

	for _, secretFragment := range []string{"proxyuser", "super-secret-pass", "proxy.internal.example", "http://"} {
		require.NotContains(t, k1, secretFragment, "client cache key must never store plaintext proxy URL or credentials")
	}
	// SHA-256 hex digest is 64 lowercase hex characters before the first '|'.
	prefix := strings.SplitN(k1, "|", 2)[0]
	require.Len(t, prefix, 64)
}

func TestSharedClientPool_LRUEvictionClosesIdleConnectionsAndBoundsSize(t *testing.T) {
	closed := make(chan struct{}, 8)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			select {
			case closed <- struct{}{}:
			default:
			}
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)

	pool := newSharedClientPool(2)
	c1, err := buildClient(Options{Timeout: 5 * time.Second})
	require.NoError(t, err)
	c2, err := buildClient(Options{Timeout: 6 * time.Second})
	require.NoError(t, err)
	c3, err := buildClient(Options{Timeout: 7 * time.Second})
	require.NoError(t, err)
	t.Cleanup(func() {
		c1.CloseIdleConnections()
		c2.CloseIdleConnections()
		c3.CloseIdleConnections()
	})

	// Populate pool with k1 then k2; open a real idle keep-alive connection on c1.
	_, stored1, ev1 := pool.GetOrStore("k1", c1)
	require.True(t, stored1)
	require.Empty(t, ev1)
	resp, err := c1.Get(srv.URL)
	require.NoError(t, err)
	_, _ = io.ReadAll(resp.Body)
	require.NoError(t, resp.Body.Close())

	_, stored2, ev2 := pool.GetOrStore("k2", c2)
	require.True(t, stored2)
	require.Empty(t, ev2)

	// Touch k2 via Get so k1 remains least recently used.
	got2, ok := pool.Get("k2")
	require.True(t, ok)
	require.Same(t, c2, got2)

	// Inserting k3 into capacity-2 pool must evict k1 (oldest/LRU) and keep k2 + k3.
	_, stored3, ev3 := pool.GetOrStore("k3", c3)
	require.True(t, stored3)
	require.Equal(t, 2, pool.Len())
	require.Len(t, ev3, 1)
	require.Same(t, c1, ev3[0])

	_, has1 := pool.Load("k1")
	_, has2 := pool.Load("k2")
	_, has3 := pool.Load("k3")
	require.False(t, has1)
	require.True(t, has2)
	require.True(t, has3)

	// Mimic GetClient post-eviction cleanup and verify the real idle TCP conn closes.
	ev3[0].CloseIdleConnections()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("evicted client CloseIdleConnections did not close idle TCP connection")
	}

	// Concurrent GetClient burst exceeding maxSharedClients must remain strictly bounded under -race.
	totalKeys := maxSharedClients + 24
	var wg sync.WaitGroup
	for i := range totalKeys {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			opts := Options{
				ProxyURL: fmt.Sprintf("http://u%d:p%d@93.184.216.34:%d", idx, idx, 10000+idx),
				Timeout:  5 * time.Second,
			}
			c, cErr := GetClient(opts)
			require.NoError(t, cErr)
			require.NotNil(t, c)
		}(i)
	}
	wg.Wait()
	require.LessOrEqual(t, sharedClients.Len(), maxSharedClients)
	for i := range totalKeys {
		opts := Options{
			ProxyURL: fmt.Sprintf("http://u%d:p%d@93.184.216.34:%d", i, i, 10000+i),
			Timeout:  5 * time.Second,
		}
		if c, ok := sharedClients.Load(buildClientKey(opts)); ok {
			c.CloseIdleConnections()
			sharedClients.Delete(buildClientKey(opts))
		}
	}
}

func TestValidatedTransport_BoundedValidatedHostsEvictionConcurrent(t *testing.T) {
	originalValidate := validateResolvedIP
	t.Cleanup(func() { validateResolvedIP = originalValidate })

	var mu sync.Mutex
	calls := make(map[string]int)
	validateResolvedIP = func(host string) error {
		mu.Lock()
		calls[host]++
		mu.Unlock()
		return nil
	}

	base := roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{}`)),
			Header:     make(http.Header),
		}, nil
	})

	now := time.Unix(1730005000, 0)
	transport := newValidatedTransport(base)
	transport.validatedHosts = newValidatedHostCache(4)
	transport.now = func() time.Time { return now }

	doReq := func(host string) {
		req, err := http.NewRequest(http.MethodGet, "https://"+host+"/v1", nil)
		require.NoError(t, err)
		resp, err := transport.RoundTrip(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
	}

	// Fill capacity (h0..h3), touch h0 so h1 becomes LRU, then insert h4 -> h1 evicted.
	for i := range 4 {
		doReq(fmt.Sprintf("h%d.example.com", i))
	}
	require.Equal(t, 4, transport.validatedHosts.len())
	doReq("h0.example.com") // refresh h0 -> MRU
	doReq("h4.example.com") // evicts h1
	require.Equal(t, 4, transport.validatedHosts.len())

	// h0 is still cached (1 validation total); h1 was evicted so re-request triggers 2nd validation.
	doReq("h0.example.com")
	doReq("h1.example.com")
	mu.Lock()
	require.Equal(t, 1, calls["h0.example.com"])
	require.Equal(t, 2, calls["h1.example.com"])
	mu.Unlock()

	// Concurrent burst across 64 hosts into a 16-entry bounded cache must stay race-free & bounded.
	concTransport := newValidatedTransport(base)
	concTransport.validatedHosts = newValidatedHostCache(16)
	var wg sync.WaitGroup
	for i := range 64 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req, reqErr := http.NewRequest(http.MethodGet, fmt.Sprintf("https://host-%d.example.com/v1", idx), nil)
			if reqErr != nil {
				return
			}
			resp, rtErr := concTransport.RoundTrip(req)
			if rtErr == nil && resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
		}(i)
	}
	wg.Wait()
	require.LessOrEqual(t, concTransport.validatedHosts.len(), 16)
}
