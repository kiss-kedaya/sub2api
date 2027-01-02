//go:build unit

package service

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGenerateSessionHash_StreamingCacheableParity(t *testing.T) {
	svc := &GatewayService{}
	cases := []struct {
		name string
		body string
	}{
		{
			name: "system_ephemeral_ignores_sliding_messages_with_escapes_and_surrogates",
			body: `{
				"model":"claude-sonnet-4",
				"system":[{"type":"text","text":"sys block 1\n\"quoted\"\t\\path\/\u4e2d\u6587\uD83D\uDE00","cache_control":{"type":"ephemeral"}}],
				"messages":[
					{"role":"user","content":[{"type":"text","text":"ignored first"}]},
					{"role":"user","content":[
						{"type":"text","text":"sliding turn breakpoint","cache_control":{"type":"ephemeral"}},
						{"type":"text","text":" second part"}
					]}
				]
			}`,
		},
		{
			name: "multi_block_system_ephemeral_ignores_non_cacheable_blocks",
			body: `{
				"model":"claude-sonnet-4",
				"system":[
					{"type":"text","text":"sys A\n","cache_control":{"type":"ephemeral"}},
					{"type":"text","text":"sys non-cache"},
					{"type":"text","text":"sys B \"quoted\"","cache_control":{"type":"ephemeral"}}
				],
				"messages":[
					{"role":"user","content":[{"type":"image","source":{"type":"base64"},"cache_control":{"type":"ephemeral"}}]},
					{"role":"user","content":[{"type":"text","text":"later msg","cache_control":{"type":"ephemeral"}}]}
				]
			}`,
		},
		{
			name: "escaped_cache_control_key_fallback",
			body: `{
				"model":"claude-sonnet-4",
				"system":[{"type":"text","text":"escaped sys","\u0063ache_control":{"type":"ephemeral"}}],
				"messages":[{"role":"user","content":[{"type":"text","text":"plain"}]}]
			}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parsed, err := ParseGatewayRequest(NewRequestBodyRef([]byte(tc.body)), PlatformAnthropic)
			require.NoError(t, err)

			wantContent := svc.extractCacheableContent(parsed)
			require.NotEmpty(t, wantContent)
			wantHash := svc.hashContent(wantContent)

			var streamHasher xxhashCountingWriter
			streamHasher.h.Reset()
			writeCacheableTextFromSystemRaw(&streamHasher, parsed.SystemRaw())
			require.Positive(t, streamHasher.n)
			require.Equal(t, wantHash, strconv.FormatUint(streamHasher.h.Sum64(), 36))

			// On system-only payloads, GenerateSessionHash matches the pure system cacheable hash.
			sysOnlyBody := `{"model":"claude-sonnet-4","system":` + string(parsed.SystemRaw()) + `}`
			sysOnlyParsed, err := ParseGatewayRequest(NewRequestBodyRef([]byte(sysOnlyBody)), PlatformAnthropic)
			require.NoError(t, err)
			require.Equal(t, wantHash, svc.GenerateSessionHash(sysOnlyParsed))
		})
	}
}

func TestScanAnthropicFastSSEFrame_StrictJSONValidation(t *testing.T) {
	validCases := []struct {
		name      string
		line      string
		eventType string
		deltaType string
		blockType string
		payload   string
		hasIndex  bool
		index     int
	}{
		{
			name:      "text_delta_out_of_order_keys",
			line:      `{"delta":{"text":"hi\nthere","type":"text_delta"},"index":2,"type":"content_block_delta"}`,
			eventType: "content_block_delta",
			deltaType: "text_delta",
			payload:   `"hi\nthere"`,
			hasIndex:  true,
			index:     2,
		},
		{
			name:      "content_block_start_tool_use",
			line:      `{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_1","name":"Read","input":{}}}`,
			eventType: "content_block_start",
			blockType: "tool_use",
			payload:   `"Read"`,
			hasIndex:  true,
			index:     1,
		},
		{
			name:      "ping_and_extra_fields",
			line:      `{"type":"ping","extra":[1,true,null,{"k":"v"}]}`,
			eventType: "ping",
		},
		{
			name:      "message_stop",
			line:      `{"type":"message_stop"}`,
			eventType: "message_stop",
		},
	}

	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			got, handled := scanAnthropicFastSSEFrame(tc.line, []byte(tc.line))
			require.True(t, handled)
			require.Equal(t, tc.eventType, got.eventType)
			require.Equal(t, tc.deltaType, got.deltaType)
			require.Equal(t, tc.blockType, got.blockType)
			require.Equal(t, tc.hasIndex, got.hasIndex)
			require.Equal(t, tc.index, got.index)
			if tc.deltaType != "" {
				require.Equal(t, tc.payload, got.deltaPayloadRaw)
			}
			if tc.blockType != "" {
				require.Equal(t, tc.payload, got.blockPayloadRaw)
			}
		})
	}

	invalidCases := []string{
		`{"type":"ping",}`,
		`{"type":"ping"} trailing`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"unterminated}}`,
		`{"type":"content_block_delta","index":01,"delta":{"type":"text_delta","text":"badnum"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"bad\x20esc"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok",}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"bad",}}`,
		`{"type":"content_block_delta","delta":{"type":"text_delta","text":"ok"},"error":{"type":"overloaded"}}`,
		`{"type":"message_start","message":{"id":"msg_1"}}`,
	}
	for _, line := range invalidCases {
		_, handled := scanAnthropicFastSSEFrame(line, []byte(line))
		require.False(t, handled, "expected handled=false for %s", line)
	}
}

