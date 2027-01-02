package repository

import (
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyurl"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyutil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requesttiming"
	"github.com/Wei-Shaw/sub2api/internal/pkg/servertiming"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/zerooutputdiag"
	"github.com/Wei-Shaw/sub2api/internal/requestcapture"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	"golang.org/x/mod/semver"
)

// 默认配置常量
// 这些值在配置文件未指定时作为回退默认值使用
const (
	// directProxyKey: 无代理时的缓存键标识
	directProxyKey = "direct"
	// defaultMaxIdleConns: 默认最大空闲连接总数
	// HTTP/2 场景下，单连接可多路复用，240 足以支撑高并发
	defaultMaxIdleConns = 240
	// defaultMaxIdleConnsPerHost: 默认每主机最大空闲连接数
	defaultMaxIdleConnsPerHost = 120
	// defaultMaxConnsPerHost: 默认每主机最大连接数（含活跃连接）
	// 达到上限后新请求会等待，而非无限创建连接
	defaultMaxConnsPerHost = 240
	// defaultIdleConnTimeout: 默认空闲连接超时时间（45秒）
	// 超时后连接会被关闭，释放系统资源（严格小于上游 Nginx/Cloudflare 常见的 60–65s 空闲断连阈值）
	defaultIdleConnTimeout = 45 * time.Second
	// defaultResponseHeaderTimeout: 默认等待响应头超时时间（5分钟）
	// LLM 请求可能排队较久，需要较长超时
	defaultResponseHeaderTimeout = 300 * time.Second
	// defaultUpstreamDialTimeout: 默认 TCP/DNS 建连超时（10秒）
	// Transport 不设置 DialContext 时会退化为零值 net.Dialer（无超时），建连阶段
	// 只能依赖内核默认 TCP 重传（Linux 约 130 秒）。ResponseHeaderTimeout 只约束
	// 连接建立之后等待响应头的阶段，覆盖不到 DNS 解析与 TCP 握手。
	// 上游域名被解析到 443 不可达的 IP 时（DNS 污染/路由异常），单个账号就要卡满
	// 内核超时；而多账号故障转移是串行的，一次请求会阻塞数分钟且不写中间错误。
	defaultUpstreamDialTimeout = 10 * time.Second
	// defaultUpstreamTLSHandshakeTimeout: TLS 握手超时（10秒）
	// 与建连超时同量级，避免 TCP 已连通但对端不推进握手时无限等待
	defaultUpstreamTLSHandshakeTimeout = 10 * time.Second
	// defaultUpstreamReadBufferSize / WriteBufferSize: 32KB 传输层读写缓冲，
	// 降低大请求体与高频 SSE 流式响应的系统调用与缓冲切分次数。
	defaultUpstreamReadBufferSize  = 32 * 1024
	defaultUpstreamWriteBufferSize = 32 * 1024
	// defaultMaxUpstreamClients: 默认最大客户端缓存数量
	// 超出后会淘汰最久未使用的客户端
	defaultMaxUpstreamClients = 5000
	// defaultClientIdleTTLSeconds: 默认客户端空闲回收阈值（15分钟）
	defaultClientIdleTTLSeconds = 900
	// 单次缓存未命中期间的有界淘汰步长，确保写锁临界区保持 O(1) 常数时间
	maxIdleEvictChecksPerMiss = 16
	maxIdleEvictCountPerMiss  = 64
	maxOldestIdlePromotions   = 8
	maxOldestIdleActiveSkips  = 32
	// OpenAI HTTP/2 代理回退策略默认值
	defaultOpenAIHTTP2FallbackErrorThreshold = 2
	defaultOpenAIHTTP2FallbackWindow         = 60 * time.Second
	defaultOpenAIHTTP2FallbackTTL            = 10 * time.Minute
	// 长流 HTTP/2 连接健康探测：池化连接被代理/NAT
	// 静默掐断会成为“死连接”（两端都以为存活），请求落上去会挂到 TCP 重传超时
	// （分钟级）。Go 的 http2.Transport 默认 ReadIdleTimeout=0（不发健康 PING），
	// 无法检测。启用主动 PING 探测：连接空闲 ReadIdleTimeout 后发 PING，PingTimeout
	// 内无响应即判定死连接并关闭，从源头避免请求挂在死连接上。
	longStreamHTTP2ReadIdleTimeout = 10 * time.Second
	longStreamHTTP2PingTimeout     = 5 * time.Second

	// The Grok CLI proxy rejects requests that do not identify a supported
	// client version. Host/env/version pins live in package xai so service,
	// billing, and transport layers advertise the same identity.
	grokCLIProxyHost       = xai.CLIProxyHost
	grokOfficialAPIHost    = "api.x.ai"
	grokCLIStableVersion   = xai.CLIClientVersion // preferred pin (not the minimum floor)
	grokCLIVersionOverride = xai.CLIVersionEnv
	grokFallbackBodyLimit  = 64 << 10
)

const (
	upstreamProtocolModeDefault          = "default"
	upstreamProtocolModeLongStreamH2     = "long_stream_h2"
	upstreamProtocolModeOpenAIH1         = "openai_h1"
	upstreamProtocolModeOpenAIH2         = "openai_h2"
	upstreamProtocolModeOpenAIH1Fallback = "openai_h1_fallback"
	upstreamProtocolModeOpenAIH1NoReuse  = "openai_h1_noreuse"
	upstreamProtocolModeGrok             = "grok"
)

var errUpstreamClientLimitReached = errors.New("upstream client cache limit reached")

// poolSettings 连接池配置参数
// 封装 Transport 所需的各项连接池参数
type poolSettings struct {
	maxIdleConns          int           // 最大空闲连接总数
	maxIdleConnsPerHost   int           // 每主机最大空闲连接数
	maxConnsPerHost       int           // 每主机最大连接数（含活跃）
	idleConnTimeout       time.Duration // 空闲连接超时时间
	responseHeaderTimeout time.Duration // 等待响应头超时时间
}

type openAIHTTP2Settings struct {
	enabled                   bool
	allowProxyFallbackToHTTP1 bool
	fallbackErrorThreshold    int
	fallbackWindow            time.Duration
	fallbackTTL               time.Duration
}

// upstreamClientEntry 上游客户端缓存条目
// 记录客户端实例及其元数据，用于连接池管理和淘汰策略
type upstreamClientEntry struct {
	client       *http.Client // HTTP 客户端实例
	cacheKey     string       // 缓存键（便于从 LRU 尾部 O(1) 删除）
	proxyKey     string       // 代理标识（用于检测代理变更）
	poolKey      string       // 连接池配置标识（用于检测配置变更）
	protocolMode string       // 协议模式（default/long_stream_h2/openai_h1/openai_h2/openai_h1_fallback）
	lastUsed     int64        // 最后使用时间戳（纳秒），用于 LRU 淘汰
	inFlight     int64        // 当前进行中的请求数，>0 时不可淘汰

	// 侵入式最小堆索引与入队快照（按 lruEnqueued 从小到大排序），仅在持有 httpUpstreamService.mu 写锁时读写。
	lruEnqueued int64
	heapIdx     int
	inHeap      bool
}

type openAIHTTP2FallbackState struct {
	mu            sync.Mutex
	windowStart   time.Time
	errorCount    int
	fallbackUntil time.Time
}

// httpUpstreamService 通用 HTTP 上游服务
// 用于向任意 HTTP API（Claude、OpenAI 等）发送请求，支持可选代理
//
// 架构设计：
// - 根据隔离策略（proxy/account/account_proxy）缓存客户端实例
// - 每个客户端拥有独立的 Transport 连接池
// - 支持 LRU + 空闲时间双重淘汰策略
//
// 性能优化：
// 1. 根据隔离策略缓存客户端实例，避免频繁创建 http.Client
// 2. 复用 Transport 连接池，减少 TCP 握手和 TLS 协商开销
// 3. 支持账号级隔离与空闲回收，降低连接层关联风险
// 4. 达到最大连接数后等待可用连接，而非无限创建
// 5. 仅回收空闲客户端，避免中断活跃请求
// 6. HTTP/2 多路复用，连接上限不等于并发请求上限
// 7. 代理变更时清空旧连接池，避免复用错误代理
// 8. 账号并发数与连接池上限对应（账号隔离策略下）
type httpUpstreamService struct {
	cfg     *config.Config                  // 全局配置
	mu      sync.RWMutex                    // 保护 clients map 与侵入式最小堆的读写锁
	clients map[string]*upstreamClientEntry // 客户端缓存池，key 由隔离策略决定
	lruHeap []*upstreamClientEntry          // 按 lruEnqueued 升序排列的最小堆（生产路径 len(lruHeap) == len(clients)）
	// OpenAI 走 HTTP/HTTPS 代理时的 H2->H1 回退状态（key=标准化 proxyKey）
	openAIHTTP2Fallbacks sync.Map
	// attemptObserver 观察每次上游 HTTP 尝试的结果（账号错误率断路器），启动时挂一次，可为空。
	attemptObserver atomic.Pointer[upstreamAttemptObserverBox]
	// reqGzipOnce 延迟初始化上游请求体 gzip 自动探测与白名单状态；热路径只读原子快照无锁竞争。
	reqGzipOnce sync.Once
	reqGzip     *upstreamRequestGzipState
}

type upstreamAttemptObserverBox struct {
	observer service.UpstreamAttemptObserver
}

// NewHTTPUpstream 创建通用 HTTP 上游服务
// 使用配置中的连接池参数构建 Transport
//
// 参数:
//   - cfg: 全局配置，包含连接池参数和隔离策略
//
// 返回:
//   - service.HTTPUpstream 接口实现
func NewHTTPUpstream(cfg *config.Config) service.HTTPUpstream {
	return &httpUpstreamService{
		cfg:     cfg,
		clients: make(map[string]*upstreamClientEntry),
	}
}

// captureUpstreamHeadersForOps 把一次上游调用的出站请求头与回程响应头写进
// 错误记录用的头快照（ops_error_logs）。三处调用点（Do / DoWithTLS 的落点）各调一次，
// 而不是用装饰器包接口——装饰器会改变 NewHTTPUpstream 的返回类型，测试里
// 断言具体类型的用例会全部失败。
//
// 函数对 nil 安全；取不到 gin.Context（非 HTTP 链路）时静默跳过。
// 头快照只是诊断增强，任何情况下都不得影响转发与计费主链路。
func captureUpstreamHeadersForOps(req *http.Request, resp *http.Response) {
	if req == nil {
		return
	}
	service.CaptureOpsUpstreamHeaders(req.Context(), req, resp)
}

// SetUpstreamAttemptObserver 注册上游尝试观察者（实现 service.UpstreamAttemptObservable）。
func (s *httpUpstreamService) SetUpstreamAttemptObserver(observer service.UpstreamAttemptObserver) {
	if observer == nil {
		s.attemptObserver.Store(nil)
		return
	}
	s.attemptObserver.Store(&upstreamAttemptObserverBox{observer: observer})
}

func isCountTokensUpstreamPath(u *url.URL) bool {
	if u == nil {
		return false
	}
	lowerPath := strings.ToLower(strings.TrimRight(strings.TrimSpace(u.Path), "/"))
	if lowerPath == "" {
		return false
	}
	return strings.HasSuffix(lowerPath, "/messages/count_tokens") ||
		strings.HasSuffix(lowerPath, "/responses/input_tokens") ||
		strings.HasSuffix(lowerPath, ":counttokens")
}

// observeUpstreamAttempt 在 Do / DoWithTLS 各自真正发出请求之后调用一次（DoWithTLS 在 profile 为空或
// 明文 http 时会转调 Do，所以每次尝试只会被观察一次）。观察者拿到的是这一次尝试的结果，重试的每一次
// 都单独算一次。观察只是旁路统计，任何情况下（含 panic）都不得影响转发主链路。
func (s *httpUpstreamService) observeUpstreamAttempt(req *http.Request, accountID int64, resp *http.Response, err error) {
	box := s.attemptObserver.Load()
	if box == nil || req == nil {
		return
	}
	if isCountTokensUpstreamPath(req.URL) {
		return
	}
	defer func() { _ = recover() }()
	status := 0
	if resp != nil {
		status = resp.StatusCode
	}
	ctx := req.Context()
	// 个别状态码要看响应体前缀才能分对类（Anthropic 的组织禁用 400、Grok 的内容安全 403、Antigravity 的容量不足 503）：
	// 观察者说需要才预读，预读的内容原样还给调用方；其余请求不多读一个字节。
	if bodyObserver, ok := box.observer.(service.UpstreamAttemptBodyObserver); ok && err == nil && resp != nil &&
		bodyObserver.WantsAttemptBody(ctx, accountID, status) {
		bodyObserver.ObserveUpstreamAttemptBody(ctx, accountID, status, nil, peekResponseBody(resp, service.UpstreamAttemptBodyPeekLimit))
		return
	}
	box.observer.ObserveUpstreamAttempt(ctx, accountID, status, err)
}

