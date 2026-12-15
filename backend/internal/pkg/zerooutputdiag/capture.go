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

	"github.com/tidwall/gjson"
)

const (
	MaxBodyHeadBytes          = 12 * 1024
	MaxBodyTailBytes          = 4 * 1024
	MaxBodySnippetBytes       = MaxBodyHeadBytes + MaxBodyTailBytes // 16 KiB
	MaxHeadersJSONBytes       = 4 * 1024
	MaxHeaderValueBytes       = 512
	MaxErrorSummaryBytes      = 512
	MaxSSEEventTypeBytes      = 128
	MaxSSELineScanBytes       = 128 * 1024
	MaxRawUsageJSONBytes      = 2 * 1024
	MaxStopReasonBytes        = 64
	MaxVendorFingerprintBytes = 32
	maxTrackedAcceptedEvents  = 16

	// UpstreamProgress 3-tier classification:
	//   - none: pre-header, HTTP >=400, SSE comments, or relay-only keepalive events
	//   - accepted: real upstream model lifecycle/reasoning-start frames without visible output
	//   - delivered: non-whitespace visible text/thinking/reasoning/tool-call payload bytes
	UpstreamProgressNone      = "none"
	UpstreamProgressAccepted  = "accepted"
	UpstreamProgressDelivered = "delivered"

	// VendorFingerprint canonical values detected from upstream response headers.
	VendorFingerprintNewAPI            = "new-api"
	VendorFingerprintSub2API           = "sub2api"
	VendorFingerprintOpenAIOfficial    = "openai-official"
	VendorFingerprintAnthropicOfficial = "anthropic-official"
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
)

type captureCtxKey struct{}
type snapshotCtxKey struct{}
type relayKeepaliveCtxKey struct{}

// Snapshot is an immutable, redacted, bounded upstream response capture ready
// to be carried across async usage workers without pinning request buffers.
type Snapshot struct {
	AccountID             int64
	RequestWritten        bool
	UpstreamStatus        int
	UpstreamRequestID     string
	UpstreamHeaders       json.RawMessage
	UpstreamBody          string
	BodyBytesTotal        int64
	BodyTruncated         bool
	SSEEventCount         int
	LastSSEEventType      string
	SawTerminalEvent      bool
	ResponseBytes         int64
	DownstreamBytes       int64
	BodyEOF               bool
	ErrorSummary          string
	UpstreamProgress      string
	DeliveredContentBytes int64
	StopReason            string
	HasRawUsage           bool
	RawUsageJSON          json.RawMessage
	VendorFingerprint     string
	AcceptedEventTypes    []string
	FailoverAttempts      int
}

// EffectiveUpstreamProgress evaluates the 3-tier upstream progress on s while
// honoring optional per-account custom relay_keepalive_events. It works for
// both live Capture.Snapshot() outputs and manually constructed test snapshots.
func (s *Snapshot) EffectiveUpstreamProgress(customKeepaliveEvents []string) string {
	if s == nil {
		return UpstreamProgressNone
	}
	if s.UpstreamStatus >= 400 {
		return UpstreamProgressNone
	}
	if s.DeliveredContentBytes > 0 || s.UpstreamProgress == UpstreamProgressDelivered {
		return UpstreamProgressDelivered
	}
	if s.UpstreamProgress == UpstreamProgressNone {
		return UpstreamProgressNone
	}
	customSet := buildRelayKeepaliveSet(customKeepaliveEvents)
	if s.UpstreamProgress == UpstreamProgressAccepted {
		if len(customSet) > 0 && len(s.AcceptedEventTypes) > 0 {
			allMasked := true
			for _, ev := range s.AcceptedEventTypes {
				if !isEventMaskedByCustomKeepalives(ev, customSet) {
					allMasked = false
					break
				}
			}
			if allMasked {
				return UpstreamProgressNone
			}
		}
		return UpstreamProgressAccepted
	}
	// Fallback for legacy/hand-built Snapshot literals that left UpstreamProgress empty.
	if s.UpstreamStatus <= 0 {
		return UpstreamProgressNone
	}
	if s.SawTerminalEvent {
		if s.LastSSEEventType != "" && isEventMaskedByCustomKeepalives(strings.ToLower(strings.TrimSpace(s.LastSSEEventType)), customSet) {
			return UpstreamProgressNone
		}
		return UpstreamProgressAccepted
	}
	if ev := strings.ToLower(strings.TrimSpace(s.LastSSEEventType)); ev != "" {
		if isKnownAcceptedEventName(ev) && !isEventMaskedByCustomKeepalives(ev, customSet) {
			return UpstreamProgressAccepted
		}
	}
	return UpstreamProgressNone
}

// WithRelayKeepaliveEvents attaches per-account custom relay keepalive SSE
// event names to ctx so StartAttempt suppresses them during progress tracking.
func WithRelayKeepaliveEvents(ctx context.Context, events []string) context.Context {
	if ctx == nil || len(events) == 0 {
		return ctx
	}
	normalized := normalizeRelayKeepaliveSlice(events)
	if len(normalized) == 0 {
		return ctx
	}
	return context.WithValue(ctx, relayKeepaliveCtxKey{}, normalized)
}

// RelayKeepaliveEventsFrom returns any custom relay keepalive SSE event names
// attached to ctx.
func RelayKeepaliveEventsFrom(ctx context.Context) []string {
	if ctx == nil {
		return nil
	}
	events, _ := ctx.Value(relayKeepaliveCtxKey{}).([]string)
	return events
}

// Capture holds the latest upstream attempt observation for one HTTP request.
type Capture struct {
	mu                  sync.Mutex
	discarded           bool
	attemptCount        int
	relayKeepaliveEvent []string
	latest              *Attempt
}

