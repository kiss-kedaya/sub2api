package httputil

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ipnotice"
	"github.com/Wei-Shaw/sub2api/internal/requestcapture"
	"github.com/klauspost/compress/zstd"
)

const (
	requestBodyReadInitCap    = 4 << 10
	requestBodyReadMaxInitCap = 1 << 20
	requestBodyReadChunkSize  = 64 << 10
	jsonUTF8BOMLen            = 3
	// maxDecompressedBodySize limits the decompressed request body to 128 MB
	// to prevent decompression bomb attacks while accommodating long-context
	// compressed payloads (e.g. zstd/gzip coding sessions up to 128 MB).
	maxDecompressedBodySize  = 128 << 20
	maxRequestZstdWindowSize = 8 << 20
)

// PrereadBody 回填已读取完成的请求体：作为 io.ReadCloser 可被再次顺序消费
// （multipart 流式解析），同时暴露 Bytes() 让 ReadRequestBodyWithPrealloc
// 直接返回原始切片，避免二次分配与复制。
//
// 注意：ReadRequestBodyWithPrealloc 对 PrereadBody 的快速路径不检查内部
// reader 是否已被（部分）消费——包装的字节完整且不可变，即使 reader 已被
// 流式消费过，Bytes() 也始终返回完整请求体。
type PrereadBody struct {
	body   []byte
	reader *bytes.Reader
}

// NewPrereadBody 包装一段已读取的请求体。
func NewPrereadBody(body []byte) *PrereadBody {
	return &PrereadBody{body: body, reader: bytes.NewReader(body)}
}

// Read 实现 io.Reader（转发给内部 bytes.Reader）。
func (p *PrereadBody) Read(b []byte) (int, error) {
	if p == nil {
		return 0, io.EOF
	}
	return p.reader.Read(b)
}

// Close 实现 io.Closer；请求体已在内存中，无需释放资源。
func (p *PrereadBody) Close() error { return nil }

// Bytes 返回完整的原始请求体切片。
func (p *PrereadBody) Bytes() []byte {
	if p == nil {
		return nil
	}
	return p.body
}

// Release 丢掉对请求体的引用。请求处理链结束后调用：gin 会把 gin.Context 放回对象池，
// 池里的 Context 仍然指着最后一个请求的 *http.Request，计费任务、日志队列也可能带着它，
// 不清掉的话整份请求体（可达数 MB）要等到 Context 被复用或池被清空才能回收。
// 释放之后 Read 返回 io.EOF、Bytes 返回 nil；必须只在没有任何后续读取之后调用。
func (p *PrereadBody) Release() {
	if p == nil {
		return
	}
	p.body = nil
	p.reader = bytes.NewReader(nil)
}

// requestBodyBuffer carries only allocations owned by the current helper.
// Borrowed input (notably PrereadBody) has no charge to release: its original
// owner may still retain it even if normalization creates a replacement.
type requestBodyBuffer struct {
	data    []byte
	charged int64
}

func (b *requestBodyBuffer) release(ctx context.Context) {
	charged := b.charged
	*b = requestBodyBuffer{}
	releaseRequestBodyMemory(ctx, charged)
}

// ReadRequestBodyWithPrealloc reads request body with preallocated buffer based
// on content length, transparently decoding any Content-Encoding the upstream
// client used to compress the body (zstd, gzip, deflate).
// 已由 PrereadBody 回填的请求体直接返回其完整切片（零拷贝），不检查内部
// reader 是否已被消费——见 PrereadBody 的文档说明。
func ReadRequestBodyWithPrealloc(req *http.Request) (body []byte, readErr error) {
	buf, _, err := readRequestBodyReplayedWithBudget(req)
	return buf.data, err
}

