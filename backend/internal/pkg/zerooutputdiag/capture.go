package zerooutputdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"
)

const (
	MaxBodyHeadBytes     = 12 * 1024
	MaxBodyTailBytes     = 4 * 1024
	MaxBodySnippetBytes  = MaxBodyHeadBytes + MaxBodyTailBytes // 16 KiB
	MaxHeadersJSONBytes  = 4 * 1024
	MaxHeaderValueBytes  = 512
	MaxErrorSummaryBytes = 512
	MaxSSEEventTypeBytes = 128
)

var (
	reBearerToken            = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{8,}`)
	reBasicToken             = regexp.MustCompile(`(?i)\bBasic\s+[A-Za-z0-9+/=]{6,}`)
	reSKToken                = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{12,}`)
	reUAKToken               = regexp.MustCompile(`\buak_[A-Za-z0-9_-]{8,}`)
	reAIzaToken              = regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{16,}`)
	reAdminSCTok             = regexp.MustCompile(`\badm_sc_[A-Za-z0-9_-]{8,}`)
	reQuotedCredField        = regexp.MustCompile(`(?i)("(?:auth[_-]?token|authorization|api[_-]?key|access[_-]?token|refresh[_-]?token|client[_-]?secret|secret[_-]?key|x-api-key|x-goog-api-key)"\s*:\s*")((?:\\.|[^"\\])*)(")`)
	reEscapedQuotedCredField = regexp.MustCompile(`(?i)(\\"(?:auth[_-]?token|authorization|api[_-]?key|access[_-]?token|refresh[_-]?token|client[_-]?secret|secret[_-]?key|x-api-key|x-goog-api-key)\\"\s*:\s*\\")((?:\\\\.|[^"\\])*)(\\")`)

	// Boundary-safe partial secret patterns used when truncation splits head/tail.
	reTrailingPartialQuotedCred = regexp.MustCompile(`(?i)("(?:auth[_-]?token|authorization|api[_-]?key|access[_-]?token|refresh[_-]?token|client[_-]?secret|secret[_-]?key|x-api-key|x-goog-api-key)"\s*:\s*")((?:\\.|[^"\\])*)$`)
	reTrailingPartialBearer     = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+$`)
	reTrailingPartialBasic      = regexp.MustCompile(`(?i)\bBasic\s+[A-Za-z0-9+/=]+$`)
	reTrailingPartialPrefix     = regexp.MustCompile(`\b(sk-|uak_|AIza|adm_sc_)[A-Za-z0-9_-]*$`)
	reLeadingLongToken          = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]{6,}`)
	reLeadingQuotedSuffix       = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]+(\\?")`)
	reNonNullFinishReason       = regexp.MustCompile(`"(?:finish_reason|finishReason)"\s*:\s*"[^"]+"`)
)

type captureCtxKey struct{}
type snapshotCtxKey struct{}

// Snapshot is an immutable, redacted, bounded upstream response capture ready
// to be carried across async usage workers without pinning request buffers.
type Snapshot struct {
	RequestWritten    bool
	UpstreamStatus    int
	UpstreamRequestID string
	UpstreamHeaders   json.RawMessage
	UpstreamBody      string
	BodyBytesTotal    int64
	BodyTruncated     bool
	SSEEventCount     int
	LastSSEEventType  string
	SawTerminalEvent  bool
	ResponseBytes     int64
	DownstreamBytes   int64
	BodyEOF           bool
	ErrorSummary      string
}

// Capture holds the latest upstream attempt observation for one HTTP request.
type Capture struct {
	mu        sync.Mutex
	discarded bool
	latest    *Attempt
}

// NewCapture creates a lightweight per-request capture handle. No body buffers
// are allocated until upstream response bytes are actually read.
func NewCapture() *Capture {
	return &Capture{}
}

// WithCapture attaches a Capture handle to ctx.
func WithCapture(ctx context.Context, c *Capture) context.Context {
	if ctx == nil || c == nil {
		return ctx
	}
	return context.WithValue(ctx, captureCtxKey{}, c)
}

