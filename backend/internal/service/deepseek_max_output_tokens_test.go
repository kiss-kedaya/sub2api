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
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func deepSeekAdaptiveTestAccount() *Account {
	return &Account{
		ID:       34760,
		Name:     "deepseek-official-adaptive",
		Platform: PlatformDeepseek,
		Type:     AccountTypeAPIKey,
		Status:   StatusActive,
		Credentials: map[string]any{
			"api_key":      "test-ds-key",
			"base_url":     "https://api.deepseek.example/v1",
			"api_protocol": APIProtocolAdaptive,
			"api_base_urls": map[string]any{
				APIProtocolResponses:       "https://api.deepseek.example/v1",
				APIProtocolChatCompletions: "https://api.deepseek.example/v1",
				APIProtocolAnthropic:       "https://api.deepseek.example",
			},
			"model_mapping": map[string]any{
				"deepseek-v4.1-flash-1214": "deepseek-flash",
			},
		},
		Extra: map[string]any{
			"openai_responses_supported": true,
		},
	}
}

func deepSeekChatOnlyTestAccount() *Account {
	return &Account{
		ID:       34989,
		Name:     "deepseek-chat-only",
		Platform: PlatformDeepseek,
		Type:     AccountTypeAPIKey,
		Status:   StatusActive,
		Credentials: map[string]any{
			"api_key":      "test-ds-key",
			"base_url":     "https://api.deepseek.example/v1",
			"api_protocol": APIProtocolChatCompletions,
			"model_mapping": map[string]any{
				"deepseek-v4.1-flash-1214": "deepseek-flash",
			},
		},
	}
}

func openAIChatOnlyRelayTestAccount() *Account {
	return &Account{
		ID:       34991,
		Name:     "openai-compat-relay",
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Status:   StatusActive,
		Credentials: map[string]any{
			"api_key":  "test-openai-key",
			"base_url": "https://relay.example/v1",
		},
		Extra: map[string]any{
			openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
		},
	}
}

func TestDeepSeekNativeResponsesMaxOutputTokensNormalization(t *testing.T) {
	gin.SetMode(gin.TestMode)

	run := func(t *testing.T, body []byte) []byte {
		t.Helper()
		upstream := &httpUpstreamRecorder{err: errors.New("stop after capture")}
		svc := &OpenAIGatewayService{
			cfg:            rawChatCompletionsTestConfig(),
			settingService: &SettingService{},
			httpUpstream:   upstream,
		}
		account := deepSeekAdaptiveTestAccount()
		_, err := svc.Forward(context.Background(), adaptiveProtocolTestContext("/v1/responses", body), account, body)
		require.Error(t, err)
		require.NotNil(t, upstream.lastReq)
		require.Equal(t, "https://api.deepseek.example/v1/responses", upstream.lastReq.URL.String())
		return upstream.lastBody
	}

	t.Run("max_output_tokens preserved for non-stream and stream", func(t *testing.T) {
		for _, stream := range []string{"false", "true"} {
			body := []byte(`{"model":"deepseek-v4.1-flash-1214","input":"count to 200","max_output_tokens":32,"stream":` + stream + `}`)
			out := run(t, body)
			require.Equal(t, "deepseek-flash", gjson.GetBytes(out, "model").String())
			require.Equal(t, int64(32), gjson.GetBytes(out, "max_output_tokens").Int())
			require.False(t, gjson.GetBytes(out, "max_tokens").Exists())
		}
	})

	t.Run("legacy max_tokens normalized to max_output_tokens on DeepSeek native responses", func(t *testing.T) {
		body := []byte(`{"model":"deepseek-v4.1-flash-1214","input":"count to 200","max_tokens":32,"stream":false}`)
		out := run(t, body)
		require.Equal(t, int64(32), gjson.GetBytes(out, "max_output_tokens").Int())
		require.False(t, gjson.GetBytes(out, "max_tokens").Exists())
	})

	t.Run("legacy max_completion_tokens normalized to max_output_tokens on DeepSeek native responses", func(t *testing.T) {
		body := []byte(`{"model":"deepseek-v4.1-flash-1214","input":"count to 200","max_completion_tokens":32,"stream":false}`)
		out := run(t, body)
		require.Equal(t, int64(32), gjson.GetBytes(out, "max_output_tokens").Int())
		require.False(t, gjson.GetBytes(out, "max_completion_tokens").Exists())
	})

	t.Run("explicit max_output_tokens wins over legacy max_tokens", func(t *testing.T) {
		body := []byte(`{"model":"deepseek-v4.1-flash-1214","input":"count to 200","max_output_tokens":128,"max_tokens":32,"stream":false}`)
		out := run(t, body)
		require.Equal(t, int64(128), gjson.GetBytes(out, "max_output_tokens").Int())
		require.False(t, gjson.GetBytes(out, "max_tokens").Exists())
	})

	t.Run("null max_output_tokens falls back to max_tokens", func(t *testing.T) {
		body := []byte(`{"model":"deepseek-v4.1-flash-1214","input":"count to 200","max_output_tokens":null,"max_tokens":32,"stream":false}`)
		out := run(t, body)
		require.Equal(t, int64(32), gjson.GetBytes(out, "max_output_tokens").Int())
		require.False(t, gjson.GetBytes(out, "max_tokens").Exists())
	})

	t.Run("PR #1190 boundary 393217 passes through untouched while absurd 99999999 clamps to global ceiling", func(t *testing.T) {
		overModel := []byte(`{"model":"deepseek-v4.1-flash-1214","input":"hi","max_tokens":393217,"stream":false}`)
		outOver := run(t, overModel)
		require.Equal(t, "393217", gjson.GetBytes(outOver, "max_output_tokens").Raw)

		absurd := []byte(`{"model":"deepseek-v4.1-flash-1214","input":"hi","max_tokens":99999999,"stream":false}`)
		outAbsurd := run(t, absurd)
		require.Equal(t, int64(DefaultMaxOutputTokensGlobalCap), gjson.GetBytes(outAbsurd, "max_output_tokens").Int())
	})
}

