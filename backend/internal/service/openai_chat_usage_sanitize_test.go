//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const malformedMiniMaxUsageJSON = `{` +
	`"prompt_tokens":612,` +
	`"completion_tokens":2,` +
	`"total_tokens":614,` +
	`"usage_semantic":"openai",` +
	`"usage_source":"anthropic",` +
	`"billing_usage":{` +
	`"source":"claude_messages",` +
	`"semantic":"anthropic",` +
	`"claude_usage":{` +
	`"input_tokens":612,` +
	`"cache_creation_input_tokens":0,` +
	`"cache_read_input_tokens":0,` +
	`"output_tokens":2,` +
	`"claude_cache_creation_5_m_tokens":0,` +
	`"claude_cache_creation_1_h_tokens":0` +
	`}},` +
	`"prompt_tokens_details":{"cached_tokens":0,"text_tokens":0,"audio_tokens":0,"image_tokens":0},` +
	`"completion_tokens_details":{"text_tokens":0,"audio_tokens":0,"image_tokens":0,"reasoning_tokens":0},` +
	`"input_tokens":612,` +
	`"output_tokens":0,` +
	`"input_tokens_details":null,` +
	`"claude_cache_creation_5_m_tokens":0,` +
	`"claude_cache_creation_1_h_tokens":0` +
	`}`

func TestSanitizeChatCompletionUsageJSON_MiniMaxReportPayload(t *testing.T) {
	t.Parallel()

	raw := []byte(`{"id":"chatcmpl_mm3","object":"chat.completion","created":1700000000,"model":"MiniMax-M3","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":` + malformedMiniMaxUsageJSON + `}`)
	got := sanitizeChatCompletionUsageJSON(raw)
	require.True(t, gjson.ValidBytes(got))

	var parsed map[string]any
	require.NoError(t, json.Unmarshal(got, &parsed))
	usage := gjson.GetBytes(got, "usage")
	require.True(t, usage.IsObject())

	// Core OpenAI Chat Completions counters remain intact.
	require.Equal(t, int64(612), usage.Get("prompt_tokens").Int())
	require.Equal(t, int64(2), usage.Get("completion_tokens").Int())
	require.Equal(t, int64(614), usage.Get("total_tokens").Int())

	// Leaked internal/Anthropic and conflicting non-CC fields are stripped.
	for _, forbidden := range []string{
		"usage_semantic",
		"usage_source",
		"billing_usage",
		"claude_usage",
		"claude_cache_creation_5_m_tokens",
		"claude_cache_creation_1_h_tokens",
		"claude_cache_creation_5m_tokens",
		"claude_cache_creation_1h_tokens",
		"input_tokens",
		"output_tokens",
		"input_tokens_details",
		"output_tokens_details",
	} {
		require.False(t, usage.Get(forbidden).Exists(), "expected %s to be stripped", forbidden)
	}

	// Conservation of text_tokens is restored for both prompt and completion details.
	require.Equal(t, int64(612), usage.Get("prompt_tokens_details.text_tokens").Int())
	require.Equal(t, int64(0), usage.Get("prompt_tokens_details.cached_tokens").Int())
	require.Equal(t, int64(0), usage.Get("prompt_tokens_details.audio_tokens").Int())
	require.Equal(t, int64(0), usage.Get("prompt_tokens_details.image_tokens").Int())
	require.Equal(t, int64(2), usage.Get("completion_tokens_details.text_tokens").Int())
	require.Equal(t, int64(0), usage.Get("completion_tokens_details.reasoning_tokens").Int())

	// Non-usage fields remain untouched.
	require.Equal(t, "hi", gjson.GetBytes(got, "choices.0.message.content").String())
	require.Equal(t, "MiniMax-M3", gjson.GetBytes(got, "model").String())
}

