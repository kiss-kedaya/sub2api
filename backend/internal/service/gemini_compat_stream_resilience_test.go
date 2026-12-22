//go:build unit

package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/streamengine"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type gw02TrackingCloser struct {
	io.Reader
	closed atomic.Bool
	close  func() error
}

func (c *gw02TrackingCloser) Close() error {
	c.closed.Store(true)
	if c.close != nil {
		return c.close()
	}
	return nil
}

type gw02PanickingReader struct{}

func (gw02PanickingReader) Read([]byte) (int, error) {
	panic("gw02 simulated gemini compat SSE reader panic")
}

func TestGeminiMessagesCompatStream_TimeoutKeepalivePanicAndCancel(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("timeout_closes_body_emits_error_and_keepalive_does_not_reset_timeout", func(t *testing.T) {
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		body := &gw02TrackingCloser{Reader: pr, close: pr.Close}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       body,
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		svc := &GeminiMessagesCompatService{}
		res, err := svc.handleStreamingResponseWithIntervals(
			c, resp, time.Now(), "claude-sonnet-4-5",
			80*time.Millisecond, 20*time.Millisecond,
		)
		require.Error(t, err)
		require.True(t, errors.Is(err, streamengine.ErrStreamIntervalTimeout))
		require.Nil(t, res)
		require.True(t, body.closed.Load(), "resp.Body must be closed on timeout")

		wire := rec.Body.String()
		require.Contains(t, wire, "event: ping\ndata: {\"type\":\"ping\"}\n\n")
		require.Contains(t, wire, "event: error\n")
		require.Contains(t, wire, `"stream_timeout"`)
		require.NotContains(t, wire, "event: message_stop")
	})

	t.Run("keepalive_keeps_slow_stream_alive_without_skewing_ttft", func(t *testing.T) {
		pr, pw := io.Pipe()
		go func() {
			defer func() { _ = pw.Close() }()
			time.Sleep(65 * time.Millisecond)
			_, _ = io.WriteString(pw, `data: {"candidates":[{"content":{"parts":[{"text":"hello"}],"role":"model"}}]}`+"\n\n")
			time.Sleep(65 * time.Millisecond)
			_, _ = io.WriteString(pw, `data: {"candidates":[{"content":{"parts":[{"text":" world"}],"role":"model"},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":14,"candidatesTokenCount":6}}`+"\n\n")
		}()

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		svc := &GeminiMessagesCompatService{}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       pr,
		}
		start := time.Now()
		res, err := svc.handleStreamingResponseWithIntervals(
			c, resp, start, "claude-sonnet-4-5",
			200*time.Millisecond, 20*time.Millisecond,
		)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.NotNil(t, res.firstTokenMs)
		require.GreaterOrEqual(t, *res.firstTokenMs, 45, "keepalive must not record premature TTFT")
		require.Equal(t, 14, res.usage.InputTokens)
		require.Equal(t, 6, res.usage.OutputTokens)
		require.False(t, res.incompleteStream)

		wire := rec.Body.String()
		require.Contains(t, wire, "event: ping\ndata: {\"type\":\"ping\"}\n\n")
		require.Contains(t, wire, `"text":"hello"`)
		require.Contains(t, wire, "event: message_stop\n")
	})

	t.Run("reader_panic_recovers_and_never_emits_message_stop", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(gw02PanickingReader{}),
		}

		svc := &GeminiMessagesCompatService{}
		res, err := svc.handleStreamingResponseWithIntervals(
			c, resp, time.Now(), "claude-sonnet-4-5",
			time.Second, 0,
		)
		require.Error(t, err)
		require.True(t, errors.Is(err, errGatewaySSEPanic))
		require.True(t, errors.Is(err, streamengine.ErrStreamPanic))
		require.Nil(t, res)
		wire := rec.Body.String()
		require.Contains(t, wire, "event: error\n")
		require.NotContains(t, wire, "event: message_stop")
	})

	t.Run("client_cancel_unblocks_reader_and_closes_body", func(t *testing.T) {
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		body := &gw02TrackingCloser{Reader: pr, close: pr.Close}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       body,
		}

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		ctx, cancel := context.WithCancel(context.Background())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(ctx)
		go func() {
			time.Sleep(40 * time.Millisecond)
			cancel()
		}()

		svc := &GeminiMessagesCompatService{}
		res, err := svc.handleStreamingResponseWithIntervals(
			c, resp, time.Now(), "claude-sonnet-4-5",
			0, 20*time.Millisecond,
		)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.clientDisconnect)
		require.True(t, body.closed.Load(), "resp.Body must be closed on client cancel")
	})

	t.Run("stalled_after_upstream_error_signal_preserves_signal_error", func(t *testing.T) {
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		writerDone := make(chan struct{})
		go func() {
			defer close(writerDone)
			// Emit a Gemini upstream error frame, then stall without EOF.
			_, _ = io.WriteString(pw, `data: {"error":{"code":500,"message":"internal backend failure","status":"INTERNAL"}}`+"\n\n")
		}()

		body := &gw02TrackingCloser{Reader: pr, close: pr.Close}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       body,
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		svc := &GeminiMessagesCompatService{}
		res, err := svc.handleStreamingResponseWithIntervals(
			c, resp, time.Now(), "claude-sonnet-4-5",
			80*time.Millisecond, 0,
		)
		<-writerDone
		require.Error(t, err)
		require.False(t, errors.Is(err, streamengine.ErrStreamIntervalTimeout), "must surface observed upstream signal error instead of stream_timeout")
		require.Contains(t, err.Error(), "upstream response failed")
		require.NotNil(t, res)
		require.True(t, res.nonBillableUpstreamError)
		require.True(t, body.closed.Load())
		wire := rec.Body.String()
		require.Contains(t, wire, "event: error\n")
		require.NotContains(t, wire, `"stream_timeout"`)
	})
}

