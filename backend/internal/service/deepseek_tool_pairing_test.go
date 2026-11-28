//go:build unit

package service

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestDropOrphanDeepSeekToolMessages(t *testing.T) {
	body := []byte(`{"model":"deepseek-v4-pro","messages":[
		{"role":"user","content":"weather"},
		{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"f","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"call_1","content":"ok"},
		{"role":"assistant","content":"done"},
		{"role":"tool","tool_call_id":"call_orphan","content":"stale"},
		{"role":"tool","content":"no id"}
	]}`)
	out := dropOrphanDeepSeekToolMessages(body)
	msgs := gjson.GetBytes(out, "messages").Array()
	require.Len(t, msgs, 4)
	require.Equal(t, "call_1", msgs[2].Get("tool_call_id").String())

	clean := []byte(`{"messages":[{"role":"user","content":"q"},{"role":"assistant","tool_calls":[{"id":"c1"}]},{"role":"tool","tool_call_id":"c1","content":"r"}]}`)
	require.Equal(t, string(clean), string(dropOrphanDeepSeekToolMessages(clean)))
}

func TestNormalizeDeepSeekChatMessagesCore_ComprehensiveParity(t *testing.T) {
	cases := []struct {
		name              string
		body              string
		expectNoopNoDrop  bool
		expectNoopDrop    bool
		expectRawContains string
	}{
		{
			name:              "realistic non-canonical multi-turn with html chars and extra fields",
			body:              `{"model": "deepseek-chat", "messages": [{"role": "system", "content": "Use <tool> && rules"}, {"role": "user", "content": "a < b", "cache_control": {"type": "ephemeral"}}, {"role": "assistant", "reasoning_content": "step 1 < 2", "content": "", "tool_calls": [{"index": 0, "id": "call_1", "type": "function", "function": {"name": "bash", "arguments": "{\"cmd\":\"ls && pwd\"}"}}, {"index": 1, "id": "call_2", "type": "function", "function": {"name": "read", "arguments": "{\"p\":\"a/b\"}"}}]}, {"role": "tool", "tool_call_id": "call_1", "content": "out <1>"}, {"role": "tool", "tool_call_id": "call_2", "content": "out <2>"}]}`,
			expectNoopNoDrop:  true,
			expectNoopDrop:    true,
			expectRawContains: `"cache_control"`,
		},
		{
			name:              "intervening message between assistant and parallel tool replies",
			body:              `{"model":"deepseek-chat","messages":[{"role":"user","content":"go"},{"role":"assistant","reasoning_content":"thinking <ok>","tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}},{"id":"c2","type":"function","function":{"name":"g","arguments":"{}"}}]},{"role":"system","content":"notice"},{"role":"tool","tool_call_id":"c2","content":"r2"},{"role":"tool","tool_call_id":"c1","content":"r1"}]}`,
			expectRawContains: `thinking <ok>`,
		},
		{
			name:              "partial unanswered tool_calls preserves kept calls and reasoning_content",
			body:              `{"model":"deepseek-chat","messages":[{"role":"user","content":"go"},{"role":"assistant","reasoning_content":"keep <me>","extra_field":42,"tool_calls":[{"id":"c_missing","type":"function","function":{"name":"drop","arguments":"{}"}},{"index":1,"id":"c_kept","type":"function","function":{"name":"keep","arguments":"{\"a\":\"x & y\"}"}},{"id":"c_kept","type":"function","function":{"name":"dup","arguments":"{}"}},{"id":"","type":"function","function":{"name":"empty","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c_kept","content":"done"}]}`,
			expectRawContains: `"extra_field":42`,
		},
		{
			name:              "all unanswered tool_calls with non-blank whitespace content strips only tool_calls",
			body:              `{"model":"deepseek-chat","messages":[{"role":"assistant","reasoning_content":"r","tool_calls":[{"id":"u1","type":"function","function":{"name":"f","arguments":"{}"}}],"content":"  "}]}`,
			expectRawContains: `"reasoning_content":"r"`,
		},
		{
			name: "all unanswered tool_calls with array text content keeps assistant without tool_calls",
			body: `{"model":"deepseek-chat","messages":[{"role":"assistant","content":[{"type":"text","text":"working"}],"tool_calls":[{"id":"u1","type":"function","function":{"name":"f","arguments":"{}"}}]}]}`,
		},
		{
			name: "all unanswered tool_calls with blank or image-only content drops assistant",
			body: `{"model":"deepseek-chat","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"","tool_calls":[{"id":"u1","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"assistant","content":[{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}],"tool_calls":[{"id":"u2","type":"function","function":{"name":"f","arguments":"{}"}}]}]}`,
		},
		{
			name: "early tool reply before assistant differs between dropOrphans modes",
			body: `{"model":"deepseek-chat","messages":[{"role":"tool","tool_call_id":"c1","content":"early"},{"role":"assistant","content":"call","tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]}]}`,
		},
		{
			name:             "bare tool message without tool_call_id differs between dropOrphans modes",
			body:             `{"model":"deepseek-chat","messages":[{"role":"user","content":"u"},{"role":"tool","content":"bare"}]}`,
			expectNoopNoDrop: true,
		},
		{
			name: "duplicate tool reply across turns triggers last-wins rewrite",
			body: `{"model":"deepseek-chat","messages":[{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c1","content":"first"},{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c1","content":"second"}]}`,
		},
		{
			name:             "utf8 bom prefix clean no-op",
			body:             "\xef\xbb\xbf" + `{"model":"deepseek-chat","messages":[{"role":"user","content":"hi"},{"role":"assistant","reasoning_content":"r","tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c1","content":"ok"}]}`,
			expectNoopNoDrop: true,
			expectNoopDrop:   true,
		},
		{
			name: "escaped keys fall back cleanly to legacy",
			body: `{"model":"deepseek-chat","messages":[{"r\u006fle":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"user","content":"between"},{"role":"tool","tool_call_id":"c1","content":"ok"}]}`,
		},
		{
			name: "duplicate keys inside message fall back cleanly to legacy",
			body: `{"model":"deepseek-chat","messages":[{"role":"user","role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c1","content":"ok"}]}`,
		},
		{
			name: "null message and null tool_call elements",
			body: `{"model":"deepseek-chat","messages":[null,{"role":"assistant","content":"hi","tool_calls":[null,{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c1","content":"ok"}]}`,
		},
		{
			name:             "corrupt json inside messages returns body untouched",
			body:             `{"model":"deepseek-chat","messages":[{"role":"tool","tool_call_id":"orphan","content":"bad` + "\n" + `raw"}]}`,
			expectNoopNoDrop: true,
			expectNoopDrop:   true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, dropOrphans := range []bool{false, true} {
				mode := "normalize"
				if dropOrphans {
					mode = "normalize_and_drop_orphans"
				}
				t.Run(mode, func(t *testing.T) {
					input := []byte(tc.body)
					orig := append([]byte(nil), input...)

					var want []byte
					if dropOrphans {
						want = normalizeDeepSeekChatMessagesLegacy(input, true)
					} else {
						want = normalizeDeepSeekChatMessagesLegacy(input, false)
					}
					got := normalizeDeepSeekChatMessagesCore(input, dropOrphans)
					require.Equal(t, orig, input, "input must not be mutated")

					expectNoop := tc.expectNoopNoDrop
					if dropOrphans {
						expectNoop = tc.expectNoopDrop
					}
					if expectNoop {
						require.True(t, sameSpanSlice(got, input), "expected zero-copy untouched return")
					}
					if tc.expectRawContains != "" {
						require.Contains(t, string(got), tc.expectRawContains)
					}

					trimmedInput := strings.TrimPrefix(string(input), "\xef\xbb\xbf")
					if !json.Valid([]byte(trimmedInput)) {
						require.Equal(t, string(want), string(got))
						return
					}
					trimmedGot := strings.TrimPrefix(string(got), "\xef\xbb\xbf")
					require.True(t, json.Valid([]byte(trimmedGot)), "output must be valid JSON: %s", string(got))
					var wantMsgs, gotMsgs []apicompat.ChatMessage
					require.NoError(t, json.Unmarshal([]byte(gjson.GetBytes(want, "messages").Raw), &wantMsgs))
					require.NoError(t, json.Unmarshal([]byte(gjson.GetBytes(got, "messages").Raw), &gotMsgs))
					wantEnc, err := json.Marshal(wantMsgs)
					require.NoError(t, err)
					gotEnc, err := json.Marshal(gotMsgs)
					require.NoError(t, err)
					if len(wantMsgs) == 0 && len(gotMsgs) == 0 {
						wantEnc, gotEnc = []byte("[]"), []byte("[]")
					}
					require.JSONEq(t, string(wantEnc), string(gotEnc))
				})
			}
		})
	}
}