// peekResponseBody 读出响应体的前 limit 字节供观察者分类，并把 resp.Body 恢复成「已读前缀 + 剩余」，
// 调用方读到的内容与没有预读时完全一致。若预读阶段遇到非 EOF 读错误，则把该错误固定在前缀之后重放，
// 既不吞掉一次性错误 reader 的错误，也不对已失败的底层 reader 发起二次读取。
func peekResponseBody(resp *http.Response, limit int64) []byte {
	if resp == nil || resp.Body == nil || resp.Body == http.NoBody || limit <= 0 {
		return nil
	}
	original := resp.Body
	prefix, err := io.ReadAll(io.LimitReader(original, limit))
	var rest io.Reader = original
	if err != nil {
		rest = peekErrReader{err: err}
	}
	resp.Body = &prefixedReadCloser{
		Reader: io.MultiReader(bytes.NewReader(prefix), rest),
		Closer: original,
	}
	return prefix
}

type peekErrReader struct {
	err error
}

func (r peekErrReader) Read([]byte) (int, error) {
	return 0, r.err
}

// Do 执行 HTTP 请求
// 根据隔离策略获取或创建客户端，并跟踪请求生命周期
//
// 参数:
//   - req: HTTP 请求对象
//   - proxyURL: 代理地址，空字符串表示直连
//   - accountID: 账户 ID，用于账户级隔离
//   - accountConcurrency: 账户并发限制，用于动态调整连接池大小
//
// 返回:
//   - *http.Response: HTTP 响应（Body 已包装，关闭时自动更新计数）
//   - error: 请求错误
//
// 注意:
//   - 调用方必须关闭 resp.Body，否则会导致 inFlight 计数泄漏
//   - inFlight > 0 的客户端不会被淘汰，确保活跃请求不被中断
func (s *httpUpstreamService) Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error) {
	origReq := req
	if req != nil {
		requestcapture.FromContext(req.Context()).BindAccount(accountID)
		req = req.WithContext(requestcapture.WithAccount(req.Context(), accountID))
	}
	applyGrokCLIProxyHeaders(req)
	if s.shouldValidateResolvedIP() && req != nil && !service.HTTPUpstreamPublicHostsOnly(req.Context()) {
		req = req.WithContext(service.WithHTTPUpstreamPublicHostsOnly(req.Context()))
	}
	if err := s.validateRequestHost(req); err != nil {
		return nil, err
	}
	profile := service.HTTPUpstreamProfileDefault
	if req != nil {
		profile = service.HTTPUpstreamProfileFromContext(req.Context())
	}

	destHost := ""
	if req != nil && req.URL != nil {
		destHost = req.URL.Hostname()
	}
	publicHostsOnly := req != nil && service.HTTPUpstreamPublicHostsOnly(req.Context())
	// 获取或创建对应的客户端，并标记请求占用
	entry, err := s.acquireClientWithProfile(proxyURL, accountID, accountConcurrency, profile, destHost, publicHostsOnly)
	if err != nil {
		return nil, err
	}

	// 执行请求
	client := s.httpClientForUpstreamRequest(entry.client, req)
	finalReq, resp, releaseWrappedPayload, err := s.executeRequestWithOptionalGzip(client, req)
	captureUpstreamHeadersForOps(finalReq, resp)
	s.observeUpstreamAttempt(finalReq, accountID, resp, err)
	releaseWrappedPayload()
	clearCallerRequestPayload(origReq, finalReq)
	if err != nil {
		// 请求失败，立即减少计数
		releaseUpstreamClientEntry(entry)
		return nil, err
	}
	s.recordOpenAIHTTP2Success(profile, entry.protocolMode, entry.proxyKey)

	// 如果上游返回了压缩内容，解压后再交给业务层

	// 包装响应体，在关闭时自动减少计数并更新时间戳
	// 这确保了流式响应（如 SSE）在完全读取前不会被淘汰
	resp.Body = wrapTrackedBody(resp.Body, func() {
		releaseUpstreamClientEntry(entry)
	})

	return resp, nil
}

// DoWithTLS 执行带 TLS 指纹伪装的 HTTP 请求
//
// profile 为 nil 时不启用 TLS 指纹，行为与 Do 方法相同。
// profile 非 nil 时使用指定的 Profile 进行 TLS 指纹伪装。
func (s *httpUpstreamService) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, profile *tlsfingerprint.Profile) (*http.Response, error) {
	origReq := req
	if req != nil {
		requestcapture.FromContext(req.Context()).BindAccount(accountID)
		req = req.WithContext(requestcapture.WithAccount(req.Context(), accountID))
	}
	if profile == nil {
		resp, err := s.Do(req, proxyURL, accountID, accountConcurrency)
		clearCallerRequestPayload(origReq, req)
		return resp, err
	}
	// Plain HTTP has no TLS handshake to fingerprint. Reuse the normal transport
	// so a configured HTTP or SOCKS proxy is not bypassed.
	if req != nil && req.URL != nil && strings.EqualFold(req.URL.Scheme, "http") {
		resp, err := s.Do(req, proxyURL, accountID, accountConcurrency)
		clearCallerRequestPayload(origReq, req)
		return resp, err
	}
	applyGrokCLIProxyHeaders(req)
	upstreamProfile := service.HTTPUpstreamProfileDefault
	if req != nil {
		upstreamProfile = service.HTTPUpstreamProfileFromContext(req.Context())
	}

	targetHost := ""
	if req != nil && req.URL != nil {
		targetHost = req.URL.Host
	}
	proxyInfo := "direct"
	if proxyURL != "" {
		proxyInfo = proxyURL
	}
	slog.Debug("tls_fingerprint_enabled", "account_id", accountID, "target", targetHost, "proxy", proxyInfo, "profile", profile.Name)

	if s.shouldValidateResolvedIP() && req != nil && !service.HTTPUpstreamPublicHostsOnly(req.Context()) {
		req = req.WithContext(service.WithHTTPUpstreamPublicHostsOnly(req.Context()))
	}
	if err := s.validateRequestHost(req); err != nil {
		return nil, err
	}

	publicHostsOnly := req != nil && service.HTTPUpstreamPublicHostsOnly(req.Context())
	entry, err := s.acquireClientWithTLS(proxyURL, accountID, accountConcurrency, profile, upstreamProfile, publicHostsOnly)
	if err != nil {
		slog.Debug("tls_fingerprint_acquire_client_failed", "account_id", accountID, "error", err)
		return nil, err
	}

	client := s.httpClientForUpstreamRequest(entry.client, req)
	finalReq, resp, releaseWrappedPayload, err := s.executeRequestWithOptionalGzip(client, req)
	captureUpstreamHeadersForOps(finalReq, resp)
	s.observeUpstreamAttempt(finalReq, accountID, resp, err)
	releaseWrappedPayload()
	clearCallerRequestPayload(origReq, finalReq)
	if err != nil {
		releaseUpstreamClientEntry(entry)
		slog.Debug("tls_fingerprint_request_failed", "account_id", accountID, "error", err)
		return nil, err
	}

	resp.Body = wrapTrackedBody(resp.Body, func() {
		releaseUpstreamClientEntry(entry)
	})

	return resp, nil
}

func disallowUpstreamRedirects(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// httpClientForUpstreamRequest 按请求上下文的标记与目标主机派生客户端：
// 缓存客户端默认禁止自动跟随 3xx（返回 http.ErrUseLastResponse）；仅在请求显式
// 携带 WithHTTPUpstreamRedirectsAllowed 且未禁用重定向时挂载安全 redirectChecker；
// 仅为 Grok CLI 代理主机挂载 403 回退包装器。均无需改写时原样返回。
func (s *httpUpstreamService) httpClientForUpstreamRequest(client *http.Client, req *http.Request) *http.Client {
	if client == nil || req == nil {
		return client
	}
	ctx := req.Context()
	disableRedirects := service.HTTPUpstreamRedirectsDisabled(ctx)
	allowRedirects := !disableRedirects && service.HTTPUpstreamRedirectsAllowed(ctx)
	grokFallback := isGrokCLIProxyRequest(req)
	if !disableRedirects && !allowRedirects && !grokFallback {
		return client
	}
	clone := *client
	switch {
	case disableRedirects:
		clone.CheckRedirect = disallowUpstreamRedirects
	case allowRedirects:
		clone.CheckRedirect = s.redirectChecker
	}
	if grokFallback {
		base := clone.Transport
		if base == nil {
			base = http.DefaultTransport
		}
		clone.Transport = &grokAccessDeniedFallbackTransport{base: base}
	}
	return &clone
}

// grokAccessDeniedFallbackTransport preserves the subscription CLI proxy as
// the primary OAuth route, but retries a replayable request against api.x.ai
// when the proxy returns its compatibility-specific 403 "Access denied".
// Trial subscriptions can hit this boundary while the same OAuth credential
// remains valid on the official API. Other entitlement failures stay on the
// original response so account scheduling semantics do not change.
type grokAccessDeniedFallbackTransport struct {
	base http.RoundTripper
}

func (t *grokAccessDeniedFallbackTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil || !isGrokCLIAccessDeniedFallbackCandidate(req, resp) {
		return resp, err
	}

	body, ok := bufferSmallResponseBody(resp, grokFallbackBodyLimit)
	if !ok || !isGrokCLICompatibilityAccessDenied(body) {
		return resp, nil
	}

	fallbackReq, err := newGrokOfficialAPIFallbackRequest(req)
	if err != nil {
		return resp, nil
	}
	fallbackResp, fallbackErr := t.base.RoundTrip(fallbackReq)
	if fallbackErr != nil {
		slog.Debug("grok_cli_access_denied_api_fallback_failed", "path", req.URL.EscapedPath(), "error", fallbackErr)
		return resp, nil
	}
	if fallbackResp.StatusCode < http.StatusOK || fallbackResp.StatusCode >= http.StatusMultipleChoices {
		if fallbackResp.Body != nil {
			_ = fallbackResp.Body.Close()
		}
		return resp, nil
	}

	if resp.Body != nil {
		_ = resp.Body.Close()
	}
	slog.Warn("grok_cli_access_denied_api_fallback_succeeded", "method", req.Method, "path", req.URL.EscapedPath())
	return fallbackResp, nil
}

func isGrokCLICompatibilityAccessDenied(body []byte) bool {
	lower := bytes.ToLower(body)
	if bytes.Contains(lower, []byte("access denied")) {
		return true
	}
	var payload struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || !strings.EqualFold(strings.TrimSpace(payload.Code), "permission_denied") {
		return false
	}
	const chatEndpointDeniedPrefix = "access to the chat endpoint is denied. please ensure you're using the correct credentials. if you believe this is a mistake, please"
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(payload.Error)), chatEndpointDeniedPrefix)
}

func isGrokCLIProxyRequest(req *http.Request) bool {
	return req != nil && req.URL != nil && strings.EqualFold(strings.TrimSpace(req.URL.Hostname()), grokCLIProxyHost)
}

func isGrokCLIAccessDeniedFallbackCandidate(req *http.Request, resp *http.Response) bool {
	replayable := req != nil && (req.Body == nil || req.Body == http.NoBody || req.GetBody != nil)
	return isGrokCLIProxyRequest(req) && replayable && resp != nil &&
		resp.StatusCode == http.StatusForbidden &&
		strings.EqualFold(strings.TrimSpace(req.Header.Get("X-XAI-Token-Auth")), "xai-grok-cli") &&
		strings.HasPrefix(strings.ToLower(strings.TrimSpace(req.Header.Get("Authorization"))), "bearer ")
}

func newGrokOfficialAPIFallbackRequest(req *http.Request) (*http.Request, error) {
	var body io.ReadCloser
	if req.Body != nil && req.Body != http.NoBody {
		if req.GetBody == nil {
			return nil, errors.New("request body is not replayable")
		}
		var err error
		body, err = req.GetBody()
		if err != nil {
			return nil, err
		}
	}
	fallbackReq := req.Clone(req.Context())
	fallbackReq.Body = body
	fallbackReq.URL = cloneURL(req.URL)
	fallbackReq.URL.Scheme = "https"
	fallbackReq.URL.Host = grokOfficialAPIHost
	fallbackReq.Host = ""
	fallbackReq.RequestURI = ""
	fallbackReq.Header = req.Header.Clone()
	for _, header := range []string{
		"X-XAI-Token-Auth",
		"X-Grok-Client-Version",
		"X-Grok-Client-Mode",
		"X-Authenticateresponse",
		"X-Grok-Client-Surface",
		"X-UserID",
		"X-Email",
		"User-Agent",
	} {
		fallbackReq.Header.Del(header)
	}
	return fallbackReq, nil
}

func cloneURL(value *url.URL) *url.URL {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}

func bufferSmallResponseBody(resp *http.Response, limit int64) ([]byte, bool) {
	if resp == nil || resp.Body == nil || limit <= 0 {
		return nil, false
	}
	original := resp.Body
	body, err := io.ReadAll(io.LimitReader(original, limit+1))
	if err != nil || int64(len(body)) > limit {
		resp.Body = &prefixedReadCloser{
			Reader: io.MultiReader(bytes.NewReader(body), original),
			Closer: original,
		}
		return nil, false
	}
	_ = original.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	return body, true
}

type prefixedReadCloser struct {
	io.Reader
	io.Closer
}