// SetRelayKeepaliveEvents configures per-account custom relay keepalive SSE
// event names on the capture handle (and its active attempt, if any).
func (c *Capture) SetRelayKeepaliveEvents(events []string) {
	if c == nil {
		return
	}
	normalized := normalizeRelayKeepaliveSlice(events)
	c.mu.Lock()
	c.relayKeepaliveEvent = normalized
	latest := c.latest
	c.mu.Unlock()
	if latest != nil {
		latest.SetRelayKeepaliveEvents(normalized)
	}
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

// Discard releases any buffered upstream response bytes on the request capture
// and marks the capture discarded so subsequent Snapshot calls return nil.
func Discard(ctx context.Context) {
	if c := CaptureFrom(ctx); c != nil {
		c.Discard()
	}
}

// DiscardBuffers releases large buffered upstream payload slices (body head/tail,
// raw headers, SSE line scratch, raw usage JSON) on the request capture while
// preserving lightweight scalar metadata (AccountID, UpstreamStatus,
// FailoverAttempts, StopReason, UpstreamProgress, HasRawUsage,
// UpstreamRequestID, VendorFingerprint) so normal output_tokens > 0 traffic
// still records usage_logs diagnostic columns without retaining body buffers.
func DiscardBuffers(ctx context.Context) {
	if c := CaptureFrom(ctx); c != nil {
		c.DiscardBuffers()
	}
}

// SetAttemptAccountID records the upstream account ID on the active capture attempt.
func SetAttemptAccountID(ctx context.Context, accountID int64) {
	if c := CaptureFrom(ctx); c != nil {
		c.SetAttemptAccountID(accountID)
	}
}

// ResetNonHTTPAttempt resets the active capture attempt when a request switches
// to a non-HTTP transport (such as OpenAI WebSocket V2) after an earlier HTTP
// attempt. Stale HTTP status/headers/body/request-ID are cleared while cumulative
// failoverAttempts are preserved.
func ResetNonHTTPAttempt(ctx context.Context, accountID int64) {
	if c := CaptureFrom(ctx); c != nil {
		c.ResetNonHTTPAttempt(accountID)
	}
}

// MarkNonHTTPRequestWritten records that a non-HTTP (e.g. WebSocket) request
// frame was written to the upstream transport for the active capture in ctx.
func MarkNonHTTPRequestWritten(ctx context.Context) {
	if c := CaptureFrom(ctx); c != nil {
		c.MarkNonHTTPRequestWritten()
	}
}

// ObserveNonHTTPFrame records upstream progress for a non-HTTP (e.g. WebSocket)
// frame using the 3-tier progress rules (none / accepted / delivered).
func ObserveNonHTTPFrame(ctx context.Context, eventType string, hasDeliveredContent bool) {
	if c := CaptureFrom(ctx); c != nil {
		c.ObserveNonHTTPFrame(eventType, hasDeliveredContent)
	}
}

// ObserveNonHTTPPayload records upstream progress and metadata for a raw
// non-HTTP JSON event payload (e.g. WebSocket frame), reusing the SSE parser's
// sequenced-keepalive and delivered-content classification rules.
func ObserveNonHTTPPayload(ctx context.Context, eventType string, payload []byte) {
	if c := CaptureFrom(ctx); c != nil {
		c.ObserveNonHTTPPayload(eventType, payload)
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

// DiscardBuffers releases large buffered slices on the active attempt while
// keeping discarded=false and preserving lightweight scalar diagnostics.
func (c *Capture) DiscardBuffers() {
	if c == nil {
		return
	}
	c.mu.Lock()
	latest := c.latest
	c.mu.Unlock()
	if latest != nil {
		latest.discardBuffers()
	}
}

// SetAttemptAccountID tags the current latest attempt with accountID.
func (c *Capture) SetAttemptAccountID(accountID int64) {
	if c == nil || accountID <= 0 {
		return
	}
	c.mu.Lock()
	latest := c.latest
	c.mu.Unlock()
	if latest != nil {
		latest.SetAccountID(accountID)
	}
}

// ResetNonHTTPAttempt replaces any prior attempt with a fresh non-HTTP attempt
// tagged with accountID, clearing stale HTTP status/headers/body/request-ID
// while advancing attemptCount so failoverAttempts stays accurate.
func (c *Capture) ResetNonHTTPAttempt(accountID int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.discarded {
		c.mu.Unlock()
		return
	}
	c.attemptCount++
	if c.latest != nil {
		c.latest.clearBuffers()
	}
	c.latest = &Attempt{
		accountID:         accountID,
		nonHTTP:           true,
		upstreamProgress:  UpstreamProgressNone,
		relayKeepaliveSet: buildRelayKeepaliveSet(c.relayKeepaliveEvent),
	}
	c.mu.Unlock()
}

// HasHTTPAttempt reports whether this capture currently holds an active HTTP
// attempt created via StartAttempt (as opposed to no attempt or a non-HTTP WS attempt).
func (c *Capture) HasHTTPAttempt() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	has := !c.discarded && c.latest != nil && !c.latest.nonHTTP
	c.mu.Unlock()
	return has
}

func (c *Capture) ensureNonHTTPAttemptLocked() *Attempt {
	if c.discarded {
		return nil
	}
	if c.latest == nil {
		if c.attemptCount == 0 {
			c.attemptCount = 1
		}
		c.latest = &Attempt{
			nonHTTP:           true,
			upstreamProgress:  UpstreamProgressNone,
			relayKeepaliveSet: buildRelayKeepaliveSet(c.relayKeepaliveEvent),
		}
	}
	return c.latest
}

// MarkNonHTTPRequestWritten marks the active non-HTTP attempt as having written
// its upstream request frame. Safe for concurrent calls and nil receivers.
func (c *Capture) MarkNonHTTPRequestWritten() {
	if c == nil {
		return
	}
	c.mu.Lock()
	a := c.ensureNonHTTPAttemptLocked()
	c.mu.Unlock()
	if a == nil {
		return
	}
	a.mu.Lock()
	a.requestWritten = true
	a.mu.Unlock()
}

// ObserveNonHTTPFrame advances 3-tier progress (none / accepted / delivered)
// for a non-HTTP upstream frame while keeping relay-only keepalives at "none".
// Pass eventType="keepalive#seq" for sequenced keepalives carrying a
// sequence_number, or use ObserveNonHTTPPayload when raw JSON bytes are available.
func (c *Capture) ObserveNonHTTPFrame(eventType string, hasDeliveredContent bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	a := c.ensureNonHTTPAttemptLocked()
	c.mu.Unlock()
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.requestWritten = true
	a.sseEventCount++
	ev := strings.ToLower(strings.TrimSpace(eventType))
	if ev != "" {
		if interned, known := internSSEEventTypeBytes([]byte(ev)); known {
			a.lastSSEEventType = interned
		} else {
			a.lastSSEEventType = truncateUTF8(SanitizePGText(ev), MaxSSEEventTypeBytes)
		}
		if IsTerminalSSEEventType(ev) {
			a.sawTerminalEvent = true
		}
	}
	if a.upstreamStatus >= 400 {
		return
	}
	if ev != "" {
		if isEventMaskedByCustomKeepalives(ev, a.relayKeepaliveSet) {
			return
		}
		switch ev {
		case "codex.client.keepalive", "response.relay_ready", "ping", "keepalive", "error":
			return
		}
	}
	if hasDeliveredContent {
		a.addDeliveredLocked(1)
		return
	}
	if isKnownAcceptedEventName(ev) || isNonHTTPAcceptedEventName(ev) {
		a.markAcceptedLocked(ev)
	}
}

// ObserveNonHTTPPayload observes a raw non-HTTP (e.g. WebSocket) JSON event
// payload using the exact same 3-tier progress, sequenced-keepalive,
// delivered-content byte, usage, and stop-reason rules as HTTP SSE streams.
func (c *Capture) ObserveNonHTTPPayload(eventType string, payload []byte) {
	if c == nil {
		return
	}
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		c.ObserveNonHTTPFrame(eventType, false)
		return
	}
	c.mu.Lock()
	a := c.ensureNonHTTPAttemptLocked()
	c.mu.Unlock()
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.requestWritten = true
	a.sseEventCount++
	ev := strings.TrimSpace(eventType)
	eventLowerKnown := false
	if ev != "" {
		if interned, known := internSSEEventTypeBytes([]byte(ev)); known {
			ev = interned
			eventLowerKnown = true
		} else {
			ev = truncateUTF8(SanitizePGText(ev), MaxSSEEventTypeBytes)
		}
	} else if typ, known := extractShallowJSONTypeInterned(trimmed); typ != "" {
		if known {
			ev = typ
			eventLowerKnown = true
		} else {
			ev = truncateUTF8(SanitizePGText(typ), MaxSSEEventTypeBytes)
		}
	}
	if ev != "" {
		a.lastSSEEventType = ev
		if IsTerminalSSEEventType(ev) {
			a.sawTerminalEvent = true
		}
	}
	a.analyzeSSEPayloadLocked(ev, eventLowerKnown, trimmed)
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

	accountID         int64
	nonHTTP           bool
	requestWritten    bool
	upstreamStatus    int
	upstreamRequestID string
	vendorFingerprint string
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

	// Incremental SSE line parser state. Lines completely inside one Read chunk
	// are scanned directly from the chunk slice with zero copy/alloc; only
	// cross-chunk lines spill into lineScratch (capped at MaxSSELineScanBytes).
	lineScratch       []byte
	lineOverflow      bool
	lineStartedJSON   bool
	lineInString      bool
	lineEscaped       bool
	pendingEventType  string
	pendingEventKnown bool
	sseEventCount     int
	lastSSEEventType  string
	sawTerminalEvent  bool

	// 3-tier progress & semantic metadata extracted incrementally before truncation.
	relayKeepaliveSet     map[string]struct{}
	upstreamProgress      string
	acceptedEventTypes    []string
	deliveredContentBytes int64
	stopReason            string
	hasRawUsage           bool
	rawUsageJSON          []byte
	rawUsagePending       []byte
	rawUsageResolved      bool
}

// SetAccountID records the upstream account ID associated with this attempt.
func (a *Attempt) SetAccountID(accountID int64) {
	if a == nil || accountID <= 0 {
		return
	}
	a.mu.Lock()
	a.accountID = accountID
	a.mu.Unlock()
}

// SetRelayKeepaliveEvents updates per-account custom relay keepalive SSE event
// names on this attempt.
func (a *Attempt) SetRelayKeepaliveEvents(events []string) {
	if a == nil {
		return
	}
	set := buildRelayKeepaliveSet(events)
	a.mu.Lock()
	a.relayKeepaliveSet = set
	a.mu.Unlock()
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
	a := &Attempt{
		upstreamProgress: UpstreamProgressNone,
	}
	ctxKeepalives := RelayKeepaliveEventsFrom(req.Context())
	c.mu.Lock()
	if c.discarded {
		c.mu.Unlock()
		return req, nil
	}
	c.attemptCount++
	if len(ctxKeepalives) > 0 {
		a.relayKeepaliveSet = buildRelayKeepaliveSet(ctxKeepalives)
	} else if len(c.relayKeepaliveEvent) > 0 {
		a.relayKeepaliveSet = buildRelayKeepaliveSet(c.relayKeepaliveEvent)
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
		a.vendorFingerprint = DetectVendorFingerprint(resp.Header)
		if resp.StatusCode >= 400 {
			a.upstreamProgress = UpstreamProgressNone
			a.deliveredContentBytes = 0
			a.acceptedEventTypes = nil
		}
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
	a.lineScratch = nil
	a.lineStartedJSON = false
	a.lineInString = false
	a.lineEscaped = false
	a.rawUsageJSON = nil
	a.rawUsagePending = nil
	a.rawUsageResolved = false
	a.acceptedEventTypes = nil
	a.mu.Unlock()
}

func (a *Attempt) discardBuffers() {
	if a == nil {
		return
	}
	a.mu.Lock()
	// Flush any trailing SSE line and extract non-stream JSON metadata before
	// dropping buffers so StopReason, HasRawUsage, UpstreamProgress, and
	// SawTerminalEvent remain available for Snapshot().
	a.flushLineLocked()
	a.analyzeNonStreamJSONLocked()
	if !a.sawTerminalEvent && a.bodyContainsTerminalSignalLocked() {
		a.sawTerminalEvent = true
	}
	if len(a.rawUsageJSON) > 0 || a.pendingRawUsageValidLocked() {
		a.hasRawUsage = true
	}
	a.head = nil
	a.tail = nil
	a.headers = nil
	a.lineScratch = nil
	a.lineStartedJSON = false
	a.lineInString = false
	a.lineEscaped = false
	a.rawUsageJSON = nil
	a.rawUsagePending = nil
	a.rawUsageResolved = false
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
		toCopy := rem
		if len(toCopy) > space {
			toCopy = rem[:space]
		}
		if needed := len(a.head) + len(toCopy); needed > cap(a.head) {
			newCap := cap(a.head) * 2
			if newCap < needed {
				newCap = needed
			}
			if newCap > MaxBodyHeadBytes {
				newCap = MaxBodyHeadBytes
			}
			grown := make([]byte, len(a.head), newCap)
			copy(grown, a.head)
			a.head = grown
		}
		a.head = append(a.head, toCopy...)
		if len(rem) <= space {
			return
		}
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
		if len(a.lineScratch) == 0 && !a.lineOverflow && nl >= 0 {
			// Zero-copy fast path: entire line resides in chunk[:nl].
			a.processSSELineLocked(chunk[:nl])
			chunk = chunk[nl+1:]
			continue
		}
		var part []byte
		if nl < 0 {
			part = chunk
			chunk = nil
		} else {
			part = chunk[:nl]
			chunk = chunk[nl+1:]
		}
		if !a.lineOverflow && len(part) > 0 {
			a.appendCompactedSSELineLocked(part)
		}
		if nl >= 0 {
			a.flushLineLocked()
		}
	}
}

func (a *Attempt) flushLineLocked() {
	if len(a.lineScratch) == 0 {
		a.lineOverflow = false
		a.lineStartedJSON = false
		a.lineInString = false
		a.lineEscaped = false
		return
	}
	line := a.lineScratch
	a.lineScratch = a.lineScratch[:0]
	a.lineOverflow = false
	a.lineStartedJSON = false
	a.lineInString = false
	a.lineEscaped = false
	a.processSSELineLocked(line)
}

// appendCompactedSSELineLocked appends part into lineScratch while compacting
// unquoted JSON whitespace so padded multi-chunk SSE lines stay compact and
// flow through the exact full processSSELineLocked event/path/escape parser.
func (a *Attempt) appendCompactedSSELineLocked(part []byte) {
	for _, b := range part {
		if len(a.lineScratch) >= MaxSSELineScanBytes {
			a.lineOverflow = true
			return
		}
		if !a.lineStartedJSON {
			if b == '{' || b == '[' {
				a.lineStartedJSON = true
			}
			a.lineScratch = append(a.lineScratch, b)
			continue
		}
		if a.lineInString {
			a.lineScratch = append(a.lineScratch, b)
			if a.lineEscaped {
				a.lineEscaped = false
			} else if b == '\\' {
				a.lineEscaped = true
			} else if b == '"' {
				a.lineInString = false
			}
			continue
		}
		if b == ' ' || b == '\t' || b == '\r' {
			continue
		}
		if b == '"' {
			a.lineInString = true
		}
		a.lineScratch = append(a.lineScratch, b)
	}
}

func (a *Attempt) processSSELineLocked(line []byte) {
	if len(line) > 0 && line[len(line)-1] == '\r' {
		line = line[:len(line)-1]
	}
	if len(line) == 0 {
		return
	}
	// SSE comment lines (e.g. ":", ": PING", ": keepalive") are relay/proxy
	// heartbeats and must leave UpstreamProgress at "none".
	if line[0] == ':' {
		return
	}

	if bytes.HasPrefix(line, []byte("event:")) {
		rawEv := bytes.TrimSpace(line[len("event:"):])
		if len(rawEv) > 0 {
			if interned, known := internSSEEventTypeBytes(rawEv); known {
				a.pendingEventType = interned
				a.pendingEventKnown = true
				a.lastSSEEventType = interned
				if IsTerminalSSEEventType(interned) {
					a.sawTerminalEvent = true
				}
				return
			}
			ev := truncateUTF8(SanitizePGText(string(rawEv)), MaxSSEEventTypeBytes)
			a.pendingEventType = ev
			a.pendingEventKnown = false
			a.lastSSEEventType = ev
			if IsTerminalSSEEventType(ev) {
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
			a.pendingEventKnown = false
			a.sawTerminalEvent = true
			return
		}

		eventType := a.pendingEventType
		eventLowerKnown := a.pendingEventKnown
		a.pendingEventType = ""
		a.pendingEventKnown = false
		if eventType != "" {
			a.lastSSEEventType = eventType
			if IsTerminalSSEEventType(eventType) {
				a.sawTerminalEvent = true
			}
		} else if typ, known := extractShallowJSONTypeInterned(payload); typ != "" {
			if known {
				eventType = typ
				eventLowerKnown = true
			} else {
				eventType = truncateUTF8(SanitizePGText(typ), MaxSSEEventTypeBytes)
			}
			a.lastSSEEventType = eventType
			if IsTerminalSSEEventType(eventType) {
				a.sawTerminalEvent = true
			}
		}

		a.analyzeSSEPayloadLocked(eventType, eventLowerKnown, payload)
	}
}

func (a *Attempt) analyzeSSEPayloadLocked(eventType string, eventLowerKnown bool, payload []byte) {
	eventLower := eventType
	if !eventLowerKnown && eventType != "" {
		eventLower = strings.ToLower(strings.TrimSpace(eventType))
	}

	isJSONObject := len(payload) >= 2 && payload[0] == '{'

	// Single-pass OpenAI Chat Completions fast path: extract choices delta bytes,
	// finish_reason, and refusal in one scan without regex or redundant gjson calls.
	var chatScan chatChoicesScanResult
	chatScanned := false
	if isJSONObject && eventLower == "" && bytes.Contains(payload, []byte(`"choices"`)) {
		if res, ok := extractChatChoicesFast(payload); ok {
			chatScan = res
			chatScanned = true
			if res.anyFinishReason {
				a.sawTerminalEvent = true
			}
			if res.firstFinishReason != "" {
				a.stopReason = res.firstFinishReason
			}
		}
	}

	// Regex-free check for non-null finish_reason / finishReason across non-chat or
	// fallback frames (handles arbitrary whitespace around ':').
	hasNonNullFR := false
	if chatScanned {
		hasNonNullFR = chatScan.anyFinishReason
		if !hasNonNullFR && bytes.Contains(payload, keyFinishReasonCamel) {
			hasNonNullFR = scanNonNullQuotedKeyValue(payload, keyFinishReasonCamel)
			if hasNonNullFR {
				a.sawTerminalEvent = true
			}
		}
	} else {
		hasNonNullFR = scanNonNullFinishReason(payload)
		if hasNonNullFR {
			a.sawTerminalEvent = true
		}
	}

	// Always extract usage and stop_reason from valid JSON payloads when present.
	if isJSONObject {
		a.extractUsageFromJSONLocked(payload)
		if chatScanned {
			if chatScan.firstRefusal && a.stopReason == "" {
				a.stopReason = "refusal"
			}
			if bytes.Contains(payload, []byte(`"stop_reason"`)) ||
				bytes.Contains(payload, keyFinishReasonCamel) ||
				bytes.Contains(payload, []byte(`"incomplete"`)) {
				a.extractStopReasonFromSSELocked(eventLower, payload, hasNonNullFR)
			}
		} else {
			a.extractStopReasonFromSSELocked(eventLower, payload, hasNonNullFR)
		}
	}

	// HTTP >= 400 responses never advance progress beyond "none".
	if a.upstreamStatus >= 400 {
		return
	}

	// Relay-only synthetic keepalive events keep UpstreamProgress at "none".
	if eventLower != "" {
		if _, custom := a.relayKeepaliveSet[eventLower]; custom {
			return
		}
		switch eventLower {
		case "codex.client.keepalive", "response.relay_ready", "ping":
			return
		case "keepalive":
			// Real upstream keepalive carries "sequence_number" (e.g. Responses relay);
			// synthetic keepalive without "sequence_number" stays "none".
			if isJSONObject && bytes.Contains(payload, []byte(`"sequence_number"`)) && gjson.GetBytes(payload, "sequence_number").Exists() {
				a.markAcceptedLocked("keepalive#seq")
			}
			return
		}
	}

	if !isJSONObject {
		if isKnownAcceptedEventName(eventLower) {
			a.markAcceptedLocked(eventLower)
		}
		return
	}

	// OpenAI Responses API SSE events.
	switch eventLower {
	case "response.output_text.delta",
		"response.reasoning_text.delta",
		"response.reasoning_summary_text.delta",
		"response.function_call_arguments.delta",
		"response.refusal.delta",
		"response.custom_tool_call_input.delta",
		"response.mcp_call_arguments.delta",
		"response.code_interpreter_call_code.delta",
		"response.audio.delta":
		if n, ok := extractResponsesDeltaBytesFast(payload); ok {
			if n > 0 {
				a.addDeliveredLocked(n)
				return
			}
		} else if bytes.Contains(payload, []byte(`"delta"`)) || bytes.Contains(payload, []byte(`\u`)) {
			if delta := gjson.GetBytes(payload, "delta"); delta.Type == gjson.String {
				if n := deliveredTextBytes(delta.String()); n > 0 {
					a.addDeliveredLocked(n)
					return
				}
			}
		}
		// Whitespace-only delta (e.g. " " in response.reasoning_summary_text.delta) is accepted, not delivered.
		a.markAcceptedLocked(eventLower)
		return

	case "response.output_text.done",
		"response.reasoning_text.done",
		"response.reasoning_summary_text.done":
		a.markAcceptedLocked(eventLower)
		if a.deliveredContentBytes == 0 && bytes.Contains(payload, []byte(`"text"`)) {
			if n := deliveredTextBytes(gjson.GetBytes(payload, "text").String()); n > 0 {
				a.addDeliveredLocked(n)
			}
		}
		return

	case "response.function_call_arguments.done",
		"response.custom_tool_call_input.done",
		"response.mcp_call_arguments.done":
		a.markAcceptedLocked(eventLower)
		if a.deliveredContentBytes == 0 && bytes.Contains(payload, []byte(`"arguments"`)) {
			if n := deliveredTextBytes(gjson.GetBytes(payload, "arguments").String()); n > 0 {
				a.addDeliveredLocked(n)
			}
		}
		return

	case "response.created",
		"response.in_progress",
		"response.queued",
		"response.output_item.added",
		"response.content_part.added",
		"response.reasoning_summary_part.added",
		"response.audio.done",
		"response.content_part.done",
		"response.reasoning_summary_part.done":
		a.markAcceptedLocked(eventLower)
		return

	case "response.output_item.done":
		a.markAcceptedLocked(eventLower)
		if a.deliveredContentBytes == 0 && bytes.Contains(payload, []byte(`"item"`)) {
			if n := deliveredBytesFromResponsesItem(gjson.GetBytes(payload, "item")); n > 0 {
				a.addDeliveredLocked(n)
			}
		}
		return

	case "response.completed", "response.done", "response.incomplete", "response.failed", "response.cancelled", "response.canceled":
		a.markAcceptedLocked(eventLower)
		if a.deliveredContentBytes == 0 && bytes.Contains(payload, []byte(`"output"`)) {
			if n := deliveredBytesFromResponsesOutput(gjson.GetBytes(payload, "response.output")); n > 0 {
				a.addDeliveredLocked(n)
			}
		}
		return

	// Anthropic Messages SSE events.
	case "content_block_delta":
		if added, ok := extractAnthropicContentBlockDeltaFast(payload); ok {
			if added > 0 {
				a.addDeliveredLocked(added)
				return
			}
		} else if bytes.Contains(payload, []byte(`"delta"`)) || bytes.Contains(payload, []byte(`\u`)) {
			var added int64
			if t := gjson.GetBytes(payload, "delta.text"); t.Type == gjson.String {
				added += deliveredTextBytes(t.String())
			}
			if th := gjson.GetBytes(payload, "delta.thinking"); th.Type == gjson.String {
				added += deliveredTextBytes(th.String())
			}
			if pj := gjson.GetBytes(payload, "delta.partial_json"); pj.Type == gjson.String {
				added += deliveredTextBytes(pj.String())
			}
			if added > 0 {
				a.addDeliveredLocked(added)
				return
			}
		}
		a.markAcceptedLocked("content_block_delta")
		return

	case "message_start", "content_block_start", "content_block_stop", "message_delta", "message_stop":
		a.markAcceptedLocked(eventLower)
		if eventLower == "content_block_start" && bytes.Contains(payload, []byte(`"content_block"`)) {
			if added := deliveredBytesFromAnthropicBlock(gjson.GetBytes(payload, "content_block")); added > 0 {
				a.addDeliveredLocked(added)
			}
		}
		return
	}

	// OpenAI Chat Completions SSE chunks ("choices":[...]).
	if chatScanned {
		if chatScan.delivered > 0 {
			a.addDeliveredLocked(chatScan.delivered)
			return
		}
		if chatScan.hasChoice {
			a.markAcceptedLocked("chat.chunk")
			return
		}
	} else if bytes.Contains(payload, []byte(`"choices"`)) {
		choices := gjson.GetBytes(payload, "choices")
		if choices.IsArray() {
			var added int64
			hasChoice := false
			choices.ForEach(func(_, ch gjson.Result) bool {
				hasChoice = true
				added += deliveredBytesFromChatChoice(ch)
				return true
			})
			if added > 0 {
				a.addDeliveredLocked(added)
				return
			}
			if hasChoice {
				a.markAcceptedLocked("chat.chunk")
				return
			}
		}
	}

	// Gemini SSE chunks ("candidates":[...] or "response":{"candidates":[...]}).
	if bytes.Contains(payload, []byte(`"candidates"`)) || bytes.Contains(payload, []byte(`"usageMetadata"`)) || bytes.Contains(payload, keyBlockReason) {
		if IsGeminiPresetFillerPayload(payload) {
			a.markAcceptedLocked("gemini.preset_filler")
			return
		}
		cands := gjson.GetBytes(payload, "candidates")
		if !cands.Exists() {
			cands = gjson.GetBytes(payload, "response.candidates")
		}
		if cands.IsArray() {
			var added int64
			cands.ForEach(func(_, cand gjson.Result) bool {
				added += deliveredBytesFromGeminiCandidate(cand)
				return true
			})
			if added > 0 {
				a.addDeliveredLocked(added)
				return
			}
			a.markAcceptedLocked("gemini.shell_chunk")
			return
		}
		if gjson.GetBytes(payload, "usageMetadata").Exists() ||
			gjson.GetBytes(payload, "response.usageMetadata").Exists() ||
			gjson.GetBytes(payload, "promptFeedback").Exists() ||
			gjson.GetBytes(payload, "response.promptFeedback").Exists() {
			a.markAcceptedLocked("gemini.shell_chunk")
			return
		}
	}
}

func (a *Attempt) markAcceptedLocked(eventKey string) {
	if a.upstreamStatus >= 400 {
		return
	}
	if a.upstreamProgress == "" || a.upstreamProgress == UpstreamProgressNone {
		a.upstreamProgress = UpstreamProgressAccepted
	}
	if eventKey == "" || len(a.acceptedEventTypes) >= maxTrackedAcceptedEvents {
		return
	}
	for _, existing := range a.acceptedEventTypes {
		if existing == eventKey {
			return
		}
	}
	a.acceptedEventTypes = append(a.acceptedEventTypes, eventKey)
}

func (a *Attempt) addDeliveredLocked(n int64) {
	if a.upstreamStatus >= 400 || n <= 0 {
		return
	}
	a.deliveredContentBytes += n
	a.upstreamProgress = UpstreamProgressDelivered
}

var (
	keyUsagePrefix = []byte(`"usage`)
	keyUsage       = []byte(`"usage"`)
	keyOrigin      = []byte(`"origin"`)
	keyBlockReason = []byte(`"blockReason"`)
)

// IsGeminiPresetFillerPayload reports whether payload is a synthetic
// relay-injected Gemini preset filler frame (top-level or wrapped
// "origin":"preset"). Such frames are relayed downstream untouched, but must
// not count as delivered model output or first-token latency.
func IsGeminiPresetFillerPayload(payload []byte) bool {
	if len(payload) < 2 || !bytes.Contains(payload, keyOrigin) {
		return false
	}
	if res := gjson.GetBytes(payload, "origin"); res.Type == gjson.String && strings.EqualFold(strings.TrimSpace(res.String()), "preset") {
		return true
	}
	if res := gjson.GetBytes(payload, "response.origin"); res.Type == gjson.String && strings.EqualFold(strings.TrimSpace(res.String()), "preset") {
		return true
	}
	return false
}

func (a *Attempt) recordRawUsageCandidateLocked(raw []byte) {
	if len(raw) <= 2 || raw[0] != '{' {
		return
	}
	// Only defer scrubbing/compaction for bounded <= MaxRawUsageJSONBytes-128 clean
	// JSON candidates guaranteed to remain valid when materialized. Larger or
	// non-clean candidates scrub/compact immediately and only overwrite previous
	// usage when compactAndScrubUsageJSON produces a non-empty result, so an
	// oversized later frame (>2KB) never clobbers an earlier valid pending usage.
	if len(raw) <= MaxRawUsageJSONBytes-128 && bytes.IndexByte(raw, 0) < 0 && utf8.Valid(raw) && json.Valid(raw) {
		a.rawUsagePending = append(a.rawUsagePending[:0], raw...)
		a.rawUsageResolved = false
		return
	}
	if cleaned := compactAndScrubUsageJSON(string(raw)); len(cleaned) > 0 {
		a.rawUsageJSON = cleaned
		a.rawUsagePending = a.rawUsagePending[:0]
		a.rawUsageResolved = true
		a.hasRawUsage = true
	}
}

func (a *Attempt) materializeRawUsageLocked() []byte {
	if !a.rawUsageResolved && len(a.rawUsagePending) > 0 {
		if cleaned := compactAndScrubUsageJSON(string(a.rawUsagePending)); len(cleaned) > 0 {
			a.rawUsageJSON = cleaned
			a.hasRawUsage = true
		}
		a.rawUsagePending = nil
		a.rawUsageResolved = true
	}
	return a.rawUsageJSON
}

// pendingRawUsageValidLocked reports whether the deferred raw usage candidate
// would produce a non-empty scrubbed/compacted JSON object without running
// regexes on normal output_tokens > 0 requests that discard buffers.
func (a *Attempt) pendingRawUsageValidLocked() bool {
	if len(a.rawUsagePending) == 0 {
		return false
	}
	// Margin of 128 bytes covers any expansion from secret redaction (`[redacted]`).
	if len(a.rawUsagePending) <= MaxRawUsageJSONBytes-128 {
		return true
	}
	return len(a.materializeRawUsageLocked()) > 0
}

// RawUsageJSON returns the lazily compacted and redacted raw usage JSON bytes,
// caching the materialized result on the attempt under lock.
func (a *Attempt) RawUsageJSON() json.RawMessage {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	raw := a.materializeRawUsageLocked()
	if len(raw) == 0 {
		return nil
	}
	out := make(json.RawMessage, len(raw))
	copy(out, raw)
	return out
}

func (a *Attempt) extractUsageFromJSONLocked(payload []byte) {
	idx := bytes.Index(payload, keyUsagePrefix)
	if idx < 0 {
		return
	}
	// Fast-skip `"usage":null` (present on every OpenAI Chat Completions SSE
	// chunk when stream_options.include_usage=true) without running 5x gjson.
	if bytes.HasPrefix(payload[idx:], keyUsage) {
		afterKey := idx + len(keyUsage)
		pos := skipJSONSpace(payload, afterKey)
		if pos < len(payload) && payload[pos] == ':' {
			pos = skipJSONSpace(payload, pos+1)
			if pos+4 <= len(payload) &&
				payload[pos] == 'n' && payload[pos+1] == 'u' && payload[pos+2] == 'l' && payload[pos+3] == 'l' &&
				!bytes.Contains(payload[pos+4:], keyUsagePrefix) {
				return
			}
		}
	}
	if raw, ok := extractUsageObjectFast(payload); ok {
		if len(raw) > 2 {
			a.recordRawUsageCandidateLocked(raw)
		}
		return
	}
	for _, path := range []string{"response.usage", "message.usage", "usage", "usageMetadata", "response.usageMetadata"} {
		res := gjson.GetBytes(payload, path)
		if res.Exists() && res.IsObject() && len(res.Raw) > 2 {
			a.recordRawUsageCandidateLocked([]byte(res.Raw))
			return
		}
	}
}

func (a *Attempt) extractStopReasonFromSSELocked(eventLower string, payload []byte, hasNonNullFinishReason bool) {
	if bytes.Contains(payload, []byte(`"stop_reason"`)) {
		for _, path := range []string{"delta.stop_reason", "stop_reason", "message.stop_reason"} {
			if res := gjson.GetBytes(payload, path); res.Type == gjson.String {
				if sr := strings.TrimSpace(res.String()); sr != "" {
					a.stopReason = sr
					return
				}
			}
		}
	}
	if hasNonNullFinishReason && bytes.Contains(payload, keyFinishReasonSnake) {
		if res := gjson.GetBytes(payload, "choices.0.finish_reason"); res.Type == gjson.String {
			if sr := strings.TrimSpace(res.String()); sr != "" {
				a.stopReason = sr
				return
			}
		}
	}
	if hasNonNullFinishReason && bytes.Contains(payload, keyFinishReasonCamel) {
		for _, path := range []string{"candidates.0.finishReason", "response.candidates.0.finishReason"} {
			if res := gjson.GetBytes(payload, path); res.Type == gjson.String {
				if sr := strings.TrimSpace(res.String()); sr != "" {
					a.stopReason = sr
					return
				}
			}
		}
	}
	if bytes.Contains(payload, keyBlockReason) {
		for _, path := range []string{"promptFeedback.blockReason", "response.promptFeedback.blockReason"} {
			if res := gjson.GetBytes(payload, path); res.Type == gjson.String {
				sr := strings.TrimSpace(res.String())
				if sr != "" && !strings.EqualFold(sr, "BLOCKED_REASON_UNSPECIFIED") && !strings.EqualFold(sr, "BLOCK_REASON_UNSPECIFIED") {
					a.stopReason = sr
					a.sawTerminalEvent = true
					return
				}
			}
		}
	}
	if eventLower == "response.incomplete" || bytes.Contains(payload, []byte(`"incomplete"`)) {
		isIncomplete := eventLower == "response.incomplete" ||
			strings.EqualFold(gjson.GetBytes(payload, "response.status").String(), "incomplete") ||
			strings.EqualFold(gjson.GetBytes(payload, "status").String(), "incomplete")
		if isIncomplete {
			reason := strings.TrimSpace(gjson.GetBytes(payload, "response.incomplete_details.reason").String())
			if reason == "" {
				reason = strings.TrimSpace(gjson.GetBytes(payload, "incomplete_details.reason").String())
			}
			switch strings.ToLower(reason) {
			case "content_filter", "refusal", "sensitive", "pause_turn":
				a.stopReason = strings.ToLower(reason)
			default:
				a.stopReason = "response.incomplete"
			}
			return
		}
	}
	if eventLower == "response.refusal.delta" && a.stopReason == "" {
		a.stopReason = "refusal"
		return
	}
	if a.stopReason == "" && bytes.Contains(payload, []byte(`"refusal"`)) {
		if res := gjson.GetBytes(payload, "choices.0.delta.refusal"); res.Type == gjson.String && strings.TrimSpace(res.String()) != "" {
			a.stopReason = "refusal"
		}
	}
}

func (a *Attempt) analyzeNonStreamJSONLocked() {
	if a.sseEventCount > 0 || a.upstreamStatus <= 0 || len(a.head) == 0 {
		return
	}
	var payload []byte
	if !a.bodyTruncated {
		payload = bytes.TrimSpace(a.head)
	} else {
		tailBytes := a.linearTailLocked()
		omitted := a.bodyBytesTotal - int64(len(a.head)) - int64(len(tailBytes))
		if omitted <= 0 {
			joined := make([]byte, 0, len(a.head)+len(tailBytes))
			joined = append(joined, a.head...)
			joined = append(joined, tailBytes...)
			payload = bytes.TrimSpace(joined)
		} else {
			payload = bytes.TrimSpace(a.head)
		}
	}
	if len(payload) < 2 || payload[0] != '{' {
		return
	}

	// Extract usage & stop_reason even on truncated/error JSON when visible.
	a.extractUsageFromJSONLocked(payload)
	if len(a.rawUsageJSON) == 0 && !a.pendingRawUsageValidLocked() && a.bodyTruncated {
		if tailBytes := a.linearTailLocked(); len(tailBytes) > 0 {
			a.extractUsageFromTailSnippetLocked(tailBytes)
		}
	}
	a.extractStopReasonFromSSELocked("", payload, scanNonNullFinishReason(payload))

	if a.upstreamStatus >= 400 {
		return
	}

	// Check non-stream JSON delivered content across Anthropic, OpenAI Chat,
	// OpenAI Responses, and Gemini formats.
	var delivered int64
	if content := gjson.GetBytes(payload, "content"); content.IsArray() {
		content.ForEach(func(_, blk gjson.Result) bool {
			delivered += deliveredBytesFromAnthropicBlock(blk)
			return true
		})
	}
	if choices := gjson.GetBytes(payload, "choices"); choices.IsArray() {
		choices.ForEach(func(_, ch gjson.Result) bool {
			delivered += deliveredBytesFromChatChoice(ch)
			return true
		})
	}
	if output := gjson.GetBytes(payload, "output"); output.IsArray() {
		delivered += deliveredBytesFromResponsesOutput(output)
	}
	if !IsGeminiPresetFillerPayload(payload) {
		cands := gjson.GetBytes(payload, "candidates")
		if !cands.Exists() {
			cands = gjson.GetBytes(payload, "response.candidates")
		}
		if cands.IsArray() {
			cands.ForEach(func(_, cand gjson.Result) bool {
				delivered += deliveredBytesFromGeminiCandidate(cand)
				return true
			})
		}
	}

	if delivered > 0 {
		a.addDeliveredLocked(delivered)
		return
	}
	// Non-stream 2xx JSON response shell without content/thinking/tool payload.
	if gjson.GetBytes(payload, "id").Exists() ||
		gjson.GetBytes(payload, "model").Exists() ||
		gjson.GetBytes(payload, "choices").Exists() ||
		gjson.GetBytes(payload, "content").Exists() ||
		gjson.GetBytes(payload, "output").Exists() ||
		gjson.GetBytes(payload, "candidates").Exists() ||
		gjson.GetBytes(payload, "response.candidates").Exists() ||
		gjson.GetBytes(payload, "promptFeedback").Exists() ||
		gjson.GetBytes(payload, "response.promptFeedback").Exists() ||
		gjson.GetBytes(payload, "usage").Exists() ||
		gjson.GetBytes(payload, "usageMetadata").Exists() {
		a.markAcceptedLocked("json.response")
	}
}

func (a *Attempt) extractUsageFromTailSnippetLocked(tail []byte) {
	idx := bytes.LastIndex(tail, []byte(`"usage"`))
	if idx < 0 {
		idx = bytes.LastIndex(tail, []byte(`"usageMetadata"`))
	}
	if idx < 0 {
		return
	}
	rest := tail[idx:]
	colon := bytes.IndexByte(rest, ':')
	if colon < 0 {
		return
	}
	rest = bytes.TrimLeft(rest[colon+1:], " \t\r\n")
	if len(rest) == 0 || rest[0] != '{' {
		return
	}
	depth := 0
	inStr := false
	escaped := false
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if inStr {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				a.recordRawUsageCandidateLocked(rest[:i+1])
				return
			}
		}
	}
}

