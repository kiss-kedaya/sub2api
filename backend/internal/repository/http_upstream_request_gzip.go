package repository

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"maps"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/requestcapture"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/klauspost/compress/gzip"
)

const (
	defaultUpstreamRequestGzipMinBytes       = 4096
	maxUpstreamRequestGzipBytes              = 32 * 1024 * 1024
	upstreamRequestGzipMinSavingsBytes       = 64
	upstreamRequestGzipSmallPoolCap          = 64 * 1024
	upstreamRequestGzipMediumPoolCap         = 256 * 1024
	upstreamRequestGzipLargePoolCap          = 1024 * 1024
	upstreamRequestGzipXLargePoolCap         = 4 * 1024 * 1024
	upstreamRequestGzipEarlyAbortMinBytes    = 64 * 1024
	upstreamRequestGzipEarlyAbortCheckStep   = 64 * 1024
	upstreamRequestGzipUnsupportedTTL        = 10 * time.Minute
	upstreamRequestGzipAutoSupportedTTL      = 24 * time.Hour
	upstreamRequestGzipAutoUnsupportedTTL    = 6 * time.Hour
	upstreamRequestGzipAutoProbeLeaseTTL     = 60 * time.Second
	upstreamRequestGzipAutoMaxCachedOrigins  = 1024
	upstreamRequestGzipProbeTransportMaxWait = 5 * time.Second
	upstreamRequestGzipErrorPeekBytes        = 4096
)

var (
	errUpstreamGzipBodyTooLarge        = errors.New("upstream request body exceeds gzip size cap")
	errUpstreamGzipIncompressible      = errors.New("upstream request body is incompressible")
	errUpstreamGzipBodyUnavailable     = errors.New("upstream request body is unavailable for gzip retry")
	errUpstreamGzipRetryLengthMismatch = errors.New("upstream request gzip retry compressed length mismatch")
)

var upstreamRequestGzipWriterPool = sync.Pool{
	New: func() any {
		w, err := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		if err != nil {
			return gzip.NewWriter(io.Discard)
		}
		return w
	},
}

var upstreamRequestGzipBufSmallPool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, upstreamRequestGzipSmallPoolCap))
	},
}

var upstreamRequestGzipBufMediumPool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, upstreamRequestGzipMediumPoolCap))
	},
}

var upstreamRequestGzipBufLargePool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, upstreamRequestGzipLargePoolCap))
	},
}

var upstreamRequestGzipBufXLargePool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, upstreamRequestGzipXLargePoolCap))
	},
}

var upstreamRequestGzipCopyBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 32*1024)
		return &b
	},
}

func estimateUpstreamRequestGzipCap(contentLength int64) int {
	if contentLength <= 0 {
		return upstreamRequestGzipSmallPoolCap
	}
	if contentLength >= int64(maxUpstreamRequestGzipBytes)*4 {
		return maxUpstreamRequestGzipBytes
	}
	// BestSpeed (level 1) gzip on mixed JSON/code/reasoning payloads typically
	// compresses 2.2-3.5x (~28-45% of raw size). Sizing at contentLength/2 + 512
	// keeps requests up to ~8MiB inside the existing pooled tiers
	// (64KiB/256KiB/1MiB/4MiB) while avoiding frequent mid-stream bytes.growSlice
	// reallocations. For ~8-16MiB payloads, stay on the 4MiB XLargePool tier
	// rather than falling off the pool into unpooled per-request allocations;
	// above ~16MiB fall back to contentLength/4 + 512 (capped at 32MiB).
	est := int(contentLength/2) + 512
	if est > upstreamRequestGzipXLargePoolCap {
		quarter := int(contentLength/4) + 512
		if quarter <= upstreamRequestGzipXLargePoolCap {
			return upstreamRequestGzipXLargePoolCap
		}
		est = quarter
	}
	if est < 8192 {
		return 8192
	}
	if est > maxUpstreamRequestGzipBytes {
		return maxUpstreamRequestGzipBytes
	}
	return est
}

func getUpstreamRequestGzipBuffer(estimatedSize int) *bytes.Buffer {
	var (
		buf     *bytes.Buffer
		tierCap int
	)
	switch {
	case estimatedSize <= upstreamRequestGzipSmallPoolCap:
		tierCap = upstreamRequestGzipSmallPoolCap
		if v, ok := upstreamRequestGzipBufSmallPool.Get().(*bytes.Buffer); ok && v != nil {
			buf = v
		}
	case estimatedSize <= upstreamRequestGzipMediumPoolCap:
		tierCap = upstreamRequestGzipMediumPoolCap
		if v, ok := upstreamRequestGzipBufMediumPool.Get().(*bytes.Buffer); ok && v != nil {
			buf = v
		}
	case estimatedSize <= upstreamRequestGzipLargePoolCap:
		tierCap = upstreamRequestGzipLargePoolCap
		if v, ok := upstreamRequestGzipBufLargePool.Get().(*bytes.Buffer); ok && v != nil {
			buf = v
		}
	case estimatedSize <= upstreamRequestGzipXLargePoolCap:
		tierCap = upstreamRequestGzipXLargePoolCap
		if v, ok := upstreamRequestGzipBufXLargePool.Get().(*bytes.Buffer); ok && v != nil {
			buf = v
		}
	default:
		return bytes.NewBuffer(make([]byte, 0, estimatedSize))
	}
	if buf == nil {
		return bytes.NewBuffer(make([]byte, 0, tierCap))
	}
	buf.Reset()
	if buf.Cap() < estimatedSize {
		return bytes.NewBuffer(make([]byte, 0, tierCap))
	}
	return buf
}

func putUpstreamRequestGzipBuffer(buf *bytes.Buffer) {
	if buf == nil {
		return
	}
	c := buf.Cap()
	switch {
	case c < upstreamRequestGzipSmallPoolCap || c > upstreamRequestGzipXLargePoolCap:
		// Drop undersized (<64KiB) or oversized (>4MiB) buffers.
	case c < upstreamRequestGzipMediumPoolCap:
		// [64KiB, 256KiB) -> 64KiB pool (guaranteed Cap >= 64KiB, zero gaps, zero poisoning).
		buf.Reset()
		upstreamRequestGzipBufSmallPool.Put(buf)
	case c < upstreamRequestGzipLargePoolCap:
		// [256KiB, 1MiB) -> 256KiB pool (guaranteed Cap >= 256KiB).
		buf.Reset()
		upstreamRequestGzipBufMediumPool.Put(buf)
	case c < upstreamRequestGzipXLargePoolCap:
		// [1MiB, 4MiB) -> 1MiB pool (guaranteed Cap >= 1MiB).
		buf.Reset()
		upstreamRequestGzipBufLargePool.Put(buf)
	default:
		// == 4MiB -> 4MiB pool (guaranteed Cap == 4MiB).
		buf.Reset()
		upstreamRequestGzipBufXLargePool.Put(buf)
	}
}