// readRequestBodyReplayedWithBudget reads the request body under any request
// memory budget attached to req.Context(). replayUntouched reports that the
// notice replay normalization ran and handed back the very slice it was given.
func readRequestBodyReplayedWithBudget(req *http.Request) (buf requestBodyBuffer, replayUntouched bool, readErr error) {
	defer func() {
		if readErr == nil && req != nil {
			requestcapture.FromContext(req.Context()).ClientRequest(buf.data, req.Header.Get("Content-Type"), req.Header)
			requestcapture.SmallFromContext(req.Context()).ClientRequest(buf.data, req.Header)
		}
		if readErr == nil && req != nil && req.URL != nil {
			read := buf.data
			buf.data = ipnotice.NormalizeReplay(read, ipnotice.ReplayProtocolForPath(req.URL.Path))
			replayUntouched = sameSlice(read, buf.data)
		}
	}()
	if req == nil || req.Body == nil {
		return requestBodyBuffer{}, false, nil
	}
	ctx := req.Context()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return requestBodyBuffer{}, false, ctxErr
	}
	if preread, ok := req.Body.(*PrereadBody); ok {
		return requestBodyBuffer{data: preread.Bytes()}, false, nil
	}

	startedAt := time.Now()
	raw, err := readRequestBodyChunksWithBudget(ctx, req.Body, req.ContentLength)
	if err != nil {
		var bodyReadErr *RequestBodyReadError
		if errors.As(err, &bodyReadErr) {
			bodyReadErr.Elapsed = time.Since(startedAt)
		}
		return requestBodyBuffer{}, false, err
	}

	enc := strings.ToLower(strings.TrimSpace(req.Header.Get("Content-Encoding")))
	if enc == "" || enc == "identity" {
		return raw, false, nil
	}

	defer raw.release(ctx)
	decoded, err := decompressRequestBodyWithBudget(ctx, enc, raw.data)
	if err != nil {
		return requestBodyBuffer{}, false, fmt.Errorf("decode Content-Encoding %q: %w", enc, err)
	}

	req.Header.Del("Content-Encoding")
	req.Header.Del("Content-Length")
	req.ContentLength = int64(len(decoded.data))

	return decoded, false, nil
}

// sameSlice reports whether a and b are the same slice: same length and same data pointer.
func sameSlice(a, b []byte) bool {
	return len(a) == len(b) && (len(a) == 0 || unsafe.SliceData(a) == unsafe.SliceData(b))
}

type bodyReadChunk [requestBodyReadChunkSize]byte

type filledBodyChunk struct {
	chunk *bodyReadChunk
	n     int
}

var bodyReadChunkPool = sync.Pool{
	New: func() any {
		return new(bodyReadChunk)
	},
}

var eofProbePool = sync.Pool{
	New: func() any {
		return new([1]byte)
	},
}

func acquireBodyReadChunk() *bodyReadChunk {
	if chunk, ok := bodyReadChunkPool.Get().(*bodyReadChunk); ok && chunk != nil {
		return chunk
	}
	return new(bodyReadChunk)
}

func releaseBodyReadChunk(chunk *bodyReadChunk) {
	if chunk == nil {
		return
	}
	bodyReadChunkPool.Put(chunk)
}

func acquireEOFProbe() *[1]byte {
	if probe, ok := eofProbePool.Get().(*[1]byte); ok && probe != nil {
		return probe
	}
	return new([1]byte)
}

func releaseEOFProbe(probe *[1]byte) {
	if probe == nil {
		return
	}
	eofProbePool.Put(probe)
}

// readRequestBodyChunksWithBudget reads the request body into a standalone
// exact-sized slice while charging allocations against any request memory
// budget in ctx. Known bounded Content-Length values use a single direct
// allocation; unknown (chunked/HTTP2) or large lengths gather pooled chunks
// with progressive budget slices (4 KiB -> 64 KiB) and assemble one exact-sized
// result before returning all chunks to the pool and refunding temporary budget.
func readRequestBodyChunksWithBudget(ctx context.Context, reader io.Reader, contentLength int64) (requestBodyBuffer, error) {
	if contentLength > 0 && contentLength <= int64(requestBodyReadMaxInitCap) {
		return readRequestBodyExactHintWithBudget(ctx, reader, int(contentLength))
	}
	return readRequestBodyPooledChunksWithBudget(ctx, reader, nil, nil, 0)
}

