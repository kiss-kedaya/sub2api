package repository

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/require"
)

func TestHTTPUpstream_DefaultRefusesRedirects(t *testing.T) {
	var targetHits atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(target.Close)

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/leaked", http.StatusFound)
	}))
	t.Cleanup(redirector.Close)

	upstream, ok := NewHTTPUpstream(&config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true},
		},
	}).(*httpUpstreamService)
	require.True(t, ok)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, redirector.URL, nil)
	require.NoError(t, err)
	resp, err := upstream.Do(req, "", 1, 1)
	require.NoError(t, err)
	require.Equal(t, http.StatusFound, resp.StatusCode)
	require.NoError(t, resp.Body.Close())
	require.Zero(t, targetHits.Load(), "default Do must not follow 3xx redirects")

	// Cached HTTP and TLS fingerprint clients both default to refusing redirects.
	httpEntry, err := upstream.getClientEntry("", 1, 1, service.HTTPUpstreamProfileDefault, false, false, "")
	require.NoError(t, err)
	require.NotNil(t, httpEntry.client.CheckRedirect)
	require.ErrorIs(t, httpEntry.client.CheckRedirect(req, []*http.Request{req}), http.ErrUseLastResponse)

	tlsEntry, err := upstream.getClientEntryWithTLS("", 2, 1, &tlsfingerprint.Profile{Name: "default-no-redirect"}, service.HTTPUpstreamProfileDefault, false, false)
	require.NoError(t, err)
	require.NotNil(t, tlsEntry.client.CheckRedirect)
	require.ErrorIs(t, tlsEntry.client.CheckRedirect(req, []*http.Request{req}), http.ErrUseLastResponse)
}

