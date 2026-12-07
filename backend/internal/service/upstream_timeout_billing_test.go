//go:build unit

package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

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
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
				return ctx, cancel
			},
			sendErr:        context.DeadlineExceeded,
			wantNotSentTag: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clientCtx, cancel := tc.cancelClient()
			defer cancel()

			svc := &OpenAIGatewayService{
				cfg: &config.Config{},
				httpUpstream: headerCancelUpstreamFunc(func(req *http.Request) (*http.Response, error) {
					if tc.name == "genuine client deadline exceeded stays billable" {
						<-clientCtx.Done()
					} else {
						cancel()
						<-req.Context().Done()
					}
					return nil, tc.sendErr
				}),
			}
			req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-5.4","input":"hello"}`))
			_, err := svc.doOpenAIUpstreamWithHeaderCancel(clientCtx, req, "", &Account{ID: 1})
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
