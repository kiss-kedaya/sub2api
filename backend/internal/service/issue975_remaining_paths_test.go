//go:build unit

package service

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestExportedClientDisconnectOriginHelpers(t *testing.T) {
	gin.SetMode(gin.TestMode)

	liveCtx := context.Background()
	liveGin, _ := gin.CreateTestContext(httptest.NewRecorder())
	liveGin.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(liveCtx)

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	canceledGin, _ := gin.CreateTestContext(httptest.NewRecorder())
	canceledGin.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(canceledCtx)

	dlCtx, trigger := newManualDeadlineContext()
	trigger()
	dlGin, _ := gin.CreateTestContext(httptest.NewRecorder())
	dlGin.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(dlCtx)

	require.False(t, IsClientContextEnded(liveCtx, liveGin))
	require.False(t, IsGinClientContextEnded(liveGin))
	require.True(t, IsClientContextEnded(canceledCtx, liveGin))
	require.True(t, IsClientContextEnded(liveCtx, canceledGin))
	require.True(t, IsGinClientContextEnded(canceledGin))
	require.True(t, IsGinClientContextEnded(dlGin))

	require.False(t, IsClientContextErrorMatch(liveCtx, liveGin, context.Canceled))
	require.False(t, IsGinClientContextErrorMatch(liveGin, context.Canceled))
	require.True(t, IsClientContextErrorMatch(canceledCtx, liveGin, context.Canceled))
	require.True(t, IsGinClientContextErrorMatch(canceledGin, context.Canceled))
	require.False(t, IsClientContextErrorMatch(dlCtx, dlGin, context.Canceled), "must not cross-match deadline against cancel")
	require.True(t, IsClientContextErrorMatch(dlCtx, dlGin, context.DeadlineExceeded))

	require.False(t, IsClientStreamDisconnect(liveCtx, liveGin, false, false))
	require.True(t, IsGinClientStreamDisconnect(liveGin, true, false))
	require.True(t, IsGinClientStreamDisconnect(canceledGin, false, false))

	norm := NormalizeNonClientCancelError(context.Canceled)
	require.ErrorIs(t, norm, ErrUpstreamContextCanceled)
	require.NotErrorIs(t, norm, context.Canceled)
}

func TestGatewayForward_NonClientCancel_TransportAndNonStreaming(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newAccount := func() *Account {
		return &Account{
			ID:       9751,
			Name:     "anthropic-key",
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Status:   StatusActive,
			Credentials: map[string]any{
				"api_key":  "test-key-must-not-leak",
				"base_url": "https://api.example.com",
			},
		}
	}

	t.Run("transport non-client cancel returns failover error unbilled", func(t *testing.T) {
		body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hello"}]}`)
		parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), "")
		require.NoError(t, err)

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))

		svc := &GatewayService{
			cfg:              &config.Config{},
			httpUpstream:     &staticUpstreamClient{err: context.Canceled},
			rateLimitService: &RateLimitService{},
		}

		res, fwdErr := svc.Forward(context.Background(), c, newAccount(), parsed)
		require.Nil(t, res)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, fwdErr, &failoverErr, "non-client transport context.Canceled must remain failover-eligible")
		require.NotErrorIs(t, fwdErr, context.Canceled)
	})

	t.Run("non-streaming body read non-client cancel normalized and unbilled", func(t *testing.T) {
		body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"stream":false,"messages":[{"role":"user","content":"` + strings.Repeat("hello ", 40) + `"}]}`)
		parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), "")
		require.NoError(t, err)

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))

		svc := &GatewayService{
			cfg: &config.Config{},
			httpUpstream: &staticUpstreamClient{
				resp: &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}, "x-request-id": []string{"req_ns_1"}},
					Body:       &timeoutErrReader{err: context.Canceled},
				},
			},
			rateLimitService: &RateLimitService{},
		}

		res, fwdErr := svc.Forward(context.Background(), c, newAccount(), parsed)
		require.Nil(t, res, "non-client non-streaming read cancel must stay unbilled")
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, fwdErr, &failoverErr, "pre-write non-client non-streaming cancel must return *UpstreamFailoverError")
		require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
		require.ErrorIs(t, fwdErr, ErrUpstreamContextCanceled)
		require.NotErrorIs(t, fwdErr, context.Canceled)
	})

	t.Run("non-streaming body read non-client cancel after downstream write does not fail over", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		c.String(http.StatusOK, "partial")

		got := normalizeAnthropicNonStreamingReadError(c, &http.Response{Header: http.Header{}}, context.Canceled)
		var failoverErr *UpstreamFailoverError
		require.False(t, errors.As(got, &failoverErr))
		require.ErrorIs(t, got, ErrUpstreamContextCanceled)
		require.NotErrorIs(t, got, context.Canceled)
	})

	t.Run("non-streaming body read genuine client cancel keeps disconnect billing", func(t *testing.T) {
		body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"stream":false,"messages":[{"role":"user","content":"` + strings.Repeat("hello ", 40) + `"}]}`)
		parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), "")
		require.NoError(t, err)

		clientCtx, cancel := context.WithCancel(context.Background())
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body)).WithContext(clientCtx)

		svc := &GatewayService{
			cfg: &config.Config{},
			httpUpstream: &staticUpstreamClient{
				resp: &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}, "x-request-id": []string{"req_ns_2"}},
					Body: &callbackErrReader{
						onRead: cancel,
						err:    context.Canceled,
					},
				},
			},
			rateLimitService: &RateLimitService{},
		}

		res, fwdErr := svc.Forward(clientCtx, c, newAccount(), parsed)
		require.ErrorIs(t, fwdErr, context.Canceled)
		require.NotNil(t, res)
		require.True(t, res.ClientDisconnect)
		require.Greater(t, res.Usage.InputTokens+res.Usage.CacheReadInputTokens, 0)
	})
}

