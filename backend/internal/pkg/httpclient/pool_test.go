package httpclient

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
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
