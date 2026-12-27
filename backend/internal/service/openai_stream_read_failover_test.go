//go:build unit

package service

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const (
	streamReadFailoverCreated = `data: {"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}` + "\n\n"
	streamReadFailoverDelta   = `data: {"type":"response.output_text.delta","delta":"partial"}` + "\n\n"
)

var errStreamReadFailoverHTTP2 = errors.New("stream error: stream ID 5; INTERNAL_ERROR; received from peer")

func newStreamReadFailoverContext(ctx context.Context, path string) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, path, nil).WithContext(ctx)
	return c, rec
}

func newStreamReadFailoverResponse(body io.ReadCloser) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "X-Request-Id": []string{"upstream-rid"}},
		Body:       body,
	}
}

func streamReadFailoverEvents(c *gin.Context) []*OpsUpstreamErrorEvent {
	value, _ := c.Get(OpsUpstreamErrorsKey)
	events, _ := value.([]*OpsUpstreamErrorEvent)
	return events
}

// requestBodyLen >= 64 KiB keeps the role chunk buffered, as in production.
func runChatStreamReadFailover(c *gin.Context, body io.ReadCloser, keepaliveSeconds, requestBodyLen int) (*OpenAIForwardResult, error) {
	svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{
		MaxLineSize: defaultMaxLineSize, StreamKeepaliveInterval: keepaliveSeconds,
	}}}
	return svc.handleChatStreamingResponse(
		newStreamReadFailoverResponse(body), c, &Account{ID: 7, Name: "acc", Platform: PlatformOpenAI},
		"gpt-5.4", "gpt-5.4", "gpt-5.4", time.Now(), requestBodyLen,
	)
}

func runMessagesStreamReadFailover(c *gin.Context, body io.ReadCloser, keepaliveSeconds int) (*OpenAIForwardResult, error) {
	svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{
		MaxLineSize: defaultMaxLineSize, StreamKeepaliveInterval: keepaliveSeconds,
	}}}
	return svc.handleAnthropicStreamingResponse(
		newStreamReadFailoverResponse(body), c, &Account{ID: 7, Name: "acc", Platform: PlatformOpenAI},
		"claude-sonnet-4-5", "gpt-5.4", "gpt-5.4", time.Now(),
	)
}

func TestChatStreamReadErrorBeforeOutputFailsOver(t *testing.T) {
	for _, tc := range []struct {
		name      string
		payload   string
		err       error
		keepalive int
		code      string
	}{
		{"http2 reset, no event", "", errStreamReadFailoverHTTP2, 0, OpenAIUpstreamHTTP2StreamErrorCode},
		{"http2 reset, buffered role chunk", streamReadFailoverCreated, errStreamReadFailoverHTTP2, 0, OpenAIUpstreamHTTP2StreamErrorCode},
		{"http2 reset, keepalive loop", streamReadFailoverCreated, errStreamReadFailoverHTTP2, 30, OpenAIUpstreamHTTP2StreamErrorCode},
		{"unexpected EOF", streamReadFailoverCreated, io.ErrUnexpectedEOF, 0, OpenAIUpstreamStreamReadErrorCode},
		{"upstream deadline exceeded while client live", streamReadFailoverCreated, context.DeadlineExceeded, 0, OpenAIUpstreamStreamReadErrorCode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := newStreamReadFailoverContext(context.Background(), "/v1/chat/completions")

			result, err := runChatStreamReadFailover(c, &errTailReader{data: []byte(tc.payload), err: tc.err}, tc.keepalive, 70*1024)

			var failoverErr *UpstreamFailoverError
			require.ErrorAs(t, err, &failoverErr)
			require.NotNil(t, result, "retains incomplete usage estimate for issue #456 if retries exhaust")
			require.True(t, failoverErr.StreamEndedWithoutTerminal)
			require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
			require.Equal(t, tc.code, failoverErr.StreamReadErrorCode)
			require.NotEmpty(t, failoverErr.ClientMessage)
			require.Equal(t, tc.code, gjson.GetBytes(failoverErr.ResponseBody, "error.code").String())
			require.Empty(t, rec.Body.String())
			events := streamReadFailoverEvents(c)
			require.Len(t, events, 1)
			require.Equal(t, "failover", events[0].Kind)
			require.Equal(t, int64(7), events[0].AccountID)
			require.Equal(t, "upstream-rid", events[0].UpstreamRequestID)
		})
	}
}

