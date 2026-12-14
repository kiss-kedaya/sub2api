//go:build unit

package tlsfingerprint

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

func TestTLSFingerprintProxyDialers_EnforceSafeDialerAndTimeout(t *testing.T) {
	safeDial := urlvalidator.NewSafeDialContext(urlvalidator.OutboundPolicy{
		AllowPrivate:      false,
		AllowInsecureHTTP: true,
	})

	t.Run("http_proxy_dialer_blocks_private_and_dns_rebinding", func(t *testing.T) {
		badURL, _ := url.Parse("http://10.254.0.10:8080")
		d := NewHTTPProxyDialerWithDialer(nil, badURL, safeDial)
		_, err := d.DialTLSContext(context.Background(), "tcp", "api.example.com:443")
		require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)

		rebindURL, _ := url.Parse("http://rebind-http.example.com:8080")
		rd := NewHTTPProxyDialerWithDialer(nil, rebindURL, safeDial)
		sentinel := errors.New("public proxy reached")
		restoreDial := urlvalidator.SetDialOutboundAddrForTest(func(_ context.Context, _, addr string) (net.Conn, error) {
			require.Equal(t, "93.184.216.34:8080", addr)
			return nil, sentinel
		})
		defer restoreDial()

		var n int32
		ctx := urlvalidator.WithResolver(context.Background(), func(_ context.Context, host string) ([]netip.Addr, error) {
			if atomic.AddInt32(&n, 1) == 1 {
				return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
			}
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		})
		_, err1 := rd.DialTLSContext(ctx, "tcp", "api.example.com:443")
		require.ErrorIs(t, err1, sentinel)
		_, err2 := rd.DialTLSContext(ctx, "tcp", "api.example.com:443")
		require.ErrorIs(t, err2, urlvalidator.ErrOutboundTargetNotAllowed)
	})

	t.Run("socks5_proxy_dialer_blocks_private_and_dns_rebinding", func(t *testing.T) {
		badURL, _ := url.Parse("socks5h://127.0.0.1:1080")
		d := NewSOCKS5ProxyDialerWithDialer(nil, badURL, safeDial)
		_, err := d.DialTLSContext(context.Background(), "tcp", "api.example.com:443")
		require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)

		rebindURL, _ := url.Parse("socks5h://rebind-s5.example.com:1080")
		rd := NewSOCKS5ProxyDialerWithDialer(nil, rebindURL, safeDial)
		sentinel := errors.New("public socks5 reached")
		restoreDial := urlvalidator.SetDialOutboundAddrForTest(func(_ context.Context, _, addr string) (net.Conn, error) {
			require.Equal(t, "93.184.216.34:1080", addr)
			return nil, sentinel
		})
		defer restoreDial()

		var n int32
		ctx := urlvalidator.WithResolver(context.Background(), func(_ context.Context, host string) ([]netip.Addr, error) {
			if atomic.AddInt32(&n, 1) == 1 {
				return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
			}
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		})
		_, err1 := rd.DialTLSContext(ctx, "tcp", "api.example.com:443")
		require.ErrorIs(t, err1, sentinel)
		_, err2 := rd.DialTLSContext(ctx, "tcp", "api.example.com:443")
		require.ErrorIs(t, err2, urlvalidator.ErrOutboundTargetNotAllowed)
	})

	t.Run("enforces_max_10s_dial_timeout_on_both_proxy_dialers", func(t *testing.T) {
		checkTimeout := func(ctx context.Context, _, _ string) (net.Conn, error) {
			dl, ok := ctx.Deadline()
			require.True(t, ok, "proxy dialer context must have deadline")
			require.LessOrEqual(t, time.Until(dl), defaultProxyDialTimeout+500*time.Millisecond)
			return nil, errors.New("deadline verified")
		}
		httpProxyURL, _ := url.Parse("http://93.184.216.34:8080")
		_, err := NewHTTPProxyDialerWithDialer(nil, httpProxyURL, checkTimeout).
			DialTLSContext(context.Background(), "tcp", "api.example.com:443")
		require.ErrorContains(t, err, "deadline verified")

		socksProxyURL, _ := url.Parse("socks5h://93.184.216.34:1080")
		_, err = NewSOCKS5ProxyDialerWithDialer(nil, socksProxyURL, checkTimeout).
			DialTLSContext(context.Background(), "tcp", "api.example.com:443")
		require.ErrorContains(t, err, "deadline verified")
	})
}
