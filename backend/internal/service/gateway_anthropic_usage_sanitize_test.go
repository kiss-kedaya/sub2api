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
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const minimaxM4LeakedAnthropicUsageJSON = `{` +
	`"input_tokens":612,` +
	`"output_tokens":18,` +
	`"cache_creation_input_tokens":200,` +
	`"cache_read_input_tokens":128,` +
	`"billing_usage":{` +
	`"source":"oai_chat",` +
	`"semantic":"openai",` +
	`"openai_usage":{"prompt_tokens":940,"completion_tokens":18,"total_tokens":958}` +
	`},` +
	`"claude_cache_creation_5_m_tokens":150,` +
	`"claude_cache_creation_1_h_tokens":50` +
	`}`

const cleanOfficialAnthropicResponseJSON = `{"id":"msg_01CleanOfficial","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"thinking","thinking":"step 1","signature":"sig_valid_abc"},{"type":"text","text":"hello world"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":100,"output_tokens":25,"cache_creation_input_tokens":200,"cache_read_input_tokens":500,"cache_creation":{"ephemeral_5m_input_tokens":120,"ephemeral_1h_input_tokens":80},"server_tool_use":{"web_search_requests":2},"service_tier":"standard","inference_geo":"us","iterations":[{"type":"message","input_tokens":100,"output_tokens":25}]}}`

func TestAnthropicUsageSanitize_MiniMaxM4NonStreamingFixture(t *testing.T) {
	t.Parallel()

	raw := []byte(`{"id":"msg_mm4_01","type":"message","role":"assistant","model":"MiniMax-M4","content":[{"type":"thinking","thinking":"plan","signature":"sig_mm4"},{"type":"text","text":"pong"}],"stop_reason":"end_turn","stop_sequence":null,"usage":` + minimaxM4LeakedAnthropicUsageJSON + `}`)
	got := sanitizeAnthropicMessagesUsageJSON(raw)
	require.True(t, gjson.ValidBytes(got))

	var parsed map[string]any
	require.NoError(t, json.Unmarshal(got, &parsed))

	usage := gjson.GetBytes(got, "usage")
	require.True(t, usage.IsObject())

	// All 3 leaked relay-internal keys from MiniMax-M4 are stripped.
	for _, forbidden := range []string{
		"billing_usage",
		"claude_cache_creation_5_m_tokens",
		"claude_cache_creation_1_h_tokens",
		"usage_semantic",
		"usage_source",
	} {
		require.False(t, usage.Get(forbidden).Exists(), "expected %s to be stripped", forbidden)
	}

	// Legitimate Anthropic usage counters remain intact.
	require.Equal(t, int64(612), usage.Get("input_tokens").Int())
	require.Equal(t, int64(18), usage.Get("output_tokens").Int())
	require.Equal(t, int64(200), usage.Get("cache_creation_input_tokens").Int())
	require.Equal(t, int64(128), usage.Get("cache_read_input_tokens").Int())

	// Non-usage fields remain verbatim.
	require.Equal(t, "msg_mm4_01", gjson.GetBytes(got, "id").String())
	require.Equal(t, "message", gjson.GetBytes(got, "type").String())
	require.Equal(t, "assistant", gjson.GetBytes(got, "role").String())
	require.Equal(t, "MiniMax-M4", gjson.GetBytes(got, "model").String())
	require.Equal(t, "end_turn", gjson.GetBytes(got, "stop_reason").String())
	require.Equal(t, "plan", gjson.GetBytes(got, "content.0.thinking").String())
	require.Equal(t, "sig_mm4", gjson.GetBytes(got, "content.0.signature").String())
	require.Equal(t, "pong", gjson.GetBytes(got, "content.1.text").String())
}

