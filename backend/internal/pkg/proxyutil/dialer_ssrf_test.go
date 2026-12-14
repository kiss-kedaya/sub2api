package proxyutil

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

func TestConfigureTransportProxyWithDialer_BlocksPrivateAndDNSRebindingProxyHop(t *testing.T) {
	safeDial := urlvalidator.NewSafeDialContext(urlvalidator.OutboundPolicy{
		AllowPrivate:      false,
		AllowInsecureHTTP: true,
	})

	for _, scheme := range []string{"http", "https", "socks5", "socks5h"} {
		t.Run(scheme+"_blocks_loopback_and_wireguard_proxy", func(t *testing.T) {
			for _, badHost := range []string{"127.0.0.1:8080", "10.254.0.10:1080", "169.254.169.254:80"} {
				proxyURL, err := url.Parse(scheme + "://" + badHost)
				require.NoError(t, err)
				tr := &http.Transport{}
				require.NoError(t, ConfigureTransportProxyWithDialer(tr, proxyURL, safeDial))
				require.NotNil(t, tr.DialContext)

				client := &http.Client{Transport: tr}
				req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://93.184.216.34/", nil)
				require.NoError(t, err)
				resp, err := client.Do(req)
				if resp != nil && resp.Body != nil {
					_ = resp.Body.Close()
				}
				require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed, "scheme=%s badHost=%s", scheme, badHost)
			}
		})

		t.Run(scheme+"_blocks_dns_rebinding_proxy_host", func(t *testing.T) {
			proxyURL, err := url.Parse(scheme + "://rebind-proxy.example.com:1080")
			require.NoError(t, err)
			tr := &http.Transport{}
			require.NoError(t, ConfigureTransportProxyWithDialer(tr, proxyURL, safeDial))

			sentinelDialErr := errors.New("stop after public proxy dial check")
			restoreDial := urlvalidator.SetDialOutboundAddrForTest(func(_ context.Context, _, addr string) (net.Conn, error) {
				require.True(t, addr == "93.184.216.34:1080", "unexpected dial target: %s", addr)
				return nil, sentinelDialErr
			})
			defer restoreDial()

			var lookups int32
			ctx := urlvalidator.WithResolver(context.Background(), func(_ context.Context, host string) ([]netip.Addr, error) {
				if host == "rebind-proxy.example.com" && atomic.AddInt32(&lookups, 1) == 1 {
					return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
				}
				return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
			})

			client := &http.Client{Transport: tr}
			req1, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://93.184.216.34/", nil)
			require.NoError(t, err)
			_, err1 := client.Do(req1)
			require.ErrorIs(t, err1, sentinelDialErr, "first dial resolves public and reaches dialer")

			req2, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://93.184.216.34/", nil)
			require.NoError(t, err)
			_, err2 := client.Do(req2)
			require.ErrorIs(t, err2, urlvalidator.ErrOutboundTargetNotAllowed, "rebound proxy host must be blocked")
		})
	}
}