func TestChatStreamReadErrorAfterKeepaliveOnlyFailsOver(t *testing.T) {
	c, rec := newStreamReadFailoverContext(context.Background(), "/v1/chat/completions")
	pr, pw := io.Pipe()
	go func() {
		_, _ = io.WriteString(pw, streamReadFailoverCreated)
		time.Sleep(1300 * time.Millisecond)
		_ = pw.CloseWithError(errStreamReadFailoverHTTP2)
	}()

	_, err := runChatStreamReadFailover(c, pr, 1, 70*1024)

	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, OpenAIUpstreamHTTP2StreamErrorCode, failoverErr.StreamReadErrorCode)
	require.Regexp(t, `^(:\n\n)+$`, rec.Body.String())
}

func TestChatStreamReadErrorAfterOutputIsOnlyRecorded(t *testing.T) {
	for _, keepalive := range []int{0, 30} {
		c, rec := newStreamReadFailoverContext(context.Background(), "/v1/chat/completions")

		result, err := runChatStreamReadFailover(c, &errTailReader{data: []byte(streamReadFailoverDelta), err: errStreamReadFailoverHTTP2}, keepalive, 0)

		var failoverErr *UpstreamFailoverError
		require.False(t, errors.As(err, &failoverErr))
		require.NotNil(t, result)
		code, _, ok := OpenAIUpstreamStreamReadErrorDetails(err)
		require.True(t, ok)
		require.Equal(t, OpenAIUpstreamHTTP2StreamErrorCode, code)
		require.Contains(t, rec.Body.String(), "partial")
		require.NotContains(t, rec.Body.String(), `"error"`)
		events := streamReadFailoverEvents(c)
		require.Len(t, events, 1)
		require.Equal(t, openAIStreamFailedAfterOutputKind, events[0].Kind)
	}
}

func TestChatStreamReadErrorDoesNotFailOverOnClientCancelOrLineLimit(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	t.Run("transport error after client cancel", func(t *testing.T) {
		c, rec := newStreamReadFailoverContext(canceled, "/v1/chat/completions")

		result, err := runChatStreamReadFailover(c, &errTailReader{err: errStreamReadFailoverHTTP2}, 0, 0)

		var failoverErr *UpstreamFailoverError
		require.False(t, errors.As(err, &failoverErr))
		require.NotNil(t, result)
		require.True(t, result.ClientDisconnect)
		require.Empty(t, streamReadFailoverEvents(c))
		require.Empty(t, rec.Body.String())
	})

	t.Run("local line limit", func(t *testing.T) {
		c, rec := newStreamReadFailoverContext(context.Background(), "/v1/chat/completions")

		_, err := runChatStreamReadFailover(c, &errTailReader{err: bufio.ErrTooLong}, 0, 0)

		require.ErrorIs(t, err, bufio.ErrTooLong)
		var failoverErr *UpstreamFailoverError
		require.False(t, errors.As(err, &failoverErr))
		require.Empty(t, streamReadFailoverEvents(c))
		require.Empty(t, rec.Body.String())
	})
}

func TestMessagesStreamReadErrorBeforeOutputFailsOver(t *testing.T) {
	for _, tc := range []struct {
		name      string
		err       error
		keepalive int
		code      string
	}{
		{"http2 reset", errStreamReadFailoverHTTP2, 0, OpenAIUpstreamHTTP2StreamErrorCode},
		{"http2 reset, keepalive loop", errStreamReadFailoverHTTP2, 30, OpenAIUpstreamHTTP2StreamErrorCode},
		{"unexpected EOF", io.ErrUnexpectedEOF, 0, OpenAIUpstreamStreamReadErrorCode},
		{"upstream deadline exceeded while client live", context.DeadlineExceeded, 0, OpenAIUpstreamStreamReadErrorCode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := newStreamReadFailoverContext(context.Background(), "/v1/messages")

			result, err := runMessagesStreamReadFailover(c, &errTailReader{err: tc.err}, tc.keepalive)

			var failoverErr *UpstreamFailoverError
			require.ErrorAs(t, err, &failoverErr)
			require.NotNil(t, result)
			require.True(t, failoverErr.StreamEndedWithoutTerminal)
			require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
			require.Equal(t, tc.code, failoverErr.StreamReadErrorCode)
			require.NotEmpty(t, failoverErr.ClientMessage)
			require.Equal(t, tc.code, gjson.GetBytes(failoverErr.ResponseBody, "error.code").String())
			require.Empty(t, rec.Body.String())
			require.False(t, c.Writer.Written())
			events := streamReadFailoverEvents(c)
			require.Len(t, events, 1)
			require.Equal(t, "failover", events[0].Kind)
			require.Equal(t, "upstream-rid", events[0].UpstreamRequestID)
		})
	}
}