// extractShallowJSONTypeInterned extracts a top-level "type":"..." field from
// an SSE JSON prefix without allocating when the event type is a known static literal.
func extractShallowJSONTypeInterned(b []byte) (string, bool) {
	idx := bytes.Index(b, []byte(`"type"`))
	if idx < 0 {
		return "", false
	}
	rest := b[idx+len(`"type"`):]
	rest = bytes.TrimLeft(rest, " \t")
	if len(rest) == 0 || rest[0] != ':' {
		return "", false
	}
	rest = bytes.TrimLeft(rest[1:], " \t")
	if len(rest) == 0 || rest[0] != '"' {
		return "", false
	}
	rest = rest[1:]
	end := bytes.IndexByte(rest, '"')
	if end <= 0 || end > MaxSSEEventTypeBytes {
		return "", false
	}
	if interned, known := internSSEEventTypeBytes(rest[:end]); known {
		return interned, true
	}
	return string(rest[:end]), false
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
	attemptCount := c.attemptCount
	c.mu.Unlock()

	failoverAttempts := 0
	if attemptCount > 1 {
		failoverAttempts = attemptCount - 1
	}

	if a == nil {
		return &Snapshot{
			RequestWritten:   requestWrittenFallback,
			DownstreamBytes:  downstreamBytes,
			UpstreamProgress: UpstreamProgressNone,
			FailoverAttempts: failoverAttempts,
		}
	}

	a.mu.Lock()
	a.flushLineLocked()
	a.analyzeNonStreamJSONLocked()
	accountID := a.accountID
	requestWritten := a.requestWritten || requestWrittenFallback || a.upstreamStatus > 0
	upstreamStatus := a.upstreamStatus
	upstreamReqID := a.upstreamRequestID
	vendorFingerprint := a.vendorFingerprint
	headers := a.headers
	bodyBytesTotal := a.bodyBytesTotal
	sseEventCount := a.sseEventCount
	lastSSEEventType := a.lastSSEEventType
	sawTerminal := a.sawTerminalEvent || IsTerminalSSEEventType(lastSSEEventType) || a.bodyContainsTerminalSignalLocked()
	responseBytes := a.responseBytes
	bodyEOF := a.bodyEOF
	errorSummary := a.errorSummary
	upstreamProgress := a.upstreamProgress
	if (!a.nonHTTP && upstreamStatus <= 0) || upstreamStatus >= 400 || upstreamProgress == "" {
		upstreamProgress = UpstreamProgressNone
	}
	deliveredContentBytes := a.deliveredContentBytes
	if (!a.nonHTTP && upstreamStatus <= 0) || upstreamStatus >= 400 {
		deliveredContentBytes = 0
	} else if deliveredContentBytes > 0 {
		upstreamProgress = UpstreamProgressDelivered
	}
	stopReason := a.stopReason
	rawUsage := a.materializeRawUsageLocked()
	hasRawUsage := a.hasRawUsage || len(rawUsage) > 0
	var rawUsageCopy json.RawMessage
	if len(rawUsage) > 0 {
		rawUsageCopy = make(json.RawMessage, len(rawUsage))
		copy(rawUsageCopy, rawUsage)
	}
	var acceptedCopy []string
	if len(a.acceptedEventTypes) > 0 {
		acceptedCopy = make([]string, len(a.acceptedEventTypes))
		copy(acceptedCopy, a.acceptedEventTypes)
	}
	scrubbedBody, bodyTruncated := a.assembleScrubbedBodyLocked()
	a.mu.Unlock()

	return &Snapshot{
		AccountID:             accountID,
		RequestWritten:        requestWritten,
		UpstreamStatus:        upstreamStatus,
		UpstreamRequestID:     truncateUTF8(ScrubSensitiveTokens(upstreamReqID), 128),
		UpstreamHeaders:       RedactHeaders(headers),
		UpstreamBody:          scrubbedBody,
		BodyBytesTotal:        bodyBytesTotal,
		BodyTruncated:         bodyTruncated,
		SSEEventCount:         sseEventCount,
		LastSSEEventType:      truncateUTF8(SanitizePGText(lastSSEEventType), MaxSSEEventTypeBytes),
		SawTerminalEvent:      sawTerminal,
		ResponseBytes:         responseBytes,
		DownstreamBytes:       downstreamBytes,
		BodyEOF:               bodyEOF,
		ErrorSummary:          truncateUTF8(ScrubSensitiveTokens(errorSummary), MaxErrorSummaryBytes),
		UpstreamProgress:      upstreamProgress,
		DeliveredContentBytes: deliveredContentBytes,
		StopReason:            truncateUTF8(SanitizePGText(strings.TrimSpace(stopReason)), MaxStopReasonBytes),
		HasRawUsage:           hasRawUsage,
		RawUsageJSON:          rawUsageCopy,
		VendorFingerprint:     truncateUTF8(SanitizePGText(strings.TrimSpace(vendorFingerprint)), MaxVendorFingerprintBytes),
		AcceptedEventTypes:    acceptedCopy,
		FailoverAttempts:      failoverAttempts,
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
	if len(tailBytes) > 0 && scanNonNullFinishReason(tailBytes) {
		return true
	}
	if len(a.head) > 0 && scanNonNullFinishReason(a.head) {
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
	"x-new-api-version":      5,
	"x-oneapi-request-id":    6,
	"content-type":           7,
	"cf-ray":                 8,
	"retry-after":            9,
	"server":                 10,
	"date":                   11,
	"openai-processing-ms":   12,
	"openai-organization":    13,
	"anthropic-version":      14,
	"anthropic-organization": 15,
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

// DetectVendorFingerprint identifies the upstream gateway/vendor family from
// response headers. Relay fingerprints are checked before official headers
// because relays occasionally forward upstream official headers.
func DetectVendorFingerprint(h http.Header) string {
	if len(h) == 0 {
		return ""
	}
	has := func(key string) bool {
		return strings.TrimSpace(h.Get(key)) != ""
	}
	if has("X-New-Api-Version") || has("X-Oneapi-Request-Id") {
		return VendorFingerprintNewAPI
	}
	if has("X-Client-Request-Id") && has("X-Request-Id") {
		return VendorFingerprintSub2API
	}
	if has("Openai-Organization") || has("Openai-Processing-Ms") {
		return VendorFingerprintOpenAIOfficial
	}
	if has("Anthropic-Version") || has("Request-Id") || has("Anthropic-Organization") {
		return VendorFingerprintAnthropicOfficial
	}
	return ""
}

func deliveredTextBytes(s string) int64 {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return 0
	}
	return int64(len(trimmed))
}

func deliveredBytesFromAnthropicBlock(blk gjson.Result) int64 {
	if !blk.IsObject() {
		return 0
	}
	var total int64
	if t := blk.Get("text"); t.Type == gjson.String {
		total += deliveredTextBytes(t.String())
	}
	if th := blk.Get("thinking"); th.Type == gjson.String {
		total += deliveredTextBytes(th.String())
	}
	typ := strings.ToLower(strings.TrimSpace(blk.Get("type").String()))
	if typ == "tool_use" || typ == "server_tool_use" {
		if name := blk.Get("name"); name.Type == gjson.String {
			total += deliveredTextBytes(name.String())
		}
		if inp := blk.Get("input"); inp.Exists() {
			raw := strings.TrimSpace(inp.Raw)
			if raw != "" && raw != "{}" && raw != "null" {
				total += int64(len(raw))
			}
		}
	}
	return total
}

func deliveredBytesFromChatChoice(ch gjson.Result) int64 {
	if !ch.IsObject() {
		return 0
	}
	var total int64
	for _, container := range []string{"delta", "message"} {
		obj := ch.Get(container)
		if !obj.IsObject() {
			continue
		}
		for _, field := range []string{"content", "reasoning_content", "reasoning", "refusal"} {
			if v := obj.Get(field); v.Type == gjson.String {
				total += deliveredTextBytes(v.String())
			}
		}
		if toolCalls := obj.Get("tool_calls"); toolCalls.IsArray() {
			toolCalls.ForEach(func(_, tc gjson.Result) bool {
				if args := tc.Get("function.arguments"); args.Type == gjson.String {
					total += deliveredTextBytes(args.String())
				}
				if name := tc.Get("function.name"); name.Type == gjson.String && total == 0 {
					// In non-stream messages or tool_calls chunks that only carry a tool name
					// without streaming arguments yet, treat explicit non-empty message tool calls
					// as delivered; delta-only role/header without arguments counts if args present.
					if container == "message" {
						total += deliveredTextBytes(name.String())
					}
				}
				return true
			})
		}
	}
	return total
}

func deliveredBytesFromResponsesOutput(output gjson.Result) int64 {
	if !output.IsArray() {
		return 0
	}
	var total int64
	output.ForEach(func(_, item gjson.Result) bool {
		total += deliveredBytesFromResponsesItem(item)
		return true
	})
	return total
}

func deliveredBytesFromResponsesItem(item gjson.Result) int64 {
	if !item.IsObject() {
		return 0
	}
	var total int64
	if content := item.Get("content"); content.IsArray() {
		content.ForEach(func(_, part gjson.Result) bool {
			if t := part.Get("text"); t.Type == gjson.String {
				total += deliveredTextBytes(t.String())
			}
			if r := part.Get("refusal"); r.Type == gjson.String {
				total += deliveredTextBytes(r.String())
			}
			return true
		})
	}
	if summary := item.Get("summary"); summary.IsArray() {
		summary.ForEach(func(_, part gjson.Result) bool {
			if t := part.Get("text"); t.Type == gjson.String {
				total += deliveredTextBytes(t.String())
			}
			return true
		})
	}
	if args := item.Get("arguments"); args.Type == gjson.String {
		total += deliveredTextBytes(args.String())
	}
	if inp := item.Get("input"); inp.Type == gjson.String {
		total += deliveredTextBytes(inp.String())
	}
	return total
}

func deliveredBytesFromGeminiCandidate(cand gjson.Result) int64 {
	if !cand.IsObject() {
		return 0
	}
	parts := cand.Get("content.parts")
	if !parts.IsArray() {
		return 0
	}
	var total int64
	parts.ForEach(func(_, part gjson.Result) bool {
		if t := part.Get("text"); t.Type == gjson.String {
			total += deliveredTextBytes(t.String())
		}
		if fc := part.Get("functionCall"); fc.IsObject() {
			if name := fc.Get("name"); name.Type == gjson.String {
				total += deliveredTextBytes(name.String())
			}
			if args := fc.Get("args"); args.Exists() {
				raw := strings.TrimSpace(args.Raw)
				if raw != "" && raw != "{}" && raw != "null" {
					total += int64(len(raw))
				}
			}
		}
		return true
	})
	return total
}

func compactAndScrubUsageJSON(raw string) []byte {
	scrubbed := ScrubSensitiveTokens(strings.TrimSpace(raw))
	if scrubbed == "" || !json.Valid([]byte(scrubbed)) {
		return nil
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, []byte(scrubbed)); err != nil {
		return nil
	}
	if buf.Len() == 0 || buf.Len() > MaxRawUsageJSONBytes {
		return nil
	}
	return append([]byte(nil), buf.Bytes()...)
}

func normalizeRelayKeepaliveSlice(events []string) []string {
	if len(events) == 0 {
		return nil
	}
	out := make([]string, 0, len(events))
	seen := make(map[string]struct{}, len(events))
	for _, ev := range events {
		norm := strings.ToLower(strings.TrimSpace(ev))
		if norm == "" {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out
}

func buildRelayKeepaliveSet(events []string) map[string]struct{} {
	if len(events) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(events))
	for _, ev := range events {
		if norm := strings.ToLower(strings.TrimSpace(ev)); norm != "" {
			set[norm] = struct{}{}
		}
	}
	if len(set) == 0 {
		return nil
	}
	return set
}

func isEventMaskedByCustomKeepalives(eventKey string, customSet map[string]struct{}) bool {
	if len(customSet) == 0 || eventKey == "" {
		return false
	}
	if _, ok := customSet[eventKey]; ok {
		return true
	}
	// Allow configuring "keepalive" to mask sequenced keepalive if an operator explicitly overrides it.
	if eventKey == "keepalive#seq" {
		_, ok := customSet["keepalive"]
		return ok
	}
	return false
}

func isKnownAcceptedEventName(eventLower string) bool {
	switch eventLower {
	case "response.created",
		"response.in_progress",
		"response.queued",
		"response.output_item.added",
		"response.content_part.added",
		"response.reasoning_summary_part.added",
		"response.reasoning_summary_text.delta",
		"response.reasoning_text.delta",
		"response.output_text.delta",
		"response.function_call_arguments.delta",
		"response.refusal.delta",
		"response.audio.done",
		"response.audio.delta",
		"response.completed",
		"response.done",
		"response.incomplete",
		"response.failed",
		"response.cancelled",
		"response.canceled",
		"message_start",
		"content_block_start",
		"content_block_delta",
		"content_block_stop",
		"message_delta",
		"message_stop",
		"keepalive#seq",
		"chat.chunk",
		"gemini.shell_chunk",
		"json.response":
		return true
	default:
		return false
	}
}

func isNonHTTPAcceptedEventName(eventLower string) bool {
	switch eventLower {
	case "response.output_item.done",
		"response.content_part.done",
		"response.reasoning_summary_part.done",
		"response.output_text.done",
		"response.reasoning_text.done",
		"response.reasoning_summary_text.done",
		"response.function_call_arguments.done",
		"response.custom_tool_call_input.done",
		"response.mcp_call_arguments.done",
		"response.custom_tool_call_input.delta",
		"response.mcp_call_arguments.delta",
		"response.code_interpreter_call_code.delta":
		return true
	default:
		return false
	}
}
