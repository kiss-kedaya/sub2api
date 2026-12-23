package urlvalidator

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyurl"
	"golang.org/x/net/proxy"
	"golang.org/x/sync/singleflight"
)

// 管理面出站目标的统一校验。此前各入口（备份 S3 / 图床 / 风控 / 审计节点 /
// 上游渠道站点）各写一套：有的只做 url.Parse，有的看私网标志，有的在
// 注释里明确「允许私网」。口径分散本身就是 SSRF 入口的来源，这里收成一处。
//
// 校验分三层，缺一不可：
//  1. 语法与字面量：scheme/port 合法，字面量私网、localhost 直接拒绝；
//  2. 解析：域名必须解析到公网地址（DNS 失败/超时一律按拒绝处理）；
//  3. 连接与重定向：真正 connect 之前按「即将连接的那个 IP」再校验一次，
//     并禁止 3xx 跳到私网，堵住 DNS rebinding 与重定向绕过。
//
// 所有拒绝都返回 ErrOutboundTargetNotAllowed（文案固定），绝不回显解析结果：
// 否则「解析失败」与「解析到内网」的差异会变成内网存在性预言机。

// ErrOutboundTargetNotAllowed 表示目标未通过出站安全策略。
// 对外只给一句固定文案，细节不外露。
var ErrOutboundTargetNotAllowed = errors.New("outbound target is not allowed")

// ErrOutboundDNSLookupFailed 表示目标域名 DNS 解析失败（NXDOMAIN / SERVFAIL / 空结果）。
// 始终与 ErrOutboundTargetNotAllowed 一同包装返回，保证既有 SSRF 守卫仍按拒绝处理，
// 同时允许上层调用方区分「域名尚未解析」与「解析到禁止的私网/保留地址」。
var ErrOutboundDNSLookupFailed = errors.New("outbound dns lookup failed")

// OutboundPolicy 描述一次出站校验的放行范围。
type OutboundPolicy struct {
	// AllowPrivate 显式允许私网/环回目标。默认 false；只有管理员显式打开
	// 对应开关（如审计节点的 allow_private_endpoints）时才为 true。
	AllowPrivate bool
	// AllowInsecureHTTP 是否允许 http。与既有的
	// security.url_allowlist.allow_insecure_http 语义一致。
	AllowInsecureHTTP bool
}

const (
	outboundResolveTimeout     = 5 * time.Second
	outboundDialTimeout        = 5 * time.Second
	outboundFallbackDelay      = 300 * time.Millisecond
	outboundMaxRedirects       = 5
	outboundDNSCacheTTL        = 15 * time.Second
	outboundDNSCacheMaxEntries = 2048
)

// resolveOutboundHost 是测试可替换的解析入口；生产默认用系统解析器。
//
// 它只能通过 SetResolveOutboundHostForTest 在测试里整体替换，替换是
// 进程级全局状态。测试用注入版（WithResolver）从下面 contextResolver
// 取值，不改这里，因此可继续 t.Parallel()。
var (
	resolveOutboundHostMu sync.RWMutex
	resolveOutboundHost   = systemResolveOutboundHost
)

type validatedHostCacheEntry struct {
	host      string
	addrs     []netip.Addr
	expiresAt time.Time
	prev      *validatedHostCacheEntry
	next      *validatedHostCacheEntry
}

// outboundHostDNSCache 缓存短 TTL 内已通过公网校验的域名解析结果，并通过 singleflight
// 合并并发 DNS 查询，避免高 RPM 保活连接场景下每次请求重复触发 UDP DNS 解析。
//
// 安全不变量：
//   - 仅缓存非空且全部解析 IP 均通过 IsPublicResolvedIP 的结果；私网/保留段/DNS 失败永不缓存并立即驱逐旧条目。
//   - 命中缓存时再次内存校验所有缓存 IP 均合法（零分配纵深防御）。
//   - 仅用于请求前主机校验（ValidateOutboundHost / ValidateOutboundURL）；
//     建连拨号（safeOutboundDialContext）始终实时解析并校验，不读缓存，失败时主动驱逐缓存条目，阻断 DNS rebinding。
//   - 当 ctx 携带 WithResolver 自定义解析器时绕过全局缓存，保持并行单测隔离。
type outboundHostDNSCache struct {
	mu         sync.RWMutex
	entries    map[string]*validatedHostCacheEntry
	head       *validatedHostCacheEntry // 最新写入（最晚过期）
	tail       *validatedHostCacheEntry // 最早写入（最早过期）
	maxEntries int
	ttl        time.Duration
	nowFn      func() time.Time
	sf         singleflight.Group
	generation atomic.Uint64
}

