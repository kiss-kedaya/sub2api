//go:build unit

package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type threadSafeSSETestRecorder struct {
	*httptest.ResponseRecorder
	mu sync.Mutex
}

func newThreadSafeSSETestRecorder() *threadSafeSSETestRecorder {
	return &threadSafeSSETestRecorder{ResponseRecorder: httptest.NewRecorder()}
}

func (r *threadSafeSSETestRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ResponseRecorder.Write(p)
}

func (r *threadSafeSSETestRecorder) WriteString(s string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ResponseRecorder.WriteString(s)
}

func (r *threadSafeSSETestRecorder) WriteHeader(code int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ResponseRecorder.WriteHeader(code)
}

func (r *threadSafeSSETestRecorder) Flush() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ResponseRecorder.Flush()
}

func (r *threadSafeSSETestRecorder) Snapshot() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ResponseRecorder.Body.String()
}

func TestResponseHandling_SendErrorEventClosesOpenEvent(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name     string
		platform string
		readErr  error
	}{
		{
			name:     "non_staged_read_error_closes_open_event",
			platform: PlatformDeepseek,
			readErr:  errors.New("read tcp: connection reset by peer"),
		},
		{
			name:     "staged_openai_read_error_closes_open_event",
			platform: PlatformOpenAI,
			readErr:  errors.New("read tcp: connection reset by peer"),
		},
		{
			name:     "non_staged_missing_terminal_eof_closes_open_event",
			platform: PlatformDeepseek,
			readErr:  nil,
		},
		{
			name:     "staged_openai_missing_terminal_eof_closes_open_event",
			platform: PlatformOpenAI,
			readErr:  nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

			// First event is complete, second event has data: line WITHOUT a trailing blank line.
			openWire := "event: response.output_text.delta\n" +
				`data: {"type":"response.output_text.delta","delta":"hello"}` + "\n\n" +
				"event: response.output_text.delta\n" +
				`data: {"type":"response.output_text.delta","delta":"world"}` + "\n"

			var body io.ReadCloser
			if tc.readErr != nil {
				body = &openAIChatStreamReadErrorCloser{
					payload: []byte(openWire),
					err:     tc.readErr,
				}
			} else {
				body = io.NopCloser(strings.NewReader(openWire))
			}

			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_open_err"}},
				Body:       body,
			}
			svc := &OpenAIGatewayService{
				cfg:           &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
				toolCorrector: NewCodexToolCorrector(),
			}
			account := &Account{ID: 11, Platform: tc.platform, Type: AccountTypeAPIKey}

			_, err := svc.handleStreamingResponse(context.Background(), resp, c, account, time.Now(), "gpt-5.4", "gpt-5.4")
			require.Error(t, err)

			wire := rec.Body.String()
			if tc.readErr != nil {
				require.Contains(t, wire, `"stream_read_error"`)
				require.Contains(t, wire, "\"delta\":\"world\"}\n\ndata: {\"type\":\"error\"",
					"sendErrorEvent must close the open SSE event before emitting the fallback error frame")
			} else {
				require.True(t, strings.HasSuffix(wire, "\n\n"),
					"missing-terminal EOF must end on a clean SSE event boundary, got %q", wire)
			}
		})
	}
}

func TestOpenAIPassthrough_AbnormalExitClosesOpenEvent(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name    string
		readErr error
	}{
		{
			name:    "stream_read_error_closes_open_event",
			readErr: errors.New("read tcp: connection reset by peer"),
		},
		{
			name:    "missing_terminal_event_closes_open_event",
			readErr: nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

			// Second event has no trailing blank line before abrupt read error / EOF.
			openWire := "event: response.output_text.delta\n" +
				`data: {"type":"response.output_text.delta","delta":"hello"}` + "\n\n" +
				"event: response.output_text.delta\n" +
				`data: {"type":"response.output_text.delta","delta":"open"}` + "\n"

			var body io.ReadCloser
			if tc.readErr != nil {
				body = &openAIChatStreamReadErrorCloser{
					payload: []byte(openWire),
					err:     tc.readErr,
				}
			} else {
				body = io.NopCloser(strings.NewReader(openWire))
			}

			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_pt_open"}},
				Body:       body,
			}
			svc := &OpenAIGatewayService{
				cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			}
			account := &Account{ID: 12, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

			_, err := svc.handleStreamingResponsePassthrough(context.Background(), resp, c, account, time.Now(), "gpt-5.4", "gpt-5.4")
			require.Error(t, err)

			wire := rec.Body.String()
			require.Contains(t, wire, `"delta":"open"`)
			require.True(t, strings.HasSuffix(wire, "\n\n"),
				"passthrough abnormal exit must close an in-progress SSE event before returning, got %q", wire)
		})
	}
}