func readRequestBodyExactHintWithBudget(ctx context.Context, reader io.Reader, expected int) (result requestBodyBuffer, err error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return requestBodyBuffer{}, &RequestBodyReadError{Err: ctxErr}
	}
	if err := reserveRequestBodyMemory(ctx, int64(expected)); err != nil {
		return requestBodyBuffer{}, err
	}
	reserved := int64(expected)
	defer func() {
		releaseRequestBodyMemory(ctx, reserved-result.charged)
	}()

	buf := make([]byte, expected)
	n, readErr := readFullOrEOFWithContext(ctx, reader, buf)
	if readErr != nil {
		if readErr != io.EOF {
			return requestBodyBuffer{}, &RequestBodyReadError{Err: readErr, BytesRead: int64(n)}
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return requestBodyBuffer{}, &RequestBodyReadError{Err: ctxErr, BytesRead: int64(n)}
		}
		if n == 0 {
			return requestBodyBuffer{data: []byte{}}, nil
		}
		if n == expected {
			return requestBodyBuffer{data: buf, charged: int64(cap(buf))}, nil
		}
		// Declared Content-Length exceeded the actual body; shrink so callers
		// never pin an oversized backing array.
		if err := reserveRequestBodyMemory(ctx, int64(n)); err != nil {
			return requestBodyBuffer{}, err
		}
		reserved += int64(n)
		exact := make([]byte, n)
		copy(exact, buf[:n])
		return requestBodyBuffer{data: exact, charged: int64(cap(exact))}, nil
	}

	// Probe for EOF or a trailing byte using a pooled 1-byte buffer (0 heap
	// allocs on pool hit and negligible 1-byte alloc on cold/post-GC miss).
	if ctxErr := ctx.Err(); ctxErr != nil {
		return requestBodyBuffer{}, &RequestBodyReadError{Err: ctxErr, BytesRead: int64(n)}
	}
	probe := acquireEOFProbe()
	probeRead, probeErr := readSomeOrEOF(reader, probe[:])
	if probeErr != nil && probeErr != io.EOF {
		releaseEOFProbe(probe)
		return requestBodyBuffer{}, &RequestBodyReadError{Err: probeErr, BytesRead: int64(n + probeRead)}
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		releaseEOFProbe(probe)
		return requestBodyBuffer{}, &RequestBodyReadError{Err: ctxErr, BytesRead: int64(n + probeRead)}
	}
	if probeRead == 0 {
		releaseEOFProbe(probe)
		return requestBodyBuffer{data: buf, charged: int64(cap(buf))}, nil
	}
	extraByte := probe[0]
	releaseEOFProbe(probe)
	if probeErr == io.EOF {
		if err := reserveRequestBodyMemory(ctx, int64(len(buf)+1)); err != nil {
			return requestBodyBuffer{}, err
		}
		reserved += int64(len(buf) + 1)
		body := make([]byte, len(buf)+1)
		copy(body, buf)
		body[len(buf)] = extraByte
		return requestBodyBuffer{data: body, charged: int64(cap(body))}, nil
	}
	firstChunk := acquireBodyReadChunk()
	firstChunk[0] = extraByte
	res, err := readRequestBodyPooledChunksWithBudget(ctx, reader, buf, firstChunk, 1)
	// readRequestBodyPooledChunksWithBudget owns res.charged; release our own
	// prefix reservation explicitly so defer does not double-count res.charged.
	releaseRequestBodyMemory(ctx, reserved)
	reserved = 0
	if err != nil {
		return requestBodyBuffer{}, err
	}
	return res, nil
}