func TestAnthropicUsageSanitize_PreservesAllOfficialFieldsAndEdgeCases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		input         string
		wantUnchanged bool
		check         func(t *testing.T, got []byte)
	}{
		{
			name:          "standard Anthropic response with full official usage is byte-for-byte unchanged",
			input:         cleanOfficialAnthropicResponseJSON,
			wantUnchanged: true,
		},
		{
			name:  "strips all five leaked keys while preserving every official usage field",
			input: `{"id":"msg_mixed","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":100,"output_tokens":25,"cache_creation_input_tokens":200,"cache_read_input_tokens":500,"cache_creation":{"ephemeral_5m_input_tokens":120,"ephemeral_1h_input_tokens":80},"server_tool_use":{"web_search_requests":2},"service_tier":"standard","inference_geo":"us","iterations":[{"type":"message","input_tokens":100,"output_tokens":25}],"billing_usage":{"source":"oai_chat","semantic":"openai","openai_usage":{"prompt_tokens":800}},"usage_semantic":"anthropic","usage_source":"new_api","claude_cache_creation_5_m_tokens":120,"claude_cache_creation_1_h_tokens":80,"claude_cache_creation_5m_tokens":120,"claude_cache_creation_1h_tokens":80}}`,
			check: func(t *testing.T, got []byte) {
				u := gjson.GetBytes(got, "usage")
				for _, forbidden := range []string{
					"billing_usage",
					"usage_semantic",
					"usage_source",
					"claude_cache_creation_5_m_tokens",
					"claude_cache_creation_1_h_tokens",
					"claude_cache_creation_5m_tokens",
					"claude_cache_creation_1h_tokens",
				} {
					require.False(t, u.Get(forbidden).Exists(), "expected %s stripped", forbidden)
				}
				require.Equal(t, int64(100), u.Get("input_tokens").Int())
				require.Equal(t, int64(25), u.Get("output_tokens").Int())
				require.Equal(t, int64(200), u.Get("cache_creation_input_tokens").Int())
				require.Equal(t, int64(500), u.Get("cache_read_input_tokens").Int())
				require.Equal(t, int64(120), u.Get("cache_creation.ephemeral_5m_input_tokens").Int())
				require.Equal(t, int64(80), u.Get("cache_creation.ephemeral_1h_input_tokens").Int())
				require.Equal(t, int64(2), u.Get("server_tool_use.web_search_requests").Int())
				require.Equal(t, "standard", u.Get("service_tier").String())
				require.Equal(t, "us", u.Get("inference_geo").String())
				require.Equal(t, int64(100), u.Get("iterations.0.input_tokens").Int())
				require.Equal(t, int64(25), u.Get("iterations.0.output_tokens").Int())
			},
		},
		{
			name:          "assistant prose mentioning leaked keys with clean usage stays byte-for-byte unchanged",
			input:         `{"id":"msg_prose","type":"message","role":"assistant","content":[{"type":"text","text":"Relay leaked \"billing_usage\", \"claude_cache_creation_5_m_tokens\", \"usage_semantic\", and \"usage_source\"."}],"usage":{"input_tokens":40,"output_tokens":12}}`,
			wantUnchanged: true,
		},
		{
			name:          "error envelope is never mutated",
			input:         `{"type":"error","error":{"type":"invalid_request_error","message":"bad request"},"usage":{"billing_usage":{"a":1}}}`,
			wantUnchanged: true,
		},
		{
			name:          "OpenAI Responses API envelope is never mutated",
			input:         `{"type":"response.completed","object":"response","usage":{"input_tokens":10,"output_tokens":5,"billing_usage":{"a":1}}}`,
			wantUnchanged: true,
		},
		{
			name:          "malformed truncated JSON passes through unchanged",
			input:         `{"id":"msg_trunc","type":"message","usage":{"input_tokens":10,"billing_usage":{"source":"oai_chat"`,
			wantUnchanged: true,
		},
		{
			name:  "unicode-escaped leaked keys and duplicate leaked keys are stripped",
			input: `{"id":"msg_esc","type":"message","usage":{"input_tokens":10,"output_tokens":5,"billing\u005fusage":{"a":1},"billing_usage":{"b":2},"claude_cache_creation_5\u005fm_tokens":0,"usage\u005fsemantic":"openai","usage_source":"relay"}}`,
			check: func(t *testing.T, got []byte) {
				u := gjson.GetBytes(got, "usage")
				require.False(t, u.Get("billing_usage").Exists())
				require.False(t, u.Get("claude_cache_creation_5_m_tokens").Exists())
				require.False(t, u.Get("usage_semantic").Exists())
				require.False(t, u.Get("usage_source").Exists())
				require.Equal(t, int64(10), u.Get("input_tokens").Int())
				require.Equal(t, int64(5), u.Get("output_tokens").Int())
			},
		},
		{
			name:  "unicode-escaped usage key with leaked fields is stripped",
			input: `{"id":"msg_esc_u","type":"message","\u0075sage":{"input_tokens":7,"output_tokens":3,"billing_usage":{"source":"oai_chat"}}}`,
			check: func(t *testing.T, got []byte) {
				u := gjson.GetBytes(got, "usage")
				require.False(t, u.Get("billing_usage").Exists())
				require.Equal(t, int64(7), u.Get("input_tokens").Int())
				require.Equal(t, int64(3), u.Get("output_tokens").Int())
			},
		},
		{
			name:  "UTF-8 BOM and trailing newline are preserved when sanitizing",
			input: "\xEF\xBB\xBF" + `{"id":"msg_bom","type":"message","usage":{"input_tokens":9,"billing_usage":{"x":1}}}` + "\r\n",
			check: func(t *testing.T, got []byte) {
				require.True(t, bytes.HasPrefix(got, []byte{0xEF, 0xBB, 0xBF}))
				require.True(t, bytes.HasSuffix(got, []byte("\r\n")))
				bodyNoBOM := bytes.TrimSpace(got[3:])
				require.True(t, gjson.ValidBytes(bodyNoBOM))
				require.False(t, gjson.GetBytes(bodyNoBOM, "usage.billing_usage").Exists())
				require.Equal(t, int64(9), gjson.GetBytes(bodyNoBOM, "usage.input_tokens").Int())
			},
		},
		{
			name:  "usage containing only leaked keys becomes valid empty object",
			input: `{"id":"msg_empty_u","type":"message","usage":{"billing_usage":{"a":1},"usage_source":"relay"}}`,
			check: func(t *testing.T, got []byte) {
				require.True(t, gjson.ValidBytes(got))
				require.Equal(t, "{}", gjson.GetBytes(got, "usage").Raw)
			},
		},
		{
			name:          "deeply nested adversarial JSON passes through safely without panic",
			input:         `{"id":"msg_deep","type":"message","usage":{"input_tokens":1,"billing_usage":` + strings.Repeat(`{"a":`, maxJSONFallbackDepth+10) + `1` + strings.Repeat(`}`, maxJSONFallbackDepth+10) + `}}`,
			wantUnchanged: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := []byte(tc.input)
			got := sanitizeAnthropicMessagesUsageJSON(in)
			if tc.wantUnchanged {
				require.Equal(t, tc.input, string(got))
				if len(in) > 0 {
					require.Equal(t, unsafe.SliceData(in), unsafe.SliceData(got), "clean/passthrough payload must return original backing slice")
				}
				return
			}
			require.True(t, gjson.ValidBytes(bytes.TrimPrefix(bytes.TrimSpace(got), []byte{0xEF, 0xBB, 0xBF})))
			if tc.check != nil {
				tc.check(t, got)
			}
		})
	}
}