func TestRawChatCompletions_TruncatedAndGluedSSEGuard(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("unclosed_valid_chunk_closed_before_truncation_error", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hi"}],"stream":true}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

		// Valid chunk WITHOUT trailing blank line before EOF.
		upstreamWire := `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"gpt-5.4","choices":[{"index":0,"delta":{"content":"partial"}}]}` + "\n"
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_unclosed"}},
			Body:       io.NopCloser(strings.NewReader(upstreamWire)),
		}
		svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig()}

		res, err := svc.streamRawChatCompletions(c, resp, rawChatCompletionsTestAccount(), "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, nil, time.Now(), len(body))
		require.Error(t, err)
		require.NotNil(t, res)
		code, _, ok := OpenAIUpstreamStreamReadErrorDetails(err)
		require.True(t, ok)
		require.Equal(t, OpenAIUpstreamStreamTruncatedCode, code)
		require.True(t, strings.HasSuffix(rec.Body.String(), "\n\n"),
			"open SSE event must be closed with blank line on truncation, got %q", rec.Body.String())
	})

	t.Run("truncated_json_data_line_does_not_leak_after_valid_chunk", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hi"}],"stream":true}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

		upstreamWire := strings.Join([]string{
			`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"gpt-5.4","choices":[{"index":0,"delta":{"content":"good"}}]}`,
			"",
			`event: chunk`,
			`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"gpt-5.4","choices":[{"index":0,"delta":{"content":"trunc_leak`,
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_trunc_json"}},
			Body:       io.NopCloser(strings.NewReader(upstreamWire)),
		}
		svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig()}

		_, err := svc.streamRawChatCompletions(c, resp, rawChatCompletionsTestAccount(), "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, nil, time.Now(), len(body))
		require.Error(t, err)
		wire := rec.Body.String()
		require.Contains(t, wire, `"content":"good"`)
		require.NotContains(t, wire, `event: chunk`)
		require.NotContains(t, wire, `trunc_leak`)
		require.True(t, strings.HasSuffix(wire, "\n\n"))
	})

	t.Run("truncated_first_chunk_triggers_pre_output_failover", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hi"}],"stream":true}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

		upstreamWire := `data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"con`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_first_trunc"}},
			Body:       io.NopCloser(strings.NewReader(upstreamWire)),
		}
		svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig()}

		_, err := svc.streamRawChatCompletions(c, resp, rawChatCompletionsTestAccount(), "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, nil, time.Now(), len(body))
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.False(t, c.Writer.Written(), "truncated first line must not commit response headers")
		require.Empty(t, rec.Body.String())
	})

	t.Run("glued_error_header_split_cleanly_without_leaking_corrupted_prefix", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hi"}],"stream":true}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

		upstreamWire := strings.Join([]string{
			`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"gpt-5.4","choices":[{"index":0,"delta":{"content":"good"}}]}`,
			`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"conevent: error`,
			`data: {"error":{"type":"upstream_error","message":"provider broke"}}`,
			"",
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_glued"}},
			Body:       io.NopCloser(strings.NewReader(upstreamWire)),
		}
		svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig()}

		res, err := svc.streamRawChatCompletions(c, resp, rawChatCompletionsTestAccount(), "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, nil, time.Now(), len(body))
		require.Error(t, err)
		require.NotNil(t, res)
		require.True(t, res.NonBillableUpstreamError)

		wire := rec.Body.String()
		require.Contains(t, wire, `"content":"good"}}]`+"}\n\nevent: error\n"+`data: {"error":{"type":"upstream_error","message":"provider broke"}}`+"\n\n")
		require.NotContains(t, wire, `conevent: error`)
	})

	t.Run("glued_error_header_at_eof_does_not_leak_orphan_header", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hi"}],"stream":true}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

		upstreamWire := strings.Join([]string{
			`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"gpt-5.4","choices":[{"index":0,"delta":{"content":"good"}}]}`,
			"",
			`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"conevent: error`,
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_glued_eof"}},
			Body:       io.NopCloser(strings.NewReader(upstreamWire)),
		}
		svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig()}

		_, err := svc.streamRawChatCompletions(c, resp, rawChatCompletionsTestAccount(), "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, nil, time.Now(), len(body))
		require.Error(t, err)
		wire := rec.Body.String()
		require.Contains(t, wire, `"content":"good"`)
		require.NotContains(t, wire, `event: error`)
		require.NotContains(t, wire, `conevent`)
		require.True(t, strings.HasSuffix(wire, "\n\n"))
	})

	t.Run("valid_json_mentioning_event_error_passes_intact", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hi"}],"stream":true}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

		upstreamWire := strings.Join([]string{
			`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"gpt-5.4","choices":[{"index":0,"delta":{"content":"example: event: error"},"finish_reason":"stop"}]}`,
			"",
			`data: [DONE]`,
			"",
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_literal"}},
			Body:       io.NopCloser(strings.NewReader(upstreamWire)),
		}
		svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig()}

		res, err := svc.streamRawChatCompletions(c, resp, rawChatCompletionsTestAccount(), "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, nil, time.Now(), len(body))
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Contains(t, rec.Body.String(), `"content":"example: event: error"`)
		require.Contains(t, rec.Body.String(), "data: [DONE]")
	})
}