func readRequestBodyPooledChunksWithBudget(ctx context.Context, reader io.Reader, prefix []byte, firstChunk *bodyReadChunk, firstFilled int) (result requestBodyBuffer, err error) {
	var stackChunks [32]filledBodyChunk
	chunks := stackChunks[:0]
	total := len(prefix)
	var reserved int64

	defer func() {
		for _, item := range chunks {
			releaseBodyReadChunk(item.chunk)
		}
		releaseRequestBodyMemory(ctx, reserved-result.charged)
	}()

	chunk := firstChunk
	n := firstFilled
	chunkCap := requestBodyReadInitCap
	if chunk != nil {
		if err := reserveRequestBodyMemory(ctx, int64(chunkCap)); err != nil {
			releaseBodyReadChunk(chunk)
			return requestBodyBuffer{}, err
		}
		reserved += int64(chunkCap)
	}
	for {
		if chunk == nil {
			if err := reserveRequestBodyMemory(ctx, int64(chunkCap)); err != nil {
				return requestBodyBuffer{}, err
			}
			reserved += int64(chunkCap)
			chunk = acquireBodyReadChunk()
			n = 0
		}
		target := chunk[:chunkCap]
		var readErr error
		for n < len(target) && readErr == nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				releaseBodyReadChunk(chunk)
				return requestBodyBuffer{}, &RequestBodyReadError{Err: ctxErr, BytesRead: int64(total + n)}
			}
			var read int
			read, readErr = reader.Read(target[n:])
			n += read
		}
		// Report the read error before the context: on HTTP/1 a read deadline
		// also cancels the request context, which would hide the timeout.
		if readErr != nil && readErr != io.EOF {
			releaseBodyReadChunk(chunk)
			return requestBodyBuffer{}, &RequestBodyReadError{Err: readErr, BytesRead: int64(total + n)}
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			releaseBodyReadChunk(chunk)
			return requestBodyBuffer{}, &RequestBodyReadError{Err: ctxErr, BytesRead: int64(total + n)}
		}
		if n > 0 {
			chunks = append(chunks, filledBodyChunk{chunk: chunk, n: n})
			total += n
		} else {
			releaseBodyReadChunk(chunk)
		}
		chunk = nil
		n = 0

		if readErr == io.EOF {
			if total == 0 {
				return requestBodyBuffer{data: []byte{}}, nil
			}
			if err := reserveRequestBodyMemory(ctx, int64(total)); err != nil {
				return requestBodyBuffer{}, err
			}
			reserved += int64(total)
			body := make([]byte, total)
			offset := copy(body, prefix)
			for _, item := range chunks {
				offset += copy(body[offset:], item.chunk[:item.n])
			}
			return requestBodyBuffer{data: body, charged: int64(cap(body))}, nil
		}
		if chunkCap < requestBodyReadChunkSize {
			chunkCap *= 2
			if chunkCap > requestBodyReadChunkSize {
				chunkCap = requestBodyReadChunkSize
			}
		}
	}
}

