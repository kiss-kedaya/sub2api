//go:build unit

package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func raceDetectorEnabled() bool {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "-race" && s.Value == "true" {
				return true
			}
		}
	}
	return false
}

func normalizeDeepSeekChatMessagesLegacy(body []byte, dropOrphans bool) []byte {
	if dropOrphans {
		body = dropOrphanDeepSeekToolMessages(body)
	}
	raw := gjson.Get(openAIWSPayloadStringView(body), "messages")
	if !raw.IsArray() {
		return body
	}
	start, end, ok := jsonResultSpan(body, raw)
	if !ok {
		return body
	}
	var messages []apicompat.ChatMessage
	if err := json.Unmarshal(body[start:end], &messages); err != nil {
		return body
	}
	normalized := apicompat.NormalizeChatMessages(messages)
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return body
	}
	if bytes.Equal(encoded, body[start:end]) {
		return body
	}
	out := make([]byte, 0, len(body)-(end-start)+len(encoded))
	out = append(out, body[:start]...)
	out = append(out, encoded...)
	return append(out, body[end:]...)
}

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
			name: "escaped keys fall back cleanly to encoding/json",
			body: `{"model":"deepseek-chat","messages":[{"r\u006fle":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"user","content":"between"},{"role":"tool","tool_call_id":"c1","content":"ok"}]}`,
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

	// Also verify wide single-turn tool_calls (16 inline, 17 pooled) do 0 allocs
	// steady-state after pool warm-up.
	wide16 := buildRealisticDeepSeekNonCanonicalBody(1, 16, 128, false)
	require.True(t, sameSpanSlice(normalizeDeepSeekChatMessagesCore(wide16, true), wide16))
	allocs16 := testing.AllocsPerRun(50, func() {
		res := normalizeDeepSeekChatMessagesCore(wide16, true)
		if !sameSpanSlice(res, wide16) {
			t.Fatal("expected untouched slice for 16-call turn")
		}
	})
	require.Equal(t, float64(0), allocs16, "single 16-call turn must stay inline with 0 allocs")

	wide17 := buildRealisticDeepSeekNonCanonicalBody(1, 17, 128, false)
	require.True(t, sameSpanSlice(normalizeDeepSeekChatMessagesCore(wide17, true), wide17))
	if !raceDetectorEnabled() {
		// Go's -race runtime intentionally drops a fraction of sync.Pool.Put calls;
		// assert strict 0 steady-state allocs in normal builds.
		allocs17 := testing.AllocsPerRun(50, func() {
			res := normalizeDeepSeekChatMessagesCore(wide17, true)
			if !sameSpanSlice(res, wide17) {
				t.Fatal("expected untouched slice for 17-call turn")
			}
		})
		require.Equal(t, float64(0), allocs17, "single 17-call turn must reuse pooled scratch with 0 steady-state allocs")
	}

	// Verify clean conversations ending with a trailing user message or plain
	// assistant message after completed tool replies stay untouched with 0 allocs
	// (even with whitespace between messages, ensuring pendingIdx resets cleanly).
	trailingCases := []struct {
		name string
		body []byte
	}{
		{
			name: "trailing user message after tool reply",
			body: []byte(`{"model": "deepseek-chat", "messages": [{"role": "user", "content": "q1"}, {"role": "assistant", "tool_calls": [{"id": "c1", "type": "function", "function": {"name": "f", "arguments": "{}"}}]}, {"role": "tool", "tool_call_id": "c1", "content": "r1"}, {"role": "user", "content": "follow up"}]}`),
		},
		{
			name: "trailing plain assistant message after tool reply",
			body: []byte(`{"model": "deepseek-chat", "messages": [{"role": "user", "content": "q1"}, {"role": "assistant", "tool_calls": [{"id": "c1", "type": "function", "function": {"name": "f", "arguments": "{}"}}]}, {"role": "tool", "tool_call_id": "c1", "content": "r1"}, {"role": "assistant", "content": "all done"}]}`),
		},
	}
	for _, tc := range trailingCases {
		require.True(t, sameSpanSlice(normalizeDeepSeekChatMessagesCore(tc.body, true), tc.body), tc.name)
		tcAllocs := testing.AllocsPerRun(50, func() {
			res := normalizeDeepSeekChatMessagesCore(tc.body, true)
			if !sameSpanSlice(res, tc.body) {
				t.Fatalf("%s: expected untouched slice", tc.name)
			}
		})
		require.Equal(t, float64(0), tcAllocs, "%s must do 0 allocs", tc.name)
	}

	// Also verify large 120-message (60 tool calls) body returns original slice untouched.
	large := buildRealisticDeepSeekNonCanonicalBody(30, 2, 1200, false)
	require.True(t, sameSpanSlice(normalizeDeepSeekChatMessagesCore(large, true), large))
}