func TestSanitizeChatCompletionUsageJSON_ConservationAndEdgeCases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		input         string
		wantUnchanged bool
		check         func(t *testing.T, got []byte)
	}{
		{
			name:          "clean OpenAI usage with only cached_tokens is byte-for-byte unchanged",
			input:         `{"id":"chatcmpl_1","object":"chat.completion","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120,"prompt_tokens_details":{"cached_tokens":40}}}`,
			wantUnchanged: true,
		},
		{
			name:          "clean OpenAI usage with MSH cache_creation is byte-for-byte unchanged",
			input:         `{"id":"chatcmpl_1","object":"chat.completion","choices":[],"usage":{"prompt_tokens":1000,"completion_tokens":50,"prompt_tokens_details":{"cache_write_tokens":200},"cache_creation":{"ephemeral_5m_input_tokens":80,"ephemeral_1h_input_tokens":120}}}`,
			wantUnchanged: true,
		},
		{
			name:          "clean DeepSeek usage with prompt_cache_hit_tokens is byte-for-byte unchanged",
			input:         `{"id":"chatcmpl_ds","object":"chat.completion","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110,"prompt_cache_hit_tokens":80,"prompt_cache_miss_tokens":20,"prompt_tokens_details":{"cached_tokens":80}}}`,
			wantUnchanged: true,
		},
		{
			name:          "already consistent prompt and completion text_tokens stays unchanged",
			input:         `{"id":"chatcmpl_ok","object":"chat.completion","choices":[],"usage":{"prompt_tokens":612,"completion_tokens":15,"total_tokens":627,"prompt_tokens_details":{"cached_tokens":100,"text_tokens":450,"audio_tokens":12,"image_tokens":50},"completion_tokens_details":{"text_tokens":5,"audio_tokens":0,"image_tokens":0,"reasoning_tokens":10}}}`,
			wantUnchanged: true,
		},
		{
			name:          "already consistent prompt text_tokens with cache_write_tokens stays unchanged",
			input:         `{"id":"chatcmpl_cw","object":"chat.completion","choices":[],"usage":{"prompt_tokens":1000,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":200,"cache_write_tokens":300,"text_tokens":500}}}`,
			wantUnchanged: true,
		},
		{
			name:          "zero prompt_tokens with zero text_tokens stays unchanged",
			input:         `{"id":"chatcmpl_zero","object":"chat.completion","choices":[],"usage":{"prompt_tokens":0,"completion_tokens":0,"prompt_tokens_details":{"cached_tokens":0,"text_tokens":0}}}`,
			wantUnchanged: true,
		},
		{
			name:          "assistant message mentioning input_tokens with clean usage stays unchanged",
			input:         `{"id":"chatcmpl_prose","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"Responses API uses \"input_tokens\" and \"usage_semantic\"."}}],"usage":{"prompt_tokens":30,"completion_tokens":12,"total_tokens":42}}`,
			wantUnchanged: true,
		},
		{
			name:          "Responses API response.completed envelope is never mutated",
			input:         `{"type":"response.completed","response":{"id":"resp_1","object":"response","usage":{"input_tokens":100,"output_tokens":20,"input_tokens_details":{"cached_tokens":10}}}}`,
			wantUnchanged: true,
		},
		{
			name:          "Responses API top-level object=response is never mutated",
			input:         `{"id":"resp_1","object":"response","usage":{"input_tokens":100,"output_tokens":20,"input_tokens_details":{"cached_tokens":10}}}`,
			wantUnchanged: true,
		},
		{
			name:  "prompt_tokens_details subtracts cached audio image cleanly",
			input: `{"id":"chatcmpl_sub","object":"chat.completion","choices":[],"usage":{"prompt_tokens":612,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":100,"text_tokens":0,"audio_tokens":12,"image_tokens":50},"completion_tokens_details":{"text_tokens":0,"reasoning_tokens":7,"audio_tokens":3,"image_tokens":2}}}`,
			check: func(t *testing.T, got []byte) {
				require.Equal(t, int64(450), gjson.GetBytes(got, "usage.prompt_tokens_details.text_tokens").Int())
				require.Equal(t, int64(8), gjson.GetBytes(got, "usage.completion_tokens_details.text_tokens").Int())
			},
		},
		{
			name:  "overflow cached_tokens clamps text_tokens to zero",
			input: `{"id":"chatcmpl_clamp","object":"chat.completion","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":150,"text_tokens":10}}}`,
			check: func(t *testing.T, got []byte) {
				require.Equal(t, int64(0), gjson.GetBytes(got, "usage.prompt_tokens_details.text_tokens").Int())
			},
		},
		{
			name:          "overflow cached_tokens with text_tokens already zero stays unchanged",
			input:         `{"id":"chatcmpl_clamp0","object":"chat.completion","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":150,"text_tokens":0}}}`,
			wantUnchanged: true,
		},
		{
			name:  "max int64 cached + image does not overflow int64",
			input: `{"id":"chatcmpl_big","object":"chat.completion","choices":[],"usage":{"prompt_tokens":9223372036854775807,"completion_tokens":1,"prompt_tokens_details":{"cached_tokens":9223372036854775807,"image_tokens":10,"text_tokens":5}}}`,
			check: func(t *testing.T, got []byte) {
				require.Equal(t, int64(0), gjson.GetBytes(got, "usage.prompt_tokens_details.text_tokens").Int())
			},
		},
		{
			name:  "null or negative text_tokens normalized",
			input: `{"id":"chatcmpl_neg","object":"chat.completion","choices":[],"usage":{"prompt_tokens":50,"completion_tokens":4,"prompt_tokens_details":{"cached_tokens":10,"text_tokens":null},"completion_tokens_details":{"text_tokens":-2,"reasoning_tokens":1}}}`,
			check: func(t *testing.T, got []byte) {
				require.Equal(t, int64(40), gjson.GetBytes(got, "usage.prompt_tokens_details.text_tokens").Int())
				require.Equal(t, int64(3), gjson.GetBytes(got, "usage.completion_tokens_details.text_tokens").Int())
			},
		},
		{
			name:  "duplicate leaked keys and duplicate text_tokens are all cleaned",
			input: `{"id":"chatcmpl_dup","object":"chat.completion","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":5,"input_tokens":10,"input_tokens":20,"usage_semantic":"a","usage_semantic":"b","prompt_tokens_details":{"text_tokens":0,"cached_tokens":30,"text_tokens":0}}}`,
			check: func(t *testing.T, got []byte) {
				require.False(t, gjson.GetBytes(got, "usage.input_tokens").Exists())
				require.False(t, gjson.GetBytes(got, "usage.usage_semantic").Exists())
				require.Equal(t, 1, strings.Count(string(got), `"text_tokens"`))
				require.Equal(t, int64(70), gjson.GetBytes(got, "usage.prompt_tokens_details.text_tokens").Int())
			},
		},
		{
			name:  "unicode-escaped leaked keys are stripped",
			input: `{"id":"chatcmpl_esc","object":"chat.completion","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":5,"\u0069nput_tokens":100,"billing\u005fusage":{"source":"claude_messages"},"claude_cache_creation_5m_tokens":0,"claude_cache_creation_1h_tokens":0}}`,
			check: func(t *testing.T, got []byte) {
				require.False(t, gjson.GetBytes(got, "usage.input_tokens").Exists())
				require.False(t, gjson.GetBytes(got, "usage.billing_usage").Exists())
				require.False(t, gjson.GetBytes(got, "usage.claude_cache_creation_5m_tokens").Exists())
				require.False(t, gjson.GetBytes(got, "usage.claude_cache_creation_1h_tokens").Exists())
				require.Equal(t, int64(100), gjson.GetBytes(got, "usage.prompt_tokens").Int())
			},
		},
		{
			name:  "usage without prompt_tokens strips leaked internal fields and null details but keeps input_tokens/output_tokens",
			input: `{"id":"chatcmpl_only_io","object":"chat.completion","choices":[],"usage":{"usage_semantic":"openai","billing_usage":{"a":1},"input_tokens":42,"output_tokens":7,"input_tokens_details":null}}`,
			check: func(t *testing.T, got []byte) {
				require.False(t, gjson.GetBytes(got, "usage.usage_semantic").Exists())
				require.False(t, gjson.GetBytes(got, "usage.billing_usage").Exists())
				require.False(t, gjson.GetBytes(got, "usage.input_tokens_details").Exists())
				require.Equal(t, int64(42), gjson.GetBytes(got, "usage.input_tokens").Int())
				require.Equal(t, int64(7), gjson.GetBytes(got, "usage.output_tokens").Int())
			},
		},
		{
			name:  "pretty printed JSON and UTF-8 BOM are handled cleanly",
			input: "\xEF\xBB\xBF{\n  \"id\": \"chatcmpl_pretty\",\n  \"choices\": [],\n  \"usage\": {\n    \"prompt_tokens\": 50,\n    \"completion_tokens\": 3,\n    \"usage_source\": \"anthropic\",\n    \"output_tokens\": 0\n  }\n}",
			check: func(t *testing.T, got []byte) {
				require.True(t, bytes.HasPrefix(got, []byte{0xEF, 0xBB, 0xBF}))
				clean := bytes.TrimPrefix(got, []byte{0xEF, 0xBB, 0xBF})
				require.True(t, gjson.ValidBytes(clean))
				require.False(t, gjson.GetBytes(clean, "usage.usage_source").Exists())
				require.False(t, gjson.GetBytes(clean, "usage.output_tokens").Exists())
				require.Equal(t, int64(50), gjson.GetBytes(clean, "usage.prompt_tokens").Int())
				require.Equal(t, int64(3), gjson.GetBytes(clean, "usage.completion_tokens").Int())
			},
		},
		{
			name:          "invalid truncated JSON fails closed unchanged",
			input:         `{"id":"chatcmpl_bad","choices":[],"usage":{"prompt_tokens":10,"usage_semantic":"openai"`,
			wantUnchanged: true,
		},
		{
			name:          "xAI independent reasoning_tokens with total_tokens does not corrupt text_tokens",
			input:         `{"id":"chatcmpl_xai","object":"chat.completion","choices":[],"usage":{"prompt_tokens":32,"completion_tokens":9,"total_tokens":135,"completion_tokens_details":{"text_tokens":9,"reasoning_tokens":94}}}`,
			wantUnchanged: true,
		},
		{
			name:  "xAI independent reasoning_tokens with zero text_tokens normalizes to visible completion_tokens",
			input: `{"id":"chatcmpl_xai0","object":"chat.completion","choices":[],"usage":{"prompt_tokens":32,"completion_tokens":9,"total_tokens":135,"completion_tokens_details":{"text_tokens":0,"reasoning_tokens":94}}}`,
			check: func(t *testing.T, got []byte) {
				require.Equal(t, int64(9), gjson.GetBytes(got, "usage.completion_tokens_details.text_tokens").Int())
			},
		},
		{
			name:          "xAI independent reasoning_tokens without total_tokens does not corrupt text_tokens",
			input:         `{"id":"chatcmpl_xai_nototal","object":"chat.completion","choices":[],"usage":{"prompt_tokens":32,"completion_tokens":9,"completion_tokens_details":{"text_tokens":9,"reasoning_tokens":94}}}`,
			wantUnchanged: true,
		},
		{
			name:          "null prompt_tokens and completion_tokens do not drop valid input_tokens and output_tokens",
			input:         `{"id":"chatcmpl_null_pt","object":"chat.completion","choices":[],"usage":{"prompt_tokens":null,"completion_tokens":null,"input_tokens":612,"output_tokens":20}}`,
			wantUnchanged: true,
		},
		{
			name:          "multimodal prompt_tokens_details with video_tokens stays unchanged when conserved",
			input:         `{"id":"chatcmpl_vid","object":"chat.completion","choices":[],"usage":{"prompt_tokens":1000,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":0,"text_tokens":200,"audio_tokens":0,"image_tokens":0,"video_tokens":800}}}`,
			wantUnchanged: true,
		},
		{
			name:  "multimodal prompt_tokens_details with video_tokens and zero text_tokens subtracts video_tokens",
			input: `{"id":"chatcmpl_vid0","object":"chat.completion","choices":[],"usage":{"prompt_tokens":1000,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":0,"text_tokens":0,"audio_tokens":0,"image_tokens":0,"video_tokens":800}}}`,
			check: func(t *testing.T, got []byte) {
				require.Equal(t, int64(200), gjson.GetBytes(got, "usage.prompt_tokens_details.text_tokens").Int())
			},
		},
		{
			name:  "additional claude_cache_creation_* variants and anthropic_usage are stripped",
			input: `{"id":"chatcmpl_cc_extra","object":"chat.completion","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":5,"claude_cache_creation_input_tokens":0,"claude_cache_creation_30m_tokens":0,"anthropic_usage":{"input_tokens":100}}}`,
			check: func(t *testing.T, got []byte) {
				require.False(t, gjson.GetBytes(got, "usage.claude_cache_creation_input_tokens").Exists())
				require.False(t, gjson.GetBytes(got, "usage.claude_cache_creation_30m_tokens").Exists())
				require.False(t, gjson.GetBytes(got, "usage.anthropic_usage").Exists())
				require.Equal(t, int64(100), gjson.GetBytes(got, "usage.prompt_tokens").Int())
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := []byte(tc.input)
			got := sanitizeChatCompletionUsageJSON(in)
			if tc.wantUnchanged {
				require.Equal(t, tc.input, string(got))
				return
			}
			require.NotEqual(t, tc.input, string(got))
			if tc.check != nil {
				tc.check(t, got)
			}
		})
	}
}