func newOutboundHostDNSCache(ttl time.Duration, maxEntries int) *outboundHostDNSCache {
	return &outboundHostDNSCache{
		entries:    make(map[string]*validatedHostCacheEntry),
		maxEntries: maxEntries,
		ttl:        ttl,
		nowFn:      time.Now,
	}
}

var defaultOutboundHostCache = newOutboundHostDNSCache(outboundDNSCacheTTL, outboundDNSCacheMaxEntries)

func (c *outboundHostDNSCache) now() time.Time {
	if c.nowFn != nil {
		return c.nowFn()
	}
	return time.Now()
}

func allPublicResolvedIPs(addrs []netip.Addr) bool {
	if len(addrs) == 0 {
		return false
	}
	for _, addr := range addrs {
		if !IsPublicResolvedIP(addr) {
			return false
		}
	}
	return true
}

func (c *outboundHostDNSCache) pushFrontLocked(entry *validatedHostCacheEntry) {
	entry.prev = nil
	entry.next = c.head
	if c.head != nil {
		c.head.prev = entry
	} else {
		c.tail = entry
	}
	c.head = entry
}

func (c *outboundHostDNSCache) unlinkLocked(entry *validatedHostCacheEntry) {
	if entry.prev != nil {
		entry.prev.next = entry.next
	} else {
		c.head = entry.next
	}
	if entry.next != nil {
		entry.next.prev = entry.prev
	} else {
		c.tail = entry.prev
	}
	entry.prev = nil
	entry.next = nil
}

func (c *outboundHostDNSCache) getValidated(host string) bool {
	now := c.now()
	c.mu.RLock()
	entry, ok := c.entries[host]
	if !ok || !now.Before(entry.expiresAt) || len(entry.addrs) == 0 {
		c.mu.RUnlock()
		return false
	}
	addrs := entry.addrs
	c.mu.RUnlock()
	return allPublicResolvedIPs(addrs)
}

func (c *outboundHostDNSCache) putValidated(host string, addrs []netip.Addr, expectedGen uint64) {
	if c.ttl <= 0 || c.maxEntries <= 0 || !allPublicResolvedIPs(addrs) {
		return
	}
	snapshot := make([]netip.Addr, len(addrs))
	copy(snapshot, addrs)

	now := c.now()
	expiresAt := now.Add(c.ttl)

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.generation.Load() != expectedGen {
		return
	}
	if c.entries == nil {
		c.entries = make(map[string]*validatedHostCacheEntry)
	}
	if existing, ok := c.entries[host]; ok {
		c.unlinkLocked(existing)
		delete(c.entries, host)
	}
	// 固定 TTL 下链表尾部恒为最早过期的条目，O(1) 驱逐过期与超限条目。
	for c.tail != nil && !now.Before(c.tail.expiresAt) {
		victim := c.tail
		c.unlinkLocked(victim)
		delete(c.entries, victim.host)
	}
	for len(c.entries) >= c.maxEntries && c.tail != nil {
		victim := c.tail
		c.unlinkLocked(victim)
		delete(c.entries, victim.host)
	}
	entry := &validatedHostCacheEntry{
		host:      host,
		addrs:     snapshot,
		expiresAt: expiresAt,
	}
	c.pushFrontLocked(entry)
	c.entries[host] = entry
}

func (c *outboundHostDNSCache) delete(host string) {
	c.mu.Lock()
	if entry, ok := c.entries[host]; ok {
		c.unlinkLocked(entry)
		delete(c.entries, host)
	}
	c.mu.Unlock()
}

func (c *outboundHostDNSCache) reset() {
	c.mu.Lock()
	c.generation.Add(1)
	clear(c.entries)
	c.head = nil
	c.tail = nil
	c.mu.Unlock()
}

