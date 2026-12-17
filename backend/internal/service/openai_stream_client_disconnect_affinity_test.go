//go:build unit

package service

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// closeErrorUpstreamBody serves a fixed SSE payload, then blocks until Close is
// called and returns closeErr from the blocked read. It models a passthrough
// upstream whose body read fails only because the gateway closed it when the
// downstream client canceled.
type closeErrorUpstreamBody struct {
	mu       sync.Mutex
	data     []byte
	closeErr error
	closed   bool
	closedCh chan struct{}
	blocked  chan struct{}
	once     sync.Once
}

func newCloseErrorUpstreamBody(frames string, closeErr error) *closeErrorUpstreamBody {
	return &closeErrorUpstreamBody{
		data:     []byte(frames),
		closeErr: closeErr,
		closedCh: make(chan struct{}),
		blocked:  make(chan struct{}),
	}
}

func (b *closeErrorUpstreamBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	if len(b.data) > 0 {
		n := copy(p, b.data)
		b.data = b.data[n:]
		b.mu.Unlock()
		return n, nil
	}
	b.mu.Unlock()
	b.once.Do(func() { close(b.blocked) })
	<-b.closedCh
	return 0, b.closeErr
}

func (b *closeErrorUpstreamBody) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.closed {
		b.closed = true
		close(b.closedCh)
	}
	return nil
}

type stuckReadUpstreamBody struct {
	frames  string
	readErr error
	done    chan struct{}
}

func newStuckReadUpstreamBody(frames string, readErr error) *stuckReadUpstreamBody {
	return &stuckReadUpstreamBody{frames: frames, readErr: readErr, done: make(chan struct{})}
}

func (b *stuckReadUpstreamBody) Read(p []byte) (int, error) {
	if len(b.frames) > 0 {
		n := copy(p, b.frames)
		b.frames = b.frames[n:]
		return n, nil
	}
	if b.readErr != nil {
		err := b.readErr
		b.readErr = nil
		select {
		case <-b.done:
		default:
			close(b.done)
		}
		return 0, err
	}
	return 0, io.EOF
}

func (b *stuckReadUpstreamBody) Close() error { return nil }

const passthroughDisconnectFrames = incompleteStreamCreatedFrame + incompleteStreamDeltaOneFrame

type passthroughDisconnectTestOutcome struct {
	result *openaiStreamingResultPassthrough
	err    error
}

func newClientDisconnectProbeTracker(groupID int64, model string) (*RouteGroupHealthTracker, uint64) {
	tracker := NewRouteGroupHealthTracker()
	now := time.Unix(1_700_000_000, 0)
	tracker.now = func() time.Time { return now }
	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		tracker.RecordFailure(groupID, model)
	}
	now = now.Add(routeHealthCooldownBase)
	st, _, probeGen := tracker.Evaluate(groupID, model)
	if st != routeGroupHealthy || probeGen == 0 {
		panic("failed to create a half-open probe for test")
	}
	return tracker, probeGen
}

func runPassthroughStreamForDisconnectTest(
	t *testing.T,
	ctx context.Context,
	resp *http.Response,
) (*openaiStreamingResultPassthrough, error) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := newPassthroughDisconnectContext(t, ctx, []byte(passthroughDisconnectStreamBody))
	svc := newPassthroughDisconnectService(&httpUpstreamRecorder{})
	return svc.handleStreamingResponsePassthrough(ctx, resp, c, newOpenAIPartialUsageAccount(true), time.Now(), "gpt-5.1", "gpt-5.1")
}