func TestNormalizeDeepSeekChatMessagesCore_GoDecoderSemanticsAndWideDuplicate(t *testing.T) {
	cases := []struct {
		name      string
		body      string
		wantCount int
		wantID    string
	}{
		{
			name:      "uppercase tool call ID preserved in both modes",
			body:      `{"model":"deepseek-chat","messages":[{"role":"assistant","tool_calls":[{"ID":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c1","content":"ok"}]}`,
			wantCount: 2,
			wantID:    "c1",
		},
		{
			name:      "uppercase tool call ID with intervening message reordered not dropped",
			body:      `{"model":"deepseek-chat","messages":[{"role":"assistant","tool_calls":[{"ID":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"user","content":"mid"},{"role":"tool","tool_call_id":"c1","content":"ok"}]}`,
			wantCount: 3,
			wantID:    "c1",
		},
		{
			name:      "case-variant message-level keys preserved",
			body:      `{"model":"deepseek-chat","messages":[{"Role":"assistant","Tool_Calls":[{"ID":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},{"Role":"tool","Tool_Call_ID":"c1","Content":"ok"}]}`,
			wantCount: 2,
			wantID:    "c1",
		},
		{
			name:      "exact id beats case-variant ID per encoding/json",
			body:      `{"model":"deepseek-chat","messages":[{"role":"assistant","tool_calls":[{"ID":"wrong","id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c1","content":"ok"}]}`,
			wantCount: 2,
			wantID:    "c1",
		},
		{
			name:      "duplicate role key uses last value assistant per encoding/json",
			body:      `{"model":"deepseek-chat","messages":[{"role":"user","role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c1","content":"ok"}]}`,
			wantCount: 2,
			wantID:    "c1",
		},
		{
			name:      "unpaired surrogate escape matches replacement char per encoding/json",
			body:      `{"model":"deepseek-chat","messages":[{"role":"assistant","tool_calls":[{"id":"\ud800\u0061","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"\ufffda","content":"ok"}]}`,
			wantCount: 2,
			wantID:    "\ufffda",
		},
		{
			name:      "unpaired surrogate escape with intervening message preserved",
			body:      `{"model":"deepseek-chat","messages":[{"role":"assistant","tool_calls":[{"id":"\ud800\u0061","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"user","content":"mid"},{"role":"tool","tool_call_id":"\ufffda","content":"ok"}]}`,
			wantCount: 3,
			wantID:    "\ufffda",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, dropOrphans := range []bool{false, true} {
				out := normalizeDeepSeekChatMessagesCore([]byte(tc.body), dropOrphans)
				require.True(t, json.Valid(out), "output must be valid JSON: %s", string(out))
				var msgs []apicompat.ChatMessage
				require.NoError(t, json.Unmarshal([]byte(gjson.GetBytes(out, "messages").Raw), &msgs))
				require.Len(t, msgs, tc.wantCount, "dropOrphans=%v out=%s", dropOrphans, string(out))
				require.Equal(t, "assistant", msgs[0].Role)
				require.Len(t, msgs[0].ToolCalls, 1)
				require.Equal(t, tc.wantID, msgs[0].ToolCalls[0].ID)
				require.Equal(t, "tool", msgs[1].Role)
				require.Equal(t, tc.wantID, msgs[1].ToolCallID)
			}
		})
	}

	// Verify a wide turn with a duplicate call ID (caught via seenTool without O(n^2) pre-scan)
	// still triggers deduplication rewrite identically to NormalizeChatMessages.
	var b strings.Builder
	_, _ = b.WriteString(`{"model":"deepseek-chat","messages":[{"role":"assistant","tool_calls":[`)
	for i := 0; i < 20; i++ {
		if i > 0 {
			_, _ = b.WriteString(`,`)
		}
		id := fmt.Sprintf("c_%d", i)
		if i == 19 {
			id = "c_0"
		}
		fmt.Fprintf(&b, `{"id":%q,"type":"function","function":{"name":"f","arguments":"{}"}}`, id)
	}
	_, _ = b.WriteString(`]}`)
	for i := 0; i < 20; i++ {
		id := fmt.Sprintf("c_%d", i)
		if i == 19 {
			id = "c_0"
		}
		fmt.Fprintf(&b, `,{"role":"tool","tool_call_id":%q,"content":"r_%d"}`, id, i)
	}
	_, _ = b.WriteString(`]}`)
	dupWide := []byte(b.String())
	got := normalizeDeepSeekChatMessagesCore(dupWide, true)
	require.False(t, sameSpanSlice(got, dupWide), "duplicate call ID in wide turn must trigger rewrite")
	var gotMsgs []apicompat.ChatMessage
	require.NoError(t, json.Unmarshal([]byte(gjson.GetBytes(got, "messages").Raw), &gotMsgs))
	require.Len(t, gotMsgs, 20) // 1 assistant + 19 unique tool replies
	require.Len(t, gotMsgs[0].ToolCalls, 19)
}

