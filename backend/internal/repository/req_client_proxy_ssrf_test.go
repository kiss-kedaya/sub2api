package repository

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

func TestReqClientPoolAndClaudeOAuth_BlocksPrivateAndDNSRebindingProxyHop(t *testing.T) {
	sharedReqClients = sync.Map{}
	t.Cleanup(func() { sharedReqClients = sync.Map{} })

	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(localSrv.Close)

	factories := []struct {
		name  string
		build func(proxyURL string) (*req.Client, error)
	}{
		{
			name: "shared_req_client_default",
			build: func(proxyURL string) (*req.Client, error) {
				return getSharedReqClient(reqClientOptions{
					ProxyURL: proxyURL,
					Timeout:  5 * time.Second,
				})
			},
		},
		{
			name: "shared_req_client_impersonate_firefox",
			build: func(proxyURL string) (*req.Client, error) {
				return getSharedReqClient(reqClientOptions{
					ProxyURL:    proxyURL,
					Timeout:     5 * time.Second,
					Impersonate: true,
				})
			},
		},
		{
			name:  "claude_oauth_req_client",
			build: createReqClient,
		},
	}

	for _, f := range factories {
		t.Run(f.name+"_blocks_direct_loopback", func(t *testing.T) {
			client, err := f.build("")
			require.NoError(t, err)
			_, err = client.R().SetContext(context.Background()).Get(localSrv.URL)
			require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
		})

		for _, proxyURL := range []string{
			localSrv.URL,
			"http://10.254.0.10:8080",
			"http://169.254.169.254:8080",
			"socks5h://127.0.0.1:1080",
			"socks5://10.254.0.112:1080",
		} {
			t.Run(f.name+"_blocks_literal_"+proxyURL, func(t *testing.T) {
				client, err := f.build(proxyURL)
				require.NoError(t, err)
				_, err = client.R().SetContext(context.Background()).Get("https://93.184.216.34/v1")
				require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
			})
		}

		for _, scheme := range []string{"http", "socks5h"} {
			t.Run(f.name+"_blocks_dns_rebinding_"+scheme, func(t *testing.T) {
				sharedReqClients = sync.Map{}
				client, err := f.build(scheme + "://rebind-req-proxy.example.com:1080")
				require.NoError(t, err)

				sentinel := errors.New("public proxy dial reached")
				restoreDial := urlvalidator.SetDialOutboundAddrForTest(func(ctx context.Context, _, addr string) (net.Conn, error) {
					deadline, hasDeadline := ctx.Deadline()
					require.True(t, hasDeadline, "req client dial must enforce <=10s deadline")
					require.LessOrEqual(t, time.Until(deadline), 10*time.Second+500*time.Millisecond)
					require.Equal(t, "93.184.216.34:1080", addr)
					return nil, sentinel
				})
				defer restoreDial()

				var lookups atomic.Int32
				ctx := urlvalidator.WithResolver(context.Background(), func(_ context.Context, host string) ([]netip.Addr, error) {
					if host == "rebind-req-proxy.example.com" {
						if lookups.Add(1) == 1 {
							return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
						}
						return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
					}
					return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
				})

				_, err1 := client.R().SetContext(ctx).Get("https://93.184.216.34/v1")
				require.ErrorIs(t, err1, sentinel)

				_, err2 := client.R().SetContext(ctx).Get("https://93.184.216.34/v1")
				require.ErrorIs(t, err2, urlvalidator.ErrOutboundTargetNotAllowed)
			})
		}
	}
}

func TestGetSharedReqClient_PublicOnlyPoolKeyIsolation(t *testing.T) {
	sharedReqClients = sync.Map{}
	t.Cleanup(func() { sharedReqClients = sync.Map{} })

	publicOpts := reqClientOptions{
		ProxyURL:          "http://proxy.local:8080",
		Timeout:           5 * time.Second,
		AllowPrivateHosts: false,
	}
	privateOpts := publicOpts
	privateOpts.AllowPrivateHosts = true

	require.Contains(t, buildReqClientKey(publicOpts), "|public_only")
	require.NotContains(t, buildReqClientKey(privateOpts), "|public_only")
	require.NotEqual(t, buildReqClientKey(publicOpts), buildReqClientKey(privateOpts))

	publicClient, err := getSharedReqClient(publicOpts)
	require.NoError(t, err)
	privateClient, err := getSharedReqClient(privateOpts)
	require.NoError(t, err)
	require.NotSame(t, publicClient, privateClient)
}

func TestGetSharedReqClient_ForceHTTP2DoesNotBypassSafeDialOnPublicOnly(t *testing.T) {
	sharedReqClients = sync.Map{}
	t.Cleanup(func() { sharedReqClients = sync.Map{} })

	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(localSrv.Close)

	// Public-only client with ForceHTTP2=true MUST NOT enable imroc/req's
	// internal/http2.Transport shortcut (which bypasses DialContext & Proxy).
	clientDirect, err := getSharedReqClient(reqClientOptions{
		Timeout:    5 * time.Second,
		ForceHTTP2: true,
	})
	require.NoError(t, err)
	require.Equal(t, "", forceHTTPVersion(t, clientDirect))
	_, err = clientDirect.R().SetContext(context.Background()).Get(localSrv.URL)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)

	clientProxied, err := getSharedReqClient(reqClientOptions{
		ProxyURL:   localSrv.URL,
		Timeout:    5 * time.Second,
		ForceHTTP2: true,
	})
	require.NoError(t, err)
	require.Equal(t, "", forceHTTPVersion(t, clientProxied))
	_, err = clientProxied.R().SetContext(context.Background()).Get("https://93.184.216.34/v1")
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
}

// withMockPublicReqServer exposes a local httptest.Server under a synthetic
// public IP literal (93.184.216.34:<port>) via the race-free package-private
// atomic.Pointer dialer factory AFTER real urlvalidator.ValidateOutboundHost
// checks, without weakening production SafeDialContext.
func withMockPublicReqServer(tb testing.TB, srv *httptest.Server) string {
	tb.Helper()
	parsed, err := url.Parse(srv.URL)
	require.NoError(tb, err)
	_, port, err := net.SplitHostPort(parsed.Host)
	require.NoError(tb, err)
	syntheticAddr := net.JoinHostPort("93.184.216.34", port)

	prev := reqClientSafeDialFactory.Load()
	factory := func() func(ctx context.Context, network, addr string) (net.Conn, error) {
		return func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr == syntheticAddr {
				if err := urlvalidator.ValidateOutboundHost(ctx, "93.184.216.34", false); err != nil {
					return nil, err
				}
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, parsed.Host)
			}
			if prev != nil && *prev != nil {
				return (*prev)()(ctx, network, addr)
			}
			return defaultReqClientSafeDial(ctx, network, addr)
		}
	}
	reqClientSafeDialFactory.Store(&factory)
	tb.Cleanup(func() { reqClientSafeDialFactory.Store(prev) })
	return "http://" + syntheticAddr
}
