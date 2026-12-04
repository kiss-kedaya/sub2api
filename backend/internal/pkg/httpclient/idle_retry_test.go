package httpclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDefaultIdleConnTimeoutBelowUpstreamKeepAlive(t *testing.T) {
	require.Equal(t, 45*time.Second, defaultIdleConnTimeout)
	require.Less(t, defaultIdleConnTimeout, 60*time.Second, "must stay strictly below common 60-65s upstream keep-alive timeouts")

	transport, err := buildTransport(Options{})
	require.NoError(t, err)
	t.Cleanup(transport.CloseIdleConnections)
	require.Equal(t, 45*time.Second, transport.IdleConnTimeout)
}

func TestIsServerClosedIdleError(t *testing.T) {
	idleErr := errors.New("http: server closed idle connection")
	urlIdleErr := &url.Error{
		Op:  "Post",
		URL: "https://api.example.com/v1/messages",
		Err: idleErr,
	}

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "exact_err", err: idleErr, want: true},
		{name: "url_error_wrapping_idle", err: urlIdleErr, want: true},
		{name: "fmt_wrapped_url_error", err: fmt.Errorf("upstream failed: %w", urlIdleErr), want: true},
		{name: "joined_with_non_cancel", err: errors.Join(errors.New("outer"), urlIdleErr), want: true},
		{name: "joined_with_context_canceled", err: errors.Join(urlIdleErr, context.Canceled), want: false},
		{name: "joined_with_deadline_exceeded", err: errors.Join(urlIdleErr, context.DeadlineExceeded), want: false},
		{name: "plain_eof", err: io.EOF, want: false},
		{name: "url_error_eof", err: &url.Error{Op: "Post", URL: "https://api.example.com/v1/messages", Err: io.EOF}, want: false},
		{name: "unexpected_eof", err: io.ErrUnexpectedEOF, want: false},
		{name: "connection_reset", err: syscall.ECONNRESET, want: false},
		{name: "connection_reset_text", err: errors.New("read tcp: connection reset by peer"), want: false},
		{name: "broken_pipe", err: syscall.EPIPE, want: false},
		{name: "io_timeout", err: errors.New("i/o timeout"), want: false},
		{name: "context_canceled", err: context.Canceled, want: false},
		{name: "context_deadline", err: context.DeadlineExceeded, want: false},
		{
			name: "url_path_spoof_with_eof_must_not_match",
			err:  &url.Error{Op: "Post", URL: "https://api.example.com/http: server closed idle connection", Err: io.EOF},
			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, IsServerClosedIdleError(tc.err))
		})
	}
}

// startServerClosedIdleFixture starts a real httptest.Server that captures the
// first accepted keep-alive connection and lets the caller deterministically
// half-close it while idle (triggering Go net/http's real errServerClosedIdle
// on the next reused POST request without sleeping or mocking).
func startServerClosedIdleFixture(t *testing.T, handler http.HandlerFunc) (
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
			t.Fatal("timed out waiting for first server connection to enter StateIdle")
		}
	}
	closeFirstIdleConn = func() {
		mu.Lock()
		c := firstConn
		mu.Unlock()
		require.NotNil(t, c, "expected first server connection to be tracked")
		tcpConn, ok := c.(*net.TCPConn)
		require.True(t, ok, "expected *net.TCPConn")
		// Half-close server->client so client's idle persistConn.readLoop sees EOF
		// while numExpectedResponses == 0, sets errServerClosedIdle, and closes
		// its side, which in turn drives ConnState to StateClosed.
		require.NoError(t, tcpConn.CloseWrite())
		select {
		case <-firstClose:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for client readLoop to close idle connection")
		}
	}
	return srv, waitFirstIdle, closeFirstIdleConn
}

