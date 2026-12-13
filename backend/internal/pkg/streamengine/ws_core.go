package streamengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	coderws "github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const (
	// DefaultWSCompressionMode enforces CompressionNoContextTakeover across
	// gateway WebSocket accept and dial paths to cap per-connection deflate memory.
	DefaultWSCompressionMode = coderws.CompressionNoContextTakeover

	// DefaultWSReadLimitBytes raises coder/websocket's 32 KiB default read limit
	// to 16 MiB so large Codex/Responses WS frames never trip message_too_big.
	DefaultWSReadLimitBytes int64 = 16 * 1024 * 1024

	// MaxWSCloseReasonBytes bounds RFC 6455 close reason payloads safely below
	// the 123-byte protocol limit.
	MaxWSCloseReasonBytes = 120
)

// ErrWSConnClosed is returned by CoderWSConn operations on a nil/closed conn.
var ErrWSConnClosed = errors.New("websocket connection is closed")

// WSFrameConn is the minimal bidirectional frame connection contract shared by
// WebSocket relay/passthrough/adapter tracks.
type WSFrameConn interface {
	ReadFrame(ctx context.Context) (coderws.MessageType, []byte, error)
	WriteFrame(ctx context.Context, msgType coderws.MessageType, payload []byte) error
	Close() error
}

// WSClientSocket is the downstream WebSocket capability set implemented by both
// *coderws.Conn and middleware/policy decorators.
type WSClientSocket interface {
	Read(context.Context) (coderws.MessageType, []byte, error)
	Write(context.Context, coderws.MessageType, []byte) error
	Close(coderws.StatusCode, string) error
	CloseNow() error
	SetReadLimit(int64)
}

// WSCloser abstracts close-handshake + forced-close WebSocket teardown.
type WSCloser interface {
	Close(coderws.StatusCode, string) error
	CloseNow() error
}

// WSRawFrameWriter is optionally implemented by WebSocket connections that can
// transmit pre-encoded JSON frames directly without re-marshaling.
type WSRawFrameWriter interface {
	WriteFrame(ctx context.Context, messageType coderws.MessageType, payload []byte) error
}

// WSJSONWriter abstracts JSON frame emission on a WebSocket connection.
type WSJSONWriter interface {
	WriteJSON(ctx context.Context, value any) error
}

// NewWSDialOptions builds coder/websocket DialOptions with cloned headers and
// DefaultWSCompressionMode (CompressionNoContextTakeover).
func NewWSDialOptions(
	headers http.Header,
	httpClient *http.Client,
	onPing func(context.Context, []byte) bool,
) *coderws.DialOptions {
	var cloned http.Header
	if headers != nil {
		cloned = headers.Clone()
	}
	return &coderws.DialOptions{
		HTTPHeader:      cloned,
		HTTPClient:      httpClient,
		CompressionMode: DefaultWSCompressionMode,
		OnPingReceived:  onPing,
	}
}

// NewWSAcceptOptions builds coder/websocket AcceptOptions enforcing
// DefaultWSCompressionMode (CompressionNoContextTakeover).
func NewWSAcceptOptions() *coderws.AcceptOptions {
	return &coderws.AcceptOptions{
		CompressionMode: DefaultWSCompressionMode,
	}
}

// TruncateWSCloseReason trims whitespace and bounds reason to MaxWSCloseReasonBytes
// on a valid UTF-8 rune boundary (RFC 6455 close reasons must be valid UTF-8).
func TruncateWSCloseReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if len(reason) <= MaxWSCloseReasonBytes {
		return reason
	}
	cut := MaxWSCloseReasonBytes
	for cut > 0 && !utf8.RuneStart(reason[cut]) {
		cut--
	}
	return reason[:cut]
}

// CloseWS performs an idempotent close handshake followed by CloseNow().
func CloseWS(conn WSCloser, status coderws.StatusCode, reason string) {
	if conn == nil {
		return
	}
	_ = conn.Close(status, TruncateWSCloseReason(reason))
	_ = conn.CloseNow()
}

// CloseWSNormal performs a normal closure handshake (1000) followed by CloseNow().
func CloseWSNormal(conn WSCloser) {
	if conn == nil {
		return
	}
	_ = conn.Close(coderws.StatusNormalClosure, "")
	_ = conn.CloseNow()
}

// WithOptionalTimeout derives a child context with timeout when timeout > 0,
// or returns a non-nil parent with a no-op cancel function otherwise.
func WithOptionalTimeout(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if timeout <= 0 {
		return parent, func() {}
	}
	return context.WithTimeout(parent, timeout)
}