func TestAnthropicUsageSanitize_SSELinesAndPrefixPreservation(t *testing.T) {
	t.Parallel()

	t.Run("message_start strips leaked keys from message.usage and preserves prefix/spacing/CRLF", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name   string
			prefix string
			suffix string
		}{
			{name: "standard space no newline", prefix: "data: ", suffix: ""},
			{name: "compact no space LF", prefix: "data:", suffix: "\n"},
			{name: "double space CRLF", prefix: "data:  ", suffix: "\r\n"},
			{name: "tab prefix", prefix: "data:\t", suffix: "\n"},
		} {
			line := tc.prefix + `{"type":"message_start","message":{"id":"msg_s1","type":"message","role":"assistant","model":"MiniMax-M4","content":[],"stop_reason":null,"usage":` + minimaxM4LeakedAnthropicUsageJSON + `}}` + tc.suffix
			got := sanitizeAnthropicMessagesUsageSSELine(line)
			require.True(t, strings.HasPrefix(got, tc.prefix), "%s: lost prefix", tc.name)
			require.True(t, strings.HasSuffix(got, tc.suffix), "%s: lost suffix", tc.name)

			payload := strings.TrimSpace(strings.TrimPrefix(got, tc.prefix))
			require.True(t, gjson.Valid(payload))
			require.Equal(t, "message_start", gjson.Get(payload, "type").String())
			require.Equal(t, "msg_s1", gjson.Get(payload, "message.id").String())
			require.Equal(t, "MiniMax-M4", gjson.Get(payload, "message.model").String())

			u := gjson.Get(payload, "message.usage")
			require.Equal(t, int64(612), u.Get("input_tokens").Int())
			require.Equal(t, int64(18), u.Get("output_tokens").Int())
			require.Equal(t, int64(200), u.Get("cache_creation_input_tokens").Int())
			require.Equal(t, int64(128), u.Get("cache_read_input_tokens").Int())
			require.False(t, u.Get("billing_usage").Exists())
			require.False(t, u.Get("claude_cache_creation_5_m_tokens").Exists())
			require.False(t, u.Get("claude_cache_creation_1_h_tokens").Exists())
		}
	})

	t.Run("message_delta strips leaked keys from top-level usage while keeping delta and official usage", func(t *testing.T) {
		t.Parallel()
		line := `data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"input_tokens":612,"output_tokens":42,"cache_creation":{"ephemeral_5m_input_tokens":100,"ephemeral_1h_input_tokens":0},"server_tool_use":{"web_search_requests":1},"billing_usage":{"source":"oai_chat","semantic":"openai"},"usage_semantic":"anthropic","usage_source":"new_api","claude_cache_creation_5_m_tokens":100,"claude_cache_creation_1_h_tokens":0}}`
		got := sanitizeAnthropicMessagesUsageSSELine(line)
		require.True(t, strings.HasPrefix(got, "data: "))
		payload := strings.TrimPrefix(got, "data: ")
		require.True(t, gjson.Valid(payload))
		require.Equal(t, "end_turn", gjson.Get(payload, "delta.stop_reason").String())
		u := gjson.Get(payload, "usage")
		require.Equal(t, int64(612), u.Get("input_tokens").Int())
		require.Equal(t, int64(42), u.Get("output_tokens").Int())
		require.Equal(t, int64(100), u.Get("cache_creation.ephemeral_5m_input_tokens").Int())
		require.Equal(t, int64(1), u.Get("server_tool_use.web_search_requests").Int())
		require.False(t, u.Get("billing_usage").Exists())
		require.False(t, u.Get("usage_semantic").Exists())
		require.False(t, u.Get("usage_source").Exists())
		require.False(t, u.Get("claude_cache_creation_5_m_tokens").Exists())
		require.False(t, u.Get("claude_cache_creation_1_h_tokens").Exists())
	})

	t.Run("message_start with message appearing before type still sanitizes", func(t *testing.T) {
		t.Parallel()
		line := `data: {"message":{"id":"msg_ord","usage":{"input_tokens":5,"billing_usage":{"a":1}}},"type":"message_start"}`
		got := sanitizeAnthropicMessagesUsageSSELine(line)
		payload := strings.TrimPrefix(got, "data: ")
		require.True(t, gjson.Valid(payload))
		require.False(t, gjson.Get(payload, "message.usage.billing_usage").Exists())
		require.Equal(t, int64(5), gjson.Get(payload, "message.usage.input_tokens").Int())
	})

	t.Run("non-lifecycle lines, comments, DONE, content_block_delta prose, error, and malformed JSON stay untouched", func(t *testing.T) {
		t.Parallel()
		untouchedLines := []string{
			"",
			": ping",
			"event: message_start",
			"event: message_delta",
			"data: ",
			"data: [DONE]",
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"\"usage\":{\"billing_usage\":1,\"claude_cache_creation_5_m_tokens\":0}"}}`,
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":"usage_semantic"}}`,
			`data: {"type":"ping"}`,
			`data: {"type":"message_stop"}`,
			`data: {"type":"error","error":{"type":"overloaded_error","message":"busy"},"usage":{"billing_usage":1}}`,
			`data: {"type":"message_delta","usage":{"output_tokens":5,"billing_usage":`, // malformed/truncated
		}
		for _, line := range untouchedLines {
			got := sanitizeAnthropicMessagesUsageSSELine(line)
			require.Equal(t, line, got)
		}
	})
}

