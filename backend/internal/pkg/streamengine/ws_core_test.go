package streamengine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	coderws "github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

type fakeWSClientSocket struct {
	mu           sync.Mutex
	readCh       chan struct{}
	closed       bool
	closeStatus  coderws.StatusCode
	closeReason  string
	closeNowCall int
	readPayload  []byte
	readErr      error
}

func newFakeWSClientSocket() *fakeWSClientSocket {
	return &fakeWSClientSocket{readCh: make(chan struct{})}
}

func (f *fakeWSClientSocket) Read(context.Context) (coderws.MessageType, []byte, error) {
	<-f.readCh
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readErr != nil {
		return 0, nil, f.readErr
	}
	return coderws.MessageText, f.readPayload, nil
}

func (f *fakeWSClientSocket) Write(context.Context, coderws.MessageType, []byte) error {
	return nil
}

func (f *fakeWSClientSocket) Close(status coderws.StatusCode, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closeStatus = status
	f.closeReason = reason
	if !f.closed {
		f.closed = true
		f.readErr = io.EOF
		close(f.readCh)
	}
	return nil
}

func (f *fakeWSClientSocket) CloseNow() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closeNowCall++
	if !f.closed {
		f.closed = true
		f.readErr = io.EOF
		close(f.readCh)
	}
	return nil
}

func (f *fakeWSClientSocket) SetReadLimit(int64) {}

type fakeWSRawWriter struct {
	rawCalled  bool
	jsonCalled bool
	lastRaw    []byte
}

func (f *fakeWSRawWriter) WriteJSON(context.Context, any) error {
	f.jsonCalled = true
	return nil
}

func (f *fakeWSRawWriter) WriteFrame(_ context.Context, _ coderws.MessageType, payload []byte) error {
	f.rawCalled = true
	f.lastRaw = append([]byte(nil), payload...)
	return nil
}

func TestWSOptionsAndCloseHelpers(t *testing.T) {
	hdr := http.Header{"Authorization": []string{"Bearer tok"}}
	dialOpts := NewWSDialOptions(hdr, nil, nil)
	require.Equal(t, coderws.CompressionNoContextTakeover, dialOpts.CompressionMode)
	hdr.Set("Authorization", "mutated")
	require.Equal(t, "Bearer tok", dialOpts.HTTPHeader.Get("Authorization"))

	acceptOpts := NewWSAcceptOptions()
	require.Equal(t, coderws.CompressionNoContextTakeover, acceptOpts.CompressionMode)

	longReason := "  " + strings.Repeat("r", 200) + "  "
	truncated := TruncateWSCloseReason(longReason)
	require.Len(t, truncated, MaxWSCloseReasonBytes)

	utf8Reason := strings.Repeat("a", 119) + "界"
	utf8Truncated := TruncateWSCloseReason(utf8Reason)
	require.True(t, utf8.ValidString(utf8Truncated))
	require.Equal(t, strings.Repeat("a", 119), utf8Truncated)

	sock := newFakeWSClientSocket()
	CloseWS(sock, coderws.StatusGoingAway, longReason)
	require.Equal(t, coderws.StatusGoingAway, sock.closeStatus)
	require.Len(t, sock.closeReason, MaxWSCloseReasonBytes)
	require.Equal(t, 1, sock.closeNowCall)
}

func TestWriteWSRawOrJSON(t *testing.T) {
	w := &fakeWSRawWriter{}
	require.NoError(t, WriteWSRawOrJSON(context.Background(), w, json.RawMessage(`{"type":"response.create"}`), nil))
	require.True(t, w.rawCalled)
	require.False(t, w.jsonCalled)
	require.Equal(t, `{"type":"response.create"}`, string(w.lastRaw))

	w2 := &fakeWSRawWriter{}
	require.NoError(t, WriteWSRawOrJSON(context.Background(), w2, map[string]string{"a": "b"}, nil))
	require.False(t, w2.rawCalled)
	require.True(t, w2.jsonCalled)

	customClosed := errors.New("custom closed")
	require.ErrorIs(t, WriteWSRawOrJSON(context.Background(), nil, "x", customClosed), customClosed)
}