func buildRealisticDeepSeekNonCanonicalBody(turns, toolCallsPerTurn, padBytes int, reordered bool) []byte {
	pad := strings.Repeat("code line a < b && c > d; ", max(1, padBytes/26))
	var b strings.Builder
	_, _ = b.WriteString(`{"model": "deepseek-chat", "messages": [`)
	fmt.Fprintf(&b, `{"role": "system", "content": "Follow <rules> && keep output concise. %s"}`, pad[:min(128, len(pad))])
	if reordered {
		_, _ = b.WriteString(`, {"role": "tool", "tool_call_id": "orphan_stale", "content": "dropped"}`)
	}
	for i := 0; i < turns; i++ {
		fmt.Fprintf(&b, `, {"role": "user", "content": "turn %d: inspect x < y && z", "cache_control": {"type": "ephemeral"}}`, i)
		fmt.Fprintf(&b, `, {"role": "assistant", "reasoning_content": "thought %d <internal>", "content": "", "tool_calls": [`, i)
		for tc := 0; tc < toolCallsPerTurn; tc++ {
			if tc > 0 {
				_, _ = b.WriteString(`, `)
			}
			fmt.Fprintf(&b, `{"index": %d, "type": "function", "id": "call_%d_%d", "function": {"name": "run_cmd", "arguments": "{\"cmd\":\"a && b\"}"}}`, tc, i, tc)
		}
		_, _ = b.WriteString(`]}`)
		if reordered {
			fmt.Fprintf(&b, `, {"role": "user", "content": "intervening notice %d"}`, i)
		}
		for tc := 0; tc < toolCallsPerTurn; tc++ {
			fmt.Fprintf(&b, `, {"role": "tool", "tool_call_id": "call_%d_%d", "content": "result %d_%d: %s"}`, i, tc, i, tc, pad)
		}
	}
	_, _ = b.WriteString(`]}`)
	return []byte(b.String())
}

