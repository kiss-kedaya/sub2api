//go:build unit

package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type manualDeadlineContext struct {
	context.Context
	done    chan struct{}
	expired atomic.Bool
	once    sync.Once
}

func newManualDeadlineContext() (*manualDeadlineContext, func()) {
	c := &manualDeadlineContext{
		Context: context.Background(),
		done:    make(chan struct{}),
	}
	trigger := func() {
		c.once.Do(func() {
			c.expired.Store(true)
			close(c.done)
		})
	}
	return c, trigger
}

func (c *manualDeadlineContext) Done() <-chan struct{} { return c.done }

func (c *manualDeadlineContext) Err() error {
	if c.expired.Load() {
		return context.DeadlineExceeded
	}
	return nil
}

type timeoutErrReader struct {
	payload []byte
	read    bool
	err     error
}

func (r *timeoutErrReader) Read(p []byte) (int, error) {
	if !r.read && len(r.payload) > 0 {
		r.read = true
		n := copy(p, r.payload)
		return n, nil
	}
	return 0, r.err
}

func (r *timeoutErrReader) Close() error { return nil }

func TestAnthropicStreaming_UpstreamDeadlineExceededIsNotClientDisconnect(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("native before any client output fails over unbilled", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		svc := &GatewayService{
			cfg:              &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			rateLimitService: &RateLimitService{},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.DeadlineExceeded},
		}

		res, err := svc.handleStreamingResponse(context.Background(), resp, c, &Account{ID: 11}, time.Now(), "claude-opus-5-5", "claude-opus-5-5", false)
		require.Nil(t, res)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
	})

	t.Run("native after writer started marks non-client-disconnect and commits error frame", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		svc := &GatewayService{
			cfg:              &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			rateLimitService: &RateLimitService{},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body: &timeoutErrReader{
				payload: []byte("event: ping\ndata: {\"type\":\"ping\"}\n\n"),
				err:     context.DeadlineExceeded,
			},
		}

		res, err := svc.handleStreamingResponse(context.Background(), resp, c, &Account{ID: 12}, time.Now(), "claude-opus-5-5", "claude-opus-5-5", false)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.NotNil(t, res)
		require.False(t, res.clientDisconnect, "upstream deadline exceeded while client is attached must not mark clientDisconnect")
		require.True(t, IsResponseCommitted(c), "sendErrorEvent should mark response committed to avoid duplicate handler fallback frame")

		// Zero produced tokens + non-client-disconnect must stay free.
		outTok, inTok := applyIncompleteAnthropicStreamUsageWithCap(
			&Account{ID: 12}, res, []byte(`{"model":"claude-opus-5-5","messages":[{"role":"user","content":"hello world"}]}`),
			0, false, 0, "claude-opus-5-5", "req_1", err,
		)
		require.Zero(t, outTok)
		require.Zero(t, inTok)
	})

	t.Run("passthrough upstream deadline exceeded with zero output stays free", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		svc := &GatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.DeadlineExceeded},
		}

		res, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, &Account{ID: 13}, time.Now(), "claude-opus-5-5")
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.NotNil(t, res)
		require.False(t, res.clientDisconnect, "upstream deadline exceeded while client is attached must not mark clientDisconnect")

		outTok, inTok := applyIncompleteAnthropicStreamUsageWithCap(
			&Account{ID: 13}, res, []byte(`{"model":"claude-opus-5-5","messages":[{"role":"user","content":"hello world"}]}`),
			0, false, 0, "claude-opus-5-5", "req_2", err,
		)
		require.Zero(t, outTok)
		require.Zero(t, inTok)
	})
}

func TestBedrockStreaming_UpstreamDeadlineExceededReturnsErrorNotClientDisconnect(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	svc := &GatewayService{
		cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/vnd.amazon.eventstream"}},
		Body:       &timeoutErrReader{err: context.DeadlineExceeded},
	}

	res, err := svc.handleBedrockStreamingResponse(context.Background(), resp, c, &Account{ID: 14}, time.Now(), "claude-opus-5-5")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NotNil(t, res)
	require.False(t, res.clientDisconnect)
}

