package repository

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"weak"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/stretchr/testify/require"
)

type upstreamRoundTripFunc func(*http.Request) (*http.Response, error)

func (f upstreamRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func startUpstreamIdleCloseServer(t *testing.T, handler http.HandlerFunc) (
	srv *httptest.Server,
	waitFirstIdle func(),
	closeFirstIdleConn func(),
) {
	t.Helper()

	var (
		mu         sync.Mutex
		firstConn  net.Conn
		idleOnce   sync.Once
		closedOnce sync.Once
		firstIdle  = make(chan struct{})
		firstClose = make(chan struct{})
	)

	srv = httptest.NewUnstartedServer(handler)
	srv.Config.ConnState = func(c net.Conn, state http.ConnState) {
		mu.Lock()
		if firstConn == nil && state == http.StateNew {
			firstConn = c
		}
		isFirst := c == firstConn
		mu.Unlock()
		if !isFirst {
			return
		}
		switch state {
		case http.StateIdle:
			idleOnce.Do(func() { close(firstIdle) })
		case http.StateClosed:
			closedOnce.Do(func() { close(firstClose) })
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)

	waitFirstIdle = func() {
		select {
		case <-firstIdle:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for first server connection to become idle")
		}
	}
	closeFirstIdleConn = func() {
		mu.Lock()
		c := firstConn
		mu.Unlock()
		require.NotNil(t, c)
		tcpConn, ok := c.(*net.TCPConn)
		require.True(t, ok, "expected *net.TCPConn")
		require.NoError(t, tcpConn.CloseWrite())
		select {
		case <-firstClose:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for client readLoop to close stale idle connection")
		}
	}
	return srv, waitFirstIdle, closeFirstIdleConn
}

func TestHTTPUpstreamDefaultIdleConnTimeoutIsBelowUpstreamKeepAlive(t *testing.T) {
	require.Equal(t, 45*time.Second, defaultIdleConnTimeout)
	require.Less(t, defaultIdleConnTimeout, 60*time.Second)

	up := NewHTTPUpstream(nil)
	svc, ok := up.(*httpUpstreamService)
	require.True(t, ok)

	entry := mustGetOrCreateClient(t, svc, "", 1, 2)
	transport, ok := entry.client.Transport.(*http.Transport)
	require.True(t, ok)
	t.Cleanup(transport.CloseIdleConnections)
	require.Equal(t, 45*time.Second, transport.IdleConnTimeout)
}

func TestHTTPUpstreamDo_RetriesPOSTOnceOnRealServerClosedIdleConn(t *testing.T) {
	const postPayload = `{"model":"claude-opus-4-6","stream":false,"messages":[{"role":"user","content":"complete-payload-check"}]}`

	var (
		mu              sync.Mutex
		receivedBodies  []string
		receivedHeaders []string
		remoteAddrs     []string
	)
	srv, waitFirstIdle, closeFirstIdleConn := startUpstreamIdleCloseServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		mu.Lock()
		receivedBodies = append(receivedBodies, string(body))
		receivedHeaders = append(receivedHeaders, r.Header.Get("Anthropic-Version"))
		remoteAddrs = append(remoteAddrs, r.RemoteAddr)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"id":"msg_123","content":[{"type":"text","text":"ok"}]}`)
	})

	up, rec := newObservedUpstream(t)

	// Request #1 warms the keep-alive connection for account 42.
	req1, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader([]byte(`{"warm":1}`)))
	require.NoError(t, err)
	req1.Header.Set("Anthropic-Version", "2023-06-01")
	resp1, err := up.Do(req1, "", 42, 4)
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, resp1.Body)
	require.NoError(t, err)
	require.NoError(t, resp1.Body.Close())
	waitFirstIdle()

	// Request #2 reuses the idle connection, hits real errServerClosedIdle when
	// the server closes it, and transparently recovers on a brand-new connection.
	var (
		gotConnMu sync.Mutex
		gotReused []bool
		closed    atomic.Bool
	)
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			gotConnMu.Lock()
			gotReused = append(gotReused, info.Reused)
			gotConnMu.Unlock()
			if info.Reused && closed.CompareAndSwap(false, true) {
				closeFirstIdleConn()
			}
		},
	})
	req2, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader([]byte(postPayload)))
	require.NoError(t, err)
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Anthropic-Version", "2023-06-01")

	resp2, err := up.Do(req2, "", 42, 4)
	require.NoError(t, err)
	require.Nil(t, req2.Body, "caller req.Body must be detached on Do return")
	require.Nil(t, req2.GetBody, "caller req.GetBody must be detached on Do return")
	defer func() { _ = resp2.Body.Close() }()

	body2, err := io.ReadAll(resp2.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp2.StatusCode)
	require.Contains(t, string(body2), `"msg_123"`)

	gotConnMu.Lock()
	require.Equal(t, []bool{true, false}, gotReused, "expected stale idle conn attempt followed by single fresh conn retry")
	gotConnMu.Unlock()

	mu.Lock()
	require.Equal(t, []string{`{"warm":1}`, postPayload}, receivedBodies, "retried POST must send full body exactly once")
	require.Equal(t, []string{"2023-06-01", "2023-06-01"}, receivedHeaders)
	require.Len(t, remoteAddrs, 2)
	require.NotEqual(t, remoteAddrs[0], remoteAddrs[1], "retry must dial a fresh TCP connection")
	mu.Unlock()

	attempts := rec.snapshot()
	require.Len(t, attempts, 2, "observer must see one outcome per Do call, not poison account health on recovered idle close")
	require.Equal(t, http.StatusOK, attempts[1].status)
	require.NoError(t, attempts[1].err)
}

func TestHTTPUpstreamDo_DoesNotRetryGenericEOFOrNonReplayablePOST(t *testing.T) {
	t.Run("real_server_generic_eof_after_accepting_post_is_never_retried", func(t *testing.T) {
		var handlerCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handlerCalls.Add(1)
			_, _ = io.Copy(io.Discard, r.Body)
			// Close the accepted connection after reading the POST body without
			// sending headers -> Go returns generic EOF, NOT errServerClosedIdle.
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Error("expected http.Hijacker")
				return
			}
			conn, _, err := hj.Hijack()
			if err != nil {
				t.Errorf("hijack failed: %v", err)
				return
			}
			_ = conn.Close()
		}))
		t.Cleanup(srv.Close)

		up := NewHTTPUpstream(nil)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/responses", bytes.NewReader([]byte(`{"input":"charge-once"}`)))
		require.NoError(t, err)
		resp, err := up.Do(req, "", 100, 2)
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		require.Error(t, err)
		require.False(t, httpclient.IsServerClosedIdleError(err))
		require.Equal(t, int32(1), handlerCalls.Load(), "must NEVER retry POST on generic EOF after upstream accepted request")
	})

	t.Run("real_errServerClosedIdle_with_nil_GetBody_does_not_retry_empty_body", func(t *testing.T) {
		var handlerCalls atomic.Int32
		srv, waitFirstIdle, closeFirstIdleConn := startUpstreamIdleCloseServer(t, func(w http.ResponseWriter, r *http.Request) {
			handlerCalls.Add(1)
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusOK)
		})

		up := NewHTTPUpstream(nil)
		req1, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader([]byte(`{"warm":1}`)))
		require.NoError(t, err)
		resp1, err := up.Do(req1, "", 101, 2)
		require.NoError(t, err)
		_, _ = io.Copy(io.Discard, resp1.Body)
		require.NoError(t, resp1.Body.Close())
		waitFirstIdle()

		var closed atomic.Bool
		ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{
			GotConn: func(info httptrace.GotConnInfo) {
				if info.Reused && closed.CompareAndSwap(false, true) {
					closeFirstIdleConn()
				}
			},
		})
		// io.NopCloser leaves req.GetBody == nil.
		req2, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/messages", io.NopCloser(strings.NewReader(`{"must_not_send_empty":true}`)))
		require.NoError(t, err)
		require.Nil(t, req2.GetBody)

		resp2, err := up.Do(req2, "", 101, 2)
		if resp2 != nil && resp2.Body != nil {
			_ = resp2.Body.Close()
		}
		require.Error(t, err)
		require.True(t, httpclient.IsServerClosedIdleError(err))
		require.Equal(t, int32(1), handlerCalls.Load(), "must not retry when body cannot be replayed via GetBody")
	})
}

func TestExecuteUpstreamRequestWithIdleConnRetry_BoundsAndBodyRelease(t *testing.T) {
	idleErr := errors.New("http: server closed idle connection")

	t.Run("max_one_retry_when_both_attempts_fail_with_errServerClosedIdle", func(t *testing.T) {
		var calls atomic.Int32
		client := &http.Client{
			Transport: upstreamRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls.Add(1)
				if req.Body != nil {
					_, _ = io.Copy(io.Discard, req.Body)
					_ = req.Body.Close()
				}
				return nil, &url.Error{Op: "Post", URL: req.URL.String(), Err: idleErr}
			}),
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://api.example.com/v1/messages", bytes.NewReader([]byte(`{"hello":"world"}`)))
		require.NoError(t, err)

		_, resp, release, err := executeUpstreamRequestWithIdleConnRetry(client, req)
		release()
		require.Nil(t, resp)
		require.True(t, httpclient.IsServerClosedIdleError(err))
		require.Equal(t, int32(2), calls.Load(), "must never exceed 1 retry")
	})

	t.Run("does_not_retry_non_idle_errors_or_canceled_context", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			err    error
			cancel bool
		}{
			{name: "eof", err: io.EOF},
			{name: "conn_reset", err: syscall.ECONNRESET},
			{name: "timeout", err: errors.New("i/o timeout")},
			{name: "deadline", err: context.DeadlineExceeded},
			{name: "canceled_before_retry", err: idleErr, cancel: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var calls atomic.Int32
				client := &http.Client{
					Transport: upstreamRoundTripFunc(func(req *http.Request) (*http.Response, error) {
						calls.Add(1)
						if tc.cancel {
							cancel()
						}
						return nil, &url.Error{Op: "Post", URL: req.URL.String(), Err: tc.err}
					}),
				}
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.example.com/v1/messages", bytes.NewReader([]byte(`{"hello":"world"}`)))
				require.NoError(t, err)
				_, resp, release, err := executeUpstreamRequestWithIdleConnRetry(client, req)
				release()
				require.Nil(t, resp)
				require.Error(t, err)
				require.Equal(t, int32(1), calls.Load())
			})
		}
	})

	t.Run("empty_body_request_retries_once_and_succeeds", func(t *testing.T) {
		var calls atomic.Int32
		client := &http.Client{
			Transport: upstreamRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if calls.Add(1) == 1 {
					return nil, &url.Error{Op: "Post", URL: req.URL.String(), Err: idleErr}
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader("ok")),
					Request:    req,
				}, nil
			}),
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://api.example.com/v1/models", http.NoBody)
		require.NoError(t, err)
		_, resp, release, err := executeUpstreamRequestWithIdleConnRetry(client, req)
		release()
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, int32(2), calls.Load())
	})

	t.Run("retried_request_still_releases_payload_memory_mid_stream", func(t *testing.T) {
		// Ensure the retried request wraps its fresh body in releasableRequestBody
		// and detaches GetBody after release() so payload bytes remain GC-able
		// while a streaming response stays open.
		runRetried := func() (*http.Response, weak.Pointer[byte]) {
			payload := []byte(`{"input":"` + strings.Repeat("a", 256<<10) + `"}`)
			wantLen := len(payload)
			weakBuf := weak.Make(&payload[0])
			var calls atomic.Int32
			client := &http.Client{
				Transport: upstreamRoundTripFunc(func(req *http.Request) (*http.Response, error) {
					n := calls.Add(1)
					data, readErr := io.ReadAll(req.Body)
					require.NoError(t, readErr)
					require.NoError(t, req.Body.Close())
					require.Equal(t, wantLen, len(data))
					if n == 1 {
						return nil, &url.Error{Op: "Post", URL: req.URL.String(), Err: idleErr}
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader("data: ok\n\n")),
						Request:    req,
					}, nil
				}),
			}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://api.example.com/v1/responses", bytes.NewReader(payload))
			require.NoError(t, err)
			finalReq, resp, release, err := executeUpstreamRequestWithIdleConnRetry(client, req)
			require.NoError(t, err)
			release()
			clearCallerRequestPayload(req, finalReq)
			require.Equal(t, int32(2), calls.Load())
			return resp, weakBuf
		}

		resp, weakBuf := runRetried()
		defer func() { _ = resp.Body.Close() }()
		require.Eventually(t, func() bool {
			runtime.GC()
			return weakBuf.Value() == nil
		}, 3*time.Second, 5*time.Millisecond, "retried request payload must be collectible while response stream is open")
	})
}