// applyGrokCLIProxyHeaders applies the official Grok Build client identity at
// the final shared transport boundary. Keying this behavior to the exact CLI
// proxy host keeps direct api.x.ai traffic unchanged and automatically covers
// Responses, Chat Completions, media, quota probes, and account tests.
//
// Operator overrides must be >= CLIClientVersion (the preferred pin). Package
// xai.IsSupportedCLIVersion uses a lower floor (CLIStableVersion) for general
// validation; transport is stricter so we never silently advertise an older pin
// than the binary default.
func applyGrokCLIProxyHeaders(req *http.Request) {
	if !isGrokCLIProxyRequest(req) {
		return
	}
	if req.Header == nil {
		req.Header = make(http.Header)
	}
	version := strings.TrimSpace(os.Getenv(grokCLIVersionOverride))
	if !isSupportedGrokCLIVersion(version) {
		version = grokCLIStableVersion
	}
	req.Header.Set("X-XAI-Token-Auth", xai.CLITokenAuth)
	req.Header.Set("x-grok-client-version", version)
	req.Header.Set("x-grok-client-identifier", xai.CLIClientIdentifier)
	req.Header.Set("x-grok-client-mode", xai.CLIClientMode)
	req.Header.Set("x-authenticateresponse", "authenticate-response")
	req.Header.Set("User-Agent", xai.CLIUserAgent(version))
}

func isSupportedGrokCLIVersion(version string) bool {
	canonical := "v" + version
	minimum := "v" + xai.CLIClientVersion
	return semver.IsValid(canonical) &&
		semver.Canonical(canonical) == canonical &&
		semver.Compare(canonical, minimum) >= 0
}

// acquireClientWithTLS 获取或创建带 TLS 指纹的客户端
func (s *httpUpstreamService) acquireClientWithTLS(proxyURL string, accountID int64, accountConcurrency int, profile *tlsfingerprint.Profile, upstreamProfile service.HTTPUpstreamProfile, publicHostsOnly bool) (*upstreamClientEntry, error) {
	return s.getClientEntryWithTLSPolicy(proxyURL, accountID, accountConcurrency, profile, upstreamProfile, true, true, publicHostsOnly)
}

// getClientEntryWithTLS 获取或创建带 TLS 指纹的客户端条目
// TLS 指纹客户端使用独立的缓存键，与普通客户端隔离
func (s *httpUpstreamService) getClientEntryWithTLS(proxyURL string, accountID int64, accountConcurrency int, profile *tlsfingerprint.Profile, upstreamProfile service.HTTPUpstreamProfile, markInFlight bool, enforceLimit bool) (*upstreamClientEntry, error) {
	return s.getClientEntryWithTLSPolicy(proxyURL, accountID, accountConcurrency, profile, upstreamProfile, markInFlight, enforceLimit, false)
}

func (s *httpUpstreamService) getClientEntryWithTLSPolicy(proxyURL string, accountID int64, accountConcurrency int, profile *tlsfingerprint.Profile, upstreamProfile service.HTTPUpstreamProfile, markInFlight bool, enforceLimit bool, publicHostsOnly bool) (*upstreamClientEntry, error) {
	isolation := s.getIsolationMode()
	proxyKey, parsedProxy, err := normalizeProxyURL(proxyURL)
	if err != nil {
		return nil, err
	}
	settings := s.resolvePoolSettings(isolation, accountConcurrency)
	settings = s.applyProfilePoolSettings(settings, upstreamProfile)
	enforcePublicHosts := s.shouldValidateResolvedIP() || publicHostsOnly
	// TLS 指纹客户端使用独立的缓存键，加 "tls:" 前缀；
	// 仅公网请求必须与未强制公网校验的连接池隔离，防止复用先前打开到私网/回环的空闲连接。
	cacheKey := "tls:" + buildCacheKey(isolation, proxyKey, accountID, upstreamProtocolModeDefault)
	poolKey := buildPoolKey(settings, upstreamProtocolModeDefault) + ":tls"
	if enforcePublicHosts {
		cacheKey += "|public_only"
		poolKey += "|public_only:true"
	}

	now := time.Now()
	nowUnix := now.UnixNano()

	// 读锁快速路径
	s.mu.RLock()
	if entry, ok := s.clients[cacheKey]; ok && s.shouldReuseEntry(entry, isolation, proxyKey, poolKey) {
		if markInFlight {
			atomic.AddInt64(&entry.inFlight, 1)
		}
		atomic.StoreInt64(&entry.lastUsed, nowUnix)
		s.mu.RUnlock()
		slog.Debug("tls_fingerprint_reusing_client", "account_id", accountID, "cache_key", cacheKey)
		return entry, nil
	}
	s.mu.RUnlock()

	// 写锁慢路径
	var evicted []*http.Client
	s.mu.Lock()
	if entry, ok := s.clients[cacheKey]; ok {
		if s.shouldReuseEntry(entry, isolation, proxyKey, poolKey) {
			if markInFlight {
				atomic.AddInt64(&entry.inFlight, 1)
			}
			atomic.StoreInt64(&entry.lastUsed, nowUnix)
			if entry.inHeap {
				s.heapUpdateLocked(entry, nowUnix)
			}
			s.mu.Unlock()
			slog.Debug("tls_fingerprint_reusing_client", "account_id", accountID, "cache_key", cacheKey)
			return entry, nil
		}
		slog.Debug("tls_fingerprint_evicting_stale_client",
			"account_id", accountID,
			"cache_key", cacheKey,
			"proxy_changed", entry.proxyKey != proxyKey,
			"pool_changed", entry.poolKey != poolKey)
		evicted = s.removeClientLocked(evicted, cacheKey, entry)
	}

	evictedIdle := false
	// 超出缓存上限时尝试淘汰
	if enforceLimit && s.maxUpstreamClients() > 0 {
		evicted = s.evictIdleLocked(evicted, now)
		evictedIdle = true
		if len(s.clients) >= s.maxUpstreamClients() {
			var ok bool
			evicted, ok = s.evictOldestIdleLocked(evicted)
			if !ok {
				s.mu.Unlock()
				closeIdleClients(evicted)
				return nil, errUpstreamClientLimitReached
			}
		}
	}

	// 创建带 TLS 指纹的 Transport
	slog.Debug("tls_fingerprint_creating_new_client", "account_id", accountID, "cache_key", cacheKey, "proxy", proxyKey)
	transport, err := buildUpstreamTransportWithTLSFingerprintTimeoutPolicy(settings, parsedProxy, profile, defaultUpstreamTLSHandshakeTimeout, enforcePublicHosts)
	if err != nil {
		s.mu.Unlock()
		closeIdleClients(evicted)
		return nil, fmt.Errorf("build TLS fingerprint transport: %w", err)
	}

	client := &http.Client{
		Transport:     transport,
		CheckRedirect: disallowUpstreamRedirects,
	}

	entry := &upstreamClientEntry{
		client:   client,
		proxyKey: proxyKey,
		poolKey:  poolKey,
	}
	atomic.StoreInt64(&entry.lastUsed, nowUnix)
	if markInFlight {
		atomic.StoreInt64(&entry.inFlight, 1)
	}
	s.addClientLocked(cacheKey, entry, nowUnix)

	if !evictedIdle {
		evicted = s.evictIdleLocked(evicted, now)
	}
	evicted, _ = s.evictOverLimitLocked(evicted)
	s.mu.Unlock()
	closeIdleClients(evicted)
	return entry, nil
}

func (s *httpUpstreamService) shouldValidateResolvedIP() bool {
	if s.cfg == nil {
		return false
	}
	return !s.cfg.Security.URLAllowlist.AllowPrivateHosts
}

// validateRequestHost 校验请求主机的解析结果不落在回环、私网、链路本地或未指定地址。
// 当 !security.url_allowlist.allow_private_hosts 或请求带 WithHTTPUpstreamPublicHostsOnly 时强制校验。
func (s *httpUpstreamService) validateRequestHost(req *http.Request) error {
	publicHostsOnly := req != nil && service.HTTPUpstreamPublicHostsOnly(req.Context())
	if !s.shouldValidateResolvedIP() && !publicHostsOnly {
		return nil
	}
	if req == nil || req.URL == nil {
		return errors.New("request url is nil")
	}
	host := strings.TrimSpace(req.URL.Hostname())
	if host == "" {
		return errors.New("request host is empty")
	}
	return urlvalidator.ValidateOutboundHost(req.Context(), host, false)
}

func canonicalUpstreamOrigin(u *url.URL) string {
	return urlvalidator.CanonicalOrigin(u)
}

func stripCrossOriginRedirectCredentials(req *http.Request) {
	urlvalidator.StripCrossOriginRedirectCredentials(req)
}

func (s *httpUpstreamService) redirectChecker(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if req == nil || req.URL == nil {
		return errors.New("redirect target url is nil")
	}
	nextScheme := strings.ToLower(strings.TrimSpace(req.URL.Scheme))
	if nextScheme != "http" && nextScheme != "https" {
		return fmt.Errorf("redirect scheme %q is not allowed", req.URL.Scheme)
	}
	for _, prev := range via {
		if prev != nil && prev.URL != nil && strings.EqualFold(prev.URL.Scheme, "https") && nextScheme != "https" {
			return errors.New("redirect from https to non-https is not allowed")
		}
	}
	if s.cfg != nil && s.cfg.Security.URLAllowlist.Enabled {
		allowPrivate := s.cfg.Security.URLAllowlist.AllowPrivateHosts && !service.HTTPUpstreamPublicHostsOnly(req.Context())
		if _, err := urlvalidator.ValidateHTTPSURL(req.URL.String(), urlvalidator.ValidationOptions{
			AllowedHosts:     s.cfg.Security.URLAllowlist.UpstreamHosts,
			RequireAllowlist: true,
			AllowPrivate:     allowPrivate,
		}); err != nil {
			return fmt.Errorf("redirect target is not in allowlist: %w", err)
		}
	}
	if err := s.validateRequestHost(req); err != nil {
		return err
	}
	if len(via) > 0 {
		nextOrigin := canonicalUpstreamOrigin(req.URL)
		for _, prev := range via {
			if prev != nil && prev.URL != nil && canonicalUpstreamOrigin(prev.URL) != nextOrigin {
				stripCrossOriginRedirectCredentials(req)
				break
			}
		}
	}
	return nil
}

// acquireClient 获取或创建客户端，并标记为进行中请求
// 用于请求路径，避免在获取后被淘汰
func (s *httpUpstreamService) acquireClient(proxyURL string, accountID int64, accountConcurrency int) (*upstreamClientEntry, error) {
	return s.acquireClientWithProfile(proxyURL, accountID, accountConcurrency, service.HTTPUpstreamProfileDefault, "", false)
}

// acquireClientWithProfile 获取或创建客户端，并按请求 profile 选择协议策略。
func (s *httpUpstreamService) acquireClientWithProfile(proxyURL string, accountID int64, accountConcurrency int, profile service.HTTPUpstreamProfile, destHost string, publicHostsOnly bool) (*upstreamClientEntry, error) {
	return s.getClientEntryWithPolicy(proxyURL, accountID, accountConcurrency, profile, true, true, destHost, publicHostsOnly)
}

// getOrCreateClient 获取或创建客户端
// 根据隔离策略和参数决定缓存键，处理代理变更和配置变更
//
// 参数:
//   - proxyURL: 代理地址
//   - accountID: 账户 ID
//   - accountConcurrency: 账户并发限制
//
// 返回:
//   - *upstreamClientEntry: 客户端缓存条目
//
// 隔离策略说明:
//   - proxy: 按代理地址隔离，同一代理共享客户端
//   - account: 按账户隔离，同一账户共享客户端（代理变更时重建）
//   - account_proxy: 按账户+代理组合隔离，最细粒度
func (s *httpUpstreamService) getOrCreateClient(proxyURL string, accountID int64, accountConcurrency int) (*upstreamClientEntry, error) {
	return s.getClientEntry(proxyURL, accountID, accountConcurrency, service.HTTPUpstreamProfileDefault, false, false, "")
}

// getClientEntry 获取或创建客户端条目
// markInFlight=true 时会标记进行中请求，用于请求路径防止被淘汰
// enforceLimit=true 时会限制客户端数量，超限且无法淘汰时返回错误
func (s *httpUpstreamService) getClientEntry(proxyURL string, accountID int64, accountConcurrency int, profile service.HTTPUpstreamProfile, markInFlight bool, enforceLimit bool, destHost string) (*upstreamClientEntry, error) {
	return s.getClientEntryWithPolicy(proxyURL, accountID, accountConcurrency, profile, markInFlight, enforceLimit, destHost, false)
}

