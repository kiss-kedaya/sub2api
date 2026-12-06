//go:build unit

package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestFailoverExhausted_CorruptedGzip400ReturnsSanitized502(t *testing.T) {
	gin.SetMode(gin.TestMode)

	body := []byte(`{"error":{"code":400,"message":"请求体 JSON 格式错误: invalid character '\\x1f' looking for beginning of value","param":"","type":"invalid_request_error"}}`)

	makeFailover := func(passthrough bool) *service.UpstreamFailoverError {
		return &service.UpstreamFailoverError{
			StatusCode:           http.StatusBadRequest,
			ResponseBody:         body,
			ClientStatusCode:     http.StatusBadGateway,
			ClientMessage:        service.UpstreamCorruptedGzipClientMessage,
			AnthropicPassthrough: passthrough,
		}
	}

	t.Run("openai_gateway_handler", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		(&OpenAIGatewayHandler{}).handleFailoverExhausted(c, makeFailover(false), false)
		require.Equal(t, http.StatusBadGateway, rec.Code)
		require.Contains(t, rec.Body.String(), service.UpstreamCorruptedGzipClientMessage)
		require.NotContains(t, rec.Body.String(), `\x1f`)
	})

	t.Run("anthropic_gateway_handler_and_passthrough", func(t *testing.T) {
		for _, passthrough := range []bool{false, true} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			(&GatewayHandler{}).handleFailoverExhausted(c, makeFailover(passthrough), service.PlatformAnthropic, false)
			require.Equal(t, http.StatusBadGateway, rec.Code)
			require.Contains(t, rec.Body.String(), service.UpstreamCorruptedGzipClientMessage)
			require.NotContains(t, rec.Body.String(), `\x1f`)
		}
	})

	t.Run("gateway_chat_completions_exhausted", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		(&GatewayHandler{}).handleCCFailoverExhausted(c, makeFailover(false), false)
		require.Equal(t, http.StatusBadGateway, rec.Code)
		require.Contains(t, rec.Body.String(), service.UpstreamCorruptedGzipClientMessage)
		require.NotContains(t, rec.Body.String(), `\x1f`)
	})

	t.Run("gateway_responses_exhausted", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		(&GatewayHandler{}).handleResponsesFailoverExhausted(c, makeFailover(false), false)
		require.Equal(t, http.StatusBadGateway, rec.Code)
		require.Contains(t, rec.Body.String(), service.UpstreamCorruptedGzipClientMessage)
		require.NotContains(t, rec.Body.String(), `\x1f`)
	})
}