func readFullOrEOFWithContext(ctx context.Context, reader io.Reader, dst []byte) (int, error) {
	n := 0
	for n < len(dst) {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return n, ctxErr
		}
		read, err := reader.Read(dst[n:])
		n += read
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

func readSomeOrEOF(reader io.Reader, dst []byte) (int, error) {
	for {
		read, err := reader.Read(dst)
		if read > 0 || err != nil {
			return read, err
		}
	}
}

// ReadLenientJSONRequestBodyWithPrealloc reads a request body and normalizes
// JSON string control bytes before strict validation.
func ReadLenientJSONRequestBodyWithPrealloc(req *http.Request, maxNormalizedBytes int64) ([]byte, error) {
	if req == nil {
		return nil, nil
	}
	ctx := req.Context()
	readBuf, replayUntouched, err := readRequestBodyReplayedWithBudget(req)
	if err != nil {
		return nil, err
	}
	origData := readBuf.data
	normalized, err := normalizeLenientJSONRequestBody(ctx, origData, maxNormalizedBytes)
	if err != nil || normalized.charged > 0 {
		readBuf.release(ctx)
	}
	if err != nil {
		return nil, err
	}
	body := normalized.data
	if req.URL != nil {
		// The replay normalization is a function of the bytes and the path alone. It already ran
		// on exactly these bytes and left them untouched, so running it again could only repeat that
		// answer; it is needed again only when the lenient pass changed the body (a body that was
		// not valid JSON because of raw control bytes is only valid now).
		if !replayUntouched || !sameSlice(origData, body) {
			body = ipnotice.NormalizeReplay(body, ipnotice.ReplayProtocolForPath(req.URL.Path))
		}
	}
	return body, nil
}

type pooledRequestZstdDecoder struct {
	dec *zstd.Decoder
	br  bytes.Reader
}

type pooledRequestGzipReader struct {
	gr *gzip.Reader
	br bytes.Reader
}

type pooledRequestZlibReader struct {
	zr io.ReadCloser
	br bytes.Reader
}

var (
	requestZstdDecoderPool sync.Pool
	requestGzipReaderPool  sync.Pool
	requestZlibReaderPool  sync.Pool
)

func acquireRequestZstdDecoder(raw []byte) (*pooledRequestZstdDecoder, error) {
	var p *pooledRequestZstdDecoder
	if pooled, ok := requestZstdDecoderPool.Get().(*pooledRequestZstdDecoder); ok && pooled != nil {
		p = pooled
	} else {
		p = &pooledRequestZstdDecoder{}
	}
	p.br.Reset(raw)
	var err error
	if p.dec == nil {
		p.dec, err = zstd.NewReader(&p.br,
			zstd.WithDecoderConcurrency(1),
			zstd.WithDecoderMaxWindow(maxRequestZstdWindowSize),
			zstd.WithDecoderMaxMemory(maxDecompressedBodySize))
	} else {
		err = p.dec.Reset(&p.br)
	}
	if err != nil {
		p.br.Reset(nil)
		if p.dec != nil {
			p.dec.Close()
			p.dec = nil
		}
		return nil, err
	}
	return p, nil
}

func releaseRequestZstdDecoder(p *pooledRequestZstdDecoder) {
	if p == nil {
		return
	}
	var resetErr error
	if p.dec != nil {
		resetErr = p.dec.Reset(nil)
	}
	p.br.Reset(nil)
	if resetErr != nil {
		p.dec.Close()
		p.dec = nil
		return
	}
	requestZstdDecoderPool.Put(p)
}

func acquireRequestGzipReader(raw []byte) (*pooledRequestGzipReader, error) {
	var p *pooledRequestGzipReader
	if pooled, ok := requestGzipReaderPool.Get().(*pooledRequestGzipReader); ok && pooled != nil {
		p = pooled
	} else {
		p = &pooledRequestGzipReader{}
	}
	p.br.Reset(raw)
	var err error
	if p.gr == nil {
		p.gr, err = gzip.NewReader(&p.br)
	} else {
		err = p.gr.Reset(&p.br)
	}
	if err != nil {
		p.br.Reset(nil)
		if p.gr != nil {
			p.gr.Header = gzip.Header{}
		}
		requestGzipReaderPool.Put(p)
		return nil, err
	}
	return p, nil
}

func releaseRequestGzipReader(p *pooledRequestGzipReader) {
	if p == nil {
		return
	}
	if p.gr != nil {
		_ = p.gr.Close()
		p.gr.Header = gzip.Header{}
	}
	// *bytes.Reader implements flate.Reader so both gzip.Reader.r and its internal
	// flate decompressor hold only &p.br; Reset(nil) severs the raw slice reference.
	p.br.Reset(nil)
	requestGzipReaderPool.Put(p)
}

func acquireRequestZlibReader(raw []byte) (*pooledRequestZlibReader, error) {
	var p *pooledRequestZlibReader
	if pooled, ok := requestZlibReaderPool.Get().(*pooledRequestZlibReader); ok && pooled != nil {
		p = pooled
	} else {
		p = &pooledRequestZlibReader{}
	}
	p.br.Reset(raw)
	var err error
	if p.zr == nil {
		p.zr, err = zlib.NewReader(&p.br)
	} else if resetter, ok := p.zr.(zlib.Resetter); ok {
		err = resetter.Reset(&p.br, nil)
	} else {
		_ = p.zr.Close()
		p.zr, err = zlib.NewReader(&p.br)
	}
	if err != nil {
		p.br.Reset(nil)
		requestZlibReaderPool.Put(p)
		return nil, err
	}
	return p, nil
}

func releaseRequestZlibReader(p *pooledRequestZlibReader) {
	if p == nil {
		return
	}
	if p.zr != nil {
		_ = p.zr.Close()
	}
	p.br.Reset(nil)
	requestZlibReaderPool.Put(p)
}

func decompressRequestBody(encoding string, raw []byte) ([]byte, error) {
	buf, err := decompressRequestBodyWithBudget(context.Background(), encoding, raw)
	return buf.data, err
}

func decompressRequestBodyWithBudget(ctx context.Context, encoding string, raw []byte) (requestBodyBuffer, error) {
	switch encoding {
	case "zstd":
		if err := reserveRequestBodyMemory(ctx, maxRequestZstdWindowSize); err != nil {
			return requestBodyBuffer{}, err
		}
		defer releaseRequestBodyMemory(ctx, maxRequestZstdWindowSize)
		p, err := acquireRequestZstdDecoder(raw)
		if err != nil {
			return requestBodyBuffer{}, err
		}
		defer releaseRequestZstdDecoder(p)
		return readDecompressedRequestBodyWithBudget(ctx, p.dec)
	case "gzip", "x-gzip":
		p, err := acquireRequestGzipReader(raw)
		if err != nil {
			return requestBodyBuffer{}, err
		}
		defer releaseRequestGzipReader(p)
		return readDecompressedRequestBodyWithBudget(ctx, p.gr)
	case "deflate":
		p, err := acquireRequestZlibReader(raw)
		if err != nil {
			return requestBodyBuffer{}, err
		}
		defer releaseRequestZlibReader(p)
		return readDecompressedRequestBodyWithBudget(ctx, p.zr)
	default:
		return requestBodyBuffer{}, errors.New("unsupported Content-Encoding")
	}
}

func readDecompressedRequestBody(reader io.Reader) ([]byte, error) {
	buf, err := readDecompressedRequestBodyWithBudget(context.Background(), reader)
	return buf.data, err
}

type requestBodyLimitKey struct{}

// WithRequestBodyLimit records the route's MaxBytesReader request body ceiling
// on ctx so downstream normalization passes enforce the same effective limit.
func WithRequestBodyLimit(ctx context.Context, limit int64) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if limit <= 0 {
		return ctx
	}
	if existing, ok := ctx.Value(requestBodyLimitKey{}).(int64); ok && existing > 0 && existing < limit {
		limit = existing
	}
	return context.WithValue(ctx, requestBodyLimitKey{}, limit)
}

