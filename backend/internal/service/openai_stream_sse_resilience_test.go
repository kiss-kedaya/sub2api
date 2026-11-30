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
				require.True(t, strings.HasSuffix(wire, "\"delta\":\"world\"}\n\n"),
					"missing-terminal EOF must close and deliver the final Responses delta, got %q", wire)
			}
		})
	}

	t.Run("non_staged_send_error_event_reports_text_only_when_buffered_commit_succeeds", func(t *testing.T) {
		for _, failFirstCommit := range []bool{false, true} {
			name := "commit_succeeds"
			if failFirstCommit {
				name = "commit_fails"
			}
			t.Run(name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				reporter := &recordingStreamOutcomeReporter{}
				SetStreamOutcomeReporter(c, reporter)

				// Reasoning event completes first; next event is the first text delta
				// WITHOUT a trailing blank line before a read error.
				openWire := "event: response.reasoning_summary_text.delta\n" +
					`data: {"type":"response.reasoning_summary_text.delta","delta":"thinking"}` + "\n\n" +
					"event: response.output_text.delta\n" +
					`data: {"type":"response.output_text.delta","delta":"answer"}` + "\n"

				if failFirstCommit {
					c.Writer = &failOnSubstringGinWriter{
						ResponseWriter: c.Writer,
						failSubstring:  `"delta":"answer"`,
					}
				}

				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_nonstaged_text"}},
					Body: &openAIChatStreamReadErrorCloser{
						payload: []byte(openWire),
						err:     errors.New("read tcp: connection reset by peer"),
					},
				}
				svc := &OpenAIGatewayService{
					cfg:           &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
					toolCorrector: NewCodexToolCorrector(),
				}
				account := &Account{ID: 19, Platform: PlatformDeepseek, Type: AccountTypeAPIKey}

				_, err := svc.handleStreamingResponse(context.Background(), resp, c, account, time.Now(), "deepseek-chat", "deepseek-chat")
				require.Error(t, err)
				if failFirstCommit {
					require.False(t, reporter.sawTextDelta, "text must not be reported when buffered commit fails")
				} else {
					require.True(t, reporter.sawTextDelta, "text delivered before fallback error must be reported on non-staged path")
					require.Equal(t, "failed", reporter.terminal)
				}
			})
		}
	})
}

type recordingStreamOutcomeReporter struct {
	sawTextDelta bool
	terminal     string
}

func (r *recordingStreamOutcomeReporter) EnableDirectStreamOutcome() bool { return true }
func (r *recordingStreamOutcomeReporter) DisableDirectStreamOutcome()     {}
func (r *recordingStreamOutcomeReporter) MarkStreamTextDelta()            { r.sawTextDelta = true }
func (r *recordingStreamOutcomeReporter) ReportStreamTerminal(t string)   { r.terminal = t }

type failOnSubstringGinWriter struct {
	gin.ResponseWriter
	failSubstring string
}

func (w *failOnSubstringGinWriter) Write(p []byte) (int, error) {
	if strings.Contains(string(p), w.failSubstring) {
		return 0, errors.New("client write failed")
	}
	return w.ResponseWriter.Write(p)
}