func TestSanitizeChatCompletionUsageSSELine_FramingAndPassthroughGuard(t *testing.T) {
	t.Parallel()

	// Preserves exact prefix ("data:", "data: ", "data:  ")
	for _, prefix := range []string{"data:", "data: ", "data:  "} {
		line := prefix + `{"id":"chatcmpl_mm3","object":"chat.completion.chunk","choices":[],"usage":` + malformedMiniMaxUsageJSON + `}`
		got := sanitizeChatCompletionUsageSSELine(line)
		require.True(t, strings.HasPrefix(got, prefix), "must preserve SSE prefix %q", prefix)
		payload := got[len(prefix):]
		require.True(t, gjson.Valid(payload))
		require.False(t, gjson.Get(payload, "usage.billing_usage").Exists())
		require.False(t, gjson.Get(payload, "usage.output_tokens").Exists())
		require.Equal(t, int64(612), gjson.Get(payload, "usage.prompt_tokens_details.text_tokens").Int())
		require.Equal(t, int64(2), gjson.Get(payload, "usage.completion_tokens_details.text_tokens").Int())
	}

	// Non-data lines and [DONE] are untouched.
	for _, untouched := range []string{
		"",
		": keepalive",
		"event: message",
		"data: [DONE]",
		`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"\u4f60\u597d"}}]}`,
	} {
		require.Equal(t, untouched, sanitizeChatCompletionUsageSSELine(untouched))
	}

	// Passthrough guard: rewrites chat.completion.chunk, ignores Responses API events.
	ccLine := `data: {"id":"chatcmpl_mm3","object":"chat.completion.chunk","choices":[],"usage":` + malformedMiniMaxUsageJSON + `}`
	rewritten, changed := sanitizeChatCompletionUsageSSELineIfChatObject(ccLine)
	require.True(t, changed)
	require.False(t, gjson.Get(strings.TrimPrefix(rewritten, "data: "), "usage.usage_semantic").Exists())

	respLine := `data: {"type":"response.completed","response":{"id":"resp_1","object":"response","usage":{"input_tokens":100,"output_tokens":20,"input_tokens_details":{"cached_tokens":10}}}}`
	gotResp, changedResp := sanitizeChatCompletionUsageSSELineIfChatObject(respLine)
	require.False(t, changedResp)
	require.Equal(t, respLine, gotResp)

	// Passthrough JSON guard ignores non-chat objects even with top-level usage.
	respJSON := []byte(`{"id":"resp_1","object":"response","usage":{"input_tokens":100,"output_tokens":20,"prompt_tokens":100,"input_tokens_details":{"cached_tokens":10}}}`)
	require.Equal(t, string(respJSON), string(sanitizeChatCompletionUsageJSONIfChatObject(respJSON)))
}