func TestPooledTransport_RetriesPOSTOnceOnRealServerClosedIdleConn(t *testing.T) {
	const secondPayload = `{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"retry-complete-body"}]}`

	var (
		mu             sync.Mutex
		receivedBodies []string
		remoteAddrs    []string
	)
	srv, waitFirstIdle, closeFirstIdleConn := startServerClosedIdleFixture(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		mu.Lock()
		receivedBodies = append(receivedBodies, string(body))
		remoteAddrs = append(remoteAddrs, r.RemoteAddr)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"ok":true}`)
	})

	// First prove the fixture genuinely produces Go net/http's errServerClosedIdle
	// on a plain unretried http.Client.
	t.Run("raw_client_reproduces_errServerClosedIdle", func(t *testing.T) {
		rawSrv, rawWaitIdle, rawCloseIdle := startServerClosedIdleFixture(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusOK)
		})
		rawTransport := &http.Transport{}
		t.Cleanup(rawTransport.CloseIdleConnections)
		rawClient := &http.Client{Transport: rawTransport}

		warmReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, rawSrv.URL+"/v1/messages", bytes.NewReader([]byte(`{"warm":1}`)))
		require.NoError(t, err)
		warmResp, err := rawClient.Do(warmReq)
		require.NoError(t, err)
		_, _ = io.Copy(io.Discard, warmResp.Body)
		require.NoError(t, warmResp.Body.Close())
		rawWaitIdle()

		var closedOnce atomic.Bool
		ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{
			GotConn: func(info httptrace.GotConnInfo) {
				if info.Reused && closedOnce.CompareAndSwap(false, true) {
					rawCloseIdle()
				}
			},
		})
		req2, err := http.NewRequestWithContext(ctx, http.MethodPost, rawSrv.URL+"/v1/messages", bytes.NewReader([]byte(secondPayload)))
		require.NoError(t, err)
		resp2, err := rawClient.Do(req2)
		if resp2 != nil && resp2.Body != nil {
			_ = resp2.Body.Close()
		}
		require.Error(t, err)
		require.True(t, IsServerClosedIdleError(err), "expected real errServerClosedIdle, got: %v", err)
	})

	opts := Options{Timeout: 5 * time.Second}
	client, err := GetClient(opts)
	require.NoError(t, err)
	t.Cleanup(func() {
		client.CloseIdleConnections()
		sharedClients.Delete(buildClientKey(opts))
	})

	// Warm up idle connection #1.
	req1, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader([]byte(`{"warm":true}`)))
	require.NoError(t, err)
	resp1, err := client.Do(req1)
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, resp1.Body)
	require.NoError(t, err)
	require.NoError(t, resp1.Body.Close())
	waitFirstIdle()

	// Second POST reuses conn #1, triggers real errServerClosedIdle, and succeeds
	// transparently on a fresh connection with the full body intact.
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
	req2, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader([]byte(secondPayload)))
	require.NoError(t, err)
	req2.Header.Set("Content-Type", "application/json")

	resp2, err := client.Do(req2)
	require.NoError(t, err)
	defer func() { _ = resp2.Body.Close() }()
	respBody, err := io.ReadAll(resp2.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp2.StatusCode)
	require.Equal(t, `{"ok":true}`, string(respBody))

	gotConnMu.Lock()
	require.Equal(t, []bool{true, false}, gotReused, "expected first attempt on reused idle conn, retry on fresh conn")
	gotConnMu.Unlock()

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{`{"warm":true}`, secondPayload}, receivedBodies, "server must handle POST #2 exactly once with full body")
	require.Len(t, remoteAddrs, 2)
	require.NotEqual(t, remoteAddrs[0], remoteAddrs[1], "retry must use a brand-new TCP connection")
}

func TestPooledTransport_RetryBoundsAndSafetyGuards(t *testing.T) {
	idleErr := errors.New("http: server closed idle connection")

	t.Run("retries_at_most_once_when_errServerClosedIdle_persists", func(t *testing.T) {
		var calls atomic.Int32
		rt := &pooledTransport{
			RoundTripper: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls.Add(1)
				if req.Body != nil {
					_, _ = io.Copy(io.Discard, req.Body)
					_ = req.Body.Close()
				}
				return nil, &url.Error{Op: "Post", URL: req.URL.String(), Err: idleErr}
			}),
		}

		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://api.example.com/v1/messages", bytes.NewReader([]byte(`{"k":"v"}`)))
		require.NoError(t, err)
		resp, err := rt.RoundTrip(req)
		require.Nil(t, resp)
		require.True(t, IsServerClosedIdleError(err))
		require.Equal(t, int32(2), calls.Load(), "must attempt at most 1 initial + 1 retry")
	})

	t.Run("never_retries_generic_transport_errors_on_POST", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			err  error
		}{
			{name: "eof", err: io.EOF},
			{name: "unexpected_eof", err: io.ErrUnexpectedEOF},
			{name: "conn_reset", err: syscall.ECONNRESET},
			{name: "io_timeout", err: errors.New("i/o timeout")},
			{name: "deadline_exceeded", err: context.DeadlineExceeded},
			{name: "canceled", err: context.Canceled},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var calls atomic.Int32
				rt := &pooledTransport{
					RoundTripper: roundTripFunc(func(req *http.Request) (*http.Response, error) {
						calls.Add(1)
						return nil, &url.Error{Op: "Post", URL: req.URL.String(), Err: tc.err}
					}),
				}
				req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://api.example.com/v1/messages", bytes.NewReader([]byte(`{"k":"v"}`)))
				require.NoError(t, err)
				resp, err := rt.RoundTrip(req)
				require.Nil(t, resp)
				require.Error(t, err)
				require.Equal(t, int32(1), calls.Load(), "must never blindly retry POST on %s", tc.name)
			})
		}
	})

	t.Run("never_retries_when_GetBody_is_nil_for_non_empty_body", func(t *testing.T) {
		var calls atomic.Int32
		rt := &pooledTransport{
			RoundTripper: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls.Add(1)
				_, _ = io.Copy(io.Discard, req.Body)
				_ = req.Body.Close()
				return nil, &url.Error{Op: "Post", URL: req.URL.String(), Err: idleErr}
			}),
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://api.example.com/v1/messages", io.NopCloser(strings.NewReader(`{"non_replayable":true}`)))
		require.NoError(t, err)
		require.Nil(t, req.GetBody)

		resp, err := rt.RoundTrip(req)
		require.Nil(t, resp)
		require.True(t, IsServerClosedIdleError(err))
		require.Equal(t, int32(1), calls.Load())
	})

	t.Run("never_retries_when_context_is_canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		var calls atomic.Int32
		rt := &pooledTransport{
			RoundTripper: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls.Add(1)
				cancel()
				return nil, &url.Error{Op: "Post", URL: req.URL.String(), Err: idleErr}
			}),
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.example.com/v1/messages", bytes.NewReader([]byte(`{"k":"v"}`)))
		require.NoError(t, err)

		resp, err := rt.RoundTrip(req)
		require.Nil(t, resp)
		require.True(t, IsServerClosedIdleError(err))
		require.Equal(t, int32(1), calls.Load())
	})

	t.Run("never_retries_when_GetBody_fails", func(t *testing.T) {
		var calls atomic.Int32
		rt := &pooledTransport{
			RoundTripper: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls.Add(1)
				return nil, &url.Error{Op: "Post", URL: req.URL.String(), Err: idleErr}
			}),
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://api.example.com/v1/messages", bytes.NewReader([]byte(`{"k":"v"}`)))
		require.NoError(t, err)
		req.GetBody = func() (io.ReadCloser, error) {
			return nil, errors.New("rewind failed")
		}

		resp, err := rt.RoundTrip(req)
		require.Nil(t, resp)
		require.True(t, IsServerClosedIdleError(err))
		require.Equal(t, int32(1), calls.Load())
	})
}