// CaptureFrom extracts the per-request Capture handle from ctx, if any.
func CaptureFrom(ctx context.Context) *Capture {
	if ctx == nil {
		return nil
	}
	c, _ := ctx.Value(captureCtxKey{}).(*Capture)
	return c
}

// Discard releases any buffered upstream response bytes on the request capture.
// Call this as soon as a request produces output_tokens > 0 so normal traffic
// never retains capture buffers in async usage queues.
func Discard(ctx context.Context) {
	if c := CaptureFrom(ctx); c != nil {
		c.Discard()
	}
}

// WithSnapshot attaches an immutable redacted Snapshot to a detached context.
func WithSnapshot(ctx context.Context, s *Snapshot) context.Context {
	if ctx == nil || s == nil {
		return ctx
	}
	return context.WithValue(ctx, snapshotCtxKey{}, s)
}

// SnapshotFrom extracts an immutable Snapshot from ctx, if any.
func SnapshotFrom(ctx context.Context) *Snapshot {
	if ctx == nil {
		return nil
	}
	s, _ := ctx.Value(snapshotCtxKey{}).(*Snapshot)
	return s
}

// Discard marks this capture discarded and drops references to any buffered data.
func (c *Capture) Discard() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.discarded = true
	if c.latest != nil {
		c.latest.clearBuffers()
		c.latest = nil
	}
	c.mu.Unlock()
}

// IsDiscarded reports whether Discard has already been called.
func (c *Capture) IsDiscarded() bool {
	if c == nil {
		return true
	}
	c.mu.Lock()
	d := c.discarded
	c.mu.Unlock()
	return d
}

// Attempt records one upstream HTTP round-trip and its bounded body prefix/tail.
type Attempt struct {
	mu sync.Mutex

	requestWritten    bool
	upstreamStatus    int
	upstreamRequestID string
	headers           http.Header
	errorSummary      string

	head           []byte
	tail           []byte
	tailPos        int
	tailWrapped    bool
	bodyBytesTotal int64
	bodyTruncated  bool
	responseBytes  int64
	bodyEOF        bool

	// Zero-alloc incremental SSE line parser state.
	lineBuf          [192]byte
	lineLen          int
	lineOverflow     bool
	pendingEventType string
	sseEventCount    int
	lastSSEEventType string
	sawTerminalEvent bool
}

// StartAttempt attaches a lightweight httptrace hook to req when ctx carries
// an active Capture. Subsequent attempts (e.g. failovers) overwrite the prior
// attempt so only the final upstream response is retained.
func StartAttempt(req *http.Request) (*http.Request, *Attempt) {
	if req == nil {
		return nil, nil
	}
	c := CaptureFrom(req.Context())
	if c == nil {
		return req, nil
	}
	a := &Attempt{}
	c.mu.Lock()
	if c.discarded {
		c.mu.Unlock()
		return req, nil
	}
	if c.latest != nil {
		c.latest.clearBuffers()
	}
	c.latest = a
	c.mu.Unlock()

	trace := &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				a.mu.Lock()
				a.requestWritten = true
				a.mu.Unlock()
			}
		},
	}
	return req.WithContext(httptrace.WithClientTrace(req.Context(), trace)), a
}

// ObserveResponse captures response metadata and wraps resp.Body with a
// bounded tee reader. Must run AFTER response decompression so captured text is
// human-readable UTF-8 JSON/SSE.
func (a *Attempt) ObserveResponse(resp *http.Response, err error) {
	if a == nil {
		return
	}
	a.mu.Lock()
	if err != nil && a.errorSummary == "" {
		a.errorSummary = classifyTransportError(err)
	}
	if resp != nil {
		a.requestWritten = true
		a.upstreamStatus = resp.StatusCode
		a.headers = cloneHeaderShallow(resp.Header)
		a.upstreamRequestID = extractUpstreamRequestID(resp.Header)
	}
	a.mu.Unlock()

	if resp != nil && resp.Body != nil {
		resp.Body = &captureBody{ReadCloser: resp.Body, attempt: a}
	}
}