func TestOpenAIHeaderCancel_UpstreamTimeoutAndTransportFaultRaceNotBilled(t *testing.T) {
	cases := []struct {
		name           string
		cancelClient   func() (context.Context, func())
		sendErr        error
		wantNotSentTag bool
	}{
		{
			name: "upstream response header timeout racing with client cancel is not billed",
			cancelClient: func() (context.Context, func()) {
				ctx, cancel := context.WithCancel(context.Background())
				return ctx, cancel
			},
			sendErr:        errors.New("net/http: timeout awaiting response headers"),
			wantNotSentTag: true,
		},
		{
			name: "upstream wait limit racing with client cancel is not billed",
			cancelClient: func() (context.Context, func()) {
				ctx, cancel := context.WithCancel(context.Background())
				return ctx, cancel
			},
			sendErr:        errOpenAIUpstreamWaitLimit,
			wantNotSentTag: true,
		},
		{
			name: "upstream deadline exceeded racing with client cancel is not billed",
			cancelClient: func() (context.Context, func()) {
				ctx, cancel := context.WithCancel(context.Background())
				return ctx, cancel
			},
			sendErr:        context.DeadlineExceeded,
			wantNotSentTag: true,
		},
		{
			name: "upstream EOF racing with client cancel is not billed",
			cancelClient: func() (context.Context, func()) {
				ctx, cancel := context.WithCancel(context.Background())
				return ctx, cancel
			},
			sendErr:        io.ErrUnexpectedEOF,
			wantNotSentTag: true,
		},
		{
			name: "genuine client cancel stays billable",
			cancelClient: func() (context.Context, func()) {
				ctx, cancel := context.WithCancel(context.Background())
				return ctx, cancel
			},
			sendErr:        context.Canceled,
			wantNotSentTag: false,
		},
		{
			name: "genuine client deadline exceeded stays billable",
			cancelClient: func() (context.Context, func()) {
				return newManualDeadlineContext()
			},
			sendErr:        context.DeadlineExceeded,
			wantNotSentTag: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clientCtx, cancel := tc.cancelClient()
			defer cancel()

			stubEntered := false
			svc := &OpenAIGatewayService{
				cfg: &config.Config{},
				httpUpstream: headerCancelUpstreamFunc(func(req *http.Request) (*http.Response, error) {
					stubEntered = true
					cancel()
					<-req.Context().Done()
					return nil, tc.sendErr
				}),
			}
			req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-5.4","input":"hello"}`))
			_, err := svc.doOpenAIUpstreamWithHeaderCancel(clientCtx, req, "", &Account{ID: 1})
			require.True(t, stubEntered, "client context must stay live until the upstream stub is entered")
			require.Error(t, err)
			if tc.wantNotSentTag {
				require.ErrorIs(t, err, errOpenAIRequestNotSent)
			} else {
				require.NotErrorIs(t, err, errOpenAIRequestNotSent)
			}
		})
	}
}

func TestOpenAIGateway_UpstreamStreamDeadlineExceededPreOutputFailsOver(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("responses non-passthrough", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","input":"hello","stream":true}`)
		c, _ := newOpenAIPartialUsageContext(t, body)
		svc := &OpenAIGatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.DeadlineExceeded},
		}

		_, err := svc.handleStreamingResponse(context.Background(), resp, c, newOpenAIPartialUsageAccount(false), time.Now(), "gpt-5.4", "gpt-5.4")
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr, "upstream deadline before output while client is alive should fail over")
	})

	t.Run("responses passthrough", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","input":"hello","stream":true}`)
		c, _ := newOpenAIPartialUsageContext(t, body)
		svc := &OpenAIGatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.DeadlineExceeded},
		}

		_, err := svc.handleStreamingResponsePassthrough(context.Background(), resp, c, newOpenAIPartialUsageAccount(true), time.Now(), "gpt-5.4", "gpt-5.4")
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr, "passthrough upstream deadline before output while client is alive should fail over")
	})
}

