//go:build unit

package service

import (
	"context"
	"encoding/json"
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

type gw01TrackingCloser struct {
	io.Reader
	closed atomic.Bool
	close  func() error
}

func (c *gw01TrackingCloser) Close() error {
	c.closed.Store(true)
	if c.close != nil {
		return c.close()
	}
	return nil
}

type gw01PanickingReader struct{}

func (gw01PanickingReader) Read([]byte) (int, error) {
	panic("gw01 simulated passthrough SSE reader panic")
}

func newGW01TimeoutRateLimitService(t *testing.T) (*RateLimitService, *batch4TimeoutCounterStub) {
	t.Helper()
	enabledSettingsJSON, err := json.Marshal(StreamTimeoutSettings{
		Enabled:                true,
		Action:                 StreamTimeoutActionTempUnsched,
		ThresholdCount:         5,
		ThresholdWindowMinutes: 5,
		TempUnschedMinutes:     5,
	})
	require.NoError(t, err)

	counter := &batch4TimeoutCounterStub{}
	settingRepo := &stubSettingsMapRepo{values: map[string]string{
		SettingKeyStreamTimeoutSettings: string(enabledSettingsJSON),
	}}
	rl := NewRateLimitService(nil, nil, nil, nil, nil)
	rl.SetSettingService(NewSettingService(settingRepo, nil))
	rl.SetTimeoutCounterCache(counter)
	return rl, counter
}

func TestOpenAIPassthroughStream_StalledUpstreamTriggersTimeoutAndHandleStreamTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("mid_stream_stall_closes_open_event_notifies_ratelimit_and_unblocks_reader", func(t *testing.T) {
		rl, counter := newGW01TimeoutRateLimitService(t)
		svc := &OpenAIGatewayService{
			cfg:              &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			rateLimitService: rl,
		}
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		writerDone := make(chan struct{})
		go func() {
			defer close(writerDone)
			// Emit first output event, then open a second event without blank line and stall.
			_, _ = io.WriteString(pw, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n")
			_, _ = io.WriteString(pw, "event: response.output_text.delta\n")
		}()

		body := &gw01TrackingCloser{Reader: pr, close: pr.Close}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       body,
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		account := &Account{ID: 701, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

		res, err := svc.handleStreamingResponsePassthroughWithIntervals(
			c.Request.Context(), resp, c, account, time.Now(), "gpt-5", "gpt-5",
			80*time.Millisecond, 20*time.Millisecond,
		)
		<-writerDone
		require.Error(t, err)
		require.Contains(t, err.Error(), "stream data interval timeout")
		require.NotNil(t, res)
		require.True(t, res.incompleteStream)
		require.True(t, body.closed.Load(), "resp.Body must be closed on upstream silence timeout")
		require.Equal(t, int32(1), counter.calls.Load(), "HandleStreamTimeout must run once when client is connected")

		_, werr := io.WriteString(pw, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"never\"}\n\n")
		require.ErrorIs(t, werr, io.ErrClosedPipe, "upstream pipe must be closed after timeout")

		// FrameBoundary invariant: open event header must be terminated by "\n" before error frame.
		wire := rec.Body.String()
		require.Contains(t, wire, "event: response.output_text.delta\n\n")
		require.Contains(t, wire, `"code":"stream_timeout"`)
		require.NotContains(t, wire, "event: response.output_text.delta\ndata: {\"type\":\"error\"")
	})

	t.Run("pre_output_stall_calls_ratelimit_and_respects_single_failover_budget", func(t *testing.T) {
		rl, counter := newGW01TimeoutRateLimitService(t)
		svc := &OpenAIGatewayService{
			cfg:              &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			rateLimitService: rl,
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		account := &Account{ID: 702, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

		// First attempt: pre-output silence fails over cleanly without writing error SSE.
		pr1, pw1 := io.Pipe()
		defer func() { _ = pw1.Close() }()
		body1 := &gw01TrackingCloser{Reader: pr1, close: pr1.Close}
		resp1 := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body1}
		_, err1 := svc.handleStreamingResponsePassthroughWithIntervals(
			c.Request.Context(), resp1, c, account, time.Now(), "gpt-5", "gpt-5",
			60*time.Millisecond, 0,
		)
		require.Error(t, err1)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err1, &failoverErr)
		require.True(t, failoverErr.SafeToFailoverAfterWrite)
		require.True(t, body1.closed.Load())
		require.Equal(t, int32(1), counter.calls.Load())
		require.Empty(t, rec.Body.String())

		// Second attempt in same turn: failover budget exhausted -> emits stream_timeout SSE.
		pr2, pw2 := io.Pipe()
		defer func() { _ = pw2.Close() }()
		body2 := &gw01TrackingCloser{Reader: pr2, close: pr2.Close}
		resp2 := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body2}
		_, err2 := svc.handleStreamingResponsePassthroughWithIntervals(
			c.Request.Context(), resp2, c, account, time.Now(), "gpt-5", "gpt-5",
			60*time.Millisecond, 0,
		)
		require.Error(t, err2)
		require.Contains(t, err2.Error(), "stream data interval timeout")
		require.True(t, body2.closed.Load())
		require.Equal(t, int32(2), counter.calls.Load())
		require.Contains(t, rec.Body.String(), `"code":"stream_timeout"`)
	})

	t.Run("client_disconnect_does_not_call_handle_stream_timeout", func(t *testing.T) {
		rl, counter := newGW01TimeoutRateLimitService(t)
		svc := &OpenAIGatewayService{
			cfg:              &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			rateLimitService: rl,
		}
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		body := &gw01TrackingCloser{Reader: pr, close: pr.Close}
		resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body}

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		ctx, cancel := context.WithCancel(context.Background())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
		go func() {
			time.Sleep(30 * time.Millisecond)
			cancel()
		}()

		res, _ := svc.handleStreamingResponsePassthroughWithIntervals(
			ctx, resp, c, &Account{ID: 703, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
			time.Now(), "gpt-5", "gpt-5",
			200*time.Millisecond, 20*time.Millisecond,
		)
		require.NotNil(t, res)
		require.True(t, res.clientDisconnect)
		require.True(t, body.closed.Load())
		require.Equal(t, int32(0), counter.calls.Load(), "HandleStreamTimeout must not fire after client disconnect")
	})
}

func TestOpenAIPassthroughStream_PersistentContextExemptsDataIntervalTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)

	rl, counter := newGW01TimeoutRateLimitService(t)
	svc := &OpenAIGatewayService{
		cfg: &config.Config{Gateway: config.GatewayConfig{
			MaxLineSize:               defaultMaxLineSize,
			StreamDataIntervalTimeout: 1,
		}},
		rateLimitService: rl,
	}

	pr, pw := io.Pipe()
	go func() {
		defer func() { _ = pw.Close() }()
		_, _ = io.WriteString(pw, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"thinking\"}\n\n")
		// Exceed the 1s StreamDataIntervalTimeout; persistent context must exempt it.
		time.Sleep(1150 * time.Millisecond)
		_, _ = io.WriteString(pw, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_persist\",\"usage\":{\"input_tokens\":10,\"output_tokens\":4}}}\n\n")
	}()

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set(openAIPersistentRequestContextKey, true)
	require.True(t, isOpenAIPersistentRequestContext(c))

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       pr,
	}
	res, err := svc.handleStreamingResponsePassthrough(
		c.Request.Context(), resp, c, &Account{ID: 704, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		time.Now(), "gpt-5", "gpt-5",
	)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, 10, res.usage.InputTokens)
	require.Equal(t, 4, res.usage.OutputTokens)
	require.Equal(t, int32(0), counter.calls.Load())
}

