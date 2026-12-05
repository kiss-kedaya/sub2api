//go:build unit

package apicompat

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func refEstimateTokensForText(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	runes := []rune(s)
	ascii := 0
	for _, r := range runes {
		if r <= 0x7f {
			ascii++
		}
	}
	if float64(ascii)/float64(len(runes)) >= 0.8 {
		return (len(runes) + 3) / 4
	}
	return len(runes)
}

func TestTextAndTrimmedMeters_ExactParityAcrossBoundariesAndEscapes(t *testing.T) {
	t.Parallel()

	samples := []string{
		"",
		"   \t\r\n  ",
		"\u00a0\u3000\u2003",
		"a",
		"1234567",
		"12345678",
		"123456789",
		"1234567890123456",
		"  hello world! this is a longer ASCII sentence crossing multiple 8-byte SWAR chunks.  \n",
		"从前有一只可爱的可达鸭，在写高性能零分配流式计费代码。",
		"  \u3000混合 Mixed ASCII and 中文字符 80% boundary test 1234567890!\u3000 ",
		"éπЖ😀🚀\u00e0\u0800\u1000\uD7FF\uE000\uFFFD",
		string([]byte{0xff, 'a', 'b', 0x80, 'c', 0xe4, 0xb8}), // invalid UTF-8 sequences
		strings.Repeat("The quick brown fox jumps over the lazy dog. ", 64),
	}

	for _, s := range samples {
		require.Equal(t, refEstimateTokensForText(s), EstimateTokensForTextFast(s), "EstimateTokensForTextFast(%q)", s)

		// Chunked TrimmedTextTokenMeter across odd splits (1, 3, 7 bytes) must match whole string.
		var trimmed TrimmedTextTokenMeter
		for i := 0; i < len(s); {
			step := (i % 7) + 1
			if i+step > len(s) {
				step = len(s) - i
			}
			// Keep valid UTF-8 chunk boundaries when splitting strings.
			if s[i] < 0x80 {
				trimmed.AddString(s[i : i+1])
				i++
				continue
			}
			trimmed.AddString(s[i:])
			break
		}
		require.Equal(t, refEstimateTokensForText(s), trimmed.Tokens(), "TrimmedTextTokenMeter chunked(%q)", s)

		// JSON string encoding roundtrip through AddJSONStringRaw (TextTokenMeter & TrimmedTextTokenMeter).
		if strings.ToValidUTF8(s, "") == s {
			encoded, err := json.Marshal(s)
			require.NoError(t, err)

			var tm TrimmedTextTokenMeter
			decLen := tm.AddJSONStringRaw(encoded)
			require.Equal(t, len(s), decLen, "TrimmedTextTokenMeter.AddJSONStringRaw len(%q)", s)
			require.Equal(t, refEstimateTokensForText(s), tm.Tokens(), "TrimmedTextTokenMeter.AddJSONStringRaw tokens(%q)", s)
			require.Equal(t, len(s), JSONStringDecodedLen(encoded), "JSONStringDecodedLen(%q)", s)

			var um TextTokenMeter
			umLen := um.AddJSONStringRaw(encoded)
			require.Equal(t, len(s), umLen)
			var refUM TextTokenMeter
			refUM.AddString(s)
			require.Equal(t, refUM.Tokens(), um.Tokens())
		}
	}
}

func TestJSONStringMeters_UnicodeEscapesAndSurrogates(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		raw      string
		wantText string
	}{
		{"plain escapes", `"line1\n\"quoted\"\\slash\/tab\t\b\f\r"`, "line1\n\"quoted\"\\slash/tab\t\b\f\r"},
		{"ascii unicode escape", `"\u0048\u0065\u006c\u006c\u006f"`, "Hello"},
		{"cjk unicode escape", `"\u4e2d\u6587\u6d4b\u8bd5"`, "中文测试"},
		{"surrogate pair emoji", `"hi \uD83D\uDE00!"`, "hi 😀!"},
		{"unpaired high surrogate", `"a\uD800b"`, "a\uFFFDb"},
		{"unpaired low surrogate", `"a\uDC00b"`, "a\uFFFDb"},
		{"unicode space edges", `"\u0020\u3000hello\u3000\n"`, " \u3000hello\u3000\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(tc.raw)
			require.Equal(t, len(tc.wantText), JSONStringDecodedLen(raw))

			var um TextTokenMeter
			require.Equal(t, len(tc.wantText), um.AddJSONStringRaw(raw))
			var refUM TextTokenMeter
			refUM.AddString(tc.wantText)
			require.Equal(t, refUM.Tokens(), um.Tokens())

			var tm TrimmedTextTokenMeter
			require.Equal(t, len(tc.wantText), tm.AddJSONStringRaw(raw))
			require.Equal(t, refEstimateTokensForText(tc.wantText), tm.Tokens())
		})
	}
}

