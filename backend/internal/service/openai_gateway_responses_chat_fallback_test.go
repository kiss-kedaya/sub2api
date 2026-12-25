//go:build unit

package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestForwardResponses_ForceChatCompletionsRoutesNonStreamingToChatCompletions(t *testing.T) {
	gin.SetMode(gin.TestMode)

	body := []byte(`{"model":"gpt-5.4","input":"hello","stream":false,"service_tier":"priority"}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}, "x-request-id": []string{"rid_resp_chat_json"}},
		Body: io.NopCloser(strings.NewReader(
			`{"id":"chatcmpl_json","object":"chat.completion","model":"gpt-5.4","service_tier":"default","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5,"prompt_tokens_details":{"cached_tokens":1}}}`,
		)),
	}}
	svc := &OpenAIGatewayService{
		cfg:          rawChatCompletionsTestConfig(),
		httpUpstream: upstream,
	}
	SetActualOpenAIUpstreamEndpoint(c, "/v1/responses")

	result, err := svc.Forward(context.Background(), c, forceChatResponsesFallbackAccount(), body)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, "http://upstream.example/v1/chat/completions", upstream.lastReq.URL.String())
	require.Equal(t, "/v1/chat/completions", GetActualOpenAIUpstreamEndpoint(c))
	require.Equal(t, HTTPUpstreamProfileOpenAI, HTTPUpstreamProfileFromContext(upstream.lastReq.Context()))
	require.Equal(t, "hello", gjson.GetBytes(upstream.lastBody, "messages.0.content").String())
	require.False(t, gjson.GetBytes(upstream.lastBody, "input").Exists())
	require.Equal(t, "response", gjson.Get(rec.Body.String(), "object").String())
	require.Equal(t, "ok", gjson.Get(rec.Body.String(), "output.0.content.0.text").String())
	require.Equal(t, 3, result.Usage.InputTokens)
	require.Equal(t, 2, result.Usage.OutputTokens)
	require.Equal(t, 1, result.Usage.CacheReadInputTokens)
	require.NotNil(t, result.ServiceTier)
	require.Equal(t, "priority", *result.ServiceTier)
	require.Equal(t, "default", result.UpstreamResponseServiceTier)
	require.False(t, result.Stream)
}

// Scenario: 第三方无推理模型不收到兼容档位。
func TestForwardResponses_ForceChatCompletionsOmitsNoneReasoningEffort(t *testing.T) {
	gin.SetMode(gin.TestMode)

	body := []byte(`{"model":"company-coding-model","input":"hello","reasoning":{"effort":"none"},"stream":false}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(
			`{"id":"chatcmpl_none","object":"chat.completion","model":"company-coding-model","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
		)),
	}}
	svc := &OpenAIGatewayService{
		cfg:          rawChatCompletionsTestConfig(),
		httpUpstream: upstream,
	}

	result, err := svc.Forward(context.Background(), c, forceChatResponsesFallbackAccount(), body)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, "company-coding-model", gjson.GetBytes(upstream.lastBody, "model").String())
	require.False(t, gjson.GetBytes(upstream.lastBody, "reasoning_effort").Exists())
	require.Nil(t, result.ReasoningEffort)
}

