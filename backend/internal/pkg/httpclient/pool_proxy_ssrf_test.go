package httpclient

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

func TestGetClient_ProxiedValidateResolvedIP_BlocksPrivateAndDNSRebindingProxyHop(t *testing.T) {
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(localSrv.Close)

	for _, proxyURL := range []string{
		localSrv.URL,
		"http://10.254.0.10:8080",
		"socks5h://127.0.0.1:1080",
		"socks5://169.254.169.254:1080",
	} {
		t.Run("blocks_literal_"+proxyURL, func(t *testing.T) {
			opts := Options{
				ProxyURL:           proxyURL,
				Timeout:            5 * time.Second,
				ValidateResolvedIP: true,
				AllowPrivateHosts:  false,
			}
			client, err := GetClient(opts)
			require.NoError(t, err)
			t.Cleanup(func() {
				client.CloseIdleConnections()
				sharedClients.Delete(buildClientKey(opts))
			})

			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://93.184.216.34/", nil)
			require.NoError(t, err)
			resp, err := client.Do(req)
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
		})
	}

	for _, scheme := range []string{"http", "socks5h"} {
		t.Run("blocks_dns_rebinding_"+scheme, func(t *testing.T) {
			opts := Options{
				ProxyURL:           scheme + "://rebind-proxy.example.com:1080",
				Timeout:            5 * time.Second,
				ValidateResolvedIP: true,
				AllowPrivateHosts:  false,
			}
			client, err := GetClient(opts)
			require.NoError(t, err)
			t.Cleanup(func() {
				client.CloseIdleConnections()
				sharedClients.Delete(buildClientKey(opts))
			})

			sentinel := errors.New("public proxy dial reached")
			restoreDial := urlvalidator.SetDialOutboundAddrForTest(func(_ context.Context, _, addr string) (net.Conn, error) {
				require.Equal(t, "93.184.216.34:1080", addr)
				return nil, sentinel
			})
			defer restoreDial()

			var proxyLookups int32
			ctx := urlvalidator.WithResolver(context.Background(), func(_ context.Context, host string) ([]netip.Addr, error) {
				if host == "api.example.com" {
					return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
				}
				if host == "rebind-proxy.example.com" {
					if atomic.AddInt32(&proxyLookups, 1) == 1 {
						return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
					}
					return []netip.Addr{netip.MustParseAddr("10.254.0.10")}, nil
				}
				return nil, errors.New("unexpected host")
			})

			req1, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/v1", nil)
			require.NoError(t, err)
			_, err1 := client.Do(req1)
			require.ErrorIs(t, err1, sentinel)

			req2, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/v1", nil)
			require.NoError(t, err)
			_, err2 := client.Do(req2)
			require.ErrorIs(t, err2, urlvalidator.ErrOutboundTargetNotAllowed)
		})
	}
}