func TestResponsesOutputMeter_AllEventTypesAndNoDoubleCounting(t *testing.T) {
	t.Parallel()

	t.Run("chat completions passthrough deltas are metered", func(t *testing.T) {
		var m ResponsesOutputMeter
		m.ObserveEvent("", []byte(`{"id":"chatcmpl-1","choices":[{"index":0,"delta":{"reasoning_content":"step by step plan","reasoning":"duplicate ignored"}}]}`))
		m.ObserveEvent("", []byte(`{"id":"chatcmpl-1","choices":[{"index":0,"delta":{"content":"Hello from passthrough!"}}]}`))
		m.ObserveEvent("", []byte(`{"id":"chatcmpl-1","choices":[{"index":0,"delta":{"refusal":"minor caveat"}}]}`))
		m.ObserveEvent("", []byte(`{"id":"chatcmpl-1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"name":"lookup","arguments":"{\"id\":1}"}}]}}]}`))
		want := EstimateTokensForTextFast("step by step plan") +
			EstimateTokensForTextFast("Hello from passthrough!") +
			EstimateTokensForTextFast("minor caveat") +
			EstimateTokensForTextFast(`lookup{"id":1}`)
		require.Equal(t, want, m.Tokens())
	})

	t.Run("reasoning encrypted_content metered without double counting summary", func(t *testing.T) {
		enc := strings.Repeat("A", 1600) // 1600 / 16 = 100 tokens
		var m ResponsesOutputMeter
		m.ObserveEvent("response.output_item.added", []byte(`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1","summary":[]}}`))
		m.ObserveEvent("response.reasoning_summary_text.delta", []byte(`{"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"short summary"}`))
		m.ObserveEvent("response.reasoning_summary_text.done", []byte(`{"type":"response.reasoning_summary_text.done","output_index":0,"text":"short summary"}`))
		m.ObserveEvent("response.reasoning_summary_part.done", []byte(`{"type":"response.reasoning_summary_part.done","output_index":0,"part":{"type":"summary_text","text":"short summary"}}`))
		m.ObserveEvent("response.output_item.done", []byte(`{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"short summary"}],"encrypted_content":"`+enc+`"}}`))
		// max(visible summary=4, encrypted=100) == 100, NOT 104 or 116!
		require.Equal(t, EstimateEncryptedBlobTokens(len(enc)), m.Tokens())
	})

	t.Run("text delta + leaf done + part done + item done never double counts", func(t *testing.T) {
		text := "This complete assistant message must only be counted once even after every done event."
		var m ResponsesOutputMeter
		m.ObserveEvent("response.output_text.delta", []byte(`{"type":"response.output_text.delta","output_index":0,"delta":"This complete assistant message "}`))
		m.ObserveEvent("response.output_text.delta", []byte(`{"type":"response.output_text.delta","output_index":0,"delta":"must only be counted once even after every done event."}`))
		m.ObserveEvent("response.output_text.done", []byte(`{"type":"response.output_text.done","output_index":0,"text":"`+text+`"}`))
		m.ObserveEvent("response.content_part.done", []byte(`{"type":"response.content_part.done","output_index":0,"part":{"type":"output_text","text":"`+text+`"}}`))
		m.ObserveEvent("response.output_item.done", []byte(`{"type":"response.output_item.done","output_index":0,"item":{"type":"message","content":[{"type":"output_text","text":"`+text+`"}]}}`))
		require.Equal(t, EstimateTokensForTextFast(text), m.Tokens())
	})

	t.Run("each Responses output variant metered independently with exact expected count", func(t *testing.T) {
		variants := []struct {
			name string
			ev   string
			data string
			want int
		}{
			{"done-only message", "response.output_item.done", `{"type":"response.output_item.done","output_index":0,"item":{"type":"message","content":[{"type":"output_text","text":"done only text"}]}}`, EstimateTokensForTextFast("done only text")},
			{"compaction", "response.output_item.done", `{"type":"response.output_item.done","output_index":0,"item":{"type":"compaction","encrypted_content":"` + strings.Repeat("B", 320) + `"}}`, EstimateEncryptedBlobTokens(320)},
			{"code_interpreter delta", "response.code_interpreter_call_code.delta", `{"type":"response.code_interpreter_call_code.delta","output_index":0,"delta":"print(1+1)"}`, EstimateTokensForTextFast("print(1+1)")},
			{"mcp_call", "response.output_item.done", `{"type":"response.output_item.done","output_index":0,"item":{"type":"mcp_call","name":"fetch_doc","arguments":"{\"url\":\"https://example.com\"}"}}`, EstimateTokensForTextFast("fetch_doc") + EstimateTokensForTextFast(`{"url":"https://example.com"}`)},
			{"local_shell_call", "response.output_item.done", `{"type":"response.output_item.done","output_index":0,"item":{"type":"local_shell_call","action":{"command":["bash","-lc","ls -la"]}}}`, EstimateTokensForTextFast("bash-lcls -la")},
			{"apply_patch_call", "response.output_item.done", `{"type":"response.output_item.done","output_index":0,"item":{"type":"apply_patch_call","operation":{"path":"main.go","diff":"+return nil"}}}`, EstimateTokensForTextFast("main.go+return nil")},
			{"web_search_call", "response.output_item.done", `{"type":"response.output_item.done","output_index":0,"item":{"type":"web_search_call","action":{"query":"golang swar ascii"}}}`, EstimateTokensForTextFast("golang swar ascii")},
		}
		for _, tc := range variants {
			t.Run(tc.name, func(t *testing.T) {
				var m ResponsesOutputMeter
				m.ObserveEvent(tc.ev, []byte(tc.data))
				require.Equal(t, tc.want, m.Tokens())
			})
		}
	})

	t.Run("mixed items across output_index sum without dropping delta or done items", func(t *testing.T) {
		var m ResponsesOutputMeter
		// Item 0: delta-only message; Item 1: done-only message (same category, different output_index -> must SUM)
		m.ObserveEvent("response.output_text.delta", []byte(`{"type":"response.output_text.delta","output_index":0,"delta":"first message delta text"}`))
		m.ObserveEvent("response.output_item.done", []byte(`{"type":"response.output_item.done","output_index":1,"item":{"type":"message","content":[{"type":"output_text","text":"second message done only"}]}}`))
		// Item 2: delta-only reasoning; Item 3: encrypted-only reasoning (must SUM)
		m.ObserveEvent("response.reasoning_summary_text.delta", []byte(`{"type":"response.reasoning_summary_text.delta","output_index":2,"delta":"reasoning summary delta"}`))
		m.ObserveEvent("response.output_item.done", []byte(`{"type":"response.output_item.done","output_index":3,"item":{"type":"reasoning","encrypted_content":"`+strings.Repeat("R", 320)+`"}}`))
		// Item 4: code_interpreter delta + matching done (same output_index -> max, no double count)
		m.ObserveEvent("response.code_interpreter_call_code.delta", []byte(`{"type":"response.code_interpreter_call_code.delta","output_index":4,"delta":"print(1+1)"}`))
		m.ObserveEvent("response.output_item.done", []byte(`{"type":"response.output_item.done","output_index":4,"item":{"type":"code_interpreter_call","code":"print(1+1)"}}`))
		// Item 5: local_shell_call; Item 6: apply_patch_call; Item 7: web_search_call (all sum independently)
		m.ObserveEvent("response.output_item.done", []byte(`{"type":"response.output_item.done","output_index":5,"item":{"type":"local_shell_call","action":{"command":["bash","-lc","ls -la"]}}}`))
		m.ObserveEvent("response.output_item.done", []byte(`{"type":"response.output_item.done","output_index":6,"item":{"type":"apply_patch_call","operation":{"path":"main.go","diff":"+return nil"}}}`))
		m.ObserveEvent("response.output_item.done", []byte(`{"type":"response.output_item.done","output_index":7,"item":{"type":"web_search_call","action":{"query":"golang swar ascii"}}}`))

		want := EstimateTokensForTextFast("first message delta text") +
			EstimateTokensForTextFast("second message done only") +
			EstimateTokensForTextFast("reasoning summary delta") +
			EstimateEncryptedBlobTokens(320) +
			EstimateTokensForTextFast("print(1+1)") +
			EstimateTokensForTextFast("bash-lcls -la") +
			EstimateTokensForTextFast("main.go+return nil") +
			EstimateTokensForTextFast("golang swar ascii")
		require.Equal(t, want, m.Tokens())
	})

	t.Run("image_generation_call is excluded from text token estimate", func(t *testing.T) {
		var m ResponsesOutputMeter
		m.ObserveEvent("response.output_item.done", []byte(`{"type":"response.output_item.done","output_index":0,"item":{"type":"image_generation_call","result":"`+strings.Repeat("Z", 10000)+`"}}`))
		require.Zero(t, m.Tokens())
	})

	t.Run("unindexed tool deltas without output_item.added and >8 overflow tools", func(t *testing.T) {
		var m ResponsesOutputMeter
		for idx := 0; idx < 11; idx++ {
			b, err := json.Marshal(map[string]any{
				"type":         "response.function_call_arguments.delta",
				"output_index": idx,
				"delta":        `{"k":"value1234"}`,
			})
			require.NoError(t, err)
			m.ObserveEvent("response.function_call_arguments.delta", b)
		}
		require.Equal(t, 11*EstimateTokensForTextFast(`{"k":"value1234"}`), m.Tokens())

		m.Reset()
		require.Zero(t, m.Tokens())
	})

	t.Run("escaped JSON keys fall back cleanly to gjson", func(t *testing.T) {
		var m ResponsesOutputMeter
		m.ObserveEvent("", []byte(`{"\u0074ype":"response.output_text.delta","\u0064elta":"escaped key text"}`))
		require.Equal(t, EstimateTokensForTextFast("escaped key text"), m.Tokens())
	})
}