// pooledGzipBuffer manages zero-copy pooled compressed payload ownership.
// When attached to an outbound request via intoReadCloser, gzipReq.Body is the
// sole owner (refs=1), so net/http.Transport returns the buffer to the pool as
// soon as the request body finishes writing (~10ms) instead of pinning it across
// the entire upstream TTFT wait.
type pooledGzipBuffer struct {
	mu          sync.Mutex
	buf         *bytes.Buffer
	refs        int32
	transferred bool
	returned    atomic.Bool
}

func newPooledGzipBuffer(buf *bytes.Buffer) *pooledGzipBuffer {
	return &pooledGzipBuffer{
		buf:  buf,
		refs: 1,
	}
}

func (p *pooledGzipBuffer) bytes() []byte {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.buf == nil {
		return nil
	}
	return p.buf.Bytes()
}

func (p *pooledGzipBuffer) refCount() int32 {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.refs
}

func (p *pooledGzipBuffer) release() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.refs <= 0 {
		p.mu.Unlock()
		return
	}
	p.refs--
	if p.refs > 0 || p.buf == nil {
		p.mu.Unlock()
		return
	}
	buf := p.buf
	p.buf = nil
	p.mu.Unlock()
	putUpstreamRequestGzipBuffer(buf)
	p.returned.Store(true)
}

// intoReadCloser transfers the initial ownership ref of pooledGzipBuffer to the
// returned ReadCloser so Closing the body immediately releases the buffer back
// to the tiered pool.
func (p *pooledGzipBuffer) intoReadCloser() io.ReadCloser {
	if p == nil {
		return http.NoBody
	}
	p.mu.Lock()
	if p.buf == nil || p.refs <= 0 {
		p.mu.Unlock()
		return http.NoBody
	}
	if !p.transferred {
		p.transferred = true
	} else {
		p.refs++
	}
	data := p.buf.Bytes()
	p.mu.Unlock()
	return &pooledGzipReadCloser{
		owner:  p,
		reader: bytes.NewReader(data),
	}
}

// pooledGzipReadCloser synchronizes Read and Close so an overlapping Close
// (e.g., idle-conn retry cleanup while Transport writeLoop is exiting) never
// returns the underlying pooled buffer while a concurrent Read is still
// reading from buf.Bytes(). The *bytes.Reader is intentionally not embedded so
// unlocked WriteTo/ReadAt/Seek methods cannot bypass mu.
type pooledGzipReadCloser struct {
	mu     sync.Mutex
	owner  *pooledGzipBuffer
	reader *bytes.Reader
	closed atomic.Bool
}

func (r *pooledGzipReadCloser) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.reader == nil {
		return 0, io.EOF
	}
	return r.reader.Read(p)
}

func (r *pooledGzipReadCloser) Close() error {
	r.mu.Lock()
	r.reader = nil
	shouldRelease := r.closed.CompareAndSwap(false, true)
	owner := r.owner
	r.mu.Unlock()
	if shouldRelease && owner != nil {
		owner.release()
	}
	return nil
}

type upstreamGzipOriginStatus uint8

const (
	upstreamGzipOriginUnknown upstreamGzipOriginStatus = iota
	upstreamGzipOriginProbing
	upstreamGzipOriginSupported
	upstreamGzipOriginUnsupported
)

type upstreamGzipAttemptMode uint8

const (
	upstreamGzipAttemptSkip upstreamGzipAttemptMode = iota
	upstreamGzipAttemptAllowlisted
	upstreamGzipAttemptSupported
	upstreamGzipAttemptProbe
)

type upstreamGzipOriginEntry struct {
	key       string
	hostKey   string
	status    upstreamGzipOriginStatus
	probeID   uint64
	expiresAt int64
	updatedAt int64
}

type upstreamGzipAttempt struct {
	state     *upstreamRequestGzipState
	cacheKey  string
	hostKey   string
	mode      upstreamGzipAttemptMode
	probeID   uint64
	rawBytes  int64
	gzipBytes int
}

// upstreamRequestGzipState 保存已编译的上游请求体 gzip 静态白名单与按 origin 学习的自适应能力缓存。
// 热路径读取通过 atomic.Pointer 发布的只读快照实现零锁竞争、零分配；写路径串行持锁并严格受 maxEntries 上限约束。
type upstreamRequestGzipState struct {
	autoEnabled          bool
	exactOriginHostPorts map[string]struct{}
	exactHostPorts       map[string]struct{}
	bareHosts            map[string]struct{}
	minBytes             int
	unsupportedTTL       time.Duration
	autoSupportedTTL     time.Duration
	autoUnsupportedTTL   time.Duration
	probeLeaseTTL        time.Duration
	maxEntries           int
	nowFn                func() time.Time

	cacheSnap   atomic.Pointer[map[string]*upstreamGzipOriginEntry]
	mu          sync.Mutex
	entries     map[string]*upstreamGzipOriginEntry
	nextProbeID uint64
}

func normalizeGzipAllowlistHost(raw string) string {
	host := strings.ToLower(strings.TrimSpace(raw))
	host = strings.Trim(host, "[]")
	host = strings.TrimRight(host, ".")
	if host == "" {
		return ""
	}
	if addr, err := netip.ParseAddr(host); err == nil && addr.Zone() == "" {
		return addr.Unmap().String()
	}
	return host
}

func defaultPortForHTTPSScheme(scheme string) string {
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}

func couldBeIPLiteral(host string) bool {
	if strings.IndexByte(host, ':') >= 0 {
		return true
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		if (c < '0' || c > '9') && c != '.' {
			return false
		}
	}
	return len(host) > 0
}

func appendNormalizedUpstreamGzipOrigin(dst []byte, u *url.URL) ([]byte, int, bool) {
	if u == nil {
		return nil, 0, false
	}
	schemeRaw := strings.TrimSpace(u.Scheme)
	var scheme, defaultPort string
	switch {
	case strings.EqualFold(schemeRaw, "https"):
		scheme = "https"
		defaultPort = "443"
	case strings.EqualFold(schemeRaw, "http"):
		scheme = "http"
		defaultPort = "80"
	default:
		return nil, 0, false
	}
	rawHost := strings.TrimSpace(u.Hostname())
	rawHost = strings.Trim(rawHost, "[]")
	rawHost = strings.TrimRight(rawHost, ".")
	if rawHost == "" {
		return nil, 0, false
	}
	port := strings.TrimSpace(u.Port())
	if port == "" {
		port = defaultPort
	}
	if port == "" {
		return nil, 0, false
	}

	dst = append(dst, scheme...)
	dst = append(dst, "://"...)
	hostStart := len(dst)

	if couldBeIPLiteral(rawHost) {
		if addr, err := netip.ParseAddr(rawHost); err == nil && addr.Zone() == "" {
			addr = addr.Unmap()
			if addr.Is6() {
				dst = append(dst, '[')
				dst = addr.AppendTo(dst)
				dst = append(dst, ']')
			} else {
				dst = addr.AppendTo(dst)
			}
			dst = append(dst, ':')
			dst = append(dst, port...)
			return dst, hostStart, true
		}
	}

	bracketed := strings.IndexByte(rawHost, ':') >= 0
	if bracketed {
		dst = append(dst, '[')
	}
	hasNonASCII := false
	for i := 0; i < len(rawHost); i++ {
		if rawHost[i] >= 0x80 {
			hasNonASCII = true
			break
		}
	}
	if hasNonASCII {
		dst = append(dst, strings.ToLower(rawHost)...)
	} else {
		for i := 0; i < len(rawHost); i++ {
			c := rawHost[i]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			dst = append(dst, c)
		}
	}
	if bracketed {
		dst = append(dst, ']')
	}

	dst = append(dst, ':')
	dst = append(dst, port...)
	return dst, hostStart, true
}