func TestAntigravityGeminiModelObserver_ShortCircuitAndConflictDetection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	obs := newAntigravityGeminiModelObserver(c)

	obs.observePayloadBytes([]byte(`{"response":{"candidates":[{"content":{"parts":[{"text":"hi"}]}}],"modelVersion":"gemini-2.5-pro"}}`))
	require.Equal(t, "gemini-2.5-pro", observedUpstreamResponseModel(c))
	require.False(t, observedUpstreamResponseModelConflict(c))

	// Repeated identical modelVersion takes fast skip path without conflict.
	obs.observePayloadBytes([]byte(`{"response":{"candidates":[{"content":{"parts":[{"text":"more"}]}}],"modelVersion":"gemini-2.5-pro"}}`))
	require.Equal(t, "gemini-2.5-pro", observedUpstreamResponseModel(c))
	require.False(t, observedUpstreamResponseModelConflict(c))

	// Text echoes the old modelVersion while real field switches to a different model -> must still detect conflict.
	obs.observePayloadBytes([]byte(`{"response":{"candidates":[{"content":{"parts":[{"text":"\"modelVersion\":\"gemini-2.5-pro\""}]}}],"modelVersion":"gemini-2.5-flash"}}`))
	require.Equal(t, "gemini-2.5-flash", observedUpstreamResponseModel(c))
	require.True(t, observedUpstreamResponseModelConflict(c))
}

func TestNormalizeOpenAIAPIKeyStoreFalseReasoningReplay_SpanRewriteParity(t *testing.T) {
	encPayload := strings.Repeat("QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo=", 40)
	body := []byte(`{"model":"gpt-5.4","store":false,"input":[` +
		`{"type":"reasoning","id":"rs_123","encrypted_content":"` + encPayload + `"},` +
		`{"type":"reasoning","id":"rs_456","summary":null,"encrypted_content":"` + encPayload + `","extra":{"k":1}},` +
		`{"type":"reasoning","id":"rs_drop_no_enc"},` +
		`{"type":"item_reference","id":"rs_ref_drop"},` +
		`{"type":"message","role":"user","call_id":"call_strip","content":"hello <world> & friends"}` +
		`]}`)

	gotFast, changedFast, errFast := normalizeOpenAIAPIKeyStoreFalseReasoningReplay(nil, body, false)
	require.NoError(t, errFast)
	require.True(t, changedFast)

	gotDecoded, changedDecoded, errDecoded := normalizeOpenAIAPIKeyStoreFalseReasoningReplayDecoded(body, false)
	require.NoError(t, errDecoded)
	require.True(t, changedDecoded)

	require.JSONEq(t, string(gotDecoded), string(gotFast))
	require.Contains(t, string(gotFast), encPayload)
}

func TestMarkOpenAIPersistentContext_WithBodyTop(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prevMin := bodyTopMinBytes.Swap(16)
	t.Cleanup(func() { bodyTopMinBytes.Store(prevMin) })

	cases := []struct {
		name           string
		body           string
		model          string
		wantPersistent bool
		wantExtended   bool
	}{
		{
			name:           "experimental_persistent",
			body:           `{"model":"gpt-6.3-astra","reasoning":{"experimental":{"persistent":{"deadline":"24h"}}},"input":"hello"}`,
			model:          "gpt-6.3-astra",
			wantPersistent: true,
			wantExtended:   true,
		},
		{
			name:           "gpt63_disabled_effort",
			body:           `{"model":"gpt-6.3-astra","reasoning":{"effort":"disabled"},"input":"hello"}`,
			model:          "gpt-6.3-astra",
			wantPersistent: true,
			wantExtended:   true,
		},
		{
			name:           "background_true_only_extends_sticky",
			body:           `{"model":"gpt-6.3-astra","background":true,"input":"hello"}`,
			model:          "gpt-6.3-astra",
			wantPersistent: false,
			wantExtended:   true,
		},
		{
			name:           "plain_non_persistent",
			body:           `{"model":"gpt-5.4","reasoning":{"effort":"disabled"},"input":"hello"}`,
			model:          "gpt-5.4",
			wantPersistent: false,
			wantExtended:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			got := markOpenAIPersistentContext(c, []byte(tc.body), tc.model)
			require.Equal(t, tc.wantPersistent, got)
			require.Equal(t, tc.wantPersistent, isOpenAIPersistentRequestContext(c))
			require.Equal(t, tc.wantExtended, hasOpenAIExtendedResponseStickyContext(c))
		})
	}
}