func (a *Attempt) clearBuffers() {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.head = nil
	a.tail = nil
	a.headers = nil
	a.mu.Unlock()
}

type captureBody struct {
	io.ReadCloser
	attempt *Attempt
	closing atomic.Bool
}

func (b *captureBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.attempt.appendBody(p[:n])
	}
	if err != nil {
		b.attempt.mu.Lock()
		if err == io.EOF {
			b.attempt.bodyEOF = true
			b.attempt.flushLineLocked()
		} else if !b.closing.Load() && b.attempt.errorSummary == "" {
			b.attempt.errorSummary = classifyTransportError(err)
		}
		b.attempt.mu.Unlock()
	}
	return n, err
}

func (b *captureBody) Close() error {
	b.closing.Store(true)
	return b.ReadCloser.Close()
}

func (a *Attempt) appendBody(chunk []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.responseBytes += int64(len(chunk))
	a.bodyBytesTotal += int64(len(chunk))
	a.scanSSELocked(chunk)

	rem := chunk
	if len(a.head) < MaxBodyHeadBytes {
		space := MaxBodyHeadBytes - len(a.head)
		if len(rem) <= space {
			a.head = append(a.head, rem...)
			return
		}
		a.head = append(a.head, rem[:space]...)
		rem = rem[space:]
	}
	if len(rem) == 0 {
		return
	}
	a.bodyTruncated = true
	if a.tail == nil {
		a.tail = make([]byte, MaxBodyTailBytes)
	}
	if len(rem) >= MaxBodyTailBytes {
		copy(a.tail, rem[len(rem)-MaxBodyTailBytes:])
		a.tailPos = 0
		a.tailWrapped = true
		return
	}
	first := min(len(rem), MaxBodyTailBytes-a.tailPos)
	copy(a.tail[a.tailPos:], rem[:first])
	a.tailPos += first
	if a.tailPos == MaxBodyTailBytes {
		a.tailPos = 0
		a.tailWrapped = true
	}
	if second := len(rem) - first; second > 0 {
		copy(a.tail[a.tailPos:], rem[first:])
		a.tailPos += second
	}
}

func (a *Attempt) scanSSELocked(chunk []byte) {
	for len(chunk) > 0 {
		nl := bytes.IndexByte(chunk, '\n')
		var part []byte
		if nl < 0 {
			part = chunk
			chunk = nil
		} else {
			part = chunk[:nl]
			chunk = chunk[nl+1:]
		}
		if !a.lineOverflow && len(part) > 0 {
			space := len(a.lineBuf) - a.lineLen
			if len(part) <= space {
				copy(a.lineBuf[a.lineLen:], part)
				a.lineLen += len(part)
			} else {
				copy(a.lineBuf[a.lineLen:], part[:space])
				a.lineLen = len(a.lineBuf)
				a.lineOverflow = true
			}
		}
		if nl >= 0 {
			a.flushLineLocked()
		}
	}
}

func (a *Attempt) flushLineLocked() {
	if a.lineLen == 0 {
		a.lineOverflow = false
		return
	}
	line := a.lineBuf[:a.lineLen]
	if len(line) > 0 && line[len(line)-1] == '\r' {
		line = line[:len(line)-1]
	}
	a.lineLen = 0
	a.lineOverflow = false

	if bytes.HasPrefix(line, []byte("event:")) {
		ev := strings.TrimSpace(string(line[len("event:"):]))
		if ev != "" {
			a.pendingEventType = truncateUTF8(SanitizePGText(ev), MaxSSEEventTypeBytes)
			a.lastSSEEventType = a.pendingEventType
			if IsTerminalSSEEventType(a.pendingEventType) {
				a.sawTerminalEvent = true
			}
		}
		return
	}
	if bytes.HasPrefix(line, []byte("data:")) {
		a.sseEventCount++
		payload := bytes.TrimSpace(line[len("data:"):])
		if bytes.Equal(payload, []byte("[DONE]")) {
			a.lastSSEEventType = "[DONE]"
			a.pendingEventType = ""
			a.sawTerminalEvent = true
			return
		}
		if reNonNullFinishReason.Match(payload) {
			a.sawTerminalEvent = true
		}
		if a.pendingEventType != "" {
			a.lastSSEEventType = a.pendingEventType
			if IsTerminalSSEEventType(a.pendingEventType) {
				a.sawTerminalEvent = true
			}
			a.pendingEventType = ""
			return
		}
		if typ := extractShallowJSONType(payload); typ != "" {
			a.lastSSEEventType = truncateUTF8(SanitizePGText(typ), MaxSSEEventTypeBytes)
			if IsTerminalSSEEventType(a.lastSSEEventType) {
				a.sawTerminalEvent = true
			}
		}
	}
}