func TestAntigravityAndGemini_UpstreamTimeoutNotMisclassifiedAsClientDisconnect(t *testing.T) {
	t.Run("handleStreamReadError distinguishes upstream deadline from client disconnect", func(t *testing.T) {
		disconnect, handled := handleStreamReadError(context.DeadlineExceeded, false, "test")
		require.False(t, disconnect)
		require.False(t, handled)

		disconnect, handled = handleStreamReadError(context.DeadlineExceeded, true, "test")
		require.True(t, disconnect)
		require.True(t, handled)

		disconnect, handled = handleStreamReadError(context.Canceled, false, "test")
		require.False(t, disconnect)
		require.False(t, handled)

		disconnect, handled = handleStreamReadError(context.Canceled, true, "test")
		require.True(t, disconnect)
		require.True(t, handled)
	})

	t.Run("geminiClientCancelDispatched rejects upstream timeout and transport errors", func(t *testing.T) {
		attempt := &geminiUpstreamAttempt{}
		attempt.sawTransport.Store(true)
		attempt.written.Store(true)

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		require.False(t, geminiClientCancelDispatched(ctx, nil, errors.New("net/http: timeout awaiting response headers"), attempt))
		require.False(t, geminiClientCancelDispatched(ctx, nil, context.DeadlineExceeded, attempt), "upstream deadline racing with client cancel must not bill")
		require.True(t, geminiClientCancelDispatched(ctx, nil, context.Canceled, attempt))

		dlCtx, dlCancel := context.WithTimeout(context.Background(), time.Nanosecond)
		defer dlCancel()
		<-dlCtx.Done()
		require.True(t, geminiClientCancelDispatched(dlCtx, nil, context.DeadlineExceeded, attempt))
		require.False(t, geminiClientCancelDispatched(dlCtx, nil, io.ErrUnexpectedEOF, attempt))
	})

	t.Run("anthropicUpstreamCall departedClient rejects upstream deadline racing with client cancel", func(t *testing.T) {
		cancelCtx, cancel := context.WithCancel(context.Background())
		cancel()
		call := &anthropicUpstreamCall{clients: []context.Context{cancelCtx}}
		require.False(t, call.departedClient(context.DeadlineExceeded), "upstream deadline racing with client cancel must not bill")
		require.True(t, call.departedClient(context.Canceled))

		dlCtx, dlCancel := context.WithTimeout(context.Background(), time.Nanosecond)
		defer dlCancel()
		<-dlCtx.Done()
		dlCall := &anthropicUpstreamCall{clients: []context.Context{dlCtx}}
		require.True(t, dlCall.departedClient(context.DeadlineExceeded))
	})
}

func TestBedrockStreaming_ReportedUsagePreservedAndZeroUsageDroppedOnUpstreamDeadline(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"X-Request-Id": []string{"req_br_1"}}}
	deadlineErr := errors.Join(errors.New("bedrock stream read error"), context.DeadlineExceeded)

	withUsage := &streamingResult{
		usage:            &ClaudeUsage{InputTokens: 100, OutputTokens: 20},
		incompleteStream: true,
		clientDisconnect: false,
	}
	partial := partialStreamUsageResult(c, resp, withUsage, "claude-opus-5-5", "anthropic.claude-opus-5-5", time.Now(), deadlineErr)
	require.NotNil(t, partial, "reported Bedrock usage must be retained when upstream times out mid-stream")
	require.Equal(t, 100, partial.Usage.InputTokens)
	require.Equal(t, 20, partial.Usage.OutputTokens)
	require.False(t, partial.ClientDisconnect)

	zeroUsage := &streamingResult{
		usage:            &ClaudeUsage{},
		incompleteStream: true,
		clientDisconnect: false,
	}
	require.Nil(t, partialStreamUsageResult(c, resp, zeroUsage, "claude-opus-5-5", "anthropic.claude-opus-5-5", time.Now(), deadlineErr), "zero-usage Bedrock deadline error must stay unbilled")
}