func (c *outboundHostDNSCache) validate(ctx context.Context, host string, resolver Resolver) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return fmt.Errorf("%w: %w", ErrOutboundTargetNotAllowed, ErrOutboundDNSLookupFailed)
	}
	if c.getValidated(host) {
		return nil
	}
	if resolver == nil {
		return fmt.Errorf("%w: %w", ErrOutboundTargetNotAllowed, ErrOutboundDNSLookupFailed)
	}

	gen := c.generation.Load()
	sfKey := host
	if gen != 0 {
		sfKey = fmt.Sprintf("%d:%s", gen, host)
	}

	// 底层查询与单个调用方 ctx 解耦，避免一个提前取消的请求连带打断同域名其他并发等待者；
	// 当前调用方在下方 select 立即响应自身 ctx.Done()。
	ch := c.sf.DoChan(sfKey, func() (any, error) {
		if c.getValidated(host) {
			return nil, nil
		}
		lookupCtx, cancel := context.WithTimeout(context.Background(), outboundResolveTimeout)
		defer cancel()
		addrs, err := resolver(lookupCtx, host)
		if err != nil || len(addrs) == 0 {
			c.delete(host)
			return nil, fmt.Errorf("%w: %w", ErrOutboundTargetNotAllowed, ErrOutboundDNSLookupFailed)
		}
		if !allPublicResolvedIPs(addrs) {
			c.delete(host)
			return nil, ErrOutboundTargetNotAllowed
		}
		c.putValidated(host, addrs, gen)
		return nil, nil
	})

	select {
	case <-ctx.Done():
		return fmt.Errorf("%w: %w", ErrOutboundTargetNotAllowed, ErrOutboundDNSLookupFailed)
	case res := <-ch:
		return res.Err
	}
}

func getDefaultOutboundResolver() Resolver {
	resolveOutboundHostMu.RLock()
	fn := resolveOutboundHost
	resolveOutboundHostMu.RUnlock()
	return fn
}

func hasContextResolver(ctx context.Context) (Resolver, bool) {
	if ctx != nil {
		if fn, ok := ctx.Value(resolverKey{}).(Resolver); ok && fn != nil {
			return fn, true
		}
	}
	return nil, false
}

func normalizeOutboundHost(host string) string {
	// Zero-alloc fast path for already-normalized lowercase ASCII domain hosts (e.g. "api.openai.com").
	// Non-ASCII bytes (>= 0x7f, e.g. NBSP \u00a0 or fullwidth space \u3000) and ASCII space/control/uppercase
	// fall through to strings.TrimSpace + strings.ToLower so unicode whitespace never bypasses IsBlockedHost.
	if len(host) > 0 && host[len(host)-1] != '.' {
		fast := true
		for i := 0; i < len(host); i++ {
			b := host[i]
			if b <= ' ' || b >= 0x7f || (b >= 'A' && b <= 'Z') {
				fast = false
				break
			}
		}
		if fast {
			return host
		}
	}
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
}

// dialOutboundAddr 仅供单元测试在已校验公网 IP 之后拦截实际 socket 拨号
// （例如模拟 IPv6 丢包黑洞 + IPv4 快速回退）；生产环境恒为 nil。
var dialOutboundAddr func(ctx context.Context, network, addr string) (net.Conn, error)

// SetDialOutboundAddrForTest 仅供单元测试替换底层 IP 拨号函数，返回还原函数。
// 注意：这是进程级全局状态，使用它的测试不得 t.Parallel()。
func SetDialOutboundAddrForTest(fn func(ctx context.Context, network, addr string) (net.Conn, error)) func() {
	previous := dialOutboundAddr
	dialOutboundAddr = fn
	return func() { dialOutboundAddr = previous }
}

// systemResolveOutboundHost 是生产默认解析器（系统 DNS）。
func systemResolveOutboundHost(ctx context.Context, host string) ([]netip.Addr, error) {
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	addrs := make([]netip.Addr, 0, len(ips))
	for _, ip := range ips {
		addr, ok := netip.AddrFromSlice(ip)
		if !ok {
			return nil, errors.New("invalid resolved address")
		}
		addrs = append(addrs, addr.Unmap())
	}
	return addrs, nil
}

// resolverKey 是 context 中承载解析器的键（私有类型，不会被外部撞键）。
type resolverKey struct{}

// contextResolver 是「per-call 注入解析器」的入口，也是 resolveOutboundHost
// 实际执行的实现：context 里没有注入的解析器时退回系统解析器。
//
// 出站校验的三层（URL 校验、重定向守卫、拨号前校验）都走这里，测试只需
// 给 ctx 挂一个假解析器，就能锁死 DNS 结果，且不碰任何包级变量——这样
// 多个 t.Parallel() 用例、甚至不同包的测试并发跑也不会互相覆盖。
func contextResolver(ctx context.Context, host string) ([]netip.Addr, error) {
	if fn, ok := hasContextResolver(ctx); ok {
		return fn(ctx, host)
	}
	if fn := getDefaultOutboundResolver(); fn != nil {
		return fn(ctx, host)
	}
	return nil, errors.New("no resolver configured")
}

// Resolver 是出站校验使用的 DNS 解析函数签名。
type Resolver = func(ctx context.Context, host string) ([]netip.Addr, error)