// WriteFrameWithTimeout writes a WebSocket frame bound to parent and timeout.
func WriteFrameWithTimeout(
	parent context.Context,
	conn WSFrameConn,
	timeout time.Duration,
	msgType coderws.MessageType,
	payload []byte,
) error {
	if conn == nil {
		return ErrWSConnClosed
	}
	writeCtx, cancel := WithOptionalTimeout(parent, timeout)
	defer cancel()
	return conn.WriteFrame(writeCtx, msgType, payload)
}

// WriteFrameDetachedTimeout writes a WebSocket frame with an independent
// background timeout so outer control-context cancellation cannot abort an
// in-flight coder/websocket Write and drop a subsequent close frame.
func WriteFrameDetachedTimeout(
	conn WSFrameConn,
	timeout time.Duration,
	msgType coderws.MessageType,
	payload []byte,
) error {
	return WriteFrameWithTimeout(context.Background(), conn, timeout, msgType, payload)
}

// WriteWSRawOrJSON writes valid json.RawMessage directly as a text frame when
// conn implements WSRawFrameWriter, falling back to WriteJSON otherwise.
func WriteWSRawOrJSON(ctx context.Context, conn WSJSONWriter, value any, closedErr error) error {
	if conn == nil {
		if closedErr != nil {
			return closedErr
		}
		return ErrWSConnClosed
	}
	if raw, ok := value.(json.RawMessage); ok && len(raw) > 0 && json.Valid(raw) {
		if writer, supportsRaw := conn.(WSRawFrameWriter); supportsRaw {
			return writer.WriteFrame(ctx, coderws.MessageText, raw)
		}
	}
	return conn.WriteJSON(ctx, value)
}

// CoderWSConn wraps *coderws.Conn with unified nil-safe Read/Write/Ping/Close
// helpers, upstream ping counting, and coder/websocket reader-loop capability
// metadata.
type CoderWSConn struct {
	conn          *coderws.Conn
	closedErr     error
	upstreamPings atomic.Int64
}

// NewCoderWSConn wraps conn; closedErr overrides ErrWSConnClosed when non-nil.
func NewCoderWSConn(conn *coderws.Conn, closedErr error) *CoderWSConn {
	return &CoderWSConn{
		conn:      conn,
		closedErr: closedErr,
	}
}

// SetConn attaches the dialed *coderws.Conn after coderws.Dial succeeds.
func (c *CoderWSConn) SetConn(conn *coderws.Conn) {
	if c != nil {
		c.conn = conn
	}
}

// OnPingReceived returns a coderws.DialOptions.OnPingReceived callback that
// increments UpstreamPingCount and accepts the ping.
func (c *CoderWSConn) OnPingReceived(context.Context, []byte) bool {
	if c != nil {
		c.upstreamPings.Add(1)
	}
	return true
}

func (c *CoderWSConn) errClosed() error {
	if c != nil && c.closedErr != nil {
		return c.closedErr
	}
	return ErrWSConnClosed
}

// UpstreamPingCount reports how many upstream ping frames were observed.
func (c *CoderWSConn) UpstreamPingCount() int64 {
	if c == nil {
		return 0
	}
	return c.upstreamPings.Load()
}