func TestRawChatCompletions_MidStreamKeepaliveAndIntervalTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("keepalive_emits_only_after_output_and_never_splits_open_event", func(t *testing.T) {
		rec := newThreadSafeSSETestRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

		pr, pw := io.Pipe()
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_ka"}},
			Body:       pr,
		}
		cfg := rawChatCompletionsTestConfig()
		cfg.Gateway.StreamKeepaliveInterval = 1
		svc := &OpenAIGatewayService{cfg: cfg}

		errCh := make(chan error, 1)
		go func() {
			_, err := svc.streamRawChatCompletions(c, resp, rawChatCompletionsTestAccount(), "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, nil, time.Now(), 0)
			errCh <- err
		}()

		// Stay silent before first output for >1s: mid-stream keepalive must NOT commit headers early.
		time.Sleep(1150 * time.Millisecond)
		require.Empty(t, rec.Snapshot(), "mid-stream keepalive must not emit before clientOutputStarted")

		// Send first chunk WITHOUT blank line (open event), pause >1s: must NOT inject keepalive mid-event.
		_, err := io.WriteString(pw, `data: {"id":"chatcmpl_ka","choices":[{"index":0,"delta":{"content":"a"}}]}`+"\n")
		require.NoError(t, err)
		time.Sleep(1150 * time.Millisecond)
		require.NotContains(t, rec.Snapshot(), ": keepalive", "keepalive must never split an open SSE event")

		// Close event with blank line and stay idle >1s: keepalive MUST now be emitted.
		_, err = io.WriteString(pw, "\n")
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			return strings.Contains(rec.Snapshot(), ": keepalive\n\n")
		}, 2500*time.Millisecond, 50*time.Millisecond, "expected mid-stream keepalive after idle event boundary")

		_, err = io.WriteString(pw, `data: {"id":"chatcmpl_ka","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
		require.NoError(t, err)
		require.NoError(t, pw.Close())

		require.NoError(t, <-errCh)
		wire := rec.Snapshot()
		require.Contains(t, wire, `"content":"a"}}]`+"}\n\n: keepalive\n\n")
	})

	t.Run("interval_timeout_after_output_closes_open_event_and_returns_typed_error", func(t *testing.T) {
		rec := newThreadSafeSSETestRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_idle"}},
			Body:       pr,
		}
		cfg := rawChatCompletionsTestConfig()
		cfg.Gateway.StreamDataIntervalTimeout = 1
		svc := &OpenAIGatewayService{cfg: cfg}

		errCh := make(chan error, 1)
		go func() {
			_, err := svc.streamRawChatCompletions(c, resp, rawChatCompletionsTestAccount(), "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, nil, time.Now(), 0)
			errCh <- err
		}()

		// Send one valid chunk without blank line, then hang.
		_, err := io.WriteString(pw, `data: {"id":"chatcmpl_idle","choices":[{"index":0,"delta":{"content":"hang"}}]}`+"\n")
		require.NoError(t, err)

		select {
		case err = <-errCh:
		case <-time.After(4 * time.Second):
			t.Fatal("streamRawChatCompletions did not enforce StreamDataIntervalTimeout")
		}
		require.Error(t, err)
		code, _, ok := OpenAIUpstreamStreamReadErrorDetails(err)
		require.True(t, ok)
		require.Equal(t, OpenAIUpstreamStreamReadErrorCode, code)
		require.True(t, strings.HasSuffix(rec.Snapshot(), "\n\n"),
			"interval timeout must close open event cleanly, got %q", rec.Snapshot())
	})

	t.Run("interval_timeout_before_output_triggers_failover", func(t *testing.T) {
		rec := newThreadSafeSSETestRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_idle_pre"}},
			Body:       pr,
		}
		cfg := rawChatCompletionsTestConfig()
		cfg.Gateway.StreamDataIntervalTimeout = 1
		svc := &OpenAIGatewayService{cfg: cfg}

		_, err := svc.streamRawChatCompletions(c, resp, rawChatCompletionsTestAccount(), "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, nil, time.Now(), 0)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.False(t, c.Writer.Written())
		require.Empty(t, rec.Snapshot())
	})

	t.Run("deepseek_silence_limit_overrides_shorter_stream_interval", func(t *testing.T) {
		cfg := rawChatCompletionsTestConfig()
		cfg.Gateway.StreamDataIntervalTimeout = 180

		dsAccount := rawChatCompletionsTestAccount()
		dsAccount.Platform = PlatformDeepseek
		require.Equal(t, deepSeekStreamSilenceLimit, resolveOpenAIRawChatStreamIntervalTimeout(cfg, dsAccount, nil))

		// OpenAI account still uses configured 180s.
		oaiAccount := rawChatCompletionsTestAccount()
		require.Equal(t, 180*time.Second, resolveOpenAIRawChatStreamIntervalTimeout(cfg, oaiAccount, nil))

		// When StreamDataIntervalTimeout is 0, interval remains disabled.
		zeroCfg := rawChatCompletionsTestConfig()
		require.Zero(t, resolveOpenAIRawChatStreamIntervalTimeout(zeroCfg, dsAccount, nil))
	})

	t.Run("completed_stream_hanging_before_eof_succeeds_on_interval_tick", func(t *testing.T) {
		rec := newThreadSafeSSETestRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_done_hang"}},
			Body:       pr,
		}
		cfg := rawChatCompletionsTestConfig()
		cfg.Gateway.StreamDataIntervalTimeout = 1
		svc := &OpenAIGatewayService{cfg: cfg}

		type outcome struct {
			res *OpenAIForwardResult
			err error
		}
		outCh := make(chan outcome, 1)
		go func() {
			res, err := svc.streamRawChatCompletions(c, resp, rawChatCompletionsTestAccount(), "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, nil, time.Now(), 0)
			outCh <- outcome{res: res, err: err}
		}()

		_, err := io.WriteString(pw,
			`data: {"id":"chatcmpl_done","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\n"+
				`data: {"id":"chatcmpl_done","choices":[],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`+"\n\n"+
				"data: [DONE]\n\n",
		)
		require.NoError(t, err)

		select {
		case out := <-outCh:
			require.NoError(t, out.err)
			require.NotNil(t, out.res)
			require.Equal(t, 5, out.res.Usage.InputTokens)
			require.Equal(t, 2, out.res.Usage.OutputTokens)
		case <-time.After(4 * time.Second):
			t.Fatal("completed stream with open socket did not finish on interval tick")
		}
	})
}