func TestGeminiChatCompletionsCompatStream_TimeoutKeepalivePanicAndCancel(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("timeout_closes_body_emits_error_and_keepalive_does_not_reset_timeout", func(t *testing.T) {
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		body := &gw02TrackingCloser{Reader: pr, close: pr.Close}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       body,
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

		svc := &GeminiMessagesCompatService{}
		res, err := svc.handleChatCompletionsStreamingResponseFromGeminiWithIntervals(
			c, resp, time.Now(), "gemini-2.5-pro", false, true,
			80*time.Millisecond, 20*time.Millisecond,
		)
		require.Error(t, err)
		require.True(t, errors.Is(err, streamengine.ErrStreamIntervalTimeout))
		require.Nil(t, res)
		require.True(t, body.closed.Load(), "resp.Body must be closed on timeout")

		wire := rec.Body.String()
		require.Contains(t, wire, string(streamengine.KeepaliveCommentBytes))
		require.Contains(t, wire, `"stream_timeout"`)
		require.NotContains(t, wire, "data: [DONE]")
	})

	t.Run("keepalive_keeps_slow_stream_alive_without_skewing_ttft", func(t *testing.T) {
		pr, pw := io.Pipe()
		go func() {
			defer func() { _ = pw.Close() }()
			time.Sleep(65 * time.Millisecond)
			_, _ = io.WriteString(pw, `data: {"candidates":[{"content":{"parts":[{"text":"alpha"}],"role":"model"}}]}`+"\n\n")
			time.Sleep(65 * time.Millisecond)
			_, _ = io.WriteString(pw, `data: {"candidates":[{"content":{"parts":[{"text":" beta"}],"role":"model"},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":11,"candidatesTokenCount":5}}`+"\n\n")
		}()

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

		svc := &GeminiMessagesCompatService{}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       pr,
		}
		start := time.Now()
		res, err := svc.handleChatCompletionsStreamingResponseFromGeminiWithIntervals(
			c, resp, start, "gemini-2.5-pro", false, true,
			200*time.Millisecond, 20*time.Millisecond,
		)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.NotNil(t, res.firstTokenMs)
		require.GreaterOrEqual(t, *res.firstTokenMs, 45, "keepalive must not record premature TTFT")
		require.Equal(t, 11, res.usage.InputTokens)
		require.Equal(t, 5, res.usage.OutputTokens)
		require.False(t, res.incompleteStream)

		wire := rec.Body.String()
		require.Contains(t, wire, string(streamengine.KeepaliveCommentBytes))
		require.Contains(t, wire, "alpha")
		require.True(t, strings.HasSuffix(wire, "data: [DONE]\n\n"))
	})

	t.Run("reader_panic_recovers_and_never_emits_done", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(gw02PanickingReader{}),
		}

		svc := &GeminiMessagesCompatService{}
		res, err := svc.handleChatCompletionsStreamingResponseFromGeminiWithIntervals(
			c, resp, time.Now(), "gemini-2.5-pro", false, true,
			time.Second, 0,
		)
		require.Error(t, err)
		require.True(t, errors.Is(err, errGatewaySSEPanic))
		require.True(t, errors.Is(err, streamengine.ErrStreamPanic))
		require.Nil(t, res)
		wire := rec.Body.String()
		require.Contains(t, wire, `"stream_read_error"`)
		require.NotContains(t, wire, "data: [DONE]")
	})

	t.Run("client_cancel_unblocks_reader_and_closes_body", func(t *testing.T) {
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		body := &gw02TrackingCloser{Reader: pr, close: pr.Close}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       body,
		}

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		ctx, cancel := context.WithCancel(context.Background())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)
		go func() {
			time.Sleep(40 * time.Millisecond)
			cancel()
		}()

		svc := &GeminiMessagesCompatService{}
		res, err := svc.handleChatCompletionsStreamingResponseFromGeminiWithIntervals(
			c, resp, time.Now(), "gemini-2.5-pro", false, true,
			0, 20*time.Millisecond,
		)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.clientDisconnect)
		require.True(t, body.closed.Load(), "resp.Body must be closed on client cancel")
	})
}