func TestHTTPUpstream_BuildTLSFingerprintTransport_AlwaysSetsDialContextAndProxyRouting(t *testing.T) {
	profile := &tlsfingerprint.Profile{Name: "ssrf-hardening-test"}

	t.Run("direct_enforce_public_hosts_blocks_plain_http_and_tls_to_loopback", func(t *testing.T) {
		server, hits := countingServer(t)
		serverURL, err := url.Parse(server.URL)
		require.NoError(t, err)

		tr, err := buildUpstreamTransportWithTLSFingerprintTimeoutPolicy(poolSettings{}, nil, profile, 5*time.Second, true)
		require.NoError(t, err)
		t.Cleanup(tr.CloseIdleConnections)
		require.NotNil(t, tr.DialContext, "direct TLS fingerprint transport must set DialContext")
		require.NotNil(t, tr.DialTLSContext, "direct TLS fingerprint transport must set DialTLSContext")

		// Plain HTTP request (e.g. from a simulated https->http downgrade) must still go through SafeDialContext.
		client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
		resp, err := client.Get(server.URL)
		require.Nil(t, resp)
		require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
		require.Zero(t, hits.Load())

		// Direct DialTLSContext must also reject loopback even when ctx has no PublicHostsOnly marker.
		_, err = tr.DialTLSContext(t.Context(), "tcp", serverURL.Host)
		require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
		require.Zero(t, hits.Load())
	})

	t.Run("http_proxy_routes_plain_http_through_proxy_and_keeps_utls_for_https", func(t *testing.T) {
		var proxyHits atomic.Int64
		var capturedURI string
		proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			proxyHits.Add(1)
			capturedURI = r.RequestURI
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(proxyServer.Close)
		proxyURL, err := url.Parse(proxyServer.URL)
		require.NoError(t, err)

		tr, err := buildUpstreamTransportWithTLSFingerprintTimeoutPolicy(poolSettings{}, proxyURL, profile, 5*time.Second, false)
		require.NoError(t, err)
		t.Cleanup(tr.CloseIdleConnections)
		require.NotNil(t, tr.DialContext)
		require.NotNil(t, tr.DialTLSContext)
		require.NotNil(t, tr.Proxy)

		httpsReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://api.anthropic.com/v1/messages", nil)
		require.NoError(t, err)
		gotHTTPSProxy, err := tr.Proxy(httpsReq)
		require.NoError(t, err)
		require.Nil(t, gotHTTPSProxy, "Proxy must return nil for https so net/http uses DialTLSContext (utls)")

		httpReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://93.184.216.34/downgraded", nil)
		require.NoError(t, err)
		gotHTTPProxy, err := tr.Proxy(httpReq)
		require.NoError(t, err)
		require.NotNil(t, gotHTTPProxy)
		require.Equal(t, proxyURL.Host, gotHTTPProxy.Host)

		// Sending a plain HTTP request through this transport must hit the proxy, never escape directly.
		client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
		resp, err := client.Do(httpReq)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, int64(1), proxyHits.Load())
		require.Equal(t, "http://93.184.216.34/downgraded", capturedURI)
	})

	t.Run("socks5h_proxy_routes_plain_http_dial_through_socks5_without_escaping", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = ln.Close() })

		greetingCh := make(chan byte, 1)
		go func() {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			buf := make([]byte, 3)
			if _, readErr := io.ReadFull(conn, buf); readErr == nil {
				greetingCh <- buf[0]
			}
		}()

		socksURL, err := url.Parse("socks5h://" + ln.Addr().String())
		require.NoError(t, err)
		tr, err := buildUpstreamTransportWithTLSFingerprintTimeoutPolicy(poolSettings{}, socksURL, profile, 5*time.Second, false)
		require.NoError(t, err)
		t.Cleanup(tr.CloseIdleConnections)
		require.NotNil(t, tr.DialContext)
		require.NotNil(t, tr.DialTLSContext)

		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		_, err = tr.DialContext(ctx, "tcp", "93.184.216.34:80")
		require.Error(t, err)
		select {
		case ver := <-greetingCh:
			require.Equal(t, byte(0x05), ver, "plain DialContext must talk SOCKS5 to the proxy instead of dialing direct")
		case <-time.After(2 * time.Second):
			t.Fatal("SOCKS5 proxy listener never received connection from DialContext")
		}
	})

	t.Run("https_proxy_delegates_with_non_nil_dial_and_proxy", func(t *testing.T) {
		proxyURL, err := url.Parse("https://proxy.example.com:8443")
		require.NoError(t, err)
		tr, err := buildUpstreamTransportWithTLSFingerprintTimeoutPolicy(poolSettings{}, proxyURL, profile, 5*time.Second, true)
		require.NoError(t, err)
		t.Cleanup(tr.CloseIdleConnections)
		require.NotNil(t, tr.DialContext)
		require.NotNil(t, tr.Proxy)
	})
}

func TestHTTPUpstream_AllowPrivateHostsFalse_EnforcesSafeDialAndPreservesMainSiteDefault(t *testing.T) {
	server, hits := countingServer(t)
	serverURL, err := url.Parse(server.URL)
	require.NoError(t, err)

	// 1. Main-site default (AllowPrivateHosts: true) allows direct HTTP IP/loopback upstreams.
	mainSite := NewHTTPUpstream(&config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{
				Enabled:           false,
				AllowPrivateHosts: true,
			},
		},
	})
	mainReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
	require.NoError(t, err)
	resp, err := mainSite.Do(mainReq, "", 1, 1)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, int64(1), hits.Load())

	// 2. Hardened config (AllowPrivateHosts: false, even with URLAllowlist.Enabled: false)
	// blocks both literal loopback and TOCTOU DNS rebinding at dial time.
	strict := NewHTTPUpstream(&config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{
				Enabled:           false,
				AllowPrivateHosts: false,
			},
		},
	})

	litReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
	require.NoError(t, err)
	resp, err = strict.Do(litReq, "", 2, 1)
	require.Nil(t, resp)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.Equal(t, int64(1), hits.Load())

	var lookups atomic.Int32
	rebindCtx := urlvalidator.WithResolver(t.Context(), func(context.Context, string) ([]netip.Addr, error) {
		if lookups.Add(1) == 1 {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
		return []netip.Addr{netip.AddrFrom4([4]byte{127, 0, 0, 1})}, nil
	})
	rebindReq, err := http.NewRequestWithContext(rebindCtx, http.MethodGet, "http://rebind.upstream.test:"+serverURL.Port()+"/v1/models", nil)
	require.NoError(t, err)
	resp, err = strict.Do(rebindReq, "", 3, 1)
	require.Nil(t, resp)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.Equal(t, int32(2), lookups.Load(), "strict mode must re-validate DNS at dial time")
	require.Equal(t, int64(1), hits.Load())

	// 3. DoWithTLS under AllowPrivateHosts: false also blocks loopback before dialing.
	tlsReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
	require.NoError(t, err)
	resp, err = strict.DoWithTLS(tlsReq, "", 4, 1, &tlsfingerprint.Profile{Name: "strict-tls"})
	require.Nil(t, resp)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.Equal(t, int64(1), hits.Load())
}