func originHostKeyFromCacheKey(cacheKey string) string {
	if idx := strings.Index(cacheKey, "://"); idx >= 0 {
		return cacheKey[idx+3:]
	}
	return cacheKey
}

func newUpstreamRequestGzipState(entries []string, minBytes int, autoEnabled bool) *upstreamRequestGzipState {
	if len(entries) == 0 && !autoEnabled {
		return nil
	}
	exactOriginHostPorts := make(map[string]struct{})
	exactHostPorts := make(map[string]struct{})
	bareHosts := make(map[string]struct{})
	for _, raw := range entries {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "://") {
			u, err := url.Parse(entry)
			if err != nil || u.Host == "" || strings.ContainsAny(u.Host, "* \t\r\n/") {
				continue
			}
			scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
			if scheme != "http" && scheme != "https" {
				continue
			}
			host := normalizeGzipAllowlistHost(u.Hostname())
			if host == "" {
				continue
			}
			port := strings.TrimSpace(u.Port())
			if port == "" {
				port = defaultPortForHTTPSScheme(scheme)
			}
			if port == "" {
				continue
			}
			exactOriginHostPorts[scheme+"://"+net.JoinHostPort(host, port)] = struct{}{}
			continue
		}
		entry = strings.TrimRight(entry, "/")
		if entry == "" || strings.ContainsAny(entry, "* \t\r\n/") {
			continue
		}
		if host, port, err := net.SplitHostPort(entry); err == nil {
			host = normalizeGzipAllowlistHost(host)
			port = strings.TrimSpace(port)
			if host != "" && port != "" {
				exactHostPorts[net.JoinHostPort(host, port)] = struct{}{}
			}
			continue
		}
		host := normalizeGzipAllowlistHost(entry)
		if host != "" {
			bareHosts[host] = struct{}{}
		}
	}
	if !autoEnabled && len(exactOriginHostPorts) == 0 && len(exactHostPorts) == 0 && len(bareHosts) == 0 {
		return nil
	}
	if minBytes <= 0 {
		minBytes = defaultUpstreamRequestGzipMinBytes
	}
	return &upstreamRequestGzipState{
		autoEnabled:          autoEnabled,
		exactOriginHostPorts: exactOriginHostPorts,
		exactHostPorts:       exactHostPorts,
		bareHosts:            bareHosts,
		minBytes:             minBytes,
		unsupportedTTL:       upstreamRequestGzipUnsupportedTTL,
		autoSupportedTTL:     upstreamRequestGzipAutoSupportedTTL,
		autoUnsupportedTTL:   upstreamRequestGzipAutoUnsupportedTTL,
		probeLeaseTTL:        upstreamRequestGzipAutoProbeLeaseTTL,
		maxEntries:           upstreamRequestGzipAutoMaxCachedOrigins,
		nowFn:                time.Now,
		entries:              make(map[string]*upstreamGzipOriginEntry),
	}
}

func (g *upstreamRequestGzipState) now() time.Time {
	if g != nil && g.nowFn != nil {
		return g.nowFn()
	}
	return time.Now()
}

