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
	"github.com/tidwall/gjson"
)

// flushObservingRecorder wraps httptest.ResponseRecorder to record every
// flushed chunk in order without data races across test assertions.
type flushObservingRecorder struct {
	*httptest.ResponseRecorder
	mu        sync.Mutex
	flushed   int
	chunks    chan string
	failAfter int // if > 0, fail writes once flushed reaches failAfter
}

func newFlushObservingRecorder() *flushObservingRecorder {
	return &flushObservingRecorder{
		ResponseRecorder: httptest.NewRecorder(),
		chunks:           make(chan string, 64),
	}
}

func (r *flushObservingRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	fail := r.failAfter > 0 && r.flushed >= r.failAfter
	r.mu.Unlock()
	if fail {
		return 0, errors.New("client connection reset")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ResponseRecorder.Write(p)
}

func (r *flushObservingRecorder) WriteString(s string) (int, error) {
	return r.Write([]byte(s))
}

func (r *flushObservingRecorder) Flush() {
	r.mu.Lock()
	r.ResponseRecorder.Flush()
	raw := r.Body.String()
	delta := raw[r.flushed:]
	r.flushed = len(raw)
	r.mu.Unlock()
	if delta != "" {
		select {
		case r.chunks <- delta:
		default:
		}
	}
}

func (r *flushObservingRecorder) bodyString() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.Body.String()
}

func newFlushObservingGinContext() (*gin.Context, *flushObservingRecorder) {
	gin.SetMode(gin.TestMode)
	rec := newFlushObservingRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse", nil)
	return c, rec
}

func TestGeminiBridgeStreamKeepalive_DelayedFirstOutputWithUpstreamPings(t *testing.T) {
	pr, pw := io.Pipe()
	c, rec := newFlushObservingGinContext()
	svc := &GeminiMessagesCompatService{}

	keepaliveInterval := 40 * time.Millisecond
	allowFirstToken := make(chan struct{})
	firstTokenSentAt := make(chan time.Time, 1)

	go func() {
		defer func() { _ = pw.Close() }()
		pingTicker := time.NewTicker(15 * time.Millisecond)
		defer pingTicker.Stop()
	waitLoop:
		for {
			select {
			case <-allowFirstToken:
				break waitLoop
			case <-pingTicker.C:
				if _, err := io.WriteString(pw, ": PING\n\n"); err != nil {
					return
				}
			}
		}
		firstTokenSentAt <- time.Now()
		_, _ = io.WriteString(pw,
			"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"},\"finish_reason\":null}]}\n\n"+
				"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"+
				"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":120,\"completion_tokens\":34,\"total_tokens\":154}}\n\n"+
				"data: [DONE]\n\n",
		)
	}()

	start := time.Now()
	type pipeOut struct {
		res            *ForwardResult
		outputTokens   int
		hasFinalOutput bool
		err            error
	}
	done := make(chan pipeOut, 1)
	go func() {
		res, outTok, hasFinal, err := svc.pipeOpenAIStreamAsGemini(
			context.Background(), c, pr, "gemini-2.5-flash", APIProtocolChatCompletions, start, false, nil, keepaliveInterval,
		)
		done <- pipeOut{res: res, outputTokens: outTok, hasFinalOutput: hasFinal, err: err}
	}()

	// Must receive at least 2 flushed keepalive frames BEFORE upstream emits
	// any real token, even though upstream sends ": PING" every 15ms (< 40ms).
	keepalives := 0
	deadline := time.After(2 * time.Second)
	for keepalives < 2 {
		select {
		case chunk := <-rec.chunks:
			require.Equal(t, geminiNativeSSEKeepaliveFrame, chunk)
			keepalives++
		case <-deadline:
			t.Fatalf("timed out waiting for keepalive chunks; got %d", keepalives)
		}
	}
	close(allowFirstToken)
	sentAt := <-firstTokenSentAt

	var out pipeOut
	select {
	case out = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pipeOpenAIStreamAsGemini to finish")
	}

	require.NoError(t, out.err)
	require.NotNil(t, out.res)
	require.True(t, out.hasFinalOutput)
	require.NotNil(t, out.res.FirstTokenMs)
	// FirstTokenMs must reflect actual first content, never the earlier keepalive comments.
	minExpectedFirstTokenMs := int(sentAt.Sub(start).Milliseconds()) - 5
	if minExpectedFirstTokenMs < 0 {
		minExpectedFirstTokenMs = 0
	}
	require.GreaterOrEqual(t, *out.res.FirstTokenMs, minExpectedFirstTokenMs)
	require.Equal(t, 120, out.res.Usage.InputTokens)
	require.Equal(t, 34, out.res.Usage.OutputTokens)
	require.Equal(t, "no", rec.Header().Get("X-Accel-Buffering"))

	require.NotContains(t, rec.bodyString(), ":\n\n")
	var texts []string
	var final []byte
	forEachOpenAISSEDataPayload(rec.bodyString(), func(data []byte) {
		if txt := gjson.GetBytes(data, "candidates.0.content.parts.0.text").String(); txt != "" {
			texts = append(texts, txt)
		}
		final = data
	})
	require.Equal(t, []string{"hello"}, texts)
	require.Equal(t, "STOP", gjson.GetBytes(final, "candidates.0.finishReason").String())
	require.Equal(t, int64(120), gjson.GetBytes(final, "usageMetadata.promptTokenCount").Int())
	require.Equal(t, int64(34), gjson.GetBytes(final, "usageMetadata.candidatesTokenCount").Int())
}