// WithResolver 返回一个把解析器固定为 fn 的 context：本次调用链里所有出站
// 校验（含重定向守卫、拨号前校验）都按 fn 的结果判断，不读系统 DNS。
//
// 这是测试首选的注入方式（fn 为 nil 时视为未注入）。生产代码只应在明确
// 需要指定解析器时使用；语义等同于把出站地址判断交给调用方指定的来源。
func WithResolver(ctx context.Context, fn func(ctx context.Context, host string) ([]netip.Addr, error)) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, resolverKey{}, Resolver(fn))
}

// SetResolveOutboundHostForTest 仅供单元测试替换解析实现，返回还原函数。
//
// 注意：这是进程级全局状态，并行用例之间会互相覆盖（曾导致 CI 间歇失败）。
// 新测试请改用 WithResolver 做 per-call 注入；只有必须验证「默认解析器」行为
// 的用例才在这里替换，且这类用例不得 t.Parallel()。
func SetResolveOutboundHostForTest(fn func(ctx context.Context, host string) ([]netip.Addr, error)) func() {
	resolveOutboundHostMu.Lock()
	previous := resolveOutboundHost
	if fn != nil {
		resolveOutboundHost = fn
	}
	resolveOutboundHostMu.Unlock()
	defaultOutboundHostCache.reset()
	return func() {
		resolveOutboundHostMu.Lock()
		resolveOutboundHost = previous
		resolveOutboundHostMu.Unlock()
		defaultOutboundHostCache.reset()
	}
}

// ValidateOutboundURL 校验并规范化一个由管理员填写的出站 URL。
//
// 校验项：语法/端口（复用 ValidateHTTPURL）、字面量私网拒绝、DNS 解析后
// 每个地址都必须是公网。DNS 失败或超时按拒绝处理。
// 返回规范化后的 URL；失败时只返回 ErrOutboundTargetNotAllowed，
// 不带 host / IP / DNS 细节。
func ValidateOutboundURL(ctx context.Context, raw string, policy OutboundPolicy) (string, error) {
	normalized, err := ValidateHTTPURL(raw, policy.AllowInsecureHTTP, ValidationOptions{
		AllowPrivate: policy.AllowPrivate,
	})
	if err != nil {
		// 不把 urlvalidator 的原始错误（可能含 host）继续往上抛给响应层。
		return "", ErrOutboundTargetNotAllowed
	}
	if policy.AllowPrivate {
		return normalized, nil
	}
	parsed, err := url.Parse(normalized)
	if err != nil || parsed.Hostname() == "" {
		return "", ErrOutboundTargetNotAllowed
	}
	if err := ValidateOutboundHost(ctx, parsed.Hostname(), false); err != nil {
		return "", err
	}
	return normalized, nil
}

// ValidateOutboundHost 校验一个主机名（不含 scheme）：字面量私网拒绝，
// 域名解析后每个地址都必须是公网；DNS 失败/超时按拒绝处理。
func ValidateOutboundHost(ctx context.Context, host string, allowPrivate bool) error {
	host = normalizeOutboundHost(host)
	if host == "" {
		return ErrOutboundTargetNotAllowed
	}
	if allowPrivate {
		return nil
	}
	// Fast path: only domain hosts that already passed isBlockedHost + non-IP check
	// + allPublicResolvedIPs ever enter defaultOutboundHostCache. Checking the cache
	// before IP literal parsing eliminates repeated netip/strconv error allocations
	// while preserving all non-canonical IPv4 and DNS-rebinding invariants.
	// Only use the cached DNS shortcut when ctx is live so canceled contexts still
	// evaluate blocked hosts and literal IPs deterministically before DNS failure.
	if _, hasCustom := hasContextResolver(ctx); !hasCustom && (ctx == nil || ctx.Err() == nil) {
		if defaultOutboundHostCache.getValidated(host) {
			return nil
		}
	}
	if isBlockedHost(host) {
		return ErrOutboundTargetNotAllowed
	}
	if looksLikeIPLiteral(host) {
		if ip, err := netip.ParseAddr(host); err == nil {
			// 字面量 IP 也走全量封禁清单（CGNAT / 保留段 / 文档段等），
			// 不能只看标准库的 IsPrivate/IsLoopback。
			if !IsPublicResolvedIP(ip) {
				return ErrOutboundTargetNotAllowed
			}
			return nil
		}
	}
	return validateResolvedHostAllowed(ctx, host)
}