func (s *httpUpstreamService) getClientEntryWithPolicy(proxyURL string, accountID int64, accountConcurrency int, profile service.HTTPUpstreamProfile, markInFlight bool, enforceLimit bool, destHost string, publicHostsOnly bool) (*upstreamClientEntry, error) {
	// 获取隔离模式
	isolation := s.getIsolationMode()
	// 标准化代理 URL 并解析
	proxyKey, parsedProxy, err := normalizeProxyURL(proxyURL)
	if err != nil {
		return nil, err
	}
	// 根据请求 profile（例如 OpenAI）选择协议模式
	protocolMode := s.resolveProtocolMode(profile, proxyKey, parsedProxy, destHost)
	settings := s.resolvePoolSettings(isolation, accountConcurrency)
	settings = s.applyProfilePoolSettings(settings, profile)
	enforcePublicHosts := s.shouldValidateResolvedIP() || publicHostsOnly
	// 构建缓存键（根据隔离策略不同）；仅公网请求与未强制公网校验的连接池隔离，
	// 防止标记请求复用未标记请求留下的私网/回环空闲连接。
	cacheKey := buildCacheKey(isolation, proxyKey, accountID, protocolMode)
	// 构建连接池配置键（用于检测配置变更）
	poolKey := buildPoolKey(settings, protocolMode)
	if enforcePublicHosts {
		cacheKey += "|public_only"
		poolKey += "|public_only:true"
	}

	now := time.Now()
	nowUnix := now.UnixNano()

	// 读锁快速路径：命中缓存直接返回，减少锁竞争
	s.mu.RLock()
	if entry, ok := s.clients[cacheKey]; ok && s.shouldReuseEntry(entry, isolation, proxyKey, poolKey) {
		if markInFlight {
			atomic.AddInt64(&entry.inFlight, 1)
		}
		atomic.StoreInt64(&entry.lastUsed, nowUnix)
		s.mu.RUnlock()
		return entry, nil
	}
	s.mu.RUnlock()

	// 写锁慢路径：创建或重建客户端
	var evicted []*http.Client
	s.mu.Lock()
	if entry, ok := s.clients[cacheKey]; ok {
		if s.shouldReuseEntry(entry, isolation, proxyKey, poolKey) {
			if markInFlight {
				atomic.AddInt64(&entry.inFlight, 1)
			}
			atomic.StoreInt64(&entry.lastUsed, nowUnix)
			if entry.inHeap {
				s.heapUpdateLocked(entry, nowUnix)
			}
			s.mu.Unlock()
			return entry, nil
		}
		evicted = s.removeClientLocked(evicted, cacheKey, entry)
	}

	evictedIdle := false
	// 超出缓存上限时尝试淘汰，无法淘汰则拒绝新建
	if enforceLimit && s.maxUpstreamClients() > 0 {
		evicted = s.evictIdleLocked(evicted, now)
		evictedIdle = true
		if len(s.clients) >= s.maxUpstreamClients() {
			var ok bool
			evicted, ok = s.evictOldestIdleLocked(evicted)
			if !ok {
				s.mu.Unlock()
				closeIdleClients(evicted)
				return nil, errUpstreamClientLimitReached
			}
		}
	}

	// 缓存未命中或需要重建，创建新客户端
	transport, err := buildUpstreamTransportWithPolicy(settings, parsedProxy, protocolMode, enforcePublicHosts)
	if err != nil {
		s.mu.Unlock()
		closeIdleClients(evicted)
		return nil, fmt.Errorf("build transport: %w", err)
	}
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: disallowUpstreamRedirects,
	}
	entry := &upstreamClientEntry{
		client:       client,
		proxyKey:     proxyKey,
		poolKey:      poolKey,
		protocolMode: protocolMode,
	}
	atomic.StoreInt64(&entry.lastUsed, nowUnix)
	if markInFlight {
		atomic.StoreInt64(&entry.inFlight, 1)
	}
	s.addClientLocked(cacheKey, entry, nowUnix)

	// 执行淘汰策略：先淘汰空闲超时的（若上面未执行过），再淘汰超出数量限制的
	if !evictedIdle {
		evicted = s.evictIdleLocked(evicted, now)
	}
	evicted, _ = s.evictOverLimitLocked(evicted)
	s.mu.Unlock()
	closeIdleClients(evicted)
	return entry, nil
}

// shouldReuseEntry 判断缓存条目是否可复用
// 若代理或连接池配置发生变化，则需要重建客户端
func (s *httpUpstreamService) shouldReuseEntry(entry *upstreamClientEntry, isolation, proxyKey, poolKey string) bool {
	if entry == nil {
		return false
	}
	if isolation == config.ConnectionPoolIsolationAccount && entry.proxyKey != proxyKey {
		return false
	}
	if entry.poolKey != poolKey {
		return false
	}
	return true
}

// releaseUpstreamClientEntry 先刷新 lastUsed 再递减 inFlight，
// 保证并发淘汰路径观察到 inFlight == 0 时一定能看到最新的 lastUsed 时间戳。
func releaseUpstreamClientEntry(entry *upstreamClientEntry) {
	atomic.StoreInt64(&entry.lastUsed, time.Now().UnixNano())
	atomic.AddInt64(&entry.inFlight, -1)
}

// closeIdleClients 在全局锁外批量关闭已淘汰客户端的空闲连接，避免 CloseIdleConnections
// 拉长 s.mu 写锁临界区。
func closeIdleClients(clients []*http.Client) {
	for _, client := range clients {
		if client != nil {
			// 关闭空闲连接，释放系统资源；不会中断活跃连接
			client.CloseIdleConnections()
		}
	}
}

func (s *httpUpstreamService) heapSwapLocked(i, j int) {
	a, b := s.lruHeap[i], s.lruHeap[j]
	s.lruHeap[i], s.lruHeap[j] = b, a
	b.heapIdx = i
	a.heapIdx = j
}

func (s *httpUpstreamService) heapSiftUpLocked(idx int) {
	for idx > 0 {
		parent := (idx - 1) / 2
		if s.lruHeap[parent].lruEnqueued <= s.lruHeap[idx].lruEnqueued {
			break
		}
		s.heapSwapLocked(parent, idx)
		idx = parent
	}
}

func (s *httpUpstreamService) heapSiftDownLocked(idx int) bool {
	start := idx
	n := len(s.lruHeap)
	for {
		left := 2*idx + 1
		if left >= n {
			break
		}
		smallest := left
		if right := left + 1; right < n && s.lruHeap[right].lruEnqueued < s.lruHeap[left].lruEnqueued {
			smallest = right
		}
		if s.lruHeap[idx].lruEnqueued <= s.lruHeap[smallest].lruEnqueued {
			break
		}
		s.heapSwapLocked(idx, smallest)
		idx = smallest
	}
	return idx > start
}

func (s *httpUpstreamService) heapPushLocked(entry *upstreamClientEntry, stamp int64) {
	if entry == nil {
		return
	}
	if entry.inHeap {
		s.heapUpdateLocked(entry, stamp)
		return
	}
	entry.lruEnqueued = stamp
	entry.inHeap = true
	entry.heapIdx = len(s.lruHeap)
	s.lruHeap = append(s.lruHeap, entry)
	s.heapSiftUpLocked(entry.heapIdx)
}

func (s *httpUpstreamService) heapRemoveLocked(entry *upstreamClientEntry) {
	if entry == nil || !entry.inHeap {
		return
	}
	idx := entry.heapIdx
	last := len(s.lruHeap) - 1
	if idx != last {
		moved := s.lruHeap[last]
		s.lruHeap[idx] = moved
		moved.heapIdx = idx
	}
	s.lruHeap[last] = nil
	s.lruHeap = s.lruHeap[:last]
	entry.inHeap = false
	entry.heapIdx = 0
	if idx < len(s.lruHeap) {
		if !s.heapSiftDownLocked(idx) {
			s.heapSiftUpLocked(idx)
		}
	}
}

func (s *httpUpstreamService) heapUpdateLocked(entry *upstreamClientEntry, stamp int64) {
	if entry == nil {
		return
	}
	if !entry.inHeap {
		s.heapPushLocked(entry, stamp)
		return
	}
	prev := entry.lruEnqueued
	entry.lruEnqueued = stamp
	if stamp > prev {
		s.heapSiftDownLocked(entry.heapIdx)
	} else if stamp < prev {
		s.heapSiftUpLocked(entry.heapIdx)
	}
}

func (s *httpUpstreamService) addClientLocked(key string, entry *upstreamClientEntry, nowUnix int64) {
	if s.clients == nil {
		s.clients = make(map[string]*upstreamClientEntry)
	}
	entry.cacheKey = key
	s.clients[key] = entry
	s.heapPushLocked(entry, nowUnix)
}

// syncUntrackedClientsLocked 仅在白盒测试直接读写 s.clients map（绕过 addClientLocked/removeClientLocked）
// 时同步侵入式最小堆；生产路径 len(s.lruHeap) == len(s.clients) 恒成立，O(1) 直接返回。
func (s *httpUpstreamService) syncUntrackedClientsLocked() {
	if len(s.lruHeap) == len(s.clients) {
		return
	}
	for i, cur := range s.lruHeap {
		if cur != nil {
			cur.inHeap = false
			cur.heapIdx = 0
		}
		s.lruHeap[i] = nil
	}
	s.lruHeap = s.lruHeap[:0]
	if len(s.clients) == 0 {
		return
	}
	if cap(s.lruHeap) < len(s.clients) {
		s.lruHeap = make([]*upstreamClientEntry, 0, len(s.clients))
	}
	for k, e := range s.clients {
		if e == nil {
			delete(s.clients, k)
			continue
		}
		e.cacheKey = k
		e.lruEnqueued = atomic.LoadInt64(&e.lastUsed)
		e.inHeap = true
		e.heapIdx = len(s.lruHeap)
		s.lruHeap = append(s.lruHeap, e)
	}
	for i := len(s.lruHeap)/2 - 1; i >= 0; i-- {
		s.heapSiftDownLocked(i)
	}
}

// removeClientLocked 从缓存与最小堆中删除客户端并收集待关闭实例（需持有锁，关闭在锁外执行）。
func (s *httpUpstreamService) removeClientLocked(evicted []*http.Client, key string, entry *upstreamClientEntry) []*http.Client {
	delete(s.clients, key)
	s.heapRemoveLocked(entry)
	if entry != nil && entry.client != nil {
		evicted = append(evicted, entry.client)
	}
	return evicted
}

// evictIdleLocked 从最小堆顶按 lruEnqueued 升序淘汰空闲超时的客户端（需持有锁）。
// 利用最小堆不变式（任意条目 lastUsed >= lruEnqueued >= 堆顶 lruEnqueued）：
// 堆顶未超时即说明全堆均未超时，O(1) 立即返回；已刷新条目按真实 lastUsed 下沉至正确位置，
// 保持堆内时间序不被反转，并限制单次 miss 的检查与淘汰上限。
func (s *httpUpstreamService) evictIdleLocked(evicted []*http.Client, now time.Time) []*http.Client {
	ttl := s.clientIdleTTL()
	if ttl <= 0 {
		return evicted
	}
	s.syncUntrackedClientsLocked()
	cutoff := now.Add(-ttl).UnixNano()

	var skipped []*upstreamClientEntry
	defer func() {
		for _, entry := range skipped {
			// Restore using a stamp that never exceeds lastUsed so the min-heap
			// lower-bound invariant (lruEnqueued <= lastUsed) holds even if a
			// release pauses between storing lastUsed and decrementing inFlight.
			stamp := entry.lruEnqueued
			if lastUsed := atomic.LoadInt64(&entry.lastUsed); lastUsed > stamp {
				stamp = lastUsed
			}
			s.heapPushLocked(entry, stamp)
		}
	}()

	checks := 0
	evictedCount := 0
	for len(s.lruHeap) > 0 && evictedCount < maxIdleEvictCountPerMiss && checks < maxIdleEvictChecksPerMiss {
		entry := s.lruHeap[0]
		// 先检查 inFlight 再读 lastUsed，配合 releaseUpstreamClientEntry 的写序保证不误杀刚释放的条目。
		if atomic.LoadInt64(&entry.inFlight) != 0 {
			if entry.lruEnqueued > cutoff {
				break
			}
			s.heapRemoveLocked(entry)
			skipped = append(skipped, entry)
			checks++
			continue
		}
		lastUsed := atomic.LoadInt64(&entry.lastUsed)
		if lastUsed <= cutoff {
			evicted = s.removeClientLocked(evicted, entry.cacheKey, entry)
			evictedCount++
			continue
		}
		if entry.lruEnqueued > cutoff {
			// 堆顶条目的入队时间与真实最后使用时间均未超时，剩余条目必不早于堆顶，直接结束。
			break
		}
		// 在读锁热路径上被刷新过（lastUsed > cutoff >= lruEnqueued），按真实 lastUsed 下沉。
		s.heapUpdateLocked(entry, lastUsed)
		checks++
	}
	return evicted
}

