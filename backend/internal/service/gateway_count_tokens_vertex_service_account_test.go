//go:build unit

package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Anthropic Vertex service_account 账号在 /v1/messages 走专属 Vertex builder，但
// count_tokens 没有 Vertex 分支：继续执行会把 Google access token 写进 x-api-key
// 发往 api.anthropic.com，401 后 HandleUpstreamError 还会永久禁用账号。守卫必须在
// 取 token、构造/发送上游请求、账号处罚之前返回 404，让客户端回落本地估算。
func TestForwardCountTokensVertexServiceAccountReturnsNotFoundWithoutUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", nil)

	account := &Account{
		ID:       9497,
		Platform: PlatformAnthropic,
		Type:     AccountTypeServiceAccount,
		Status:   StatusActive,
		Credentials: map[string]any{
			"project_id": "vertex-proj",
			"location":   "us-east5",
		},
	}
	parsed, err := ParseGatewayRequest(
		NewRequestBodyRef([]byte(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hello"}]}`)),
		PlatformAnthropic,
	)
	require.NoError(t, err)

	err = (&GatewayService{}).ForwardCountTokens(context.Background(), c, account, parsed)
	require.Equal(t, http.StatusNotFound, rec.Code, "body=%s", rec.Body.String())
	require.NoError(t, err)

	body := rec.Body.Bytes()
	require.Equal(t, "error", gjson.GetBytes(body, "type").String(), string(body))
	require.Equal(t, "not_found_error", gjson.GetBytes(body, "error.type").String(), string(body))
	require.Contains(t, gjson.GetBytes(body, "error.message").String(), "count_tokens", string(body))

	require.NotEqual(t, StatusError, account.Status)
	require.Empty(t, account.ErrorMessage)
}

// 守卫谓词带 PlatformAnthropic 限定，不改变 Gemini service_account 的既有 404 拦截。
func TestForwardCountTokensVertexServiceAccountGuardKeepsGeminiServiceAccountNotFound(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", nil)

	account := &Account{
		ID:       9498,
		Platform: PlatformGemini,
		Type:     AccountTypeServiceAccount,
		Credentials: map[string]any{
			"project_id": "vertex-proj",
			"location":   "us-central1",
		},
	}
	parsed, err := ParseGatewayRequest(
		NewRequestBodyRef([]byte(`{"model":"my-model","messages":[{"role":"user","content":"hello"}]}`)),
		PlatformAnthropic,
	)
	require.NoError(t, err)

	require.NoError(t, (&GatewayService{}).ForwardCountTokens(context.Background(), c, account, parsed))
	require.Equal(t, http.StatusNotFound, rec.Code)
	require.Equal(t, "not_found_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String(), rec.Body.String())
}