func validateResolvedHostAllowed(ctx context.Context, host string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	host = normalizeOutboundHost(host)
	if host == "" {
		return ErrOutboundTargetNotAllowed
	}
	if fn, ok := hasContextResolver(ctx); ok {
		lookupCtx, cancel := context.WithTimeout(ctx, outboundResolveTimeout)
		defer cancel()
		addrs, err := fn(lookupCtx, host)
		if err != nil || len(addrs) == 0 {
			// 解析失败、超时、空结果仍包装 ErrOutboundTargetNotAllowed 保持 SSRF 拒绝语义，
			// 同时挂接 ErrOutboundDNSLookupFailed 供上层诊断接口区分 DNS 未解析与私网拦截。
			return fmt.Errorf("%w: %w", ErrOutboundTargetNotAllowed, ErrOutboundDNSLookupFailed)
		}
		if !allPublicResolvedIPs(addrs) {
			return ErrOutboundTargetNotAllowed
		}
		return nil
	}
	return defaultOutboundHostCache.validate(ctx, host, getDefaultOutboundResolver())
}

// CanonicalOrigin 返回 URL 的规范化 origin（scheme://host:port），端口缺失时按 http:80 / https:443 补齐。
func CanonicalOrigin(u *url.URL) string {
	if u == nil {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if scheme == "" || host == "" {
		return ""
	}
	port := u.Port()
	if port == "" {
		switch scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}
	return scheme + "://" + net.JoinHostPort(host, port)
}

// StripCrossOriginRedirectCredentials 在发生跨源重定向时剥离请求上的凭据头，
// 防止 Authorization、x-api-key、x-goog-api-key 等认证凭据随 30x 泄露给第三方源。
func StripCrossOriginRedirectCredentials(req *http.Request) {
	if req == nil || len(req.Header) == 0 {
		return
	}
	for k := range req.Header {
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "authorization",
			"proxy-authorization",
			"x-api-key",
			"x-api-token",
			"x-access-token",
			"x-session-token",
			"x-goog-api-key",
			"api-key",
			"x-auth-token",
			"cookie",
			"x-amz-security-token",
			"x-xai-token-auth",
			"x-authenticateresponse",
			"ocp-apim-subscription-key",
			"x-subscription-token":
			delete(req.Header, k)
		}
	}
}

func stripRedirectCredentialsIfCrossOrigin(req *http.Request, via []*http.Request) {
	if req == nil || req.URL == nil || len(via) == 0 {
		return
	}
	nextOrigin := CanonicalOrigin(req.URL)
	for _, prev := range via {
		if prev != nil && prev.URL != nil && CanonicalOrigin(prev.URL) != nextOrigin {
			StripCrossOriginRedirectCredentials(req)
			return
		}
	}
}

// NewRedirectGuard 返回 http.Client.CheckRedirect 处理器：每一跳都重新做
// scheme 校验、禁止 https -> http 降级与字面量+解析校验，禁止跳到私网/环回，
// 限制最大跳数，并在跨源重定向时剥离认证凭据头。
func NewRedirectGuard(policy OutboundPolicy) func(req *http.Request, via []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= outboundMaxRedirects {
			return ErrOutboundTargetNotAllowed
		}
		if req == nil || req.URL == nil {
			return ErrOutboundTargetNotAllowed
		}
		scheme := strings.ToLower(strings.TrimSpace(req.URL.Scheme))
		if scheme != "http" && scheme != "https" {
			return ErrOutboundTargetNotAllowed
		}
		if strings.TrimSpace(req.URL.Hostname()) == "" {
			return ErrOutboundTargetNotAllowed
		}
		if !policy.AllowInsecureHTTP && scheme != "https" {
			return ErrOutboundTargetNotAllowed
		}
		for _, prev := range via {
			if prev != nil && prev.URL != nil && strings.EqualFold(prev.URL.Scheme, "https") && scheme != "https" {
				return ErrOutboundTargetNotAllowed
			}
		}
		if policy.AllowPrivate {
			stripRedirectCredentialsIfCrossOrigin(req, via)
			return nil
		}
		if err := ValidateOutboundHost(req.Context(), req.URL.Hostname(), false); err != nil {
			return err
		}
		stripRedirectCredentialsIfCrossOrigin(req, via)
		return nil
	}
}

// HTTPClientOptions 是 NewSafeHTTPClient 的可选参数。
type HTTPClientOptions struct {
	// Timeout 请求总超时；TLSHandshakeTimeout / ResponseHeaderTimeout 可选。
	Timeout               time.Duration
	TLSHandshakeTimeout   time.Duration
	ResponseHeaderTimeout time.Duration
	MaxIdleConns          int
	MaxIdleConnsPerHost   int
	// Dialer 可选自定义拨号器；非空时透传其 Timeout / KeepAlive / LocalAddr /
	// FallbackDelay / Control / ControlContext 等参数（公网校验守卫始终前置生效）。
	Dialer *net.Dialer
	// ProxyURL 非空时沿用调用方的代理配置（由调用方负责代理本身的安全）。
	ProxyURL string
}

