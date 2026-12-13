package streamengine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// SSEEventBufferCap is the default 64 KiB cap for buffering uncommitted SSE
	// event lines before spilling or dropping oversized buffers on reset.
	SSEEventBufferCap = 64 * 1024
)

// TTFTTracker records Time-To-First-Token in milliseconds once per stream with
// zero per-frame heap allocations.
type TTFTTracker struct {
	startTime time.Time
	recorded  bool
	ms        int
}

// NewTTFTTracker initializes a TTFTTracker anchored at startTime.
func NewTTFTTracker(startTime time.Time) TTFTTracker {
	return TTFTTracker{startTime: startTime}
}

// Mark records elapsed milliseconds since startTime if not already recorded.
// Returns true only on the first call.
func (t *TTFTTracker) Mark() bool {
	return t.MarkAt(time.Now())
}

// MarkAt records elapsed milliseconds at now if not already recorded.
func (t *TTFTTracker) MarkAt(now time.Time) bool {
	if t == nil || t.recorded {
		return false
	}
	t.ms = int(now.Sub(t.startTime).Milliseconds())
	t.recorded = true
	return true
}

// Recorded reports whether first-token latency has been captured.
func (t *TTFTTracker) Recorded() bool {
	return t != nil && t.recorded
}

// MillisecondsPtr returns a pointer to the recorded TTFT in milliseconds, or
// nil if no qualifying output event was observed.
func (t *TTFTTracker) MillisecondsPtr() *int {
	if t == nil || !t.recorded {
		return nil
	}
	ms := t.ms
	return &ms
}

// Value returns the recorded TTFT in milliseconds and whether it was recorded.
func (t *TTFTTracker) Value() (int, bool) {
	if t == nil || !t.recorded {
		return 0, false
	}
	return t.ms, true
}

// FrameBoundary guards SSE passthrough writers against leaking unterminated or
// glued frames when an upstream stream breaks, times out, or transitions into a
// synthetic error event.
//
// It keeps reusable eventBuf / writeBuf scratch slices so complete lines are
// emitted in a single w.Write call (preserving downstream capture fast paths)
// while buffering incomplete lines within MaxBufCap.
type FrameBoundary struct {
	eventBuf          []byte
	writeBuf          []byte
	inPartialEvent    bool
	maxBufCap         int
	maxWriteRetainCap int
}

// NewFrameBoundary constructs a FrameBoundary with the given single-event
// buffer cap (defaults to SSEEventBufferCap when <= 0).
func NewFrameBoundary(maxBufCap int) FrameBoundary {
	if maxBufCap <= 0 {
		maxBufCap = SSEEventBufferCap
	}
	return FrameBoundary{
		maxBufCap:         maxBufCap,
		maxWriteRetainCap: SSEEventBufferCap,
	}
}

func (f *FrameBoundary) effectiveBufCap() int {
	if f.maxBufCap > 0 {
		return f.maxBufCap
	}
	return SSEEventBufferCap
}

func (f *FrameBoundary) effectiveWriteRetainCap() int {
	if f.maxWriteRetainCap > 0 {
		return f.maxWriteRetainCap
	}
	return SSEEventBufferCap
}

// InPartialEvent reports whether lines of an open SSE event have already been
// written to the downstream writer without a closing blank line.
func (f *FrameBoundary) InPartialEvent() bool {
	return f != nil && f.inPartialEvent
}

// SetInPartialEvent explicitly updates the open-event tracking flag.
func (f *FrameBoundary) SetInPartialEvent(open bool) {
	if f != nil {
		f.inPartialEvent = open
	}
}

// HasBuffered reports whether uncommitted SSE lines are currently staged.
func (f *FrameBoundary) HasBuffered() bool {
	return f != nil && len(f.eventBuf) > 0
}

// BufferedLen returns the number of uncommitted bytes staged in eventBuf.
func (f *FrameBoundary) BufferedLen() int {
	if f == nil {
		return 0
	}
	return len(f.eventBuf)
}

// BufferedBytes returns the current staged event bytes (read-only view).
func (f *FrameBoundary) BufferedBytes() []byte {
	if f == nil {
		return nil
	}
	return f.eventBuf
}

// ResetEventBuf clears staged event bytes while dropping oversized backing arrays.
func (f *FrameBoundary) ResetEventBuf() {
	if f == nil {
		return
	}
	if cap(f.eventBuf) <= f.effectiveBufCap() {
		f.eventBuf = f.eventBuf[:0]
	} else {
		f.eventBuf = nil
	}
}

// PrepareWriteBuf resets and populates the reusable scratch buffer with raw and
// returns it for optional in-place/rewrite transformations before writing.
func (f *FrameBoundary) PrepareWriteBuf(raw string) []byte {
	f.writeBuf = append(f.writeBuf[:0], raw...)
	return f.writeBuf
}