func TestAntigravityStreaming_UpstreamDeadlinePreservesObservedUsageWithoutClientDisconnect(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &AntigravityGatewayService{
		settingService: &SettingService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}},
	}

	t.Run("gemini stream deadline with reported usage keeps usage and non-disconnect state", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent", nil)

		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body: &timeoutErrReader{
				payload: []byte("data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hello world\"}]}}],\"usageMetadata\":{\"promptTokenCount\":100,\"candidatesTokenCount\":20}}}\n\n"),
				err:     context.DeadlineExceeded,
			},
		}
		res, err := svc.handleGeminiStreamingResponse(c, resp, time.Now())
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.NotNil(t, res)
		require.False(t, res.clientDisconnect)
		require.True(t, antigravityStreamHasSettledWork(res, err, 0))
		require.Equal(t, 100, res.usage.InputTokens)
		require.Equal(t, 20, res.usage.OutputTokens)
		require.True(t, IsResponseCommitted(c))
	})

	t.Run("gemini stream deadline with zero output stays unbilled", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent", nil)

		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.DeadlineExceeded},
		}
		res, err := svc.handleGeminiStreamingResponse(c, resp, time.Now())
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.NotNil(t, res)
		require.False(t, res.clientDisconnect)
		require.False(t, antigravityStreamHasSettledWork(res, err, 0))
		require.True(t, antigravityStreamHasSettledWork(res, err, 1), "interrupted image-only stream with recorded image output must remain billable")
		require.False(t, antigravityStreamHasSettledWork(res, &UpstreamFailoverError{StatusCode: http.StatusBadGateway}, 1), "failover error must not settle partial work")
		require.True(t, IsResponseCommitted(c))
	})

	t.Run("claude stream deadline with reported usage keeps usage and non-disconnect state", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body: &timeoutErrReader{
				payload: []byte("data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hello from claude\"}]}}],\"usageMetadata\":{\"promptTokenCount\":120,\"candidatesTokenCount\":15}}}\n\n"),
				err:     context.DeadlineExceeded,
			},
		}
		res, err := svc.handleClaudeStreamingResponse(c, resp, time.Now(), "claude-sonnet-4-5")
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.NotNil(t, res)
		require.False(t, res.clientDisconnect)
		require.True(t, antigravityStreamHasSettledWork(res, err, 0))
		require.Equal(t, 120, res.usage.InputTokens)
		require.Equal(t, 15, res.usage.OutputTokens)
		require.True(t, IsResponseCommitted(c))
	})
	t.Run("metered output preserved on upstream deadline without estimating unreported input", func(t *testing.T) {
		usage := &ClaudeUsage{}
		preserveAntigravityMeteredOutput(usage, 42, []byte(`{"contents":[{"parts":[{"text":"long prompt"}]}]}`), 0, false, nil)
		require.Equal(t, 42, usage.OutputTokens)
		require.Zero(t, usage.InputTokens, "attached client upstream error must not fabricate client-disconnect input estimate")
		require.Zero(t, usage.CacheReadInputTokens)
	})
}

func TestOpenAIFirstOutputHeaderGuard_ArbitratesClientCancelVsTimer(t *testing.T) {
	t.Run("client cancel before timer fires keeps stopHeaderWait false", func(t *testing.T) {
		clientCtx, clientCancel := context.WithCancel(context.Background())
		upstreamCtx, release := detachUpstreamContext(context.Background())

		var fireTimer func()
		var timerStopped atomic.Bool
		_, guard := newOpenAIFirstOutputHeaderGuardWithScheduler(
			upstreamCtx, clientCtx, release, time.Now().Add(time.Minute),
			func(_ time.Duration, fn func()) func() bool {
				fireTimer = fn
				return func() bool {
					return !timerStopped.Swap(true)
				}
			},
		)
		defer guard.close()

		clientCancel()
		// Even if the timer callback was already racing to run after client cancel,
		// it must observe clientCtx.Err() != nil and yield to the client winner.
		fireTimer()
		require.False(t, guard.stopHeaderWait(), "confirmed client cancel must not be overwritten by a later header timer")
	})

	t.Run("timer firing before client cancel keeps stopHeaderWait true", func(t *testing.T) {
		clientCtx, clientCancel := context.WithCancel(context.Background())
		defer clientCancel()
		upstreamCtx, release := detachUpstreamContext(context.Background())

		var fireTimer func()
		var fired atomic.Bool
		guardedCtx, guard := newOpenAIFirstOutputHeaderGuardWithScheduler(
			upstreamCtx, clientCtx, release, time.Now().Add(time.Minute),
			func(_ time.Duration, fn func()) func() bool {
				fireTimer = func() {
					fired.Store(true)
					fn()
				}
				return func() bool {
					return !fired.Load()
				}
			},
		)
		defer guard.close()

		fireTimer()
		<-guardedCtx.Done()
		clientCancel()
		require.True(t, guard.stopHeaderWait(), "header timeout firing first must win over a subsequent client cancel")
	})
}