func TestNormalizeDeepSeekChatMessagesCore_ZeroAllocRealisticNonCanonical(t *testing.T) {
	// 8 turns x 2 tool calls = 16 tool calls (33 messages) with HTML chars
	// (<, >, &), tool_call_id before content, pretty whitespace, cache_control,
	// and tool_calls[].index — stays purely on stack buffers (0 allocs even under -race).
	body := buildRealisticDeepSeekNonCanonicalBody(8, 2, 1200, false)
	out := normalizeDeepSeekChatMessagesCore(body, true)
	require.True(t, sameSpanSlice(out, body))

	allocs := testing.AllocsPerRun(50, func() {
		res := normalizeDeepSeekChatMessagesCore(body, true)
		if !sameSpanSlice(res, body) {
			t.Fatal("expected untouched slice")
		}
	})
	require.Equal(t, float64(0), allocs, "realistic non-canonical DeepSeek body must do 0 allocs on no-op")

	// Also verify large 120-message (60 tool calls) body returns original slice untouched.
	large := buildRealisticDeepSeekNonCanonicalBody(30, 2, 1200, false)
	require.True(t, sameSpanSlice(normalizeDeepSeekChatMessagesCore(large, true), large))
}

func TestNormalizeDeepSeekChatMessagesCore_ConcurrentPoolSafety(t *testing.T) {
	clean := buildRealisticDeepSeekNonCanonicalBody(25, 2, 512, false)
	reordered := buildRealisticDeepSeekNonCanonicalBody(25, 2, 512, true)
	wantReordered := normalizeDeepSeekChatMessagesLegacy(reordered, true)

	var wantMsgs []apicompat.ChatMessage
	require.NoError(t, json.Unmarshal([]byte(gjson.GetBytes(wantReordered, "messages").Raw), &wantMsgs))
	wantEnc, err := json.Marshal(wantMsgs)
	require.NoError(t, err)

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				outClean := normalizeDeepSeekChatMessagesCore(clean, true)
				require.True(t, sameSpanSlice(outClean, clean))
				outReord := normalizeDeepSeekChatMessagesCore(reordered, true)
				var gotMsgs []apicompat.ChatMessage
				require.NoError(t, json.Unmarshal([]byte(gjson.GetBytes(outReord, "messages").Raw), &gotMsgs))
				gotEnc, mErr := json.Marshal(gotMsgs)
				require.NoError(t, mErr)
				require.JSONEq(t, string(wantEnc), string(gotEnc))
			}
		}()
	}
	wg.Wait()
}

var benchDSCoreSink []byte

func BenchmarkNormalizeDeepSeekChatMessagesCore(b *testing.B) {
	specs := []struct {
		name      string
		turns     int
		toolCalls int
		padBytes  int
	}{
		{name: "Small_3KB", turns: 3, toolCalls: 1, padBytes: 256},
		{name: "Medium_45KB", turns: 20, toolCalls: 2, padBytes: 1024},
		{name: "Large_250KB", turns: 60, toolCalls: 2, padBytes: 2048},
	}

	for _, sp := range specs {
		clean := buildRealisticDeepSeekNonCanonicalBody(sp.turns, sp.toolCalls, sp.padBytes, false)
		reordered := buildRealisticDeepSeekNonCanonicalBody(sp.turns, sp.toolCalls, sp.padBytes, true)

		// Warm scratch pool for steady-state measurement.
		_ = normalizeDeepSeekChatMessagesCore(clean, true)

		b.Run(sp.name+"/realistic_noop_fast", func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(clean)))
			for range b.N {
				benchDSCoreSink = normalizeDeepSeekChatMessagesCore(clean, true)
			}
		})
		b.Run(sp.name+"/realistic_noop_legacy", func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(clean)))
			for range b.N {
				benchDSCoreSink = normalizeDeepSeekChatMessagesLegacy(clean, true)
			}
		})
		b.Run(sp.name+"/realistic_rewrite_fast", func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(reordered)))
			for range b.N {
				benchDSCoreSink = normalizeDeepSeekChatMessagesCore(reordered, true)
			}
		})
		b.Run(sp.name+"/realistic_rewrite_legacy", func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(reordered)))
			for range b.N {
				benchDSCoreSink = normalizeDeepSeekChatMessagesLegacy(reordered, true)
			}
		})
	}
}