func TestHTTPUpstream_RedirectChecker_BlocksDowngradeNonHTTPAndStripsCrossOriginCredentials(t *testing.T) {
	upstream, ok := NewHTTPUpstream(&config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true},
		},
	}).(*httpUpstreamService)
	require.True(t, ok)

	httpsOrigin, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://api.example.com/v1/messages", nil)
	require.NoError(t, err)

	// Non-http/https schemes are rejected.
	for _, raw := range []string{"file:///etc/passwd", "ftp://files.example.com/a", "gopher://127.0.0.1:6379/_INFO"} {
		badReq, parseErr := http.NewRequestWithContext(t.Context(), http.MethodGet, raw, nil)
		require.NoError(t, parseErr)
		require.Error(t, upstream.redirectChecker(badReq, []*http.Request{httpsOrigin}), "scheme=%s", raw)
	}

	// https -> http downgrade is rejected (both direct and multi-hop).
	downgradeReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://api.example.com/v1/messages", nil)
	require.NoError(t, err)
	require.Error(t, upstream.redirectChecker(downgradeReq, []*http.Request{httpsOrigin}))

	secondHTTPS, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://cdn.example.com/asset", nil)
	require.NoError(t, err)
	require.Error(t, upstream.redirectChecker(downgradeReq, []*http.Request{httpsOrigin, secondHTTPS}))

	// Cross-origin redirect strips credential headers while preserving non-sensitive headers.
	crossOriginReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://other.example.com/asset", nil)
	require.NoError(t, err)
	crossOriginReq.Header.Set("Authorization", "Bearer test-key-must-not-leak")
	crossOriginReq.Header.Set("Proxy-Authorization", "Basic dXNlcjpwYXNz")
	crossOriginReq.Header.Set("X-Api-Key", "test-key-must-not-leak")
	crossOriginReq.Header.Set("X-Goog-Api-Key", "test-key-must-not-leak")
	crossOriginReq.Header.Set("Api-Key", "test-key-must-not-leak")
	crossOriginReq.Header.Set("X-Auth-Token", "test-key-must-not-leak")
	crossOriginReq.Header.Set("Cookie", "session=secret")
	crossOriginReq.Header.Set("X-Amz-Security-Token", "aws-token")
	crossOriginReq.Header.Set("X-Xai-Token-Auth", "xai-grok-cli")
	crossOriginReq.Header.Set("X-Authenticateresponse", "sig")
	crossOriginReq.Header.Set("Ocp-Apim-Subscription-Key", "azure-secret")
	crossOriginReq.Header.Set("Accept", "application/json")

	require.NoError(t, upstream.redirectChecker(crossOriginReq, []*http.Request{httpsOrigin}))
	for _, h := range []string{
		"Authorization", "Proxy-Authorization", "X-Api-Key", "X-Goog-Api-Key",
		"Api-Key", "X-Auth-Token", "Cookie", "X-Amz-Security-Token",
		"X-Xai-Token-Auth", "X-Authenticateresponse", "Ocp-Apim-Subscription-Key",
	} {
		require.Empty(t, crossOriginReq.Header.Get(h), "cross-origin redirect must strip header %s", h)
	}
	require.Equal(t, "application/json", crossOriginReq.Header.Get("Accept"))

	// Same-origin redirect preserves credentials.
	sameOriginReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://api.example.com:443/v2/messages", nil)
	require.NoError(t, err)
	sameOriginReq.Header.Set("Authorization", "Bearer test-key-must-not-leak")
	sameOriginReq.Header.Set("X-Api-Key", "test-key-must-not-leak")
	require.NoError(t, upstream.redirectChecker(sameOriginReq, []*http.Request{httpsOrigin}))
	require.Equal(t, "Bearer test-key-must-not-leak", sameOriginReq.Header.Get("Authorization"))
	require.Equal(t, "test-key-must-not-leak", sameOriginReq.Header.Get("X-Api-Key"))
}