func TestAnthropicUsageSanitize_ZeroAllocCleanFastPath(t *testing.T) {
	if raceDetectorEnabled() {
		t.Skip("skipping strict 0-alloc check under -race")
	}

	cleanJSON := []byte(cleanOfficialAnthropicResponseJSON)
	cleanMessageStartLine := `data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"usage":{"input_tokens":100,"output_tokens":1,"cache_creation_input_tokens":200,"cache_read_input_tokens":500,"cache_creation":{"ephemeral_5m_input_tokens":120,"ephemeral_1h_input_tokens":80},"server_tool_use":{"web_search_requests":1},"service_tier":"standard"}}}`
	cleanMessageDeltaLine := `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":42,"cache_creation":{"ephemeral_5m_input_tokens":120,"ephemeral_1h_input_tokens":80}}}`
	cleanContentDeltaLine := `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello \u4f60\u597d world"}}`
	cleanMessageStartData := []byte(strings.TrimPrefix(cleanMessageStartLine, "data: "))
	cleanMessageDeltaData := []byte(strings.TrimPrefix(cleanMessageDeltaLine, "data: "))

	require.Zero(t, testing.AllocsPerRun(100, func() {
		got := sanitizeAnthropicMessagesUsageJSON(cleanJSON)
		if unsafe.SliceData(got) != unsafe.SliceData(cleanJSON) || len(got) != len(cleanJSON) {
			t.Fatal("clean Anthropic JSON changed")
		}
	}))
	require.Zero(t, testing.AllocsPerRun(100, func() {
		if got := sanitizeAnthropicMessagesUsageSSELine(cleanMessageStartLine); got != cleanMessageStartLine {
			t.Fatal("clean message_start line changed")
		}
	}))
	require.Zero(t, testing.AllocsPerRun(100, func() {
		if got := sanitizeAnthropicMessagesUsageSSELine(cleanMessageDeltaLine); got != cleanMessageDeltaLine {
			t.Fatal("clean message_delta line changed")
		}
	}))
	require.Zero(t, testing.AllocsPerRun(100, func() {
		if got := sanitizeAnthropicMessagesUsageSSELine(cleanContentDeltaLine); got != cleanContentDeltaLine {
			t.Fatal("clean content_block_delta line changed")
		}
	}))
	require.Zero(t, testing.AllocsPerRun(100, func() {
		got := sanitizeAnthropicMessagesUsageSSEData(cleanMessageStartData)
		if unsafe.SliceData(got) != unsafe.SliceData(cleanMessageStartData) {
			t.Fatal("clean message_start data changed")
		}
	}))
	require.Zero(t, testing.AllocsPerRun(100, func() {
		got := sanitizeAnthropicMessagesUsageSSEData(cleanMessageDeltaData)
		if unsafe.SliceData(got) != unsafe.SliceData(cleanMessageDeltaData) {
			t.Fatal("clean message_delta data changed")
		}
	}))
}

