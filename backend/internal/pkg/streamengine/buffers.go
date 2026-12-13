package streamengine

import (
	"bufio"
	"io"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

const (
	// ScannerBuf64KSize is the pooled initial backing buffer for SSE scanners.
	ScannerBuf64KSize = 64 * 1024

	// ScannerTokenMax bounds SSE scanner growth without rejecting normal base64
	// media frames across passthrough and client-tool restoration routes.
	ScannerTokenMax = 16 * 1024 * 1024

	// LineRingSize is the pooled ring buffer size for async SSE line pumps.
	LineRingSize = 32 * 1024

	// LargeLinePoolCap caps retained largeBuf capacity when returning a LineRing
	// to the pool so single giant media frames do not pin multi-MiB slices.
	LargeLinePoolCap = 64 * 1024

	// DefaultQueueSize is the bounded async SSE event channel capacity. It must
	// remain > 0 so downstream batch-flushing checks (QueueDrained / len == 0)
	// can coalesce bursts when multiple lines arrive in one upstream Read.
	DefaultQueueSize = 16

	// DefaultShutdownTimeout bounds how long LinePump.Stop waits for an exiting
	// scanner goroutine before giving up on returning the LineRing to its pool.
	DefaultShutdownTimeout = time.Second
)

// ActivityReader wraps an io.Reader and records UnixNano timestamps into
// LastReadAt whenever bytes arrive, before any downstream frame buffering.
type ActivityReader struct {
	R          io.Reader
	LastReadAt *int64
}

func (a *ActivityReader) Read(p []byte) (int, error) {
	n, err := a.R.Read(p)
	if n > 0 && a.LastReadAt != nil {
		atomic.StoreInt64(a.LastReadAt, time.Now().UnixNano())
	}
	return n, err
}

// ResolveMaxLineSize returns configuredMax when positive, otherwise fallbackMax.
func ResolveMaxLineSize(configuredMax, fallbackMax int) int {
	if configuredMax > 0 {
		return configuredMax
	}
	return fallbackMax
}

// ResolveDataIntervalTimeout resolves the effective SSE inter-data silence
// timeout in seconds. When persistentStream is true (e.g. Codex persistent
// mode), the data-interval watchdog is explicitly exempted and returns 0.
func ResolveDataIntervalTimeout(timeoutSeconds int, persistentStream bool) time.Duration {
	if persistentStream || timeoutSeconds <= 0 {
		return 0
	}
	return time.Duration(timeoutSeconds) * time.Second
}

// ResolveKeepaliveInterval resolves the effective downstream SSE keepalive
// interval from a configuration value in seconds.
func ResolveKeepaliveInterval(intervalSeconds int) time.Duration {
	if intervalSeconds <= 0 {
		return 0
	}
	return time.Duration(intervalSeconds) * time.Second
}

// ReadLineLimited reads a single '\n'-terminated SSE line up to maxBytes.
// Unlike bufio.Reader.ReadString/ReadBytes, it loops ReadSlice('\n') and fails
// immediately with bufio.ErrTooLong once accumulated bytes exceed maxBytes.
func ReadLineLimited(reader *bufio.Reader, maxBytes int) ([]byte, error) {
	if reader == nil {
		return nil, io.EOF
	}
	if maxBytes <= 0 {
		maxBytes = ScannerTokenMax
	}
	var buf []byte
	for {
		frag, err := reader.ReadSlice('\n')
		if len(buf)+len(frag) > maxBytes {
			return nil, bufio.ErrTooLong
		}
		if len(frag) > 0 {
			if err != bufio.ErrBufferFull && len(buf) == 0 {
				out := make([]byte, len(frag))
				copy(out, frag)
				return out, err
			}
			buf = append(buf, frag...)
		}
		if err != bufio.ErrBufferFull {
			return buf, err
		}
	}
}

// ReadLineStringLimited reads a bounded SSE line and hands ownership of the
// freshly allocated byte slice over as a string without a second copy.
func ReadLineStringLimited(reader *bufio.Reader, maxBytes int) (string, error) {
	line, err := ReadLineLimited(reader, maxBytes)
	if len(line) == 0 {
		return "", err
	}
	return unsafe.String(unsafe.SliceData(line), len(line)), err
}

// AttachScannerBuffer configures scanner with a bounded token cap of
// ScannerTokenMax (or smaller if maxToken is lower).
func AttachScannerBuffer(scanner *bufio.Scanner, scratch []byte, maxToken int) {
	AttachScannerBufferCapped(scanner, scratch, maxToken, ScannerTokenMax)
}

// AttachScannerBufferCapped configures scanner with scratch as its initial
// buffer while clamping both initial capacity and maxToken to capBytes.
func AttachScannerBufferCapped(scanner *bufio.Scanner, scratch []byte, maxToken, capBytes int) {
	if scanner == nil {
		return
	}
	if capBytes <= 0 {
		capBytes = ScannerTokenMax
	}
	if maxToken <= 0 || maxToken > capBytes {
		maxToken = capBytes
	}
	if cap(scratch) == 0 {
		initial := ScannerBuf64KSize
		if initial > maxToken {
			initial = maxToken
		}
		scratch = make([]byte, 0, initial)
	}
	// bufio.Scanner treats cap(buf) as its initial buffer length. Slice cap to
	// maxToken so tokens exceeding maxToken still trigger bufio.ErrTooLong.
	if cap(scratch) > maxToken {
		scratch = scratch[:0:maxToken]
	} else {
		scratch = scratch[:0]
	}
	scanner.Buffer(scratch, maxToken)
}

// ScannerBuf64K is a fixed 64 KiB array pooled for bufio.Scanner backing memory.
type ScannerBuf64K [ScannerBuf64KSize]byte

var scannerBuf64KPool = sync.Pool{
	New: func() any {
		return new(ScannerBuf64K)
	},
}

// GetScannerBuf64K acquires a pooled 64 KiB scanner buffer.
func GetScannerBuf64K() *ScannerBuf64K {
	if buf, ok := scannerBuf64KPool.Get().(*ScannerBuf64K); ok && buf != nil {
		return buf
	}
	return new(ScannerBuf64K)
}

// PutScannerBuf64K returns a 64 KiB scanner buffer to the pool.
func PutScannerBuf64K(buf *ScannerBuf64K) {
	if buf == nil {
		return
	}
	scannerBuf64KPool.Put(buf)
}

// LineRing is a pooled single-producer / single-consumer ring buffer used by
// async SSE LinePump goroutines to hand off scanner.Bytes() without per-line
// heap allocations.
type LineRing struct {
	ring     [LineRingSize]byte
	LargeBuf []byte
}

var lineRingPool = sync.Pool{
	New: func() any {
		return &LineRing{}
	},
}

// GetLineRing acquires a pooled LineRing.
func GetLineRing() *LineRing {
	if r, ok := lineRingPool.Get().(*LineRing); ok && r != nil {
		return r
	}
	return &LineRing{}
}

// PutLineRing resets and returns r to the LineRing pool, dropping oversized
// LargeBuf allocations above LargeLinePoolCap.
func PutLineRing(r *LineRing) {
	if r == nil {
		return
	}
	if cap(r.LargeBuf) > LargeLinePoolCap {
		r.LargeBuf = nil
	} else {
		r.LargeBuf = r.LargeBuf[:0]
	}
	lineRingPool.Put(r)
}

// CopyLine copies an ephemeral scanner.Bytes() slice into the pooled ring (or
// LargeBuf when needAck guarantees single-in-flight consumption), returning a
// stable slice and the ring write position to store into ringConsumed once the
// consumer finishes with the line (0 when no ring slot was used).
func (r *LineRing) CopyLine(
	raw []byte,
	needAck bool,
	ringWrite *uint64,
	ringConsumed *atomic.Uint64,
	canonicalFn func([]byte) []byte,
) ([]byte, uint64) {
	if len(raw) == 0 {
		return nil, 0
	}
	if canonicalFn != nil {
		if staticLine := canonicalFn(raw); staticLine != nil {
			return staticLine, 0
		}
	}
	if needAck {
		// Single-in-flight ack guarantees the consumer finishes reading
		// LargeBuf before this goroutine scans the next line.
		r.LargeBuf = append(r.LargeBuf[:0], raw...)
		return r.LargeBuf[:len(raw):len(raw)], 0
	}
	n := uint64(len(raw))
	if n <= LineRingSize {
		w := *ringWrite
		offset := w % LineRingSize
		candidateStart := w
		if n > LineRingSize-offset {
			candidateStart = w + (LineRingSize - offset)
		}
		candidateEnd := candidateStart + n
		if candidateEnd-ringConsumed.Load() <= LineRingSize {
			physStart := int(candidateStart % LineRingSize)
			copy(r.ring[physStart:], raw)
			*ringWrite = candidateEnd
			return r.ring[physStart : physStart+len(raw) : physStart+len(raw)], candidateEnd
		}
	}
	return append([]byte(nil), raw...), 0
}

var bufWriter4KPool = sync.Pool{
	New: func() any {
		return bufio.NewWriterSize(io.Discard, 4*1024)
	},
}

// GetBufWriter4K acquires a pooled 4 KiB bufio.Writer reset to w.
func GetBufWriter4K(w io.Writer) *bufio.Writer {
	if bw, ok := bufWriter4KPool.Get().(*bufio.Writer); ok && bw != nil {
		bw.Reset(w)
		return bw
	}
	return bufio.NewWriterSize(w, 4*1024)
}

// PutBufWriter4K detaches bw from its underlying writer and returns it to the pool.
func PutBufWriter4K(bw *bufio.Writer) {
	if bw == nil {
		return
	}
	bw.Reset(io.Discard)
	bufWriter4KPool.Put(bw)
}

var (
	// NewlineBytes is a shared single newline byte slice for zero-alloc writes.
	NewlineBytes = []byte("\n")

	// KeepaliveCommentBytes is the standard SSE comment keepalive frame.
	KeepaliveCommentBytes = []byte(":\n\n")

	// AnthropicPingFrame is the standard Anthropic SSE ping event frame.
	AnthropicPingFrame = "event: ping\ndata: {\"type\": \"ping\"}\n\n"

	sseEventLineAnthropicMessageStart      = []byte("event: message_start")
	sseEventLineAnthropicContentBlockStart = []byte("event: content_block_start")
	sseEventLineAnthropicContentBlockDelta = []byte("event: content_block_delta")
	sseEventLineAnthropicContentBlockStop  = []byte("event: content_block_stop")
	sseEventLineAnthropicMessageDelta      = []byte("event: message_delta")
	sseEventLineAnthropicMessageStop       = []byte("event: message_stop")
	sseEventLineAnthropicPing              = []byte("event: ping")

	sseEventLineCreated                   = []byte("event: response.created")
	sseEventLineInProgress                = []byte("event: response.in_progress")
	sseEventLineCompleted                 = []byte("event: response.completed")
	sseEventLineDone                      = []byte("event: response.done")
	sseEventLineFailed                    = []byte("event: response.failed")
	sseEventLineIncomplete                = []byte("event: response.incomplete")
	sseEventLineOutputItemAdded           = []byte("event: response.output_item.added")
	sseEventLineOutputItemDone            = []byte("event: response.output_item.done")
	sseEventLineContentPartAdded          = []byte("event: response.content_part.added")
	sseEventLineContentPartDone           = []byte("event: response.content_part.done")
	sseEventLineOutputTextDelta           = []byte("event: response.output_text.delta")
	sseEventLineOutputTextDone            = []byte("event: response.output_text.done")
	sseEventLineReasoningSummaryPartAdded = []byte("event: response.reasoning_summary_part.added")
	sseEventLineReasoningSummaryPartDone  = []byte("event: response.reasoning_summary_part.done")
	sseEventLineReasoningSummaryTextDelta = []byte("event: response.reasoning_summary_text.delta")
	sseEventLineReasoningSummaryTextDone  = []byte("event: response.reasoning_summary_text.done")
	sseEventLineReasoningTextDelta        = []byte("event: response.reasoning_text.delta")
	sseEventLineReasoningTextDone         = []byte("event: response.reasoning_text.done")
	sseEventLineFuncCallArgsDelta         = []byte("event: response.function_call_arguments.delta")
	sseEventLineFuncCallArgsDone          = []byte("event: response.function_call_arguments.done")
	sseEventLineCustomToolCallInputDelta  = []byte("event: response.custom_tool_call_input.delta")
	sseEventLineCustomToolCallInputDone   = []byte("event: response.custom_tool_call_input.done")
	sseEventLineRefusalDelta              = []byte("event: response.refusal.delta")
	sseEventLineRefusalDone               = []byte("event: response.refusal.done")
	sseEventLineError                     = []byte("event: error")
)

// CanonicalOpenAIEventLineBytes returns a static backing slice for common
// OpenAI Responses SSE event header lines to avoid copying them into LineRing.
func CanonicalOpenAIEventLineBytes(raw []byte) []byte {
	switch string(raw) {
	case "event: response.output_text.delta":
		return sseEventLineOutputTextDelta
	case "event: response.output_text.done":
		return sseEventLineOutputTextDone
	case "event: response.reasoning_summary_text.delta":
		return sseEventLineReasoningSummaryTextDelta
	case "event: response.reasoning_summary_text.done":
		return sseEventLineReasoningSummaryTextDone
	case "event: response.reasoning_text.delta":
		return sseEventLineReasoningTextDelta
	case "event: response.reasoning_text.done":
		return sseEventLineReasoningTextDone
	case "event: response.function_call_arguments.delta":
		return sseEventLineFuncCallArgsDelta
	case "event: response.function_call_arguments.done":
		return sseEventLineFuncCallArgsDone
	case "event: response.custom_tool_call_input.delta":
		return sseEventLineCustomToolCallInputDelta
	case "event: response.custom_tool_call_input.done":
		return sseEventLineCustomToolCallInputDone
	case "event: response.created":
		return sseEventLineCreated
	case "event: response.in_progress":
		return sseEventLineInProgress
	case "event: response.completed":
		return sseEventLineCompleted
	case "event: response.done":
		return sseEventLineDone
	case "event: response.failed":
		return sseEventLineFailed
	case "event: response.incomplete":
		return sseEventLineIncomplete
	case "event: response.output_item.added":
		return sseEventLineOutputItemAdded
	case "event: response.output_item.done":
		return sseEventLineOutputItemDone
	case "event: response.content_part.added":
		return sseEventLineContentPartAdded
	case "event: response.content_part.done":
		return sseEventLineContentPartDone
	case "event: response.reasoning_summary_part.added":
		return sseEventLineReasoningSummaryPartAdded
	case "event: response.reasoning_summary_part.done":
		return sseEventLineReasoningSummaryPartDone
	case "event: response.refusal.delta":
		return sseEventLineRefusalDelta
	case "event: response.refusal.done":
		return sseEventLineRefusalDone
	case "event: error":
		return sseEventLineError
	default:
		return nil
	}
}

// CanonicalAnthropicEventLineBytes returns a static backing slice for common
// Anthropic Messages SSE event header lines to avoid copying them into LineRing.
func CanonicalAnthropicEventLineBytes(raw []byte) []byte {
	switch string(raw) {
	case "event: content_block_delta":
		return sseEventLineAnthropicContentBlockDelta
	case "event: content_block_start":
		return sseEventLineAnthropicContentBlockStart
	case "event: content_block_stop":
		return sseEventLineAnthropicContentBlockStop
	case "event: message_start":
		return sseEventLineAnthropicMessageStart
	case "event: message_delta":
		return sseEventLineAnthropicMessageDelta
	case "event: message_stop":
		return sseEventLineAnthropicMessageStop
	case "event: ping":
		return sseEventLineAnthropicPing
	case "event: error":
		return sseEventLineError
	default:
		return nil
	}
}