func TestAnthropicStreaming_NonClientContextCanceledNotBilledAndRealClientCancelBilled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	reqBody := []byte(`{"model":"claude-opus-5-5","messages":[{"role":"user","content":"hello world from issue 975 regression test"}]}`)

	t.Run("passthrough non-client context.Canceled stays clientDisconnect=false and zero-output free", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		svc := &GatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}

		res, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, &Account{ID: 9751}, time.Now(), "claude-opus-5-5")
		require.Error(t, err)
		require.NotErrorIs(t, err, context.Canceled, "non-client upstream cancel must not leak raw context.Canceled to handlers")
		require.ErrorIs(t, err, ErrUpstreamContextCanceled)
		require.NotNil(t, res)
		require.False(t, res.clientDisconnect)

		outTok, inTok := applyIncompleteAnthropicStreamUsageWithCap(
			&Account{ID: 9751}, res, reqBody, 0, false, 0, "claude-opus-5-5", "req_975_pt_up", err,
		)
		require.Zero(t, outTok)
		require.Zero(t, inTok)
	})

	t.Run("passthrough genuine client cancel keeps clientDisconnect=true and bills estimated input", func(t *testing.T) {
		clientCtx, cancel := context.WithCancel(context.Background())
		cancel()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(clientCtx)

		svc := &GatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}

		res, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(clientCtx, resp, c, &Account{ID: 9752}, time.Now(), "claude-opus-5-5")
		require.ErrorIs(t, err, context.Canceled)
		require.NotNil(t, res)
		require.True(t, res.clientDisconnect)

		outTok, inTok := applyIncompleteAnthropicStreamUsageWithCap(
			&Account{ID: 9752}, res, reqBody, 0, false, 0, "claude-opus-5-5", "req_975_pt_client", err,
		)
		require.Zero(t, outTok)
		require.Greater(t, inTok, 0, "genuine client disconnect must retain estimated input billing")
	})

	t.Run("native non-client context.Canceled before output fails over unbilled", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		svc := &GatewayService{
			cfg:              &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			rateLimitService: &RateLimitService{},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}

		res, err := svc.handleStreamingResponse(context.Background(), resp, c, &Account{ID: 9753}, time.Now(), "claude-opus-5-5", "claude-opus-5-5", false)
		require.Nil(t, res)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
	})

	t.Run("native non-client context.Canceled after ping stays clientDisconnect=false and zero-output free", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		svc := &GatewayService{
			cfg:              &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			rateLimitService: &RateLimitService{},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body: &timeoutErrReader{
				payload: []byte("event: ping\ndata: {\"type\":\"ping\"}\n\n"),
				err:     context.Canceled,
			},
		}

		res, err := svc.handleStreamingResponse(context.Background(), resp, c, &Account{ID: 9754}, time.Now(), "claude-opus-5-5", "claude-opus-5-5", false)
		require.Error(t, err)
		require.NotErrorIs(t, err, context.Canceled)
		require.ErrorIs(t, err, ErrUpstreamContextCanceled)
		require.NotNil(t, res)
		require.False(t, res.clientDisconnect)
		require.True(t, IsResponseCommitted(c))

		outTok, inTok := applyIncompleteAnthropicStreamUsageWithCap(
			&Account{ID: 9754}, res, reqBody, 0, false, 0, "claude-opus-5-5", "req_975_native_up", err,
		)
		require.Zero(t, outTok)
		require.Zero(t, inTok)
	})

	t.Run("native genuine client cancel keeps clientDisconnect=true and bills estimated input", func(t *testing.T) {
		clientCtx, cancel := context.WithCancel(context.Background())
		cancel()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(clientCtx)

		svc := &GatewayService{
			cfg:              &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			rateLimitService: &RateLimitService{},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}

		res, err := svc.handleStreamingResponse(clientCtx, resp, c, &Account{ID: 9755}, time.Now(), "claude-opus-5-5", "claude-opus-5-5", false)
		require.ErrorIs(t, err, context.Canceled)
		require.NotNil(t, res)
		require.True(t, res.clientDisconnect)

		outTok, inTok := applyIncompleteAnthropicStreamUsageWithCap(
			&Account{ID: 9755}, res, reqBody, 0, false, 0, "claude-opus-5-5", "req_975_native_client", err,
		)
		require.Zero(t, outTok)
		require.Greater(t, inTok, 0)
	})
}

