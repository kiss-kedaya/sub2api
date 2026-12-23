// Package httpclient 提供共享 HTTP 客户端池
//
// 性能优化说明：
// 原实现在多个服务中重复创建 http.Client：
// 1. proxy_probe_service.go: 每次探测创建新客户端
// 2. pricing_service.go: 每次请求创建新客户端
// 3. turnstile_service.go: 每次验证创建新客户端
// 4. github_release_service.go: 每次请求创建新客户端
// 5. claude_usage_service.go: 每次请求创建新客户端
//
// 新实现使用统一的客户端池：
// 1. 相同配置复用同一 http.Client 实例
// 2. 复用 Transport 连接池，减少 TCP/TLS 握手开销
// 3. 支持 HTTP/HTTPS/SOCKS5/SOCKS5H 代理
// 4. 代理配置失败时直接返回错误，不会回退到直连（避免 IP 关联风险）
package httpclient

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyurl"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyutil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/servertiming"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
)

// Transport 连接池默认配置
const (
	defaultMaxIdleConns        = 100              // 最大空闲连接数
	defaultMaxIdleConnsPerHost = 10               // 每个主机最大空闲连接数
	defaultIdleConnTimeout     = 45 * time.Second // 空闲连接超时时间（严格小于上游 Nginx/Cloudflare 常见的 60–65s 空闲断连阈值）
	defaultDialTimeout         = 5 * time.Second  // TCP 连接超时（含代理握手），代理不通时快速失败
	defaultTLSHandshakeTimeout = 5 * time.Second  // TLS 握手超时
	validatedHostTTL           = 30 * time.Second // DNS Rebinding 校验缓存 TTL
	maxSharedClients           = 256              // sharedClients 最大缓存客户端数（LRU 淘汰并回收空闲连接）
	maxValidatedHosts          = 4096             // validatedTransport.validatedHosts 最大缓存主机数（有界 LRU）
)

// Options 定义共享 HTTP 客户端的构建参数
type Options struct {
	ProxyURL              string        // 代理 URL（支持 http/https/socks5/socks5h）
	Timeout               time.Duration // 请求总超时时间
	ResponseHeaderTimeout time.Duration // 等待响应头超时时间
	InsecureSkipVerify    bool          // 是否跳过 TLS 证书验证（已禁用，不允许设置为 true）
	ValidateResolvedIP    bool          // 是否校验解析后的 IP（防止 DNS Rebinding）
	AllowPrivateHosts     bool          // 允许私有地址解析（与 ValidateResolvedIP 一起使用）
	AllowPrivateProxy     bool          // 仅允许代理服务器地址解析到私有/回环地址，仍保留目标 URL 的公网校验与重定向守卫

	// 可选的连接池参数（不设置则使用默认值）
	MaxIdleConns        int // 最大空闲连接总数（默认 100）
	MaxIdleConnsPerHost int // 每主机最大空闲连接（默认 10）
	MaxConnsPerHost     int // 每主机最大连接数（默认 0 无限制）
}

type sharedClientEntry struct {
	key    string
	client *http.Client
}

// sharedClientPool 是带容量上限的 LRU 客户端缓存池，防止异常配置或动态代理导致内存与连接泄漏。
type sharedClientPool struct {
	mu         sync.Mutex
	maxEntries int
	entries    map[string]*list.Element
	order      *list.List // front = most recently used, back = least recently used
}

func newSharedClientPool(maxEntries int) *sharedClientPool {
	if maxEntries <= 0 {
		maxEntries = maxSharedClients
	}
	return &sharedClientPool{
		maxEntries: maxEntries,
		entries:    make(map[string]*list.Element, maxEntries),
		order:      list.New(),
	}
}

// Load 检查 key 是否存在于缓存中（不修改 LRU 顺序，便于测试断言）。
func (p *sharedClientPool) Load(key string) (*http.Client, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	elem, ok := p.entries[key]
	if !ok {
		return nil, false
	}
	entry, ok := elem.Value.(*sharedClientEntry)
	if !ok || entry == nil {
		p.order.Remove(elem)
		delete(p.entries, key)
		return nil, false
	}
	return entry.client, true
}

