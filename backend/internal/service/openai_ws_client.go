package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyurl"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyutil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/streamengine"
	openaiwsv2 "github.com/Wei-Shaw/sub2api/internal/service/openai_ws_v2"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	coderws "github.com/coder/websocket"
)

const openAIWSMessageReadLimitBytes int64 = streamengine.DefaultWSReadLimitBytes
const (
	openAIWSProxyTransportMaxIdleConns        = 128
	openAIWSProxyTransportMaxIdleConnsPerHost = 64
	openAIWSProxyTransportIdleConnTimeout     = 90 * time.Second
	openAIWSProxyClientCacheMaxEntries        = 256
	openAIWSProxyClientCacheIdleTTL           = 15 * time.Minute
)

type OpenAIWSTransportMetricsSnapshot struct {
	ProxyClientCacheHits   int64   `json:"proxy_client_cache_hits"`
	ProxyClientCacheMisses int64   `json:"proxy_client_cache_misses"`
	TransportReuseRatio    float64 `json:"transport_reuse_ratio"`
}

// openAIWSClientConn 抽象 WS 客户端连接，便于替换底层实现。
type openAIWSClientConn interface {
	WriteJSON(ctx context.Context, value any) error
	ReadMessage(ctx context.Context) ([]byte, error)
	Ping(ctx context.Context) error
	Close() error
}

func writeOpenAIWSJSON(ctx context.Context, conn openAIWSClientConn, value any) error {
	return streamengine.WriteWSRawOrJSON(ctx, conn, value, errOpenAIWSConnClosed)
}

// openAIWSIdlePingCapable is intentionally separate from openAIWSClientConn.
// A pool probe happens while no goroutine is reading an idle connection, which
// is not safe for every WebSocket implementation.
type openAIWSIdlePingCapable interface {
	SupportsIdlePingWithoutReader() bool
}

// openAIWSReaderLoopCapable 声明该实现的控制帧只在阻塞读期间被消费，
// 连接池需为其常驻一个读循环，否则空闲连接无法应答上游 ping。
type openAIWSReaderLoopCapable interface {
	RequiresReaderLoop() bool
}

// openAIWSUpstreamPingCounter 报告连接收到过多少个上游 ping 帧，用于核对读循环是否在应答保活。
type openAIWSUpstreamPingCounter interface {
	UpstreamPingCount() int64
}

// openAIWSForceCloser 不做关闭握手直接切断连接，用于对端已不响应的场景。
type openAIWSForceCloser interface {
	CloseNow() error
}

// openAIWSClientDialer 抽象 WS 建连器。
type openAIWSClientDialer interface {
	Dial(ctx context.Context, wsURL string, headers http.Header, proxyURL string) (openAIWSClientConn, int, http.Header, error)
}

type openAIWSTransportMetricsDialer interface {
	SnapshotTransportMetrics() OpenAIWSTransportMetricsSnapshot
}

func newDefaultOpenAIWSClientDialer() openAIWSClientDialer {
	return newOpenAIWSClientDialer(nil)
}

func newOpenAIWSClientDialer(cfg *config.Config) openAIWSClientDialer {
	return &coderOpenAIWSClientDialer{
		cfg:          cfg,
		proxyClients: make(map[string]*openAIWSProxyClientEntry),
	}
}

func disallowOpenAIWSRedirects(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

type coderOpenAIWSClientDialer struct {
	cfg                *config.Config
	directOnce         sync.Once
	directClient       *http.Client
	directPublicOnce   sync.Once
	directPublicClient *http.Client
	proxyMu            sync.Mutex
	proxyClients       map[string]*openAIWSProxyClientEntry
	proxyHits          atomic.Int64
	proxyMisses        atomic.Int64
}

func (d *coderOpenAIWSClientDialer) enforcePublicHostsOnly(ctx context.Context) bool {
	if HTTPUpstreamPublicHostsOnly(ctx) {
		return true
	}
	return d != nil && d.cfg != nil && !d.cfg.Security.URLAllowlist.AllowPrivateHosts
}

func (d *coderOpenAIWSClientDialer) directHTTPClient() *http.Client {
	d.directOnce.Do(func() {
		baseDial := (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext
		safeDial := urlvalidator.NewSafeDialContext(urlvalidator.OutboundPolicy{})
		transport := &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				if d.enforcePublicHostsOnly(ctx) {
					return safeDial(ctx, network, addr)
				}
				return baseDial(ctx, network, addr)
			},
			MaxIdleConns:        openAIWSProxyTransportMaxIdleConns,
			MaxIdleConnsPerHost: openAIWSProxyTransportMaxIdleConnsPerHost,
			IdleConnTimeout:     openAIWSProxyTransportIdleConnTimeout,
			TLSHandshakeTimeout: 10 * time.Second,
		}
		d.directClient = &http.Client{
			Transport:     transport,
			CheckRedirect: disallowOpenAIWSRedirects,
		}
	})
	return d.directClient
}

