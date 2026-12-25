package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func TestDeepSeekPassthrough_StripsThinkingAndOrphanDSML(t *testing.T) {
	raw := "<thinking>plan</thinking>Let me run.</\uFF5C\uFF5CDSML\uFF5C\uFF5C parameter>\n</\uFF5C\uFF5CDSML\uFF5C\uFF5C invoke>\n</\uFF5C\uFF5CDSML\uFF5C\uFF5C calls>"
	payload, err := sjson.SetBytes([]byte(`{"type":"response.output_text.delta","output_index":0,"delta":""}`), "delta", raw)
	require.NoError(t, err)
	var st deepSeekPassthrough
	before, after, next, drop := st.rewrite(nil, "response.output_text.delta", payload)
	require.False(t, drop)
	require.NotNil(t, next)
	assert.Equal(t, "Let me run.", gjson.GetBytes(next, "delta").String())
	assert.NotContains(t, string(next), "DSML")
	assert.NotContains(t, string(next), "thinking>")
	joined := append(append([]string{}, before...), after...)
	blob := ""
	for _, line := range joined {
		blob += line
	}
	assert.Contains(t, blob, "response.reasoning_summary_text.delta")
	assert.Contains(t, blob, "plan")
	assert.NotContains(t, blob, "DSML")
}

func TestDeepSeekPassthrough_DSMLBecomesFunctionCallBeforeCompleted(t *testing.T) {
	raw := "Look.<\uFF5C\uFF5CDSML\uFF5C\uFF5C calls><\uFF5C\uFF5CDSML\uFF5C\uFF5C invoke name=\"bash\"><\uFF5C\uFF5CDSML\uFF5C\uFF5C parameter name=\"command\" string=\"true\">pwd</\uFF5C\uFF5CDSML\uFF5C\uFF5C parameter></\uFF5C\uFF5CDSML\uFF5C\uFF5C invoke></\uFF5C\uFF5CDSML\uFF5C\uFF5C calls>"
	delta, err := sjson.SetBytes([]byte(`{"type":"response.output_text.delta","output_index":0,"delta":""}`), "delta", raw)
	require.NoError(t, err)
	var st deepSeekPassthrough
	_, after, next, drop := st.rewrite(nil, "response.output_text.delta", delta)
	require.False(t, drop)
	assert.Equal(t, "Look.", gjson.GetBytes(next, "delta").String())
	blob := ""
	for _, line := range after {
		blob += line + "\n"
	}
	assert.Contains(t, blob, "response.function_call_arguments.done")
	assert.Contains(t, blob, `"name":"bash"`)
	assert.Contains(t, blob, "command")
	assert.Contains(t, blob, "pwd")

	completed, err := sjson.SetBytes([]byte(`{"type":"response.completed","response":{"output":[{"type":"message","content":[{"type":"output_text","text":""}]}]}}`), "response.output.0.content.0.text", raw)
	require.NoError(t, err)
	before, _, next, _ := st.rewrite(nil, "response.completed", completed)
	assert.Empty(t, before)
	assert.Equal(t, "Look.", gjson.GetBytes(next, "response.output.0.content.0.text").String())
	assert.Equal(t, "function_call", gjson.GetBytes(next, "response.output.1.type").String())
	assert.Equal(t, "bash", gjson.GetBytes(next, "response.output.1.name").String())
	assert.NotContains(t, string(next), "DSML")
}

func TestDeepSeekPassthrough_LeavesLiveToolEventsUntouched(t *testing.T) {
	added := []byte(`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"call_abc","call_id":"call_abc","name":"bash","arguments":""}}`)
	var st deepSeekPassthrough
	_, _, next, drop := st.rewrite(nil, "response.output_item.added", added)
	require.False(t, drop)
	assert.Nil(t, next)

	delta := []byte(`{"type":"response.function_call_arguments.delta","output_index":1,"item_id":"call_abc","delta":"{}"}`)
	_, _, next, drop = st.rewrite(nil, "response.function_call_arguments.delta", delta)
	require.False(t, drop)
	assert.Nil(t, next)

	done := []byte(`{"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","id":"call_abc","call_id":"call_abc","name":"bash","arguments":"{}"}}`)
	_, _, next, drop = st.rewrite(nil, "response.output_item.done", done)
	require.False(t, drop)
	assert.Nil(t, next)
}

func TestDeepSeekPassthrough_CompletedDropsDuplicateWithoutRewritingID(t *testing.T) {
	completed := []byte(`{"type":"response.completed","response":{"output":[{"type":"function_call","id":"call_abc","call_id":"call_abc","name":"bash","arguments":"{}"},{"type":"function_call","id":"call_abc","call_id":"call_abc","name":"bash","arguments":"{\"cmd\":\"pwd\"}"}]}}`)
	var st deepSeekPassthrough
	_, _, next, drop := st.rewrite(nil, "response.completed", completed)
	require.False(t, drop)
	require.NotNil(t, next)
	require.Equal(t, 1, len(gjson.GetBytes(next, "response.output").Array()))
	assert.Equal(t, "call_abc", gjson.GetBytes(next, "response.output.0.id").String())
	assert.Equal(t, "call_abc", gjson.GetBytes(next, "response.output.0.call_id").String())
	assert.Contains(t, gjson.GetBytes(next, "response.output.0.arguments").String(), "pwd")
}