// evictOldestIdleLocked 从最小堆顶淘汰最久未使用且无活跃请求的客户端（需持有锁）。
// 稳态命中在堆顶 O(log N) 内完成并利用堆不变式早停；若活跃根过多或脏条目预算耗尽，
// 则恢复暂离条目并对堆切片做一次零分配、不改堆结构的精确扫描，避免饱和写锁内重建整堆并严格保证淘汰最老空闲客户端。
func (s *httpUpstreamService) evictOldestIdleLocked(evicted []*http.Client) ([]*http.Client, bool) {
	s.syncUntrackedClientsLocked()
	if len(s.lruHeap) == 0 {
		return evicted, false
	}

	var (
		skipped       []*upstreamClientEntry
		candidate     *upstreamClientEntry
		candidateTime int64
		reconciles    int
		needExactScan bool
	)
	restoreSkipped := func() {
		for _, entry := range skipped {
			lastUsed := atomic.LoadInt64(&entry.lastUsed)
			if lastUsed < entry.lruEnqueued {
				lastUsed = entry.lruEnqueued
			}
			s.heapPushLocked(entry, lastUsed)
		}
		skipped = nil
	}
	defer restoreSkipped()

	for len(s.lruHeap) > 0 {
		entry := s.lruHeap[0]
		// 堆不变式：堆内剩余任意条目 lastUsed >= lruEnqueued >= entry.lruEnqueued。
		// 若当前候选空闲条目的 lastUsed 已不晚于堆顶 lruEnqueued，则候选必为全局最老空闲条目。
		if candidate != nil && candidateTime <= entry.lruEnqueued {
			evicted = s.removeClientLocked(evicted, candidate.cacheKey, candidate)
			return evicted, true
		}
		if atomic.LoadInt64(&entry.inFlight) != 0 {
			if len(skipped) >= maxOldestIdleActiveSkips {
				needExactScan = true
				break
			}
			// 活跃条目不可淘汰：先暂离堆顶，待选出空闲淘汰目标或触发扫描上限后放回。
			s.heapRemoveLocked(entry)
			skipped = append(skipped, entry)
			continue
		}
		lastUsed := atomic.LoadInt64(&entry.lastUsed)
		if lastUsed <= entry.lruEnqueued {
			if candidate != nil && candidateTime < lastUsed {
				evicted = s.removeClientLocked(evicted, candidate.cacheKey, candidate)
				return evicted, true
			}
			evicted = s.removeClientLocked(evicted, entry.cacheKey, entry)
			return evicted, true
		}
		if candidate == nil || lastUsed < candidateTime {
			candidate = entry
			candidateTime = lastUsed
		}
		s.heapUpdateLocked(entry, lastUsed)
		reconciles++
		if reconciles >= maxOldestIdlePromotions {
			if len(s.lruHeap) > 0 && candidateTime <= s.lruHeap[0].lruEnqueued {
				evicted = s.removeClientLocked(evicted, candidate.cacheKey, candidate)
				return evicted, true
			}
			needExactScan = true
			break
		}
	}

	if needExactScan {
		restoreSkipped()
		var oldest *upstreamClientEntry
		var oldestTime int64
		for _, entry := range s.lruHeap {
			if entry == nil || atomic.LoadInt64(&entry.inFlight) != 0 {
				continue
			}
			lu := atomic.LoadInt64(&entry.lastUsed)
			if oldest == nil || lu < oldestTime {
				oldest = entry
				oldestTime = lu
			}
		}
		if oldest == nil {
			return evicted, false
		}
		evicted = s.removeClientLocked(evicted, oldest.cacheKey, oldest)
		return evicted, true
	}

	if candidate == nil {
		return evicted, false
	}
	evicted = s.removeClientLocked(evicted, candidate.cacheKey, candidate)
	return evicted, true
}

// evictOverLimitLocked 淘汰超出数量限制的客户端（需持有锁）
// 使用 LRU 策略，优先淘汰最久未使用且无活跃请求的客户端
func (s *httpUpstreamService) evictOverLimitLocked(evicted []*http.Client) ([]*http.Client, bool) {
	maxClients := s.maxUpstreamClients()
	if maxClients <= 0 {
		return evicted, false
	}
	hasEvicted := false
	// 循环淘汰直到满足数量限制
	for len(s.clients) > maxClients {
		var ok bool
		evicted, ok = s.evictOldestIdleLocked(evicted)
		if !ok {
			return evicted, hasEvicted
		}
		hasEvicted = true
	}
	return evicted, hasEvicted
}

// getIsolationMode 获取连接池隔离模式
// 从配置中读取，无效值回退到 account_proxy 模式
//
// 返回:
//   - string: 隔离模式（proxy/account/account_proxy）
func (s *httpUpstreamService) getIsolationMode() string {
	if s.cfg == nil {
		return config.ConnectionPoolIsolationAccountProxy
	}
	mode := strings.ToLower(strings.TrimSpace(s.cfg.Gateway.ConnectionPoolIsolation))
	if mode == "" {
		return config.ConnectionPoolIsolationAccountProxy
	}
	switch mode {
	case config.ConnectionPoolIsolationProxy, config.ConnectionPoolIsolationAccount, config.ConnectionPoolIsolationAccountProxy:
		return mode
	default:
		return config.ConnectionPoolIsolationAccountProxy
	}
}

// maxUpstreamClients 获取最大客户端缓存数量
// 从配置中读取，无效值使用默认值
func (s *httpUpstreamService) maxUpstreamClients() int {
	if s.cfg == nil {
		return defaultMaxUpstreamClients
	}
	if s.cfg.Gateway.MaxUpstreamClients > 0 {
		return s.cfg.Gateway.MaxUpstreamClients
	}
	return defaultMaxUpstreamClients
}

// clientIdleTTL 获取客户端空闲回收阈值
// 从配置中读取，无效值使用默认值
func (s *httpUpstreamService) clientIdleTTL() time.Duration {
	if s.cfg == nil {
		return time.Duration(defaultClientIdleTTLSeconds) * time.Second
	}
	if s.cfg.Gateway.ClientIdleTTLSeconds > 0 {
		return time.Duration(s.cfg.Gateway.ClientIdleTTLSeconds) * time.Second
	}
	return time.Duration(defaultClientIdleTTLSeconds) * time.Second
}

// resolvePoolSettings 解析连接池配置
// 根据隔离策略和账户并发数动态调整连接池参数
//
// 参数:
//   - isolation: 隔离模式
//   - accountConcurrency: 账户并发限制
//
// 返回:
//   - poolSettings: 连接池配置
//
// 说明:
//   - 账户隔离模式下，连接池大小与账户并发数对应
//   - 这确保了单账户不会占用过多连接资源
func (s *httpUpstreamService) resolvePoolSettings(isolation string, accountConcurrency int) poolSettings {
	settings := defaultPoolSettings(s.cfg)
	// 账户隔离模式下，根据账户并发数调整连接池大小，同时保留至少 4 个空闲连接槽位
	// 以避免低并发账号反复重建 TCP/TLS 连接。
	if (isolation == config.ConnectionPoolIsolationAccount || isolation == config.ConnectionPoolIsolationAccountProxy) && accountConcurrency > 0 {
		idleConns := max(accountConcurrency, 4)
		settings.maxIdleConns = idleConns
		settings.maxIdleConnsPerHost = idleConns
		settings.maxConnsPerHost = accountConcurrency
	}
	return settings
}

func (s *httpUpstreamService) applyProfilePoolSettings(settings poolSettings, profile service.HTTPUpstreamProfile) poolSettings {
	switch profile {
	case service.HTTPUpstreamProfileDeepSeekTools:
		settings.responseHeaderTimeout = 0
	case service.HTTPUpstreamProfileOpenAI:
		settings.responseHeaderTimeout = 0
		if s != nil && s.cfg != nil && s.cfg.Gateway.OpenAIResponseHeaderTimeout > 0 {
			settings.responseHeaderTimeout = time.Duration(s.cfg.Gateway.OpenAIResponseHeaderTimeout) * time.Second
		}
	case service.HTTPUpstreamProfileOpenAIImages:
		settings.responseHeaderTimeout = defaultResponseHeaderTimeout
		if s != nil && s.cfg != nil && s.cfg.Gateway.OpenAIResponseHeaderTimeout > 0 {
			settings.responseHeaderTimeout = time.Duration(s.cfg.Gateway.OpenAIResponseHeaderTimeout) * time.Second
		}
	case service.HTTPUpstreamProfileGrok:
		// Grok can stall before its first byte under capacity pressure. Keep the
		// generic 600s gateway timeout from turning one request into a 10-minute
		// resource hold; streaming after headers is unaffected.
		settings.responseHeaderTimeout = 120 * time.Second
		if s != nil && s.cfg != nil {
			settings.responseHeaderTimeout = time.Duration(s.cfg.Gateway.GrokResponseHeaderTimeout) * time.Second
		}
	}
	return settings
}

// buildPoolKey 构建连接池配置键，用于检测连接池配置变更。
func buildPoolKey(settings poolSettings, protocolMode string) string {
	base := fmt.Sprintf(
		"idle:%d|idle_host:%d|max:%d|idle_timeout:%s|header_timeout:%s",
		settings.maxIdleConns,
		settings.maxIdleConnsPerHost,
		settings.maxConnsPerHost,
		settings.idleConnTimeout,
		settings.responseHeaderTimeout,
	)
	if protocolMode == "" || protocolMode == upstreamProtocolModeDefault {
		return base
	}
	return base + "|proto:" + protocolMode
}

// buildCacheKey 构建客户端缓存键
// 根据隔离策略决定缓存键的组成
//
// 参数:
//   - isolation: 隔离模式
//   - proxyKey: 代理标识
//   - accountID: 账户 ID
//
// 返回:
//   - string: 缓存键
//
// 缓存键格式:
//   - proxy 模式: "proxy:{proxyKey}"
//   - account 模式: "account:{accountID}"
//   - account_proxy 模式: "account:{accountID}|proxy:{proxyKey}"
func buildCacheKey(isolation, proxyKey string, accountID int64, protocolMode string) string {
	var base string
	switch isolation {
	case config.ConnectionPoolIsolationAccount:
		base = fmt.Sprintf("account:%d", accountID)
	case config.ConnectionPoolIsolationAccountProxy:
		base = fmt.Sprintf("account:%d|proxy:%s", accountID, proxyKey)
	default:
		base = fmt.Sprintf("proxy:%s", proxyKey)
	}
	if protocolMode != "" && protocolMode != upstreamProtocolModeDefault {
		base += "|proto:" + protocolMode
	}
	return base
}

func (s *httpUpstreamService) resolveOpenAIHTTP2Settings() openAIHTTP2Settings {
	settings := openAIHTTP2Settings{
		enabled:                   false,
		allowProxyFallbackToHTTP1: true,
		fallbackErrorThreshold:    defaultOpenAIHTTP2FallbackErrorThreshold,
		fallbackWindow:            defaultOpenAIHTTP2FallbackWindow,
		fallbackTTL:               defaultOpenAIHTTP2FallbackTTL,
	}
	if s == nil || s.cfg == nil {
		return settings
	}
	cfg := s.cfg.Gateway.OpenAIHTTP2
	settings.enabled = cfg.Enabled
	settings.allowProxyFallbackToHTTP1 = cfg.AllowProxyFallbackToHTTP1
	if cfg.FallbackErrorThreshold > 0 {
		settings.fallbackErrorThreshold = cfg.FallbackErrorThreshold
	}
	if cfg.FallbackWindowSeconds > 0 {
		settings.fallbackWindow = time.Duration(cfg.FallbackWindowSeconds) * time.Second
	}
	if cfg.FallbackTTLSeconds > 0 {
		settings.fallbackTTL = time.Duration(cfg.FallbackTTLSeconds) * time.Second
	}
	return settings
}

func isOfficialOpenAIUpstreamHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return false
	}
	if i := strings.IndexByte(h, ':'); i >= 0 {
		h = h[:i]
	}
	h = strings.TrimSuffix(h, ".")
	return h == "api.openai.com" ||
		h == "chatgpt.com" ||
		strings.HasSuffix(h, ".openai.com") ||
		strings.HasSuffix(h, ".chatgpt.com")
}

func (s *httpUpstreamService) resolveProtocolMode(profile service.HTTPUpstreamProfile, proxyKey string, parsedProxy *url.URL, destHost string) string {
	if profile == service.HTTPUpstreamProfileLongStream {
		// Only official Google hosts are safe for H2 + 10s/5s PING keepalive.
		// Third-party Gemini relays / custom base_urls frequently stall before
		// the first HEADERS frame or mishandle HTTP/2 PING.
		if destHost != "" && !service.IsOfficialGoogleUpstreamHost(destHost) {
			return upstreamProtocolModeDefault
		}
		return upstreamProtocolModeLongStreamH2
	}
	if profile == service.HTTPUpstreamProfileGrok {
		return upstreamProtocolModeGrok
	}
	if profile == service.HTTPUpstreamProfileOpenAIImages {
		// Image edits/generations can sit minutes with no HTTP/2 frames.
		// H2 idle PING then kills the connection: "timeout awaiting response headers".
		return upstreamProtocolModeOpenAIH1
	}
	if profile == service.HTTPUpstreamProfileOpenAIHarvest {
		return upstreamProtocolModeOpenAIH1NoReuse
	}
	if profile != service.HTTPUpstreamProfileOpenAI {
		return upstreamProtocolModeDefault
	}
	// Third-party OpenAI-compatible hosts often stall before the
	// first HEADERS frame and mishandle HTTP/2 PING. Force HTTP/1.1 so a slow
	// first byte is not aborted as "timeout awaiting response headers".
	if destHost != "" && !isOfficialOpenAIUpstreamHost(destHost) {
		return upstreamProtocolModeOpenAIH1
	}
	settings := s.resolveOpenAIHTTP2Settings()
	if !settings.enabled {
		return upstreamProtocolModeOpenAIH1
	}
	if parsedProxy == nil {
		return upstreamProtocolModeOpenAIH2
	}
	scheme := strings.ToLower(parsedProxy.Scheme)
	if scheme != "http" && scheme != "https" {
		return upstreamProtocolModeOpenAIH2
	}
	if settings.allowProxyFallbackToHTTP1 && s.isOpenAIHTTP2FallbackActive(proxyKey) {
		return upstreamProtocolModeOpenAIH1Fallback
	}
	return upstreamProtocolModeOpenAIH2
}

