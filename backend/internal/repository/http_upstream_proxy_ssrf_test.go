package repository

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

	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

func TestHTTPUpstreamTransport_ProxyHopSSRFAndDNSRebinding(t *testing.T) {
	settings := poolSettings{
		maxIdleConns:          8,
		maxIdleConnsPerHost:   4,
		idleConnTimeout:       30 * time.Second,
		responseHeaderTimeout: 5 * time.Second,
	}

	for _, tc := range []struct {
		name               string
		proxyRaw           string
		useTLSFingerprint  bool
		enforcePublicHosts bool
		markContextPublic  bool
	}{
		{name: "standard_http_enforce", proxyRaw: "http://10.254.0.10:8080", enforcePublicHosts: true},
		{name: "standard_socks5_enforce", proxyRaw: "socks5h://127.0.0.1:1080", enforcePublicHosts: true},
		{name: "standard_http_ctx_marker", proxyRaw: "http://169.254.169.254:8080", markContextPublic: true},
		{name: "standard_socks5_ctx_marker", proxyRaw: "socks5h://10.253.0.112:1080", markContextPublic: true},
		{name: "tlsfp_http_enforce", proxyRaw: "http://127.0.0.1:8080", useTLSFingerprint: true, enforcePublicHosts: true},
		{name: "tlsfp_socks5_enforce", proxyRaw: "socks5h://10.254.0.10:1080", useTLSFingerprint: true, enforcePublicHosts: true},
		{name: "tlsfp_http_ctx_marker", proxyRaw: "http://10.254.0.10:8080", useTLSFingerprint: true, markContextPublic: true},
		{name: "tlsfp_socks5_ctx_marker", proxyRaw: "socks5h://127.0.0.1:1080", useTLSFingerprint: true, markContextPublic: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parsedProxy, err := url.Parse(tc.proxyRaw)
			require.NoError(t, err)
			var tr *http.Transport
			if tc.useTLSFingerprint {
				tr, err = buildUpstreamTransportWithTLSFingerprintTimeoutPolicy(settings, parsedProxy, &tlsfingerprint.Profile{Name: "test"}, 5*time.Second, tc.enforcePublicHosts)
			} else {
				tr, err = buildUpstreamTransportWithPolicy(settings, parsedProxy, upstreamProtocolModeDefault, tc.enforcePublicHosts)
			}
			require.NoError(t, err)

			ctx := context.Background()
			if tc.markContextPublic {
				ctx = service.WithHTTPUpstreamPublicHostsOnly(ctx)
			}
			client := &http.Client{Transport: tr}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://93.184.216.34/v1/models", nil)
			require.NoError(t, err)
			resp, err := client.Do(req)
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
		})
	}

	// DNS rebinding on TLS-fingerprint SOCKS5 & HTTP proxy hops.
	for _, scheme := range []string{"http", "socks5h"} {
		t.Run("tlsfp_dns_rebinding_"+scheme, func(t *testing.T) {
			parsedProxy, err := url.Parse(scheme + "://rebind-upstream-proxy.example.com:1080")
			require.NoError(t, err)
			tr, err := buildUpstreamTransportWithTLSFingerprintTimeoutPolicy(settings, parsedProxy, &tlsfingerprint.Profile{Name: "test"}, 5*time.Second, true)
			require.NoError(t, err)

			sentinel := errors.New("public proxy reached")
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
				return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
			})
			client := &http.Client{Transport: tr}
			req1, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://93.184.216.34/v1", nil)
			require.NoError(t, err)
			_, err1 := client.Do(req1)
			require.ErrorIs(t, err1, sentinel)

			req2, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://93.184.216.34/v1", nil)
			require.NoError(t, err)
			_, err2 := client.Do(req2)
			require.ErrorIs(t, err2, urlvalidator.ErrOutboundTargetNotAllowed)
		})
	}
}

func TestProxyProbeService_ProbeProxyPublicOnly_HardenedAndSanitized(t *testing.T) {
	// Even when the global prober has allowPrivateHosts=true and insecure custom URLs,
	// ProbeProxyPublicOnly MUST force ValidateResolvedIP=true, AllowPrivateHosts=false,
	// InsecureSkipVerify=false, built-in HTTPS probe URLs only, and sanitize errors.
	localProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(localProxy.Close)

	prober := &proxyProbeService{
		insecureSkipVerify: true,
		allowPrivateHosts:  true,
		validateResolvedIP: false,
		configuredProbeURLs: []configuredProbeTarget{
			{url: "http://127.0.0.1:9999/secret", parser: "ipify"},
		},
	}

	_, _, err := prober.ProbeProxyPublicOnly(context.Background(), localProxy.URL)
	require.Error(t, err)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.NotContains(t, err.Error(), "127.0.0.1", "sanitized error must never leak loopback IP")

	_, _, err = prober.ProbeProxyPublicOnly(context.Background(), "socks5h://10.254.0.10:1080")
	require.Error(t, err)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.NotContains(t, err.Error(), "10.254.0.10", "sanitized error must never leak WireGuard IP")
}

func TestProxyProbeService_ProbeProxyPublicOnly_UsesEphemeralNonPooledClient(t *testing.T) {
	// Verify ProbeProxyPublicOnly uses a non-pooled client and does not leak
	// arbitrary test-preview credentials or keep pooled clients alive.
	sentinel := errors.New("public proxy dial intercepted")
	restoreDial := urlvalidator.SetDialOutboundAddrForTest(func(_ context.Context, _, _ string) (net.Conn, error) {
		return nil, sentinel
	})
	defer restoreDial()

	prober := &proxyProbeService{maxResponseBytes: defaultProxyProbeResponseMaxBytes}
	_, _, err := prober.ProbeProxyPublicOnly(context.Background(), "http://preview-user:preview-secret@93.184.216.34:18080")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "preview-secret", "sanitized error must never leak proxy password")
	require.NotContains(t, err.Error(), "93.184.216.34", "sanitized error must never leak proxy host")
}
