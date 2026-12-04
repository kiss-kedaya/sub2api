//go:build unit

package apicompat

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResToAnthFuncArgsDelta_ReadToolNestedBracesAndEscapes(t *testing.T) {
	args := `{"file_path":"/tmp/{braces}\"\\}/test.go","meta":{"nested":[1,2,{"k":"}"}]},"pages":""}`
	state := NewResponsesEventToAnthropicState()
	state.MessageStartSent = true
	state.ContentBlockOpen = true
	state.CurrentBlockType = "tool_use"
	state.CurrentToolName = "Read"
	state.OutputIndexToBlockIdx = map[int]int{0: 0}

	var emitted []AnthropicStreamEvent
	for i := 0; i < len(args); i += 5 {
		chunk := args[i:min(i+5, len(args))]
		evts := ResponsesEventToAnthropicEvents(&ResponsesStreamEvent{
			Type:        "response.function_call_arguments.delta",
			OutputIndex: 0,
			Delta:       chunk,
		}, state)
		if i+5 < len(args) {
			assert.Empty(t, evts, "must not emit before top-level JSON closes at offset %d", i)
		}
		emitted = append(emitted, evts...)
	}

	require.Len(t, emitted, 1)
	assert.Equal(t, "content_block_delta", emitted[0].Type)
	assert.JSONEq(t, `{"file_path":"/tmp/{braces}\"\\}/test.go","meta":{"nested":[1,2,{"k":"}"}]}}`, emitted[0].Delta.PartialJSON)
	assert.Equal(t, args, state.CurrentToolArgs)
	assert.True(t, state.CurrentToolHadDelta)
}