func TestBedrockAndAntigravity_NonClientContextCanceledNotClientDisconnect(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("bedrock non-client context.Canceled returns error with clientDisconnect=false", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		svc := &GatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/vnd.amazon.eventstream"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}

		res, err := svc.handleBedrockStreamingResponse(context.Background(), resp, c, &Account{ID: 9756}, time.Now(), "claude-opus-5-5")
		require.Error(t, err)
		require.NotErrorIs(t, err, context.Canceled)
		require.ErrorIs(t, err, ErrUpstreamContextCanceled)
		require.NotNil(t, res)
		require.False(t, res.clientDisconnect)
		require.Nil(t, partialStreamUsageResult(c, resp, res, "claude-opus-5-5", "anthropic.claude-opus-5-5", time.Now(), err))
	})

	t.Run("antigravity gemini and claude non-client context.Canceled stay unbilled when zero output", func(t *testing.T) {
		svc := &AntigravityGatewayService{
			settingService: &SettingService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}},
		}

		recG := httptest.NewRecorder()
		cG, _ := gin.CreateTestContext(recG)
		cG.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent", nil)
		resG, errG := svc.handleGeminiStreamingResponse(cG, &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}, time.Now())
		require.Error(t, errG)
		require.NotErrorIs(t, errG, context.Canceled)
		require.ErrorIs(t, errG, ErrUpstreamContextCanceled)
		require.NotNil(t, resG)
		require.False(t, resG.clientDisconnect)
		require.False(t, antigravityStreamHasSettledWork(resG, errG, 0))

		recC := httptest.NewRecorder()
		cC, _ := gin.CreateTestContext(recC)
		cC.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resC, errC := svc.handleClaudeStreamingResponse(cC, &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}, time.Now(), "claude-sonnet-4-5")
		require.Error(t, errC)
		require.NotErrorIs(t, errC, context.Canceled)
		require.ErrorIs(t, errC, ErrUpstreamContextCanceled)
		require.NotNil(t, resC)
		require.False(t, resC.clientDisconnect)
		require.False(t, antigravityStreamHasSettledWork(resC, errC, 0))
	})
}

func TestOpenAIGateway_UpstreamStreamContextCanceledPreOutputFailsOver(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("responses non-passthrough", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","input":"hello","stream":true}`)
		c, _ := newOpenAIPartialUsageContext(t, body)
		svc := &OpenAIGatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}

		_, err := svc.handleStreamingResponse(context.Background(), resp, c, newOpenAIPartialUsageAccount(false), time.Now(), "gpt-5.4", "gpt-5.4")
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr, "non-client upstream cancel before output while client is alive should fail over")
	})

	t.Run("responses passthrough", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","input":"hello","stream":true}`)
		c, _ := newOpenAIPartialUsageContext(t, body)
		svc := &OpenAIGatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}

		_, err := svc.handleStreamingResponsePassthrough(context.Background(), resp, c, newOpenAIPartialUsageAccount(true), time.Now(), "gpt-5.4", "gpt-5.4")
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr, "passthrough non-client upstream cancel before output while client is alive should fail over")
	})
}

func TestClientCancelOrigin_NoCrossContamination(t *testing.T) {
	dlCtx, trigger := newManualDeadlineContext()
	trigger()

	// Client context expired with DeadlineExceeded while upstream surfaced context.Canceled:
	// must NOT cross-match as a confirmed client cancellation.
	call := &anthropicUpstreamCall{clients: []context.Context{dlCtx}}
	require.False(t, call.departedClient(context.Canceled))
	require.True(t, call.departedClient(context.DeadlineExceeded))

	attempt := &geminiUpstreamAttempt{}
	attempt.sawTransport.Store(true)
	attempt.written.Store(true)
	require.False(t, geminiClientCancelDispatched(dlCtx, nil, context.Canceled, attempt))
	require.True(t, geminiClientCancelDispatched(dlCtx, nil, context.DeadlineExceeded, attempt))

	require.False(t, isOpenAIClientCancelError(dlCtx, context.Canceled))
	require.True(t, isOpenAIClientCancelError(dlCtx, context.DeadlineExceeded))
}