func TestGeminiBridgeStreamKeepalive_MidStreamIdle(t *testing.T) {
	protocols := []string{APIProtocolChatCompletions, APIProtocolResponses}
	for _, protocol := range protocols {
		t.Run(protocol, func(t *testing.T) {
			pr, pw := io.Pipe()
			c, rec := newFlushObservingGinContext()
			svc := &GeminiMessagesCompatService{}
			keepaliveInterval := 40 * time.Millisecond
			allowSecondChunk := make(chan struct{})

			go func() {
				defer func() { _ = pw.Close() }()
				if protocol == APIProtocolChatCompletions {
					_, _ = io.WriteString(pw, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"part1\"},\"finish_reason\":null}]}\n\n")
				} else {
					_, _ = io.WriteString(pw, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"content_index\":0,\"delta\":\"part1\"}\n\n")
				}
				pingTicker := time.NewTicker(15 * time.Millisecond)
				defer pingTicker.Stop()
			idleLoop:
				for {
					select {
					case <-allowSecondChunk:
						break idleLoop
					case <-pingTicker.C:
						if _, err := io.WriteString(pw, ": PING\n\n"); err != nil {
							return
						}
					}
				}
				if protocol == APIProtocolChatCompletions {
					_, _ = io.WriteString(pw,
						"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"part2\"},\"finish_reason\":null}]}\n\n"+
							"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"+
							"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":80,\"completion_tokens\":20,\"total_tokens\":100}}\n\n"+
							"data: [DONE]\n\n",
					)
				} else {
					_, _ = io.WriteString(pw,
						"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"content_index\":0,\"delta\":\"part2\"}\n\n"+
							"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":80,\"output_tokens\":20,\"total_tokens\":100}}}\n\n",
					)
				}
			}()

			done := make(chan struct {
				res *ForwardResult
				err error
			}, 1)
			go func() {
				res, _, _, err := svc.pipeOpenAIStreamAsGemini(
					context.Background(), c, pr, "gemini-2.5-flash", protocol, time.Now(), false, nil, keepaliveInterval,
				)
				done <- struct {
					res *ForwardResult
					err error
				}{res: res, err: err}
			}()

			// Wait for chunk 1, then observe a flushed keepalive during mid-stream idle.
			sawPart1 := false
			sawMidKeepalive := false
			deadline := time.After(2 * time.Second)
			for !sawMidKeepalive {
				select {
				case chunk := <-rec.chunks:
					if strings.Contains(chunk, `"part1"`) {
						sawPart1 = true
					} else if sawPart1 && chunk == geminiNativeSSEKeepaliveFrame {
						sawMidKeepalive = true
					}
				case <-deadline:
					t.Fatalf("timed out waiting for mid-stream keepalive (sawPart1=%v)", sawPart1)
				}
			}
			close(allowSecondChunk)

			var out struct {
				res *ForwardResult
				err error
			}
			select {
			case out = <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for stream completion")
			}
			require.NoError(t, out.err)
			require.Equal(t, 80, out.res.Usage.InputTokens)
			require.Equal(t, 20, out.res.Usage.OutputTokens)

			require.NotContains(t, rec.bodyString(), ":\n\n")
			var got bytes.Buffer
			var final []byte
			forEachOpenAISSEDataPayload(rec.bodyString(), func(data []byte) {
				_, _ = got.WriteString(gjson.GetBytes(data, "candidates.0.content.parts.0.text").String())
				final = data
			})
			require.Equal(t, "part1part2", got.String())
			require.Equal(t, "STOP", gjson.GetBytes(final, "candidates.0.finishReason").String())
		})
	}
}