func (g *upstreamRequestGzipState) matchURL(u *url.URL) (string, bool) {
	if g == nil || u == nil {
		return "", false
	}
	if len(g.exactOriginHostPorts) == 0 && len(g.exactHostPorts) == 0 && len(g.bareHosts) == 0 {
		return "", false
	}
	hostname := normalizeGzipAllowlistHost(u.Hostname())
	if hostname == "" {
		return "", false
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	port := strings.TrimSpace(u.Port())
	if port == "" {
		port = defaultPortForHTTPSScheme(scheme)
	}
	hostKey := hostname
	if port != "" {
		hostKey = net.JoinHostPort(hostname, port)
	}
	if scheme != "" && port != "" {
		if _, ok := g.exactOriginHostPorts[scheme+"://"+hostKey]; ok {
			return hostKey, true
		}
	}
	if _, ok := g.exactHostPorts[hostKey]; ok {
		return hostKey, true
	}
	if _, ok := g.bareHosts[hostname]; ok {
		return hostKey, true
	}
	return "", false
}

func (g *upstreamRequestGzipState) publishSnapshotLocked() {
	if len(g.entries) == 0 {
		g.cacheSnap.Store(nil)
		return
	}
	snap := maps.Clone(g.entries)
	g.cacheSnap.Store(&snap)
}

func (g *upstreamRequestGzipState) evictIfFullLocked(keepKey string, nowNano int64) {
	if _, exists := g.entries[keepKey]; exists {
		return
	}
	maxEntries := g.maxEntries
	if maxEntries <= 0 {
		maxEntries = upstreamRequestGzipAutoMaxCachedOrigins
	}
	if len(g.entries) < maxEntries {
		return
	}
	for k, e := range g.entries {
		if e == nil || nowNano >= e.expiresAt {
			delete(g.entries, k)
		}
	}
	for len(g.entries) >= maxEntries {
		var (
			victimKey       string
			victimUpdatedAt int64
			victimIsProbing bool
			hasVictim       bool
		)
		for k, e := range g.entries {
			isProbing := e.status == upstreamGzipOriginProbing
			if !hasVictim ||
				(victimIsProbing && !isProbing) ||
				(victimIsProbing == isProbing && e.updatedAt < victimUpdatedAt) {
				victimKey = k
				victimUpdatedAt = e.updatedAt
				victimIsProbing = isProbing
				hasVictim = true
			}
		}
		if !hasVictim {
			break
		}
		delete(g.entries, victimKey)
	}
}

func (g *upstreamRequestGzipState) purgeExpired(cacheKey string, nowNano int64) {
	if g == nil || cacheKey == "" {
		return
	}
	g.mu.Lock()
	if cur, ok := g.entries[cacheKey]; ok && (cur == nil || nowNano >= cur.expiresAt) {
		delete(g.entries, cacheKey)
		g.publishSnapshotLocked()
	}
	g.mu.Unlock()
}

func (g *upstreamRequestGzipState) acquireAttempt(u *url.URL) (string, string, upstreamGzipAttemptMode, uint64) {
	if g == nil || u == nil {
		return "", "", upstreamGzipAttemptSkip, 0
	}
	nowNano := g.now().UnixNano()
	var stackBuf [256]byte
	originBytes, hostStart, hasOrigin := appendNormalizedUpstreamGzipOrigin(stackBuf[:0], u)

	// Explicit allowlist takes priority over auto mode: eligible even when autoEnabled=false,
	// and never throttled behind single-flight probing unless temporarily in unsupported cooldown.
	if matchedHostKey, allowlisted := g.matchURL(u); allowlisted {
		if snap := g.cacheSnap.Load(); snap != nil {
			var (
				entry *upstreamGzipOriginEntry
				ok    bool
			)
			if hasOrigin {
				entry, ok = (*snap)[string(originBytes)]
			} else {
				entry, ok = (*snap)[matchedHostKey]
			}
			if ok && entry != nil && entry.status == upstreamGzipOriginUnsupported {
				if nowNano < entry.expiresAt {
					return "", "", upstreamGzipAttemptSkip, 0
				}
				g.purgeExpired(entry.key, nowNano)
			}
		}
		if hasOrigin {
			originKey := string(originBytes)
			return originKey, originKey[hostStart:], upstreamGzipAttemptAllowlisted, 0
		}
		return matchedHostKey, matchedHostKey, upstreamGzipAttemptAllowlisted, 0
	}

	if !g.autoEnabled || !hasOrigin {
		return "", "", upstreamGzipAttemptSkip, 0
	}

	// Lock-free, zero-allocation hot path: read immutable snapshot published by atomic.Pointer.
	if snap := g.cacheSnap.Load(); snap != nil {
		if entry, ok := (*snap)[string(originBytes)]; ok && entry != nil && nowNano < entry.expiresAt {
			switch entry.status {
			case upstreamGzipOriginSupported:
				return entry.key, entry.hostKey, upstreamGzipAttemptSupported, 0
			case upstreamGzipOriginUnsupported, upstreamGzipOriginProbing:
				return "", "", upstreamGzipAttemptSkip, 0
			}
		}
	}

	// Slow path: unknown or expired origin -> acquire single-flight probe lease.
	g.mu.Lock()
	defer g.mu.Unlock()
	nowNano = g.now().UnixNano()
	if entry, ok := g.entries[string(originBytes)]; ok && entry != nil && nowNano < entry.expiresAt {
		switch entry.status {
		case upstreamGzipOriginSupported:
			return entry.key, entry.hostKey, upstreamGzipAttemptSupported, 0
		case upstreamGzipOriginUnsupported, upstreamGzipOriginProbing:
			return "", "", upstreamGzipAttemptSkip, 0
		}
	}

	originKey := string(originBytes)
	g.evictIfFullLocked(originKey, nowNano)
	canonicalKey := originKey
	if existing, ok := g.entries[originKey]; ok && existing != nil && existing.key != "" {
		canonicalKey = existing.key
	}
	hostKey := originHostKeyFromCacheKey(canonicalKey)
	g.nextProbeID++
	probeID := g.nextProbeID
	leaseTTL := g.probeLeaseTTL
	if leaseTTL <= 0 {
		leaseTTL = upstreamRequestGzipAutoProbeLeaseTTL
	}
	g.entries[canonicalKey] = &upstreamGzipOriginEntry{
		key:       canonicalKey,
		hostKey:   hostKey,
		status:    upstreamGzipOriginProbing,
		probeID:   probeID,
		expiresAt: nowNano + int64(leaseTTL),
		updatedAt: nowNano,
	}
	g.publishSnapshotLocked()
	return canonicalKey, hostKey, upstreamGzipAttemptProbe, probeID
}

func (g *upstreamRequestGzipState) releaseProbe(cacheKey string, probeID uint64) {
	if g == nil || cacheKey == "" || probeID == 0 {
		return
	}
	g.mu.Lock()
	if cur, ok := g.entries[cacheKey]; ok && cur != nil &&
		cur.status == upstreamGzipOriginProbing && cur.probeID == probeID {
		delete(g.entries, cacheKey)
		g.publishSnapshotLocked()
	}
	g.mu.Unlock()
}

func (g *upstreamRequestGzipState) markSupported(cacheKey string) {
	if g == nil || cacheKey == "" {
		return
	}
	ttl := g.autoSupportedTTL
	if ttl <= 0 {
		ttl = upstreamRequestGzipAutoSupportedTTL
	}
	g.mu.Lock()
	nowNano := g.now().UnixNano()
	if cur, ok := g.entries[cacheKey]; ok && cur != nil &&
		cur.status == upstreamGzipOriginUnsupported && nowNano < cur.expiresAt {
		// Never let a stale probe overwrite a fresh unsupported verdict.
		g.mu.Unlock()
		return
	}
	g.evictIfFullLocked(cacheKey, nowNano)
	var canonicalKey string
	if existing, ok := g.entries[cacheKey]; ok && existing != nil && existing.key != "" {
		canonicalKey = existing.key
	} else {
		canonicalKey = strings.Clone(cacheKey)
	}
	g.entries[canonicalKey] = &upstreamGzipOriginEntry{
		key:       canonicalKey,
		hostKey:   originHostKeyFromCacheKey(canonicalKey),
		status:    upstreamGzipOriginSupported,
		expiresAt: nowNano + int64(ttl),
		updatedAt: nowNano,
	}
	g.publishSnapshotLocked()
	g.mu.Unlock()
}

func (g *upstreamRequestGzipState) markUnsupported(cacheKey string, allowlisted bool) {
	if g == nil || cacheKey == "" {
		return
	}
	var ttl time.Duration
	if allowlisted {
		ttl = g.unsupportedTTL
		if ttl <= 0 {
			ttl = upstreamRequestGzipUnsupportedTTL
		}
	} else {
		ttl = g.autoUnsupportedTTL
		if ttl <= 0 {
			ttl = upstreamRequestGzipAutoUnsupportedTTL
		}
	}
	g.mu.Lock()
	nowNano := g.now().UnixNano()
	g.evictIfFullLocked(cacheKey, nowNano)
	var canonicalKey string
	if existing, ok := g.entries[cacheKey]; ok && existing != nil && existing.key != "" {
		canonicalKey = existing.key
	} else {
		canonicalKey = strings.Clone(cacheKey)
	}
	g.entries[canonicalKey] = &upstreamGzipOriginEntry{
		key:       canonicalKey,
		hostKey:   originHostKeyFromCacheKey(canonicalKey),
		status:    upstreamGzipOriginUnsupported,
		expiresAt: nowNano + int64(ttl),
		updatedAt: nowNano,
	}
	g.publishSnapshotLocked()
	g.mu.Unlock()
}

func (s *httpUpstreamService) getRequestGzipState() *upstreamRequestGzipState {
	if s == nil || s.cfg == nil {
		return nil
	}
	s.reqGzipOnce.Do(func() {
		s.reqGzip = newUpstreamRequestGzipState(
			s.cfg.Gateway.UpstreamRequestGzipHosts,
			s.cfg.Gateway.UpstreamRequestGzipMinBytes,
			s.cfg.Gateway.UpstreamRequestGzipAuto,
		)
	})
	return s.reqGzip
}

func isUpstreamGzipEligibleMethod(method string) bool {
	return method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch
}

func isUpstreamJSONContentType(contentType string) bool {
	ct := strings.TrimSpace(contentType)
	if ct == "" {
		return false
	}
	if strings.EqualFold(ct, "application/json") {
		return true
	}
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return false
	}
	mediaType = strings.ToLower(mediaType)
	return mediaType == "application/json" || (strings.HasPrefix(mediaType, "application/") && strings.HasSuffix(mediaType, "+json"))
}