func TestForwardResponses_PassthroughFlagWithUnsupportedResponsesUsesAccountMapping(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, path := range []string{"/v1/responses", "/v1/responses/compact"} {
		path := path
		t.Run(path, func(t *testing.T) {
			body := []byte(`{"model":"gpt-5.4-channel","input":"hello","stream":false}`)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")

			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body: io.NopCloser(strings.NewReader(
					`{"id":"chatcmpl_mapping","object":"chat.completion","model":"gpt-5.4-account","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
				)),
			}}
			svc := &OpenAIGatewayService{
				cfg:          rawChatCompletionsTestConfig(),
				httpUpstream: upstream,
			}
			account := rawChatCompletionsTestAccount()
			account.Credentials["model_mapping"] = map[string]any{
				"gpt-5.4-channel": "gpt-5.4-account",
			}
			account.Credentials["compact_model_mapping"] = map[string]any{
				"gpt-5.4-account": "gpt-5.4-compact",
			}
			account.Extra = map[string]any{
				"openai_passthrough":                true,
				openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
			}

			result, err := svc.Forward(context.Background(), c, account, body)
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, "http://upstream.example/v1/chat/completions", upstream.lastReq.URL.String())
			require.Equal(t, "gpt-5.4-account", gjson.GetBytes(upstream.lastBody, "model").String())
		})
	}
}

func TestForwardResponses_ForceChatCompletionsRoutesStreamingToChatCompletions(t *testing.T) {
	gin.SetMode(gin.TestMode)

	body := []byte(`{"model":"gpt-5.4","input":"hello","stream":true}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	upstreamBody := strings.Join([]string{
		`data: {"id":"chatcmpl_stream","object":"chat.completion.chunk","model":"gpt-5.4","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl_stream","object":"chat.completion.chunk","model":"gpt-5.4","choices":[{"index":0,"delta":{"content":"he"},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl_stream","object":"chat.completion.chunk","model":"gpt-5.4","choices":[{"index":0,"delta":{"content":"llo"},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl_stream","object":"chat.completion.chunk","model":"gpt-5.4","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		"",
		`data: {"id":"chatcmpl_stream","object":"chat.completion.chunk","model":"gpt-5.4","choices":[],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_resp_chat_stream"}},
		Body:       io.NopCloser(strings.NewReader(upstreamBody)),
	}}
	svc := &OpenAIGatewayService{
		cfg:          rawChatCompletionsTestConfig(),
		httpUpstream: upstream,
	}

	result, err := svc.Forward(context.Background(), c, forceChatResponsesFallbackAccount(), body)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, "http://upstream.example/v1/chat/completions", upstream.lastReq.URL.String())
	require.True(t, gjson.GetBytes(upstream.lastBody, "stream_options.include_usage").Bool())
	require.Contains(t, rec.Body.String(), "event: response.output_text.delta")
	require.Contains(t, rec.Body.String(), `"delta":"he"`)
	require.Contains(t, rec.Body.String(), "event: response.completed")
	require.Contains(t, rec.Body.String(), `"input_tokens":4`)
	require.Contains(t, rec.Body.String(), "data: [DONE]")
	require.Equal(t, 4, result.Usage.InputTokens)
	require.Equal(t, 3, result.Usage.OutputTokens)
	require.True(t, result.Stream)
	require.NotNil(t, result.FirstTokenMs)
}

func TestForwardResponses_ChatFallbackRejectsInvalidToolArgumentsAtOutputLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)

	body := []byte(`{"model":"deepseek-v4-flash","input":"run the command","stream":true}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	upstreamBody := strings.Join([]string{
		`data: {"id":"chatcmpl_length_tool","object":"chat.completion.chunk","model":"deepseek-v4-flash","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_length","type":"function","function":{"name":"exec_command","arguments":"{\"cmd\":\"ssh root@HOST"}}]},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl_length_tool","object":"chat.completion.chunk","model":"deepseek-v4-flash","choices":[{"index":0,"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":4,"completion_tokens":6492,"total_tokens":6496}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_length_tool"}},
		Body:       io.NopCloser(strings.NewReader(upstreamBody)),
	}}
	svc := &OpenAIGatewayService{
		cfg:          rawChatCompletionsTestConfig(),
		httpUpstream: upstream,
	}

	result, err := svc.Forward(context.Background(), c, forceChatResponsesFallbackAccount(), body)
	require.ErrorContains(t, err, "invalid JSON")
	require.NotNil(t, result)
	require.Equal(t, 4, result.Usage.InputTokens)
	require.Equal(t, 6492, result.Usage.OutputTokens)
	require.NotContains(t, rec.Body.String(), "response.function_call_arguments.done")
	require.NotContains(t, rec.Body.String(), "response.output_item.done")
	require.NotContains(t, rec.Body.String(), "data: [DONE]")
}

func TestForwardResponses_DeepSeekReasoningOnlyStreamDoesNotLeakIntoVisibleText(t *testing.T) {
	gin.SetMode(gin.TestMode)

	body := []byte(`{"model":"deepseek-reasoner","input":"hello","stream":true}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	upstreamBody := strings.Join([]string{
		`data: {"id":"chatcmpl_reasoning","object":"chat.completion.chunk","model":"deepseek-reasoner","choices":[{"index":0,"delta":{"role":"assistant","content":null,"reasoning_content":""},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl_reasoning","object":"chat.completion.chunk","model":"deepseek-reasoner","choices":[{"index":0,"delta":{"reasoning_content":"private reasoning only"},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl_reasoning","object":"chat.completion.chunk","model":"deepseek-reasoner","choices":[{"index":0,"delta":{"content":""},"finish_reason":"length"}],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_deepseek_reasoning_responses_stream"}},
		Body:       io.NopCloser(strings.NewReader(upstreamBody)),
	}}
	svc := &OpenAIGatewayService{
		cfg:          rawChatCompletionsTestConfig(),
		httpUpstream: upstream,
	}

	result, err := svc.Forward(context.Background(), c, forceChatResponsesFallbackAccount(), body)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.Stream)
	require.Contains(t, rec.Body.String(), "event: response.reasoning_summary_text.delta")
	require.Contains(t, rec.Body.String(), `"delta":"private reasoning only"`)
	require.NotContains(t, rec.Body.String(), "event: response.output_text.delta")
	require.Contains(t, rec.Body.String(), `"status":"incomplete"`)
	require.Contains(t, rec.Body.String(), "data: [DONE]")
}

func TestForwardResponses_AutoSupportedAccountStillUsesResponsesEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)

	body := []byte(`{"model":"gpt-5.4","input":"hello","stream":false}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}, "x-request-id": []string{"rid_resp_native"}},
		Body: io.NopCloser(strings.NewReader(
			`{"id":"resp_native","object":"response","model":"gpt-5.4","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}],"status":"completed"}],"usage":{"input_tokens":5,"output_tokens":2,"total_tokens":7}}`,
		)),
	}}
	svc := &OpenAIGatewayService{
		cfg:          rawChatCompletionsTestConfig(),
		httpUpstream: upstream,
	}
	account := rawChatCompletionsTestAccount()
	account.Extra = map[string]any{
		openai_compat.ExtraKeyResponsesMode:      string(openai_compat.ResponsesSupportModeAuto),
		openai_compat.ExtraKeyResponsesSupported: true,
	}

	result, err := svc.Forward(context.Background(), c, account, body)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, "http://upstream.example/v1/responses", upstream.lastReq.URL.String())
	require.True(t, gjson.GetBytes(upstream.lastBody, "input").Exists())
	require.False(t, gjson.GetBytes(upstream.lastBody, "messages").Exists())
	require.Equal(t, "ok", gjson.Get(rec.Body.String(), "output.0.content.0.text").String())
}