func TestOpenAIPassthroughStream_MidStreamKeepaliveKeepsSlowStreamAliveAndRespectsFrameBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("slow_stream_emits_mid_stream_keepalive_without_splitting_open_event", func(t *testing.T) {
		svc := &OpenAIGatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		pr, pw := io.Pipe()
		go func() {
			defer func() { _ = pw.Close() }()
			// Emit first complete event.
			_, _ = io.WriteString(pw, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"part1\"}\n\n")
			// Pause between events -> mid-stream keepalive must fire, streamInterval not exceeded.
			time.Sleep(70 * time.Millisecond)
			// Open a multi-line event and pause mid-event -> keepalive MUST NOT split it.
			_, _ = io.WriteString(pw, "event: response.output_text.delta\n")
			time.Sleep(50 * time.Millisecond)
			_, _ = io.WriteString(pw, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"part2\"}\n\n")
			// Pause again before terminal event.
			time.Sleep(70 * time.Millisecond)
			_, _ = io.WriteString(pw, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_slow\",\"usage\":{\"input_tokens\":12,\"output_tokens\":5}}}\n\n")
		}()

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       pr,
		}
		res, err := svc.handleStreamingResponsePassthroughWithIntervals(
			c.Request.Context(), resp, c, &Account{ID: 705, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
			time.Now(), "gpt-5", "gpt-5",
			180*time.Millisecond, 20*time.Millisecond,
		)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, "resp_slow", res.responseID)
		require.Equal(t, 12, res.usage.InputTokens)
		require.Equal(t, 5, res.usage.OutputTokens)

		wire := rec.Body.String()
		require.Contains(t, wire, string(streamengine.KeepaliveCommentBytes))
		// Mid-event frame boundary guard: header must be immediately followed by its data line.
		require.Contains(t, wire, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"part2\"}\n\n")
	})

	t.Run("mid_stream_keepalive_does_not_reset_data_interval_timeout", func(t *testing.T) {
		rl, counter := newGW01TimeoutRateLimitService(t)
		svc := &OpenAIGatewayService{
			cfg:              &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			rateLimitService: rl,
		}
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		go func() {
			_, _ = io.WriteString(pw, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"start\"}\n\n")
		}()

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       pr,
		}
		_, err := svc.handleStreamingResponsePassthroughWithIntervals(
			c.Request.Context(), resp, c, &Account{ID: 706, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
			time.Now(), "gpt-5", "gpt-5",
			80*time.Millisecond, 20*time.Millisecond,
		)
		require.Error(t, err)
		require.Contains(t, err.Error(), "stream data interval timeout")
		require.Equal(t, int32(1), counter.calls.Load())
		wire := rec.Body.String()
		require.Contains(t, wire, string(streamengine.KeepaliveCommentBytes))
		require.Contains(t, wire, `"code":"stream_timeout"`)
	})
}