func (s *httpUpstreamService) isOpenAIHTTP2FallbackActive(proxyKey string) bool {
	raw, ok := s.openAIHTTP2Fallbacks.Load(proxyKey)
	if !ok {
		return false
	}
	state, ok := raw.(*openAIHTTP2FallbackState)
	if !ok || state == nil {
		return false
	}
	return state.isFallbackActive(time.Now())
}

func (s *httpUpstreamService) getOrCreateOpenAIHTTP2FallbackState(proxyKey string) *openAIHTTP2FallbackState {
	state := &openAIHTTP2FallbackState{}
	actual, _ := s.openAIHTTP2Fallbacks.LoadOrStore(proxyKey, state)
	cached, ok := actual.(*openAIHTTP2FallbackState)
	if !ok || cached == nil {
		return state
	}
	return cached
}

func isHTTPProxyKey(proxyKey string) bool {
	return strings.HasPrefix(proxyKey, "http://") || strings.HasPrefix(proxyKey, "https://")
}

func isOpenAIHTTP2CompatibilityError(err error) bool {
	if err == nil {
		return false
	}
	if isUpstreamTimeoutError(err) {
		return false
	}
	msg := strings.ToLower(err.Error())
	if msg == "" {
		return false
	}
	markers := []string{
		"alpn",
		"no application protocol",
		"protocol error",
		"stream error",
		"goaway",
		"refused_stream",
		"frame too large",
	}
	for _, marker := range markers {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

func isUpstreamTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	msg := strings.ToLower(err.Error())
	if msg == "" {
		return false
	}
	timeoutMarkers := []string{
		"timeout awaiting response headers",
		"i/o timeout",
		"context deadline exceeded",
		"client.timeout exceeded while awaiting headers",
		"tls handshake timeout",
	}
	for _, marker := range timeoutMarkers {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

func (s *httpUpstreamService) recordOpenAIHTTP2Failure(profile service.HTTPUpstreamProfile, protocolMode, proxyKey string, err error) {
	if profile != service.HTTPUpstreamProfileOpenAI || protocolMode != upstreamProtocolModeOpenAIH2 {
		return
	}
	settings := s.resolveOpenAIHTTP2Settings()
	if !settings.enabled || !settings.allowProxyFallbackToHTTP1 {
		return
	}
	if !isHTTPProxyKey(proxyKey) || !isOpenAIHTTP2CompatibilityError(err) {
		return
	}
	state := s.getOrCreateOpenAIHTTP2FallbackState(proxyKey)
	activated, until := state.recordFailure(time.Now(), settings.fallbackErrorThreshold, settings.fallbackWindow, settings.fallbackTTL)
	if activated {
		slog.Warn("openai_http2_proxy_fallback_activated",
			"proxy", proxyKey,
			"fallback_until", until.Format(time.RFC3339))
	}
}

func (s *httpUpstreamService) recordOpenAIHTTP2Success(profile service.HTTPUpstreamProfile, protocolMode, proxyKey string) {
	if profile != service.HTTPUpstreamProfileOpenAI || protocolMode != upstreamProtocolModeOpenAIH2 {
		return
	}
	if !isHTTPProxyKey(proxyKey) {
		return
	}
	raw, ok := s.openAIHTTP2Fallbacks.Load(proxyKey)
	if !ok {
		return
	}
	state, ok := raw.(*openAIHTTP2FallbackState)
	if !ok || state == nil {
		return
	}
	state.resetErrorWindow()
}

func (s *openAIHTTP2FallbackState) isFallbackActive(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fallbackUntil.IsZero() {
		return false
	}
	if now.Before(s.fallbackUntil) {
		return true
	}
	s.fallbackUntil = time.Time{}
	return false
}

func (s *openAIHTTP2FallbackState) resetErrorWindow() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.windowStart = time.Time{}
	s.errorCount = 0
}

func (s *openAIHTTP2FallbackState) recordFailure(now time.Time, threshold int, window, ttl time.Duration) (bool, time.Time) {
	if threshold <= 0 {
		threshold = defaultOpenAIHTTP2FallbackErrorThreshold
	}
	if window <= 0 {
		window = defaultOpenAIHTTP2FallbackWindow
	}
	if ttl <= 0 {
		ttl = defaultOpenAIHTTP2FallbackTTL
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.fallbackUntil.IsZero() && now.Before(s.fallbackUntil) {
		return false, s.fallbackUntil
	}
	if !s.fallbackUntil.IsZero() && !now.Before(s.fallbackUntil) {
		s.fallbackUntil = time.Time{}
	}

	if s.windowStart.IsZero() || now.Sub(s.windowStart) > window {
		s.windowStart = now
		s.errorCount = 0
	}
	s.errorCount++
	if s.errorCount < threshold {
		return false, time.Time{}
	}

	s.fallbackUntil = now.Add(ttl)
	s.windowStart = time.Time{}
	s.errorCount = 0
	return true, s.fallbackUntil
}

// normalizeProxyURL 标准化代理 URL
// 处理空值和解析错误，返回标准化的键和解析后的 URL
//
// 参数:
//   - raw: 原始代理 URL 字符串
//
// 返回:
//   - string: 标准化的代理键（空返回 "direct"）
//   - *url.URL: 解析后的 URL（空返回 nil）
//   - error: 非空代理 URL 解析失败时返回错误（禁止回退到直连）
func normalizeProxyURL(raw string) (string, *url.URL, error) {
	_, parsed, err := proxyurl.Parse(raw)
	if err != nil {
		return "", nil, err
	}
	if parsed == nil {
		return directProxyKey, nil, nil
	}
	// 规范化：小写 scheme/host，去除路径和查询参数
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = strings.ToLower(parsed.Host)
	parsed.Path = ""
	parsed.RawPath = ""
	parsed.RawQuery = ""
	parsed.Fragment = ""
	parsed.ForceQuery = false
	if hostname := parsed.Hostname(); hostname != "" {
		port := parsed.Port()
		if (parsed.Scheme == "http" && port == "80") || (parsed.Scheme == "https" && port == "443") {
			port = ""
		}
		hostname = strings.ToLower(hostname)
		if port != "" {
			parsed.Host = net.JoinHostPort(hostname, port)
		} else {
			parsed.Host = hostname
		}
	}
	return parsed.String(), parsed, nil
}

// defaultPoolSettings 获取默认连接池配置
// 从全局配置中读取，无效值使用常量默认值
//
// 参数:
//   - cfg: 全局配置
//
// 返回:
//   - poolSettings: 连接池配置
func defaultPoolSettings(cfg *config.Config) poolSettings {
	maxIdleConns := defaultMaxIdleConns
	maxIdleConnsPerHost := defaultMaxIdleConnsPerHost
	maxConnsPerHost := defaultMaxConnsPerHost
	idleConnTimeout := defaultIdleConnTimeout
	responseHeaderTimeout := defaultResponseHeaderTimeout

	if cfg != nil {
		if cfg.Gateway.MaxIdleConns > 0 {
			maxIdleConns = cfg.Gateway.MaxIdleConns
		}
		if cfg.Gateway.MaxIdleConnsPerHost > 0 {
			maxIdleConnsPerHost = cfg.Gateway.MaxIdleConnsPerHost
		}
		if cfg.Gateway.MaxConnsPerHost >= 0 {
			maxConnsPerHost = cfg.Gateway.MaxConnsPerHost
		}
		if cfg.Gateway.IdleConnTimeoutSeconds > 0 {
			idleConnTimeout = time.Duration(cfg.Gateway.IdleConnTimeoutSeconds) * time.Second
		}
		if cfg.Gateway.ResponseHeaderTimeout >= 0 {
			responseHeaderTimeout = time.Duration(cfg.Gateway.ResponseHeaderTimeout) * time.Second
		}
	}

	return poolSettings{
		maxIdleConns:          maxIdleConns,
		maxIdleConnsPerHost:   maxIdleConnsPerHost,
		maxConnsPerHost:       maxConnsPerHost,
		idleConnTimeout:       idleConnTimeout,
		responseHeaderTimeout: responseHeaderTimeout,
	}
}

// newUpstreamDialer 构建上游 Transport 的 TCP dialer。
//
// 必须显式提供：http.Transport 的 DialContext 为 nil 时使用零值 net.Dialer，
// 建连没有任何超时上限，只能等内核 TCP 重传耗尽（Linux 约 130 秒）。
func newUpstreamDialer() *net.Dialer {
	return &net.Dialer{
		Timeout: defaultUpstreamDialTimeout,
		KeepAliveConfig: net.KeepAliveConfig{
			Enable:   true,
			Idle:     upstreamKeepAliveIdle,
			Interval: upstreamKeepAliveInterval,
			Count:    upstreamKeepAliveCount,
		},
		Control: upstreamDialControl,
	}
}

// publicHostsOnlyDialContext 让带 WithHTTPUpstreamPublicHostsOnly 标记的请求在「拨号期」也只能连公网。
//
// validateRequestHost 只在发请求前解析一次，Transport 建连时会再解析一次：两次解析之间
// 域名被改指内网（DNS rebinding）时，前一次校验形同虚设。标记请求因此改走
// urlvalidator.NewSafeDialContext——解析一次、要求全部地址为公网、再直接对已校验的 IP 拨号，
// 不存在「校验一个地址、连接另一个地址」的窗口，失败只返回固定的 ErrOutboundTargetNotAllowed。
// 未标记的请求原样走 base，行为不变。
var upstreamPublicSafeDialFactory atomic.Pointer[func() func(ctx context.Context, network, addr string) (net.Conn, error)]

func newUpstreamPublicSafeDialContext() func(ctx context.Context, network, addr string) (net.Conn, error) {
	if fn := upstreamPublicSafeDialFactory.Load(); fn != nil && *fn != nil {
		return (*fn)()
	}
	return urlvalidator.NewSafeDialContext(urlvalidator.OutboundPolicy{})
}

func publicHostsOnlyDialContext(base func(ctx context.Context, network, addr string) (net.Conn, error)) func(ctx context.Context, network, addr string) (net.Conn, error) {
	guarded := newUpstreamPublicSafeDialContext()
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if service.HTTPUpstreamPublicHostsOnly(ctx) {
			return guarded(ctx, network, addr)
		}
		return base(ctx, network, addr)
	}
}

func upstreamDirectDialContext(base func(ctx context.Context, network, addr string) (net.Conn, error), enforcePublicHosts bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if enforcePublicHosts {
		return newUpstreamPublicSafeDialContext()
	}
	return publicHostsOnlyDialContext(base)
}

// buildUpstreamTransport 构建上游请求的 Transport
// 使用配置文件中的连接池参数，支持生产环境调优
//
// 参数:
//   - settings: 连接池配置
//   - proxyURL: 代理 URL（nil 表示直连）
//
// 返回:
//   - *http.Transport: 配置好的 Transport 实例
//   - error: 代理配置错误
//
// Transport 参数说明:
//   - DialContext: DNS 解析 + TCP 建连超时（不设置则无上限，退化为内核默认重传）
//   - TLSHandshakeTimeout: TLS 握手超时
//   - MaxIdleConns: 所有主机的最大空闲连接总数
//   - MaxIdleConnsPerHost: 每主机最大空闲连接数（影响连接复用率）
//   - MaxConnsPerHost: 每主机最大连接数（达到后新请求等待）
//   - IdleConnTimeout: 空闲连接超时（超时后关闭）
//   - ResponseHeaderTimeout: 等待响应头超时（不影响流式传输）
func buildUpstreamTransport(settings poolSettings, proxyURL *url.URL, protocolMode string) (*http.Transport, error) {
	return buildUpstreamTransportWithPolicy(settings, proxyURL, protocolMode, false)
}

// sharedUpstreamTLSSessionCache enables TLS 1.2/1.3 session resumption across
// non-fingerprint upstream transports to reduce handshake CPU overhead.
var sharedUpstreamTLSSessionCache = tls.NewLRUClientSessionCache(4096)

func buildUpstreamTransportWithPolicy(settings poolSettings, proxyURL *url.URL, protocolMode string, enforcePublicHosts bool) (*http.Transport, error) {
	// 无论直连还是经代理，拨号期均统一挂载 upstreamDirectDialContext：
	//   - enforcePublicHosts=true：强制走 SafeDialContext（封堵代理跳与直连的私网/回环/DNS rebinding）；
	//   - enforcePublicHosts=false：按请求 ctx 上的 HTTPUpstreamPublicHostsOnly 标记动态拦截，
	//     未标记的主站允许私网代理维持原样，分站自营账号始终强制校验证明公网代理跳。
	dial := upstreamDirectDialContext(newUpstreamDialer().DialContext, enforcePublicHosts)
	transport := &http.Transport{
		DialContext:           dial,
		TLSHandshakeTimeout:   defaultUpstreamTLSHandshakeTimeout,
		MaxIdleConns:          settings.maxIdleConns,
		MaxIdleConnsPerHost:   settings.maxIdleConnsPerHost,
		MaxConnsPerHost:       settings.maxConnsPerHost,
		IdleConnTimeout:       settings.idleConnTimeout,
		ResponseHeaderTimeout: settings.responseHeaderTimeout,
		ReadBufferSize:        defaultUpstreamReadBufferSize,
		WriteBufferSize:       defaultUpstreamWriteBufferSize,
	}
	if protocolMode != upstreamProtocolModeOpenAIH1NoReuse {
		transport.TLSClientConfig = &tls.Config{
			ClientSessionCache: sharedUpstreamTLSSessionCache,
		}
	}
	switch protocolMode {
	case upstreamProtocolModeLongStreamH2:
		transport.ForceAttemptHTTP2 = true
		// 显式配置 http2 并启用 PING 健康探测，剔除代理/NAT 静默掐断的死连接，
		// 避免请求挂在死连接上直到 TCP 重传超时（分钟级）。
		if err := enableHTTP2KeepAlive(transport); err != nil {
			return nil, err
		}
	case upstreamProtocolModeOpenAIH2:
		transport.ForceAttemptHTTP2 = true
		// Official OpenAI HTTP/2: do not idle-PING while waiting for the first
		// Responses HEADERS frame. A 10s ReadIdleTimeout is what produced
		// "http2: timeout awaiting response headers" on slow first-byte hops.
		if err := configureHTTP2(transport); err != nil {
			return nil, err
		}
	case upstreamProtocolModeOpenAIH1:
		transport.ForceAttemptHTTP2 = false
		transport.TLSNextProto = make(map[string]func(string, *tls.Conn) http.RoundTripper)
	case upstreamProtocolModeOpenAIH1NoReuse:
		// Harvest must open a fresh CONNECT each attempt so the harvest proxy can rotate egress IPs.
		transport.ForceAttemptHTTP2 = false
		transport.DisableKeepAlives = true
		transport.MaxIdleConns = 0
		transport.MaxIdleConnsPerHost = 0
		transport.TLSNextProto = make(map[string]func(string, *tls.Conn) http.RoundTripper)
	case upstreamProtocolModeOpenAIH1Fallback:
		// 显式禁用 HTTP/2，确保代理不兼容场景回退到 HTTP/1.1。
		transport.ForceAttemptHTTP2 = false
		transport.TLSNextProto = make(map[string]func(string, *tls.Conn) http.RoundTripper)
	}
	if err := proxyutil.ConfigureTransportProxyWithDialer(transport, proxyURL, dial); err != nil {
		return nil, err
	}
	return transport, nil
}

// enableHTTP2KeepAlive 在 http.Transport 上显式配置 HTTP/2 并启用连接健康探测。
// Go 默认惰性配置 http2 且 ReadIdleTimeout=0（不发健康 PING），无法检测被代理/NAT
// 静默掐断的死连接。此处主动设置 ReadIdleTimeout/PingTimeout，让死连接被提前 PING
// 出并关闭，请求得以重建连接而非挂到 TCP 重传超时。返回底层 *http2.Transport 便于测试。
func configureHTTP2(transport *http.Transport) error {
	if transport.Protocols == nil {
		protocols := new(http.Protocols)
		protocols.SetHTTP1(true)
		protocols.SetHTTP2(true)
		transport.Protocols = protocols
	} else {
		transport.Protocols.SetHTTP2(true)
	}
	return nil
}

func enableHTTP2KeepAlive(transport *http.Transport) error {
	if err := configureHTTP2(transport); err != nil {
		return err
	}
	if transport.HTTP2 == nil {
		transport.HTTP2 = &http.HTTP2Config{}
	}
	transport.HTTP2.SendPingTimeout = longStreamHTTP2ReadIdleTimeout
	transport.HTTP2.PingTimeout = longStreamHTTP2PingTimeout
	return nil
}

// buildUpstreamTransportWithTLSFingerprint 构建带 TLS 指纹伪装的 Transport
// 使用 utls 库模拟 Claude CLI 的 TLS 指纹
//
// 参数:
//   - settings: 连接池配置
//   - proxyURL: 代理 URL（nil 表示直连）
//   - profile: TLS 指纹配置
//
// 返回:
//   - *http.Transport: 配置好的 Transport 实例
//   - error: 配置错误
//
// 代理类型处理:
//   - nil/空: 直连，使用 TLSFingerprintDialer
//   - http/https: HTTP 代理，使用 HTTPProxyDialer（CONNECT 隧道 + utls 握手）
//   - socks5: SOCKS5 代理，使用 SOCKS5ProxyDialer（SOCKS5 隧道 + utls 握手）
func buildUpstreamTransportWithTLSFingerprint(settings poolSettings, proxyURL *url.URL, profile *tlsfingerprint.Profile) (*http.Transport, error) {
	return buildUpstreamTransportWithTLSFingerprintTimeoutPolicy(settings, proxyURL, profile, defaultUpstreamTLSHandshakeTimeout, false)
}

func buildUpstreamTransportWithTLSFingerprintTimeout(settings poolSettings, proxyURL *url.URL, profile *tlsfingerprint.Profile, tlsHandshakeTimeout time.Duration) (*http.Transport, error) {
	return buildUpstreamTransportWithTLSFingerprintTimeoutPolicy(settings, proxyURL, profile, tlsHandshakeTimeout, false)
}

func buildUpstreamTransportWithTLSFingerprintTimeoutPolicy(settings poolSettings, proxyURL *url.URL, profile *tlsfingerprint.Profile, tlsHandshakeTimeout time.Duration, enforcePublicHosts bool) (*http.Transport, error) {
	baseDirectDial := upstreamDirectDialContext(newUpstreamDialer().DialContext, enforcePublicHosts)
	transport := &http.Transport{
		DialContext:           baseDirectDial,
		TLSHandshakeTimeout:   tlsHandshakeTimeout,
		MaxIdleConns:          settings.maxIdleConns,
		MaxIdleConnsPerHost:   settings.maxIdleConnsPerHost,
		MaxConnsPerHost:       settings.maxConnsPerHost,
		IdleConnTimeout:       settings.idleConnTimeout,
		ResponseHeaderTimeout: settings.responseHeaderTimeout,
		ReadBufferSize:        defaultUpstreamReadBufferSize,
		WriteBufferSize:       defaultUpstreamWriteBufferSize,
		// 禁用默认的 TLS，我们使用自定义的 DialTLSContext
		ForceAttemptHTTP2: false,
	}

	// 根据代理类型选择合适的 TLS 指纹 Dialer。
	// net/http.Transport 在设置 DialTLSContext 后会忽略 Transport.TLSHandshakeTimeout，
	// 因此必须在自定义 DialTLSContext 路径中显式施加握手超时并在握手完成后解除 deadline，
	// 避免对端停滞在 TLS 握手阶段同时不影响后续长流式传输。
	// 同时所有分支都必须显式配置 DialContext / Proxy，禁止 DialContext==nil 且 Proxy==nil
	// 导致明文 HTTP（例如 302 https->http 降级）绕过安全拨号或逃逸代理。
	if proxyURL == nil {
		// 直连：DialContext 与 DialTLSContext 共享同一安全拨号器 baseDirectDial
		// （含超时/keepalive 与公网拨号守卫），拨号成功后仅在 TLS 握手窗口设置连接 deadline。
		slog.Debug("tls_fingerprint_transport_direct")
		dialWithHandshakeDeadline := func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := baseDirectDial(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			if tlsHandshakeTimeout > 0 {
				if err := conn.SetDeadline(time.Now().Add(tlsHandshakeTimeout)); err != nil {
					_ = conn.Close()
					return nil, err
				}
			}
			return conn, nil
		}
		dialer := tlsfingerprint.NewDialer(profile, dialWithHandshakeDeadline)
		transport.DialTLSContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dialer.DialTLSContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			if tlsHandshakeTimeout > 0 {
				if err := conn.SetDeadline(time.Time{}); err != nil {
					_ = conn.Close()
					return nil, err
				}
			}
			return conn, nil
		}
	} else {
		scheme := strings.ToLower(proxyURL.Scheme)
		switch scheme {
		case "socks5", "socks5h":
			// SOCKS5 代理：HTTPS 走 SOCKS5ProxyDialer，非 HTTPS 通过 ConfigureTransportProxyWithDialer
			// 写入的 SOCKS5 DialContext 转发；两路均通过 baseDirectDial 建连到代理本身，
			// 绝不逃逸代理直连目标，也阻断代理跳私网/DNS rebinding。
			slog.Debug("tls_fingerprint_transport_socks5", "proxy", proxyURL.Host)
			if err := proxyutil.ConfigureTransportProxyWithDialer(transport, proxyURL, baseDirectDial); err != nil {
				return nil, err
			}
			socks5Dialer := tlsfingerprint.NewSOCKS5ProxyDialerWithDialer(profile, proxyURL, baseDirectDial)
			transport.DialTLSContext = wrapDialTLSWithHandshakeTimeout(socks5Dialer.DialTLSContext, tlsHandshakeTimeout)
		case "https":
			// The fingerprint dialer emits a plaintext CONNECT preface and cannot
			// establish TLS to an HTTPS proxy. Keep proxy routing via net/http.
			return buildUpstreamTransportWithPolicy(settings, proxyURL, upstreamProtocolModeDefault, enforcePublicHosts)
		case "http":
			// HTTP 代理：HTTPS 走 HTTPProxyDialer（CONNECT 隧道 + utls 握手），
			// 因此 Proxy 函数仅对非 HTTPS 返回代理地址（对 https 返回 nil 以避免 net/http
			// 跳过 DialTLSContext 破坏 TLS 指纹），同时保证明文 http 请求与 CONNECT 代理跳
			// 均经过 baseDirectDial 安全拨号，绝不逃逸代理或绕过公网校验。
			slog.Debug("tls_fingerprint_transport_http_connect", "proxy", proxyURL.Host)
			httpDialer := tlsfingerprint.NewHTTPProxyDialerWithDialer(profile, proxyURL, baseDirectDial)
			transport.DialTLSContext = wrapDialTLSWithHandshakeTimeout(httpDialer.DialTLSContext, tlsHandshakeTimeout)
			transport.DialContext = baseDirectDial
			proxyCopy := *proxyURL
			transport.Proxy = func(req *http.Request) (*url.URL, error) {
				if req != nil && req.URL != nil && strings.EqualFold(req.URL.Scheme, "https") {
					return nil, nil
				}
				return &proxyCopy, nil
			}
		default:
			// 未知代理类型，回退到普通代理配置（无 TLS 指纹）
			slog.Debug("tls_fingerprint_transport_unknown_scheme_fallback", "scheme", scheme)
			if err := proxyutil.ConfigureTransportProxyWithDialer(transport, proxyURL, baseDirectDial); err != nil {
				return nil, err
			}
		}
	}

	return transport, nil
}

func wrapDialTLSWithHandshakeTimeout(
	base func(ctx context.Context, network, addr string) (net.Conn, error),
	timeout time.Duration,
) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if base == nil || timeout <= 0 {
		return base
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return base(dialCtx, network, addr)
	}
}