func forceChatResponsesFallbackAccount() *Account {
	account := rawChatCompletionsTestAccount()
	account.Extra = map[string]any{
		openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
	}
	return account
}

func TestShouldPreemptivelyConvertInboundResponsesToChat(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		account *Account
		want    bool
	}{
		{name: "nil", want: false},
		{name: "oauth never", account: &Account{Type: AccountTypeOAuth, Platform: PlatformOpenAI}, want: false},
		{name: "unknown extra keeps responses", account: &Account{Type: AccountTypeAPIKey, Platform: PlatformOpenAI}, want: false},
		{name: "probe false still tries responses", account: &Account{Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Extra: map[string]any{openai_compat.ExtraKeyResponsesSupported: false}}, want: false},
		{name: "force chat", account: forceChatResponsesFallbackAccount(), want: true},
		{name: "force responses overrides probe false", account: &Account{Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Extra: map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceResponses), openai_compat.ExtraKeyResponsesSupported: false}}, want: false},
		{name: "cn chat protocol", account: &Account{Type: AccountTypeAPIKey, Platform: PlatformZhipu, Credentials: map[string]any{"api_protocol": APIProtocolChatCompletions}}, want: true},
		{name: "deepseek responses protocol", account: &Account{Type: AccountTypeAPIKey, Platform: PlatformDeepseek, Credentials: map[string]any{"api_protocol": APIProtocolResponses}}, want: false},
		{name: "kimi adaptive native", account: &Account{Type: AccountTypeAPIKey, Platform: PlatformKimi, Credentials: map[string]any{"api_protocol": APIProtocolAdaptive}}, want: false},
		{name: "zhipu adaptive no native", account: &Account{Type: AccountTypeAPIKey, Platform: PlatformZhipu, Credentials: map[string]any{"api_protocol": APIProtocolAdaptive}}, want: true},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, shouldPreemptivelyConvertInboundResponsesToChat(tt.account))
		})
	}
}

func TestShouldForwardOpenAIResponsesViaRawChatCompletions(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		account *Account
		want    bool
	}{
		{name: "nil", want: false},
		{name: "oauth never", account: &Account{Type: AccountTypeOAuth, Platform: PlatformOpenAI}, want: false},
		{name: "unknown extra keeps responses", account: &Account{Type: AccountTypeAPIKey, Platform: PlatformOpenAI}, want: false},
		{name: "probe false keeps inbound chat on raw CC", account: &Account{Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Extra: map[string]any{openai_compat.ExtraKeyResponsesSupported: false}}, want: true},
		{name: "force chat", account: forceChatResponsesFallbackAccount(), want: true},
		{name: "force responses overrides probe false", account: &Account{Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Extra: map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceResponses), openai_compat.ExtraKeyResponsesSupported: false}}, want: false},
		{name: "cn chat protocol", account: &Account{Type: AccountTypeAPIKey, Platform: PlatformZhipu, Credentials: map[string]any{"api_protocol": APIProtocolChatCompletions}}, want: true},
		{name: "deepseek responses protocol", account: &Account{Type: AccountTypeAPIKey, Platform: PlatformDeepseek, Credentials: map[string]any{"api_protocol": APIProtocolResponses}}, want: false},
		{name: "kimi adaptive native", account: &Account{Type: AccountTypeAPIKey, Platform: PlatformKimi, Credentials: map[string]any{"api_protocol": APIProtocolAdaptive}}, want: false},
		{name: "zhipu adaptive no native", account: &Account{Type: AccountTypeAPIKey, Platform: PlatformZhipu, Credentials: map[string]any{"api_protocol": APIProtocolAdaptive}}, want: true},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, shouldForwardOpenAIResponsesViaRawChatCompletions(tt.account))
		})
	}
}

