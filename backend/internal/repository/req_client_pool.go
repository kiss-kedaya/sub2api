package repository

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyurl"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyutil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/servertiming"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"

	"github.com/imroc/req/v3"
)

// reqClientOptions 定义 req 客户端的构建参数
type reqClientOptions struct {
	ProxyURL          string        // 代理 URL（支持 http/https/socks5）
	Timeout           time.Duration // 请求超时时间
	Impersonate       bool          // 是否模拟浏览器指纹（当前为 Firefox，Chrome 伪装会被 chatgpt.com 的 Cloudflare 质询）
	ForceHTTP2        bool          // 是否强制使用 HTTP/2
	AllowPrivateHosts bool          // 是否允许连接私网/回环地址（默认 false，强制公网 SafeDialContext 与 |public_only 池隔离）
}

const reqClientSafeDialTimeout = 10 * time.Second

var (
	defaultReqClientSafeDial = urlvalidator.NewSafeDialContext(urlvalidator.OutboundPolicy{
		AllowPrivate:      false,
		AllowInsecureHTTP: true,
	})
	// reqClientSafeDialFactory is a race-free package-private test hook allowing
	// unit tests to route synthetic public IPs (e.g. 93.184.216.34) to local
	// httptest listeners AFTER real urlvalidator.ValidateOutboundHost checks,
	// without weakening production SafeDialContext.
	reqClientSafeDialFactory atomic.Pointer[func() func(ctx context.Context, network, addr string) (net.Conn, error)]
)

func newReqClientSafeDialContext() func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if ctx == nil {
			ctx = context.Background()
		}
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, reqClientSafeDialTimeout)
			defer cancel()
		}
		if factory := reqClientSafeDialFactory.Load(); factory != nil && *factory != nil {
			return (*factory)()(ctx, network, addr)
		}
		return defaultReqClientSafeDial(ctx, network, addr)
	}
}

// configureReqClientProxyAndSafeDial wires proxyutil.ConfigureTransportProxyWithDialer
// and urlvalidator.NewSafeDialContext into an imroc/req client so both direct dials
// and proxy hops (HTTP(S) CONNECT and SOCKS5/SOCKS5H forward dialing) enforce the
// public-only SSRF & DNS-rebinding guard with a <= 10s dial deadline.
func configureReqClientProxyAndSafeDial(client *req.Client, rawProxyURL string, allowPrivateHosts bool) error {
	_, parsed, err := proxyurl.Parse(rawProxyURL)
	if err != nil {
		return err
	}

	var dialFn func(ctx context.Context, network, addr string) (net.Conn, error)
	if allowPrivateHosts {
		dialFn = (&net.Dialer{
			Timeout:   reqClientSafeDialTimeout,
			KeepAlive: 30 * time.Second,
		}).DialContext
	} else {
		dialFn = newReqClientSafeDialContext()
		client.SetRedirectPolicy(urlvalidator.NewRedirectGuard(urlvalidator.OutboundPolicy{
			AllowPrivate:      false,
			AllowInsecureHTTP: false,
		}))
	}

	if parsed != nil {
		bridge := &http.Transport{DialContext: dialFn}
		if err := proxyutil.ConfigureTransportProxyWithDialer(bridge, parsed, dialFn); err != nil {
			return err
		}
		client.SetProxy(bridge.Proxy)
		client.SetDial(bridge.DialContext)
		return nil
	}

	client.SetProxy(nil)
	client.SetDial(dialFn)
	return nil
}

// sharedReqClients 存储按配置参数缓存的 req 客户端实例
//
// 性能优化说明：
// 原实现在每次 OAuth 刷新时都创建新的 req.Client：
// 1. claude_oauth_service.go: 每次刷新创建新客户端
// 2. openai_oauth_service.go: 每次刷新创建新客户端
// 3. gemini_oauth_client.go: 每次刷新创建新客户端
//
// 新实现使用 sync.Map 缓存客户端：
// 1. 相同配置（代理+超时+模拟设置）复用同一客户端
// 2. 复用底层连接池，减少 TLS 握手开销
// 3. LoadOrStore 保证并发安全，避免重复创建
const maxSharedReqClients = 128