type staticUpstreamClient struct {
	resp *http.Response
	err  error
}

func (s *staticUpstreamClient) Do(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return s.resp, s.err
}

func (s *staticUpstreamClient) DoWithTLS(_ *http.Request, _ string, _ int64, _ int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return s.resp, s.err
}

func TestAnthropicUpstreamCall_ClientDeadlineExpiryRecognizedAsClientDeparture(t *testing.T) {
	dlCtx, trigger := newManualDeadlineContext()
	call := newAnthropicUpstreamCall(dlCtx, nil, true)
	defer call.close()

	// While client is still alive, an unrelated upstream context.Canceled must not match.
	require.False(t, call.departedClient(context.Canceled))

	attemptCtx := call.attempt()
	trigger()
	<-attemptCtx.Done()

	require.ErrorIs(t, attemptCtx.Err(), context.Canceled)
	require.True(t, call.departedClient(attemptCtx.Err()), "client deadline cancellation propagated through newAnthropicUpstreamCall must be treated as client departure")

	// Conversely, a client context.Canceled must NOT swallow an upstream context.DeadlineExceeded.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancelCall := newAnthropicUpstreamCall(cancelCtx, nil, true)
	defer cancelCall.close()
	cancelAttemptCtx := cancelCall.attempt()
	cancel()
	<-cancelAttemptCtx.Done()
	require.True(t, cancelCall.departedClient(context.Canceled))
	require.False(t, cancelCall.departedClient(context.DeadlineExceeded))
}