func TestForwardResponses_ProbeFalseTriesVersionedResponsesThenFallsBackToChat(t *testing.T) {
	gin.SetMode(gin.TestMode)

	body := []byte(`{"model":"gpt-5.4","input":"hello","stream":false}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{
			StatusCode: http.StatusNotFound,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"not found"}}`)),
		},
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}, "x-request-id": []string{"rid_resp_chat_fallback"}},
			Body: io.NopCloser(strings.NewReader(
				`{"id":"chatcmpl_fallback","object":"chat.completion","model":"gpt-5.4","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`,
			)),
		},
	}}
	svc := &OpenAIGatewayService{
		cfg:          rawChatCompletionsTestConfig(),
		httpUpstream: upstream,
	}
	account := rawChatCompletionsTestAccount()
	account.Extra = map[string]any{openai_compat.ExtraKeyResponsesSupported: false}

	result, err := svc.Forward(context.Background(), c, account, body)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Len(t, upstream.requests, 2)
	require.Equal(t, "http://upstream.example/v1/responses", upstream.requests[0].URL.String())
	require.Equal(t, "http://upstream.example/v1/chat/completions", upstream.requests[1].URL.String())
	require.True(t, gjson.GetBytes(upstream.bodies[0], "input").Exists())
	require.Equal(t, "hello", gjson.GetBytes(upstream.bodies[1], "messages.0.content").String())
	require.Equal(t, "/v1/chat/completions", GetActualOpenAIUpstreamEndpoint(c))
	require.Equal(t, "ok", gjson.Get(rec.Body.String(), "output.0.content.0.text").String())
}

func TestForwardResponses_SupportedAccountKeepsResponsesOn400(t *testing.T) {
	gin.SetMode(gin.TestMode)

	body := []byte(`{"model":"gpt-5.4","input":"hello","stream":false}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusBadRequest,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"bad request"}}`)),
	}}
	svc := &OpenAIGatewayService{
		cfg:          rawChatCompletionsTestConfig(),
		httpUpstream: upstream,
	}
	account := rawChatCompletionsTestAccount()
	account.Extra = map[string]any{openai_compat.ExtraKeyResponsesSupported: true}

	_, err := svc.Forward(context.Background(), c, account, body)
	require.Error(t, err)
	require.Len(t, upstream.requests, 1)
	require.Equal(t, "http://upstream.example/v1/responses", upstream.requests[0].URL.String())
	require.True(t, gjson.GetBytes(upstream.lastBody, "input").Exists())
	require.NotEqual(t, "/v1/chat/completions", GetActualOpenAIUpstreamEndpoint(c))
}

// reasoningRecordingCache 记录 reasoning 缓存写入、并按需响应回查。
type reasoningRecordingCache struct {
	stubGatewayCache
	mu      sync.Mutex
	sets    map[string]string
	ttls    map[string]time.Duration
	getResp map[string]string
}

func (c *reasoningRecordingCache) SetReasoningContent(_ context.Context, itemID string, content string, ttl time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sets == nil {
		c.sets = make(map[string]string)
	}
	if c.ttls == nil {
		c.ttls = make(map[string]time.Duration)
	}
	c.sets[itemID] = content
	c.ttls[itemID] = ttl
	return nil
}

func (c *reasoningRecordingCache) BlockSession(_ context.Context, _ int64, _ string, _ time.Duration) error {
	return nil
}

func (c *reasoningRecordingCache) IsSessionBlocked(_ context.Context, _ int64, _ string) (bool, error) {
	return false, nil
}

func (c *reasoningRecordingCache) GetReasoningContent(_ context.Context, itemID string) (string, error) {
	if v, ok := c.getResp[itemID]; ok {
		return v, nil
	}
	return "", ErrReasoningContentNotFound
}

func (c *reasoningRecordingCache) snapshotSets() map[string]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]string, len(c.sets))
	for k, v := range c.sets {
		out[k] = v
	}
	return out
}

