package service

import (
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// A terminal event that arrives with an empty output must be rebuilt from the
// items the stream reported, not from delta accumulation. The accumulator
// models only one reasoning and one message, so rebuilding through it collapses
// a multi-item turn into a single fabricated message.
func TestNormalizeResponsesStreamingTerminalOutputPreservesReportedItems(t *testing.T) {
	doneItems := newResponsesStreamOutputItems()

	doneItems.Observe([]byte(`{
		"type":"response.output_item.done",
		"output_index":0,
		"item":{"id":"rs_1","type":"reasoning","summary":[{"type":"summary_text","text":"thinking"}],"encrypted_content":"opaque"}
	}`))
	doneItems.Observe([]byte(`{
		"type":"response.output_item.done",
		"output_index":1,
		"item":{"id":"msg_1","type":"message","status":"completed","phase":"final_answer","role":"assistant","content":[{"type":"output_text","text":"shipped","annotations":[],"logprobs":[]}]}
	}`))

	normalized, changed := normalizeResponsesStreamingTerminalOutput(
		[]byte(`{"type":"response.completed","response":{"status":"completed","output":[]}}`),
		nil,
		doneItems,
		nil,
	)
	require.True(t, changed)

	output := gjson.GetBytes(normalized, "response.output")
	require.True(t, output.IsArray())
	require.Len(t, output.Array(), 2, "both reported items must survive")

	require.Equal(t, "reasoning", gjson.GetBytes(normalized, "response.output.0.type").String())
	require.Equal(t, "rs_1", gjson.GetBytes(normalized, "response.output.0.id").String())
	require.Equal(t, "opaque", gjson.GetBytes(normalized, "response.output.0.encrypted_content").String(),
		"fields the gateway does not model must survive verbatim")

	require.Equal(t, "message", gjson.GetBytes(normalized, "response.output.1.type").String())
	require.Equal(t, "msg_1", gjson.GetBytes(normalized, "response.output.1.id").String(),
		"the reported id must be reused, not regenerated")
	require.Equal(t, "completed", gjson.GetBytes(normalized, "response.output.1.status").String())
	require.Equal(t, "final_answer", gjson.GetBytes(normalized, "response.output.1.phase").String())
	require.Equal(t, "shipped", gjson.GetBytes(normalized, "response.output.1.content.0.text").String())
}

// Items are ordered by output_index, not by arrival order.
func TestResponsesStreamOutputItemsOrderByOutputIndex(t *testing.T) {
	doneItems := newResponsesStreamOutputItems()
	doneItems.Observe([]byte(`{"type":"response.output_item.done","output_index":2,"item":{"id":"c","type":"message"}}`))
	doneItems.Observe([]byte(`{"type":"response.output_item.done","output_index":0,"item":{"id":"a","type":"reasoning"}}`))

	built, ok := doneItems.BuildOutput()
	require.True(t, ok)
	require.Equal(t, "a", gjson.GetBytes(built, "0.id").String())
	require.Equal(t, "c", gjson.GetBytes(built, "1.id").String())
}

// A stream that never reports a done item keeps the previous rebuild path.
func TestNormalizeResponsesStreamingTerminalOutputIgnoresNonDoneEvents(t *testing.T) {
	doneItems := newResponsesStreamOutputItems()
	doneItems.Observe([]byte(`{"type":"response.output_item.added","output_index":0,"item":{"id":"msg_1","type":"message"}}`))
	doneItems.Observe([]byte(`{"type":"response.output_text.delta","output_index":0,"delta":"hi"}`))
	require.False(t, doneItems.HasItems())

	raw := []byte(`{"type":"response.completed","response":{"status":"completed","output":[]}}`)
	normalized, changed := normalizeResponsesStreamingTerminalOutput(raw, nil, doneItems, nil)
	require.False(t, changed)
	require.Equal(t, string(raw), string(normalized))
}

// The terminal event can arrive with a non-empty but truncated output: the
// stream reported two items, the terminal carries one, and its id was not the
// one the stream reported. The reported items win.
func TestNormalizeResponsesStreamingTerminalOutputRepairsTruncatedOutput(t *testing.T) {
	doneItems := newResponsesStreamOutputItems()
	doneItems.Observe([]byte(`{
		"type":"response.output_item.done","output_index":0,
		"item":{"id":"rs_real","type":"reasoning","status":"in_progress","summary":[]}
	}`))
	doneItems.Observe([]byte(`{
		"type":"response.output_item.done","output_index":1,
		"item":{"id":"msg_real","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"shipped","annotations":[],"logprobs":[]}]}
	}`))

	normalized, changed := normalizeResponsesStreamingTerminalOutput([]byte(`{
		"type":"response.completed",
		"response":{"status":"completed","output":[{"type":"message","role":"assistant","id":"msg_fabricated","status":"completed","content":[{"type":"output_text","text":"shipped","annotations":[],"logprobs":[]}]}]}
	}`), nil, doneItems, nil)
	require.True(t, changed)

	require.Len(t, gjson.GetBytes(normalized, "response.output").Array(), 2)
	require.Equal(t, "reasoning", gjson.GetBytes(normalized, "response.output.0.type").String())
	require.Equal(t, "rs_real", gjson.GetBytes(normalized, "response.output.0.id").String())
	require.Equal(t, "msg_real", gjson.GetBytes(normalized, "response.output.1.id").String(),
		"the id the stream reported must replace the fabricated one")
}

// A terminal output that is already complete is never rewritten.
func TestNormalizeResponsesStreamingTerminalOutputLeavesCompleteOutputAlone(t *testing.T) {
	doneItems := newResponsesStreamOutputItems()
	doneItems.Observe([]byte(`{
		"type":"response.output_item.done","output_index":0,
		"item":{"id":"msg_real","type":"message","status":"completed"}
	}`))

	raw := []byte(`{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","id":"msg_upstream","status":"completed","vendor":"keep"}]}}`)
	normalized, changed := normalizeResponsesStreamingTerminalOutput(raw, nil, doneItems, nil)
	require.False(t, changed)
	require.Equal(t, string(raw), string(normalized))
}

// GW-02: When reasoning completed via output_item.done and the subsequent
// assistant message was truncated mid-stream (response.incomplete carrying
// output:[] or output:[reasoning] without message output_item.done), preserve
// both the completed reasoning item and the streamed message text deltas.
func TestNormalizeResponsesStreamingTerminalOutput_IncompleteMergesPendingMessageAfterDoneReasoning(t *testing.T) {
	doneItems := newResponsesStreamOutputItems()
	acc := apicompat.NewBufferedResponseAccumulator()

	doneItems.Observe([]byte(`{
		"type":"response.output_item.done",
		"output_index":0,
		"item":{"id":"rs_done_1","type":"reasoning","status":"completed","encrypted_content":"opaque-1","content":[{"type":"reasoning_text","text":"long thinking"}],"summary":[{"type":"summary_text","text":"summary"}]}
	}`))
	observeResponsesStreamOutputFrame(acc, parseOpenAISSEDataFrame([]byte(`{"type":"response.reasoning_text.delta","delta":"long thinking"}`), ""))
	observeResponsesStreamOutputFrame(acc, parseOpenAISSEDataFrame([]byte(`{"type":"response.output_text.delta","delta":"partial "}`), ""))
	observeResponsesStreamOutputFrame(acc, parseOpenAISSEDataFrame([]byte(`{"type":"response.output_text.delta","delta":"answer"}`), ""))

	t.Run("response.incomplete with empty output merges completed reasoning and pending text deltas", func(t *testing.T) {
		terminal := []byte(`{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[]}}`)
		normalized, changed := normalizeResponsesStreamingTerminalOutput(terminal, acc, doneItems, nil)
		require.True(t, changed)

		output := gjson.GetBytes(normalized, "response.output").Array()
		require.Len(t, output, 2)
		require.Equal(t, "reasoning", output[0].Get("type").String())
		require.Equal(t, "rs_done_1", output[0].Get("id").String())
		require.Equal(t, "opaque-1", output[0].Get("encrypted_content").String())
		require.Equal(t, "long thinking", output[0].Get("content.0.text").String())

		require.Equal(t, "message", output[1].Get("type").String())
		require.Equal(t, "incomplete", output[1].Get("status").String())
		require.Equal(t, "partial answer", output[1].Get("content.0.text").String())
	})

	t.Run("response.incomplete carrying only reasoning still appends pending text deltas", func(t *testing.T) {
		terminal := []byte(`{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"id":"rs_done_1","type":"reasoning","content":[{"type":"reasoning_text","text":"long thinking"}]}]}}`)
		normalized, changed := normalizeResponsesStreamingTerminalOutput(terminal, acc, doneItems, nil)
		require.True(t, changed)

		output := gjson.GetBytes(normalized, "response.output").Array()
		require.Len(t, output, 2)
		require.Equal(t, "rs_done_1", output[0].Get("id").String())
		require.Equal(t, "message", output[1].Get("type").String())
		require.Equal(t, "partial answer", output[1].Get("content.0.text").String())
	})

	t.Run("response.incomplete truncated during reasoning preserves reasoning_text Content via F4", func(t *testing.T) {
		emptyDone := newResponsesStreamOutputItems()
		reasoningOnlyAcc := apicompat.NewBufferedResponseAccumulator()
		observeResponsesStreamOutputFrame(reasoningOnlyAcc, parseOpenAISSEDataFrame([]byte(`{"type":"response.reasoning_text.delta","delta":"mid-thought"}`), ""))

		terminal := []byte(`{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[]}}`)
		normalized, changed := normalizeResponsesStreamingTerminalOutput(terminal, reasoningOnlyAcc, emptyDone, nil)
		require.True(t, changed)
		output := gjson.GetBytes(normalized, "response.output").Array()
		require.Len(t, output, 1)
		require.Equal(t, "reasoning", output[0].Get("type").String())
		require.Equal(t, "reasoning_text", output[0].Get("content.0.type").String())
		require.Equal(t, "mid-thought", output[0].Get("content.0.text").String())
		require.Empty(t, output[0].Get("summary").Array())
	})

	t.Run("content_filter response.incomplete never merges pending deltas", func(t *testing.T) {
		terminal := []byte(`{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[]}}`)
		normalized, changed := normalizeResponsesStreamingTerminalOutput(terminal, acc, doneItems, nil)
		require.False(t, changed)
		require.Empty(t, gjson.GetBytes(normalized, "response.output").Array())
	})
}

func TestReconstructResponseOutputFromSSE_IncompleteMergesPendingMessageAfterDoneReasoning(t *testing.T) {
	bodyText := strings.Join([]string{
		`data: {"type":"response.output_item.done","output_index":0,"item":{"id":"rs_1","type":"reasoning","content":[{"type":"reasoning_text","text":"thought"}]}}`,
		`data: {"type":"response.output_text.delta","output_index":1,"delta":"cut off "}`,
		`data: {"type":"response.output_text.delta","output_index":1,"delta":"text"}`,
		`data: {"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[]}}`,
	}, "\n")

	outputJSON, ok := reconstructResponseOutputFromSSE(bodyText)
	require.True(t, ok)
	items := gjson.ParseBytes(outputJSON).Array()
	require.Len(t, items, 2)
	require.Equal(t, "reasoning", items[0].Get("type").String())
	require.Equal(t, "rs_1", items[0].Get("id").String())
	require.Equal(t, "message", items[1].Get("type").String())
	require.Equal(t, "cut off text", items[1].Get("content.0.text").String())
}