// extractShallowJSONType extracts a top-level "type":"..." field from an SSE
// JSON prefix without allocating a decoder or parsing the full frame.
func extractShallowJSONType(b []byte) string {
	idx := bytes.Index(b, []byte(`"type"`))
	if idx < 0 {
		return ""
	}
	rest := b[idx+len(`"type"`):]
	rest = bytes.TrimLeft(rest, " \t")
	if len(rest) == 0 || rest[0] != ':' {
		return ""
	}
	rest = bytes.TrimLeft(rest[1:], " \t")
	if len(rest) == 0 || rest[0] != '"' {
		return ""
	}
	rest = rest[1:]
	end := bytes.IndexByte(rest, '"')
	if end <= 0 || end > MaxSSEEventTypeBytes {
		return ""
	}
	return string(rest[:end])
}

// Snapshot builds an immutable, redacted, size-bounded Snapshot of the latest
// upstream attempt (or nil if the capture was already discarded).
func (c *Capture) Snapshot(downstreamBytes int64, requestWrittenFallback bool) *Snapshot {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	if c.discarded {
		c.mu.Unlock()
		return nil
	}
	a := c.latest
	c.mu.Unlock()

	if a == nil {
		return &Snapshot{
			RequestWritten:  requestWrittenFallback,
			DownstreamBytes: downstreamBytes,
		}
	}

	a.mu.Lock()
	a.flushLineLocked()
	requestWritten := a.requestWritten || requestWrittenFallback || a.upstreamStatus > 0
	upstreamStatus := a.upstreamStatus
	upstreamReqID := a.upstreamRequestID
	headers := a.headers
	bodyBytesTotal := a.bodyBytesTotal
	sseEventCount := a.sseEventCount
	lastSSEEventType := a.lastSSEEventType
	sawTerminal := a.sawTerminalEvent || IsTerminalSSEEventType(lastSSEEventType) || a.bodyContainsTerminalSignalLocked()
	responseBytes := a.responseBytes
	bodyEOF := a.bodyEOF
	errorSummary := a.errorSummary
	scrubbedBody, bodyTruncated := a.assembleScrubbedBodyLocked()
	a.mu.Unlock()

	return &Snapshot{
		RequestWritten:    requestWritten,
		UpstreamStatus:    upstreamStatus,
		UpstreamRequestID: truncateUTF8(ScrubSensitiveTokens(upstreamReqID), 128),
		UpstreamHeaders:   RedactHeaders(headers),
		UpstreamBody:      scrubbedBody,
		BodyBytesTotal:    bodyBytesTotal,
		BodyTruncated:     bodyTruncated,
		SSEEventCount:     sseEventCount,
		LastSSEEventType:  truncateUTF8(SanitizePGText(lastSSEEventType), MaxSSEEventTypeBytes),
		SawTerminalEvent:  sawTerminal,
		ResponseBytes:     responseBytes,
		DownstreamBytes:   downstreamBytes,
		BodyEOF:           bodyEOF,
		ErrorSummary:      truncateUTF8(ScrubSensitiveTokens(errorSummary), MaxErrorSummaryBytes),
	}
}