type requestDecompressedBodyLimitKey struct{}

// WithRequestDecompressedBodyLimit attaches a stricter per-route ceiling on
// decompressed request body bytes (bounded above by maxDecompressedBodySize).
// ReadRequestBodyWithPrealloc and ReadLenientJSONRequestBodyWithPrealloc enforce
// this limit during Content-Encoding decompression so compressed payloads cannot
// expand past the route limit before reaching the handler.
func WithRequestDecompressedBodyLimit(ctx context.Context, limit int64) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if limit <= 0 {
		return ctx
	}
	if existing, ok := ctx.Value(requestDecompressedBodyLimitKey{}).(int64); ok && existing > 0 && existing < limit {
		limit = existing
	}
	return context.WithValue(ctx, requestDecompressedBodyLimitKey{}, limit)
}

// EffectiveNormalizedBodyLimit returns the tightest configured request-body
// ceiling on ctx for JSON control-byte normalization (falling back to
// maxDecompressedBodySize when no route limit is attached).
func EffectiveNormalizedBodyLimit(ctx context.Context) int64 {
	var limit int64
	if ctx != nil {
		if bodyLimit, ok := ctx.Value(requestBodyLimitKey{}).(int64); ok && bodyLimit > 0 {
			limit = bodyLimit
		}
		if decompLimit, ok := ctx.Value(requestDecompressedBodyLimitKey{}).(int64); ok && decompLimit > 0 && (limit == 0 || decompLimit < limit) {
			limit = decompLimit
		}
	}
	if limit <= 0 {
		return maxDecompressedBodySize
	}
	return limit
}

func requestDecompressedBodyLimit(ctx context.Context) int64 {
	limit := int64(maxDecompressedBodySize)
	if ctx != nil {
		if routeLimit, ok := ctx.Value(requestDecompressedBodyLimitKey{}).(int64); ok && routeLimit > 0 && routeLimit < limit {
			limit = routeLimit
		}
	}
	return limit
}

func readDecompressedRequestBodyWithBudget(ctx context.Context, reader io.Reader) (requestBodyBuffer, error) {
	// Probe past the boundary: LimitReader would accept a truncated body and
	// skip the checksum when the decoded payload exactly fills the limit.
	limit := requestDecompressedBodyLimit(ctx)
	bounded := http.MaxBytesReader(nil, io.NopCloser(reader), limit)
	return readRequestBodyPooledChunksWithBudget(ctx, bounded, nil, nil, 0)
}

// NormalizeLenientJSONRequestBody escapes raw control bytes that broken
// OpenAI-compatible clients sometimes place inside JSON strings.
func NormalizeLenientJSONRequestBody(body []byte, maxNormalizedBytes int64) ([]byte, error) {
	normalized, err := normalizeLenientJSONRequestBody(context.Background(), body, maxNormalizedBytes)
	return normalized.data, err
}