type failingRoundTripper struct {
	err error
}

func (f failingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, f.err
}

type outboundProxyContextDialer func(ctx context.Context, network, addr string) (net.Conn, error)

func (f outboundProxyContextDialer) Dial(network, addr string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), outboundDialTimeout)
	defer cancel()
	return f(ctx, network, addr)
}

func (f outboundProxyContextDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, outboundDialTimeout)
		defer cancel()
	}
	return f(ctx, network, addr)
}

func configureSafeTransportProxy(
	transport *http.Transport,
	proxyURL *url.URL,
	proxyDialer func(ctx context.Context, network, addr string) (net.Conn, error),
) error {
	switch strings.ToLower(proxyURL.Scheme) {
	case "http", "https":
		transport.Proxy = http.ProxyURL(proxyURL)
		return nil
	case "socks5", "socks5h":
		dialer, err := proxy.FromURL(proxyURL, outboundProxyContextDialer(proxyDialer))
		if err != nil {
			return fmt.Errorf("create socks5 dialer: %w", err)
		}
		if contextDialer, ok := dialer.(proxy.ContextDialer); ok {
			transport.DialContext = contextDialer.DialContext
		} else {
			transport.DialContext = func(_ context.Context, network, addr string) (net.Conn, error) {
				return dialer.Dial(network, addr)
			}
		}
		return nil
	default:
		return fmt.Errorf("unsupported proxy scheme %q", proxyURL.Scheme)
	}
}

// NewSafeHTTPClient 构造一个对出站目标做强制校验的 http.Client：
// 连接前按「即将连接的 IP」校验（防 DNS rebinding），每一跳都校验（防重定向
// 到私网）。policy.AllowPrivate 为 true 时只保留重定向跳数限制，不做地址拦截。
func NewSafeHTTPClient(policy OutboundPolicy, opts HTTPClientOptions) *http.Client {
	transport := &http.Transport{
		// 不继承 HTTP(S)_PROXY：代理会把真正的目的地移出本地校验范围。
		Proxy:                 nil,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          opts.MaxIdleConns,
		MaxIdleConnsPerHost:   opts.MaxIdleConnsPerHost,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   opts.TLSHandshakeTimeout,
		ResponseHeaderTimeout: opts.ResponseHeaderTimeout,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	}
	transport.DialContext = NewSafeDialContext(policy, opts.Dialer)
	if opts.ProxyURL != "" {
		_, parsedProxy, err := proxyurl.Parse(opts.ProxyURL)
		if err != nil {
			return &http.Client{
				Transport:     failingRoundTripper{err: err},
				Timeout:       opts.Timeout,
				CheckRedirect: NewRedirectGuard(policy),
			}
		}
		if parsedProxy != nil {
			// 代理模式下无法在本地按最终 IP 校验，调用方需自行确认代理可信；
			// 这里仍保留重定向守卫，并直接配置 HTTP(S)/SOCKS5(H) 代理以避免与 proxyutil 测试形成循环依赖。
			if err := configureSafeTransportProxy(transport, parsedProxy, transport.DialContext); err != nil {
				return &http.Client{
					Transport:     failingRoundTripper{err: err},
					Timeout:       opts.Timeout,
					CheckRedirect: NewRedirectGuard(policy),
				}
			}
		}
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       opts.Timeout,
		CheckRedirect: NewRedirectGuard(policy),
	}
}

// NewSafeDialContext 返回一个在 connect 前校验目标的拨号函数，
// 供使用自有 http.Transport 的调用方接入（防 DNS rebinding）。
// 可选传入调用方自定义的 *net.Dialer 以透传 Timeout / KeepAlive / LocalAddr /
// FallbackDelay / Control / ControlContext 等参数；未传或为 nil 时使用默认配置。
func NewSafeDialContext(policy OutboundPolicy, dialers ...*net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	var custom *net.Dialer
	if len(dialers) > 0 {
		custom = dialers[0]
	}
	if policy.AllowPrivate {
		base := net.Dialer{Timeout: outboundDialTimeout}
		if custom != nil {
			base = *custom
			if base.Timeout <= 0 {
				base.Timeout = outboundDialTimeout
			}
		}
		return base.DialContext
	}
	return safeOutboundDialContext(custom)
}

func outboundControlPublicOnly(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return ErrOutboundTargetNotAllowed
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !IsPublicResolvedIP(ip) {
		return ErrOutboundTargetNotAllowed
	}
	return nil
}