func TestMessagesStreamReadErrorDoesNotFailOverOnOutputClientCancelOrLineLimit(t *testing.T) {
	t.Run("after output started", func(t *testing.T) {
		c, rec := newStreamReadFailoverContext(context.Background(), "/v1/messages")

		result, err := runMessagesStreamReadFailover(c, &errTailReader{data: []byte(streamReadFailoverCreated + streamReadFailoverDelta), err: errStreamReadFailoverHTTP2}, 0)

		require.Error(t, err)
		var failoverErr *UpstreamFailoverError
		require.False(t, errors.As(err, &failoverErr))
		require.NotNil(t, result)
		require.Contains(t, rec.Body.String(), "message_start")
		require.Contains(t, rec.Body.String(), "partial")
	})

	t.Run("client cancel", func(t *testing.T) {
		canceled, cancel := context.WithCancel(context.Background())
		cancel()
		c, rec := newStreamReadFailoverContext(canceled, "/v1/messages")

		result, err := runMessagesStreamReadFailover(c, &errTailReader{err: errStreamReadFailoverHTTP2}, 0)

		var failoverErr *UpstreamFailoverError
		require.False(t, errors.As(err, &failoverErr))
		require.NotNil(t, result)
		require.True(t, result.ClientDisconnect)
		require.Empty(t, streamReadFailoverEvents(c))
		require.Empty(t, rec.Body.String())
	})

	t.Run("local line limit", func(t *testing.T) {
		c, rec := newStreamReadFailoverContext(context.Background(), "/v1/messages")

		_, err := runMessagesStreamReadFailover(c, &errTailReader{err: bufio.ErrTooLong}, 0)

		require.ErrorIs(t, err, bufio.ErrTooLong)
		var failoverErr *UpstreamFailoverError
		require.False(t, errors.As(err, &failoverErr))
		require.Empty(t, streamReadFailoverEvents(c))
		require.Empty(t, rec.Body.String())
	})
}

func TestResponsesStreamReadErrorAfterOutputIsRecorded(t *testing.T) {
	for _, tc := range []struct {
		name        string
		passthrough bool
		wantContain string
	}{
		{"native", false, `"stream_read_error"`},
		{"passthrough", true, streamReadFailoverDelta},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(ctx context.Context) (*gin.Context, *httptest.ResponseRecorder, error) {
				c, rec := newStreamReadFailoverContext(ctx, "/v1/responses")
				svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
				resp := newStreamReadFailoverResponse(&errTailReader{data: []byte(streamReadFailoverDelta), err: errStreamReadFailoverHTTP2})
				account := &Account{ID: 7, Name: "acc", Platform: PlatformOpenAI}
				var err error
				if tc.passthrough {
					_, err = svc.handleStreamingResponsePassthrough(ctx, resp, c, account, time.Now(), "gpt-5.4", "gpt-5.4")
				} else {
					_, err = svc.handleStreamingResponse(ctx, resp, c, account, time.Now(), "gpt-5.4", "gpt-5.4")
				}
				return c, rec, err
			}

			c, rec, err := run(context.Background())
			require.ErrorIs(t, err, errStreamReadFailoverHTTP2)
			require.Contains(t, rec.Body.String(), streamReadFailoverDelta)
			require.Contains(t, rec.Body.String(), tc.wantContain)
			events := streamReadFailoverEvents(c)
			require.Len(t, events, 1)
			require.Equal(t, openAIStreamFailedAfterOutputKind, events[0].Kind)
			require.Equal(t, tc.passthrough, events[0].Passthrough)
			require.Equal(t, "upstream-rid", events[0].UpstreamRequestID)
			require.Contains(t, events[0].Message, "INTERNAL_ERROR")

			canceled, cancel := context.WithCancel(context.Background())
			cancel()
			c, _, err = run(canceled)
			require.Error(t, err)
			require.Empty(t, streamReadFailoverEvents(c), "client cancellation is not an upstream failure")

			// Pre-output non-cancel read error after client disconnect must not fail over or record upstream errors.
			c2, _ := newStreamReadFailoverContext(canceled, "/v1/responses")
			svc2 := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
			resp2 := newStreamReadFailoverResponse(&errTailReader{err: errStreamReadFailoverHTTP2})
			account2 := &Account{ID: 7, Name: "acc", Platform: PlatformOpenAI}
			var err2 error
			if tc.passthrough {
				_, err2 = svc2.handleStreamingResponsePassthrough(canceled, resp2, c2, account2, time.Now(), "gpt-5.4", "gpt-5.4")
			} else {
				_, err2 = svc2.handleStreamingResponse(canceled, resp2, c2, account2, time.Now(), "gpt-5.4", "gpt-5.4")
			}
			require.Error(t, err2)
			var failoverErr *UpstreamFailoverError
			require.False(t, errors.As(err2, &failoverErr))
			require.Empty(t, streamReadFailoverEvents(c2))
		})
	}
}