// Get 查找缓存客户端并刷新其 LRU 活跃位置。
func (p *sharedClientPool) Get(key string) (*http.Client, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	elem, ok := p.entries[key]
	if !ok {
		return nil, false
	}
	entry, ok := elem.Value.(*sharedClientEntry)
	if !ok || entry == nil {
		p.order.Remove(elem)
		delete(p.entries, key)
		return nil, false
	}
	p.order.MoveToFront(elem)
	return entry.client, true
}

// GetOrStore 原子获取或写入客户端，超限时淘汰最久未使用的客户端并返回以便锁外回收空闲连接。
func (p *sharedClientPool) GetOrStore(key string, client *http.Client) (actual *http.Client, stored bool, evicted []*http.Client) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if elem, ok := p.entries[key]; ok {
		if entry, valid := elem.Value.(*sharedClientEntry); valid && entry != nil {
			p.order.MoveToFront(elem)
			return entry.client, false, nil
		}
		p.order.Remove(elem)
		delete(p.entries, key)
	}
	elem := p.order.PushFront(&sharedClientEntry{key: key, client: client})
	p.entries[key] = elem
	for p.order.Len() > p.maxEntries {
		back := p.order.Back()
		if back == nil {
			break
		}
		p.order.Remove(back)
		if ev, ok := back.Value.(*sharedClientEntry); ok && ev != nil {
			delete(p.entries, ev.key)
			evicted = append(evicted, ev.client)
		}
	}
	return client, true, evicted
}

// Delete 从缓存池中移除指定 key。
func (p *sharedClientPool) Delete(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if elem, ok := p.entries[key]; ok {
		p.order.Remove(elem)
		delete(p.entries, key)
	}
}

// Len 返回当前缓存池中的客户端数量。
func (p *sharedClientPool) Len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.order.Len()
}

// sharedClients 存储按配置参数缓存的 http.Client 实例（有界 LRU，上限 maxSharedClients）
var sharedClients = newSharedClientPool(maxSharedClients)

// 允许测试替换校验函数；为 nil 时使用带 context 解析器的 ValidateOutboundHost。
var validateResolvedIP func(host string) error

// GetClient 返回共享的 HTTP 客户端实例
// 性能优化：相同配置复用同一客户端，避免重复创建 Transport
// 安全说明：代理配置失败时直接返回错误，不会回退到直连，避免 IP 关联风险
func GetClient(opts Options) (*http.Client, error) {
	key := buildClientKey(opts)
	if client, ok := sharedClients.Get(key); ok {
		return client, nil
	}

	client, err := buildClient(opts)
	if err != nil {
		return nil, err
	}

	actual, stored, evicted := sharedClients.GetOrStore(key, client)
	if !stored {
		client.CloseIdleConnections()
	}
	for _, ev := range evicted {
		if ev != nil {
			ev.CloseIdleConnections()
		}
	}
	return actual, nil
}

// NewClient creates a short-lived non-pooled HTTP client without caching it in
// sharedClients. Use this for untrusted/unpersisted proxy probes (such as
// subsite test-preview) so credential-bearing proxy URLs are never permanently
// retained in process memory. Callers should defer client.CloseIdleConnections().
func NewClient(opts Options) (*http.Client, error) {
	return buildClient(opts)
}

func buildClient(opts Options) (*http.Client, error) {
	transport, err := buildTransport(opts)
	if err != nil {
		return nil, err
	}

	var rt http.RoundTripper = transport
	// 直连且启用 ValidateResolvedIP 时已在 buildTransport 将 DialContext 绑定为
	// urlvalidator.NewSafeDialContext，每次建连实时校验目标 IP，消除 30s DNS Rebinding 窗口；
	// 仅在经由代理转发且本地无法拦截远端解析 IP 时保留 RoundTrip 预检。
	if opts.ValidateResolvedIP && !opts.AllowPrivateHosts && strings.TrimSpace(opts.ProxyURL) != "" {
		rt = newValidatedTransport(transport)
	}
	rt = servertiming.WrapRoundTripper(rt)
	client := &http.Client{
		Transport: &pooledTransport{RoundTripper: rt, transport: transport},
		Timeout:   opts.Timeout,
	}
	if opts.ValidateResolvedIP && !opts.AllowPrivateHosts {
		client.CheckRedirect = urlvalidator.NewRedirectGuard(urlvalidator.OutboundPolicy{
			AllowPrivate:      false,
			AllowInsecureHTTP: true,
		})
	}
	return client, nil
}