func assertStreamDisconnectPreservesAffinityAndProbe(t *testing.T, svc *OpenAIGatewayService, streamErr error) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	gid := int64(4101)
	model := "gpt-5.4"
	tracker, probeGen := newClientDisconnectProbeTracker(gid, model)
	cache := &failedAffinityCacheStub{}
	svc.cache = cache
	svc.SetRouteGroupHealthTracker(tracker)

	ctx := withUpstreamAttempts(context.WithValue(context.Background(), ctxkey.UserID, int64(7701)))
	recordActiveRouteSelection(ctx, 1, model, "sess-disconnect", gid, gid, tracker, probeGen)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())

	svc.InvalidateUpstreamAffinity(ctx, c, &gid, "sess-disconnect", &Account{ID: 101, Platform: PlatformOpenAI}, streamErr)

	require.Empty(t, cache.calls, "a client-caused stream close must not invalidate session affinity or failed-user records")
	state, ok := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	require.True(t, ok)
	require.NotContains(t, state.failed, int64(101), "the account must not be marked failed for the rest of the request")
	require.Empty(t, state.failedGroups)

	st, _, nextGen := tracker.Evaluate(gid, model)
	require.Equal(t, routeGroupHealthy, st, "probe slot must be released on skipped invalidation")
	require.NotZero(t, nextGen)
	tracker.ReleaseProbe(gid, model, nextGen)
}

func assertStreamFailureInvalidatesAffinity(t *testing.T, svc *OpenAIGatewayService, streamErr error) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	gid := int64(4102)
	cache := &failedAffinityCacheStub{}
	svc.cache = cache
	ctx := withUpstreamAttempts(context.WithValue(context.Background(), ctxkey.UserID, int64(7702)))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())

	svc.InvalidateUpstreamAffinity(ctx, c, &gid, "sess-upstream-fail", &Account{ID: 202, Platform: PlatformOpenAI}, streamErr)

	require.NotEmpty(t, cache.calls, "a real upstream failure must still invalidate session affinity")
	require.Equal(t, []string{"openai:sess-upstream-fail"}, cache.invalidated)
	state, ok := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	require.True(t, ok)
	require.Contains(t, state.failed, int64(202))
}

// The three close outcomes from the reported reproduction (io.ErrClosedPipe,
// net.ErrClosed, io.EOF) must all be classified as client disconnects rather
// than upstream failures, preserving sticky affinity while release probes still
// happen.
func TestOpenAIPassthroughStream_ClientCancelCloseOutcomesAreNotUpstreamFailures(t *testing.T) {
	for _, tc := range []struct {
		name     string
		closeErr error
	}{
		{name: "io.ErrClosedPipe", closeErr: io.ErrClosedPipe},
		{name: "net.ErrClosed", closeErr: net.ErrClosed},
		{name: "io.EOF", closeErr: io.EOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			body := newCloseErrorUpstreamBody(passthroughDisconnectFrames, tc.closeErr)
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       body,
			}
			done := make(chan passthroughDisconnectTestOutcome, 1)
			go func() {
				result, err := runPassthroughStreamForDisconnectTest(t, ctx, resp)
				done <- passthroughDisconnectTestOutcome{result: result, err: err}
			}()

			select {
			case <-body.blocked:
			case <-time.After(3 * time.Second):
				t.Fatal("gateway never reached the blocked upstream read")
			}
			cancel()

			var out passthroughDisconnectTestOutcome
			select {
			case out = <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("gateway did not return after client cancellation")
			}

			require.Error(t, out.err)
			require.NotNil(t, out.result)
			require.True(t, out.result.clientDisconnect)
			require.ErrorIs(t, out.err, ErrClientStreamDisconnected, "close error %v must be marked as a client-caused stream disconnect", tc.closeErr)
			require.ErrorContains(t, out.err, "stream usage incomplete after disconnect")

			assertStreamDisconnectPreservesAffinityAndProbe(t, newPassthroughDisconnectService(&httpUpstreamRecorder{}), out.err)
		})
	}
}