type callbackErrReader struct {
	onRead func()
	err    error
}

func (r *callbackErrReader) Read([]byte) (int, error) {
	if r.onRead != nil {
		r.onRead()
	}
	return 0, r.err
}

func (r *callbackErrReader) Close() error { return nil }

func TestGatewayBedrock_NonClientCancel_TransportAndNonStreaming(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newBedrockAccount := func() *Account {
		return &Account{
			ID:       9752,
			Name:     "bedrock-key",
			Platform: PlatformAnthropic,
			Type:     AccountTypeBedrock,
			Status:   StatusActive,
			Credentials: map[string]any{
				"auth_mode":  "apikey",
				"api_key":    "test-key-must-not-leak",
				"aws_region": "us-east-1",
			},
		}
	}

	t.Run("transport non-client cancel returns failover error unbilled", func(t *testing.T) {
		body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hello"}]}`)
		parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), "")
		require.NoError(t, err)

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))

		svc := &GatewayService{
			cfg:              &config.Config{},
			httpUpstream:     &staticUpstreamClient{err: context.Canceled},
			rateLimitService: &RateLimitService{},
		}

		res, fwdErr := svc.forwardBedrock(context.Background(), c, newBedrockAccount(), parsed, time.Now())
		require.Nil(t, res)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, fwdErr, &failoverErr, "non-client Bedrock transport cancel must remain failover-eligible")
		require.NotErrorIs(t, fwdErr, context.Canceled)
	})

	t.Run("non-streaming body read non-client cancel normalized and unbilled", func(t *testing.T) {
		body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"stream":false,"messages":[{"role":"user","content":"` + strings.Repeat("hello ", 40) + `"}]}`)
		parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), "")
		require.NoError(t, err)

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))

		svc := &GatewayService{
			cfg: &config.Config{},
			httpUpstream: &staticUpstreamClient{
				resp: &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}, "x-amzn-requestid": []string{"aws_req_1"}},
					Body:       &timeoutErrReader{err: context.Canceled},
				},
			},
			rateLimitService: &RateLimitService{},
		}

		res, fwdErr := svc.forwardBedrock(context.Background(), c, newBedrockAccount(), parsed, time.Now())
		require.Nil(t, res)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, fwdErr, &failoverErr, "pre-write Bedrock non-client non-streaming cancel must return *UpstreamFailoverError")
		require.ErrorIs(t, fwdErr, ErrUpstreamContextCanceled)
		require.NotErrorIs(t, fwdErr, context.Canceled)
	})
}

func TestAntigravityNonStreaming_NonClientCancelNormalizedAndUnbilled(t *testing.T) {
	gin.SetMode(gin.TestMode)

	svc := &AntigravityGatewayService{
		settingService: &SettingService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}},
	}

	t.Run("gemini non-streaming upstream cancel normalized without clientDisconnect", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", nil)

		res, err := svc.handleGeminiStreamToNonStreaming(c, &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}, time.Now())
		require.Nil(t, res)
		require.ErrorIs(t, err, ErrUpstreamContextCanceled)
		require.NotErrorIs(t, err, context.Canceled)
	})

	t.Run("gemini non-streaming genuine client cancel preserves clientDisconnect", func(t *testing.T) {
		clientCtx, cancel := context.WithCancel(context.Background())
		cancel()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", nil).WithContext(clientCtx)

		res, err := svc.handleGeminiStreamToNonStreaming(c, &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}, time.Now())
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.clientDisconnect)
	})

	t.Run("claude non-streaming upstream cancel normalized without clientDisconnect", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		raw, res, err := svc.collectClaudeStreamResponse(c, &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}, time.Now(), "claude-sonnet-4-5")
		require.Nil(t, raw)
		require.Nil(t, res)
		require.ErrorIs(t, err, ErrUpstreamContextCanceled)
		require.NotErrorIs(t, err, context.Canceled)
	})

	t.Run("claude non-streaming genuine client cancel preserves clientDisconnect", func(t *testing.T) {
		clientCtx, cancel := context.WithCancel(context.Background())
		cancel()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(clientCtx)

		raw, res, err := svc.collectClaudeStreamResponse(c, &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}, time.Now(), "claude-sonnet-4-5")
		require.Nil(t, raw)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.clientDisconnect)
	})
}

func TestDeepSeekHostedSearch_NonClientCancelNotClientDisconnect(t *testing.T) {
	t.Run("round 1 upstream transport non-client cancel stays failover-eligible and unbilled", func(t *testing.T) {
		svc, c, _, account, body := hostedSearchFixture(t, &hostedSearchUpstream{}, true, "auto", false)
		svc.httpUpstream = &staticUpstreamClient{err: context.Canceled}

		result, handled, err := svc.forwardDeepSeekHostedSearch(context.Background(), c, account, body)
		require.True(t, handled)
		require.Nil(t, result)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr, "round 1 non-client transport cancel must remain failover-eligible")
		require.NotErrorIs(t, err, context.Canceled)
	})

	t.Run("genuine client cancel sets ClientDisconnect", func(t *testing.T) {
		clientCtx, cancel := context.WithCancel(context.Background())
		cancel()
		svc, c, _, account, body := hostedSearchFixture(t, &hostedSearchUpstream{}, true, "auto", false)
		c.Request = c.Request.WithContext(clientCtx)

		result, handled, err := svc.forwardDeepSeekHostedSearch(clientCtx, c, account, body)
		require.True(t, handled)
		require.ErrorIs(t, err, context.Canceled)
		require.NotNil(t, result)
		require.True(t, result.ClientDisconnect)
	})
}

func TestOpenAIStreams_NonClientCancelZeroOutputUnbilled(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("applyIncompleteOpenAIStreamUsageWithCap keeps zero-output ErrUpstreamContextCanceled free", func(t *testing.T) {
		res := &openaiStreamingResult{
			usage:            &OpenAIUsage{},
			incompleteStream: true,
			clientDisconnect: false,
		}
		body := []byte(`{"model":"gpt-5.4","input":"` + strings.Repeat("hello ", 80) + `","stream":true}`)
		applyIncompleteOpenAIStreamUsageWithCap(&Account{ID: 9753}, res, body, 0, false, 0, "gpt-5.4", ErrUpstreamContextCanceled)
		require.Zero(t, res.usage.InputTokens)
		require.Zero(t, res.usage.CacheReadInputTokens)
		require.Zero(t, res.usage.OutputTokens)
	})

	t.Run("responses pre-output non-client cancel fails over without StreamEndedWithoutTerminal billing", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","input":"` + strings.Repeat("hello ", 80) + `","stream":true}`)
		c, _ := newOpenAIPartialUsageContext(t, body)
		svc := &OpenAIGatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}

		streamRes, err := svc.handleStreamingResponse(context.Background(), resp, c, newOpenAIPartialUsageAccount(false), time.Now(), "gpt-5.4", "gpt-5.4")
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.False(t, failoverErr.StreamEndedWithoutTerminal, "pre-output non-client cancel must not bill input even if failover exhausts")
		applyIncompleteOpenAIStreamUsageWithCap(newOpenAIPartialUsageAccount(false), streamRes, body, 0, false, 0, "gpt-5.4", err)
		require.Zero(t, streamRes.usage.InputTokens)
		require.Zero(t, streamRes.usage.OutputTokens)
	})

	t.Run("passthrough pre-output non-client cancel fails over without StreamEndedWithoutTerminal billing", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","input":"` + strings.Repeat("hello ", 80) + `","stream":true}`)
		c, _ := newOpenAIPartialUsageContext(t, body)
		svc := &OpenAIGatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}

		streamRes, err := svc.handleStreamingResponsePassthrough(context.Background(), resp, c, newOpenAIPartialUsageAccount(true), time.Now(), "gpt-5.4", "gpt-5.4")
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.False(t, failoverErr.StreamEndedWithoutTerminal, "passthrough pre-output non-client cancel must not bill input even if failover exhausts")
		applyIncompletePassthroughStreamUsageWithCap(newOpenAIPartialUsageAccount(true), streamRes, body, 0, false, 0, "gpt-5.4", err)
		require.Zero(t, streamRes.usage.InputTokens)
		require.Zero(t, streamRes.usage.OutputTokens)
	})

	t.Run("newOpenAIRawStreamTruncatedFailoverError suppresses StreamEndedWithoutTerminal only on zero-output ErrUpstreamContextCanceled", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		account := &Account{ID: 9757, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

		var emptyTally compatChatTally
		nonClientCancelErr := newOpenAIRawStreamTruncatedFailoverError(c, account, "req_raw_1", ErrUpstreamContextCanceled, &emptyTally)
		require.NotNil(t, nonClientCancelErr)
		require.Equal(t, http.StatusBadGateway, nonClientCancelErr.StatusCode)
		require.False(t, nonClientCancelErr.StreamEndedWithoutTerminal,
			"zero-output non-client ErrUpstreamContextCanceled must not mark StreamEndedWithoutTerminal")
		require.ErrorIs(t, nonClientCancelErr, ErrUpstreamContextCanceled)

		var refusalTally compatChatTally
		refusalTally.AddPayload(`{"choices":[{"delta":{"refusal":"Sorry, I cannot help with that request."}}]}`)
		require.Greater(t, refusalTally.EstimateTokens(), 0)
		bufferedRefusalCancelErr := newOpenAIRawStreamTruncatedFailoverError(c, account, "req_raw_refusal", ErrUpstreamContextCanceled, &refusalTally)
		require.NotNil(t, bufferedRefusalCancelErr)
		require.True(t, bufferedRefusalCancelErr.StreamEndedWithoutTerminal,
			"buffered refusal/output before ErrUpstreamContextCanceled must remain billable via StreamEndedWithoutTerminal=true")

		ordinaryTruncErr := newOpenAIRawStreamTruncatedFailoverError(c, account, "req_raw_2", ErrOpenAIUpstreamStreamTruncated, nil)
		require.NotNil(t, ordinaryTruncErr)
		require.True(t, ordinaryTruncErr.StreamEndedWithoutTerminal,
			"ordinary stream truncation must preserve StreamEndedWithoutTerminal=true")
	})

	t.Run("openAICompatStreamEnd skips StreamEndedWithoutTerminal on ErrUpstreamContextCanceled", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		svc := &OpenAIGatewayService{}
		account := &Account{ID: 9754, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

		var captured error
		_, err := svc.openAICompatStreamEnd(c, account, "req_1", "gpt-5.4", "disconnected", true,
			newOpenAIUpstreamStreamReadError(ErrUpstreamContextCanceled),
			func(cause error) (*OpenAIForwardResult, error) {
				captured = cause
				return nil, cause
			},
		)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Same(t, err, captured)
		require.False(t, failoverErr.StreamEndedWithoutTerminal)
	})

	t.Run("shouldClassifyOpenAIUpstreamStreamReadError distinguishes live vs canceled context", func(t *testing.T) {
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		require.True(t, shouldClassifyOpenAIUpstreamStreamReadError(context.Canceled, context.Background()))
		require.False(t, shouldClassifyOpenAIUpstreamStreamReadError(context.Canceled, canceledCtx))
		require.False(t, shouldClassifyOpenAIUpstreamStreamReadError(context.Canceled))
	})

	t.Run("readOpenAICompatBufferedTerminal normalizes non-client cancel and keeps client cancel", func(t *testing.T) {
		svc := &OpenAIGatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		liveGin, _ := gin.CreateTestContext(httptest.NewRecorder())
		liveGin.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		_, _, _, _, _, _, liveErr := svc.readOpenAICompatBufferedTerminal(&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}, liveGin, "test_buffered", "req_buf_1")
		var readErr *openAICompatBufferedReadError
		require.ErrorAs(t, liveErr, &readErr)
		require.ErrorIs(t, liveErr, ErrUpstreamContextCanceled)
		require.NotErrorIs(t, liveErr, context.Canceled)

		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		canceledGin, _ := gin.CreateTestContext(httptest.NewRecorder())
		canceledGin.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(canceledCtx)
		_, _, _, _, _, _, goneErr := svc.readOpenAICompatBufferedTerminal(&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}, canceledGin, "test_buffered", "req_buf_2")
		var gone *compatClientGoneError
		require.ErrorAs(t, goneErr, &gone)
	})

	t.Run("chat fallback streams normalize non-client cancel with zero-output unbilled", func(t *testing.T) {
		body := []byte(`{"model":"deepseek-chat","stream":true,"messages":[{"role":"user","content":"` + strings.Repeat("hello ", 80) + `"}]}`)
		svc := &OpenAIGatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}

		cMsg, _ := gin.CreateTestContext(httptest.NewRecorder())
		cMsg.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		stashCompatUpstreamRequestBody(cMsg, &Account{ID: 9755}, body)
		resMsg, errMsg := svc.streamChatCompletionsAsAnthropic(cMsg, &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}, "deepseek-chat", "deepseek-chat", "deepseek-chat", nil, nil, time.Now())
		require.ErrorIs(t, errMsg, ErrUpstreamContextCanceled)
		require.NotErrorIs(t, errMsg, context.Canceled)
		require.NotNil(t, resMsg)
		require.False(t, resMsg.ClientDisconnect)
		require.Zero(t, resMsg.Usage.InputTokens)
		require.Zero(t, resMsg.Usage.OutputTokens)

		cResp, _ := gin.CreateTestContext(httptest.NewRecorder())
		cResp.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		stashCompatUpstreamRequestBody(cResp, &Account{ID: 9756}, body)
		resResp, errResp := svc.streamChatCompletionsAsResponses(cResp, &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &timeoutErrReader{err: context.Canceled},
		}, "deepseek-chat", nil, nil, false, nil, nil, "deepseek-chat", "deepseek-chat", nil, nil, time.Now())
		require.ErrorIs(t, errResp, ErrUpstreamContextCanceled)
		require.NotErrorIs(t, errResp, context.Canceled)
		require.NotNil(t, resResp)
		require.False(t, resResp.ClientDisconnect)
		require.Zero(t, resResp.Usage.InputTokens)
		require.Zero(t, resResp.Usage.OutputTokens)
	})
}