func TestForwardAsRawChatCompletions_SanitizesUsageAndPreservesBilling(t *testing.T) {
	// Mixed cache-hit payload: Anthropic input_tokens (200) conflicts with OpenAI
	// prompt_tokens (1000) and cached_tokens (800); output_tokens (0) conflicts
	// with completion_tokens (50); leaked input_tokens_details has stale cached_tokens:0.
	mixedCacheMalformedUsage := `{` +
		`"prompt_tokens":1000,` +
		`"completion_tokens":50,` +
		`"total_tokens":1050,` +
		`"usage_semantic":"openai",` +
		`"usage_source":"anthropic",` +
		`"billing_usage":{"source":"claude_messages","semantic":"anthropic","claude_usage":{"input_tokens":200,"cache_read_input_tokens":800,"output_tokens":50}},` +
		`"prompt_tokens_details":{"cached_tokens":800,"cache_write_tokens":100,"text_tokens":0,"audio_tokens":0,"image_tokens":0},` +
		`"completion_tokens_details":{"text_tokens":0,"audio_tokens":0,"image_tokens":0,"reasoning_tokens":10},` +
		`"input_tokens":200,` +
		`"output_tokens":0,` +
		`"input_tokens_details":{"cached_tokens":0},` +
		`"claude_cache_creation_5_m_tokens":0,` +
		`"claude_cache_creation_1_h_tokens":0` +
		`}`

	for _, stream := range []bool{false, true} {
		mode := "non_stream"
		if stream {
			mode = "stream"
		}
		t.Run(mode+"/minimax_exact", func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			reqBody := []byte(`{"model":"MiniMax-M3","messages":[{"role":"user","content":"hello"}],"stream":` + boolJSON(stream) + `}`)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(reqBody))
			c.Request.Header.Set("Content-Type", "application/json")

			var respBody string
			contentType := "application/json"
			if stream {
				contentType = "text/event-stream"
				respBody = strings.Join([]string{
					`data: {"id":"chatcmpl_mm3","object":"chat.completion.chunk","model":"MiniMax-M3","choices":[{"index":0,"delta":{"role":"assistant","content":"ok"}}]}`,
					"",
					`data: {"id":"chatcmpl_mm3","object":"chat.completion.chunk","model":"MiniMax-M3","choices":[],"usage":` + malformedMiniMaxUsageJSON + `}`,
					"",
					"data: [DONE]",
					"",
				}, "\n")
			} else {
				respBody = `{"id":"chatcmpl_mm3","object":"chat.completion","model":"MiniMax-M3","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":` + malformedMiniMaxUsageJSON + `}`
			}

			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{contentType}, "x-request-id": []string{"rid_mm3_" + mode}},
				Body:       io.NopCloser(strings.NewReader(respBody)),
			}}
			svc := &OpenAIGatewayService{
				cfg:          rawChatCompletionsTestConfig(),
				httpUpstream: upstream,
			}
			result, err := svc.forwardAsRawChatCompletions(context.Background(), c, rawChatCompletionsTestAccount(), reqBody, "")
			require.NoError(t, err)
			require.NotNil(t, result)

			// Internal billing usage matches authoritative Chat Completions counts.
			require.Equal(t, 612, result.Usage.InputTokens)
			require.Equal(t, 2, result.Usage.OutputTokens)
			require.Equal(t, 0, result.Usage.CacheReadInputTokens)

			// Outbound client body is sanitized.
			wireUsage := extractTestWireUsage(t, rec.Body.String(), stream)
			require.Equal(t, int64(612), wireUsage.Get("prompt_tokens").Int())
			require.Equal(t, int64(2), wireUsage.Get("completion_tokens").Int())
			require.Equal(t, int64(614), wireUsage.Get("total_tokens").Int())
			require.Equal(t, int64(612), wireUsage.Get("prompt_tokens_details.text_tokens").Int())
			require.Equal(t, int64(2), wireUsage.Get("completion_tokens_details.text_tokens").Int())
			for _, stripped := range []string{
				"usage_semantic", "usage_source", "billing_usage",
				"claude_cache_creation_5_m_tokens", "claude_cache_creation_1_h_tokens",
				"input_tokens", "output_tokens", "input_tokens_details",
			} {
				require.False(t, wireUsage.Get(stripped).Exists(), "wire usage must not contain %s", stripped)
			}
		})

		t.Run(mode+"/mixed_cache_billing_and_sanitize", func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			reqBody := []byte(`{"model":"MiniMax-M3","messages":[{"role":"user","content":"hello"}],"stream":` + boolJSON(stream) + `}`)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(reqBody))
			c.Request.Header.Set("Content-Type", "application/json")

			var respBody string
			contentType := "application/json"
			if stream {
				contentType = "text/event-stream"
				respBody = strings.Join([]string{
					`data: {"id":"chatcmpl_mc","object":"chat.completion.chunk","model":"MiniMax-M3","choices":[{"index":0,"delta":{"role":"assistant","content":"ok"}}]}`,
					"",
					`data: {"id":"chatcmpl_mc","object":"chat.completion.chunk","model":"MiniMax-M3","choices":[],"usage":` + mixedCacheMalformedUsage + `}`,
					"",
					"data: [DONE]",
					"",
				}, "\n")
			} else {
				respBody = `{"id":"chatcmpl_mc","object":"chat.completion","model":"MiniMax-M3","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":` + mixedCacheMalformedUsage + `}`
			}

			headers := http.Header{
				"Content-Type":                    []string{contentType},
				"x-request-id":                    []string{"rid_mc_" + mode},
				"Msh-Usage-Cache-Write-Tokens-5m": []string{"40"},
				"Msh-Usage-Cache-Write-Tokens-1h": []string{"60"},
			}
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     headers,
				Body:       io.NopCloser(strings.NewReader(respBody)),
			}}
			svc := &OpenAIGatewayService{
				cfg:          rawChatCompletionsTestConfig(),
				httpUpstream: upstream,
			}
			result, err := svc.forwardAsRawChatCompletions(context.Background(), c, rawChatCompletionsTestAccount(), reqBody, "")
			require.NoError(t, err)
			require.NotNil(t, result)

			// Internal billing prefers prompt_tokens (1000) over leaked Anthropic
			// input_tokens (200), completion_tokens (50) over output_tokens (0),
			// prompt_tokens_details.cached_tokens (800) over leaked input_tokens_details (0),
			// and preserves MSH header cache-write split.
			require.Equal(t, 1000, result.Usage.InputTokens)
			require.Equal(t, 800, result.Usage.CacheReadInputTokens)
			require.Equal(t, 100, result.Usage.CacheCreationInputTokens)
			require.Equal(t, 50, result.Usage.OutputTokens)
			require.Equal(t, 40, result.Usage.CacheCreation5mTokens)
			require.Equal(t, 60, result.Usage.CacheCreation1hTokens)

			// Wire output strips leaked/conflicting fields, normalizes text_tokens,
			// and preserves intentionally injected MSH cache_creation.
			wireUsage := extractTestWireUsage(t, rec.Body.String(), stream)
			require.Equal(t, int64(1000), wireUsage.Get("prompt_tokens").Int())
			require.Equal(t, int64(50), wireUsage.Get("completion_tokens").Int())
			require.Equal(t, int64(200), wireUsage.Get("prompt_tokens_details.text_tokens").Int())
			require.Equal(t, int64(800), wireUsage.Get("prompt_tokens_details.cached_tokens").Int())
			require.Equal(t, int64(40), wireUsage.Get("completion_tokens_details.text_tokens").Int())
			require.Equal(t, int64(10), wireUsage.Get("completion_tokens_details.reasoning_tokens").Int())
			require.Equal(t, int64(40), wireUsage.Get("cache_creation.ephemeral_5m_input_tokens").Int())
			require.Equal(t, int64(60), wireUsage.Get("cache_creation.ephemeral_1h_input_tokens").Int())
			require.False(t, wireUsage.Get("input_tokens").Exists())
			require.False(t, wireUsage.Get("output_tokens").Exists())
			require.False(t, wireUsage.Get("input_tokens_details").Exists())
			require.False(t, wireUsage.Get("billing_usage").Exists())
			require.False(t, wireUsage.Get("usage_semantic").Exists())
		})
	}
}