func TestObserveAnthropicSSEPayload_EdgeCases(t *testing.T) {
	t.Parallel()

	// signature_delta must stay 0
	sig := ObserveAnthropicSSEPayload([]byte(`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"abcdef1234567890"}}`))
	require.Equal(t, AnthropicOutputNone, sig.Kind)

	// redacted_thinking
	red := ObserveAnthropicSSEPayload([]byte(`{"type":"content_block_start","index":0,"content_block":{"type":"redacted_thinking","data":"` + strings.Repeat("X", 640) + `"}}`))
	require.Equal(t, AnthropicOutputEncrypted, red.Kind)
	require.Equal(t, 40, red.EncryptedTokens())

	// compaction + compaction_delta + mcp_tool_use
	comp := ObserveAnthropicSSEPayload([]byte(`{"type":"content_block_start","index":0,"content_block":{"type":"compaction","content":"summary text"}}`))
	require.Equal(t, AnthropicOutputText, comp.Kind)
	compDelta := ObserveAnthropicSSEPayload([]byte(`{"type":"content_block_delta","index":0,"delta":{"type":"compaction_delta","content":"more summary"}}`))
	require.Equal(t, AnthropicOutputText, compDelta.Kind)
	mcp := ObserveAnthropicSSEPayload([]byte(`{"type":"content_block_start","index":1,"content_block":{"type":"mcp_tool_use","name":"search_docs"}}`))
	require.Equal(t, AnthropicOutputTool, mcp.Kind)

	// message_delta output_tokens=0 / null / non-positive / non-numeric must NOT count as final output;
	// positive numbers and positive quoted integers DO count (matching passthrough usage parser).
	require.False(t, AnthropicSSEPayloadHasFinalOutput([]byte(`{"type":"message_delta","usage":{"output_tokens":0}}`)))
	require.False(t, AnthropicSSEPayloadHasFinalOutput([]byte(`{"type":"message_delta","usage":{"output_tokens":"0"}}`)))
	require.False(t, AnthropicSSEPayloadHasFinalOutput([]byte(`{"type":"message_delta","usage":{"output_tokens":"-5"}}`)))
	require.False(t, AnthropicSSEPayloadHasFinalOutput([]byte(`{"type":"message_delta","usage":{"output_tokens":"abc"}}`)))
	require.False(t, AnthropicSSEPayloadHasFinalOutput([]byte(`{"type":"message_delta","usage":{"output_tokens":null}}`)))
	require.True(t, AnthropicSSEPayloadHasFinalOutput([]byte(`{"type":"message_delta","usage":{"output_tokens":"12"}}`)))
	require.True(t, AnthropicSSEPayloadHasFinalOutput([]byte(`{"type":"message_delta","usage":{"output_tokens":" 12 "}}`)))
	require.True(t, AnthropicSSEPayloadHasFinalOutput([]byte(`{"type":"message_delta","usage":{"output_tokens":12}}`)))
	require.True(t, AnthropicSSEPayloadHasFinalOutput([]byte(`{"type":"message_delta","usage":{"output_tokens":12.0}}`)))
	require.True(t, AnthropicSSEPayloadHasFinalOutput([]byte(`{"type":"message_delta","usage":{"output_tokens":1e20}}`)))
	require.False(t, AnthropicSSEPayloadHasFinalOutput([]byte(`{"type":"message_delta","usage":{"output_tokens":0.5}}`)))
	// Escaped key & escaped value support (zero gjson)
	require.True(t, AnthropicSSEPayloadHasFinalOutput([]byte(`{"\u0074ype":"message_\u0064elta","usage":{"\u006futput_tokens":7}}`)))
}