func partitionAddrFamilies(ips []netip.Addr) (primaries, fallbacks []netip.Addr) {
	if len(ips) == 0 {
		return nil, nil
	}
	firstIsV6 := ips[0].Is6()
	for _, ip := range ips {
		if ip.Is6() == firstIsV6 {
			primaries = append(primaries, ip)
		} else {
			fallbacks = append(fallbacks, ip)
		}
	}
	return primaries, fallbacks
}

func dialOutboundSerial(
	ctx context.Context,
	addrs []netip.Addr,
	port, network string,
	perAttemptTimeout time.Duration,
	dialFn func(ctx context.Context, network, addr string) (net.Conn, error),
) (net.Conn, error) {
	var lastErr error
	for i, ip := range addrs {
		if ctx.Err() != nil {
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, ctx.Err()
		}
		if !IsPublicResolvedIP(ip) {
			return nil, ErrOutboundTargetNotAllowed
		}
		attemptCtx := ctx
		var cancel context.CancelFunc
		if perAttemptTimeout > 0 {
			timeout := perAttemptTimeout
			if deadline, ok := ctx.Deadline(); ok {
				remaining := time.Until(deadline)
				if remaining <= 0 {
					if lastErr != nil {
						return nil, lastErr
					}
					return nil, context.DeadlineExceeded
				}
				remAddrs := len(addrs) - i
				if remAddrs > 1 {
					fair := remaining / time.Duration(remAddrs)
					if fair < timeout && fair >= 500*time.Millisecond {
						timeout = fair
					}
				}
			}
			attemptCtx, cancel = context.WithTimeout(ctx, timeout)
		}
		conn, dialErr := dialFn(attemptCtx, network, net.JoinHostPort(ip.String(), port))
		if cancel != nil {
			cancel()
		}
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	if lastErr == nil {
		return nil, ErrOutboundTargetNotAllowed
	}
	return nil, lastErr
}

// safeOutboundDialContext 在建立 TCP 连接前解析并校验地址，随后直接对
// 已校验的 IP 拨号，避免「校验一个地址、连接另一个地址」的 TOCTOU，
// 并按 RFC 6555/8305 Happy Eyeballs 保留 300ms 地址族快速回退。
func safeOutboundDialContext(dialer *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	base := net.Dialer{
		Timeout:       outboundDialTimeout,
		FallbackDelay: outboundFallbackDelay,
	}
	if dialer != nil {
		base = *dialer
		if base.Timeout <= 0 {
			base.Timeout = outboundDialTimeout
		}
		if base.FallbackDelay == 0 {
			base.FallbackDelay = outboundFallbackDelay
		}
	}
	origControl := base.Control
	origControlContext := base.ControlContext
	// net.Dialer 在 ControlContext 非空时会完全忽略 Control。
	// 因此统一在 ControlContext 中前置执行公网 IP 校验并清空 Control，
	// 既防止调用方传入 ControlContext 绕过 socket 级 SSRF 守卫，
	// 又严格保留 stdlib ControlContext 优先于 Control 的回调语义。
	base.Control = nil
	base.ControlContext = func(ctx context.Context, network, address string, c syscall.RawConn) error {
		if err := outboundControlPublicOnly(network, address, c); err != nil {
			return err
		}
		if origControlContext != nil {
			return origControlContext(ctx, network, address, c)
		}
		if origControl != nil {
			return origControl(network, address, c)
		}
		return nil
	}

	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if ctx == nil {
			ctx = context.Background()
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, ErrOutboundTargetNotAllowed
		}
		if IsBlockedHost(host) {
			return nil, ErrOutboundTargetNotAllowed
		}
		dialFn := base.DialContext
		if testDial := dialOutboundAddr; testDial != nil {
			dialFn = testDial
		}
		if ip, parseErr := netip.ParseAddr(host); parseErr == nil {
			if !IsPublicResolvedIP(ip) {
				return nil, ErrOutboundTargetNotAllowed
			}
			return dialFn(ctx, network, net.JoinHostPort(ip.String(), port))
		}
		_, hasCustomResolver := hasContextResolver(ctx)
		ips, err := contextResolver(ctx, host)
		if err != nil || len(ips) == 0 {
			if !hasCustomResolver {
				defaultOutboundHostCache.delete(normalizeOutboundHost(host))
			}
			return nil, fmt.Errorf("%w: %w", ErrOutboundTargetNotAllowed, ErrOutboundDNSLookupFailed)
		}
		for _, ip := range ips {
			if !IsPublicResolvedIP(ip) {
				if !hasCustomResolver {
					defaultOutboundHostCache.delete(normalizeOutboundHost(host))
				}
				return nil, ErrOutboundTargetNotAllowed
			}
		}

		primaries, fallbacks := partitionAddrFamilies(ips)
		if len(fallbacks) == 0 {
			return dialOutboundSerial(ctx, primaries, port, network, base.Timeout, dialFn)
		}
		if base.FallbackDelay < 0 {
			conn, primaryErr := dialOutboundSerial(ctx, primaries, port, network, base.Timeout, dialFn)
			if primaryErr == nil {
				return conn, nil
			}
			fbConn, fbErr := dialOutboundSerial(ctx, fallbacks, port, network, base.Timeout, dialFn)
			if fbErr == nil {
				return fbConn, nil
			}
			return nil, primaryErr
		}

		type racerResult struct {
			conn    net.Conn
			err     error
			primary bool
		}
		primaryCtx, cancelPrimary := context.WithCancel(ctx)
		fallbackCtx, cancelFallback := context.WithCancel(ctx)
		defer cancelPrimary()
		defer cancelFallback()

		results := make(chan racerResult, 2)
		startRacer := func(rCtx context.Context, addrs []netip.Addr, isPrimary bool) {
			go func() {
				conn, dialErr := dialOutboundSerial(rCtx, addrs, port, network, base.Timeout, dialFn)
				results <- racerResult{conn: conn, err: dialErr, primary: isPrimary}
			}()
		}

		startRacer(primaryCtx, primaries, true)
		fallbackStarted := false
		timer := time.NewTimer(base.FallbackDelay)
		defer timer.Stop()

		var primaryDone, fallbackDone bool
		var primaryErr, fallbackErr error

		for !primaryDone || !fallbackDone {
			select {
			case res := <-results:
				if res.err == nil && res.conn != nil {
					if res.primary {
						cancelFallback()
					} else {
						cancelPrimary()
					}
					timer.Stop()
					otherPending := (res.primary && fallbackStarted && !fallbackDone) || (!res.primary && !primaryDone)
					if otherPending {
						go func() {
							loser := <-results
							if loser.conn != nil {
								_ = loser.conn.Close()
							}
						}()
					}
					return res.conn, nil
				}
				if res.primary {
					primaryDone = true
					primaryErr = res.err
					if primaryErr == nil {
						primaryErr = ErrOutboundTargetNotAllowed
					}
					if !fallbackStarted {
						timer.Stop()
						fallbackStarted = true
						startRacer(fallbackCtx, fallbacks, false)
					}
				} else {
					fallbackDone = true
					fallbackErr = res.err
					if fallbackErr == nil {
						fallbackErr = ErrOutboundTargetNotAllowed
					}
				}
			case <-timer.C:
				if !fallbackStarted {
					fallbackStarted = true
					startRacer(fallbackCtx, fallbacks, false)
				}
			case <-ctx.Done():
				cancelPrimary()
				cancelFallback()
				pending := 0
				if !primaryDone {
					pending++
				}
				if fallbackStarted && !fallbackDone {
					pending++
				}
				if pending > 0 {
					go func(n int) {
						for range n {
							loser := <-results
							if loser.conn != nil {
								_ = loser.conn.Close()
							}
						}
					}(pending)
				}
				if primaryErr != nil {
					return nil, primaryErr
				}
				return nil, ctx.Err()
			}
		}
		if primaryErr != nil {
			return nil, primaryErr
		}
		if fallbackErr != nil {
			return nil, fallbackErr
		}
		return nil, ErrOutboundTargetNotAllowed
	}
}