func getHeaderCaseInsensitive(h http.Header, name string) string {
	for k, vals := range h {
		if strings.EqualFold(k, name) {
			for _, v := range vals {
				if trimmed := strings.TrimSpace(v); trimmed != "" {
					return trimmed
				}
			}
		}
	}
	return ""
}

func hasHeaderCaseInsensitive(h http.Header, name string) bool {
	return getHeaderCaseInsensitive(h, name) != ""
}

func delHeaderCaseInsensitive(h http.Header, name string) {
	for k := range h {
		if strings.EqualFold(k, name) {
			delete(h, k)
		}
	}
}

func isSignedUpstreamRequest(req *http.Request) bool {
	if req == nil || len(req.Header) == 0 {
		return false
	}
	for k, vals := range req.Header {
		switch {
		case (len(k) >= 6 && strings.EqualFold(k[:6], "X-Amz-")),
			strings.EqualFold(k, "Content-MD5"),
			strings.EqualFold(k, "Digest"),
			strings.EqualFold(k, "Content-Digest"):
			for _, v := range vals {
				if strings.TrimSpace(v) != "" {
					return true
				}
			}
		case strings.EqualFold(k, "Authorization"):
			for _, v := range vals {
				auth := strings.TrimSpace(v)
				if len(auth) >= 5 && strings.EqualFold(auth[:5], "AWS4-") {
					return true
				}
			}
		}
	}
	return false
}

type cappedGzipWriter struct {
	w       io.Writer
	out     *bytes.Buffer
	limit   int64
	written int64
}

func (c *cappedGzipWriter) Write(p []byte) (int, error) {
	if c.written+int64(len(p)) > c.limit {
		return 0, errUpstreamGzipBodyTooLarge
	}
	total := 0
	for len(p) > 0 {
		chunk := p
		if len(chunk) > upstreamRequestGzipEarlyAbortCheckStep {
			chunk = p[:upstreamRequestGzipEarlyAbortCheckStep]
		}
		n, err := c.w.Write(chunk)
		c.written += int64(n)
		total += n
		if err != nil {
			return total, err
		}
		if c.out != nil && c.written >= upstreamRequestGzipEarlyAbortMinBytes && int64(c.out.Len()) >= c.written {
			return total, errUpstreamGzipIncompressible
		}
		p = p[len(chunk):]
	}
	return total, nil
}

func compressUpstreamRequestBodyFromGetBody(
	getBody func() (io.ReadCloser, error),
	contentLength int64,
	minBytes int,
) (*pooledGzipBuffer, int64, error) {
	if getBody == nil {
		return nil, 0, errUpstreamGzipBodyUnavailable
	}
	rc, err := getBody()
	if err != nil {
		return nil, 0, err
	}
	if rc == nil {
		return nil, 0, errUpstreamGzipBodyUnavailable
	}
	defer func() { _ = rc.Close() }()

	est := estimateUpstreamRequestGzipCap(contentLength)
	buf := getUpstreamRequestGzipBuffer(est)
	handedOff := false
	defer func() {
		if !handedOff {
			putUpstreamRequestGzipBuffer(buf)
		}
	}()

	gz, ok := upstreamRequestGzipWriterPool.Get().(*gzip.Writer)
	if !ok || gz == nil {
		if w, wErr := gzip.NewWriterLevel(buf, gzip.BestSpeed); wErr == nil {
			gz = w
		} else {
			gz = gzip.NewWriter(buf)
		}
	} else {
		gz.Reset(buf)
	}
	defer func() {
		gz.Reset(io.Discard)
		upstreamRequestGzipWriterPool.Put(gz)
	}()

	cw := cappedGzipWriter{
		w:     gz,
		out:   buf,
		limit: maxUpstreamRequestGzipBytes,
	}
	if wt, isWT := rc.(io.WriterTo); isWT {
		if _, err := wt.WriteTo(&cw); err != nil {
			return nil, 0, err
		}
	} else {
		copyBufPtr, ok := upstreamRequestGzipCopyBufPool.Get().(*[]byte)
		if !ok || copyBufPtr == nil || len(*copyBufPtr) == 0 {
			b := make([]byte, 32*1024)
			copyBufPtr = &b
		}
		_, copyErr := io.CopyBuffer(&cw, rc, *copyBufPtr)
		upstreamRequestGzipCopyBufPool.Put(copyBufPtr)
		if copyErr != nil {
			return nil, 0, copyErr
		}
	}
	if err := gz.Close(); err != nil {
		return nil, 0, err
	}
	if cw.written < int64(minBytes) {
		return nil, 0, errUpstreamGzipIncompressible
	}
	compressedLen := buf.Len()
	if compressedLen <= 0 || int64(compressedLen)+upstreamRequestGzipMinSavingsBytes >= cw.written {
		return nil, 0, errUpstreamGzipIncompressible
	}
	handedOff = true
	return newPooledGzipBuffer(buf), cw.written, nil
}

func compressUpstreamRequestBodyPooled(req *http.Request, minBytes int) (*pooledGzipBuffer, int64, bool) {
	if req == nil || req.GetBody == nil {
		return nil, 0, false
	}
	pooled, rawBytes, err := compressUpstreamRequestBodyFromGetBody(req.GetBody, req.ContentLength, minBytes)
	if err != nil {
		return nil, 0, false
	}
	return pooled, rawBytes, true
}

func makeGzipRequestGetBody(origReq *http.Request, expectedCompressedLen, minBytes int) func() (io.ReadCloser, error) {
	if origReq == nil || origReq.GetBody == nil {
		return func() (io.ReadCloser, error) {
			return nil, errUpstreamGzipBodyUnavailable
		}
	}
	origGetBody := origReq.GetBody
	origContentLength := origReq.ContentLength
	return func() (io.ReadCloser, error) {
		retryPooled, _, err := compressUpstreamRequestBodyFromGetBody(origGetBody, origContentLength, minBytes)
		if err != nil {
			return nil, err
		}
		if len(retryPooled.bytes()) != expectedCompressedLen {
			retryPooled.release()
			return nil, errUpstreamGzipRetryLengthMismatch
		}
		return retryPooled.intoReadCloser(), nil
	}
}

func compressUpstreamRequestBody(req *http.Request, minBytes int) ([]byte, int64, bool) {
	pooled, rawBytes, ok := compressUpstreamRequestBodyPooled(req, minBytes)
	if !ok {
		return nil, 0, false
	}
	defer pooled.release()
	data := pooled.bytes()
	out := make([]byte, len(data))
	copy(out, data)
	return out, rawBytes, true
}