// 流式响应里的 reasoning_content 应按 reasoning item id 写入缓存，供后续轮次
// 客户端不回传明文 summary 时回注（DeepSeek thinking mode 400 修复的写入侧）。
func TestForwardResponses_ChatFallbackCachesStreamedReasoning(t *testing.T) {
	gin.SetMode(gin.TestMode)

	body := []byte(`{"model":"deepseek-reasoner","input":"hello","stream":true}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	upstreamBody := strings.Join([]string{
		`data: {"id":"chatcmpl_rc","object":"chat.completion.chunk","model":"deepseek-reasoner","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl_rc","object":"chat.completion.chunk","model":"deepseek-reasoner","choices":[{"index":0,"delta":{"reasoning_content":"think "},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl_rc","object":"chat.completion.chunk","model":"deepseek-reasoner","choices":[{"index":0,"delta":{"reasoning_content":"first"},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl_rc","object":"chat.completion.chunk","model":"deepseek-reasoner","choices":[{"index":0,"delta":{"content":"answer"},"finish_reason":"stop"}]}`,
		"",
		`data: {"id":"chatcmpl_rc","object":"chat.completion.chunk","model":"deepseek-reasoner","choices":[],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_reasoning_cache_stream"}},
		Body:       io.NopCloser(strings.NewReader(upstreamBody)),
	}}
	cache := &reasoningRecordingCache{}
	svc := &OpenAIGatewayService{
		cfg:          rawChatCompletionsTestConfig(),
		httpUpstream: upstream,
		cache:        cache,
	}

	result, err := svc.Forward(context.Background(), c, forceChatResponsesFallbackAccount(), body)
	require.NoError(t, err)
	require.NotNil(t, result)

	sets := cache.snapshotSets()
	require.Len(t, sets, 1, "应恰好缓存一个 reasoning item")
	for itemID, content := range sets {
		require.NotEmpty(t, itemID)
		require.Equal(t, "think first", content)
	}
}

// 请求侧：encrypted-only reasoning item 经缓存回查补回 reasoning_content；
// 只有真正 reasoning_text 可以回写，展示 summary 不能冒充完整思考。
func TestForwardResponses_ChatFallbackRestoresReasoningFromCache(t *testing.T) {
	gin.SetMode(gin.TestMode)

	body := []byte(`{
		"model":"deepseek-reasoner",
		"stream":false,
		"input":[
			{"type":"reasoning","id":"item_plain","summary":[{"type":"summary_text","text":"display summary, not full reasoning"}],"content":[{"type":"reasoning_text","text":"plain thinking"}]},
			{"type":"function_call","call_id":"call_0","name":"get_value","arguments":"{}"},
			{"type":"function_call_output","call_id":"call_0","output":"ok"},
			{"type":"reasoning","id":"item_enc1","summary":[],"encrypted_content":"opaque"},
			{"type":"function_call","call_id":"call_1","name":"get_value","arguments":"{}"},
			{"type":"function_call_output","call_id":"call_1","output":"ok"},
			{"type":"message","role":"user","content":[{"type":"input_text","text":"go on"}]}
		]
	}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}, "x-request-id": []string{"rid_reasoning_cache_restore"}},
		Body: io.NopCloser(strings.NewReader(
			`{"id":"chatcmpl_restore","object":"chat.completion","model":"deepseek-reasoner","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`,
		)),
	}}
	cache := &reasoningRecordingCache{
		getResp: map[string]string{"item_enc1": "cached thinking"},
	}
	svc := &OpenAIGatewayService{
		cfg:          rawChatCompletionsTestConfig(),
		httpUpstream: upstream,
		cache:        cache,
	}

	result, err := svc.Forward(context.Background(), c, forceChatResponsesFallbackAccount(), body)
	require.NoError(t, err)
	require.NotNil(t, result)

	// assistant 工具调用消息只使用真实 reasoning_text，不使用展示摘要。
	require.Equal(t, "plain thinking", gjson.GetBytes(upstream.lastBody, "messages.0.reasoning_content").String())
	require.Equal(t, "call_0", gjson.GetBytes(upstream.lastBody, "messages.0.tool_calls.0.id").String())
	require.Equal(t, "tool", gjson.GetBytes(upstream.lastBody, "messages.1.role").String())
	// encrypted-only 的 assistant 工具调用消息：reasoning_content 来自缓存回查。
	require.Equal(t, "cached thinking", gjson.GetBytes(upstream.lastBody, "messages.2.reasoning_content").String())
	require.Equal(t, "call_1", gjson.GetBytes(upstream.lastBody, "messages.2.tool_calls.0.id").String())
	require.Equal(t, "tool", gjson.GetBytes(upstream.lastBody, "messages.3.role").String())

	// 真实 reasoning_text 被回写进缓存；展示摘要不应进入缓存；TTL 必须收敛为 12 小时。
	require.Equal(t, "plain thinking", cache.snapshotSets()["item_plain"])
	require.NotContains(t, cache.snapshotSets()["item_plain"], "display summary")
	cache.mu.Lock()
	require.Equal(t, 12*time.Hour, cache.ttls["item_plain"])
	cache.mu.Unlock()
}