func TestOpenAIWS_NonClientCancelNormalizedAndRetryable(t *testing.T) {
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	svc := &OpenAIGatewayService{}
	liveDialErr := svc.mapOpenAIWSPassthroughDialError(context.Background(), context.Canceled, 0, nil)
	require.ErrorIs(t, liveDialErr, ErrUpstreamContextCanceled)
	require.NotErrorIs(t, liveDialErr, context.Canceled)

	clientDialErr := svc.mapOpenAIWSPassthroughDialError(canceledCtx, context.Canceled, 0, nil)
	require.ErrorIs(t, clientDialErr, context.Canceled)

	turnErr := wrapOpenAIWSIngressTurnError("read_upstream", context.Canceled, false)
	require.True(t, isOpenAIWSIngressTurnRetryable(context.Background(), turnErr),
		"non-client upstream cancel before downstream write must stay retryable")
	require.False(t, isOpenAIWSIngressTurnRetryable(canceledCtx, turnErr),
		"confirmed client cancel must not retry")

	clientDisconnectErr := wrapOpenAIWSIngressTurnError(
		"write_client",
		errors.Join(ErrOpenAIWSClientDisconnected, context.Canceled),
		false,
	)
	require.False(t, isOpenAIWSIngressTurnRetryable(context.Background(), clientDisconnectErr),
		"explicit downstream WS disconnect marker must not retry even while request ctx is still live")
}