func TestRewriteDeepSeekResponseBody_DedupesWhenThinkingPresent(t *testing.T) {
	body := []byte(`{"output":[{"type":"message","content":[{"type":"output_text","text":"<think>secret</think>done"}]},{"type":"function_call","id":"call_a","call_id":"call_a","name":"bash","arguments":"{}"},{"type":"function_call","id":"call_b","call_id":"call_a","name":"bash","arguments":"{\"cmd\":\"pwd\"}"}]}`)
	out := rewriteDeepSeekResponseBody(nil, body)
	require.Equal(t, 3, len(gjson.GetBytes(out, "output").Array()))
	assert.Equal(t, "reasoning", gjson.GetBytes(out, "output.0.type").String())
	assert.Equal(t, "reasoning_text", gjson.GetBytes(out, "output.0.content.0.type").String())
	assert.Equal(t, "secret", gjson.GetBytes(out, "output.0.content.0.text").String())
	assert.Equal(t, "summary_text", gjson.GetBytes(out, "output.0.summary.0.type").String())
	assert.Equal(t, "secret", gjson.GetBytes(out, "output.0.summary.0.text").String())
	assert.Equal(t, "message", gjson.GetBytes(out, "output.1.type").String())
	assert.Equal(t, "done", gjson.GetBytes(out, "output.1.content.0.text").String())
	assert.Equal(t, "function_call", gjson.GetBytes(out, "output.2.type").String())
	assert.Equal(t, "fc_a", gjson.GetBytes(out, "output.2.id").String())
	assert.Equal(t, "call_a", gjson.GetBytes(out, "output.2.call_id").String())
	assert.Contains(t, gjson.GetBytes(out, "output.2.arguments").String(), "pwd")
	assert.NotContains(t, string(out), "call_b")
}

func TestDeepSeekPassthrough_ResponseIncompleteFlushesMaxOutputTokens(t *testing.T) {
	delta, err := sjson.SetBytes([]byte(`{"type":"response.output_text.delta","output_index":0,"delta":""}`), "delta", "<think>truncated thought")
	require.NoError(t, err)
	var st deepSeekPassthrough
	before, _, _, drop := st.rewrite(nil, "response.output_text.delta", delta)
	require.True(t, drop)
	require.NotEmpty(t, before)

	incomplete := []byte(`{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","content":[{"type":"output_text","text":"<think>truncated thought"}]}]}}`)
	before, _, next, drop := st.rewrite(nil, "response.incomplete", incomplete)
	require.False(t, drop)
	require.NotNil(t, next)
	var flushed string
	for _, line := range before {
		flushed += line + "\n"
	}
	assert.Contains(t, flushed, "response.reasoning_summary_text.done")
	assert.Contains(t, flushed, "response.output_item.done")
	assert.Contains(t, flushed, `"reasoning_text"`)

	output := gjson.GetBytes(next, "response.output").Array()
	require.Len(t, output, 2)
	assert.Equal(t, "reasoning", output[0].Get("type").String())
	assert.Equal(t, "truncated thought", output[0].Get("content.0.text").String())
	assert.Equal(t, "message", output[1].Get("type").String())
	assert.Equal(t, "", output[1].Get("content.0.text").String())
}

func TestDeepSeekPassthrough_ResponseIncompleteContentFilterSkipsFlush(t *testing.T) {
	// PR #955 invariant: safety moderation content_filter must never flush
	// buffered inline drafts or synthesize reasoning/text items.
	delta, err := sjson.SetBytes([]byte(`{"type":"response.output_text.delta","output_index":0,"delta":""}`), "delta", "<think>moderated draft")
	require.NoError(t, err)
	var st deepSeekPassthrough
	_, _, _, _ = st.rewrite(nil, "response.output_text.delta", delta)

	contentFilter := []byte(`{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[]}}`)
	before, after, next, drop := st.rewrite(nil, "response.incomplete", contentFilter)
	require.False(t, drop)
	assert.Empty(t, before, "content_filter incomplete must never flush buffered reasoning/text")
	assert.Empty(t, after)
	assert.Nil(t, next)
}

func TestRewriteDeepSeekResponseBody_AnalysisAndSummaryFastPathAndReasoningEmission(t *testing.T) {
	for _, tc := range []struct {
		name      string
		rawText   string
		wantThink string
		wantText  string
	}{
		{
			name:      "analysis tag without think or DSML",
			rawText:   "<analysis>check edge cases</analysis>final answer",
			wantThink: "check edge cases",
			wantText:  "final answer",
		},
		{
			name:      "summary tag without think or DSML",
			rawText:   "<summary>brief plan</summary>shipped",
			wantThink: "brief plan",
			wantText:  "shipped",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := sjson.SetBytes([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":""}]}]}`), "output.0.content.0.text", tc.rawText)
			require.NoError(t, err)
			out := rewriteDeepSeekResponseBody(nil, body)
			items := gjson.GetBytes(out, "output").Array()
			require.Len(t, items, 2)
			assert.Equal(t, "reasoning", items[0].Get("type").String())
			assert.Equal(t, "reasoning_text", items[0].Get("content.0.type").String())
			assert.Equal(t, tc.wantThink, items[0].Get("content.0.text").String())
			assert.Equal(t, "summary_text", items[0].Get("summary.0.type").String())
			assert.Equal(t, tc.wantThink, items[0].Get("summary.0.text").String())
			assert.Equal(t, "message", items[1].Get("type").String())
			assert.Equal(t, tc.wantText, items[1].Get("content.0.text").String())
		})
	}

	t.Run("content_filter incomplete non-streaming response stays untouched", func(t *testing.T) {
		body := []byte(`{"status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[{"type":"message","content":[{"type":"output_text","text":"<think>blocked</think>"}]}]}`)
		out := rewriteDeepSeekResponseBody(nil, body)
		assert.Equal(t, string(body), string(out))
	})
}