func TestNormalizeDeepSeekChatMessagesCore_ConcurrentPoolSafety(t *testing.T) {
	clean := buildRealisticDeepSeekNonCanonicalBody(25, 2, 512, false)
	reordered := buildRealisticDeepSeekNonCanonicalBody(25, 2, 512, true)
	wantReordered := normalizeDeepSeekChatMessagesLegacy(reordered, true)

	var wantMsgs []apicompat.ChatMessage
	require.NoError(t, json.Unmarshal([]byte(gjson.GetBytes(wantReordered, "messages").Raw), &wantMsgs))
	wantEnc, err := json.Marshal(wantMsgs)
	require.NoError(t, err)

	errCh := make(chan error, 1)
	reportErr := func(err error) {
		select {
		case errCh <- err:
		default:
		}
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				outClean := normalizeDeepSeekChatMessagesCore(clean, true)
				if !sameSpanSlice(outClean, clean) {
					reportErr(fmt.Errorf("clean payload was unexpectedly rewritten"))
					return
				}
				outReord := normalizeDeepSeekChatMessagesCore(reordered, true)
				var gotMsgs []apicompat.ChatMessage
				if uErr := json.Unmarshal([]byte(gjson.GetBytes(outReord, "messages").Raw), &gotMsgs); uErr != nil {
					reportErr(fmt.Errorf("unmarshal reordered messages: %w", uErr))
					return
				}
				gotEnc, mErr := json.Marshal(gotMsgs)
				if mErr != nil {
					reportErr(fmt.Errorf("marshal reordered messages: %w", mErr))
					return
				}
				if !bytes.Equal(wantEnc, gotEnc) {
					reportErr(fmt.Errorf("reordered messages mismatch"))
					return
				}
			}
		}()
	}
	wg.Wait()
	select {
	case err := <-errCh:
		require.NoError(t, err)
	default:
	}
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