func TestApplyAutomaticCacheControlFastMatchesFallback(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{
			name: "plain_no_cache_control",
			body: `{"model":"claude-sonnet-4","system":"sys","messages":[{"role":"user","content":"hello"}]}`,
		},
		{
			name: "top_ephemeral_messages_array_with_thinking_tail",
			body: `{"model":"claude-sonnet-4","cache_control":{"type":"ephemeral","ttl":"1h"},"system":[{"type":"text","text":"sys"}],"messages":[{"role":"user","content":[{"type":"text","text":"first"}]},{"role":"assistant","content":[{"type":"thinking","thinking":"hmm"}]}]}`,
		},
		{
			name: "top_ephemeral_message_string_with_escapes",
			body: `{"cache_control":{"type":"ephemeral"},"messages":[{"role":"user","content":"line1\n\"quoted\"\\end"}]}`,
		},
		{
			name: "top_ephemeral_empty_object_block",
			body: `{"cache_control":{"type":"ephemeral"},"tools":[{}]}`,
		},
		{
			name: "top_ephemeral_explicit_block_marker_in_messages_wins",
			body: `{"cache_control":{"type":"ephemeral"},"messages":[{"role":"user","content":[{"type":"text","text":"a","cache_control":{"type":"ephemeral"}}]},{"role":"user","content":"b"}]}`,
		},
		{
			name: "top_ephemeral_text_mentions_cache_control_not_a_key",
			body: `{"cache_control":{"type":"ephemeral"},"messages":[{"role":"user","content":[{"type":"text","text":"mentions cache_control inside string"}]}]}`,
		},
		{
			name: "unicode_escaped_top_key_falls_back_cleanly",
			body: `{"\u0063ache_control":{"type":"ephemeral"},"messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name: "unicode_escaped_block_marker_falls_back_cleanly",
			body: `{"cache_control":{"type":"ephemeral"},"system":[{"type":"text","text":"s","\u0063ache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name: "system_string_only",
			body: `{"cache_control":{"type":"ephemeral"},"system":"hello world"}`,
		},
		{
			name: "tools_only_multiple",
			body: `{"cache_control":{"type":"ephemeral"},"tools":[{"name":"a"},{"name":"b","description":"desc"}]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ApplyAutomaticCacheControl([]byte(tc.body))
			want := applyAutomaticCacheControlFallback([]byte(tc.body))
			require.True(t, json.Valid(got), "output must be valid JSON: %s", string(got))
			require.JSONEq(t, string(want), string(got))
			// Idempotency check.
			require.Equal(t, string(got), string(ApplyAutomaticCacheControl(got)))
		})
	}
}

func buildLargeAnthropicBody(numMessages int, topCC string, blockCC bool) []byte {
	var b strings.Builder
	b.Grow(220 * 1024)
	_, _ = b.WriteString(`{"model":"claude-sonnet-4","max_tokens":4096,`)
	if topCC != "" {
		_, _ = b.WriteString(`"cache_control":`)
		_, _ = b.WriteString(topCC)
		_ = b.WriteByte(',')
	}
	_, _ = b.WriteString(`"system":[{"type":"text","text":"`)
	_, _ = b.WriteString(strings.Repeat("system prompt instructions ", 200))
	if blockCC {
		_, _ = b.WriteString(`","cache_control":{"type":"ephemeral"}}],"messages":[`)
	} else {
		_, _ = b.WriteString(`"}],"messages":[`)
	}
	chunk := strings.Repeat("conversation payload text ", 150)
	for i := 0; i < numMessages; i++ {
		if i > 0 {
			_ = b.WriteByte(',')
		}
		_, _ = b.WriteString(`{"role":"user","content":[{"type":"text","text":"`)
		_, _ = b.WriteString(chunk)
		_, _ = b.WriteString(`"}]}`)
	}
	_, _ = b.WriteString(`]}`)
	return []byte(b.String())
}

func BenchmarkCustomToolInputStreamAppend(b *testing.B) {
	args := `{"input":"` + strings.Repeat("abcdefghijklmnop", 4096) + `"}`
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var s customToolInputStream
		for end := 16; end <= len(args); end += 16 {
			_, _ = s.append(args[:end])
		}
		if len(args)%16 != 0 {
			_, _ = s.append(args)
		}
	}
}

func BenchmarkResToAnthReadToolArgsStreaming(b *testing.B) {
	args := `{"file_path":"/tmp/` + strings.Repeat("segment/", 1024) + `file.go","pages":""}`
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		state := NewResponsesEventToAnthropicState()
		state.MessageStartSent = true
		state.ContentBlockOpen = true
		state.CurrentBlockType = "tool_use"
		state.CurrentToolName = "Read"
		state.OutputIndexToBlockIdx[0] = 0
		for start := 0; start < len(args); start += 16 {
			_ = ResponsesEventToAnthropicEvents(&ResponsesStreamEvent{
				Type:        "response.function_call_arguments.delta",
				OutputIndex: 0,
				Delta:       args[start:min(start+16, len(args))],
			}, state)
		}
	}
}

func BenchmarkApplyAutomaticCacheControl_200KB(b *testing.B) {
	noCC := buildLargeAnthropicBody(50, "", false)
	blockOnly := buildLargeAnthropicBody(50, "", true)
	topInject := buildLargeAnthropicBody(50, `{"type":"ephemeral"}`, false)
	topExplicit := buildLargeAnthropicBody(50, `{"type":"ephemeral"}`, true)

	b.Run("no_cache_control", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(noCC)))
		for i := 0; i < b.N; i++ {
			_ = ApplyAutomaticCacheControl(noCC)
		}
	})
	b.Run("block_only_no_top", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(blockOnly)))
		for i := 0; i < b.N; i++ {
			_ = ApplyAutomaticCacheControl(blockOnly)
		}
	})
	b.Run("top_ephemeral_inject", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(topInject)))
		for i := 0; i < b.N; i++ {
			_ = ApplyAutomaticCacheControl(topInject)
		}
	})
	b.Run("top_ephemeral_inject_fallback", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(topInject)))
		for i := 0; i < b.N; i++ {
			_ = applyAutomaticCacheControlFallback(topInject)
		}
	})
	b.Run("top_ephemeral_explicit_wins", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(topExplicit)))
		for i := 0; i < b.N; i++ {
			_ = ApplyAutomaticCacheControl(topExplicit)
		}
	})
}