func TestShouldFallbackOpenAIResponsesToChatOnUnsupportedEndpoint(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	newCtx := func(path string) *gin.Context {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, path, nil)
		return c
	}

	unknownAcc := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	probeFalseAcc := &Account{
		ID: 2, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Extra: map[string]any{openai_compat.ExtraKeyResponsesSupported: false},
	}
	probeTrueAcc := &Account{
		ID: 3, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Extra: map[string]any{openai_compat.ExtraKeyResponsesSupported: true},
	}
	forceResponsesAcc := &Account{
		ID: 4, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Extra: map[string]any{
			openai_compat.ExtraKeyResponsesMode:      string(openai_compat.ResponsesSupportModeForceResponses),
			openai_compat.ExtraKeyResponsesSupported: false,
		},
	}

	tests := []struct {
		name        string
		account     *Account
		path        string
		status      int
		upstreamMsg string
		body        string
		want        bool
	}{
		{
			name:    "unknown account plain 404 page not found falls back",
			account: unknownAcc, path: "/v1/responses", status: http.StatusNotFound,
			body: `404 page not found`, want: true,
		},
		{
			name:    "unknown account invalid url 404 falls back",
			account: unknownAcc, path: "/v1/responses", status: http.StatusNotFound,
			upstreamMsg: `Invalid URL (POST /v1/responses)`,
			body:        `{"error":{"message":"Invalid URL (POST /v1/responses)","type":"invalid_request_error","param":null,"code":null}}`,
			want:        true,
		},
		{
			name:    "unknown account endpoint not found 404 falls back",
			account: unknownAcc, path: "/v1/responses", status: http.StatusNotFound,
			upstreamMsg: `endpoint not found`,
			body:        `{"error":{"message":"endpoint not found"}}`,
			want:        true,
		},
		{
			name:    "unknown account route not found 404 falls back",
			account: unknownAcc, path: "/v1/responses", status: http.StatusNotFound,
			upstreamMsg: `route not found`,
			body:        `{"error":{"message":"route not found"}}`,
			want:        true,
		},
		{
			name:    "probe false generic not found 404 falls back",
			account: probeFalseAcc, path: "/v1/responses", status: http.StatusNotFound,
			upstreamMsg: `not found`,
			body:        `{"error":{"message":"not found"}}`,
			want:        true,
		},
		{
			name:    "unknown account 405 method not allowed falls back",
			account: unknownAcc, path: "/v1/responses", status: http.StatusMethodNotAllowed,
			body: `405 Method Not Allowed`, want: true,
		},
		{
			name:    "relay configured-account model 404 does not fall back",
			account: unknownAcc, path: "/v1/responses", status: http.StatusNotFound,
			upstreamMsg: `Model "gpt-6.3-astra" is not supported by any configured account in this group`,
			body:        `{"error":{"message":"Model \"gpt-6.3-astra\" is not supported by any configured account in this group","type":"not_found_error"}}`,
			want:        false,
		},
		{
			name:    "probe false relay configured-account model 404 does not fall back",
			account: probeFalseAcc, path: "/v1/responses", status: http.StatusNotFound,
			upstreamMsg: `Model "gpt-6.3-astra" is not supported by any configured account in this group`,
			body:        `{"error":{"message":"Model \"gpt-6.3-astra\" is not supported by any configured account in this group","type":"not_found_error"}}`,
			want:        false,
		},
		{
			name:    "structured model_not_found 404 does not fall back",
			account: unknownAcc, path: "/v1/responses", status: http.StatusNotFound,
			upstreamMsg: "The model `gpt-6.3-astra` does not exist or you do not have access to it.",
			body:        `{"error":{"message":"The model ` + "`gpt-6.3-astra`" + ` does not exist or you do not have access to it.","type":"invalid_request_error","param":null,"code":"model_not_found"}}`,
			want:        false,
		},
		{
			name:    "sub2api MODEL_NOT_AVAILABLE 404 does not fall back",
			account: unknownAcc, path: "/v1/responses", status: http.StatusNotFound,
			upstreamMsg: `Model "gpt-6.3-astra" is not available.`,
			body:        `{"error":{"message":"Model \"gpt-6.3-astra\" is not available.","type":"model_not_found","code":"MODEL_NOT_AVAILABLE"}}`,
			want:        false,
		},
		{
			name:    "new-api no available channel 404 does not fall back",
			account: unknownAcc, path: "/v1/responses", status: http.StatusNotFound,
			upstreamMsg: `当前分组 default 下对于模型 gpt-6.3-astra 无可用渠道`,
			body:        `{"error":{"message":"当前分组 default 下对于模型 gpt-6.3-astra 无可用渠道","type":"new_api_error"}}`,
			want:        false,
		},
		{
			name:    "previous response not found 404 does not fall back",
			account: unknownAcc, path: "/v1/responses", status: http.StatusNotFound,
			upstreamMsg: `Previous response with id 'resp_123' not found.`,
			body:        `{"error":{"message":"Previous response with id 'resp_123' not found.","type":"invalid_request_error","param":"previous_response_id","code":"previous_response_not_found"}}`,
			want:        false,
		},
		{
			name:    "response resource not found 404 does not fall back",
			account: unknownAcc, path: "/v1/responses", status: http.StatusNotFound,
			upstreamMsg: `Response resp_123 not found`,
			body:        `{"error":{"type":"not_found_error","message":"Response resp_123 not found"}}`,
			want:        false,
		},
		{
			name:    "explicit openai_responses_supported true blocks transient 404 fallback",
			account: probeTrueAcc, path: "/v1/responses", status: http.StatusNotFound,
			upstreamMsg: `not found`,
			body:        `404 page not found`,
			want:        false,
		},
		{
			name:    "explicit openai_responses_supported true blocks transient 405 fallback",
			account: probeTrueAcc, path: "/v1/responses", status: http.StatusMethodNotAllowed,
			body: `405 Method Not Allowed`,
			want: false,
		},
		{
			name:    "force_responses blocks 404 fallback even when probe was false",
			account: forceResponsesAcc, path: "/v1/responses", status: http.StatusNotFound,
			body: `404 page not found`,
			want: false,
		},
		{
			name:    "compact path never falls back",
			account: unknownAcc, path: "/v1/responses/compact", status: http.StatusNotFound,
			body: `404 page not found`,
			want: false,
		},
		{
			name:    "oauth account never falls back",
			account: &Account{ID: 5, Platform: PlatformOpenAI, Type: AccountTypeOAuth}, path: "/v1/responses", status: http.StatusNotFound,
			body: `404 page not found`,
			want: false,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := shouldFallbackOpenAIResponsesToChatOnUnsupportedEndpoint(
				tc.account,
				newCtx(tc.path),
				tc.status,
				tc.upstreamMsg,
				[]byte(tc.body),
			)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestForwardResponses_ModelNotSupported404DoesNotFallbackToChatOrEmitChatOnly400(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const relayModel404 = `{"error":{"message":"Model \"gpt-6.3-astra\" is not supported by any configured account in this group","type":"not_found_error"}}`
	const reqBody = `{"model":"gpt-6.3-astra","input":"hello","stream":false,"tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}}]}`

	t.Run("managed gateway fails over cleanly on unknown and pool-mode and supported accounts", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			poolMode bool
			extra    map[string]any
		}{
			{name: "unknown_standard", poolMode: false, extra: nil},
			{name: "unknown_pool_mode", poolMode: true, extra: nil},
			{name: "supported_true_pool_mode", poolMode: true, extra: map[string]any{openai_compat.ExtraKeyResponsesSupported: true}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(reqBody))
				c.Request.Header.Set("Content-Type", "application/json")

				upstream := &httpUpstreamRecorder{resp: &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(relayModel404)),
				}}
				svc := &OpenAIGatewayService{
					cfg:          rawChatCompletionsTestConfig(),
					accountRepo:  &accountRepoStub{},
					httpUpstream: upstream,
				}
				account := rawChatCompletionsTestAccount()
				account.Extra = tc.extra
				if tc.poolMode {
					account.Credentials["pool_mode"] = true
				}
				SetActualOpenAIUpstreamEndpoint(c, "/v1/responses")

				result, err := svc.Forward(context.Background(), c, account, []byte(reqBody))
				require.Nil(t, result)
				var failoverErr *UpstreamFailoverError
				require.ErrorAs(t, err, &failoverErr)
				require.Equal(t, http.StatusNotFound, failoverErr.StatusCode)
				require.True(t, failoverErr.ShouldRetryNextAccount())
				require.False(t, failoverErr.RetryableOnSameAccount)
				require.Equal(t, GatewayFailureStageRequestCompatibility, failoverErr.Stage)
				require.Equal(t, GatewayFailureScopeRequest, failoverErr.Scope)
				require.NotEqual(t, OpenAIResponsesToolsUnsupportedReason, failoverErr.Reason)
				require.NotContains(t, failoverErr.ClientMessage, "only supports Chat Completions")
				require.False(t, c.Writer.Written(), "must remain uncommitted for failover to next healthy account")
				require.Len(t, upstream.requests, 1)
				require.Equal(t, "http://upstream.example/v1/responses", upstream.requests[0].URL.String())
				require.Equal(t, "/v1/responses", GetActualOpenAIUpstreamEndpoint(c))
			})
		}
	})

	t.Run("bare single-account caller returns genuine upstream 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(reqBody))
		c.Request.Header.Set("Content-Type", "application/json")

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusNotFound,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(relayModel404)),
		}}
		svc := &OpenAIGatewayService{
			cfg:          rawChatCompletionsTestConfig(),
			httpUpstream: upstream,
		}
		account := rawChatCompletionsTestAccount()
		SetActualOpenAIUpstreamEndpoint(c, "/v1/responses")

		result, err := svc.Forward(context.Background(), c, account, []byte(reqBody))
		require.Nil(t, result)
		require.Error(t, err)
		require.Equal(t, http.StatusNotFound, rec.Code)
		require.Contains(t, rec.Body.String(), "is not supported by any configured account in this group")
		require.NotContains(t, rec.Body.String(), "only supports Chat Completions")
		require.Len(t, upstream.requests, 1)
		require.Equal(t, "http://upstream.example/v1/responses", upstream.requests[0].URL.String())
		require.Equal(t, "/v1/responses", GetActualOpenAIUpstreamEndpoint(c))
	})
}

