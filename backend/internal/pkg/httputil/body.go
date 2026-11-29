package httputil

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ipnotice"
	"github.com/Wei-Shaw/sub2api/internal/requestcapture"
	"github.com/klauspost/compress/zstd"
)

const (
	requestBodyReadMaxInitCap = 1 << 20
	requestBodyReadChunkSize  = 64 << 10
	jsonUTF8BOMLen            = 3
	// maxDecompressedBodySize limits the decompressed request body to 64 MB
	// to prevent decompression bomb attacks.
	maxDecompressedBodySize = 64 << 20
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

// ReadRequestBodyWithPrealloc reads request body with preallocated buffer based
// on content length, transparently decoding any Content-Encoding the upstream
// client used to compress the body (zstd, gzip, deflate).
// 已由 PrereadBody 回填的请求体直接返回其完整切片（零拷贝），不检查内部
// reader 是否已被消费——见 PrereadBody 的文档说明。
func ReadRequestBodyWithPrealloc(req *http.Request) (body []byte, readErr error) {
	body, _, readErr = readRequestBodyReplayed(req)
	return body, readErr
}

// readRequestBodyReplayed is ReadRequestBodyWithPrealloc. replayUntouched reports that the notice
// replay normalization ran and handed back the very slice it was given.
func readRequestBodyReplayed(req *http.Request) (body []byte, replayUntouched bool, readErr error) {
	defer func() {
		if readErr == nil && req != nil {
			requestcapture.FromContext(req.Context()).ClientRequest(body, req.Header.Get("Content-Type"), req.Header)
			requestcapture.SmallFromContext(req.Context()).ClientRequest(body, req.Header)
		}
		if readErr == nil && req != nil && req.URL != nil {
			read := body
			body = ipnotice.NormalizeReplay(read, ipnotice.ReplayProtocolForPath(req.URL.Path))
			replayUntouched = sameSlice(read, body)
		}
	}()
	if req == nil || req.Body == nil {
		return nil, false, nil
	}
	if preread, ok := req.Body.(*PrereadBody); ok {
		return preread.Bytes(), false, nil
	}

	raw, err := readRequestBodyChunks(req.Body, req.ContentLength)
	if err != nil {
		return nil, false, err
	}

	enc := strings.ToLower(strings.TrimSpace(req.Header.Get("Content-Encoding")))
	if enc == "" || enc == "identity" {
		return raw, false, nil
	}

	decoded, err := decompressRequestBody(enc, raw)
	if err != nil {
		return nil, false, fmt.Errorf("decode Content-Encoding %q: %w", enc, err)
	}

	req.Header.Del("Content-Encoding")
	req.Header.Del("Content-Length")
	req.ContentLength = int64(len(decoded))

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

// readRequestBodyChunks reads the request body into a standalone exact-sized
// slice. Known bounded Content-Length values use a single direct allocation;
// unknown (chunked/HTTP2) or large lengths gather fixed-size pooled chunks and
// assemble one exact-sized result before returning all chunks to the pool.
func readRequestBodyChunks(reader io.Reader, contentLength int64) ([]byte, error) {
	if contentLength > 0 && contentLength <= int64(requestBodyReadMaxInitCap) {
		return readRequestBodyExactHint(reader, int(contentLength))
	}
	return readRequestBodyPooledChunks(reader, nil, nil, 0)
}

func readRequestBodyExactHint(reader io.Reader, expected int) ([]byte, error) {
	buf := make([]byte, expected)
	n, err := readFullOrEOF(reader, buf)
	if err != nil {
		if err != io.EOF {
			return nil, err
		}
		if n == 0 {
			return []byte{}, nil
		}
		if n == expected {
			return buf, nil
		}
		// Declared Content-Length exceeded the actual body; shrink so callers
		// never pin an oversized backing array.
		exact := make([]byte, n)
		copy(exact, buf[:n])
		return exact, nil
	}

	// Probe for EOF or a trailing byte using a pooled 1-byte buffer (0 heap
	// allocs on pool hit and negligible 1-byte alloc on cold/post-GC miss).
	probe := acquireEOFProbe()
	probeRead, probeErr := readSomeOrEOF(reader, probe[:])
	if probeErr != nil && probeErr != io.EOF {
		releaseEOFProbe(probe)
		return nil, probeErr
	}
	if probeRead == 0 {
		releaseEOFProbe(probe)
		return buf, nil
	}
	extraByte := probe[0]
	releaseEOFProbe(probe)
	if probeErr == io.EOF {
		body := make([]byte, len(buf)+1)
		copy(body, buf)
		body[len(buf)] = extraByte
		return body, nil
	}
	firstChunk := acquireBodyReadChunk()
	firstChunk[0] = extraByte
	return readRequestBodyPooledChunks(reader, buf, firstChunk, 1)
}

func readRequestBodyPooledChunks(reader io.Reader, prefix []byte, firstChunk *bodyReadChunk, firstFilled int) ([]byte, error) {
	var stackChunks [32]filledBodyChunk
	chunks := stackChunks[:0]
	total := len(prefix)

	defer func() {
		for _, item := range chunks {
			releaseBodyReadChunk(item.chunk)
		}
	}()

	chunk := firstChunk
	n := firstFilled
	for {
		if chunk == nil {
			chunk = acquireBodyReadChunk()
			n = 0
		}
		var err error
		for n < len(chunk) && err == nil {
			var read int
			read, err = reader.Read(chunk[n:])
			n += read
		}
		if err != nil && err != io.EOF {
			releaseBodyReadChunk(chunk)
			return nil, err
		}
		if n > 0 {
			chunks = append(chunks, filledBodyChunk{chunk: chunk, n: n})
			total += n
		} else {
			releaseBodyReadChunk(chunk)
		}
		chunk = nil
		n = 0

		if err == io.EOF {
			if total == 0 {
				return []byte{}, nil
			}
			body := make([]byte, total)
			offset := copy(body, prefix)
			for _, item := range chunks {
				offset += copy(body[offset:], item.chunk[:item.n])
			}
			return body, nil
		}
	}
}

func readFullOrEOF(reader io.Reader, dst []byte) (int, error) {
	n := 0
	for n < len(dst) {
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
	read, replayUntouched, err := readRequestBodyReplayed(req)
	if err != nil {
		return nil, err
	}
	body, err := NormalizeLenientJSONRequestBody(read, maxNormalizedBytes)
	if err != nil {
		return nil, err
	}
	if req != nil && req.URL != nil {
		// The replay normalization is a function of the bytes and the path alone. It already ran
		// on exactly these bytes and left them untouched, so running it again could only repeat that
		// answer; it is needed again only when the lenient pass changed the body (a body that was
		// not valid JSON because of raw control bytes is only valid now).
		if !replayUntouched || !sameSlice(read, body) {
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
		p.dec, err = zstd.NewReader(&p.br, zstd.WithDecoderConcurrency(1))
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
	switch encoding {
	case "zstd":
		p, err := acquireRequestZstdDecoder(raw)
		if err != nil {
			return nil, err
		}
		defer releaseRequestZstdDecoder(p)
		return readDecompressedRequestBody(p.dec)
	case "gzip", "x-gzip":
		p, err := acquireRequestGzipReader(raw)
		if err != nil {
			return nil, err
		}
		defer releaseRequestGzipReader(p)
		return readDecompressedRequestBody(p.gr)
	case "deflate":
		p, err := acquireRequestZlibReader(raw)
		if err != nil {
			return nil, err
		}
		defer releaseRequestZlibReader(p)
		return readDecompressedRequestBody(p.zr)
	default:
		return nil, errors.New("unsupported Content-Encoding")
	}
}

func readDecompressedRequestBody(reader io.Reader) ([]byte, error) {
	// Probe past the boundary: LimitReader would accept a truncated body and
	// skip the checksum when the decoded payload exactly fills the limit.
	bounded := http.MaxBytesReader(nil, io.NopCloser(reader), maxDecompressedBodySize)
	return readRequestBodyPooledChunks(bounded, nil, nil, 0)
}

// NormalizeLenientJSONRequestBody escapes raw control bytes that broken
// OpenAI-compatible clients sometimes place inside JSON strings.
func NormalizeLenientJSONRequestBody(body []byte, maxNormalizedBytes int64) ([]byte, error) {
	if maxNormalizedBytes <= 0 {
		maxNormalizedBytes = maxDecompressedBodySize
	}

	body = trimUTF8BOM(body)
	if len(body) == 0 {
		return body, nil
	}
	if int64(len(body)) > maxNormalizedBytes {
		return nil, &http.MaxBytesError{Limit: maxNormalizedBytes}
	}
	// Most compact requests need no repair. Skip string-state tracking when
	// there are no raw control bytes; strict JSON validation stays with callers.
	if !containsJSONControlByte(body) {
		return body, nil
	}

	var out []byte
	inString := false
	escaped := false
	for i, b := range body {
		if inString && isJSONControlByte(b) {
			if out == nil {
				capHint := len(body) + 6
				if int64(capHint) > maxNormalizedBytes {
					capHint = int(maxNormalizedBytes)
				}
				out = make([]byte, 0, capHint)
				out = append(out, body[:i]...)
			}
			if int64(len(out)+6) > maxNormalizedBytes {
				return nil, &http.MaxBytesError{Limit: maxNormalizedBytes}
			}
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

		if out != nil {
			if int64(len(out)+1) > maxNormalizedBytes {
				return nil, &http.MaxBytesError{Limit: maxNormalizedBytes}
			}
			out = append(out, b)
		}
	}
	if out != nil {
		return out, nil
	}
	return body, nil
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
