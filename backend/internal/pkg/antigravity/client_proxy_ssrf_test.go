//go:build unit

package antigravity

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

func TestNewClient_ProxyHopBlocksPrivateAndDNSRebinding(t *testing.T) {
	localProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(localProxy.Close)

	for _, proxyURL := range []string{
		localProxy.URL,
		"http://10.254.0.10:8080",
		"http://169.254.169.254:8080",
		"socks5h://127.0.0.1:1080",
		"socks5://10.254.0.112:1080",
	} {
		t.Run("blocks_literal_"+proxyURL, func(t *testing.T) {
			client, err := NewClient(proxyURL)
			require.NoError(t, err)
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://93.184.216.34/v1", nil)
			require.NoError(t, err)
			resp, err := client.httpClient.Do(req)
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
		})
	}

	for _, scheme := range []string{"http", "socks5h"} {
		t.Run("blocks_dns_rebinding_"+scheme, func(t *testing.T) {
			client, err := NewClient(scheme + "://rebind-ag-proxy.example.com:1080")
			require.NoError(t, err)

			sentinel := errors.New("public proxy dial reached")
			restoreDial := urlvalidator.SetDialOutboundAddrForTest(func(ctx context.Context, _, addr string) (net.Conn, error) {
				deadline, hasDeadline := ctx.Deadline()
				require.True(t, hasDeadline, "proxy dial must carry a bounded deadline")
				require.LessOrEqual(t, time.Until(deadline), 10*time.Second+500*time.Millisecond)
				require.Equal(t, "93.184.216.34:1080", addr)
				return nil, sentinel
			})
			defer restoreDial()

			var lookups atomic.Int32
			ctx := urlvalidator.WithResolver(context.Background(), func(_ context.Context, host string) ([]netip.Addr, error) {
				if host == "rebind-ag-proxy.example.com" {
					if lookups.Add(1) == 1 {
						return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
					}
					return []netip.Addr{netip.MustParseAddr("10.254.0.10")}, nil
				}
				return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
			})

			req1, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://93.184.216.34/v1", nil)
			require.NoError(t, err)
			_, err1 := client.httpClient.Do(req1)
			require.ErrorIs(t, err1, sentinel)

			req2, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://93.184.216.34/v1", nil)
			require.NoError(t, err)
			_, err2 := client.httpClient.Do(req2)
			require.ErrorIs(t, err2, urlvalidator.ErrOutboundTargetNotAllowed)
		})
	}
}

func TestNewClient_SyntheticPublicProxyViaAtomicFactory(t *testing.T) {
	var hits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(proxySrv.Close)

	parsed, err := url.Parse(proxySrv.URL)
	require.NoError(t, err)
	_, port, err := net.SplitHostPort(parsed.Host)
	require.NoError(t, err)
	syntheticAddr := net.JoinHostPort("93.184.216.34", port)

	prev := antigravitySafeDialFactory.Load()
	factory := func() func(ctx context.Context, network, addr string) (net.Conn, error) {
		return func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr == syntheticAddr {
				if err := urlvalidator.ValidateOutboundHost(ctx, "93.184.216.34", false); err != nil {
					return nil, err
				}
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, parsed.Host)
			}
			return sharedDirectSafeDial(ctx, network, addr)
		}
	}
	antigravitySafeDialFactory.Store(&factory)
	t.Cleanup(func() { antigravitySafeDialFactory.Store(prev) })

	client, err := NewClient("http://" + syntheticAddr)
	require.NoError(t, err)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://93.184.216.34/test", nil)
	require.NoError(t, err)
	resp, err := client.httpClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, int32(1), hits.Load())
}