func TestOpenAIPassthroughStream_NormalStreamAndReaderPanicRecovery(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("normal_stream_unaffected", func(t *testing.T) {
		svc := &OpenAIGatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{
				MaxLineSize:               defaultMaxLineSize,
				StreamDataIntervalTimeout: 30,
				StreamKeepaliveInterval:   15,
			}},
		}
		wireIn := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_ok\"}}\n\n" +
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hello world\"}\n\n" +
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_ok\",\"usage\":{\"input_tokens\":8,\"output_tokens\":3}}}\n\n"
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(wireIn)),
		}
		res, err := svc.handleStreamingResponsePassthrough(
			c.Request.Context(), resp, c, &Account{ID: 707, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
			time.Now(), "gpt-5", "gpt-5",
		)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, "resp_ok", res.responseID)
		require.Equal(t, 8, res.usage.InputTokens)
		require.Equal(t, 3, res.usage.OutputTokens)
		require.False(t, res.incompleteStream)
		require.Equal(t, wireIn, rec.Body.String())
	})

	t.Run("reader_panic_surfaces_errOpenAISSEPanic", func(t *testing.T) {
		svc := &OpenAIGatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(gw01PanickingReader{}),
		}
		res, err := svc.handleStreamingResponsePassthrough(
			c.Request.Context(), resp, c, &Account{ID: 708, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
			time.Now(), "gpt-5", "gpt-5",
		)
		require.Error(t, err)
		require.True(t, errors.Is(err, errOpenAISSEPanic))
		require.True(t, errors.Is(err, streamengine.ErrStreamPanic))
		require.NotNil(t, res)
		require.True(t, res.incompleteStream)
		require.NotContains(t, rec.Body.String(), "response.completed")
		require.NotContains(t, rec.Body.String(), "[DONE]")
	})
}