func (s *httpUpstreamService) prepareGzipUpstreamRequest(req *http.Request) (*http.Request, upstreamGzipAttempt, bool) {
	state := s.getRequestGzipState()
	if state == nil || req == nil || req.URL == nil {
		return req, upstreamGzipAttempt{}, false
	}
	if req.Body == nil || req.Body == http.NoBody || req.GetBody == nil {
		return req, upstreamGzipAttempt{}, false
	}
	if !isUpstreamGzipEligibleMethod(req.Method) {
		return req, upstreamGzipAttempt{}, false
	}
	if service.HTTPUpstreamRequestGzipDisabled(req.Context()) {
		return req, upstreamGzipAttempt{}, false
	}
	if service.HTTPUpstreamRedirectsAllowed(req.Context()) {
		return req, upstreamGzipAttempt{}, false
	}
	if isGrokCLIProxyRequest(req) {
		return req, upstreamGzipAttempt{}, false
	}
	if requestcapture.FromContext(req.Context()) != nil {
		return req, upstreamGzipAttempt{}, false
	}
	if req.ContentLength < int64(state.minBytes) || req.ContentLength > maxUpstreamRequestGzipBytes {
		return req, upstreamGzipAttempt{}, false
	}
	if hasHeaderCaseInsensitive(req.Header, "Content-Encoding") {
		return req, upstreamGzipAttempt{}, false
	}
	if !isUpstreamJSONContentType(getHeaderCaseInsensitive(req.Header, "Content-Type")) {
		return req, upstreamGzipAttempt{}, false
	}
	if isSignedUpstreamRequest(req) {
		return req, upstreamGzipAttempt{}, false
	}

	cacheKey, hostKey, mode, probeID := state.acquireAttempt(req.URL)
	if mode == upstreamGzipAttemptSkip {
		return req, upstreamGzipAttempt{}, false
	}

	pooled, rawBytes, ok := compressUpstreamRequestBodyPooled(req, state.minBytes)
	if !ok {
		if mode == upstreamGzipAttemptProbe {
			state.releaseProbe(cacheKey, probeID)
		}
		return req, upstreamGzipAttempt{}, false
	}
	compressedLen := len(pooled.bytes())

	gzipReq := req.Clone(req.Context())
	delHeaderCaseInsensitive(gzipReq.Header, "Content-Encoding")
	delHeaderCaseInsensitive(gzipReq.Header, "Content-Length")
	gzipReq.Header.Set("Content-Encoding", "gzip")
	gzipReq.ContentLength = int64(compressedLen)
	gzipReq.Body = pooled.intoReadCloser()
	gzipReq.GetBody = makeGzipRequestGetBody(req, compressedLen, state.minBytes)
	return gzipReq, upstreamGzipAttempt{
		state:     state,
		cacheKey:  cacheKey,
		hostKey:   hostKey,
		mode:      mode,
		probeID:   probeID,
		rawBytes:  rawBytes,
		gzipBytes: compressedLen,
	}, true
}

type gzipPeekMultiReadCloser struct {
	io.Reader
	io.Closer
}

type gzipPeekErrReader struct {
	err error
}

func (r gzipPeekErrReader) Read([]byte) (int, error) {
	return 0, r.err
}

var upstreamGzipUnsupportedErrorPhrases = []string{
	"content-encoding",
	"content encoding",
	`invalid character '\x1f'`,
	`invalid character '\\x1f'`,
	`\u001f`,
	`\x1f`,
	"byte 0x8b",
	"ctrl-char, code 31",
	"invalid utf-8",
	"invalid utf8",
	"not valid utf-8",
	"contain valid utf-8",
	"empty request body",
	"request body is empty",
	"request body cannot be empty",
	"required request body is missing",
	"missing request body",
	"unexpected end of json input",
	// 某些上游（部分 OpenAI 兼容网关 / 图片中转节点）不识别 Content-Encoding: gzip，
	// 把压缩后的二进制直接当 JSON 解析失败，只回一句泛化的请求体 JSON 解析错误
	// （如 "Request body must be JSON."、"Invalid request: invalid JSON request body"、
	// "Failed to parse the request body as JSON" 等），既不含 gzip 也不含 \x1f。
	// 命中后只会透明明文重放一次：若明文同样命中此类错误或返回完全相同的错误体，
	// confirmPlaintextFallbackProvesGzipUnsupported 不会把 origin 误标为不支持。
	"must be json",
	"must be valid json",
	"not valid json",
	"invalid json request body",
	"invalid json body",
	"invalid json payload",
	"invalid json in request body",
	"invalid json format",
	"invalid json syntax",
	"invalid json data",
	"invalid json input",
	`"invalid json"`,
	`"invalid json."`,
	"malformed json",
	"malformed request body",
	"json syntax error",
	"syntax error in json",
	"json parse error",
	"json parsing error",
	"json decode error",
	"json decoding error",
	"json unmarshal error",
	"failed to parse request body",
	"failed to parse the request body",
	"failed to parse json",
	"unable to parse request body",
	"unable to parse json",
	"cannot parse request body",
	"cannot parse json",
	"could not parse request body",
	"could not parse json",
	"error parsing request body",
	"error parsing json",
	"unable to decode request body",
	"failed to decode request body",
	"cannot decode request body",
	"could not decode request body",
	"failed to decode json",
	"unable to decode json",
	"cannot decode json",
	"could not decode json",
	"error decoding json",
	"failed to unmarshal request body",
	"failed to unmarshal json",
	"error unmarshaling",
	"expecting value: line 1 column 1",
	"expected value at line 1 column 1",
	"in json at position 0",
	"无效的json",
	"无效的 json",
	"json格式错误",
	"json 格式错误",
	"json格式不正确",
	"json 格式不正确",
	"json解析失败",
	"json 解析失败",
	"解析请求体失败",
	"请求体不是有效的json",
	"请求体不是有效的 json",
	"unsupported encoding",
	"encoding not supported",
	"unsupported compression",
	"compression not supported",
	"decompress",
	"gunzip",
	// 某些中转站用 gjson/惰性字段扫描读取请求体且不解压 Content-Encoding: gzip，
	// 不会报 JSON 语法错误，而是把 gzip 二进制读成空对象并报顶层必填字段缺失
	// （如 {"error":{"code":"missing_model","message":"model is required"}}）。
	// 命中后透明明文重放一次：若明文同样缺失字段则 confirmPlaintextFallbackProvesGzipUnsupported
	// 返回 false 不会误标 origin 不支持；若明文返回 200/其他业务错则确认该节点不支持 gzip。
	"missing_model",
	"model is required",
	"model field is required",
	"model must be specified",
	"model cannot be empty",
	"model must not be empty",
	"missing required parameter: 'model'",
	`missing required parameter: "model"`,
	"missing field: model",
	`field "model" is required`,
	"field 'model' is required",
	"missing model",
	"empty model",
	"未提供模型",
	"缺少模型",
	"模型不能为空",
	"messages is required",
	"input is required",
	"contents is required",
	"missing required parameter: 'messages'",
	`missing required parameter: "messages"`,
	"missing required parameter: 'input'",
	`missing required parameter: "input"`,
}