// RedirectGuardOnlyClient 返回一个只在重定向层做地址校验的客户端。
//
// 用于无法注入拨号逻辑、但必须堵住「公网端点 302 到内网」的调用方
// （例如 AWS S3 SDK：允许内网 MinIO 的部署仍然要能连，但公网端点把
// 请求重定向到私网永远不是合法行为）。
func RedirectGuardOnlyClient(transport http.RoundTripper, policy OutboundPolicy) *http.Client {
	return &http.Client{
		Transport:     transport,
		CheckRedirect: NewRedirectGuard(policy),
	}
}

// IsOutboundTargetRejected 判断错误是否来自出站安全策略，
// 调用方据此映射成固定的对外文案。
func IsOutboundTargetRejected(err error) bool {
	return errors.Is(err, ErrOutboundTargetNotAllowed) || errors.Is(err, ErrOutboundDNSLookupFailed)
}

// WrapOutboundRejection 把内部错误压成统一的固定文案错误；
// 非策略错误原样返回。
func WrapOutboundRejection(err error, fallback error) error {
	if err == nil {
		return nil
	}
	if IsOutboundTargetRejected(err) {
		return ErrOutboundTargetNotAllowed
	}
	if fallback != nil {
		return fmt.Errorf("%w: %v", fallback, err)
	}
	return err
}