func TestOpenAIGatewayPassthrough_SanitizesOnlyChatCompletionObjects(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("non_streaming chat.completion sanitized", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		body := `{"id":"chatcmpl_pt","object":"chat.completion","model":"MiniMax-M3","choices":[{"index":0,"message":{"role":"","content":"ok"},"finish_reason":"stop"}],"usage":` + malformedMiniMaxUsageJSON + `}`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig()}
		res, err := svc.handleNonStreamingResponsePassthrough(context.Background(), resp, c, rawChatCompletionsTestAccount(), "MiniMax-M3", "MiniMax-M3")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 612, res.usage.InputTokens)
		require.Equal(t, 2, res.usage.OutputTokens)
		require.Equal(t, "assistant", gjson.GetBytes(rec.Body.Bytes(), "choices.0.message.role").String())
		require.False(t, gjson.GetBytes(rec.Body.Bytes(), "usage.billing_usage").Exists())
		require.False(t, gjson.GetBytes(rec.Body.Bytes(), "usage.output_tokens").Exists())
		require.Equal(t, int64(612), gjson.GetBytes(rec.Body.Bytes(), "usage.prompt_tokens_details.text_tokens").Int())
	})

	t.Run("non_streaming responses object preserved untouched", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		body := `{"id":"resp_pt","object":"response","status":"completed","model":"gpt-5.4","output":[],"usage":{"input_tokens":100,"output_tokens":20,"input_tokens_details":{"cached_tokens":10}}}`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig()}
		res, err := svc.handleNonStreamingResponsePassthrough(context.Background(), resp, c, rawChatCompletionsTestAccount(), "gpt-5.4", "gpt-5.4")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, int64(100), gjson.GetBytes(rec.Body.Bytes(), "usage.input_tokens").Int())
		require.Equal(t, int64(20), gjson.GetBytes(rec.Body.Bytes(), "usage.output_tokens").Int())
		require.Equal(t, int64(10), gjson.GetBytes(rec.Body.Bytes(), "usage.input_tokens_details.cached_tokens").Int())
	})

	t.Run("streaming chat.completion.chunk sanitized", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		sse := strings.Join([]string{
			`data: {"id":"chatcmpl_pt_s","object":"chat.completion.chunk","model":"MiniMax-M3","choices":[{"index":0,"delta":{"role":"","content":"hi"}}]}`,
			"",
			`data: {"id":"chatcmpl_pt_s","object":"chat.completion.chunk","model":"MiniMax-M3","choices":[],"usage":` + malformedMiniMaxUsageJSON + `}`,
			"",
			"data: [DONE]",
			"",
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}
		svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig()}
		res, err := svc.handleStreamingResponsePassthrough(context.Background(), resp, c, rawChatCompletionsTestAccount(), time.Now(), "MiniMax-M3", "MiniMax-M3")
		require.NoError(t, err)
		require.NotNil(t, res)
		wireUsage := extractTestWireUsage(t, rec.Body.String(), true)
		require.Equal(t, int64(612), wireUsage.Get("prompt_tokens_details.text_tokens").Int())
		require.False(t, wireUsage.Get("usage_semantic").Exists())
		require.False(t, wireUsage.Get("billing_usage").Exists())
		require.False(t, wireUsage.Get("output_tokens").Exists())
	})

	mixedConflictingUsage := `{` +
		`"prompt_tokens":1000,` +
		`"completion_tokens":50,` +
		`"total_tokens":1050,` +
		`"usage_semantic":"openai",` +
		`"billing_usage":{"source":"claude_messages"},` +
		`"prompt_tokens_details":{"cached_tokens":800,"cache_write_tokens":100,"cache_write_tokens_details":{"ttl_30m_tokens":40,"ttl_12h_tokens":60},"image_tokens":120,"text_tokens":0},` +
		`"completion_tokens_details":{"text_tokens":0,"image_tokens":15,"reasoning_tokens":10},` +
		`"input_tokens":200,` +
		`"output_tokens":1,` +
		`"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0,"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":0},"image_tokens":0},` +
		`"output_tokens_details":{"image_tokens":0}` +
		`}`

	t.Run("non_streaming chat.completion billing prefers chat fields over leaked input/output tokens", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		body := `{"id":"chatcmpl_pt_mix","object":"chat.completion","model":"MiniMax-M3","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":` + mixedConflictingUsage + `}`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig()}
		res, err := svc.handleNonStreamingResponsePassthrough(context.Background(), resp, c, rawChatCompletionsTestAccount(), "MiniMax-M3", "MiniMax-M3")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 1000, res.usage.InputTokens)
		require.Equal(t, 50, res.usage.OutputTokens)
		require.Equal(t, 800, res.usage.CacheReadInputTokens)
		require.Equal(t, 100, res.usage.CacheCreationInputTokens)
		require.Equal(t, 40, res.usage.CacheCreation30mInputTokens)
		require.Equal(t, 60, res.usage.CacheCreation12hInputTokens)
		require.Equal(t, 120, res.usage.ImageInputTokens)
		require.Equal(t, 15, res.usage.ImageOutputTokens)
	})

	t.Run("streaming chat.completion.chunk billing prefers chat fields over leaked input/output tokens", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		sse := strings.Join([]string{
			`data: {"id":"chatcmpl_pt_smix","object":"chat.completion.chunk","model":"MiniMax-M3","choices":[{"index":0,"delta":{"role":"assistant","content":"hi"}}]}`,
			"",
			`data: {"id":"chatcmpl_pt_smix","object":"chat.completion.chunk","model":"MiniMax-M3","choices":[],"usage":` + mixedConflictingUsage + `}`,
			"",
			"data: [DONE]",
			"",
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}
		svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig()}
		res, err := svc.handleStreamingResponsePassthrough(context.Background(), resp, c, rawChatCompletionsTestAccount(), time.Now(), "MiniMax-M3", "MiniMax-M3")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 1000, res.usage.InputTokens)
		require.Equal(t, 50, res.usage.OutputTokens)
		require.Equal(t, 800, res.usage.CacheReadInputTokens)
		require.Equal(t, 100, res.usage.CacheCreationInputTokens)
		require.Equal(t, 40, res.usage.CacheCreation30mInputTokens)
		require.Equal(t, 60, res.usage.CacheCreation12hInputTokens)
		require.Equal(t, 120, res.usage.ImageInputTokens)
		require.Equal(t, 15, res.usage.ImageOutputTokens)
	})

	t.Run("non_streaming passthrough receiving SSE chat.completion.chunk sanitizes wire lines and preserves billing", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		sse := strings.Join([]string{
			`data: {"id":"chatcmpl_pt_sse2json","object":"chat.completion.chunk","model":"MiniMax-M3","choices":[{"index":0,"delta":{"role":"assistant","content":"hi"}}]}`,
			"",
			`data: {"id":"chatcmpl_pt_sse2json","object":"chat.completion.chunk","model":"MiniMax-M3","choices":[],"usage":` + mixedConflictingUsage + `}`,
			"",
			"data: [DONE]",
			"",
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}
		svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig()}
		res, err := svc.handleNonStreamingResponsePassthrough(context.Background(), resp, c, rawChatCompletionsTestAccount(), "MiniMax-M3", "MiniMax-M3")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 1000, res.usage.InputTokens)
		require.Equal(t, 50, res.usage.OutputTokens)
		require.Equal(t, 800, res.usage.CacheReadInputTokens)
		require.Equal(t, 100, res.usage.CacheCreationInputTokens)
		wireUsage := extractTestWireUsage(t, rec.Body.String(), true)
		require.False(t, wireUsage.Get("billing_usage").Exists())
		require.False(t, wireUsage.Get("usage_semantic").Exists())
		require.False(t, wireUsage.Get("input_tokens").Exists())
		require.False(t, wireUsage.Get("output_tokens").Exists())
		require.Equal(t, int64(80), wireUsage.Get("prompt_tokens_details.text_tokens").Int())
	})
}