func TestAnthropicUsageSanitize_EndToEndHandlers(t *testing.T) {
	gin.SetMode(gin.TestMode)

	dirtyNonStreamBody := `{"id":"msg_e2e_ns","type":"message","role":"assistant","model":"MiniMax-M4","content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn","usage":{"input_tokens":612,"output_tokens":18,"cache_creation_input_tokens":200,"cache_read_input_tokens":128,"cache_creation":{"ephemeral_5m_input_tokens":150,"ephemeral_1h_input_tokens":50},"billing_usage":{"source":"oai_chat","semantic":"openai","openai_usage":{"prompt_tokens":940,"completion_tokens":18}},"claude_cache_creation_5_m_tokens":150,"claude_cache_creation_1_h_tokens":50,"usage_semantic":"anthropic","usage_source":"new_api"}}`

	assertCleanWireUsage := func(t *testing.T, u gjson.Result) {
		t.Helper()
		require.True(t, u.IsObject())
		for _, forbidden := range []string{
			"billing_usage",
			"claude_cache_creation_5_m_tokens",
			"claude_cache_creation_1_h_tokens",
			"usage_semantic",
			"usage_source",
		} {
			require.False(t, u.Get(forbidden).Exists(), "wire usage leaked %s", forbidden)
		}
	}

	t.Run("handleNonStreamingResponse extracts billing usage and strips leaked wire fields", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(dirtyNonStreamBody)),
		}
		svc := &GatewayService{cfg: &config.Config{}, rateLimitService: &RateLimitService{}}

		res, err := svc.handleNonStreamingResponse(context.Background(), resp, c, &Account{ID: 1}, "minimax-client", "MiniMax-M4")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.NotNil(t, res.ClaudeUsage)
		require.Equal(t, 612, res.InputTokens)
		require.Equal(t, 18, res.OutputTokens)
		require.Equal(t, 200, res.CacheCreationInputTokens)
		require.Equal(t, 128, res.CacheReadInputTokens)
		require.Equal(t, 150, res.CacheCreation5mTokens)
		require.Equal(t, 50, res.CacheCreation1hTokens)

		require.True(t, gjson.ValidBytes(rec.Body.Bytes()))
		require.Equal(t, "minimax-client", gjson.GetBytes(rec.Body.Bytes(), "model").String())
		wireUsage := gjson.GetBytes(rec.Body.Bytes(), "usage")
		assertCleanWireUsage(t, wireUsage)
		require.Equal(t, int64(612), wireUsage.Get("input_tokens").Int())
		require.Equal(t, int64(18), wireUsage.Get("output_tokens").Int())
		require.Equal(t, int64(150), wireUsage.Get("cache_creation.ephemeral_5m_input_tokens").Int())
		require.Equal(t, int64(50), wireUsage.Get("cache_creation.ephemeral_1h_input_tokens").Int())
	})

	t.Run("handleNonStreamingResponseAnthropicAPIKeyPassthrough extracts billing usage and strips leaked wire fields", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(dirtyNonStreamBody)),
		}
		svc := &GatewayService{cfg: &config.Config{}, rateLimitService: &RateLimitService{}}

		res, err := svc.handleNonStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, &Account{ID: 1}, "MiniMax-M4")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 612, res.InputTokens)
		require.Equal(t, 18, res.OutputTokens)
		require.Equal(t, 200, res.CacheCreationInputTokens)
		require.Equal(t, 128, res.CacheReadInputTokens)
		require.Equal(t, 150, res.CacheCreation5mTokens)
		require.Equal(t, 50, res.CacheCreation1hTokens)

		require.True(t, gjson.ValidBytes(rec.Body.Bytes()))
		wireUsage := gjson.GetBytes(rec.Body.Bytes(), "usage")
		assertCleanWireUsage(t, wireUsage)
		require.Equal(t, int64(612), wireUsage.Get("input_tokens").Int())
		require.Equal(t, int64(18), wireUsage.Get("output_tokens").Int())
		require.Equal(t, int64(150), wireUsage.Get("cache_creation.ephemeral_5m_input_tokens").Int())
		require.Equal(t, int64(50), wireUsage.Get("cache_creation.ephemeral_1h_input_tokens").Int())
	})

	t.Run("handleNonStreamingResponseAnthropicAPIKeyPassthrough keeps ForceCacheBilling and strips leaked fields", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(dirtyNonStreamBody)),
		}
		svc := &GatewayService{cfg: &config.Config{}, rateLimitService: &RateLimitService{}}

		res, err := svc.handleNonStreamingResponseAnthropicAPIKeyPassthrough(WithForceCacheBilling(context.Background()), resp, c, &Account{ID: 1}, "MiniMax-M4")
		require.NoError(t, err)
		require.Equal(t, 612, res.InputTokens)
		require.Equal(t, 128, res.CacheReadInputTokens)

		wireUsage := gjson.GetBytes(rec.Body.Bytes(), "usage")
		assertCleanWireUsage(t, wireUsage)
		require.Equal(t, int64(0), wireUsage.Get("input_tokens").Int())
		require.Equal(t, int64(740), wireUsage.Get("cache_read_input_tokens").Int())
	})

	dirtySSE := strings.Join([]string{
		"event: message_start",
		`data: {"type":"message_start","message":{"id":"msg_sse_1","type":"message","role":"assistant","model":"MiniMax-M4","content":[],"stop_reason":null,"usage":{"input_tokens":612,"output_tokens":1,"cache_creation_input_tokens":200,"cache_read_input_tokens":128,"cache_creation":{"ephemeral_5m_input_tokens":150,"ephemeral_1h_input_tokens":50},"billing_usage":{"source":"oai_chat","semantic":"openai"},"claude_cache_creation_5_m_tokens":150,"claude_cache_creation_1_h_tokens":50,"usage_semantic":"anthropic"}}}`,
		"",
		"event: content_block_delta",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"field billing_usage stays in text"}}`,
		"",
		"event: message_delta",
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":27,"billing_usage":{"source":"oai_chat","semantic":"openai","openai_usage":{"completion_tokens":27}},"usage_source":"new_api","claude_cache_creation_5_m_tokens":0,"claude_cache_creation_1_h_tokens":0}}`,
		"",
		"event: message_stop",
		`data: {"type":"message_stop"}`,
		"",
		"",
	}, "\n")

	verifyStreamWire := func(t *testing.T, wire string, expectedModel string) {
		t.Helper()
		var sawStart, sawDelta, sawText bool
		for _, line := range strings.Split(wire, "\n") {
			payload, ok := extractAnthropicSSEDataLine(line)
			if !ok {
				continue
			}
			trimmed := strings.TrimSpace(payload)
			if trimmed == "" || trimmed == "[DONE]" {
				continue
			}
			require.True(t, gjson.Valid(trimmed), "invalid SSE JSON: %s", trimmed)
			switch gjson.Get(trimmed, "type").String() {
			case "message_start":
				sawStart = true
				require.Equal(t, expectedModel, gjson.Get(trimmed, "message.model").String())
				u := gjson.Get(trimmed, "message.usage")
				assertCleanWireUsage(t, u)
				require.Equal(t, int64(612), u.Get("input_tokens").Int())
				require.Equal(t, int64(200), u.Get("cache_creation_input_tokens").Int())
				require.Equal(t, int64(128), u.Get("cache_read_input_tokens").Int())
				require.Equal(t, int64(150), u.Get("cache_creation.ephemeral_5m_input_tokens").Int())
				require.Equal(t, int64(50), u.Get("cache_creation.ephemeral_1h_input_tokens").Int())
			case "content_block_delta":
				sawText = true
				require.Equal(t, "field billing_usage stays in text", gjson.Get(trimmed, "delta.text").String())
			case "message_delta":
				sawDelta = true
				u := gjson.Get(trimmed, "usage")
				assertCleanWireUsage(t, u)
				require.Equal(t, int64(27), u.Get("output_tokens").Int())
			}
		}
		require.True(t, sawStart, "expected message_start in wire SSE")
		require.True(t, sawText, "expected content_block_delta in wire SSE")
		require.True(t, sawDelta, "expected message_delta in wire SSE")
	}

	t.Run("handleStreamingResponse fast lifecycle path preserves billing and sanitizes wire SSE", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(dirtySSE)),
		}
		svc := &GatewayService{
			cfg:              &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			rateLimitService: &RateLimitService{},
		}

		res, err := svc.handleStreamingResponse(context.Background(), resp, c, &Account{ID: 1}, time.Now(), "MiniMax-M4", "MiniMax-M4", false)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 612, res.usage.InputTokens)
		require.Equal(t, 27, res.usage.OutputTokens)
		require.Equal(t, 200, res.usage.CacheCreationInputTokens)
		require.Equal(t, 128, res.usage.CacheReadInputTokens)
		require.Equal(t, 150, res.usage.CacheCreation5mTokens)
		require.Equal(t, 50, res.usage.CacheCreation1hTokens)

		verifyStreamWire(t, rec.Body.String(), "MiniMax-M4")
	})

	t.Run("handleStreamingResponse slow rewrite path (model mapping) preserves billing and sanitizes wire SSE", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(dirtySSE)),
		}
		svc := &GatewayService{
			cfg:              &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			rateLimitService: &RateLimitService{},
		}

		res, err := svc.handleStreamingResponse(context.Background(), resp, c, &Account{ID: 1}, time.Now(), "minimax-client", "MiniMax-M4", false)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 612, res.usage.InputTokens)
		require.Equal(t, 27, res.usage.OutputTokens)
		require.Equal(t, 200, res.usage.CacheCreationInputTokens)
		require.Equal(t, 128, res.usage.CacheReadInputTokens)
		require.Equal(t, 150, res.usage.CacheCreation5mTokens)
		require.Equal(t, 50, res.usage.CacheCreation1hTokens)

		verifyStreamWire(t, rec.Body.String(), "minimax-client")
	})

	t.Run("handleStreamingResponseAnthropicAPIKeyPassthrough preserves billing and sanitizes wire SSE", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(dirtySSE)),
		}
		svc := &GatewayService{
			cfg:              &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			rateLimitService: &RateLimitService{},
		}

		res, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, &Account{ID: 1}, time.Now(), "MiniMax-M4")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 612, res.usage.InputTokens)
		require.Equal(t, 27, res.usage.OutputTokens)
		require.Equal(t, 200, res.usage.CacheCreationInputTokens)
		require.Equal(t, 128, res.usage.CacheReadInputTokens)
		require.Equal(t, 150, res.usage.CacheCreation5mTokens)
		require.Equal(t, 50, res.usage.CacheCreation1hTokens)

		verifyStreamWire(t, rec.Body.String(), "MiniMax-M4")
	})

	t.Run("handleNativeAnthropicBufferedResponse (CN-provider MiniMax) preserves billing and strips leaked wire fields", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(dirtyNonStreamBody)),
		}
		oaiSvc := &OpenAIGatewayService{
			cfg:              &config.Config{},
			rateLimitService: &RateLimitService{},
		}
		acct := &Account{ID: 1, Platform: PlatformMiniMax, Type: AccountTypeAPIKey}

		res, err := oaiSvc.handleNativeAnthropicBufferedResponse(context.Background(), resp, c, acct, "MiniMax-M4", "MiniMax-M4", "MiniMax-M4", nil, time.Now())
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 940, res.Usage.InputTokens) // 612 uncached + 200 cache_creation + 128 cache_read (OpenAIUsage total input convention)
		require.Equal(t, 18, res.Usage.OutputTokens)
		require.Equal(t, 200, res.Usage.CacheCreationInputTokens)
		require.Equal(t, 128, res.Usage.CacheReadInputTokens)
		require.Equal(t, 150, res.Usage.CacheCreation5mTokens)
		require.Equal(t, 50, res.Usage.CacheCreation1hTokens)

		require.True(t, gjson.ValidBytes(rec.Body.Bytes()))
		wireUsage := gjson.GetBytes(rec.Body.Bytes(), "usage")
		assertCleanWireUsage(t, wireUsage)
		require.Equal(t, int64(612), wireUsage.Get("input_tokens").Int())
		require.Equal(t, int64(18), wireUsage.Get("output_tokens").Int())
		require.Equal(t, int64(200), wireUsage.Get("cache_creation_input_tokens").Int())
		require.Equal(t, int64(128), wireUsage.Get("cache_read_input_tokens").Int())
		require.Equal(t, int64(150), wireUsage.Get("cache_creation.ephemeral_5m_input_tokens").Int())
		require.Equal(t, int64(50), wireUsage.Get("cache_creation.ephemeral_1h_input_tokens").Int())
	})

	t.Run("handleNativeAnthropicBufferedResponse clean official payload is byte-for-byte unchanged", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(cleanOfficialAnthropicResponseJSON)),
		}
		oaiSvc := &OpenAIGatewayService{
			cfg:              &config.Config{},
			rateLimitService: &RateLimitService{},
		}
		acct := &Account{ID: 1, Platform: PlatformMiniMax, Type: AccountTypeAPIKey}

		res, err := oaiSvc.handleNativeAnthropicBufferedResponse(context.Background(), resp, c, acct, "claude-sonnet-4-6", "claude-sonnet-4-6", "claude-sonnet-4-6", nil, time.Now())
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, cleanOfficialAnthropicResponseJSON, rec.Body.String())
	})

	t.Run("handleNativeAnthropicStreamingResponse (CN-provider MiniMax) preserves billing and sanitizes wire SSE", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(dirtySSE)),
		}
		oaiSvc := &OpenAIGatewayService{
			cfg:              &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			rateLimitService: &RateLimitService{},
		}
		acct := &Account{ID: 1, Platform: PlatformMiniMax, Type: AccountTypeAPIKey}

		res, err := oaiSvc.handleNativeAnthropicStreamingResponse(context.Background(), resp, c, acct, "MiniMax-M4", "MiniMax-M4", "MiniMax-M4", nil, time.Now())
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 940, res.Usage.InputTokens) // 612 uncached + 200 cache_creation + 128 cache_read (OpenAIUsage total input convention)
		require.Equal(t, 27, res.Usage.OutputTokens)
		require.Equal(t, 200, res.Usage.CacheCreationInputTokens)
		require.Equal(t, 128, res.Usage.CacheReadInputTokens)
		require.Equal(t, 150, res.Usage.CacheCreation5mTokens)
		require.Equal(t, 50, res.Usage.CacheCreation1hTokens)

		verifyStreamWire(t, rec.Body.String(), "MiniMax-M4")
	})

	t.Run("handleNativeAnthropicStreamingResponse clean SSE stays byte-for-byte unchanged", func(t *testing.T) {
		cleanSSE := strings.Join([]string{
			"event: message_start",
			`data: {"type":"message_start","message":{"id":"msg_clean_1","type":"message","role":"assistant","model":"MiniMax-M4","content":[],"stop_reason":null,"usage":{"input_tokens":100,"output_tokens":1,"cache_creation":{"ephemeral_5m_input_tokens":40,"ephemeral_1h_input_tokens":0}}}}`,
			"",
			"event: content_block_delta",
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
			"",
			"event: message_delta",
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":9}}`,
			"",
			"event: message_stop",
			`data: {"type":"message_stop"}`,
			"",
			"",
		}, "\n")
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(cleanSSE)),
		}
		oaiSvc := &OpenAIGatewayService{
			cfg:              &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			rateLimitService: &RateLimitService{},
		}
		acct := &Account{ID: 1, Platform: PlatformMiniMax, Type: AccountTypeAPIKey}

		res, err := oaiSvc.handleNativeAnthropicStreamingResponse(context.Background(), resp, c, acct, "MiniMax-M4", "MiniMax-M4", "MiniMax-M4", nil, time.Now())
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 140, res.Usage.InputTokens) // 100 uncached + 40 cache_creation (OpenAIUsage total input convention)
		require.Equal(t, 9, res.Usage.OutputTokens)
		require.Equal(t, cleanSSE, rec.Body.String())
	})
}

