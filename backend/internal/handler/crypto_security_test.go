package handler

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestCryptoSecureTransport(t *testing.T) {
	newReq := func(remoteAddr, host string, withTLS bool, headers map[string][]string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/v1/admin/crypto/config", nil)
		req.RemoteAddr = remoteAddr
		req.Host = host
		if withTLS {
			req.TLS = &tls.ConnectionState{}
		}
		for k, vals := range headers {
			for _, v := range vals {
				req.Header.Add(k, v)
			}
		}
		return req
	}

	trustedCfg := &config.Config{
		Server: config.ServerConfig{
			TrustedProxies:           []string{"127.0.0.1/32", "10.10.0.0/24"},
			TrustedProxiesConfigured: true,
		},
	}

	t.Run("nil_request_rejected", func(t *testing.T) {
		require.False(t, cryptoSecureTransport(nil, trustedCfg))
	})

	t.Run("direct_tls_accepted", func(t *testing.T) {
		req := newReq("203.0.113.10:443", "gateway.example.test", true, nil)
		require.True(t, cryptoSecureTransport(req, nil))
	})

	t.Run("trusted_proxy_single_https_forwarded_proto_accepted", func(t *testing.T) {
		req := newReq("10.10.0.10:54321", "gateway.example.test", false, map[string][]string{
			"X-Forwarded-Proto": {"HTTPS"},
		})
		require.True(t, cryptoSecureTransport(req, trustedCfg))

		// IPv4-mapped IPv6 peer matches configured IPv4 proxy CIDR via ip.IsRequestHTTPS.
		reqMapped := newReq("[::ffff:127.0.0.1]:54321", "gateway.example.test", false, map[string][]string{
			"X-Forwarded-Proto": {" https "},
		})
		require.True(t, cryptoSecureTransport(reqMapped, trustedCfg))
	})

	t.Run("trusted_proxy_rejects_ambiguous_or_non_https_proto", func(t *testing.T) {
		reqDup := newReq("10.10.0.10:54321", "gateway.example.test", false, map[string][]string{
			"X-Forwarded-Proto": {"http", "https"},
		})
		require.False(t, cryptoSecureTransport(reqDup, trustedCfg))

		reqComma := newReq("10.10.0.10:54321", "gateway.example.test", false, map[string][]string{
			"X-Forwarded-Proto": {"https, http"},
		})
		require.False(t, cryptoSecureTransport(reqComma, trustedCfg))
	})

	t.Run("unconfigured_or_wildcard_trusted_proxies_fail_closed", func(t *testing.T) {
		req := newReq("127.0.0.1:54321", "gateway.example.test", false, map[string][]string{
			"X-Forwarded-Proto": {"https"},
		})
		unconfigured := &config.Config{
			Server: config.ServerConfig{
				TrustedProxies:           []string{"127.0.0.1/32"},
				TrustedProxiesConfigured: false,
			},
		}
		require.False(t, cryptoSecureTransport(req, unconfigured))

		for _, wildcard := range []string{"0.0.0.0/0", "::/0", "::ffff:0.0.0.0/96"} {
			wildcardCfg := &config.Config{
				Server: config.ServerConfig{
					TrustedProxies:           []string{wildcard},
					TrustedProxiesConfigured: true,
				},
			}
			require.False(t, cryptoSecureTransport(req, wildcardCfg), "wildcard %s must not authorize HTTPS", wildcard)
		}
	})

	t.Run("direct_loopback_tunnel_accepted_only_without_forwarding_headers", func(t *testing.T) {
		require.True(t, cryptoSecureTransport(newReq("127.0.0.1:1234", "localhost:8080", false, nil), nil))
		require.True(t, cryptoSecureTransport(newReq("[::1]:1234", "[::1]:8080", false, nil), nil))

		// Public Host over loopback rejected.
		require.False(t, cryptoSecureTransport(newReq("127.0.0.1:1234", "gateway.example.test", false, nil), nil))

		// Forwarded headers on loopback without trusted proxy config rejected.
		for _, hdr := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Proto", "X-Forwarded-Host", "X-Real-IP"} {
			req := newReq("127.0.0.1:1234", "localhost", false, map[string][]string{hdr: {"127.0.0.1"}})
			require.False(t, cryptoSecureTransport(req, nil), "header %s must reject loopback shortcut", hdr)
		}

		// Non-loopback plaintext rejected.
		require.False(t, cryptoSecureTransport(newReq("203.0.113.9:1234", "localhost", false, nil), nil))
	})
}