// IsTerminalSSEEventType returns true when an SSE event type marks a clean
// protocol-level terminal event across OpenAI Responses, Chat Completions,
// and Anthropic Messages streams.
func IsTerminalSSEEventType(eventType string) bool {
	switch strings.ToLower(strings.TrimSpace(eventType)) {
	case "[done]",
		"response.completed",
		"response.done",
		"response.failed",
		"response.incomplete",
		"response.cancelled",
		"response.canceled",
		"message_stop",
		"turn.completed",
		"error":
		return true
	default:
		return false
	}
}

func (a *Attempt) bodyContainsTerminalSignalLocked() bool {
	tailBytes := a.linearTailLocked()
	if len(tailBytes) > 0 && reNonNullFinishReason.Match(tailBytes) {
		return true
	}
	if len(a.head) > 0 && reNonNullFinishReason.Match(a.head) {
		return true
	}
	return false
}

func (a *Attempt) linearTailLocked() []byte {
	if len(a.tail) == 0 {
		return nil
	}
	if a.tailWrapped {
		out := make([]byte, MaxBodyTailBytes)
		n := copy(out, a.tail[a.tailPos:])
		copy(out[n:], a.tail[:a.tailPos])
		return out
	}
	return a.tail[:a.tailPos]
}

func (a *Attempt) assembleScrubbedBodyLocked() (string, bool) {
	if len(a.head) == 0 && len(a.tail) == 0 {
		return "", false
	}
	if !a.bodyTruncated {
		scrubbed := ScrubSensitiveTokens(string(a.head))
		if len(scrubbed) > MaxBodySnippetBytes {
			return RedactTrailingPartialSecret(truncateUTF8(scrubbed, MaxBodySnippetBytes)), true
		}
		return scrubbed, false
	}

	tailBytes := a.linearTailLocked()
	omitted := a.bodyBytesTotal - int64(len(a.head)) - int64(len(tailBytes))
	if omitted <= 0 {
		// Head and tail are contiguous (total body fits within head+tail):
		// join BEFORE credential scrubbing so secrets straddling the head/tail
		// boundary are never split by a truncation marker.
		var joined strings.Builder
		joined.Grow(len(a.head) + len(tailBytes))
		_, _ = joined.Write(a.head)
		_, _ = joined.Write(tailBytes)
		scrubbed := ScrubSensitiveTokens(joined.String())
		if len(scrubbed) > MaxBodySnippetBytes {
			return RedactTrailingPartialSecret(truncateUTF8(scrubbed, MaxBodySnippetBytes)), true
		}
		return scrubbed, false
	}

	headSlice := a.head
	marker := fmt.Sprintf("\n...[truncated %d bytes]...\n", omitted)
	if maxHead := MaxBodySnippetBytes - len(marker) - len(tailBytes); maxHead < len(headSlice) {
		if maxHead < 0 {
			maxHead = 0
		}
		headSlice = headSlice[:maxHead]
		omitted = a.bodyBytesTotal - int64(len(headSlice)) - int64(len(tailBytes))
		if omitted < 0 {
			omitted = 0
		}
		marker = fmt.Sprintf("\n...[truncated %d bytes]...\n", omitted)
	}

	headStr := RedactTrailingPartialSecret(ScrubSensitiveTokens(string(headSlice)))
	tailStr := RedactLeadingPartialSecret(ScrubSensitiveTokens(string(tailBytes)))

	if budget := MaxBodySnippetBytes - len(marker) - len(tailStr); len(headStr) > budget {
		if budget < 0 {
			budget = 0
		}
		headStr = RedactTrailingPartialSecret(truncateUTF8(headStr, budget))
		if len(headStr) > budget {
			headStr = truncateUTF8(headStr, budget)
		}
	}
	if len(headStr)+len(marker)+len(tailStr) > MaxBodySnippetBytes {
		tailBudget := MaxBodySnippetBytes - len(headStr) - len(marker)
		if tailBudget < 0 {
			tailBudget = 0
		}
		if len(tailStr) > tailBudget {
			tailStr = RedactLeadingPartialSecret(SanitizePGText(tailStr[len(tailStr)-tailBudget:]))
		}
	}

	var b strings.Builder
	b.Grow(len(headStr) + len(marker) + len(tailStr))
	_, _ = b.WriteString(headStr)
	_, _ = b.WriteString(marker)
	_, _ = b.WriteString(tailStr)
	return b.String(), true
}