func BenchmarkAnthropicUsageSanitize_CleanJSON(b *testing.B) {
	body := []byte(cleanOfficialAnthropicResponseJSON)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = sanitizeAnthropicMessagesUsageJSON(body)
	}
}

func BenchmarkAnthropicUsageSanitize_CleanSSELine(b *testing.B) {
	line := `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":42,"cache_creation":{"ephemeral_5m_input_tokens":120,"ephemeral_1h_input_tokens":80}}}`
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = sanitizeAnthropicMessagesUsageSSELine(line)
	}
}

func BenchmarkAnthropicUsageSanitize_DirtyMiniMaxJSON(b *testing.B) {
	body := []byte(`{"id":"msg_mm4_01","type":"message","role":"assistant","model":"MiniMax-M4","content":[{"type":"text","text":"pong"}],"stop_reason":"end_turn","usage":` + minimaxM4LeakedAnthropicUsageJSON + `}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = sanitizeAnthropicMessagesUsageJSON(body)
	}
}

func BenchmarkAnthropicUsageSanitize_DirtyMiniMaxSSELine(b *testing.B) {
	line := `data: {"type":"message_start","message":{"id":"msg_s1","type":"message","role":"assistant","model":"MiniMax-M4","content":[],"usage":` + minimaxM4LeakedAnthropicUsageJSON + `}}`
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = sanitizeAnthropicMessagesUsageSSELine(line)
	}
}