type gw02StaticUpstreamStub struct {
	HTTPUpstream
	resp *http.Response
}

func (u *gw02StaticUpstreamStub) Do(*http.Request, string, int64, int) (*http.Response, error) {
	return u.resp, nil
}

func TestGeminiCompatOuterForward_StreamTimeoutCallsHandleStreamTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newAccount := func(id int64) *Account {
		return &Account{
			ID:          id,
			Name:        "gw02-outer-gemini",
			Platform:    PlatformGemini,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 5,
			Credentials: map[string]any{"api_key": "test-cred-gemini-outer"},
		}
	}

	t.Run("Forward_notifies_ratelimit_on_timeout_and_skips_on_client_cancel", func(t *testing.T) {
		t.Run("timeout_notifies_ratelimit", func(t *testing.T) {
			rl, counter := newGW01TimeoutRateLimitService(t)
			pr, pw := io.Pipe()
			defer func() { _ = pw.Close() }()
			body := &gw02TrackingCloser{Reader: pr, close: pr.Close}
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       body,
			}
			svc := &GeminiMessagesCompatService{
				cfg:              &config.Config{Gateway: config.GatewayConfig{StreamDataIntervalTimeout: 1}},
				rateLimitService: rl,
				httpUpstream:     &gw02StaticUpstreamStub{resp: resp},
			}

			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			reqBody := []byte(`{"model":"gemini-2.5-pro","max_tokens":32,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(string(reqBody)))

			_, err := svc.Forward(c.Request.Context(), c, newAccount(801), reqBody)
			require.ErrorIs(t, err, streamengine.ErrStreamIntervalTimeout)
			require.True(t, body.closed.Load())
			require.Equal(t, int32(1), counter.calls.Load(), "Forward must invoke HandleStreamTimeout once on upstream silence timeout")
		})

		t.Run("client_cancel_skips_ratelimit", func(t *testing.T) {
			rl, counter := newGW01TimeoutRateLimitService(t)
			pr, pw := io.Pipe()
			defer func() { _ = pw.Close() }()
			body := &gw02TrackingCloser{Reader: pr, close: pr.Close}
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       body,
			}
			svc := &GeminiMessagesCompatService{
				cfg:              &config.Config{Gateway: config.GatewayConfig{StreamDataIntervalTimeout: 1}},
				rateLimitService: rl,
				httpUpstream:     &gw02StaticUpstreamStub{resp: resp},
			}

			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			ctx, cancel := context.WithCancel(context.Background())
			reqBody := []byte(`{"model":"gemini-2.5-pro","max_tokens":32,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(string(reqBody))).WithContext(ctx)
			go func() {
				time.Sleep(50 * time.Millisecond)
				cancel()
			}()

			res, err := svc.Forward(ctx, c, newAccount(802), reqBody)
			require.NoError(t, err)
			require.NotNil(t, res)
			require.True(t, res.ClientDisconnect)
			require.True(t, body.closed.Load())
			require.Equal(t, int32(0), counter.calls.Load(), "Forward must NOT invoke HandleStreamTimeout on client cancel")
		})
	})

	t.Run("ForwardAsChatCompletions_notifies_ratelimit_on_timeout_and_skips_on_client_cancel", func(t *testing.T) {
		t.Run("timeout_notifies_ratelimit", func(t *testing.T) {
			rl, counter := newGW01TimeoutRateLimitService(t)
			pr, pw := io.Pipe()
			defer func() { _ = pw.Close() }()
			body := &gw02TrackingCloser{Reader: pr, close: pr.Close}
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       body,
			}
			svc := &GeminiMessagesCompatService{
				cfg:              &config.Config{Gateway: config.GatewayConfig{StreamDataIntervalTimeout: 1}},
				rateLimitService: rl,
				httpUpstream:     &gw02StaticUpstreamStub{resp: resp},
			}

			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			reqBody := []byte(`{"model":"gemini-2.5-pro","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(reqBody)))

			_, err := svc.ForwardAsChatCompletions(c.Request.Context(), c, newAccount(803), reqBody)
			require.ErrorIs(t, err, streamengine.ErrStreamIntervalTimeout)
			require.True(t, body.closed.Load())
			require.Equal(t, int32(1), counter.calls.Load(), "ForwardAsChatCompletions must invoke HandleStreamTimeout once on upstream silence timeout")
		})

		t.Run("client_cancel_skips_ratelimit", func(t *testing.T) {
			rl, counter := newGW01TimeoutRateLimitService(t)
			pr, pw := io.Pipe()
			defer func() { _ = pw.Close() }()
			body := &gw02TrackingCloser{Reader: pr, close: pr.Close}
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       body,
			}
			svc := &GeminiMessagesCompatService{
				cfg:              &config.Config{Gateway: config.GatewayConfig{StreamDataIntervalTimeout: 1}},
				rateLimitService: rl,
				httpUpstream:     &gw02StaticUpstreamStub{resp: resp},
			}

			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			ctx, cancel := context.WithCancel(context.Background())
			reqBody := []byte(`{"model":"gemini-2.5-pro","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(reqBody))).WithContext(ctx)
			go func() {
				time.Sleep(50 * time.Millisecond)
				cancel()
			}()

			res, err := svc.ForwardAsChatCompletions(ctx, c, newAccount(804), reqBody)
			require.NoError(t, err)
			require.NotNil(t, res)
			require.True(t, res.ClientDisconnect)
			require.True(t, body.closed.Load())
			require.Equal(t, int32(0), counter.calls.Load(), "ForwardAsChatCompletions must NOT invoke HandleStreamTimeout on client cancel")
		})
	})
}