func TestOpenAIPassthroughStream_AuditFollowups(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("unclosed_response_failed_on_timeout_preserves_failure_without_handle_stream_timeout", func(t *testing.T) {
		for _, tc := range []struct {
			name          string
			code          string
			message       string
			requestScoped bool
		}{
			{
				name:          "request_scoped_4xx_error",
				code:          "context_length_exceeded",
				message:       "Your input exceeds the context window",
				requestScoped: true,
			},
			{
				name:          "upstream_server_error",
				code:          "server_error",
				message:       "upstream processing failed",
				requestScoped: false,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rl, counter := newGW01TimeoutRateLimitService(t)
				svc := &OpenAIGatewayService{
					cfg:              &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
					rateLimitService: rl,
				}
				pr, pw := io.Pipe()
				defer func() { _ = pw.Close() }()
				writerDone := make(chan struct{})
				go func() {
					defer close(writerDone)
					_, _ = io.WriteString(pw, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n")
					// Emit response.failed WITHOUT trailing blank line and stall.
					_, _ = io.WriteString(pw, "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_unclosed_fail\",\"status\":\"failed\",\"error\":{\"code\":\""+tc.code+"\",\"message\":\""+tc.message+"\"},\"usage\":{\"input_tokens\":7,\"output_tokens\":2}}}\n")
				}()

				body := &gw01TrackingCloser{Reader: pr, close: pr.Close}
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       body,
				}
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				account := &Account{ID: 710, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

				res, err := svc.handleStreamingResponsePassthroughWithIntervals(
					c.Request.Context(), resp, c, account, time.Now(), "gpt-5", "gpt-5",
					80*time.Millisecond, 0,
				)
				<-writerDone
				require.Error(t, err)
				require.Contains(t, err.Error(), "upstream response failed")
				require.NotContains(t, err.Error(), "stream data interval timeout")
				require.NotNil(t, res)
				require.Equal(t, 7, res.usage.InputTokens)
				require.Equal(t, 2, res.usage.OutputTokens)
				require.True(t, body.closed.Load())
				require.Equal(t, int32(0), counter.calls.Load(), "unclosed response.failed must NOT trigger HandleStreamTimeout")

				wire := rec.Body.String()
				require.True(t, strings.HasSuffix(wire, "\n\n"), "unclosed response.failed must be terminated cleanly on timeout: %q", wire)
				require.NotContains(t, wire, `"stream_timeout"`, "must not append duplicate stream_timeout frame after response.failed")
				if tc.requestScoped {
					require.True(t, IsOpsRequestScopedError(c))
					require.Equal(t, openAIUpstreamClientErrorFallbackType, c.GetString(OpsLocalErrorTypeKey))
				} else {
					require.False(t, IsOpsRequestScopedError(c))
				}
			})
		}
	})

	t.Run("unclosed_response_completed_on_timeout_terminates_open_sse_frame", func(t *testing.T) {
		rl, counter := newGW01TimeoutRateLimitService(t)
		svc := &OpenAIGatewayService{
			cfg:              &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			rateLimitService: rl,
		}
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		writerDone := make(chan struct{})
		go func() {
			defer close(writerDone)
			// Emit response.completed WITHOUT trailing blank line and stall.
			_, _ = io.WriteString(pw, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_unclosed_ok\",\"status\":\"completed\",\"usage\":{\"input_tokens\":15,\"output_tokens\":6}}}\n")
		}()

		body := &gw01TrackingCloser{Reader: pr, close: pr.Close}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       body,
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		account := &Account{ID: 711, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

		res, err := svc.handleStreamingResponsePassthroughWithIntervals(
			c.Request.Context(), resp, c, account, time.Now(), "gpt-5", "gpt-5",
			80*time.Millisecond, 0,
		)
		<-writerDone
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 15, res.usage.InputTokens)
		require.Equal(t, 6, res.usage.OutputTokens)
		require.True(t, body.closed.Load())
		require.Equal(t, int32(0), counter.calls.Load())

		wire := rec.Body.String()
		require.True(t, strings.HasSuffix(wire, "\n\n"), "open terminal SSE event must be terminated by blank line on timeout: %q", wire)
	})

	t.Run("grok_default_idle_timeout_fallback_and_pre_output_failover", func(t *testing.T) {
		svcDefault := &OpenAIGatewayService{cfg: &config.Config{}}
		svcCustom := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{StreamDataIntervalTimeout: 30}}}
		grokAcct := &Account{ID: 712, Platform: PlatformGrok, Type: AccountTypeOAuth}
		openaiAcct := &Account{ID: 713, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

		cNormal, _ := gin.CreateTestContext(httptest.NewRecorder())
		cNormal.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		require.Equal(t, defaultGrokStreamIdleTimeout, svcDefault.resolveOpenAIPassthroughStreamInterval(cNormal, grokAcct))
		require.Equal(t, 30*time.Second, svcCustom.resolveOpenAIPassthroughStreamInterval(cNormal, grokAcct))
		require.Equal(t, time.Duration(0), svcDefault.resolveOpenAIPassthroughStreamInterval(cNormal, openaiAcct))

		cPersist, _ := gin.CreateTestContext(httptest.NewRecorder())
		cPersist.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		cPersist.Set(openAIPersistentRequestContextKey, true)
		require.Equal(t, time.Duration(0), svcDefault.resolveOpenAIPassthroughStreamInterval(cPersist, grokAcct))

		// Live Grok pre-output stall triggers grokStreamIdleFailoverError + HandleStreamTimeout + body close.
		rl, counter := newGW01TimeoutRateLimitService(t)
		svcLive := &OpenAIGatewayService{
			cfg:              &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			rateLimitService: rl,
		}
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		body := &gw01TrackingCloser{Reader: pr, close: pr.Close}
		resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		_, err := svcLive.handleStreamingResponsePassthroughWithIntervals(
			c.Request.Context(), resp, c, grokAcct, time.Now(), "grok-4", "grok-4",
			60*time.Millisecond, 0,
		)
		require.Error(t, err)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.True(t, failoverErr.SafeToFailoverAfterWrite)
		require.True(t, failoverErr.RetryableOnSameAccount)
		require.True(t, body.closed.Load())
		require.Equal(t, int32(1), counter.calls.Load())
		require.Empty(t, rec.Body.String())
	})

	t.Run("keepalive_tick_observes_client_cancel_without_writing_after_disconnect", func(t *testing.T) {
		svc := &OpenAIGatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			_, _ = io.WriteString(pw, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n")
			time.Sleep(15 * time.Millisecond)
			cancel()
		}()

		body := &gw01TrackingCloser{Reader: pr, close: pr.Close}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       body,
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

		res, _ := svc.handleStreamingResponsePassthroughWithIntervals(
			ctx, resp, c, &Account{ID: 714, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
			time.Now(), "gpt-5", "gpt-5",
			0, 30*time.Millisecond,
		)
		require.NotNil(t, res)
		require.True(t, res.clientDisconnect)
		require.True(t, body.closed.Load())
		require.NotContains(t, rec.Body.String(), string(streamengine.KeepaliveCommentBytes))
	})
}