func TestHTTPUpstream_ZstdDecoderEnforcesWindowAndMemoryLimit(t *testing.T) {
	// 1. A small streaming payload compressed with a 16 MiB window (> 8 MiB limit) must be rejected.
	// Calling Flush before Close emits a streaming frame header (Single_Segment_Flag=0) carrying
	// the declared 16 MiB Window_Descriptor even though the uncompressed payload is only 4 KiB.
	var oversizedBuf bytes.Buffer
	encBig, err := zstd.NewWriter(&oversizedBuf, zstd.WithWindowSize(16<<20))
	require.NoError(t, err)
	_, err = encBig.Write(bytes.Repeat([]byte("A"), 4096))
	require.NoError(t, err)
	require.NoError(t, encBig.Flush())
	require.NoError(t, encBig.Close())

	decBig, err := acquireUpstreamZstdDecoder(bytes.NewReader(oversizedBuf.Bytes()))
	require.NoError(t, err)
	defer releaseUpstreamZstdDecoder(decBig)
	_, err = io.ReadAll(decBig)
	require.ErrorIs(t, err, zstd.ErrWindowSizeExceeded)

	// 2. A normal payload with a 1 MiB window decodes cleanly.
	var normalBuf bytes.Buffer
	encOK, err := zstd.NewWriter(&normalBuf, zstd.WithWindowSize(1<<20))
	require.NoError(t, err)
	want := []byte(`{"id":"msg_ok","content":"hello zstd"}`)
	_, err = encOK.Write(want)
	require.NoError(t, err)
	require.NoError(t, encOK.Close())

	decOK, err := acquireUpstreamZstdDecoder(bytes.NewReader(normalBuf.Bytes()))
	require.NoError(t, err)
	defer releaseUpstreamZstdDecoder(decOK)
	got, err := io.ReadAll(decOK)
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestHTTPUpstream_PublicHostsOnly_DoesNotReuseUnmarkedIdlePrivateConnection(t *testing.T) {
	server, hits := countingServer(t)
	serverURL, err := url.Parse(server.URL)
	require.NoError(t, err)

	// Main-site default: AllowPrivateHosts=true, proxy isolation (shared across accounts).
	upstream, ok := NewHTTPUpstream(&config.Config{
		Gateway: config.GatewayConfig{
			ConnectionPoolIsolation: config.ConnectionPoolIsolationProxy,
		},
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{
				Enabled:           false,
				AllowPrivateHosts: true,
			},
		},
	}).(*httpUpstreamService)
	require.True(t, ok)

	// 1. Unmarked main-site request opens a keep-alive TCP connection to 127.0.0.1 and leaves it idle.
	plainReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1:"+serverURL.Port()+"/warm", nil)
	require.NoError(t, err)
	resp, err := upstream.Do(plainReq, "", 1, 1)
	require.NoError(t, err)
	_, _ = io.Copy(io.Discard, resp.Body)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, int64(1), hits.Load())

	// 2. Marked PublicHostsOnly request MUST acquire an isolated transport/client entry and NEVER share the unmarked pool.
	unmarkedEntry, err := upstream.getClientEntryWithPolicy("", 1, 1, service.HTTPUpstreamProfileDefault, false, false, "", false)
	require.NoError(t, err)
	publicEntry, err := upstream.getClientEntryWithPolicy("", 1, 1, service.HTTPUpstreamProfileDefault, false, false, "", true)
	require.NoError(t, err)
	require.NotSame(t, unmarkedEntry, publicEntry, "public-only requests must not share client entry with unmarked requests")
	require.NotSame(t, unmarkedEntry.client.Transport, publicEntry.client.Transport, "public-only requests must not share idle Transport pool")

	// Same isolation holds for TLS fingerprint pools.
	profile := &tlsfingerprint.Profile{Name: "pool-iso-tls"}
	unmarkedTLS, err := upstream.getClientEntryWithTLSPolicy("", 1, 1, profile, service.HTTPUpstreamProfileDefault, false, false, false)
	require.NoError(t, err)
	publicTLS, err := upstream.getClientEntryWithTLSPolicy("", 1, 1, profile, service.HTTPUpstreamProfileDefault, false, false, true)
	require.NoError(t, err)
	require.NotSame(t, unmarkedTLS, publicTLS, "public-only TLS requests must not share client entry with unmarked TLS requests")
	require.NotSame(t, unmarkedTLS.client.Transport, publicTLS.client.Transport, "public-only TLS requests must not share idle Transport pool")

	// 3. Even if DNS rebinds between validateRequestHost (public) and dial (loopback),
	// a marked PublicHostsOnly request to an authority with an idle unmarked connection MUST fail closed.
	var lookups atomic.Int32
	rebindCtx := urlvalidator.WithResolver(service.WithHTTPUpstreamPublicHostsOnly(t.Context()), func(context.Context, string) ([]netip.Addr, error) {
		if lookups.Add(1) == 1 {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
		return []netip.Addr{netip.AddrFrom4([4]byte{127, 0, 0, 1})}, nil
	})
	rebindReq, err := http.NewRequestWithContext(rebindCtx, http.MethodGet, "http://rebind.pool.test:"+serverURL.Port()+"/v1/models", nil)
	require.NoError(t, err)
	resp, err = upstream.Do(rebindReq, "", 2, 1)
	require.Nil(t, resp)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.Equal(t, int64(1), hits.Load(), "marked request must never reach loopback")
}

