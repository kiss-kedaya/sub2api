package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

func TestCoderOpenAIWSClientDialer_ProxyHTTPClientReuse(t *testing.T) {
	dialer := newDefaultOpenAIWSClientDialer()
	impl, ok := dialer.(*coderOpenAIWSClientDialer)
	require.True(t, ok)

	c1, err := impl.proxyHTTPClient("http://127.0.0.1:8080")
	require.NoError(t, err)
	c2, err := impl.proxyHTTPClient("http://127.0.0.1:8080")
	require.NoError(t, err)
	require.Same(t, c1, c2, "同一代理地址应复用同一个 HTTP 客户端")

	c3, err := impl.proxyHTTPClient("http://127.0.0.1:8081")
	require.NoError(t, err)
	require.NotSame(t, c1, c3, "不同代理地址应分离客户端")
}

func TestCoderOpenAIWSClientDialer_ProxyHTTPClientInvalidURL(t *testing.T) {
	dialer := newDefaultOpenAIWSClientDialer()
	impl, ok := dialer.(*coderOpenAIWSClientDialer)
	require.True(t, ok)

	_, err := impl.proxyHTTPClient("://bad")
	require.Error(t, err)
}

func TestCoderOpenAIWSClientDialer_TransportMetricsSnapshot(t *testing.T) {
	dialer := newDefaultOpenAIWSClientDialer()
	impl, ok := dialer.(*coderOpenAIWSClientDialer)
	require.True(t, ok)

	_, err := impl.proxyHTTPClient("http://127.0.0.1:18080")
	require.NoError(t, err)
	_, err = impl.proxyHTTPClient("http://127.0.0.1:18080")
	require.NoError(t, err)
	_, err = impl.proxyHTTPClient("http://127.0.0.1:18081")
	require.NoError(t, err)

	snapshot := impl.SnapshotTransportMetrics()
	require.Equal(t, int64(1), snapshot.ProxyClientCacheHits)
	require.Equal(t, int64(2), snapshot.ProxyClientCacheMisses)
	require.InDelta(t, 1.0/3.0, snapshot.TransportReuseRatio, 0.0001)
}

func TestCoderOpenAIWSClientDialer_ProxyClientCacheCapacity(t *testing.T) {
	dialer := newDefaultOpenAIWSClientDialer()
	impl, ok := dialer.(*coderOpenAIWSClientDialer)
	require.True(t, ok)

	total := openAIWSProxyClientCacheMaxEntries + 32
	for i := 0; i < total; i++ {
		_, err := impl.proxyHTTPClient(fmt.Sprintf("http://127.0.0.1:%d", 20000+i))
		require.NoError(t, err)
	}

	impl.proxyMu.Lock()
	cacheSize := len(impl.proxyClients)
	impl.proxyMu.Unlock()

	require.LessOrEqual(t, cacheSize, openAIWSProxyClientCacheMaxEntries, "代理客户端缓存应受容量上限约束")
}

func TestCoderOpenAIWSClientDialer_ProxyClientCacheIdleTTL(t *testing.T) {
	dialer := newDefaultOpenAIWSClientDialer()
	impl, ok := dialer.(*coderOpenAIWSClientDialer)
	require.True(t, ok)

	oldProxy := "http://127.0.0.1:28080"
	_, err := impl.proxyHTTPClient(oldProxy)
	require.NoError(t, err)

	impl.proxyMu.Lock()
	oldEntry := impl.proxyClients[oldProxy]
	require.NotNil(t, oldEntry)
	oldEntry.lastUsedUnixNano = time.Now().Add(-openAIWSProxyClientCacheIdleTTL - time.Minute).UnixNano()
	impl.proxyMu.Unlock()

	// 触发一次新的代理获取，驱动 TTL 清理。
	_, err = impl.proxyHTTPClient("http://127.0.0.1:28081")
	require.NoError(t, err)

	impl.proxyMu.Lock()
	_, exists := impl.proxyClients[oldProxy]
	impl.proxyMu.Unlock()

	require.False(t, exists, "超过空闲 TTL 的代理客户端应被回收")
}