func TestDeepSeekResponsesViaChatFallback_MapsMaxOutputTokensAndIncompleteStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("non-stream DeepSeek chat-only sends max_tokens and returns incomplete on finish_reason length", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{
					"id":"chatcmpl_ds_ns",
					"object":"chat.completion",
					"created":1797300000,
					"model":"deepseek-flash",
					"choices":[{"index":0,"message":{"role":"assistant","reasoning_content":"plan","content":"1, 2, 3"},"finish_reason":"length"}],
					"usage":{"prompt_tokens":18,"completion_tokens":32,"total_tokens":50}
				}`)),
			},
		}
		svc := &OpenAIGatewayService{
			cfg:            rawChatCompletionsTestConfig(),
			settingService: &SettingService{},
			httpUpstream:   upstream,
		}
		body := []byte(`{"model":"deepseek-v4.1-flash-1214","input":"count to 200","max_output_tokens":32,"stream":false}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(string(body)))
		SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)

		res, err := svc.Forward(context.Background(), c, deepSeekChatOnlyTestAccount(), body)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, "https://api.deepseek.example/v1/chat/completions", upstream.lastReq.URL.String())
		require.Equal(t, int64(32), gjson.GetBytes(upstream.lastBody, "max_tokens").Int())
		require.False(t, gjson.GetBytes(upstream.lastBody, "max_completion_tokens").Exists())

		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "incomplete", gjson.GetBytes(rec.Body.Bytes(), "status").String())
		require.Equal(t, "max_output_tokens", gjson.GetBytes(rec.Body.Bytes(), "incomplete_details.reason").String())
	})

	t.Run("stream DeepSeek chat-only sends max_tokens and emits response.incomplete on finish_reason length", func(t *testing.T) {
		sse := strings.Join([]string{
			`data: {"id":"chatcmpl_ds_st","object":"chat.completion.chunk","model":"deepseek-flash","choices":[{"index":0,"delta":{"reasoning_content":"plan"},"finish_reason":null}]}`,
			"",
			`data: {"id":"chatcmpl_ds_st","object":"chat.completion.chunk","model":"deepseek-flash","choices":[{"index":0,"delta":{"content":"1, 2"},"finish_reason":"length"}]}`,
			"",
			`data: {"id":"chatcmpl_ds_st","object":"chat.completion.chunk","model":"deepseek-flash","choices":[],"usage":{"prompt_tokens":18,"completion_tokens":32,"total_tokens":50}}`,
			"",
			`data: [DONE]`,
			"",
		}, "\n")
		upstream := &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sse)),
			},
		}
		svc := &OpenAIGatewayService{
			cfg:            rawChatCompletionsTestConfig(),
			settingService: &SettingService{},
			httpUpstream:   upstream,
		}
		body := []byte(`{"model":"deepseek-v4.1-flash-1214","input":"count to 200","max_output_tokens":32,"stream":true}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(string(body)))
		SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)

		res, err := svc.Forward(context.Background(), c, deepSeekChatOnlyTestAccount(), body)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, int64(32), gjson.GetBytes(upstream.lastBody, "max_tokens").Int())
		require.False(t, gjson.GetBytes(upstream.lastBody, "max_completion_tokens").Exists())

		out := rec.Body.String()
		require.Contains(t, out, "event: response.incomplete\n")
		require.Contains(t, out, `"status":"incomplete"`)
		require.Contains(t, out, `"incomplete_details":{"reason":"max_output_tokens"}`)
		require.NotContains(t, out, "event: response.completed\n")
	})

	t.Run("legacy max_tokens on /v1/responses survives chat fallback", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{err: errors.New("stop after capture")}
		svc := &OpenAIGatewayService{
			cfg:            rawChatCompletionsTestConfig(),
			settingService: &SettingService{},
			httpUpstream:   upstream,
		}
		body := []byte(`{"model":"deepseek-v4.1-flash-1214","input":"count to 200","max_tokens":32,"stream":false}`)
		_, err := svc.Forward(context.Background(), adaptiveProtocolTestContext("/v1/responses", body), deepSeekChatOnlyTestAccount(), body)
		require.Error(t, err)
		require.Equal(t, int64(32), gjson.GetBytes(upstream.lastBody, "max_tokens").Int())
		require.False(t, gjson.GetBytes(upstream.lastBody, "max_completion_tokens").Exists())
	})

	t.Run("OpenAI-platform relay serving deepseek model via CC fallback uses max_tokens while gpt-5/o3 keep max_completion_tokens", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			model     string
			wantMT    bool
			wantMCT   bool
			wantValue int64
		}{
			{"deepseek model on openai relay", "deepseek-v4.1-flash-1214", true, false, 32},
			{"gpt-5.4 on openai relay", "gpt-5.4", false, true, 32},
			{"o3 on openai relay", "o3", false, true, 32},
			{"gpt-6.3-astra on openai relay", "gpt-6.3-astra", false, true, 32},
		} {
			t.Run(tc.name, func(t *testing.T) {
				upstream := &httpUpstreamRecorder{err: errors.New("stop after capture")}
				svc := &OpenAIGatewayService{
					cfg:            rawChatCompletionsTestConfig(),
					settingService: &SettingService{},
					httpUpstream:   upstream,
				}
				body := []byte(`{"model":"` + tc.model + `","input":"hi","max_output_tokens":32,"stream":false}`)
				_, err := svc.Forward(context.Background(), adaptiveProtocolTestContext("/v1/responses", body), openAIChatOnlyRelayTestAccount(), body)
				require.Error(t, err)
				require.Equal(t, tc.wantMT, gjson.GetBytes(upstream.lastBody, "max_tokens").Exists())
				require.Equal(t, tc.wantMCT, gjson.GetBytes(upstream.lastBody, "max_completion_tokens").Exists())
				if tc.wantMT {
					require.Equal(t, tc.wantValue, gjson.GetBytes(upstream.lastBody, "max_tokens").Int())
				}
				if tc.wantMCT {
					require.Equal(t, tc.wantValue, gjson.GetBytes(upstream.lastBody, "max_completion_tokens").Int())
				}
			})
		}
	})

	t.Run("PR #1190 boundary 393217 preserved on Responses->Chat fallback", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{err: errors.New("stop after capture")}
		svc := &OpenAIGatewayService{
			cfg:            rawChatCompletionsTestConfig(),
			settingService: &SettingService{},
			httpUpstream:   upstream,
		}
		body := []byte(`{"model":"deepseek-v4.1-flash-1214","input":"hi","max_output_tokens":393217,"stream":false}`)
		_, err := svc.Forward(context.Background(), adaptiveProtocolTestContext("/v1/responses", body), deepSeekChatOnlyTestAccount(), body)
		require.Error(t, err)
		require.Equal(t, int64(393217), gjson.GetBytes(upstream.lastBody, "max_tokens").Int())
		require.False(t, gjson.GetBytes(upstream.lastBody, "max_completion_tokens").Exists())
	})
}

func TestDeepSeekChatCompletions_NormalizesMaxCompletionTokensToMaxTokens(t *testing.T) {
	gin.SetMode(gin.TestMode)

	runChat := func(t *testing.T, account *Account, body []byte) []byte {
		t.Helper()
		upstream := &httpUpstreamRecorder{err: errors.New("stop after capture")}
		svc := &OpenAIGatewayService{
			cfg:            rawChatCompletionsTestConfig(),
			settingService: &SettingService{},
			httpUpstream:   upstream,
		}
		_, err := svc.ForwardAsChatCompletions(context.Background(), adaptiveProtocolTestContext("/v1/chat/completions", body), account, body, "", "")
		require.Error(t, err)
		require.NotNil(t, upstream.lastReq)
		require.True(t, strings.HasSuffix(upstream.lastReq.URL.Path, "/chat/completions"))
		return upstream.lastBody
	}

	t.Run("DeepSeek adaptive /v1/chat/completions maps max_completion_tokens to max_tokens and preserves Prompt Cache prefix order", func(t *testing.T) {
		prefix := `{"model":"deepseek-v4.1-flash-1214","tools":[{"type":"function","function":{"name":"read","parameters":{"type":"object"}}}],"messages":[{"role":"system","content":"stable prompt"},{"role":"user","content":"write essay"}]`
		body := []byte(prefix + `,"max_completion_tokens":32,"stream":false}`)
		out := runChat(t, deepSeekAdaptiveTestAccount(), body)
		require.Equal(t, "deepseek-flash", gjson.GetBytes(out, "model").String())
		require.Equal(t, int64(32), gjson.GetBytes(out, "max_tokens").Int())
		require.False(t, gjson.GetBytes(out, "max_completion_tokens").Exists())
		// Prompt Cache key ordering: model -> tools -> messages prefix remains untouched.
		expectedPrefix := `{"model":"deepseek-flash","tools":[{"type":"function","function":{"name":"read","parameters":{"type":"object"}}}],"messages":[{"role":"system","content":"stable prompt"},{"role":"user","content":"write essay"}]`
		require.True(t, strings.HasPrefix(string(out), expectedPrefix), "got: %s", string(out))
	})

	t.Run("both max_tokens and max_completion_tokens does not overwrite max_tokens", func(t *testing.T) {
		body := []byte(`{"model":"deepseek-v4.1-flash-1214","messages":[{"role":"user","content":"hi"}],"max_tokens":64,"max_completion_tokens":32,"stream":false}`)
		out := runChat(t, deepSeekAdaptiveTestAccount(), body)
		require.Equal(t, int64(64), gjson.GetBytes(out, "max_tokens").Int())
	})

	t.Run("null max_tokens with max_completion_tokens promotes max_completion_tokens", func(t *testing.T) {
		body := []byte(`{"model":"deepseek-v4.1-flash-1214","messages":[{"role":"user","content":"hi"}],"max_tokens":null,"max_completion_tokens":32,"stream":false}`)
		out := runChat(t, deepSeekAdaptiveTestAccount(), body)
		require.Equal(t, int64(32), gjson.GetBytes(out, "max_tokens").Int())
		require.False(t, gjson.GetBytes(out, "max_completion_tokens").Exists())
	})

	t.Run("null max_completion_tokens is left untouched", func(t *testing.T) {
		body := []byte(`{"model":"deepseek-v4.1-flash-1214","messages":[{"role":"user","content":"hi"}],"max_completion_tokens":null,"stream":false}`)
		out := runChat(t, deepSeekAdaptiveTestAccount(), body)
		require.False(t, gjson.GetBytes(out, "max_tokens").Exists())
		require.Equal(t, gjson.Null, gjson.GetBytes(out, "max_completion_tokens").Type)
	})

	t.Run("OpenAI-compat relay normalizes deepseek models but leaves OpenAI o1/o3/gpt-5/gpt-6 untouched", func(t *testing.T) {
		dsBody := []byte(`{"model":"deepseek-v4.1-flash-1214","messages":[{"role":"user","content":"hi"}],"max_completion_tokens":32,"stream":false}`)
		dsOut := runChat(t, openAIChatOnlyRelayTestAccount(), dsBody)
		require.Equal(t, int64(32), gjson.GetBytes(dsOut, "max_tokens").Int())
		require.False(t, gjson.GetBytes(dsOut, "max_completion_tokens").Exists())

		for _, model := range []string{"o1", "o3", "gpt-5.4", "gpt-6.2-sol", "gpt-6.3-astra"} {
			oaBody := []byte(`{"model":"` + model + `","messages":[{"role":"user","content":"hi"}],"max_completion_tokens":32,"stream":false}`)
			oaOut := runChat(t, openAIChatOnlyRelayTestAccount(), oaBody)
			require.Equal(t, string(oaBody), string(oaOut), "non-DeepSeek model %s must stay byte-identical", model)
		}
	})

	t.Run("PR #1190 boundary 393217 preserved on max_completion_tokens -> max_tokens while 99999999 clamps to global ceiling", func(t *testing.T) {
		overModel := []byte(`{"model":"deepseek-v4.1-flash-1214","messages":[{"role":"user","content":"hi"}],"max_completion_tokens":393217,"stream":false}`)
		outOver := runChat(t, deepSeekAdaptiveTestAccount(), overModel)
		require.Equal(t, "393217", gjson.GetBytes(outOver, "max_tokens").Raw)
		require.False(t, gjson.GetBytes(outOver, "max_completion_tokens").Exists())

		absurd := []byte(`{"model":"deepseek-v4.1-flash-1214","messages":[{"role":"user","content":"hi"}],"max_completion_tokens":99999999,"stream":false}`)
		outAbsurd := runChat(t, deepSeekAdaptiveTestAccount(), absurd)
		require.Equal(t, int64(DefaultMaxOutputTokensGlobalCap), gjson.GetBytes(outAbsurd, "max_tokens").Int())
		require.False(t, gjson.GetBytes(outAbsurd, "max_completion_tokens").Exists())
	})

	t.Run("Anthropic messages -> DeepSeek chat fallback also normalizes max_completion_tokens to max_tokens", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{err: errors.New("stop after capture")}
		svc := &OpenAIGatewayService{
			cfg:            rawChatCompletionsTestConfig(),
			settingService: &SettingService{},
			httpUpstream:   upstream,
		}
		body := []byte(`{"model":"deepseek-v4.1-flash-1214","max_tokens":256,"messages":[{"role":"user","content":"hi"}],"stream":false}`)
		_, err := svc.forwardAnthropicViaRawChatCompletions(context.Background(), adaptiveProtocolTestContext("/v1/messages", body), deepSeekChatOnlyTestAccount(), body, "")
		require.Error(t, err)
		require.Equal(t, int64(256), gjson.GetBytes(upstream.lastBody, "max_tokens").Int())
		require.False(t, gjson.GetBytes(upstream.lastBody, "max_completion_tokens").Exists())
	})

	t.Run("valid JSON check when max_completion_tokens only appears inside prompt string", func(t *testing.T) {
		body := []byte(`{"model":"deepseek-flash","messages":[{"role":"user","content":"mention \"max_completion_tokens\":32 in text"}],"stream":false}`)
		out := normalizeDeepSeekChatMaxTokens(deepSeekAdaptiveTestAccount(), body)
		require.Equal(t, string(body), string(out))
		require.True(t, json.Valid(out))
	})
}