func TestSanitizeChatCompletionUsage_ZeroAllocCleanFastPath(t *testing.T) {
	if raceDetectorEnabled() {
		t.Skip("skipping strict 0-alloc check under -race")
	}
	cleanDelta := `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","created":1700000000,"model":"gpt-5.4","choices":[{"index":0,"delta":{"content":"hello \u4f60\u597d world"},"finish_reason":null}]}`
	cleanUsageLine := `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","created":1700000000,"model":"gpt-5.4","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120,"prompt_tokens_details":{"cached_tokens":40},"cache_creation":{"ephemeral_5m_input_tokens":10,"ephemeral_1h_input_tokens":0}}}`
	cleanJSON := []byte(`{"id":"chatcmpl_1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"hello"}}],"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120,"prompt_tokens_details":{"cached_tokens":40}}}`)

	require.Zero(t, testing.AllocsPerRun(100, func() {
		if got := sanitizeChatCompletionUsageSSELine(cleanDelta); got != cleanDelta {
			t.Fatal("delta changed")
		}
	}))
	require.Zero(t, testing.AllocsPerRun(100, func() {
		if got := sanitizeChatCompletionUsageSSELine(cleanUsageLine); got != cleanUsageLine {
			t.Fatal("clean usage line changed")
		}
	}))
	require.Zero(t, testing.AllocsPerRun(100, func() {
		if got := sanitizeChatCompletionUsageJSON(cleanJSON); len(got) != len(cleanJSON) {
			t.Fatal("clean json changed")
		}
	}))
	cleanSSEBody := cleanDelta + "\n\n" + cleanUsageLine + "\n\ndata: [DONE]\n\n"
	require.Zero(t, testing.AllocsPerRun(100, func() {
		if got, changed := sanitizeChatCompletionUsageSSEBodyIfChatObject(cleanSSEBody); changed || got != cleanSSEBody {
			t.Fatal("clean sse body changed")
		}
	}))
}