// directPublicHTTPClient returns an isolated direct client whose transport
// unconditionally dials via urlvalidator.NewSafeDialContext so public-only WS
// dials never share an idle connection pool with unrestricted dials.
func (d *coderOpenAIWSClientDialer) directPublicHTTPClient() *http.Client {
	d.directPublicOnce.Do(func() {
		transport := &http.Transport{
			Proxy:               nil,
			DialContext:         urlvalidator.NewSafeDialContext(urlvalidator.OutboundPolicy{}),
			MaxIdleConns:        openAIWSProxyTransportMaxIdleConns,
			MaxIdleConnsPerHost: openAIWSProxyTransportMaxIdleConnsPerHost,
			IdleConnTimeout:     openAIWSProxyTransportIdleConnTimeout,
			TLSHandshakeTimeout: 10 * time.Second,
		}
		d.directPublicClient = &http.Client{
			Transport:     transport,
			CheckRedirect: disallowOpenAIWSRedirects,
		}
	})
	return d.directPublicClient
}

// openAIWSHandshakeError keeps a bounded, non-logged HTTP error body so the
// Agent Identity recovery path can distinguish an invalid task from other
// 401 handshake failures.
type openAIWSHandshakeError struct {
	Body []byte
	Err  error
}

func (e *openAIWSHandshakeError) Error() string {
	if e == nil || e.Err == nil {
		return "openai ws handshake failed"
	}
	return e.Err.Error()
}

func (e *openAIWSHandshakeError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

type openAIWSProxyClientEntry struct {
	client           *http.Client
	lastUsedUnixNano int64
}

func (d *coderOpenAIWSClientDialer) Dial(
	ctx context.Context,
	wsURL string,
	headers http.Header,
	proxyURL string,
) (openAIWSClientConn, int, http.Header, error) {
	targetURL := strings.TrimSpace(wsURL)
	if targetURL == "" {
		return nil, 0, nil, errors.New("ws url is empty")
	}
	publicHostsOnly := d.enforcePublicHostsOnly(ctx)
	if publicHostsOnly {
		parsedTarget, err := url.Parse(targetURL)
		if err != nil || parsedTarget == nil || strings.TrimSpace(parsedTarget.Hostname()) == "" {
			return nil, 0, nil, urlvalidator.ErrOutboundTargetNotAllowed
		}
		switch strings.ToLower(strings.TrimSpace(parsedTarget.Scheme)) {
		case "ws", "wss", "http", "https":
		default:
			return nil, 0, nil, urlvalidator.ErrOutboundTargetNotAllowed
		}
		if err := urlvalidator.ValidateOutboundHost(ctx, parsedTarget.Hostname(), false); err != nil {
			return nil, 0, nil, err
		}
	}

	wrapped := streamengine.NewCoderWSConn(nil, errOpenAIWSConnClosed)
	var httpClient *http.Client
	if proxy := strings.TrimSpace(proxyURL); proxy != "" {
		proxyClient, err := d.proxyHTTPClientWithPolicy(proxy, publicHostsOnly)
		if err != nil {
			return nil, 0, nil, err
		}
		httpClient = proxyClient
	} else if publicHostsOnly {
		httpClient = d.directPublicHTTPClient()
	} else {
		httpClient = d.directHTTPClient()
	}
	opts := streamengine.NewWSDialOptions(headers, httpClient, wrapped.OnPingReceived)

	conn, resp, err := coderws.Dial(ctx, targetURL, opts)
	if err != nil {
		status := 0
		respHeaders := http.Header(nil)
		if resp != nil {
			status = resp.StatusCode
			respHeaders = cloneHeader(resp.Header)
		}
		var body []byte
		if resp != nil && resp.Body != nil {
			body, _ = io.ReadAll(io.LimitReader(resp.Body, 8<<10))
			_ = resp.Body.Close()
		}
		return nil, status, respHeaders, &openAIWSHandshakeError{Body: body, Err: err}
	}
	// coder/websocket 默认单消息读取上限为 32KB，Codex WS 事件（如 rate_limits/大 delta）
	// 可能超过该阈值，需显式提高上限，避免本地 read_fail(message too big)。
	conn.SetReadLimit(openAIWSMessageReadLimitBytes)
	respHeaders := http.Header(nil)
	if resp != nil {
		respHeaders = cloneHeader(resp.Header)
	}
	wrapped.SetConn(conn)
	return wrapped, 0, respHeaders, nil
}

func (d *coderOpenAIWSClientDialer) proxyHTTPClient(proxy string) (*http.Client, error) {
	return d.proxyHTTPClientWithPolicy(proxy, false)
}

func (d *coderOpenAIWSClientDialer) proxyHTTPClientWithPolicy(proxy string, publicHostsOnly bool) (*http.Client, error) {
	if d == nil {
		return nil, errors.New("openai ws dialer is nil")
	}
	normalizedProxy, parsedProxyURL, err := proxyurl.Parse(proxy)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy url: %w", err)
	}
	if normalizedProxy == "" || parsedProxyURL == nil {
		return nil, errors.New("proxy url is empty")
	}
	cacheKey := normalizedProxy
	if publicHostsOnly {
		cacheKey += "|public_only"
	}
	now := time.Now().UnixNano()

	d.proxyMu.Lock()
	defer d.proxyMu.Unlock()
	if entry, ok := d.proxyClients[cacheKey]; ok && entry != nil && entry.client != nil {
		entry.lastUsedUnixNano = now
		d.proxyHits.Add(1)
		return entry.client, nil
	}
	d.cleanupProxyClientsLocked(now)
	dialFn := (&net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext
	if publicHostsOnly {
		dialFn = urlvalidator.NewSafeDialContext(urlvalidator.OutboundPolicy{})
	}
	transport := &http.Transport{
		DialContext:         dialFn,
		MaxIdleConns:        openAIWSProxyTransportMaxIdleConns,
		MaxIdleConnsPerHost: openAIWSProxyTransportMaxIdleConnsPerHost,
		IdleConnTimeout:     openAIWSProxyTransportIdleConnTimeout,
		TLSHandshakeTimeout: 10 * time.Second,
		ForceAttemptHTTP2:   true,
	}
	if err := proxyutil.ConfigureTransportProxyWithDialer(transport, parsedProxyURL, dialFn); err != nil {
		return nil, fmt.Errorf("configure ws proxy transport: %w", err)
	}
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: disallowOpenAIWSRedirects,
	}
	d.proxyClients[cacheKey] = &openAIWSProxyClientEntry{
		client:           client,
		lastUsedUnixNano: now,
	}
	d.ensureProxyClientCapacityLocked()
	d.proxyMisses.Add(1)
	return client, nil
}

