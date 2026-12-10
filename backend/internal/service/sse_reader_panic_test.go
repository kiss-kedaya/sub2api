package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type ssePanickingReader struct{}

func (ssePanickingReader) Read([]byte) (int, error) {
	panic("simulated SSE reader panic")
}

type ssePrefixThenPanicReader struct {
	prefix *bytes.Reader
}

func (r *ssePrefixThenPanicReader) Read(p []byte) (int, error) {
	if r.prefix.Len() > 0 {
		return r.prefix.Read(p)
	}
	panic("simulated mid-stream SSE reader panic")
}

type ssePanicHTTPUpstreamStub struct {
	HTTPUpstream
	resp *http.Response
}

func (u *ssePanicHTTPUpstreamStub) Do(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return u.resp, nil
}

func newPanickingSSEContextAndResponse(target string) (*gin.Context, *httptest.ResponseRecorder, *http.Response) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, target, nil)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(ssePanickingReader{}),
	}
	return c, rec, resp
}

func TestSSEReaderGoroutinesRecoverPanic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	baseCfg := &config.Config{Gateway: config.GatewayConfig{
		MaxLineSize:               defaultMaxLineSize,
		StreamDataIntervalTimeout: 1,
	}}
	start := time.Now()

	t.Run("GatewayService.handleStreamingResponse", func(t *testing.T) {
		svc := &GatewayService{cfg: baseCfg}
		c, rec, resp := newPanickingSSEContextAndResponse("/v1/messages")
		acct := &Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeAPIKey}
		res, err := svc.handleStreamingResponse(c.Request.Context(), resp, c, acct, start, "claude", "claude", false)
		require.ErrorIs(t, err, errGatewaySSEPanic)
		require.Equal(t, errGatewaySSEPanic, err)
		require.NotNil(t, res)
		require.False(t, res.clientDisconnect)
		require.True(t, res.incompleteStream)
		var failover *UpstreamFailoverError
		require.NotErrorAs(t, err, &failover)
		require.Empty(t, rec.Body.String())
	})

	t.Run("GatewayService.handleStreamingResponseAnthropicAPIKeyPassthrough", func(t *testing.T) {
		svc := &GatewayService{cfg: baseCfg}
		c, rec, resp := newPanickingSSEContextAndResponse("/v1/messages")
		acct := &Account{ID: 2, Platform: PlatformAnthropic, Type: AccountTypeAPIKey}
		res, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(c.Request.Context(), resp, c, acct, start, "claude")
		require.ErrorIs(t, err, errGatewaySSEPanic)
		require.Equal(t, errGatewaySSEPanic, err)
		require.NotNil(t, res)
		require.False(t, res.clientDisconnect)
		require.True(t, res.incompleteStream)
		var failover *UpstreamFailoverError
		require.NotErrorAs(t, err, &failover)
		require.Empty(t, rec.Body.String())
	})

	t.Run("GeminiMessagesCompatService.pipeOpenAIStreamAsGemini_KeepaliveGoroutine", func(t *testing.T) {
		svc := &GeminiMessagesCompatService{cfg: baseCfg}
		c, rec, _ := newPanickingSSEContextAndResponse("/v1beta/models/gemini-2.5-pro:streamGenerateContent")
		res, _, _, err := svc.pipeOpenAIStreamAsGemini(
			c.Request.Context(),
			c,
			ssePanickingReader{},
			"gemini-2.5-pro",
			APIProtocolChatCompletions,
			start,
			false,
			nil,
			time.Second,
		)
		require.ErrorIs(t, err, errGatewaySSEPanic)
		require.Equal(t, errGatewaySSEPanic, err)
		require.NotNil(t, res)
		require.False(t, res.ClientDisconnect)
		require.True(t, res.IncompleteStream)
		var failover *UpstreamFailoverError
		require.NotErrorAs(t, err, &failover)
		require.Contains(t, rec.Body.String(), `"error"`)
	})

	t.Run("GeminiMessagesCompatService.pipeOpenAIStreamAsGemini_MidStreamPanicEmitsErrorFrame", func(t *testing.T) {
		svc := &GeminiMessagesCompatService{cfg: baseCfg}
		c, rec, _ := newPanickingSSEContextAndResponse("/v1beta/models/gemini-2.5-pro:streamGenerateContent")
		prefix := "data: {\"id\":\"chatcmpl-1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial text\"}}]}\n\n"
		res, meteredTokens, _, err := svc.pipeOpenAIStreamAsGemini(
			c.Request.Context(),
			c,
			&ssePrefixThenPanicReader{prefix: bytes.NewReader([]byte(prefix))},
			"gemini-2.5-pro",
			APIProtocolChatCompletions,
			start,
			false,
			nil,
			time.Second,
		)
		require.ErrorIs(t, err, errGatewaySSEPanic)
		require.Equal(t, errGatewaySSEPanic, err)
		require.NotNil(t, res)
		require.False(t, res.ClientDisconnect)
		require.True(t, res.IncompleteStream)
		require.Greater(t, meteredTokens, 0)
		require.Contains(t, rec.Body.String(), "partial text")
		require.Contains(t, rec.Body.String(), `"error"`)
	})

	agSvc := &AntigravityGatewayService{settingService: &SettingService{cfg: baseCfg}}

	t.Run("AntigravityGatewayService.handleGeminiStreamingResponse", func(t *testing.T) {
		c, rec, resp := newPanickingSSEContextAndResponse("/v1beta/models/gemini:streamGenerateContent")
		res, err := agSvc.handleGeminiStreamingResponse(c, resp, start)
		require.ErrorIs(t, err, errAntigravitySSEPanic)
		require.Equal(t, errAntigravitySSEPanic, err)
		require.NotNil(t, res)
		require.False(t, res.clientDisconnect)
		var failover *UpstreamFailoverError
		require.NotErrorAs(t, err, &failover)
		require.Contains(t, rec.Body.String(), "event: error")
		require.Contains(t, rec.Body.String(), "stream_read_error")
	})

	t.Run("AntigravityGatewayService.handleGeminiStreamToNonStreaming", func(t *testing.T) {
		c, _, resp := newPanickingSSEContextAndResponse("/v1beta/models/gemini:generateContent")
		_, err := agSvc.handleGeminiStreamToNonStreaming(c, resp, start)
		require.ErrorIs(t, err, errAntigravitySSEPanic)
		var failover *UpstreamFailoverError
		require.NotErrorAs(t, err, &failover)
	})

	t.Run("AntigravityGatewayService.collectClaudeStreamResponse", func(t *testing.T) {
		c, _, resp := newPanickingSSEContextAndResponse("/v1/messages")
		_, _, err := agSvc.collectClaudeStreamResponse(c, resp, start, "claude")
		require.ErrorIs(t, err, errAntigravitySSEPanic)
		var failover *UpstreamFailoverError
		require.NotErrorAs(t, err, &failover)
	})

	t.Run("AntigravityGatewayService.handleClaudeStreamingResponse", func(t *testing.T) {
		c, rec, resp := newPanickingSSEContextAndResponse("/v1/messages")
		res, err := agSvc.handleClaudeStreamingResponse(c, resp, start, "claude")
		require.ErrorIs(t, err, errAntigravitySSEPanic)
		require.Equal(t, errAntigravitySSEPanic, err)
		require.NotNil(t, res)
		require.False(t, res.clientDisconnect)
		var failover *UpstreamFailoverError
		require.NotErrorAs(t, err, &failover)
		require.Empty(t, rec.Body.String())
	})

	t.Run("AntigravityGatewayService.startAntigravityCompatScanner", func(t *testing.T) {
		events, stop, _ := agSvc.startAntigravityCompatScanner(ssePanickingReader{})
		defer stop()
		ev, ok := <-events
		require.True(t, ok)
		require.ErrorIs(t, ev.err, errAntigravitySSEPanic)
	})

	t.Run("AntigravityGatewayService.handleChatCompletionsStreamingFromAntigravity", func(t *testing.T) {
		c, rec, resp := newPanickingSSEContextAndResponse("/v1/chat/completions")
		res, err := agSvc.handleChatCompletionsStreamingFromAntigravity(c, resp, start, "claude", true)
		require.ErrorIs(t, err, errAntigravitySSEPanic)
		require.Equal(t, errAntigravitySSEPanic, err)
		require.NotNil(t, res)
		require.False(t, res.clientDisconnect)
		var failover *UpstreamFailoverError
		require.NotErrorAs(t, err, &failover)
		require.Empty(t, rec.Body.String())
	})

	t.Run("AntigravityGatewayService.streamUpstreamResponse", func(t *testing.T) {
		c, _, resp := newPanickingSSEContextAndResponse("/v1/messages")
		res := agSvc.streamUpstreamResponse(c, resp, start)
		require.NotNil(t, res)
		require.False(t, res.clientDisconnect)
		require.True(t, res.nonClientInterrupted)
		require.ErrorIs(t, res.streamErr, errAntigravitySSEPanic)
	})

	t.Run("AntigravityGatewayService.ForwardUpstream_PanicAfterTextDeltaSettlesMeteredOutput", func(t *testing.T) {
		prefix := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Hello world from upstream before panic!\"}}\n\n"
		upstream := &ssePanicHTTPUpstreamStub{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(&ssePrefixThenPanicReader{prefix: bytes.NewReader([]byte(prefix))}),
			},
		}
		svc := &AntigravityGatewayService{
			settingService: &SettingService{cfg: baseCfg},
			httpUpstream:   upstream,
		}
		reqBody := []byte(`{"model":"claude-sonnet-4-5","max_tokens":256,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(reqBody))
		acct := &Account{
			ID:       93009,
			Name:     "ag-upstream-panic",
			Platform: PlatformAntigravity,
			Type:     AccountTypeUpstream,
			Credentials: map[string]any{
				"base_url": "https://upstream.example.com",
				"api_key":  "test-key",
			},
		}

		res, err := svc.ForwardUpstream(context.Background(), c, acct, reqBody)
		require.ErrorIs(t, err, errAntigravitySSEPanic)
		require.NotNil(t, res)
		require.False(t, res.ClientDisconnect)
		require.True(t, res.IncompleteStream)
		require.Greater(t, res.Usage.OutputTokens, 0, "metered output must be settled on mid-stream panic")
		require.Zero(t, res.Usage.InputTokens, "non-client interruption must not apply input estimate")
		var failover *UpstreamFailoverError
		require.NotErrorAs(t, err, &failover)
	})

	t.Run("AntigravityGatewayService.ForwardUpstream_PanicAfterMessageStopKeepsCompletedResponseNotIncomplete", func(t *testing.T) {
		prefix := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_done\",\"model\":\"claude-sonnet-4-5\",\"usage\":{\"input_tokens\":100,\"output_tokens\":0}}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
		upstream := &ssePanicHTTPUpstreamStub{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(&ssePrefixThenPanicReader{prefix: bytes.NewReader([]byte(prefix))}),
			},
		}
		svc := &AntigravityGatewayService{
			settingService: &SettingService{cfg: baseCfg},
			httpUpstream:   upstream,
		}
		reqBody := []byte(`{"model":"claude-sonnet-4-5","max_tokens":256,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(reqBody))
		acct := &Account{
			ID:       93010,
			Name:     "ag-upstream-panic-post-stop",
			Platform: PlatformAntigravity,
			Type:     AccountTypeUpstream,
			Credentials: map[string]any{
				"base_url": "https://upstream.example.com",
				"api_key":  "test-key",
			},
		}

		res, err := svc.ForwardUpstream(context.Background(), c, acct, reqBody)
		require.ErrorIs(t, err, errAntigravitySSEPanic)
		require.NotNil(t, res)
		require.False(t, res.ClientDisconnect)
		require.False(t, res.IncompleteStream, "panic after message_stop must not mark completed response incomplete")
		require.Equal(t, 100, res.Usage.InputTokens)
		require.Zero(t, res.Usage.OutputTokens)
		require.True(t, shouldWaiveZeroOutputUserCharge(zeroOutputBillingWaiveInput{
			UsageLog:         &UsageLog{InputTokens: res.Usage.InputTokens, OutputTokens: res.Usage.OutputTokens},
			Cost:             &CostBreakdown{TotalCost: 0.01, ActualCost: 0.01},
			ClientDisconnect: res.ClientDisconnect,
			IncompleteStream: res.IncompleteStream,
		}), "completed zero-output response followed by trailing panic must keep PR #1012 waiver")
	})
}