func TestExtractOpenAIUsageFromJSONBytes_AutoPreferChatOnChatObject(t *testing.T) {
	t.Parallel()

	mixed := `"usage":{"prompt_tokens":1000,"completion_tokens":50,"prompt_tokens_details":{"cached_tokens":800,"cache_write_tokens":100},"input_tokens":200,"output_tokens":1,"input_tokens_details":{"cached_tokens":10,"cache_write_tokens":5}}`

	t.Run("chat.completion auto-prefers chat fields", func(t *testing.T) {
		t.Parallel()
		u, ok := extractOpenAIUsageFromJSONBytes([]byte(`{"id":"chatcmpl_1","object":"chat.completion",` + mixed + `}`))
		require.True(t, ok)
		require.Equal(t, 1000, u.InputTokens)
		require.Equal(t, 50, u.OutputTokens)
		require.Equal(t, 800, u.CacheReadInputTokens)
		require.Equal(t, 100, u.CacheCreationInputTokens)
	})

	t.Run("data-wrapped chat.completion auto-prefers chat fields", func(t *testing.T) {
		t.Parallel()
		u, ok := extractOpenAIUsageFromJSONBytes([]byte(`{"data":{"id":"chatcmpl_1","object":"chat.completion",` + mixed + `},"success":true}`))
		require.True(t, ok)
		require.Equal(t, 1000, u.InputTokens)
		require.Equal(t, 50, u.OutputTokens)
		require.Equal(t, 800, u.CacheReadInputTokens)
		require.Equal(t, 100, u.CacheCreationInputTokens)
	})

	t.Run("response object keeps input_tokens preference", func(t *testing.T) {
		t.Parallel()
		u, ok := extractOpenAIUsageFromJSONBytes([]byte(`{"id":"resp_1","object":"response",` + mixed + `}`))
		require.True(t, ok)
		require.Equal(t, 200, u.InputTokens)
		require.Equal(t, 1, u.OutputTokens)
		require.Equal(t, 10, u.CacheReadInputTokens)
		require.Equal(t, 5, u.CacheCreationInputTokens)
	})
}

func boolJSON(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func extractTestWireUsage(t *testing.T, body string, stream bool) gjson.Result {
	t.Helper()
	if !stream {
		require.True(t, gjson.Valid(body))
		u := gjson.Get(body, "usage")
		require.True(t, u.IsObject(), "non-streaming body missing usage: %s", body)
		return u
	}
	var last gjson.Result
	for _, line := range strings.Split(body, "\n") {
		payload, ok := extractOpenAISSEDataLine(line)
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(payload)
		if trimmed == "" || trimmed == "[DONE]" {
			continue
		}
		require.True(t, gjson.Valid(trimmed), "invalid SSE JSON payload: %s", trimmed)
		if u := gjson.Get(trimmed, "usage"); u.IsObject() {
			last = u
		}
	}
	require.True(t, last.IsObject(), "streaming body missing usage chunk: %s", body)
	return last
}