func (d *coderOpenAIWSClientDialer) cleanupProxyClientsLocked(nowUnixNano int64) {
	if d == nil || len(d.proxyClients) == 0 {
		return
	}
	idleTTL := openAIWSProxyClientCacheIdleTTL
	if idleTTL <= 0 {
		return
	}
	now := time.Unix(0, nowUnixNano)
	for key, entry := range d.proxyClients {
		if entry == nil || entry.client == nil {
			delete(d.proxyClients, key)
			continue
		}
		lastUsed := time.Unix(0, entry.lastUsedUnixNano)
		if now.Sub(lastUsed) > idleTTL {
			closeOpenAIWSProxyClient(entry.client)
			delete(d.proxyClients, key)
		}
	}
}

func (d *coderOpenAIWSClientDialer) ensureProxyClientCapacityLocked() {
	if d == nil {
		return
	}
	maxEntries := openAIWSProxyClientCacheMaxEntries
	if maxEntries <= 0 {
		return
	}
	for len(d.proxyClients) > maxEntries {
		var oldestKey string
		var oldestLastUsed int64
		hasOldest := false
		for key, entry := range d.proxyClients {
			lastUsed := int64(0)
			if entry != nil {
				lastUsed = entry.lastUsedUnixNano
			}
			if !hasOldest || lastUsed < oldestLastUsed {
				hasOldest = true
				oldestKey = key
				oldestLastUsed = lastUsed
			}
		}
		if !hasOldest {
			return
		}
		if entry := d.proxyClients[oldestKey]; entry != nil {
			closeOpenAIWSProxyClient(entry.client)
		}
		delete(d.proxyClients, oldestKey)
	}
}

func closeOpenAIWSProxyClient(client *http.Client) {
	if client == nil || client.Transport == nil {
		return
	}
	if transport, ok := client.Transport.(*http.Transport); ok && transport != nil {
		transport.CloseIdleConnections()
	}
}

func (d *coderOpenAIWSClientDialer) SnapshotTransportMetrics() OpenAIWSTransportMetricsSnapshot {
	if d == nil {
		return OpenAIWSTransportMetricsSnapshot{}
	}
	hits := d.proxyHits.Load()
	misses := d.proxyMisses.Load()
	total := hits + misses
	reuseRatio := 0.0
	if total > 0 {
		reuseRatio = float64(hits) / float64(total)
	}
	return OpenAIWSTransportMetricsSnapshot{
		ProxyClientCacheHits:   hits,
		ProxyClientCacheMisses: misses,
		TransportReuseRatio:    reuseRatio,
	}
}

type coderOpenAIWSClientConn = streamengine.CoderWSConn

var _ openaiwsv2.FrameConn = (*coderOpenAIWSClientConn)(nil)