// RetainWriteBuf saves buf back into writeBuf when its capacity is within the
// retention cap, preventing oversized single-line slices from sticking around.
func (f *FrameBoundary) RetainWriteBuf(buf []byte) {
	limit := f.effectiveWriteRetainCap()
	if cap(buf) <= limit {
		f.writeBuf = buf
	} else if cap(f.writeBuf) > limit {
		f.writeBuf = nil
	}
}

// WriteSingleLine writes line followed by '\n' in a single w.Write call and
// updates inPartialEvent (true for non-empty lines, false for blank lines).
func (f *FrameBoundary) WriteSingleLine(w io.Writer, line string) error {
	if line == "" {
		_, err := w.Write(NewlineBytes)
		if err == nil {
			f.inPartialEvent = false
		}
		return err
	}
	f.writeBuf = append(f.writeBuf[:0], line...)
	f.writeBuf = append(f.writeBuf, '\n')
	_, err := w.Write(f.writeBuf)
	if cap(f.writeBuf) > f.effectiveWriteRetainCap() {
		f.writeBuf = nil
	}
	if err == nil {
		f.inPartialEvent = true
	}
	return err
}

// WriteBlankLine commits any staged eventBuf together with the terminating '\n'
// in one Write call, or writes a bare '\n' when no lines are buffered.
func (f *FrameBoundary) WriteBlankLine(w io.Writer) error {
	var err error
	if len(f.eventBuf) > 0 {
		f.eventBuf = append(f.eventBuf, '\n')
		_, err = w.Write(f.eventBuf)
		f.ResetEventBuf()
	} else {
		_, err = w.Write(NewlineBytes)
	}
	if err == nil {
		f.inPartialEvent = false
	}
	return err
}

// BufferLine appends line + '\n' into eventBuf if doing so stays within the
// configured MaxBufCap (reserving 1 extra byte for a closing '\n').
// Returns false without mutating eventBuf when the buffer cap would be exceeded.
func (f *FrameBoundary) BufferLine(line string) bool {
	if len(f.eventBuf)+len(line)+2 > f.effectiveBufCap() {
		return false
	}
	f.eventBuf = append(f.eventBuf, line...)
	f.eventBuf = append(f.eventBuf, '\n')
	return true
}

// WriteOrBufferLineWithNewline handles an already-newline-terminated SSE line:
//   - If bufferIfPossible is true, no bytes of the current event have spilled
//     yet, and eventBuf has room (including 1 byte for a closing '\n'), it
//     stages lineWithNewline in eventBuf and returns (false, nil).
//   - Otherwise, it writes any staged eventBuf + lineWithNewline to w (combined
//     into a single Write when within MaxBufCap), marks inPartialEvent = true as
//     soon as any byte of the event commits to w, and returns (true, err).
func (f *FrameBoundary) WriteOrBufferLineWithNewline(w io.Writer, lineWithNewline []byte, bufferIfPossible bool) (bool, error) {
	wrote, _, err := f.WriteOrBufferLineWithNewlineDetail(w, lineWithNewline, bufferIfPossible)
	return wrote, err
}

// WriteOrBufferLineWithNewlineDetail behaves like WriteOrBufferLineWithNewline
// and additionally reports bufferedCommitted=true whenever previously buffered
// eventBuf bytes were written to w without error (including when a subsequent
// split write of lineWithNewline fails).
func (f *FrameBoundary) WriteOrBufferLineWithNewlineDetail(w io.Writer, lineWithNewline []byte, bufferIfPossible bool) (wrote bool, bufferedCommitted bool, err error) {
	maxCap := f.effectiveBufCap()
	if !f.inPartialEvent && bufferIfPossible && len(f.eventBuf)+len(lineWithNewline)+1 <= maxCap {
		f.eventBuf = append(f.eventBuf, lineWithNewline...)
		return false, false, nil
	}
	if len(f.eventBuf) > 0 && len(f.eventBuf)+len(lineWithNewline) <= maxCap {
		f.eventBuf = append(f.eventBuf, lineWithNewline...)
		_, err = w.Write(f.eventBuf)
		f.ResetEventBuf()
		if err == nil {
			f.inPartialEvent = true
			return true, true, nil
		}
		return true, false, err
	}
	if len(f.eventBuf) > 0 {
		_, err = w.Write(f.eventBuf)
		f.ResetEventBuf()
		if err == nil {
			f.inPartialEvent = true
			bufferedCommitted = true
		}
	}
	if err == nil {
		_, err = w.Write(lineWithNewline)
		if err == nil {
			f.inPartialEvent = true
		}
	}
	return true, bufferedCommitted, err
}

// FlushBufferedAndClose writes any staged eventBuf followed by a closing '\n'
// (or just '\n' if an open event already spilled) so an intentional mid-stream
// abort (such as balance hold top-up failure) leaves the wire stream on a clean
// SSE event boundary.
func (f *FrameBoundary) FlushBufferedAndClose(w io.Writer) {
	if f == nil {
		return
	}
	if w != nil {
		if len(f.eventBuf) > 0 {
			f.eventBuf = append(f.eventBuf, '\n')
			_, _ = w.Write(f.eventBuf)
		} else if f.inPartialEvent {
			_, _ = w.Write(NewlineBytes)
		}
	}
	f.ResetEventBuf()
	f.inPartialEvent = false
}