func (w *failOnSubstringGinWriter) WriteString(s string) (int, error) {
	if strings.Contains(s, w.failSubstring) {
		return 0, errors.New("client write failed")
	}
	return w.ResponseWriter.WriteString(s)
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

	t.Run("oversized_incomplete_event_is_discarded_while_large_valid_chunk_passes", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hi"}],"stream":true}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

		largeValidText := strings.Repeat("v", rawCCSSEEventBufferCap+2048)
		largeBrokenText := strings.Repeat("x", rawCCSSEEventBufferCap+2048)
		upstreamWire := strings.Join([]string{
			`data: {"id":"chatcmpl_big","object":"chat.completion.chunk","model":"gpt-5.4","choices":[{"index":0,"delta":{"content":"` + largeValidText + `"}}]}`,
			"",
			`event: chunk`,
			`data: {"id":"chatcmpl_big","choices":[{"index":0,"delta":{"content":"` + largeBrokenText,
			"",
			`data: [DONE]`,
			"",
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_overflow_incomplete"}},
			Body:       io.NopCloser(strings.NewReader(upstreamWire)),
		}
		svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig()}

		_, err := svc.streamRawChatCompletions(c, resp, rawChatCompletionsTestAccount(), "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, nil, time.Now(), len(body))
		require.Error(t, err, "buffer overflow must return a stream error even if [DONE] follows")
		wire := rec.Body.String()
		require.Contains(t, wire, largeValidText, "large valid single-line chunk must keep the direct write path")
		require.NotContains(t, wire, `event: chunk`, "buffered header of overflowing incomplete event must be discarded")
		require.NotContains(t, wire, largeBrokenText[:128], "overflowing incomplete data line must never leak onto the wire")
		require.NotContains(t, wire, `[DONE]`, "stream must stop on overflow instead of forwarding trailing [DONE]")
		require.True(t, strings.HasSuffix(wire, "\n\n"))
	})

	t.Run("grok_refusal_write_error_marks_client_disconnect_and_keeps_settlement", func(t *testing.T) {
		body := []byte(`{"model":"grok-4.7","messages":[{"role":"user","content":"hi"}],"stream":true}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
		reporter := &recordingStreamOutcomeReporter{}
		SetStreamOutcomeReporter(c, reporter)
		c.Writer = &failOnSubstringGinWriter{
			ResponseWriter: c.Writer,
			failSubstring:  "response.failed",
		}

		upstreamWire := "event: response.failed\n" +
			`data: {"type":"response.failed","response":{"id":"resp_fail_write","status":"failed","error":{"status_code":403,"type":"upstream_error","message":"I'm sorry, I can't help with that request."},"usage":{"input_tokens":8,"output_tokens":1}}}` + "\n\n"
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_grok_werr"}},
			Body:       io.NopCloser(strings.NewReader(upstreamWire)),
		}
		svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig()}
		grokAccount := &Account{ID: 22, Platform: PlatformGrok, Type: AccountTypeOAuth}

		res, err := svc.streamRawChatCompletions(c, resp, grokAccount, "grok-4.7", "grok-4.7", "grok-4.7", nil, nil, time.Now(), len(body))
		require.Error(t, err)
		require.NotNil(t, res)
		require.True(t, res.ClientDisconnect, "failed refusal write must mark ClientDisconnect")
		require.True(t, IsGrokModerationRefusalFailure(PlatformGrok, nil, err), "refusal error must be preserved for settlement")
		require.Equal(t, 8, res.Usage.InputTokens)
		require.Equal(t, 1, res.Usage.OutputTokens)
		require.NotEqual(t, "failed", reporter.terminal, "failed write must not mark refusal frame delivered")
	})

	t.Run("metadata_id_before_event_error_is_preserved", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hi"}],"stream":true}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

		upstreamWire := strings.Join([]string{
			`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"gpt-5.4","choices":[{"index":0,"delta":{"content":"good"}}]}`,
			"",
			`id: 42`,
			`event: error`,
			`data: {"error":{"type":"upstream_error","message":"provider broke"}}`,
			"",
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_id_meta"}},
			Body:       io.NopCloser(strings.NewReader(upstreamWire)),
		}
		svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig()}

		res, err := svc.streamRawChatCompletions(c, resp, rawChatCompletionsTestAccount(), "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, nil, time.Now(), len(body))
		require.Error(t, err)
		require.NotNil(t, res)
		require.True(t, res.NonBillableUpstreamError)
		wire := rec.Body.String()
		require.Contains(t, wire, "\n\nid: 42\nevent: error\ndata: {\"error\":{\"type\":\"upstream_error\",\"message\":\"provider broke\"}}\n\n")
	})

	t.Run("grok_multiline_data_refusal_is_classified_and_preserved", func(t *testing.T) {
		for _, afterOutput := range []bool{false, true} {
			name := "before_output"
			if afterOutput {
				name = "after_output"
			}
			t.Run(name, func(t *testing.T) {
				body := []byte(`{"model":"grok-4.7","messages":[{"role":"user","content":"hi"}],"stream":true}`)
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

				splitFrame := "event: response.failed\n" +
					`data: {"type":"response.failed","response":{"id":"resp_split","status":"failed","error":{"status_code":403,` + "\n" +
					`data: "type":"upstream_error","message":"I'm sorry, I can't help with that request."},"usage":{"input_tokens":8,"output_tokens":1}}}` + "\n\n"
				upstreamWire := splitFrame
				if afterOutput {
					upstreamWire = `data: {"id":"chatcmpl_partial","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":null}]}` + "\n\n" + splitFrame
				}
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_grok_split"}},
					Body:       io.NopCloser(strings.NewReader(upstreamWire)),
				}
				svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig()}
				grokAccount := &Account{ID: 21, Platform: PlatformGrok, Type: AccountTypeOAuth}

				res, err := svc.streamRawChatCompletions(c, resp, grokAccount, "grok-4.7", "grok-4.7", "grok-4.7", nil, nil, time.Now(), len(body))
				require.Error(t, err)
				require.NotNil(t, res)
				require.True(t, IsGrokModerationRefusalFailure(PlatformGrok, nil, err), "joined multi-line data refusal must trigger Grok moderation settlement")
				require.Equal(t, http.StatusOK, rec.Code)
				require.Equal(t, upstreamWire, rec.Body.String())
				require.Equal(t, 8, res.Usage.InputTokens)
				require.Equal(t, 1, res.Usage.OutputTokens)
			})
		}
	})
}

func TestRawChatCompletions_MidStreamKeepaliveAndIntervalTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("keepalive_emits_only_after_output_and_never_splits_open_event", func(t *testing.T) {
		rec := newThreadSafeSSETestRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

		pr, pw := io.Pipe()
		t.Cleanup(func() {
			_ = pw.Close()
			_ = pr.Close()
		})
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
		for _, withBlankLine := range []bool{true, false} {
			name := "with_blank_line"
			if !withBlankLine {
				name = "without_blank_line"
			}
			t.Run(name, func(t *testing.T) {
				rec := newThreadSafeSSETestRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

				pr, pw := io.Pipe()
				t.Cleanup(func() {
					_ = pw.Close()
					_ = pr.Close()
				})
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

				doneTrailer := "data: [DONE]\n"
				if withBlankLine {
					doneTrailer = "data: [DONE]\n\n"
				}
				_, err := io.WriteString(pw,
					`data: {"id":"chatcmpl_done","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\n"+
						`data: {"id":"chatcmpl_done","choices":[],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`+"\n\n"+
						doneTrailer,
				)
				require.NoError(t, err)

				select {
				case out := <-outCh:
					require.NoError(t, out.err)
					require.NotNil(t, out.res)
					require.Equal(t, 5, out.res.Usage.InputTokens)
					require.Equal(t, 2, out.res.Usage.OutputTokens)
					wire := rec.Snapshot()
					require.True(t, strings.HasSuffix(wire, "data: [DONE]\n\n"),
						"hanging terminal event must end with exactly one blank line, got %q", wire)
					require.False(t, strings.HasSuffix(wire, "data: [DONE]\n\n\n"),
						"already terminated [DONE] must not gain an extra blank line, got %q", wire)
				case <-time.After(4 * time.Second):
					t.Fatal("completed stream with open socket did not finish on interval tick")
				}
			})
		}
	})

	t.Run("deepseek_silence_body_keeps_wait_limit_classification_when_interval_configured", func(t *testing.T) {
		origLimit := deepSeekStreamSilenceLimit
		deepSeekStreamSilenceLimit = 100 * time.Millisecond
		t.Cleanup(func() { deepSeekStreamSilenceLimit = origLimit })

		rec := newThreadSafeSSETestRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

		pr, pw := io.Pipe()
		t.Cleanup(func() {
			_ = pw.Close()
			_ = pr.Close()
		})
		ctx, cancel := context.WithCancelCause(context.Background())
		t.Cleanup(func() { cancel(nil) })

		onLimitCalled := false
		silenceBody := newOpenAIStreamSilenceBody(ctx, cancel, pr, func() {
			onLimitCalled = true
		}, true)
		t.Cleanup(func() { _ = silenceBody.Close() })

		cfg := rawChatCompletionsTestConfig()
		cfg.Gateway.StreamDataIntervalTimeout = 1
		dsAccount := rawChatCompletionsTestAccount()
		dsAccount.Platform = PlatformDeepseek
		require.Zero(t, resolveOpenAIRawChatStreamIntervalTimeout(cfg, dsAccount, silenceBody),
			"silence-guarded body must own the single wait-limit timer")

		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_ds_silence"}},
			Body:       silenceBody,
		}
		svc := &OpenAIGatewayService{cfg: cfg}

		res, err := svc.streamRawChatCompletions(c, resp, dsAccount, "deepseek-reasoner", "deepseek-reasoner", "deepseek-reasoner", nil, nil, time.Now(), 0)
		require.Error(t, err)
		require.NotNil(t, res)
		require.True(t, onLimitCalled, "wait-limit callback must fire")
		require.True(t, res.NonBillableUpstreamError, "silence expiry must stay non-billable")
		require.ErrorIs(t, err, errOpenAIUpstreamWaitLimit)
		var failover *UpstreamFailoverError
		require.ErrorAs(t, err, &failover)
		require.Equal(t, NextAccountStop, failover.NextAccountAction, "silence expiry must never trigger account retry")
		require.Contains(t, rec.Snapshot(), "Upstream did not respond in time")
	})
}