func TestWSDisconnectAndCloseSummarization(t *testing.T) {
	require.False(t, IsWSDisconnectError(nil))
	require.True(t, IsWSDisconnectError(io.EOF))
	require.True(t, IsWSDisconnectError(net.ErrClosed))
	require.True(t, IsWSDisconnectError(context.Canceled))
	require.True(t, IsWSDisconnectError(coderws.CloseError{Code: coderws.StatusNormalClosure, Reason: "bye"}))
	require.True(t, IsWSDisconnectError(errors.New("connection reset by peer")))
	require.False(t, IsWSDisconnectError(errors.New("some upstream validation error")))

	status, reason := SummarizeWSCloseError(coderws.CloseError{Code: coderws.StatusGoingAway, Reason: "  redeploy  "})
	require.Equal(t, "1001(StatusGoingAway)", status)
	require.Equal(t, "redeploy", reason)

	status, reason = SummarizeWSCloseError(errors.New("plain error"))
	require.Equal(t, "-", status)
	require.Equal(t, "-", reason)

	require.Equal(t, "policy_violation", ClassifyWSReadFallbackReason(coderws.CloseError{Code: coderws.StatusPolicyViolation}))
	require.Equal(t, "message_too_big", ClassifyWSReadFallbackReason(coderws.CloseError{Code: coderws.StatusMessageTooBig}))
	require.Equal(t, "read_event", ClassifyWSReadFallbackReason(errors.New("other")))
}

func TestReadWSClientMessageTimeoutAndCancel(t *testing.T) {
	t.Run("deferred timeout fires after start signal", func(t *testing.T) {
		sock := newFakeWSClientSocket()
		startCh := make(chan struct{}, 1)
		active := atomic.Bool{}
		wrappedErr := errors.New("wrapped timeout close")

		go func() {
			time.Sleep(15 * time.Millisecond)
			active.Store(true)
			startCh <- struct{}{}
		}()

		_, _, err := ReadWSClientMessage(context.Background(), sock, WSClientReadOptions{
			Timeout:       20 * time.Millisecond,
			TimeoutStatus: coderws.StatusNormalClosure,
			TimeoutReason: "idle timeout",
			TimeoutStart:  startCh,
			TimeoutActive: func() bool { return active.Load() },
			WrapCloseError: func(status coderws.StatusCode, reason string, cause error) error {
				require.Equal(t, coderws.StatusNormalClosure, status)
				require.Equal(t, "idle timeout", reason)
				require.ErrorIs(t, cause, context.DeadlineExceeded)
				return wrappedErr
			},
		})
		require.ErrorIs(t, err, wrappedErr)
		require.Equal(t, coderws.StatusNormalClosure, sock.closeStatus)
	})

	t.Run("closed TimeoutStart channel arms timeout once without spinning", func(t *testing.T) {
		sock := newFakeWSClientSocket()
		startCh := make(chan struct{})
		active := atomic.Bool{}
		var activeChecks atomic.Int32

		go func() {
			time.Sleep(10 * time.Millisecond)
			active.Store(true)
			close(startCh)
		}()

		done := make(chan error, 1)
		go func() {
			_, _, err := ReadWSClientMessage(context.Background(), sock, WSClientReadOptions{
				Timeout:       20 * time.Millisecond,
				TimeoutStatus: coderws.StatusNormalClosure,
				TimeoutReason: "idle after closed start",
				TimeoutStart:  startCh,
				TimeoutActive: func() bool {
					activeChecks.Add(1)
					return active.Load()
				},
			})
			done <- err
		}()

		select {
		case err := <-done:
			require.ErrorIs(t, err, context.DeadlineExceeded)
		case <-time.After(2 * time.Second):
			t.Fatal("ReadWSClientMessage spun instead of firing timeout on closed TimeoutStart")
		}
		require.Equal(t, coderws.StatusNormalClosure, sock.closeStatus)
		require.LessOrEqual(t, activeChecks.Load(), int32(4), "closed TimeoutStart must not busy-spin")
	})

	t.Run("control cancel maps cause and joins reader", func(t *testing.T) {
		sock := newFakeWSClientSocket()
		leaseLost := errors.New("lease lost")
		ctx, cancel := context.WithCancelCause(context.Background())
		go func() {
			time.Sleep(15 * time.Millisecond)
			cancel(leaseLost)
		}()

		_, _, err := ReadWSClientMessage(ctx, sock, WSClientReadOptions{
			MapCancelClose: func(cause error) (coderws.StatusCode, string) {
				if errors.Is(cause, leaseLost) {
					return coderws.StatusTryAgainLater, "lease lost"
				}
				return coderws.StatusGoingAway, "canceled"
			},
			WrapCloseError: func(status coderws.StatusCode, reason string, cause error) error {
				require.Equal(t, coderws.StatusTryAgainLater, status)
				require.Equal(t, "lease lost", reason)
				return cause
			},
		})
		require.ErrorIs(t, err, leaseLost)
		require.Equal(t, coderws.StatusTryAgainLater, sock.closeStatus)
	})

	t.Run("payload hook transforms read message", func(t *testing.T) {
		sock := newFakeWSClientSocket()
		sock.readPayload = []byte("raw")
		close(sock.readCh)

		msgType, payload, err := ReadWSClientMessage(context.Background(), sock, WSClientReadOptions{
			OnPayload: func(p []byte) []byte { return append(p, []byte("-ok")...) },
		})
		require.NoError(t, err)
		require.Equal(t, coderws.MessageText, msgType)
		require.Equal(t, "raw-ok", string(payload))
	})
}