// pooledTransport 保留包装后的请求链路，并将空闲连接清理交给原始连接池。
// 当复用的空闲 keep-alive 连接已被服务端提前关闭并触发 Go 标准库
// errServerClosedIdle 时，对可安全重放的请求仅原地重试 1 次。
type pooledTransport struct {
	http.RoundTripper
	transport *http.Transport
}

func (t *pooledTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	hadBody := req != nil && req.Body != nil && req.Body != http.NoBody
	var origEmptyBody io.ReadCloser
	if req != nil && !hadBody {
		origEmptyBody = req.Body
	}
	canReplay := CanReplayRequestBody(req)

	resp, err := t.RoundTripper.RoundTrip(req)
	if err == nil || !canReplay || !IsServerClosedIdleError(err) {
		return resp, err
	}
	retryReq, _, ok := CloneRequestForIdleConnRetry(req, origEmptyBody, hadBody)
	if !ok {
		return resp, err
	}
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	return t.RoundTripper.RoundTrip(retryReq)
}

func (t *pooledTransport) CloseIdleConnections() {
	t.transport.CloseIdleConnections()
}

func buildTransport(opts Options) (*http.Transport, error) {
	// 使用自定义值或默认值
	maxIdleConns := opts.MaxIdleConns
	if maxIdleConns <= 0 {
		maxIdleConns = defaultMaxIdleConns
	}
	maxIdleConnsPerHost := opts.MaxIdleConnsPerHost
	if maxIdleConnsPerHost <= 0 {
		maxIdleConnsPerHost = defaultMaxIdleConnsPerHost
	}

	baseDialer := &net.Dialer{
		Timeout: defaultDialTimeout,
	}
	dialContext := baseDialer.DialContext
	hasProxy := strings.TrimSpace(opts.ProxyURL) != ""
	var proxyDialer func(ctx context.Context, network, addr string) (net.Conn, error)
	if opts.ValidateResolvedIP && !opts.AllowPrivateHosts {
		safeDial := urlvalidator.NewSafeDialContext(urlvalidator.OutboundPolicy{
			AllowPrivate:      false,
			AllowInsecureHTTP: true,
		}, baseDialer)
		// AllowPrivateProxy relaxes only the proxy-hop dialer (when a proxy is configured);
		// target URL validation via validatedTransport and CheckRedirect remain enforced.
		if !hasProxy || !opts.AllowPrivateProxy {
			dialContext = safeDial
			proxyDialer = safeDial
		}
	}

	transport := &http.Transport{
		DialContext:           dialContext,
		TLSHandshakeTimeout:   defaultTLSHandshakeTimeout,
		MaxIdleConns:          maxIdleConns,
		MaxIdleConnsPerHost:   maxIdleConnsPerHost,
		MaxConnsPerHost:       opts.MaxConnsPerHost, // 0 表示无限制
		IdleConnTimeout:       defaultIdleConnTimeout,
		ResponseHeaderTimeout: opts.ResponseHeaderTimeout,
	}

	if opts.InsecureSkipVerify {
		// 安全要求：禁止跳过证书验证，避免中间人攻击。
		return nil, fmt.Errorf("insecure_skip_verify is not allowed; install a trusted certificate instead")
	}

	_, parsed, err := proxyurl.Parse(opts.ProxyURL)
	if err != nil {
		return nil, err
	}
	if parsed == nil {
		return transport, nil
	}

	if err := proxyutil.ConfigureTransportProxyWithDialer(transport, parsed, proxyDialer); err != nil {
		return nil, err
	}

	return transport, nil
}