// WriteJSON encodes value as JSON onto the underlying WebSocket connection.
func (c *CoderWSConn) WriteJSON(ctx context.Context, value any) error {
	if c == nil || c.conn == nil {
		return c.errClosed()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return wsjson.Write(ctx, c.conn, value)
}

// ReadMessage reads a text or binary message payload from the connection.
func (c *CoderWSConn) ReadMessage(ctx context.Context) ([]byte, error) {
	if c == nil || c.conn == nil {
		return nil, c.errClosed()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	msgType, payload, err := c.conn.Read(ctx)
	if err != nil {
		return nil, err
	}
	switch msgType {
	case coderws.MessageText, coderws.MessageBinary:
		return payload, nil
	default:
		return nil, c.errClosed()
	}
}

// ReadFrame reads a raw WebSocket frame and its message type.
func (c *CoderWSConn) ReadFrame(ctx context.Context) (coderws.MessageType, []byte, error) {
	if c == nil || c.conn == nil {
		return coderws.MessageText, nil, c.errClosed()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	msgType, payload, err := c.conn.Read(ctx)
	if err != nil {
		return coderws.MessageText, nil, err
	}
	return msgType, payload, nil
}

// WriteFrame writes a raw WebSocket frame with msgType and payload.
func (c *CoderWSConn) WriteFrame(ctx context.Context, msgType coderws.MessageType, payload []byte) error {
	if c == nil || c.conn == nil {
		return c.errClosed()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return c.conn.Write(ctx, msgType, payload)
}

// Ping sends a WebSocket ping control frame and awaits the pong.
func (c *CoderWSConn) Ping(ctx context.Context) error {
	if c == nil || c.conn == nil {
		return c.errClosed()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return c.conn.Ping(ctx)
}

// SupportsIdlePingWithoutReader reflects coder/websocket's contract: control
// frames are only drained by an active Read, so idle pings require a reader loop.
func (*CoderWSConn) SupportsIdlePingWithoutReader() bool {
	return false
}

// RequiresReaderLoop informs connection pools to maintain a resident reader
// loop for coder/websocket connections so idle upstream pings are answered.
func (*CoderWSConn) RequiresReaderLoop() bool {
	return true
}

// Close performs an idempotent normal close handshake followed by CloseNow().
func (c *CoderWSConn) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	CloseWSNormal(c.conn)
	return nil
}

// CloseNow immediately aborts the underlying WebSocket transport without
// waiting for a close handshake.
func (c *CoderWSConn) CloseNow() error {
	if c == nil || c.conn == nil {
		return nil
	}
	_ = c.conn.CloseNow()
	return nil
}

// IsWSDisconnectError reports whether err represents a client/peer WebSocket
// disconnect (clean close, EOF, closed connection, reset, or canceled context).
func IsWSDisconnectError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, context.Canceled) {
		return true
	}
	switch coderws.CloseStatus(err) {
	case coderws.StatusNormalClosure, coderws.StatusGoingAway, coderws.StatusNoStatusRcvd, coderws.StatusAbnormalClosure:
		return true
	}
	message := strings.ToLower(strings.TrimSpace(err.Error()))
	if message == "" {
		return false
	}
	return strings.Contains(message, "failed to read frame header: eof") ||
		strings.Contains(message, "unexpected eof") ||
		strings.Contains(message, "use of closed network connection") ||
		strings.Contains(message, "connection reset by peer") ||
		strings.Contains(message, "broken pipe") ||
		strings.Contains(message, "an existing connection was forcibly closed by the remote host") ||
		strings.Contains(message, "an established connection was aborted")
}

// SummarizeWSCloseError extracts formatted status ("1000(StatusNormalClosure)")
// and trimmed reason text for structured logs, returning ("-", "-") when err is
// not a WebSocket close error.
func SummarizeWSCloseError(err error) (status string, reason string) {
	if err == nil {
		return "-", "-"
	}
	statusCode := coderws.CloseStatus(err)
	if statusCode == -1 {
		return "-", "-"
	}
	closeStatus := fmt.Sprintf("%d(%s)", int(statusCode), statusCode.String())
	closeReason := "-"
	var closeErr coderws.CloseError
	if errors.As(err, &closeErr) {
		if reasonText := strings.TrimSpace(closeErr.Reason); reasonText != "" {
			closeReason = reasonText
		}
	}
	return closeStatus, closeReason
}

// ClassifyWSReadFallbackReason maps WebSocket read close status codes to
// stable fallback reason tags.
func ClassifyWSReadFallbackReason(err error) string {
	if err == nil {
		return "read_event"
	}
	switch coderws.CloseStatus(err) {
	case coderws.StatusPolicyViolation:
		return "policy_violation"
	case coderws.StatusMessageTooBig:
		return "message_too_big"
	default:
		return "read_event"
	}
}

// WSClientReadOptions configures ReadWSClientMessage.
type WSClientReadOptions struct {
	Timeout       time.Duration
	TimeoutStatus coderws.StatusCode
	TimeoutReason string
	TimeoutStart  <-chan struct{}
	TimeoutActive func() bool
	// OnPayload optionally inspects/transforms a successfully read payload
	// inside the reader goroutine before returning to the caller.
	OnPayload func(payload []byte) []byte
	// MapCancelClose maps a controlCtx cancellation cause to the WebSocket close
	// status and reason sent before joining the reader goroutine.
	MapCancelClose func(cause error) (coderws.StatusCode, string)
	// WrapCloseError constructs the error returned after close-and-join.
	WrapCloseError func(status coderws.StatusCode, reason string, cause error) error
}

// ReadWSClientMessage keeps one background Read alive on conn while control
// cancellation or idle timeouts send a clean WebSocket close frame, tear down
// the transport, and join the reader goroutine before returning.
func ReadWSClientMessage(
	controlCtx context.Context,
	conn WSClientSocket,
	opts WSClientReadOptions,
) (coderws.MessageType, []byte, error) {
	if conn == nil {
		return 0, nil, errors.New("websocket client connection is nil")
	}
	if controlCtx == nil {
		controlCtx = context.Background()
	}

	type readResult struct {
		messageType coderws.MessageType
		payload     []byte
		err         error
	}
	readDone := make(chan readResult, 1)
	go func() {
		messageType, payload, err := conn.Read(context.Background())
		if err == nil && opts.OnPayload != nil {
			payload = opts.OnPayload(payload)
		}
		readDone <- readResult{messageType: messageType, payload: payload, err: err}
	}()

	var timer *time.Timer
	var timeoutCh <-chan time.Time
	startTimeout := func() {
		if opts.Timeout <= 0 || (opts.TimeoutActive != nil && !opts.TimeoutActive()) {
			return
		}
		if timer == nil {
			timer = time.NewTimer(opts.Timeout)
		} else {
			StopAndDrainTimer(timer)
			timer.Reset(opts.Timeout)
		}
		timeoutCh = timer.C
	}
	if opts.TimeoutActive == nil || opts.TimeoutActive() {
		startTimeout()
	}
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

	closeAndJoin := func(status coderws.StatusCode, reason string, cause error) (coderws.MessageType, []byte, error) {
		_ = conn.Close(status, reason)
		_ = conn.CloseNow()
		<-readDone
		if opts.WrapCloseError != nil {
			return 0, nil, opts.WrapCloseError(status, reason, cause)
		}
		return 0, nil, cause
	}

	timeoutStartCh := opts.TimeoutStart
	for {
		select {
		case result := <-readDone:
			return result.messageType, result.payload, result.err
		case _, ok := <-timeoutStartCh:
			if !ok {
				timeoutStartCh = nil
			}
			startTimeout()
		case <-timeoutCh:
			return closeAndJoin(opts.TimeoutStatus, opts.TimeoutReason, context.DeadlineExceeded)
		case <-controlCtx.Done():
			cause := context.Cause(controlCtx)
			status := coderws.StatusGoingAway
			reason := "websocket request canceled"
			if opts.MapCancelClose != nil {
				status, reason = opts.MapCancelClose(cause)
			}
			return closeAndJoin(status, reason, cause)
		}
	}
}

// MinDuration returns the smaller positive duration among a and b (returning the
// other when either is <= 0).
func MinDuration(a, b time.Duration) time.Duration {
	if a <= 0 {
		return b
	}
	if b <= 0 {
		return a
	}
	if a < b {
		return a
	}
	return b
}

// RunWSIdleWatchdog periodically checks lastActivity (UnixNano) against
// idleTimeout and calls onTimeout once when the session becomes idle.
func RunWSIdleWatchdog(
	ctx context.Context,
	nowFn func() time.Time,
	idleTimeout time.Duration,
	lastActivity *atomic.Int64,
	onTimeout func(),
) {
	if idleTimeout <= 0 || lastActivity == nil {
		return
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	checkInterval := MinDuration(idleTimeout/4, 5*time.Second)
	if checkInterval < time.Second {
		checkInterval = time.Second
	}
	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			last := time.Unix(0, lastActivity.Load())
			if nowFn().Sub(last) < idleTimeout {
				continue
			}
			if onTimeout != nil {
				onTimeout()
			}
			return
		}
	}
}

// WSTurnLifecycle synchronizes single-in-flight WebSocket turn transitions with
// terminal frame writes so a new client turn cannot interleave while a terminal
// response is still being flushed to the client.
type WSTurnLifecycle struct {
	mu       sync.Mutex
	inFlight bool
}

// NewWSTurnLifecycle constructs a WSTurnLifecycle with initial inFlight state.
func NewWSTurnLifecycle(inFlight bool) *WSTurnLifecycle {
	return &WSTurnLifecycle{inFlight: inFlight}
}

// BeginTurn attempts to transition from idle to in-flight, running onAccepted
// under lock when admitted. Returns false if a turn is already in flight.
func (l *WSTurnLifecycle) BeginTurn(onAccepted func()) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.inFlight {
		return false
	}
	l.inFlight = true
	if onAccepted != nil {
		onAccepted()
	}
	return true
}

// CancelTurn reverts an in-flight turn (e.g. if upstream frame write fails).
func (l *WSTurnLifecycle) CancelTurn() {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.inFlight = false
	l.mu.Unlock()
}

// HasInFlightTurn reports whether a turn is currently in progress.
func (l *WSTurnLifecycle) HasInFlightTurn() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.inFlight
}

// BeginTerminalWrite acquires the turn mutex before writing a terminal frame.
func (l *WSTurnLifecycle) BeginTerminalWrite() {
	if l != nil {
		l.mu.Lock()
	}
}

// FinishTerminalWrite clears inFlight (and runs onSucceeded) when the terminal
// write succeeded, then releases the turn mutex.
func (l *WSTurnLifecycle) FinishTerminalWrite(succeeded bool, onSucceeded func()) {
	if l == nil {
		return
	}
	if succeeded {
		if onSucceeded != nil {
			onSucceeded()
		}
		l.inFlight = false
	}
	l.mu.Unlock()
}