func TestSIMDFastPaths_AdversarialParity(t *testing.T) {
	t.Parallel()

	t.Run("Responses fast path rejects decoys and preserves exact semantics", func(t *testing.T) {
		// 1. Nested decoy object before real delta
		var m1 ResponsesOutputMeter
		m1.ObserveEvent("response.output_text.delta", []byte(`{"type":"response.output_text.delta","meta":{"x":1,"delta":"FAKE_SHOULD_NOT_COUNT"},"delta":"REAL_TEXT"}`))
		require.Equal(t, EstimateTokensForTextFast("REAL_TEXT"), m1.Tokens())

		// 2. Mismatched JSON type overrides SSE eventType in BOTH directions
		var m2 ResponsesOutputMeter
		m2.ObserveEvent("response.output_text.delta", []byte(`{"type":"response.completed","delta":"IGNORE_ME"}`))
		require.Zero(t, m2.Tokens())

		var m2rev ResponsesOutputMeter
		m2rev.ObserveEvent("response.completed", []byte(`{"type":"response.output_text.delta","delta":"MUST_COUNT"}`))
		require.Equal(t, EstimateTokensForTextFast("MUST_COUNT"), m2rev.Tokens())
		require.Equal(t, len("MUST_COUNT"), ResponsesSSEDataOutputBytesFast("response.completed", []byte(`{"type":"response.output_text.delta","delta":"MUST_COUNT"}`)))

		// 3. Duplicate "type" key after delta overrides earlier type in cursor scan
		var m3 ResponsesOutputMeter
		m3.ObserveEvent("response.output_text.delta", []byte(`{"type":"response.output_text.delta","delta":"IGNORE_ME","type":"response.completed"}`))
		require.Zero(t, m3.Tokens())

		// 4. Value ending with comma before real delta
		var m4 ResponsesOutputMeter
		m4.ObserveEvent("response.output_text.delta", []byte(`{"type":"response.output_text.delta","item_id":"foo,","delta":"AFTER_COMMA"}`))
		require.Equal(t, EstimateTokensForTextFast("AFTER_COMMA"), m4.Tokens())

		// 5. Escaped quotes & unicode inside value still stay exact
		var m5 ResponsesOutputMeter
		m5.ObserveEvent("response.output_text.delta", []byte(`{"type":"response.output_text.delta","delta":"say \"hi\" \u4e2d\u6587\n"}`))
		require.Equal(t, EstimateTokensForTextFast("say \"hi\" 中文\n"), m5.Tokens())
	})

	t.Run("Chat Completions fast path rejects nested decoys and handles multi-choice", func(t *testing.T) {
		// 1. Decoy nested delta with no real choice delta -> 0
		var m1 ChatCompletionsOutputMeter
		n1 := m1.ObservePayloadBytes([]byte(`{"id":"c1","choices":[{"index":0,"meta":{"a":1,"delta":{"content":"FAKE_CONTENT"}}}]}`))
		require.Zero(t, n1)
		require.Zero(t, m1.Tokens())

		// 2. Decoy nested delta + real delta -> only real delta counted
		var m2 ChatCompletionsOutputMeter
		n2 := m2.ObservePayloadBytes([]byte(`{"id":"c1","choices":[{"index":0,"meta":{"a":1,"delta":{"content":"FAKE"}},"delta":{"content":"REAL_CONTENT"}}]}`))
		require.Equal(t, len("REAL_CONTENT"), n2)
		require.Equal(t, EstimateTokensForTextFast("REAL_CONTENT"), m2.Tokens())

		// 3. Multi-choice -> both choices counted
		var m3 ChatCompletionsOutputMeter
		n3 := m3.ObservePayloadBytes([]byte(`{"id":"c1","choices":[{"index":0,"delta":{"content":"AAAA"}},{"index":1,"delta":{"content":"BBBB"}}]}`))
		require.Equal(t, 8, n3)
		require.Equal(t, EstimateTokensForTextFast("AAAABBBB"), m3.Tokens())

		// 4. Extra fields inside delta (role + content + reasoning_content)
		var m4 ChatCompletionsOutputMeter
		m4.ObservePayloadBytes([]byte(`{"id":"c1","choices":[{"index":0,"delta":{"role":"assistant","content":"hello world","reasoning_content":"deep thought"}}]}`))
		require.Equal(t, EstimateTokensForTextFast("hello world")+EstimateTokensForTextFast("deep thought"), m4.Tokens())

		// 5. String containing escaped "choices":[{ before real choices
		var m5 ChatCompletionsOutputMeter
		m5.ObservePayloadBytes([]byte(`{"id":"x\"choices\":[{\"index\":0","choices":[{"index":0,"delta":{"content":"REAL_AFTER_ESC"}}]}`))
		require.Equal(t, EstimateTokensForTextFast("REAL_AFTER_ESC"), m5.Tokens())
	})

	t.Run("Gemini fast path respects unwrapResponse, rejects decoys, and handles multi-part", func(t *testing.T) {
		// 1. unwrapResponse=false MUST ignore {"response":{"candidates":[...]}}
		var um1 TextTokenMeter
		enc1 := 0
		b1 := ObserveGeminiChunk(&um1, &enc1, []byte(`{"response":{"candidates":[{"content":{"parts":[{"text":"SHOULD_IGNORE"}]}}]}}`), false, "dummy")
		require.Zero(t, b1)
		require.Zero(t, um1.Tokens())

		// 2. unwrapResponse=true unwraps {"response":{"candidates":[...]}}
		var um2 TextTokenMeter
		enc2 := 0
		b2 := ObserveGeminiChunk(&um2, &enc2, []byte(`{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"UNWRAPPED_OK"}]}}]}}`), true, "dummy")
		require.Equal(t, len("UNWRAPPED_OK"), b2)
		require.Equal(t, EstimateTokensForTextFast("UNWRAPPED_OK"), um2.Tokens())

		// 3. Non-candidate nested decoy object MUST be ignored
		var um3 TextTokenMeter
		enc3 := 0
		b3 := ObserveGeminiChunk(&um3, &enc3, []byte(`{"groundingMetadata":{"candidates":[{"content":{"parts":[{"text":"DECOY"}]}}]}}`), true, "dummy")
		require.Zero(t, b3)
		require.Zero(t, um3.Tokens())

		// 4. Multi-part (text + functionCall + thought boolean flag)
		var um4 TextTokenMeter
		enc4 := 0
		b4 := ObserveGeminiChunk(&um4, &enc4, []byte(`{"candidates":[{"content":{"parts":[{"text":"thinking","thought":true},{"functionCall":{"name":"get_weather","args":{"city":"Tokyo"}}}]}}]}`), false, "dummy")
		require.Greater(t, b4, 20)
		require.Greater(t, um4.Tokens(), 5)

		// 5. ThoughtSignature-only part (non-dummy vs dummy)
		var um5 TextTokenMeter
		enc5 := 0
		sig := strings.Repeat("S", 320)
		b5 := ObserveGeminiChunk(&um5, &enc5, []byte(`{"candidates":[{"content":{"parts":[{"thoughtSignature":"`+sig+`"}]}}]}`), false, "dummy_sig")
		require.Greater(t, b5, 0)
		require.Equal(t, 20, enc5)

		var um6 TextTokenMeter
		enc6 := 0
		b6 := ObserveGeminiChunk(&um6, &enc6, []byte(`{"candidates":[{"content":{"parts":[{"thoughtSignature":"dummy_sig"}]}}]}`), false, "dummy_sig")
		require.Zero(t, b6)
		require.Zero(t, enc6)

		// 6. GeminiChunkHasFinishReason with escaped key & empty/whitespace finishReason
		require.False(t, GeminiChunkHasFinishReason([]byte(`{"candidates":[{"finishReason":"   "}]}`), false))
		require.True(t, GeminiChunkHasFinishReason([]byte(`{"candidates":[{"\u0066inishReason":"STOP"}]}`), false))
		require.False(t, GeminiChunkHasFinishReason([]byte(`{"response":{"candidates":[{"finishReason":"STOP"}]}}`), false))
		require.True(t, GeminiChunkHasFinishReason([]byte(`{"response":{"candidates":[{"finishReason":"STOP"}]}}`), true))
	})

	t.Run("Anthropic fast path handles trailing fields, decoys, and reordered keys", func(t *testing.T) {
		// 1. Canonical fast path
		obs1 := ObserveAnthropicSSEPayload([]byte(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"fast path"}}`))
		require.Equal(t, AnthropicOutputText, obs1.Kind)
		require.Equal(t, `"fast path"`, string(obs1.RawJSONString))

		// 2. Trailing extra field falls back cleanly to cursor
		obs2 := ObserveAnthropicSSEPayload([]byte(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"with extra"},"extra":1}`))
		require.Equal(t, AnthropicOutputText, obs2.Kind)
		require.Equal(t, `"with extra"`, string(obs2.RawJSONString))

		// 3. Nested decoy delta in prefix falls back cleanly to cursor
		obs3 := ObserveAnthropicSSEPayload([]byte(`{"type":"content_block_delta","meta":{"x":1,"delta":{"type":"text_delta","text":"FAKE"}},"delta":{"type":"text_delta","text":"REAL"}}`))
		require.Equal(t, AnthropicOutputText, obs3.Kind)
		require.Equal(t, `"REAL"`, string(obs3.RawJSONString))

		// 4. Reordered keys (delta before type)
		obs4 := ObserveAnthropicSSEPayload([]byte(`{"delta":{"text":"reordered","type":"text_delta"},"index":0,"type":"content_block_delta"}`))
		require.Equal(t, AnthropicOutputText, obs4.Kind)
		require.Equal(t, `"reordered"`, string(obs4.RawJSONString))
	})

	t.Run("Verifier red-team regressions: choices-before-type, event:message, multi-part rollback, escaped sig", func(t *testing.T) {
		// Bug #1: choices preceding "type":"response.*" must NOT leak mutated chat meters (both fast-path and cursor shapes)
		var m1 ResponsesOutputMeter
		m1.ObserveEvent("", []byte(`{"id":"x","choices":[{"index":0,"delta":{"content":"FAKE_FAST"}}],"type":"response.completed"}`))
		m1.ObserveEvent("", []byte(`{"choices":[{"index":0,"delta":{"content":"FAKE_CURSOR","reasoning_content":"FAKE_R"}}],"type":"response.completed"}`))
		require.Zero(t, m1.Tokens())

		// Bug #2: ResponsesSSEDataOutputBytesFast must handle RFC-standard event:"message" and reject mismatched JSON type
		require.Equal(t, len("hello world"), ResponsesSSEDataOutputBytesFast("message", []byte(`{"type":"response.output_text.delta","delta":"hello world"}`)))
		require.Zero(t, ResponsesSSEDataOutputBytesFast("response.output_text.delta", []byte(`{"type":"response.completed","delta":"MUST_IGNORE"}`)))
		require.Zero(t, ResponsesSSEDataOutputBytesFast("", []byte(`{"id":"x","choices":[{"index":0,"delta":{"content":"FAKE"}}],"type":"response.completed"}`)))
		require.Zero(t, ResponsesSSEDataOutputBytesFast("message", []byte(`{"choices":[{"index":0,"delta":{"content":"FAKE"}}],"type":"response.completed"}`)))

		// Bug #3: Multi-part reasoning/message with escaped key on element 1 must count exact sum (no double-count),
		// and genuinely malformed element 1 must roll back element 0 cleanly.
		var m3 ResponsesOutputMeter
		m3.ObserveEvent("response.output_item.done", []byte(`{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","summary":[{"text":"part one "},{"\u0074ext":"part two"}]}}`))
		require.Equal(t, EstimateTokensForTextFast("part one part two"), m3.Tokens())

		var m3b ResponsesOutputMeter
		m3b.ObserveEvent("response.output_item.done", []byte(`{"type":"response.output_item.done","output_index":0,"item":{"type":"message","content":[{"text":"first ok"},{"\u0074ext":"second ok"}]}}`))
		require.Equal(t, EstimateTokensForTextFast("first oksecond ok"), m3b.Tokens())

		var m3bad ResponsesOutputMeter
		// Balanced item with invalid escape in part 1's key: outer skipVal succeeds so
		// observeOutputItem actually executes and must roll back part 0 cleanly.
		m3bad.ObserveEvent("response.output_item.done", []byte(`{"type":"response.output_item.done","output_index":0,"item":{"type":"message","content":[{"text":"should rollback"},{"\q":"second"}]}}`))
		require.Zero(t, m3bad.Tokens())

		// Multi-part .done / content_part.done / content_part.added must combine counts before rounding once.
		var mLeaf ResponsesOutputMeter
		mLeaf.ObserveEvent("response.output_text.done", []byte(`{"type":"response.output_text.done","output_index":0,"content_index":0,"text":"A"}`))
		mLeaf.ObserveEvent("response.output_text.done", []byte(`{"type":"response.output_text.done","output_index":0,"content_index":1,"text":"B"}`))
		require.Equal(t, 1, mLeaf.Tokens())

		var mPart ResponsesOutputMeter
		mPart.ObserveEvent("response.content_part.done", []byte(`{"type":"response.content_part.done","output_index":0,"content_index":0,"part":{"type":"output_text","text":"A"}}`))
		mPart.ObserveEvent("response.content_part.done", []byte(`{"type":"response.content_part.done","output_index":0,"content_index":1,"part":{"type":"output_text","text":"B"}}`))
		require.Equal(t, 1, mPart.Tokens())

		var mAdded ResponsesOutputMeter
		mAdded.ObserveEvent("response.content_part.added", []byte(`{"type":"response.content_part.added","output_index":0,"content_index":0,"part":{"type":"output_text","text":"A"}}`))
		mAdded.ObserveEvent("response.content_part.added", []byte(`{"type":"response.content_part.added","output_index":0,"content_index":1,"part":{"type":"output_text","text":"B"}}`))
		require.Equal(t, 1, mAdded.Tokens())

		// Escaped quoted output_tokens must decode zero-alloc and set SawFinalOutput.
		require.True(t, AnthropicSSEPayloadHasFinalOutput([]byte(`{"type":"message_delta","usage":{"output_tokens":"\u0031\u0030"}}`)))
		require.True(t, AnthropicSSEPayloadHasFinalOutput([]byte(`{"type":"message_delta","usage":{"output_tokens":" \u0031\u0030 "}}`)))
		require.False(t, AnthropicSSEPayloadHasFinalOutput([]byte(`{"type":"message_delta","usage":{"output_tokens":"\u0030"}}`)))
		require.False(t, AnthropicSSEPayloadHasFinalOutput([]byte(`{"type":"message_delta","usage":{"output_tokens":"\u002d5"}}`)))
		require.False(t, AnthropicSSEPayloadHasFinalOutput([]byte(`{"type":"message_delta","usage":{"output_tokens":"\q"}}`)))

		// Bug #5: Escaped dummy thoughtSignature stays 0 while escaped real thoughtSignature is metered
		var gm1 TextTokenMeter
		genc1 := 0
		require.Zero(t, ObserveGeminiChunk(&gm1, &genc1, []byte(`{"candidates":[{"content":{"parts":[{"thoughtSignature":"\u0064ummy_sig"}]}}]}`), false, "dummy_sig"))
		require.Zero(t, genc1)

		var gm2 TextTokenMeter
		genc2 := 0
		require.Greater(t, ObserveGeminiChunk(&gm2, &genc2, []byte(`{"candidates":[{"content":{"parts":[{"thoughtSignature":"\u0053`+strings.Repeat("S", 159)+`"}]}}]}`), false, "dummy_sig"), 0)
		require.Equal(t, 10, genc2)
	})

	t.Run("Audit hardening: overflowItems cap, spaced output_index colon fallback, negative quotePos guard", func(t *testing.T) {
		// #908 M8: ResponsesOutputMeter.overflowItems must stay bounded at 64 exact slots
		// while preserving exact distinct-item totals across delta, done-only, full lifecycle,
		// tool calls, and mixed kinds beyond the cap.
		var mCap ResponsesOutputMeter
		for i := 0; i < 120; i++ {
			payload := []byte(fmt.Sprintf(`{"type":"response.output_text.delta","output_index":%d,"delta":"abcd"}`, i))
			mCap.ObserveEvent("response.output_text.delta", payload)
		}
		require.LessOrEqual(t, len(mCap.overflowItems), maxResponsesOverflowItems)
		require.Equal(t, 120, mCap.Tokens())

		// 120 distinct response.output_item.done messages ("abcd" = 1 token each) must return 120 tokens, not 73.
		var mDoneOnly ResponsesOutputMeter
		for i := 0; i < 120; i++ {
			payload := []byte(fmt.Sprintf(`{"type":"response.output_item.done","output_index":%d,"item":{"type":"message","content":[{"type":"output_text","text":"abcd"}]}}`, i))
			mDoneOnly.ObserveEvent("response.output_item.done", payload)
		}
		require.LessOrEqual(t, len(mDoneOnly.overflowItems), maxResponsesOverflowItems)
		require.Equal(t, 120, mDoneOnly.Tokens())

		// 120 distinct items delivering full lifecycle (delta + leaf done + part done + item done) must NOT double-count.
		var mFull ResponsesOutputMeter
		for i := 0; i < 120; i++ {
			mFull.ObserveEvent("response.output_text.delta", []byte(fmt.Sprintf(`{"type":"response.output_text.delta","output_index":%d,"delta":"ab"}`, i)))
			mFull.ObserveEvent("response.output_text.delta", []byte(fmt.Sprintf(`{"type":"response.output_text.delta","output_index":%d,"delta":"cd"}`, i)))
			mFull.ObserveEvent("response.output_text.done", []byte(fmt.Sprintf(`{"type":"response.output_text.done","output_index":%d,"text":"abcd"}`, i)))
			mFull.ObserveEvent("response.content_part.done", []byte(fmt.Sprintf(`{"type":"response.content_part.done","output_index":%d,"part":{"type":"output_text","text":"abcd"}}`, i)))
			mFull.ObserveEvent("response.output_item.done", []byte(fmt.Sprintf(`{"type":"response.output_item.done","output_index":%d,"item":{"type":"message","content":[{"type":"output_text","text":"abcd"}]}}`, i)))
		}
		require.LessOrEqual(t, len(mFull.overflowItems), maxResponsesOverflowItems)
		require.Equal(t, 120, mFull.Tokens())

		// 120 distinct function_call items (added + args.delta + args.done + item.done) preserve exact totals without double-counting name or args.
		var mTools ResponsesOutputMeter
		for i := 0; i < 120; i++ {
			mTools.ObserveEvent("response.output_item.added", []byte(fmt.Sprintf(`{"type":"response.output_item.added","output_index":%d,"item":{"type":"function_call","name":"toolcall","arguments":""}}`, i)))
			mTools.ObserveEvent("response.function_call_arguments.delta", []byte(fmt.Sprintf(`{"type":"response.function_call_arguments.delta","output_index":%d,"delta":"{\"k\":12}"}`, i)))
			mTools.ObserveEvent("response.function_call_arguments.done", []byte(fmt.Sprintf(`{"type":"response.function_call_arguments.done","output_index":%d,"name":"toolcall","arguments":"{\"k\":12}"}`, i)))
			mTools.ObserveEvent("response.output_item.done", []byte(fmt.Sprintf(`{"type":"response.output_item.done","output_index":%d,"item":{"type":"function_call","name":"toolcall","arguments":"{\"k\":12}"}}`, i)))
		}
		require.LessOrEqual(t, len(mTools.overflowItems), maxResponsesOverflowItems)
		require.Equal(t, 120*(EstimateTokensForTextFast("toolcall")+EstimateTokensForTextFast(`{"k":12}`)), mTools.Tokens())

		// Mixed kinds past the exact-slot cap (reasoning encrypted + message text) must sum independently.
		var mMixed ResponsesOutputMeter
		enc := strings.Repeat("E", 320) // 20 tokens
		for i := 0; i < 80; i++ {
			mMixed.ObserveEvent("response.output_item.done", []byte(fmt.Sprintf(`{"type":"response.output_item.done","output_index":%d,"item":{"type":"message","content":[{"type":"output_text","text":"abcd"}]}}`, i)))
		}
		for i := 80; i < 90; i++ {
			mMixed.ObserveEvent("response.output_item.done", []byte(fmt.Sprintf(`{"type":"response.output_item.done","output_index":%d,"item":{"type":"reasoning","summary":[{"type":"summary_text","text":"ok"}],"encrypted_content":"%s"}}`, i, enc)))
		}
		require.Equal(t, 80+10*EstimateEncryptedBlobTokens(len(enc)), mMixed.Tokens())

		// Negative output_index must remain an exact slot (not misclassified as overflow).
		var mNeg ResponsesOutputMeter
		mNeg.ObserveEvent("response.output_item.done", []byte(`{"type":"response.output_item.done","output_index":-1,"item":{"type":"message","content":[{"type":"output_text","text":"abcd"}]}}`))
		mNeg.ObserveEvent("response.output_item.done", []byte(`{"type":"response.output_item.done","output_index":-1,"item":{"type":"message","content":[{"type":"output_text","text":"abcd"}]}}`))
		require.Equal(t, 1, mNeg.Tokens())

		// #908 M9: "output_index" : 2 (space before colon) in head or tail must fall back to jsonCursor.
		var mSpace ResponsesOutputMeter
		mSpace.ObserveEvent("response.output_text.delta", []byte(`{"type":"response.output_text.delta","output_index" : 2,"delta":"hello world"}`))
		mSpace.ObserveEvent("response.output_text.delta", []byte(`{"type":"response.output_text.delta","delta":"second item","output_index" : 5}`))
		mSpace.ObserveEvent("response.output_text.done", []byte(`{"type":"response.output_text.done","output_index":2,"text":"hello world"}`))
		require.Equal(t, EstimateTokensForTextFast("hello world")+EstimateTokensForTextFast("second item"), mSpace.Tokens())

		// #908 L3: negative quotePos must not panic in AddJSONStringFrom / JSONStringDecodedLenFrom.
		var tm TextTokenMeter
		end, dec, ok := tm.AddJSONStringFrom([]byte(`"abc"`), -1)
		require.False(t, ok)
		require.Equal(t, -1, end)
		require.Zero(t, dec)

		var ttm TrimmedTextTokenMeter
		end, dec, ok = ttm.AddJSONStringFrom([]byte(`"abc"`), -5)
		require.False(t, ok)
		require.Equal(t, -5, end)
		require.Zero(t, dec)

		end, dec, ok = JSONStringDecodedLenFrom([]byte(`"abc"`), -1)
		require.False(t, ok)
		require.Equal(t, -1, end)
		require.Zero(t, dec)
	})
}