func buildClientKey(opts Options) string {
	// 对代理 URL 做 SHA-256 摘要，避免含明文凭据的代理地址作为 map key 长期驻留内存或 heap profile。
	proxyDigest := ""
	if trimmedProxy := strings.TrimSpace(opts.ProxyURL); trimmedProxy != "" {
		sum := sha256.Sum256([]byte(trimmedProxy))
		proxyDigest = hex.EncodeToString(sum[:])
	}
	return fmt.Sprintf("%s|%s|%s|%t|%t|%t|%t|%d|%d|%d",
		proxyDigest,
		opts.Timeout.String(),
		opts.ResponseHeaderTimeout.String(),
		opts.InsecureSkipVerify,
		opts.ValidateResolvedIP,
		opts.AllowPrivateHosts,
		opts.AllowPrivateProxy,
		opts.MaxIdleConns,
		opts.MaxIdleConnsPerHost,
		opts.MaxConnsPerHost,
	)
}

type validatedHostEntry struct {
	host     string
	expireAt time.Time
}

type validatedHostCache struct {
	mu         sync.Mutex
	maxEntries int
	entries    map[string]*list.Element
	order      *list.List // front = most recently used, back = least recently used
}

func newValidatedHostCache(maxEntries int) *validatedHostCache {
	if maxEntries <= 0 {
		maxEntries = maxValidatedHosts
	}
	return &validatedHostCache{
		maxEntries: maxEntries,
		entries:    make(map[string]*list.Element),
		order:      list.New(),
	}
}

func (c *validatedHostCache) isValid(host string, now time.Time) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.entries[host]
	if !ok {
		return false
	}
	entry, ok := elem.Value.(*validatedHostEntry)
	if !ok || entry == nil {
		c.order.Remove(elem)
		delete(c.entries, host)
		return false
	}
	if now.Before(entry.expireAt) {
		c.order.MoveToFront(elem)
		return true
	}
	c.order.Remove(elem)
	delete(c.entries, host)
	return false
}

func (c *validatedHostCache) store(host string, expireAt time.Time) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.entries[host]; ok {
		if entry, valid := elem.Value.(*validatedHostEntry); valid && entry != nil {
			entry.expireAt = expireAt
			c.order.MoveToFront(elem)
			return
		}
		c.order.Remove(elem)
		delete(c.entries, host)
	}
	elem := c.order.PushFront(&validatedHostEntry{host: host, expireAt: expireAt})
	c.entries[host] = elem
	for c.order.Len() > c.maxEntries {
		back := c.order.Back()
		if back == nil {
			break
		}
		c.order.Remove(back)
		if ev, ok := back.Value.(*validatedHostEntry); ok && ev != nil {
			delete(c.entries, ev.host)
		}
	}
}

func (c *validatedHostCache) len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}

type validatedTransport struct {
	base           http.RoundTripper
	validatedHosts *validatedHostCache
	now            func() time.Time
}

func newValidatedTransport(base http.RoundTripper) *validatedTransport {
	return &validatedTransport{
		base:           base,
		validatedHosts: newValidatedHostCache(maxValidatedHosts),
		now:            time.Now,
	}
}

func (t *validatedTransport) isValidatedHost(host string, now time.Time) bool {
	if t == nil || t.validatedHosts == nil {
		return false
	}
	return t.validatedHosts.isValid(host, now)
}

func (t *validatedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req != nil && req.URL != nil {
		host := strings.ToLower(strings.TrimSpace(req.URL.Hostname()))
		if host != "" {
			now := time.Now()
			if t != nil && t.now != nil {
				now = t.now()
			}
			if !t.isValidatedHost(host, now) {
				var err error
				if validateResolvedIP != nil {
					err = validateResolvedIP(host)
				} else {
					err = urlvalidator.ValidateOutboundHost(req.Context(), host, false)
				}
				if err != nil {
					return nil, err
				}
				if t != nil && t.validatedHosts != nil {
					t.validatedHosts.store(host, now.Add(validatedHostTTL))
				}
			}
		}
	}
	if t == nil || t.base == nil {
		return nil, fmt.Errorf("validated transport base is nil")
	}
	return t.base.RoundTrip(req)
}