// DiscardOrClose drops any uncommitted buffered event lines; if an open event
// has already spilled bytes to w, it writes a closing '\n' so subsequent error
// frames or EOF land on a clean "\n\n" boundary.
func (f *FrameBoundary) DiscardOrClose(w io.Writer) (closedOpenEvent bool, err error) {
	if f == nil {
		return false, nil
	}
	f.ResetEventBuf()
	if !f.inPartialEvent {
		return false, nil
	}
	f.inPartialEvent = false
	if w == nil {
		return false, nil
	}
	_, err = w.Write(NewlineBytes)
	return true, err
}

// TerminateOpenEvent closes an already-spilled open SSE event with '\n' without
// clearing eventBuf. Returns true if a closing newline was attempted.
func (f *FrameBoundary) TerminateOpenEvent(w io.Writer) (wrote bool, err error) {
	if f == nil || !f.inPartialEvent {
		return false, nil
	}
	f.inPartialEvent = false
	if w == nil {
		return false, nil
	}
	_, err = w.Write(NewlineBytes)
	return true, err
}

// WriteErrorFrame guarantees a clean SSE event boundary by discarding/closing
// any partial frame before writing frame and flushing flusher (if non-nil).
func (f *FrameBoundary) WriteErrorFrame(w io.Writer, flusher http.Flusher, frame string) error {
	if _, err := f.DiscardOrClose(w); err != nil {
		return err
	}
	if _, err := io.WriteString(w, frame); err != nil {
		return err
	}
	if flusher != nil {
		flusher.Flush()
	}
	return nil
}

// WriteSSEHeaders sets the standard anti-buffering SSE response headers.
func WriteSSEHeaders(h http.Header) {
	if h == nil {
		return
	}
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
}

// FormatAnthropicErrorSSE formats an Anthropic standard SSE error event frame.
func FormatAnthropicErrorSSE(reason, message string) []byte {
	if message == "" {
		message = reason
	}
	body, err := json.Marshal(map[string]any{
		"type": "error",
		"error": map[string]string{
			"type":    reason,
			"message": message,
		},
	})
	if err != nil {
		body = []byte(fmt.Sprintf(`{"type":"error","error":{"type":%q,"message":%q}}`, reason, message))
	}
	frame := make([]byte, 0, len("event: error\ndata: \n\n")+len(body))
	frame = append(frame, "event: error\ndata: "...)
	frame = append(frame, body...)
	frame = append(frame, '\n', '\n')
	return frame
}

// FormatOpenAIErrorSSE formats an OpenAI Responses SSE error event frame.
func FormatOpenAIErrorSSE(reason, message string, named bool) string {
	payload := `{"type":"error","sequence_number":0,"error":{"type":"upstream_error","message":` +
		strconv.Quote(message) + `,"code":` + strconv.Quote(reason) + `}}`
	if named {
		return "event: error\ndata: " + payload + "\n\n"
	}
	return "data: " + payload + "\n\n"
}

// ExtractSSEDataLine extracts the payload of an SSE "data:" line (supporting
// "data: xxx", "data:xxx", and leading spaces/tabs after the colon).
func ExtractSSEDataLine(line string) (string, bool) {
	if !strings.HasPrefix(line, "data:") {
		return "", false
	}
	start := len("data:")
	for start < len(line) && (line[start] == ' ' || line[start] == '\t') {
		start++
	}
	return line[start:], true
}

// ExtractSSEEventLine extracts the trimmed event name from an SSE "event:" line.
func ExtractSSEEventLine(line string) (string, bool) {
	if !strings.HasPrefix(line, "event:") {
		return "", false
	}
	start := len("event:")
	for start < len(line) && (line[start] == ' ' || line[start] == '\t') {
		start++
	}
	return strings.TrimSpace(line[start:]), true
}

// ExtractSSEDataLineBytes extracts the payload bytes of an SSE "data:" line.
func ExtractSSEDataLineBytes(line []byte) ([]byte, bool) {
	if len(line) < len("data:") || string(line[:len("data:")]) != "data:" {
		return nil, false
	}
	start := len("data:")
	for start < len(line) && (line[start] == ' ' || line[start] == '\t') {
		start++
	}
	return line[start:], true
}

// ExtractSSEEventLineBytes extracts the trimmed event name bytes from an SSE
// "event:" line.
func ExtractSSEEventLineBytes(line []byte) ([]byte, bool) {
	if len(line) < len("event:") || string(line[:len("event:")]) != "event:" {
		return nil, false
	}
	start := len("event:")
	for start < len(line) && (line[start] == ' ' || line[start] == '\t') {
		start++
	}
	return bytes.TrimSpace(line[start:]), true
}