func normalizeLenientJSONRequestBody(ctx context.Context, body []byte, maxNormalizedBytes int64) (requestBodyBuffer, error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return requestBodyBuffer{}, ctxErr
	}
	if maxNormalizedBytes <= 0 {
		maxNormalizedBytes = maxDecompressedBodySize
	}

	body = trimUTF8BOM(body)
	if len(body) == 0 {
		return requestBodyBuffer{data: body}, nil
	}
	if int64(len(body)) > maxNormalizedBytes {
		return requestBodyBuffer{}, &http.MaxBytesError{Limit: maxNormalizedBytes}
	}
	// Most compact requests need no repair. Skip string-state tracking when
	// there are no raw control bytes; strict JSON validation stays with callers.
	if !containsJSONControlByte(body) {
		return requestBodyBuffer{data: body}, nil
	}

	normalizedSize := int64(len(body))
	inString := false
	escaped := false
	for _, b := range body {
		if inString && isJSONControlByte(b) {
			if maxNormalizedBytes-normalizedSize < 5 {
				return requestBodyBuffer{}, &http.MaxBytesError{Limit: maxNormalizedBytes}
			}
			normalizedSize += 5
			escaped = false
			continue
		}

		switch {
		case escaped:
			escaped = false
		case inString && b == '\\':
			escaped = true
		case b == '"':
			inString = !inString
		}
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return requestBodyBuffer{}, ctxErr
	}
	if normalizedSize == int64(len(body)) {
		return requestBodyBuffer{data: body}, nil
	}
	if err := reserveRequestBodyMemory(ctx, normalizedSize); err != nil {
		return requestBodyBuffer{}, err
	}
	// Allocate once after counting expansion, so escaped control bytes cannot
	// bypass the ingress budget through append's geometric capacity growth.
	out := make([]byte, 0, int(normalizedSize))
	inString, escaped = false, false
	for _, b := range body {
		if inString && isJSONControlByte(b) {
			out = appendJSONUnicodeEscape(out, b)
			escaped = false
			continue
		}
		switch {
		case escaped:
			escaped = false
		case inString && b == '\\':
			escaped = true
		case b == '"':
			inString = !inString
		}
		out = append(out, b)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		releaseRequestBodyMemory(ctx, normalizedSize)
		return requestBodyBuffer{}, ctxErr
	}
	return requestBodyBuffer{data: out, charged: normalizedSize}, nil
}

func trimUTF8BOM(body []byte) []byte {
	if len(body) >= jsonUTF8BOMLen && body[0] == 0xef && body[1] == 0xbb && body[2] == 0xbf {
		return body[jsonUTF8BOMLen:]
	}
	return body
}

func isJSONControlByte(b byte) bool {
	return b < 0x20 || b == 0x7f
}

// containsJSONControlByte reports whether b contains any byte matching
// isJSONControlByte (< 0x20 || == 0x7f). Uses 64-bit SWAR (unrolled 4x) to
// scan 32 bytes per iteration with zero allocations and exact per-byte match
// semantics across all 0x00..0xff values.
func containsJSONControlByte(b []byte) bool {
	const (
		lo20 = 0x2020202020202020
		lo01 = 0x0101010101010101
		hi80 = 0x8080808080808080
		x7f  = 0x7f7f7f7f7f7f7f7f
	)
	for len(b) >= 32 {
		_ = b[31]
		w0 := binary.LittleEndian.Uint64(b[0:8])
		w1 := binary.LittleEndian.Uint64(b[8:16])
		w2 := binary.LittleEndian.Uint64(b[16:24])
		w3 := binary.LittleEndian.Uint64(b[24:32])
		d0 := w0 ^ x7f
		d1 := w1 ^ x7f
		d2 := w2 ^ x7f
		d3 := w3 ^ x7f
		m := ((w0 - lo20) &^ w0) | ((d0 - lo01) &^ d0) |
			((w1 - lo20) &^ w1) | ((d1 - lo01) &^ d1) |
			((w2 - lo20) &^ w2) | ((d2 - lo01) &^ d2) |
			((w3 - lo20) &^ w3) | ((d3 - lo01) &^ d3)
		if m&hi80 != 0 {
			return true
		}
		b = b[32:]
	}
	for len(b) >= 8 {
		w := binary.LittleEndian.Uint64(b[:8])
		d := w ^ x7f
		if (((w-lo20)&^w)|((d-lo01)&^d))&hi80 != 0 {
			return true
		}
		b = b[8:]
	}
	for _, c := range b {
		if isJSONControlByte(c) {
			return true
		}
	}
	return false
}

func appendJSONUnicodeEscape(dst []byte, b byte) []byte {
	const hex = "0123456789abcdef"
	return append(dst, '\\', 'u', '0', '0', hex[b>>4], hex[b&0x0f])
}