func TestForwardResponses_GenuineEndpoint404And405StillFallBackToChat(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name   string
		status int
		ct     string
		body   string
	}{
		{name: "404_page_not_found", status: http.StatusNotFound, ct: "text/plain", body: "404 page not found"},
		{name: "404_invalid_url", status: http.StatusNotFound, ct: "application/json", body: `{"error":{"message":"Invalid URL (POST /v1/responses)","type":"invalid_request_error","param":null,"code":null}}`},
		{name: "405_method_not_allowed", status: http.StatusMethodNotAllowed, ct: "text/plain", body: "405 Method Not Allowed"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"model":"gpt-5.4","input":"hello","stream":false}`)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")

			upstream := &httpUpstreamRecorder{responses: []*http.Response{
				{
					StatusCode: tc.status,
					Header:     http.Header{"Content-Type": []string{tc.ct}},
					Body:       io.NopCloser(strings.NewReader(tc.body)),
				},
				{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body: io.NopCloser(strings.NewReader(
						`{"id":"chatcmpl_fb","object":"chat.completion","model":"gpt-5.4","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`,
					)),
				},
			}}
			svc := &OpenAIGatewayService{
				cfg:          rawChatCompletionsTestConfig(),
				httpUpstream: upstream,
			}
			account := rawChatCompletionsTestAccount()

			result, err := svc.Forward(context.Background(), c, account, body)
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Len(t, upstream.requests, 2)
			require.Equal(t, "http://upstream.example/v1/responses", upstream.requests[0].URL.String())
			require.Equal(t, "http://upstream.example/v1/chat/completions", upstream.requests[1].URL.String())
			require.Equal(t, "/v1/chat/completions", GetActualOpenAIUpstreamEndpoint(c))
			require.Equal(t, "ok", gjson.Get(rec.Body.String(), "output.0.content.0.text").String())
		})
	}
}

