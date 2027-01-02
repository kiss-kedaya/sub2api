package service

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestForwardAsAnthropic_ForcedWebSearchToolChoice(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const (
		hostedWebSearchTool = `{"type":"web_search_20250305","name":"web_search","max_uses":8}`
		clientWebSearchTool = `{"name":"web_search","description":"Search our docs","input_schema":{"type":"object","properties":{"q":{"type":"string"}}}}`
		clientReadTool      = `{"name":"Read","input_schema":{"type":"object","properties":{}}}`

		forceWebSearch    = `{"type":"tool","name":"web_search"}`
		hostedChoice      = `{"type":"web_search"}`
		functionWebSearch = `{"type":"function","name":"web_search"}`
	)

	accounts := map[string]*Account{
		"api_key": {
			ID: 1, Name: "openai-apikey", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Concurrency: 1,
			Credentials: map[string]any{"api_key": "test-key", "base_url": "https://api.openai.com/v1"},
		},
		"oauth": {
			ID: 2, Name: "openai-oauth", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Concurrency: 1,
			Credentials: map[string]any{"access_token": "oauth-token", "chatgpt_account_id": "chatgpt-acc"},
		},
	}

	tests := []struct {
		name   string
		tools  string
		choice string
		want   string
	}{
		{"hosted", hostedWebSearchTool, forceWebSearch, hostedChoice},
		{"hosted_beside_function", clientReadTool + "," + hostedWebSearchTool, forceWebSearch, hostedChoice},
		{"client_function", clientWebSearchTool, forceWebSearch, functionWebSearch},
		{"client_function_with_hosted", hostedWebSearchTool + "," + clientWebSearchTool, forceWebSearch, functionWebSearch},
	}

	for accountName, account := range accounts {
		for _, tt := range tests {
			t.Run(fmt.Sprintf("%s/%s", accountName, tt.name), func(t *testing.T) {
				body := fmt.Appendf(nil, `{"model":"gpt-5.4","max_tokens":16,"stream":false,"messages":[{"role":"user","content":"search"}],"tools":[%s],"tool_choice":%s}`, tt.tools, tt.choice)
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))
				upstream := &httpUpstreamRecorder{resp: openAICompatSSECompletedResponse("resp_search", "gpt-5.4")}
				svc := &OpenAIGatewayService{httpUpstream: upstream, cfg: &config.Config{}}

				_, err := svc.ForwardAsAnthropic(context.Background(), c, account, body, "", "gpt-5.4")
				require.NoError(t, err)
				require.JSONEq(t, tt.want, gjson.GetBytes(upstream.lastBody, "tool_choice").Raw)
			})
		}
	}

	t.Run("grok_omits_forced_hosted_web_search_tool_choice", func(t *testing.T) {
		body := []byte(`{"model":"grok-4","max_tokens":32,"stream":false,"messages":[{"role":"user","content":"search"}],"tools":[` + clientReadTool + "," + hostedWebSearchTool + `],"tool_choice":` + forceWebSearch + `}`)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))
		c.Set("api_key", &APIKey{ID: 5401})
		account := &Account{
			ID:          54,
			Name:        "grok-apikey",
			Platform:    PlatformGrok,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Credentials: map[string]any{"api_key": "test-xai-key", "base_url": "https://api.x.ai/v1"},
		}
		upstream := &httpUpstreamRecorder{resp: openAICompatSSECompletedResponse("resp_grok_search", "grok-4")}
		svc := &OpenAIGatewayService{httpUpstream: upstream, cfg: &config.Config{}}

		_, err := svc.ForwardAsAnthropic(context.Background(), c, account, body, "search-session", "")
		require.NoError(t, err)
		require.False(t, gjson.GetBytes(upstream.lastBody, "tool_choice").Exists(), "xAI returns 422 on tool_choice={type:web_search}")
		require.JSONEq(t, `["function","web_search"]`, gjson.GetBytes(upstream.lastBody, "tools.#.type").Raw)
	})
}