// trackedBody 带跟踪功能的响应体包装器
// 在 Close 时执行回调，用于更新请求计数
type trackedBody struct {
	io.ReadCloser // 原始响应体
	once          sync.Once
	onClose       func() // 关闭时的回调函数
}

// Close 关闭响应体并执行回调
// 使用 sync.Once 确保回调只执行一次
func (b *trackedBody) Close() error {
	err := b.ReadCloser.Close()
	if b.onClose != nil {
		b.once.Do(b.onClose)
	}
	return err
}

// wrapTrackedBody 包装响应体以跟踪关闭事件
// 用于在响应体关闭时更新 inFlight 计数
//
// 参数:
//   - body: 原始响应体
//   - onClose: 关闭时的回调函数
//
// 返回:
//   - io.ReadCloser: 包装后的响应体
func wrapTrackedBody(body io.ReadCloser, onClose func()) io.ReadCloser {
	if body == nil {
		return body
	}
	return &trackedBody{ReadCloser: body, onClose: onClose}
}

type pooledUpstreamGzipReader struct {
	gr *gzip.Reader
	br *bufio.Reader
}

var (
	upstreamZstdDecoderPool sync.Pool
	upstreamZstdBufPool     sync.Pool
	upstreamGzipReaderPool  sync.Pool
	upstreamBrotliPool      sync.Pool
	upstreamFlatePool       sync.Pool
)

const (
	upstreamZstdDecoderMaxWindow = 8 << 20  // 8 MiB max decompression window
	upstreamZstdDecoderMaxMemory = 16 << 20 // 16 MiB max decoder memory
)