func TestForwardResponses_ExplicitSupportedAccountPreservesResponsesOnTransient404(t *testing.T) {
	gin.SetMode(gin.TestMode)

	body := []byte(`{"model":"gpt-6.3-astra","input":"hello","stream":false,"tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}}]}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusNotFound,
		Header:     http.Header{"Content-Type": []string{"text/plain"}},
		Body:       io.NopCloser(strings.NewReader("404 page not found")),
	}}
	svc := &OpenAIGatewayService{
		cfg:          rawChatCompletionsTestConfig(),
		httpUpstream: upstream,
	}
	account := rawChatCompletionsTestAccount()
	account.Extra = map[string]any{openai_compat.ExtraKeyResponsesSupported: true}
	SetActualOpenAIUpstreamEndpoint(c, "/v1/responses")

	result, err := svc.Forward(context.Background(), c, account, body)
	require.Nil(t, result)
	require.Error(t, err)
	require.Len(t, upstream.requests, 1)
	require.Equal(t, "http://upstream.example/v1/responses", upstream.requests[0].URL.String())
	require.Equal(t, "/v1/responses", GetActualOpenAIUpstreamEndpoint(c))
	require.Equal(t, http.StatusNotFound, rec.Code)
	require.NotContains(t, rec.Body.String(), "only supports Chat Completions")
}

func TestForwardAsChatCompletions_ModelNotSupported404DoesNotFallbackToRawChat(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const relayModel404 = `{"error":{"message":"Model \"gpt-6.3-astra\" is not supported by any configured account in this group","type":"not_found_error"}}`
	body := []byte(`{"model":"gpt-6.3-astra","messages":[{"role":"user","content":"hello"}],"stream":false}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusNotFound,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(relayModel404)),
	}}
	svc := &OpenAIGatewayService{
		cfg:          rawChatCompletionsTestConfig(),
		accountRepo:  &accountRepoStub{},
		httpUpstream: upstream,
	}
	account := rawChatCompletionsTestAccount()

	result, err := svc.ForwardAsChatCompletions(context.Background(), c, account, body, "", "")
	require.Nil(t, result)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusNotFound, failoverErr.StatusCode)
	require.True(t, failoverErr.ShouldRetryNextAccount())
	require.False(t, c.Writer.Written())
	require.Len(t, upstream.requests, 1)
	require.Equal(t, "http://upstream.example/v1/responses", upstream.requests[0].URL.String())
}