// SanitizePGText strips NUL bytes and replaces invalid UTF-8 sequences so
// PostgreSQL never rejects a batch with SQLSTATE 22021.
func SanitizePGText(s string) string {
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, 0) >= 0 {
		s = strings.ReplaceAll(s, "\x00", "")
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	return s
}

// ScrubSensitiveTokens sanitizes text for PostgreSQL and scrubs secret-like
// credential tokens (Bearer, Basic, sk-, uak_, AIza, adm_sc_, and quoted
// credential JSON fields such as authToken/Authorization/api_key/apiKey/access_token).
func ScrubSensitiveTokens(s string) string {
	s = SanitizePGText(s)
	if s == "" {
		return ""
	}
	s = reBearerToken.ReplaceAllString(s, "Bearer [redacted]")
	s = reBasicToken.ReplaceAllString(s, "Basic [redacted]")
	s = reSKToken.ReplaceAllString(s, "sk-[redacted]")
	s = reUAKToken.ReplaceAllString(s, "uak_[redacted]")
	s = reAIzaToken.ReplaceAllString(s, "AIza[redacted]")
	s = reAdminSCTok.ReplaceAllString(s, "adm_sc_[redacted]")
	s = reEscapedQuotedCredField.ReplaceAllString(s, "${1}[redacted]${3}")
	s = reQuotedCredField.ReplaceAllString(s, "${1}[redacted]${3}")
	return s
}

// RedactTrailingPartialSecret conservatively redacts any partial secret or
// unterminated quoted credential field right at the end of a truncated head.
func RedactTrailingPartialSecret(s string) string {
	if s == "" {
		return ""
	}
	s = reTrailingPartialQuotedCred.ReplaceAllString(s, "${1}[redacted]")
	s = reTrailingPartialBearer.ReplaceAllString(s, "Bearer [redacted]")
	s = reTrailingPartialBasic.ReplaceAllString(s, "Basic [redacted]")
	s = reTrailingPartialPrefix.ReplaceAllString(s, "${1}[redacted]")
	return s
}

// RedactLeadingPartialSecret conservatively redacts an orphaned token fragment
// left at offset 0 of a truncated tail so split secret suffixes cannot survive.
func RedactLeadingPartialSecret(s string) string {
	if s == "" {
		return ""
	}
	// Preserve clean JSON key fragments such as `model":"gpt-5"` (quote followed by ':').
	if loc := reLeadingQuotedSuffix.FindStringSubmatchIndex(s); loc != nil {
		quoteEnd := loc[1]
		after := strings.TrimLeft(s[quoteEnd:], " \t")
		if len(after) == 0 || after[0] != ':' {
			quoteToken := s[loc[2]:loc[3]]
			return "[redacted]" + quoteToken + s[quoteEnd:]
		}
	}
	if loc := reLeadingLongToken.FindStringIndex(s); loc != nil {
		rest := s[loc[1]:]
		// Do not touch clean JSON keys (`token_usage":...`) or SSE headers (`event:...`).
		if !strings.HasPrefix(rest, ":") && !strings.HasPrefix(rest, `":`) && !strings.HasPrefix(rest, `\":`) {
			return "[redacted]" + rest
		}
	}
	return s
}

var priorityHeaderOrder = map[string]int{
	"x-request-id":           1,
	"request-id":             2,
	"x-client-request-id":    3,
	"x-goog-request-id":      4,
	"content-type":           5,
	"cf-ray":                 6,
	"retry-after":            7,
	"server":                 8,
	"date":                   9,
	"openai-processing-ms":   10,
	"openai-organization":    11,
	"anthropic-organization": 12,
}