func TestHTTPUpstream_RedirectChecker_EnforcesUpstreamAllowlistWhenEnabled(t *testing.T) {
	upstream, ok := NewHTTPUpstream(&config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{
				Enabled:           true,
				UpstreamHosts:     []string{"cdn.allowed.example", "*.images.example"},
				AllowPrivateHosts: false,
			},
		},
	}).(*httpUpstreamService)
	require.True(t, ok)

	publicCtx := urlvalidator.WithResolver(
		service.WithHTTPUpstreamPublicHostsOnly(t.Context()),
		func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		},
	)
	origin, err := http.NewRequestWithContext(publicCtx, http.MethodGet, "https://cdn.allowed.example/start", nil)
	require.NoError(t, err)

	// Redirect to public host outside UpstreamHosts must be rejected.
	outside, err := http.NewRequestWithContext(publicCtx, http.MethodGet, "https://evil.outside.example/img.png", nil)
	require.NoError(t, err)
	require.Error(t, upstream.redirectChecker(outside, []*http.Request{origin}))

	// Redirect to wildcard-matched allowlisted public host succeeds (and strips cross-origin credentials).
	inside, err := http.NewRequestWithContext(publicCtx, http.MethodGet, "https://a.images.example/img.png", nil)
	require.NoError(t, err)
	inside.Header.Set("Authorization", "Bearer test-key-must-not-leak")
	require.NoError(t, upstream.redirectChecker(inside, []*http.Request{origin}))
	require.Empty(t, inside.Header.Get("Authorization"))
}