func acquireUpstreamZstdDecoder(r io.Reader) (*zstd.Decoder, error) {
	if dec, ok := upstreamZstdDecoderPool.Get().(*zstd.Decoder); ok && dec != nil {
		if err := dec.Reset(r); err != nil {
			dec.Close()
			return nil, err
		}
		return dec, nil
	}
	return zstd.NewReader(
		r,
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderMaxWindow(upstreamZstdDecoderMaxWindow),
		zstd.WithDecoderMaxMemory(upstreamZstdDecoderMaxMemory),
	)
}

func releaseUpstreamZstdDecoder(dec *zstd.Decoder) {
	if dec == nil {
		return
	}
	if err := dec.Reset(nil); err != nil {
		dec.Close()
		return
	}
	upstreamZstdDecoderPool.Put(dec)
}

func acquireUpstreamBufioReader(r io.Reader) *bufio.Reader {
	if br, ok := upstreamZstdBufPool.Get().(*bufio.Reader); ok && br != nil {
		br.Reset(r)
		return br
	}
	return bufio.NewReader(r)
}

func releaseUpstreamBufioReader(br *bufio.Reader) {
	if br == nil {
		return
	}
	br.Reset(nil)
	upstreamZstdBufPool.Put(br)
}

func acquireUpstreamGzipReader(r io.Reader) (*pooledUpstreamGzipReader, error) {
	var p *pooledUpstreamGzipReader
	if pooled, ok := upstreamGzipReaderPool.Get().(*pooledUpstreamGzipReader); ok && pooled != nil {
		p = pooled
		p.br.Reset(r)
	} else {
		p = &pooledUpstreamGzipReader{br: bufio.NewReader(r)}
	}
	var err error
	if p.gr == nil {
		p.gr, err = gzip.NewReader(p.br)
	} else {
		err = p.gr.Reset(p.br)
	}
	if err != nil {
		p.br.Reset(nil)
		if p.gr != nil {
			p.gr.Header = gzip.Header{}
		}
		upstreamGzipReaderPool.Put(p)
		return nil, err
	}
	return p, nil
}

func releaseUpstreamGzipReader(p *pooledUpstreamGzipReader) {
	if p == nil {
		return
	}
	if p.gr != nil {
		_ = p.gr.Close()
		p.gr.Header = gzip.Header{}
	}
	// p.br implements flate.Reader so both gzip.Reader.r and its internal flate
	// decompressor read exclusively from p.br; Reset(nil) severs the body reference.
	p.br.Reset(nil)
	upstreamGzipReaderPool.Put(p)
}

func acquireUpstreamBrotliReader(r io.Reader) *brotli.Reader {
	if br, ok := upstreamBrotliPool.Get().(*brotli.Reader); ok && br != nil {
		_ = br.Reset(r)
		return br
	}
	return brotli.NewReader(r)
}

func releaseUpstreamBrotliReader(br *brotli.Reader) {
	if br == nil {
		return
	}
	_ = br.Reset(nil)
	upstreamBrotliPool.Put(br)
}

func acquireUpstreamFlateReader(r io.Reader) io.ReadCloser {
	if fr, ok := upstreamFlatePool.Get().(io.ReadCloser); ok && fr != nil {
		if resetter, ok := fr.(flate.Resetter); ok && resetter.Reset(r, nil) == nil {
			return fr
		}
		_ = fr.Close()
	}
	return flate.NewReader(r)
}

func releaseUpstreamFlateReader(fr io.ReadCloser) {
	if fr == nil {
		return
	}
	_ = fr.Close()
	if resetter, ok := fr.(flate.Resetter); ok && resetter.Reset(nil, nil) == nil {
		upstreamFlatePool.Put(fr)
	}
}

// decompressResponseBody 根据 Content-Encoding 解压响应体。
// 当请求显式设置了 accept-encoding 时，Go 的 Transport 不会自动解压，需要手动处理。
// 解压成功后会删除 Content-Encoding 和 Content-Length header（长度已不准确）。
func decompressResponseBody(resp *http.Response) {
	if resp == nil || resp.Body == nil {
		return
	}
	ce := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	if ce == "" {
		return
	}

	originalBody := resp.Body
	var reader io.Reader
	var release func()
	switch ce {
	case "gzip":
		p, err := acquireUpstreamGzipReader(resp.Body)
		if err != nil {
			return // 解压失败，保持原样
		}
		reader = p.gr
		release = func() {
			releaseUpstreamGzipReader(p)
		}
	case "br":
		br := acquireUpstreamBrotliReader(resp.Body)
		reader = br
		release = func() {
			releaseUpstreamBrotliReader(br)
		}
	case "deflate":
		fr := acquireUpstreamFlateReader(resp.Body)
		reader = fr
		release = func() {
			releaseUpstreamFlateReader(fr)
		}
	case "zstd":
		bufferedBody := acquireUpstreamBufioReader(resp.Body)
		resp.Body = &decompressedBody{
			reader: bufferedBody,
			closer: originalBody,
			release: func() {
				releaseUpstreamBufioReader(bufferedBody)
			},
		}

		headerBytes, _ := bufferedBody.Peek(zstd.HeaderMaxSize)
		var header zstd.Header
		if err := header.Decode(headerBytes); err != nil {
			slog.Warn("zstd_decompress_failed", "error", err)
			return
		}

		zr, err := acquireUpstreamZstdDecoder(bufferedBody)
		if err != nil {
			slog.Warn("zstd_decompress_failed", "error", err)
			return
		}
		reader = &zstdResponseReader{reader: zr}
		release = func() {
			releaseUpstreamZstdDecoder(zr)
			releaseUpstreamBufioReader(bufferedBody)
		}
	default:
		return
	}

	resp.Body = &decompressedBody{reader: reader, closer: originalBody, release: release}
	resp.Header.Del("Content-Encoding")
	resp.Header.Del("Content-Length") // 解压后长度不确定
	resp.ContentLength = -1
}

type zstdResponseReader struct {
	reader   io.Reader
	warnOnce sync.Once
}

func (r *zstdResponseReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		r.warnOnce.Do(func() {
			slog.Warn("zstd_decompress_failed", "error", err)
		})
	}
	return n, err
}

// decompressedBody 组合解压 reader 和原始 body 的 close。
type decompressedBody struct {
	reader   io.Reader
	closer   io.Closer
	release  func()
	readMu   sync.Mutex
	once     sync.Once
	closed   bool
	closeErr error
}

func (d *decompressedBody) Read(p []byte) (int, error) {
	d.readMu.Lock()
	defer d.readMu.Unlock()
	if d.closed {
		return 0, io.ErrClosedPipe
	}
	return d.reader.Read(p)
}

func (d *decompressedBody) Close() error {
	d.once.Do(func() {
		// Interrupt network input before waiting for Read or releasing a pooled decoder:
		// decoder state is not Read/Reset/Close safe concurrently.
		d.closeErr = d.closer.Close()
		d.readMu.Lock()
		defer d.readMu.Unlock()
		d.closed = true
		if d.release != nil {
			d.release()
			d.release = nil
		} else if rc, ok := d.reader.(io.Closer); ok {
			_ = rc.Close()
		}
		d.reader = nil
	})
	return d.closeErr
}

// executeUpstreamRequestWithIdleConnRetry wraps the outbound payload for
// mid-stream release, executes the request with observation, and performs at
// most one immediate retry on a fresh connection when Go's net/http returns
// errServerClosedIdle ("http: server closed idle connection").
//
// In Go's net/http, errServerClosedIdle is only produced when the peer closed
// an idle keep-alive connection before accepting the request, so replaying once
// via GetBody does not risk double-billing non-idempotent POST requests. Other
// transport errors (EOF, connection reset, timeout, cancellation) are never
// retried here.
func executeUpstreamRequestWithIdleConnRetry(client *http.Client, req *http.Request) (*http.Request, *http.Response, func(), error) {
	if req == nil {
		resp, err := observedUpstreamRequest(client, req)
		return req, resp, func() {}, err
	}

	hadBody := req.Body != nil && req.Body != http.NoBody
	var origEmptyBody io.ReadCloser
	if !hadBody {
		origEmptyBody = req.Body
	}
	canReplay := httpclient.CanReplayRequestBody(req)
	releaseAttempt1 := wrapUpstreamRequestPayloadForRelease(req)

	resp, err := observedUpstreamRequest(client, req)
	if err == nil || !canReplay || !httpclient.IsServerClosedIdleError(err) {
		return req, resp, releaseAttempt1, err
	}

	retryReq, freshBody, ok := httpclient.CloneRequestForIdleConnRetry(req, origEmptyBody, hadBody)
	if !ok {
		return req, resp, releaseAttempt1, err
	}

	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if req.Body != nil && req.Body != http.NoBody {
		_ = req.Body.Close()
	}

	var retryWrappedBody *releasableRequestBody
	if freshBody != nil && freshBody != http.NoBody {
		retryWrappedBody = &releasableRequestBody{rc: freshBody}
		retryReq.Body = retryWrappedBody
	}

	host, path := "", ""
	if req.URL != nil {
		host = req.URL.Host
		path = req.URL.Path
	}
	slog.Debug("upstream_idle_conn_retry",
		"method", req.Method,
		"host", host,
		"path", path,
	)

	retryResp, retryErr := observedUpstreamRequest(client, retryReq)
	releaseAll := func() {
		releaseAttempt1()
		if retryWrappedBody != nil {
			retryWrappedBody.Release()
		}
	}
	return retryReq, retryResp, releaseAll, retryErr
}

// Observe the existing transport without buffering, replaying, changing its
// status or owning cancellation used for billing by the caller.
func observedUpstreamRequest(client *http.Client, req *http.Request) (result *http.Response, resultErr error) {
	accountID := requestcapture.AccountFromContext(req.Context())
	req, trace := requesttiming.StartAttempt(req, accountID, 0)
	defer func() { trace.Response(result, resultErr) }()
	req, zoAttempt := zerooutputdiag.StartAttempt(req)
	if zoAttempt != nil && accountID > 0 {
		zoAttempt.SetAccountID(accountID)
	}
	defer func() { zoAttempt.ObserveResponse(result, resultErr) }()
	_, observe := requestcapture.FromContext(req.Context()).ObserveHTTPRequest(req, accountID)
	defer func() { observe(result, resultErr) }()
	result, resultErr = servertiming.Do(client, req)
	if result != nil {
		decompressResponseBody(result)
	}
	return result, resultErr
}

type releasableRequestBody struct {
	mu     sync.Mutex
	rc     io.ReadCloser
	closed bool
}

func (b *releasableRequestBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	rc := b.rc
	b.mu.Unlock()
	if rc == nil {
		return 0, io.EOF
	}
	return rc.Read(p)
}

func (b *releasableRequestBody) Close() error {
	b.mu.Lock()
	rc := b.rc
	b.rc = nil
	b.closed = true
	b.mu.Unlock()
	if rc == nil {
		return nil
	}
	err := rc.Close()
	if r, ok := rc.(interface{ Release() }); ok {
		r.Release()
	}
	return err
}

// Release detaches the wrapped reader only if the transport has already closed
// it. Keeping b.rc intact while an HTTP/2 upload is still streaming prevents
// premature EOF truncation and guarantees Close runs on the underlying reader.
func (b *releasableRequestBody) Release() {
	b.mu.Lock()
	if !b.closed {
		b.mu.Unlock()
		return
	}
	rc := b.rc
	b.rc = nil
	b.mu.Unlock()
	if r, ok := rc.(interface{ Release() }); ok {
		r.Release()
	}
}

type releasableRequestGetBody struct {
	mu sync.Mutex
	fn func() (io.ReadCloser, error)
}

func (g *releasableRequestGetBody) get() (io.ReadCloser, error) {
	g.mu.Lock()
	fn := g.fn
	g.mu.Unlock()
	if fn == nil {
		return nil, errors.New("request body already released")
	}
	return fn()
}

func (g *releasableRequestGetBody) release() {
	g.mu.Lock()
	g.fn = nil
	g.mu.Unlock()
}

func wrapUpstreamRequestPayloadForRelease(req *http.Request) func() {
	if req == nil {
		return func() {}
	}
	var rb *releasableRequestBody
	if req.Body != nil && req.Body != http.NoBody {
		rb = &releasableRequestBody{rc: req.Body}
		req.Body = rb
	}
	var gb *releasableRequestGetBody
	if req.GetBody != nil {
		gb = &releasableRequestGetBody{fn: req.GetBody}
		req.GetBody = gb.get
	}
	return func() {
		if rb != nil {
			rb.Release()
		}
		if gb != nil {
			gb.release()
		}
	}
}

// clearCallerRequestPayload detaches Body and GetBody from the caller's request
// object only when it is distinct from the cloned request handed to RoundTrip.
// Transport-owned requests and resp.Request are never mutated; payload memory
// is released via releasableRequestBody.Close and releasableRequestGetBody.release.
func clearCallerRequestPayload(origReq, transportReq *http.Request) {
	if origReq != nil && origReq != transportReq {
		origReq.Body = nil
		origReq.GetBody = nil
	}
}