func TestWSTurnLifecycleAndIdleWatchdog(t *testing.T) {
	lc := NewWSTurnLifecycle(true)
	require.True(t, lc.HasInFlightTurn())
	require.False(t, lc.BeginTurn(nil))

	lc.BeginTerminalWrite()
	called := false
	lc.FinishTerminalWrite(true, func() { called = true })
	require.True(t, called)
	require.False(t, lc.HasInFlightTurn())

	require.True(t, lc.BeginTurn(nil))
	require.True(t, lc.HasInFlightTurn())
	lc.CancelTurn()
	require.False(t, lc.HasInFlightTurn())

	// Idle watchdog
	now := time.Now()
	var lastActivity atomic.Int64
	lastActivity.Store(now.Add(-5 * time.Second).UnixNano())
	fired := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go RunWSIdleWatchdog(ctx, func() time.Time { return now }, time.Second, &lastActivity, func() {
		fired <- struct{}{}
	})
	select {
	case <-fired:
	case <-time.After(2 * time.Second):
		t.Fatal("expected idle watchdog to fire")
	}
}

func TestCoderWSConnNilGuards(t *testing.T) {
	customErr := errors.New("ws closed")
	c := NewCoderWSConn(nil, customErr)
	require.False(t, c.SupportsIdlePingWithoutReader())
	require.True(t, c.RequiresReaderLoop())
	require.True(t, c.OnPingReceived(context.Background(), nil))
	require.Equal(t, int64(1), c.UpstreamPingCount())
	require.ErrorIs(t, c.WriteJSON(context.Background(), "x"), customErr)
	_, err := c.ReadMessage(context.Background())
	require.ErrorIs(t, err, customErr)
	_, _, err = c.ReadFrame(context.Background())
	require.ErrorIs(t, err, customErr)
	require.ErrorIs(t, c.WriteFrame(context.Background(), coderws.MessageText, nil), customErr)
	require.ErrorIs(t, c.Ping(context.Background()), customErr)
	require.NoError(t, c.Close())
	require.NoError(t, c.CloseNow())
}
