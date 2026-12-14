package repository

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/requestcapture"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/klauspost/compress/gzip"
)

const (
	defaultUpstreamRequestGzipMinBytes     = 4096
	maxUpstreamRequestGzipBytes            = 32 * 1024 * 1024
	upstreamRequestGzipMinSavingsBytes     = 64
	upstreamRequestGzipSmallPoolCap        = 64 * 1024
	upstreamRequestGzipMediumPoolCap       = 256 * 1024
	upstreamRequestGzipLargePoolCap        = 1024 * 1024
	upstreamRequestGzipXLargePoolCap       = 4 * 1024 * 1024
	upstreamRequestGzipEarlyAbortMinBytes  = 64 * 1024
	upstreamRequestGzipEarlyAbortCheckStep = 64 * 1024
	upstreamRequestGzipUnsupportedTTL      = 10 * time.Minute
	upstreamRequestGzipErrorPeekBytes      = 4096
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
	// JSON payloads typically compress 4-6x; estimating contentLength/4 + 512
	// avoids jumping straight into oversized tiers while keeping growth rare.
	est := int(contentLength/4) + 512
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

// upstreamRequestGzipState 保存已编译的上游请求体 gzip 白名单和 415/501/400 临时熔断表。
// 熔断表的键严格受白名单主机集合约束，不会因任意目标主机无限增长。
type upstreamRequestGzipState struct {
	exactOriginHostPorts map[string]struct{}
	exactHostPorts       map[string]struct{}
	bareHosts            map[string]struct{}
	minBytes             int
	unsupportedTTL       time.Duration
	nowFn                func() time.Time

	unsupportedMu    sync.RWMutex
	unsupportedUntil map[string]time.Time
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

func newUpstreamRequestGzipState(entries []string, minBytes int) *upstreamRequestGzipState {
	if len(entries) == 0 {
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
	if len(exactOriginHostPorts) == 0 && len(exactHostPorts) == 0 && len(bareHosts) == 0 {
		return nil
	}
	if minBytes <= 0 {
		minBytes = defaultUpstreamRequestGzipMinBytes
	}
	return &upstreamRequestGzipState{
		exactOriginHostPorts: exactOriginHostPorts,
		exactHostPorts:       exactHostPorts,
		bareHosts:            bareHosts,
		minBytes:             minBytes,
		unsupportedTTL:       upstreamRequestGzipUnsupportedTTL,
		nowFn:                time.Now,
		unsupportedUntil:     make(map[string]time.Time),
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

func (g *upstreamRequestGzipState) isTemporarilyDisabled(hostKey string) bool {
	if g == nil || hostKey == "" {
		return false
	}
	g.unsupportedMu.RLock()
	until, ok := g.unsupportedUntil[hostKey]
	g.unsupportedMu.RUnlock()
	if !ok {
		return false
	}
	if g.now().Before(until) {
		return true
	}
	g.unsupportedMu.Lock()
	if cur, exists := g.unsupportedUntil[hostKey]; exists && !g.now().Before(cur) {
		delete(g.unsupportedUntil, hostKey)
	}
	g.unsupportedMu.Unlock()
	return false
}

func (g *upstreamRequestGzipState) markUnsupported(hostKey string) {
	if g == nil || hostKey == "" {
		return
	}
	ttl := g.unsupportedTTL
	if ttl <= 0 {
		ttl = upstreamRequestGzipUnsupportedTTL
	}
	g.unsupportedMu.Lock()
	g.unsupportedUntil[hostKey] = g.now().Add(ttl)
	g.unsupportedMu.Unlock()
}

func (s *httpUpstreamService) getRequestGzipState() *upstreamRequestGzipState {
	if s == nil || s.cfg == nil {
		return nil
	}
	s.reqGzipOnce.Do(func() {
		s.reqGzip = newUpstreamRequestGzipState(
			s.cfg.Gateway.UpstreamRequestGzipHosts,
			s.cfg.Gateway.UpstreamRequestGzipMinBytes,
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

func (s *httpUpstreamService) prepareGzipUpstreamRequest(req *http.Request) (*http.Request, *upstreamRequestGzipState, string, int64, int, bool) {
	state := s.getRequestGzipState()
	if state == nil || req == nil || req.URL == nil {
		return req, nil, "", 0, 0, false
	}
	if req.Body == nil || req.Body == http.NoBody || req.GetBody == nil {
		return req, nil, "", 0, 0, false
	}
	if !isUpstreamGzipEligibleMethod(req.Method) {
		return req, nil, "", 0, 0, false
	}
	if service.HTTPUpstreamRequestGzipDisabled(req.Context()) {
		return req, nil, "", 0, 0, false
	}
	if service.HTTPUpstreamRedirectsAllowed(req.Context()) {
		return req, nil, "", 0, 0, false
	}
	if isGrokCLIProxyRequest(req) {
		return req, nil, "", 0, 0, false
	}
	if requestcapture.FromContext(req.Context()) != nil {
		return req, nil, "", 0, 0, false
	}
	if req.ContentLength < int64(state.minBytes) || req.ContentLength > maxUpstreamRequestGzipBytes {
		return req, nil, "", 0, 0, false
	}
	if hasHeaderCaseInsensitive(req.Header, "Content-Encoding") {
		return req, nil, "", 0, 0, false
	}
	if !isUpstreamJSONContentType(getHeaderCaseInsensitive(req.Header, "Content-Type")) {
		return req, nil, "", 0, 0, false
	}
	if isSignedUpstreamRequest(req) {
		return req, nil, "", 0, 0, false
	}
	hostKey, matched := state.matchURL(req.URL)
	if !matched || state.isTemporarilyDisabled(hostKey) {
		return req, nil, "", 0, 0, false
	}

	pooled, rawBytes, ok := compressUpstreamRequestBodyPooled(req, state.minBytes)
	if !ok {
		return req, nil, "", 0, 0, false
	}
	compressedLen := len(pooled.bytes())

	gzipReq := req.Clone(req.Context())
	delHeaderCaseInsensitive(gzipReq.Header, "Content-Encoding")
	delHeaderCaseInsensitive(gzipReq.Header, "Content-Length")
	gzipReq.Header.Set("Content-Encoding", "gzip")
	gzipReq.ContentLength = int64(compressedLen)
	gzipReq.Body = pooled.intoReadCloser()
	gzipReq.GetBody = makeGzipRequestGetBody(req, compressedLen, state.minBytes)
	return gzipReq, state, hostKey, rawBytes, compressedLen, true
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

func looksLikeUnsupportedGzipBadRequest(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	if bytes.IndexByte(body, 0x1f) >= 0 {
		return true
	}
	lower := strings.ToLower(string(body))
	if strings.Contains(lower, "content-encoding") ||
		strings.Contains(lower, "content encoding") ||
		strings.Contains(lower, `invalid character '\x1f'`) ||
		strings.Contains(lower, `invalid character '\\x1f'`) ||
		strings.Contains(lower, `\u001f`) ||
		strings.Contains(lower, `\x1f`) ||
		strings.Contains(lower, "decode byte 0x8b") ||
		strings.Contains(lower, "unsupported encoding") ||
		strings.Contains(lower, "encoding not supported") ||
		strings.Contains(lower, "unsupported compression") ||
		strings.Contains(lower, "compression not supported") ||
		strings.Contains(lower, "decompress") ||
		strings.Contains(lower, "gunzip") {
		return true
	}
	if !strings.Contains(lower, "gzip") {
		return false
	}
	// Require explicit compression/decoding error phrases around "gzip" so ordinary
	// parameter validation errors (e.g. {"type":"invalid_request_error","message":"Unknown model gzip-test"})
	// never trip plaintext replay or the 10-minute host cooldown.
	for _, phrase := range []string{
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
	} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

func peekGzipBadRequestBodyForClassifier(resp *http.Response, rawPrefix []byte) ([]byte, bool) {
	if resp == nil || len(rawPrefix) == 0 {
		return nil, false
	}
	ce := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	switch ce {
	case "", "identity":
		return rawPrefix, true
	case "gzip", "x-gzip":
		gz, err := gzip.NewReader(bytes.NewReader(rawPrefix))
		if err != nil {
			return nil, false
		}
		defer func() { _ = gz.Close() }()
		decoded, err := io.ReadAll(io.LimitReader(gz, upstreamRequestGzipErrorPeekBytes+1))
		if err != nil || len(decoded) == 0 || len(decoded) > upstreamRequestGzipErrorPeekBytes {
			return nil, false
		}
		return decoded, true
	default:
		// Non-gzip compressed 400 responses (br/zstd/deflate) contain arbitrary
		// binary bytes that could false-positive raw 0x1f checks; skip fallback
		// classification and preserve the compressed stream losslessly.
		return nil, false
	}
}

func shouldFallbackGzipResponse(resp *http.Response) bool {
	if resp == nil {
		return false
	}
	switch resp.StatusCode {
	case http.StatusUnsupportedMediaType, http.StatusNotImplemented:
		return true
	case http.StatusBadRequest:
		if resp.Body == nil {
			return false
		}
		origBody := resp.Body
		// Peek up to limit+1 bytes so we only trigger fallback when the complete 400 body
		// is <= upstreamRequestGzipErrorPeekBytes (4096 bytes); larger validation responses
		// are restored losslessly without replay or cooldown.
		prefix, err := io.ReadAll(io.LimitReader(origBody, upstreamRequestGzipErrorPeekBytes+1))
		if err == nil && len(prefix) > 0 && len(prefix) <= upstreamRequestGzipErrorPeekBytes {
			if inspectBody, ok := peekGzipBadRequestBodyForClassifier(resp, prefix); ok && looksLikeUnsupportedGzipBadRequest(inspectBody) {
				return true
			}
		}
		if err != nil {
			resp.Body = &gzipPeekMultiReadCloser{
				Reader: io.MultiReader(bytes.NewReader(prefix), gzipPeekErrReader{err: err}),
				Closer: origBody,
			}
			return false
		}
		resp.Body = &gzipPeekMultiReadCloser{
			Reader: io.MultiReader(bytes.NewReader(prefix), origBody),
			Closer: origBody,
		}
		return false
	default:
		return false
	}
}

// executeRequestWithOptionalGzip 仅对白名单内且满足条件的大 JSON 请求体启用 gzip.BestSpeed 压缩；
// 若上游返回 415/501 或 400 中命中明确的不支持压缩/把 gzip 二进制当 JSON 解析特征，
// 则对该主机临时熔断 10 分钟并透明重放明文请求，保证零故障退化。
func (s *httpUpstreamService) executeRequestWithOptionalGzip(client *http.Client, req *http.Request) (*http.Request, *http.Response, func(), error) {
	gzipReq, state, hostKey, rawBytes, gzipBytes, compressed := s.prepareGzipUpstreamRequest(req)
	if !compressed {
		return executeUpstreamRequestWithIdleConnRetry(client, req)
	}

	finalReq, resp, releaseGzip, err := executeUpstreamRequestWithIdleConnRetry(client, gzipReq)
	if err == nil && resp != nil && req.Context().Err() == nil && shouldFallbackGzipResponse(resp) {
		state.markUnsupported(hostKey)
		slog.Warn("upstream_request_gzip_unsupported_fallback",
			"host", hostKey,
			"status", resp.StatusCode,
			"raw_bytes", rawBytes,
			"gzip_bytes", gzipBytes,
		)
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
		releaseGzip()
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

	release := func() {
		releaseGzip()
		if req.Body != nil && req.Body != http.NoBody {
			_ = req.Body.Close()
		}
	}
	return finalReq, resp, release, err
}