func TestAntigravityForwardUpstream_NonClientCancelBillsMeteredOutputWithoutInputEstimate(t *testing.T) {
	gin.SetMode(gin.TestMode)

	account := &Account{
		ID:       9771,
		Name:     "antigravity-upstream-test",
		Platform: PlatformAnthropic,
		Credentials: map[string]any{
			"base_url": "https://api.example.com",
			"api_key":  "test-key-must-not-leak",
		},
	}

	t.Run("mid-stream upstream cancel bills capped metered output with zero input estimate", func(t *testing.T) {
		longText := strings.Repeat("hello world ", 200)
		ssePayload := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"usage\":{\"input_tokens\":0,\"output_tokens\":1}}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"" + longText + "\"}}\n\n"

		svc := &AntigravityGatewayService{
			settingService: &SettingService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}},
			httpUpstream: &staticUpstreamClient{
				resp: &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       &timeoutErrReader{payload: []byte(ssePayload), err: context.Canceled},
				},
			},
		}

		reqBody := []byte(`{"model":"claude-sonnet-4-5","max_tokens":16,"stream":true,"messages":[{"role":"user","content":"` + strings.Repeat("prompt ", 120) + `"}]}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		res, err := svc.ForwardUpstream(context.Background(), c, account, reqBody)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.False(t, res.ClientDisconnect)
		// Audit H1: already-delivered streamed output (200 * "hello world " = 2400 bytes ->
		// 600 metered tokens) is bounded only by the model's physical output ceiling, never
		// compressed down to client-requested max_tokens=16 that the upstream did not enforce.
		require.Equal(t, 600, res.Usage.OutputTokens, "metered output already delivered must be billed under the model physical cap, not client max_tokens")
		require.Zero(t, res.Usage.InputTokens, "non-client cancel must not apply input estimate")
		require.Zero(t, res.Usage.CacheReadInputTokens)
		require.False(t, res.Usage.CacheReadEstimated)
	})

	t.Run("zero-output upstream cancel stays unbilled", func(t *testing.T) {
		svc := &AntigravityGatewayService{
			settingService: &SettingService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}},
			httpUpstream: &staticUpstreamClient{
				resp: &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       &timeoutErrReader{err: context.Canceled},
				},
			},
		}

		reqBody := []byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"` + strings.Repeat("prompt ", 120) + `"}]}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		res, err := svc.ForwardUpstream(context.Background(), c, account, reqBody)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.False(t, res.ClientDisconnect)
		require.Zero(t, res.Usage.OutputTokens)
		require.Zero(t, res.Usage.InputTokens)
		require.Zero(t, res.Usage.CacheReadInputTokens)
	})
}

func TestOpenAIGateway_NativeAnthropicStream_PreOutputUpstreamCancelFailsOverAndPreservesBody(t *testing.T) {
	gin.SetMode(gin.TestMode)

	account := &Account{
		ID:       9772,
		Name:     "cn-native-anthropic-test",
		Platform: PlatformDeepseek,
	}

	t.Run("pre-output upstream cancel returns failover error without releasing request body", func(t *testing.T) {
		body := []byte(`{"model":"deepseek-v4","stream":true,"messages":[{"role":"user","content":"hello"}]}`)
		c, rec := newOpenAIPartialUsageContext(t, body)
		bodyReleased := false
		ctx, popRelease := PushServiceRequestBodyRelease(context.Background(), c, func(_ *Account) {
			bodyReleased = true
		})
		defer popRelease()

		svc := &OpenAIGatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"req_native_failover"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}

		res, err := svc.handleNativeAnthropicStreamingResponse(ctx, resp, c, account, "deepseek-v4", "deepseek-v4", "deepseek-v4", nil, time.Now())
		require.Nil(t, res)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.False(t, bodyReleased, "request body must stay unreleased for failover replay")
		require.Empty(t, rec.Body.String())
		require.Empty(t, rec.Header().Get("Content-Type"))
	})

	t.Run("genuine client cancel keeps client-disconnect handling", func(t *testing.T) {
		body := []byte(`{"model":"deepseek-v4","stream":true,"messages":[{"role":"user","content":"` + strings.Repeat("hello ", 60) + `"}]}`)
		clientCtx, cancel := context.WithCancel(context.Background())
		cancel()

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(clientCtx)
		stashCompatUpstreamRequestBody(c, account, body)

		svc := &OpenAIGatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}

		res, err := svc.handleNativeAnthropicStreamingResponse(clientCtx, resp, c, account, "deepseek-v4", "deepseek-v4", "deepseek-v4", nil, time.Now())
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.ClientDisconnect)
		require.Greater(t, res.Usage.InputTokens, 0)
	})

	t.Run("ping-only upstream cancel stays free without estimated input billing", func(t *testing.T) {
		body := []byte(`{"model":"deepseek-v4","stream":true,"messages":[{"role":"user","content":"` + strings.Repeat("hello ", 60) + `"}]}`)
		c, _ := newOpenAIPartialUsageContext(t, body)
		stashCompatUpstreamRequestBody(c, account, body)

		svc := &OpenAIGatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body: &timeoutErrReader{
				payload: []byte("event: ping\ndata: {\"type\":\"ping\"}\n\n"),
				err:     context.Canceled,
			},
		}

		res, err := svc.handleNativeAnthropicStreamingResponse(context.Background(), resp, c, account, "deepseek-v4", "deepseek-v4", "deepseek-v4", nil, time.Now())
		require.Error(t, err)
		require.ErrorIs(t, err, ErrUpstreamContextCanceled)
		require.NotNil(t, res)
		require.False(t, res.ClientDisconnect)
		require.Zero(t, res.Usage.InputTokens, "ping-only non-client upstream cancel must not bill estimated input")
		require.Zero(t, res.Usage.OutputTokens)
	})

	t.Run("empty upstream EOF commits SSE headers before flush", func(t *testing.T) {
		body := []byte(`{"model":"deepseek-v4","stream":true,"messages":[{"role":"user","content":"hello"}]}`)
		c, rec := newOpenAIPartialUsageContext(t, body)
		svc := &OpenAIGatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader("")),
		}

		_, err := svc.handleNativeAnthropicStreamingResponse(context.Background(), resp, c, account, "deepseek-v4", "deepseek-v4", "deepseek-v4", nil, time.Now())
		require.Error(t, err)
		require.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"))
	})
}