func TestCoderOpenAIWSClientDialer_ProxyTransportTLSHandshakeTimeout(t *testing.T) {
	dialer := newDefaultOpenAIWSClientDialer()
	impl, ok := dialer.(*coderOpenAIWSClientDialer)
	require.True(t, ok)

	client, err := impl.proxyHTTPClient("http://127.0.0.1:38080")
	require.NoError(t, err)
	require.NotNil(t, client)

	transport, ok := client.Transport.(*http.Transport)
	require.True(t, ok)
	require.NotNil(t, transport)
	require.Equal(t, 10*time.Second, transport.TLSHandshakeTimeout)
}

func TestCoderOpenAIWSClientConn_DoesNotSupportIdlePingWithoutReader(t *testing.T) {
	require.False(t, (&coderOpenAIWSClientConn{}).SupportsIdlePingWithoutReader())
}

func TestCoderOpenAIWSClientDialer_DirectClientNeverDefaultAndBlocksRedirects(t *testing.T) {
	dialer := newDefaultOpenAIWSClientDialer()
	impl, ok := dialer.(*coderOpenAIWSClientDialer)
	require.True(t, ok)

	direct := impl.directHTTPClient()
	require.NotNil(t, direct)
	require.NotSame(t, http.DefaultClient, direct)
	require.NotNil(t, direct.CheckRedirect)
	require.ErrorIs(t, direct.CheckRedirect(&http.Request{}, nil), http.ErrUseLastResponse)

	proxyClient, err := impl.proxyHTTPClient("http://127.0.0.1:38081")
	require.NoError(t, err)
	require.NotNil(t, proxyClient.CheckRedirect)
	require.ErrorIs(t, proxyClient.CheckRedirect(&http.Request{}, nil), http.ErrUseLastResponse)

	// End-to-end: a 302 redirect during WebSocket handshake MUST NOT be followed.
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

	wsURL := "ws" + strings.TrimPrefix(redirector.URL, "http")
	conn, status, _, dialErr := dialer.Dial(context.Background(), wsURL, nil, "")
	require.Nil(t, conn)
	require.Error(t, dialErr)
	require.Equal(t, http.StatusFound, status)
	require.Zero(t, targetHits.Load(), "WS dialer must never follow 3xx redirects")
}

func TestCoderOpenAIWSClientDialer_PublicHostsOnlyAndAllowPrivateHostsFalseBlocksLoopback(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusUpgradeRequired)
	}))
	t.Cleanup(srv.Close)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	// 1. Marked WithHTTPUpstreamPublicHostsOnly must reject loopback before connecting.
	defaultDialer := newOpenAIWSClientDialer(&config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true},
		},
	})
	conn, _, _, err := defaultDialer.Dial(WithHTTPUpstreamPublicHostsOnly(context.Background()), wsURL, nil, "")
	require.Nil(t, conn)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.Zero(t, hits.Load())

	// 2. AllowPrivateHosts: false rejects loopback even without context marker.
	strictDialer := newOpenAIWSClientDialer(&config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: false},
		},
	})
	conn, _, _, err = strictDialer.Dial(context.Background(), wsURL, nil, "")
	require.Nil(t, conn)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.Zero(t, hits.Load())

	// 3. Control: AllowPrivateHosts: true with unmarked ctx reaches loopback listener.
	conn, status, _, err := defaultDialer.Dial(context.Background(), wsURL, nil, "")
	require.Nil(t, conn)
	require.Error(t, err)
	require.Equal(t, http.StatusUpgradeRequired, status)
	require.Equal(t, int64(1), hits.Load())
}

func TestCoderOpenAIWSClientDialer_IsolatesPublicDirectPoolAndRejectsBadScheme(t *testing.T) {
	dialer, ok := newOpenAIWSClientDialer(&config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true},
		},
	}).(*coderOpenAIWSClientDialer)
	require.True(t, ok)

	normalClient := dialer.directHTTPClient()
	publicClient := dialer.directPublicHTTPClient()
	require.NotNil(t, normalClient)
	require.NotNil(t, publicClient)
	require.NotSame(t, normalClient, publicClient, "public-only WS client must be isolated from unrestricted client")
	require.NotSame(t, normalClient.Transport, publicClient.Transport, "public-only WS transport must not share idle pool")

	conn, _, _, err := dialer.Dial(WithHTTPUpstreamPublicHostsOnly(context.Background()), "file:///etc/passwd", nil, "")
	require.Nil(t, conn)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
}