// RedactHeaders serializes HTTP headers as a bounded (<=4KB) JSON object with
// sensitive auth/cookie/key/cf-access headers redacted and token patterns scrubbed.
func RedactHeaders(h http.Header) json.RawMessage {
	if len(h) == 0 {
		return nil
	}
	type headerKV struct {
		key      string
		val      string
		priority int
	}
	items := make([]headerKV, 0, len(h))
	for k, vals := range h {
		cleanKey := truncateUTF8(SanitizePGText(strings.TrimSpace(k)), 128)
		if cleanKey == "" {
			continue
		}
		lower := strings.ToLower(cleanKey)
		prio := 100
		if p, ok := priorityHeaderOrder[lower]; ok {
			prio = p
		} else if strings.HasPrefix(lower, "x-ratelimit-") || strings.HasPrefix(lower, "anthropic-ratelimit-") {
			prio = 20
		}
		var val string
		if isSensitiveHeaderName(lower) {
			val = "[redacted]"
		} else {
			joined := strings.Join(vals, ", ")
			val = truncateUTF8(ScrubSensitiveTokens(joined), MaxHeaderValueBytes)
		}
		items = append(items, headerKV{key: cleanKey, val: val, priority: prio})
	}
	if len(items) == 0 {
		return nil
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].priority != items[j].priority {
			return items[i].priority < items[j].priority
		}
		return strings.ToLower(items[i].key) < strings.ToLower(items[j].key)
	})

	var buf bytes.Buffer
	_ = buf.WriteByte('{')
	written := 0
	for _, item := range items {
		kJSON, err1 := json.Marshal(item.key)
		vJSON, err2 := json.Marshal(item.val)
		if err1 != nil || err2 != nil {
			continue
		}
		sepLen := 0
		if written > 0 {
			sepLen = 1
		}
		// Reserve 1 byte for closing '}'.
		if buf.Len()+sepLen+len(kJSON)+1+len(vJSON)+1 > MaxHeadersJSONBytes {
			continue
		}
		if written > 0 {
			_ = buf.WriteByte(',')
		}
		_, _ = buf.Write(kJSON)
		_ = buf.WriteByte(':')
		_, _ = buf.Write(vJSON)
		written++
	}
	_ = buf.WriteByte('}')
	if written == 0 {
		return nil
	}
	return json.RawMessage(buf.Bytes())
}

func isSensitiveHeaderName(lower string) bool {
	switch lower {
	case "authorization",
		"proxy-authorization",
		"proxy-authenticate",
		"www-authenticate",
		"set-cookie",
		"cookie",
		"x-api-key",
		"api-key",
		"x-goog-api-key",
		"x-api-token",
		"x-auth-token",
		"x-access-token",
		"x-session-token",
		"x-amz-security-token",
		"ocp-apim-subscription-key",
		"x-xai-token-auth",
		"x-authenticateresponse",
		"x-subscription-token":
		return true
	}
	if strings.HasPrefix(lower, "cf-access-") {
		return true
	}
	for _, needle := range []string{
		"secret", "password", "cookie", "credential",
		"api-key", "apikey", "subscription-key", "subscription-token",
		"api-token", "auth-token", "access-token", "session-token",
		"security-token", "token-auth", "authorization",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func cloneHeaderShallow(src http.Header) http.Header {
	if len(src) == 0 {
		return nil
	}
	dst := make(http.Header, len(src))
	for k, v := range src {
		if len(v) == 0 {
			continue
		}
		cp := make([]string, len(v))
		copy(cp, v)
		dst[k] = cp
	}
	return dst
}

func extractUpstreamRequestID(h http.Header) string {
	if len(h) == 0 {
		return ""
	}
	for _, key := range []string{"x-request-id", "request-id", "x-goog-request-id", "x-amzn-requestid"} {
		if v := strings.TrimSpace(h.Get(key)); v != "" {
			return v
		}
	}
	return ""
}

func classifyTransportError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) {
		return "context canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "context deadline exceeded"
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return "unexpected EOF"
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "upstream timeout"
	}
	return "upstream transport error"
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	// Walk back to a valid UTF-8 rune boundary.
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