var upstreamGzipMentionErrorPhrases = []string{
	"unsupported gzip",
	"gzip not supported",
	"gzip is not supported",
	"gzip encoding",
	"gzip compression",
	"gzip compressed",
	"gzip header",
	"gzip stream",
	"gzip body",
	"gzip payload",
	"gzip data",
	"gzip format",
	"gzip request",
	"invalid gzip",
	"corrupt gzip",
	"malformed gzip",
	"bad gzip",
	"decode gzip",
	"decoding gzip",
	"gzip decode",
	"gzip error",
}

func looksLikeUnsupportedGzipBadRequest(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	if bytes.IndexByte(body, 0x1f) >= 0 {
		return true
	}
	lower := strings.ToLower(string(body))
	trimmed := strings.TrimSpace(lower)
	if trimmed == "invalid json" || trimmed == "invalid json." {
		return true
	}
	for _, phrase := range upstreamGzipUnsupportedErrorPhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	if !strings.Contains(lower, "gzip") {
		return false
	}
	// Require explicit compression/decoding error phrases around "gzip" so ordinary
	// parameter validation errors (e.g. {"type":"invalid_request_error","message":"Unknown model gzip-test"})
	// never trip plaintext replay or negative caching.
	for _, phrase := range upstreamGzipMentionErrorPhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

func peekGzipBadRequestBodyForClassifier(resp *http.Response, rawPrefix []byte) ([]byte, bool, bool) {
	if resp == nil || len(rawPrefix) == 0 {
		return nil, false, false
	}
	ce := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	switch ce {
	case "", "identity":
		return rawPrefix, false, true
	case "gzip", "x-gzip":
		gz, err := gzip.NewReader(bytes.NewReader(rawPrefix))
		if err != nil {
			return nil, false, false
		}
		defer func() { _ = gz.Close() }()
		decoded, err := io.ReadAll(io.LimitReader(gz, upstreamRequestGzipErrorPeekBytes+1))
		if err != nil || len(decoded) == 0 {
			return nil, false, false
		}
		if len(decoded) > upstreamRequestGzipErrorPeekBytes {
			return nil, true, false
		}
		return decoded, false, true
	default:
		// Non-gzip compressed 400 responses (br/zstd/deflate) contain arbitrary
		// binary bytes that could false-positive raw 0x1f checks; skip fallback
		// classification and preserve the compressed stream losslessly.
		return nil, false, false
	}
}

func peekGzipStatusBodyLosslessly(resp *http.Response) ([]byte, bool, bool) {
	if resp == nil || resp.Body == nil || resp.Body == http.NoBody {
		return nil, false, false
	}
	origBody := resp.Body
	// Peek up to limit+1 bytes so we only inspect complete bodies <= 4096 bytes;
	// larger validation responses are restored losslessly without replay or negative caching.
	prefix, err := io.ReadAll(io.LimitReader(origBody, upstreamRequestGzipErrorPeekBytes+1))
	if err != nil {
		resp.Body = &gzipPeekMultiReadCloser{
			Reader: io.MultiReader(bytes.NewReader(prefix), gzipPeekErrReader{err: err}),
			Closer: origBody,
		}
		return nil, false, false
	}
	resp.Body = &gzipPeekMultiReadCloser{
		Reader: io.MultiReader(bytes.NewReader(prefix), origBody),
		Closer: origBody,
	}
	if len(prefix) > upstreamRequestGzipErrorPeekBytes {
		return nil, true, false
	}
	if len(prefix) == 0 {
		return nil, false, false
	}
	return peekGzipBadRequestBodyForClassifier(resp, prefix)
}

func inspectGzipFallbackResponse(resp *http.Response) (bool, []byte) {
	return inspectGzipFallbackResponseForMode(resp, false)
}

func inspectGzipFallbackResponseForMode(resp *http.Response, isProbe bool) (bool, []byte) {
	if resp == nil {
		return false, nil
	}
	switch resp.StatusCode {
	case http.StatusUnsupportedMediaType, http.StatusNotImplemented:
		return true, nil
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		inspectBody, tooLarge, ok := peekGzipStatusBodyLosslessly(resp)
		if tooLarge {
			return false, nil
		}
		if isProbe {
			// During the one-time initial auto-probe for an unknown origin, NEVER assume
			// a 400/422 proves gzip decompression succeeded: relays using lazy JSON scanners
			// (e.g. gjson) return arbitrary 400/422 messages ("missing_model", "参数错误", etc.)
			// when fed raw gzip bytes. Replay plaintext once to verify causality.
			return true, inspectBody
		}
		if ok && looksLikeUnsupportedGzipBadRequest(inspectBody) {
			return true, inspectBody
		}
		if strings.EqualFold(strings.TrimSpace(resp.Header.Get("Accept-Encoding")), "identity") {
			return true, inspectBody
		}
		return false, nil
	default:
		return false, nil
	}
}

func shouldFallbackGzipResponse(resp *http.Response) bool {
	fallback, _ := inspectGzipFallbackResponse(resp)
	return fallback
}

func isGzipSupportConfirmedStatus(statusCode int) bool {
	return statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices
}

func shouldFallbackGzipTransportError(err error, elapsed time.Duration) bool {
	if err == nil || elapsed > upstreamRequestGzipProbeTransportMaxWait {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return false
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return false
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return false
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return false
	}
	var tlsRecordErr tls.RecordHeaderError
	if errors.As(err, &tlsRecordErr) {
		return false
	}
	var certInvalidErr x509.CertificateInvalidError
	if errors.As(err, &certInvalidErr) {
		return false
	}
	var unknownAuthErr x509.UnknownAuthorityError
	if errors.As(err, &unknownAuthErr) {
		return false
	}
	var hostErr x509.HostnameError
	if errors.As(err, &hostErr) {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) {
		return true
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "tls:") ||
		strings.Contains(lower, "x509:") ||
		strings.Contains(lower, "connection refused") ||
		strings.Contains(lower, "no such host") ||
		strings.Contains(lower, "timeout") {
		return false
	}
	for _, sig := range []string{
		"connection reset",
		"forcibly closed",
		"broken pipe",
		"protocol_error",
		"refused_stream",
		"compression_error",
		"frame_size_error",
		"stream error",
		"server sent goaway",
		"malformed http response",
	} {
		if strings.Contains(lower, sig) {
			return true
		}
	}
	return false
}

func confirmPlaintextFallbackProvesGzipUnsupported(
	gzipStatus int,
	gzipErrBody []byte,
	plainResp *http.Response,
	plainErr error,
) bool {
	if plainErr != nil || plainResp == nil {
		return false
	}
	// A transient rate-limit or server error on the plaintext replay says nothing
	// about gzip support; do not let it change the shared origin policy.
	if plainResp.StatusCode == http.StatusTooManyRequests ||
		plainResp.StatusCode >= http.StatusInternalServerError {
		return false
	}
	switch gzipStatus {
	case http.StatusUnsupportedMediaType, http.StatusNotImplemented:
		// If plaintext returns the exact same 415/501 status, the endpoint itself
		// rejected the request rather than gzip encoding.
		return plainResp.StatusCode != gzipStatus
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		// A 400/422 difference alone does not prove gzip is unsupported: the
		// plaintext replay may still report the same request-body parse error.
		if plainResp.StatusCode != http.StatusBadRequest &&
			plainResp.StatusCode != http.StatusUnprocessableEntity {
			return true
		}
		plainBody, tooLarge, ok := peekGzipStatusBodyLosslessly(plainResp)
		if tooLarge {
			return true
		}
		if !ok {
			return plainResp.StatusCode != gzipStatus
		}
		if len(gzipErrBody) > 0 && bytes.Equal(bytes.TrimSpace(plainBody), bytes.TrimSpace(gzipErrBody)) {
			return false
		}
		if looksLikeUnsupportedGzipBadRequest(plainBody) {
			return false
		}
		// When the initial gzip 400/422 did not match any gzip/parse/missing-field phrase
		// and plaintext ALSO returned 400/422, avoid false-negative poisoning when the two
		// business errors only differ by a per-request ID/timestamp.
		if !looksLikeUnsupportedGzipBadRequest(gzipErrBody) {
			return false
		}
		return true
	default:
		return true
	}
}

func executePlaintextFallback(client *http.Client, req *http.Request) (*http.Request, *http.Response, func(), error) {
	plainBody, getBodyErr := req.GetBody()
	if getBodyErr == nil && plainBody != nil {
		if req.Body != nil && req.Body != http.NoBody {
			_ = req.Body.Close()
		}
		plainReq := req.Clone(req.Context())
		plainReq.Body = plainBody
		return executeUpstreamRequestWithIdleConnRetry(client, plainReq)
	}
	return executeUpstreamRequestWithIdleConnRetry(client, req)
}

// executeRequestWithOptionalGzip 对满足条件的大 JSON 请求体按白名单或按 origin 自动探测启用
// gzip.BestSpeed 压缩；若上游返回 415/501、400/422 中命中不支持压缩/把 gzip 二进制当 JSON 解析特征，
// 或首次自动试探阶段遭遇快速传输/协议层拒绝，则先归还压缩缓冲再同请求透明重放明文一次，
// 并依据明文结果准确更新 origin 的 supported / unsupported 缓存状态，避免误伤与重复扣费。
func (s *httpUpstreamService) executeRequestWithOptionalGzip(client *http.Client, req *http.Request) (*http.Request, *http.Response, func(), error) {
	gzipReq, attempt, compressed := s.prepareGzipUpstreamRequest(req)
	if !compressed {
		return executeUpstreamRequestWithIdleConnRetry(client, req)
	}

	startedAt := attempt.state.now()
	probeResolved := false
	defer func() {
		if !probeResolved && attempt.mode == upstreamGzipAttemptProbe {
			attempt.state.releaseProbe(attempt.cacheKey, attempt.probeID)
		}
	}()

	finalReq, resp, releaseGzip, err := executeUpstreamRequestWithIdleConnRetry(client, gzipReq)

	// 1. Fast post-connect transport/protocol drop during initial auto-probe:
	//    replay plaintext once and only mark unsupported if plaintext succeeds in reaching upstream.
	if err != nil &&
		attempt.mode == upstreamGzipAttemptProbe &&
		req.Context().Err() == nil &&
		shouldFallbackGzipTransportError(err, attempt.state.now().Sub(startedAt)) {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		releaseGzip()
		plainFinalReq, plainResp, plainRelease, plainErr := executePlaintextFallback(client, req)
		if plainErr == nil && plainResp != nil {
			attempt.state.markUnsupported(attempt.cacheKey, false)
			probeResolved = true
			slog.Warn("upstream_request_gzip_transport_fallback",
				"origin", attempt.cacheKey,
				"host", attempt.hostKey,
				"gzip_error", err.Error(),
				"plain_status", plainResp.StatusCode,
				"raw_bytes", attempt.rawBytes,
				"gzip_bytes", attempt.gzipBytes,
			)
		}
		return plainFinalReq, plainResp, plainRelease, plainErr
	}

	// 2. HTTP-level gzip rejection (415/501, any 400/422 during initial auto-probe, or
	//    signature-matched 400/422 on already-confirmed origins):
	//    close response + release pooled gzip buffer, transparently replay plaintext once,
	//    and only mark unsupported when plaintext proves the error was gzip-specific.
	if err == nil && resp != nil && req.Context().Err() == nil {
		if fallback, gzipErrBody := inspectGzipFallbackResponseForMode(resp, attempt.mode == upstreamGzipAttemptProbe); fallback {
			gzipStatus := resp.StatusCode
			if resp.Body != nil {
				_ = resp.Body.Close()
			}
			releaseGzip()
			plainFinalReq, plainResp, plainRelease, plainErr := executePlaintextFallback(client, req)
			if confirmPlaintextFallbackProvesGzipUnsupported(gzipStatus, gzipErrBody, plainResp, plainErr) {
				attempt.state.markUnsupported(attempt.cacheKey, attempt.mode == upstreamGzipAttemptAllowlisted)
				probeResolved = true
				slog.Warn("upstream_request_gzip_unsupported_fallback",
					"origin", attempt.cacheKey,
					"host", attempt.hostKey,
					"status", gzipStatus,
					"plain_status", plainResp.StatusCode,
					"raw_bytes", attempt.rawBytes,
					"gzip_bytes", attempt.gzipBytes,
				)
			} else {
				plainStatus := 0
				if plainResp != nil {
					plainStatus = plainResp.StatusCode
				}
				slog.Debug("upstream_request_gzip_fallback_not_gzip_related",
					"origin", attempt.cacheKey,
					"host", attempt.hostKey,
					"status", gzipStatus,
					"plain_status", plainStatus,
				)
			}
			return plainFinalReq, plainResp, plainRelease, plainErr
		}

		// 3. Initial auto-probe succeeded (2xx or normal non-gzip 400/422): cache origin as supported.
		if attempt.mode == upstreamGzipAttemptProbe && isGzipSupportConfirmedStatus(resp.StatusCode) {
			attempt.state.markSupported(attempt.cacheKey)
			probeResolved = true
			slog.Info("upstream_request_gzip_auto_enabled",
				"origin", attempt.cacheKey,
				"host", attempt.hostKey,
				"status", resp.StatusCode,
				"raw_bytes", attempt.rawBytes,
				"gzip_bytes", attempt.gzipBytes,
			)
		}
	}

	release := func() {
		releaseGzip()
		if req.Body != nil && req.Body != http.NoBody {
			_ = req.Body.Close()
		}
	}
	return finalReq, resp, release, err
}