func TestGeminiBridgeStreamKeepalive_ForwardNativeEndToEndAndPreSSE429(t *testing.T) {
	t.Run("forward_native_wires_stream_keepalive_interval_and_records_final_usage", func(t *testing.T) {
		pr, pw := io.Pipe()
		allowToken := make(chan struct{})
		svc := &GeminiMessagesCompatService{
			cfg: &config.Config{
				Gateway: config.GatewayConfig{
					StreamKeepaliveInterval: 1,
				},
			},
			httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) {
				go func() {
					defer func() { _ = pw.Close() }()
					pingTicker := time.NewTicker(200 * time.Millisecond)
					defer pingTicker.Stop()
				pingLoop:
					for {
						select {
						case <-allowToken:
							break pingLoop
						case <-pingTicker.C:
							if _, err := io.WriteString(pw, ": PING\n\n"); err != nil {
								return
							}
						}
					}
					_, _ = io.WriteString(pw,
						"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ready\"},\"finish_reason\":null}]}\n\n"+
							"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"+
							"data: {\"choices\":[],\"usage\":"+geminiBridgeChatUsage+"}\n\n"+
							"data: [DONE]\n\n",
					)
				}()
				return &http.Response{
					StatusCode: http.StatusOK,
					Header: http.Header{
						"Content-Type": {"text/event-stream; charset=utf-8"},
						"X-Request-Id": {"keepalive-upstream-id"},
					},
					Body: pr,
				}, nil
			}},
		}

		c, rec := newFlushObservingGinContext()
		done := make(chan struct {
			res *ForwardResult
			err error
		}, 1)
		go func() {
			res, err := svc.ForwardNative(
				context.Background(), c, geminiBridgeAccount(APIProtocolChatCompletions),
				"gemini-2.5-flash", "streamGenerateContent", true, []byte(geminiBridgeRequest),
			)
			done <- struct {
				res *ForwardResult
				err error
			}{res: res, err: err}
		}()

		select {
		case chunk := <-rec.chunks:
			require.Equal(t, geminiNativeSSEKeepaliveFrame, chunk)
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for 1s configured keepalive frame")
		}
		close(allowToken)

		var out struct {
			res *ForwardResult
			err error
		}
		select {
		case out = <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for ForwardNative completion")
		}
		require.NoError(t, out.err)
		require.NotNil(t, out.res)
		require.Equal(t, http.StatusOK, rec.Code)
		require.NotNil(t, out.res.FirstTokenMs)
		require.GreaterOrEqual(t, *out.res.FirstTokenMs, 900)
		require.Equal(t, ClaudeUsage{InputTokens: 300, OutputTokens: 50, CacheReadInputTokens: 600, CacheCreationInputTokens: 100}, out.res.Usage)
	})

	t.Run("preserves_http_429_and_error_body_before_sse_headers", func(t *testing.T) {
		svc := &GeminiMessagesCompatService{
			cfg: &config.Config{
				Gateway: config.GatewayConfig{
					StreamKeepaliveInterval: 1,
				},
			},
			httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"rate limit exceeded upstream"}}`)),
				}, nil
			}},
		}

		c, rec := newFlushObservingGinContext()
		res, err := svc.ForwardNative(
			context.Background(), c, geminiBridgeAccount(APIProtocolChatCompletions),
			"gemini-2.5-flash", "streamGenerateContent", true, []byte(geminiBridgeRequest),
		)
		require.Error(t, err)
		require.Nil(t, res)
		require.Equal(t, http.StatusTooManyRequests, rec.Code)
		require.NotContains(t, rec.bodyString(), ":\n\n")
		require.NotContains(t, rec.bodyString(), geminiNativeSSEKeepaliveFrame)
		require.Equal(t, int64(http.StatusTooManyRequests), gjson.Get(rec.bodyString(), "error.code").Int())
		require.Contains(t, gjson.Get(rec.bodyString(), "error.message").String(), "rate limit exceeded upstream")
	})

	t.Run("non_sse_200_response_does_not_enable_sse_keepalive", func(t *testing.T) {
		require.False(t, isGeminiBridgeUpstreamSSEResponse(nil))
		require.False(t, isGeminiBridgeUpstreamSSEResponse(&http.Response{
			StatusCode: http.StatusTooManyRequests,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
		}))
		require.False(t, isGeminiBridgeUpstreamSSEResponse(&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
		}))
		require.True(t, isGeminiBridgeUpstreamSSEResponse(&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream; charset=utf-8"}},
		}))
		require.True(t, isGeminiBridgeUpstreamSSEResponse(&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
		}))
	})

	t.Run("client_write_failure_during_keepalive_marks_disconnect", func(t *testing.T) {
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		c, rec := newFlushObservingGinContext()
		rec.failAfter = 1 // fail after first keepalive flush
		svc := &GeminiMessagesCompatService{}

		res, _, _, err := svc.pipeOpenAIStreamAsGemini(
			context.Background(), c, pr, "gemini-2.5-flash", APIProtocolChatCompletions, time.Now(), false, nil, 30*time.Millisecond,
		)
		require.Error(t, err)
		require.NotNil(t, res)
		require.True(t, res.ClientDisconnect)
		require.Nil(t, res.FirstTokenMs)
	})
}