var (
	sharedReqClients        sync.Map
	sharedReqClientsOps     atomic.Uint64
	sharedReqClientsPruneMu sync.Mutex
)

func pruneSharedReqClients(keepKey string) {
	if !sharedReqClientsPruneMu.TryLock() {
		return
	}
	defer sharedReqClientsPruneMu.Unlock()
	kept := 0
	var evicted []*req.Client
	sharedReqClients.Range(func(k, v any) bool {
		if ks, ok := k.(string); ok && ks == keepKey {
			kept++
			return true
		}
		kept++
		if kept > maxSharedReqClients {
			sharedReqClients.Delete(k)
			if c, ok := v.(*req.Client); ok && c != nil {
				evicted = append(evicted, c)
			}
		}
		return true
	})
	for _, c := range evicted {
		c.GetClient().CloseIdleConnections()
	}
}

// getSharedReqClient 获取共享的 req 客户端实例
// 性能优化：相同配置复用同一客户端，避免重复创建
func getSharedReqClient(opts reqClientOptions) (*req.Client, error) {
	key := buildReqClientKey(opts)
	if cached, ok := sharedReqClients.Load(key); ok {
		if c, ok := cached.(*req.Client); ok {
			return c, nil
		}
	}

	client := req.C().SetTimeout(opts.Timeout)
	if opts.ForceHTTP2 && opts.AllowPrivateHosts {
		// imroc/req's EnableForceHTTP2 routes directly through internal/http2.Transport,
		// bypassing Transport.DialContext and Transport.Proxy. Never enable it on
		// public-only SSRF-guarded clients (HTTP/2 is still negotiated over ALPN via
		// the SafeDialContext + proxy bridge).
		client = client.EnableForceHTTP2()
	}
	if opts.Impersonate {
		// chatgpt.com 的 Cloudflare 会对 req 内置的 Chrome 伪装（UA 固定为 Chrome/120，
		// 与 sec-ch-ua 等 Client Hints 一起已明显过时）直接返回 403 cf-mitigated=challenge，
		// 导致 accounts/check、subscriptions、隐私设置等 backend-api 调用全部失败，
		// 订阅到期时间因此长期不更新（见 issue #4825）。Firefox 伪装的 UA/头部组合
		// 在同一出口 IP 下稳定通过，故改用 Firefox 指纹。
		client = client.ImpersonateFirefox()
	}
	if err := configureReqClientProxyAndSafeDial(client, opts.ProxyURL, opts.AllowPrivateHosts); err != nil {
		return nil, err
	}
	client = instrumentReqClient(client)

	actual, loaded := sharedReqClients.LoadOrStore(key, client)
	if !loaded && sharedReqClientsOps.Add(1)&31 == 0 {
		pruneSharedReqClients(key)
	}
	if c, ok := actual.(*req.Client); ok {
		return c, nil
	}
	return client, nil
}

func instrumentReqClient(client *req.Client) *req.Client {
	if client == nil {
		return nil
	}
	client.GetTransport().WrapRoundTripFunc(func(rt http.RoundTripper) req.HttpRoundTripFunc {
		timed := servertiming.WrapRoundTripper(rt)
		return timed.RoundTrip
	})
	return client
}

func buildReqClientKey(opts reqClientOptions) string {
	key := fmt.Sprintf("%s|%s|%t|%t",
		strings.TrimSpace(opts.ProxyURL),
		opts.Timeout.String(),
		opts.Impersonate,
		opts.ForceHTTP2,
	)
	if !opts.AllowPrivateHosts {
		key += "|public_only"
	}
	return key
}

// CreatePrivacyReqClient creates an HTTP client for OpenAI privacy settings API
// This is exported for use by OpenAIPrivacyService
// Uses Chrome TLS fingerprint impersonation to bypass Cloudflare checks
func CreatePrivacyReqClient(proxyURL string) (*req.Client, error) {
	return getSharedReqClient(reqClientOptions{
		ProxyURL:    proxyURL,
		Timeout:     30 * time.Second,
		Impersonate: true, // Enable browser TLS fingerprint impersonation (Firefox, see getSharedReqClient)
	})
}
