package service

import (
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
		require.Empty(t, rec.Body.String())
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
		require.Empty(t, rec.Body.String())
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
		require.False(t, res.nonClientInterrupted)
	})
}