// context.Canceled after client cancellation is also a client disconnect, and
// must not be treated as an upstream failure even when the stream already
// produced output and the request context is canceled.
func TestOpenAIPassthroughStream_ClientCancelContextCanceledIsNotUpstreamFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body := newCloseErrorUpstreamBody(passthroughDisconnectFrames, context.Canceled)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       body,
	}
	done := make(chan passthroughDisconnectTestOutcome, 1)
	go func() {
		result, err := runPassthroughStreamForDisconnectTest(t, ctx, resp)
		done <- passthroughDisconnectTestOutcome{result: result, err: err}
	}()
	select {
	case <-body.blocked:
	case <-time.After(3 * time.Second):
		t.Fatal("gateway never reached the blocked upstream read")
	}
	cancel()
	var out passthroughDisconnectTestOutcome
	select {
	case out = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("gateway did not return after client cancellation")
	}
	require.Error(t, out.err)
	require.NotNil(t, out.result)
	require.True(t, out.result.clientDisconnect)
	require.ErrorIs(t, out.err, ErrClientStreamDisconnected)
	assertStreamDisconnectPreservesAffinityAndProbe(t, newPassthroughDisconnectService(&httpUpstreamRecorder{}), out.err)
}

// Reverse control: the client stays online and the upstream aborts after output.
// That is still an upstream failure and must invalidate affinity.
func TestOpenAIPassthroughStream_UpstreamAbortWithClientOnlineStillInvalidatesAffinity(t *testing.T) {
	body := newStuckReadUpstreamBody(passthroughDisconnectFrames, errors.New("connection reset by peer"))
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       body,
	}
	result, err := runPassthroughStreamForDisconnectTest(t, context.Background(), resp)
	select {
	case <-body.done:
	default:
	}
	require.Error(t, err)
	require.False(t, result.clientDisconnect)
	require.NotErrorIs(t, err, ErrClientStreamDisconnected)
	require.ErrorContains(t, err, "stream read error")
	assertStreamFailureInvalidatesAffinity(t, newPassthroughDisconnectService(&httpUpstreamRecorder{}), err)
}

// Simultaneous disconnect: the upstream independently emitted response.failed
// before/while the client left. That is explicit upstream failure evidence and
// must still invalidate affinity.
func TestOpenAIPassthroughStream_ClientGoneStillInvalidatesOnUpstreamFailedEvent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	frames := passthroughDisconnectFrames + incompleteStreamFailedFrame
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(frames)),
	}
	result, err := runPassthroughStreamForDisconnectTest(t, ctx, resp)
	require.Error(t, err)
	require.NotNil(t, result)
	require.NotErrorIs(t, err, ErrClientStreamDisconnected)
	require.ErrorContains(t, err, "upstream response failed")
	assertStreamFailureInvalidatesAffinity(t, newPassthroughDisconnectService(&httpUpstreamRecorder{}), err)
}

// Simultaneous transport failure: the client context is canceled, but the read
// error is an independent upstream transport failure rather than a close-induced
// error. It must still invalidate affinity.
func TestOpenAIPassthroughStream_SimultaneousUpstreamReadErrorStillInvalidatesAffinity(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	body := newStuckReadUpstreamBody(passthroughDisconnectFrames, errors.New("connection reset by peer"))
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       body,
	}
	result, err := runPassthroughStreamForDisconnectTest(t, ctx, resp)
	require.Error(t, err)
	require.NotNil(t, result)
	require.NotErrorIs(t, err, ErrClientStreamDisconnected, "an independent upstream transport error is still account failure evidence")
	require.ErrorContains(t, err, "stream usage incomplete after disconnect")
	assertStreamFailureInvalidatesAffinity(t, newPassthroughDisconnectService(&httpUpstreamRecorder{}), err)
}

// Empty results (no billable usage, so the partial result is dropped) still keep
// the client-disconnect classification and release the route probe.
func TestClientStreamDisconnectWithEmptyResultSkipsAffinityInvalidation(t *testing.T) {
	streamErr := markClientStreamDisconnectedError(errors.New("stream usage incomplete after disconnect: missing terminal event"))
	result, err := preserveOpenAIStreamingResultOnError(nil, streamErr)
	require.Nil(t, result)
	require.ErrorIs(t, err, ErrClientStreamDisconnected)
	require.ErrorContains(t, err, "stream usage incomplete after disconnect")
	assertStreamDisconnectPreservesAffinityAndProbe(t, newPassthroughDisconnectService(&httpUpstreamRecorder{}), err)
}
