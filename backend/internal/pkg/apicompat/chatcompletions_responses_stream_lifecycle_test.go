package apicompat

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func collectStreamEvents(t *testing.T, chunks []string) []ResponsesStreamEvent {
	t.Helper()
	state := NewChatCompletionsToResponsesStreamState("deepseek-v4-pro")
	var events []ResponsesStreamEvent
	for _, payload := range chunks {
		var chunk ChatCompletionsChunk
		require.NoError(t, json.Unmarshal([]byte(payload), &chunk))
		events = append(events, ChatCompletionsChunkToResponsesEvents(&chunk, state)...)
	}
	events = append(events, FinalizeChatCompletionsResponsesStream(state)...)
	return events
}

// TestStream_ReasoningOpensItemBeforeDelta guards the bug where a strict client
// (Codex) drops reasoning deltas that reference an item not yet opened.
func TestStream_ReasoningOpensItemBeforeDelta(t *testing.T) {
	events := collectStreamEvents(t, []string{
		`{"choices":[{"index":0,"delta":{"role":"assistant","content":null,"reasoning_content":""}}]}`,
		`{"choices":[{"index":0,"delta":{"reasoning_content":"think"}}]}`,
		`{"choices":[{"index":0,"delta":{"content":"hello"}}]}`,
		`{"choices":[{"index":0,"delta":{"content":""},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}}`,
	})

	open := map[int]string{} // output_index -> item type
	for _, e := range events {
		switch e.Type {
		case "response.output_item.added":
			require.NotNil(t, e.Item)
			open[e.OutputIndex] = e.Item.Type
		case "response.reasoning_summary_text.delta":
			require.Equalf(t, "reasoning", open[e.OutputIndex], "reasoning delta before its item was opened")
		case "response.output_text.delta":
			require.Equalf(t, "message", open[e.OutputIndex], "text delta before its item was opened")
		}
	}
}

func TestStream_ReasoningOnlyDoesNotSynthesizeVisibleText(t *testing.T) {
	events := collectStreamEvents(t, []string{
		`{"choices":[{"index":0,"delta":{"role":"assistant","content":null,"reasoning_content":""}}]}`,
		`{"choices":[{"index":0,"delta":{"reasoning_content":"thinking before final"}}]}`,
		`{"choices":[{"index":0,"delta":{"content":""},"finish_reason":"length"}],"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}}`,
	})

	var sawReasoningDone, sawIncomplete bool
	for _, e := range events {
		switch e.Type {
		case "response.output_text.delta", "response.output_text.done":
			t.Fatalf("reasoning-only stream must not duplicate reasoning into visible text event %s (delta=%q text=%q)", e.Type, e.Delta, e.Text)
		case "response.output_item.done":
			if e.Item != nil && e.Item.Type == "reasoning" {
				sawReasoningDone = true
				require.Equal(t, "thinking before final", e.Item.Content[0].Text)
			}
		case "response.completed":
			t.Fatalf("length-truncated stream must terminate with response.incomplete, got response.completed")
		case "response.incomplete":
			sawIncomplete = true
			require.NotNil(t, e.Response)
			require.Equal(t, "incomplete", e.Response.Status)
			require.NotNil(t, e.Response.IncompleteDetails)
			require.Equal(t, "max_output_tokens", e.Response.IncompleteDetails.Reason)
			require.Len(t, e.Response.Output, 2)
			require.Equal(t, "reasoning", e.Response.Output[0].Type)
			require.Equal(t, "thinking before final", e.Response.Output[0].Content[0].Text)
			require.Equal(t, "message", e.Response.Output[1].Type)
			require.Equal(t, "", e.Response.Output[1].Content[0].Text)
			wire, err := json.Marshal(e)
			require.NoError(t, err)
			require.Contains(t, string(wire), `"type":"output_text","text":""`)
		}
	}
	require.True(t, sawReasoningDone, "reasoning-only stream must close reasoning item")
	require.True(t, sawIncomplete, "length-truncated stream must emit a response.incomplete terminal event")
}

func TestStream_ReasoningOnlyBlankDoesNotSynthesizeVisibleText(t *testing.T) {
	events := collectStreamEvents(t, []string{
		`{"choices":[{"index":0,"delta":{"reasoning_content":"   "}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
	})

	for _, e := range events {
		require.NotEqual(t, "response.output_text.delta", e.Type)
		if e.Type == "response.completed" {
			require.NotNil(t, e.Response)
			require.Len(t, e.Response.Output, 2)
			require.Equal(t, "reasoning", e.Response.Output[0].Type)
			require.Equal(t, "message", e.Response.Output[1].Type)
			require.Equal(t, "", e.Response.Output[1].Content[0].Text)
			wire, err := json.Marshal(e)
			require.NoError(t, err)
			require.Contains(t, string(wire), `"type":"output_text","text":""`)
		}
	}
}

func TestStream_ReasoningThenContentDoesNotDuplicateFallbackText(t *testing.T) {
	events := collectStreamEvents(t, []string{
		`{"choices":[{"index":0,"delta":{"reasoning_content":"private plan"}}]}`,
		`{"choices":[{"index":0,"delta":{"content":"final answer"}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
	})

	var textDeltas []string
	for _, e := range events {
		switch e.Type {
		case "response.output_text.delta":
			textDeltas = append(textDeltas, e.Delta)
		case "response.completed":
			require.NotNil(t, e.Response)
			require.Len(t, e.Response.Output, 2)
			require.Equal(t, "private plan", e.Response.Output[0].Summary[0].Text)
			require.Equal(t, "final answer", e.Response.Output[1].Content[0].Text)
		}
	}
	require.Equal(t, []string{"final answer"}, textDeltas)
}

func TestStream_ReasoningThenToolCallDoesNotSynthesizeVisibleText(t *testing.T) {
	events := collectStreamEvents(t, []string{
		`{"choices":[{"index":0,"delta":{"reasoning_content":"call a tool"}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"exec","arguments":"{}"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
	})

	for _, e := range events {
		require.NotEqual(t, "response.output_text.delta", e.Type)
		if e.Type == "response.completed" {
			require.NotNil(t, e.Response)
			require.Len(t, e.Response.Output, 2)
			require.Equal(t, "reasoning", e.Response.Output[0].Type)
			require.Equal(t, "function_call", e.Response.Output[1].Type)
		}
	}
}

// TestStream_ToolCallLifecycleComplete guards that a tool call is fully closed
// (function_call_arguments.done + output_item.done with full arguments), which
// codex needs to execute the call.
func TestStream_ToolCallLifecycleComplete(t *testing.T) {
	events := collectStreamEvents(t, []string{
		`{"choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"plan"}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"exec","arguments":""}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"cmd\":\"ls\"}"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}}`,
	})

	var sawAdded, sawArgsDone, sawItemDone bool
	for _, e := range events {
		switch e.Type {
		case "response.output_item.added":
			if e.Item != nil && e.Item.Type == "function_call" {
				sawAdded = true
			}
		case "response.function_call_arguments.done":
			sawArgsDone = true
			require.Equal(t, `{"cmd":"ls"}`, e.Arguments)
		case "response.output_item.done":
			if e.Item != nil && e.Item.Type == "function_call" {
				sawItemDone = true
				require.Equal(t, `{"cmd":"ls"}`, e.Item.Arguments)
				require.Equal(t, "call_a", e.Item.CallID)
			}
		}
	}
	require.True(t, sawAdded, "function_call output_item.added missing")
	require.True(t, sawArgsDone, "function_call_arguments.done missing")
	require.True(t, sawItemDone, "function_call output_item.done missing")
}

// TestStream_ToolCallArgumentsInFirstChunkNotDoubled guards the GLM/Zhipu shape
// where a single tool_call delta chunk carries id+name+arguments together.
// Earlier code copied the whole tool_call (including arguments) into state and
// then accumulated the same chunk's arguments again, producing a doubled,
// invalid JSON like {"cmd":"ls"}{"cmd":"ls"} that breaks Codex tool parsing
// ("trailing characters").
func TestStream_ToolCallArgumentsInFirstChunkNotDoubled(t *testing.T) {
	events := collectStreamEvents(t, []string{
		`{"choices":[{"index":0,"delta":{"role":"assistant"}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"exec","arguments":"{\"cmd\":\"ls\"}"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
	})

	var argsDelta strings.Builder
	var sawArgsDone, sawItemDone bool
	for _, e := range events {
		switch e.Type {
		case "response.function_call_arguments.delta":
			_, _ = argsDelta.WriteString(e.Delta)
		case "response.function_call_arguments.done":
			sawArgsDone = true
			require.Equal(t, `{"cmd":"ls"}`, e.Arguments)
		case "response.output_item.done":
			if e.Item != nil && e.Item.Type == "function_call" {
				sawItemDone = true
				require.Equal(t, `{"cmd":"ls"}`, e.Item.Arguments)
			}
		}
	}
	require.True(t, sawArgsDone, "function_call_arguments.done missing")
	require.True(t, sawItemDone, "function_call output_item.done missing")
	// Accumulated deltas must equal the final arguments exactly (no duplication).
	require.Equal(t, `{"cmd":"ls"}`, argsDelta.String())
}

func TestStream_InvalidToolArgumentsAreRejectedBeforeFinalize(t *testing.T) {
	idx := 0
	state := NewChatCompletionsToResponsesStreamState("deepseek-v4-flash")
	chunk := &ChatCompletionsChunk{
		Choices: []ChatChunkChoice{
			{
				Index: 0,
				Delta: ChatDelta{
					ToolCalls: []ChatToolCall{
						{
							Index: &idx,
							ID:    "call_bad",
							Type:  "function",
							Function: ChatFunctionCall{
								Name:      "exec_command",
								Arguments: `{"cmd": "ssh root@HOST`,
							},
						},
					},
				},
			},
		},
	}
	ChatCompletionsChunkToResponsesEvents(chunk, state)

	err := state.ValidateToolCallArguments()
	require.ErrorContains(t, err, "invalid JSON")
}

func TestStream_ValidToolCallAtOutputLimitKeepsIncompleteResponse(t *testing.T) {
	idx := 0
	state := NewChatCompletionsToResponsesStreamState("deepseek-v4-flash")
	chunk := &ChatCompletionsChunk{
		Choices: []ChatChunkChoice{
			{
				Index: 0,
				Delta: ChatDelta{
					ToolCalls: []ChatToolCall{
						{
							Index: &idx,
							ID:    "call_at_limit",
							Type:  "function",
							Function: ChatFunctionCall{
								Name:      "exec_command",
								Arguments: `{}`,
							},
						},
					},
				},
			},
		},
	}
	ChatCompletionsChunkToResponsesEvents(chunk, state)
	state.FinishReason = "length"

	require.NoError(t, state.ValidateToolCallArguments())
	events := FinalizeChatCompletionsResponsesStream(state)
	var sawArgsDone, sawIncomplete bool
	for _, event := range events {
		switch event.Type {
		case "response.function_call_arguments.done":
			sawArgsDone = true
			require.Equal(t, `{}`, event.Arguments)
		case "response.completed":
			t.Fatalf("length-truncated stream must terminate with response.incomplete, got response.completed")
		case "response.incomplete":
			require.NotNil(t, event.Response)
			sawIncomplete = event.Response.Status == "incomplete"
		}
	}
	require.True(t, sawArgsDone)
	require.True(t, sawIncomplete)
}

// TestStream_SSEWireComplete drives the full stream through SSE encoding and
// asserts the function_call events carry complete fields on the wire.
func TestStream_SSEWireComplete(t *testing.T) {
	events := collectStreamEvents(t, []string{
		`{"choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"plan"}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"exec","arguments":"{}"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
	})

	var addedLine string
	for _, e := range events {
		sse, err := ResponsesEventToSSE(e)
		require.NoError(t, err)
		if e.Type == "response.output_item.added" && e.Item != nil && e.Item.Type == "function_call" {
			addedLine = sse
		}
	}
	require.NotEmpty(t, addedLine)
	// The function_call added event must carry arguments:"" on the wire.
	require.True(t, strings.Contains(addedLine, `"arguments":""`), "added line missing arguments: %s", addedLine)
	require.Contains(t, addedLine, `"call_id":"call_a"`)
}

// TestStream_PostReasoningDoneInlineThinkDoesNotLeakIntoText guards F1:
// an inline <think> block arriving after the first reasoning item closed must
// open a fresh reasoning item instead of concatenating into visible output_text.
func TestStream_PostReasoningDoneInlineThinkDoesNotLeakIntoText(t *testing.T) {
	events := collectStreamEvents(t, []string{
		`{"choices":[{"index":0,"delta":{"reasoning_content":"first thought"}}]}`,
		`{"choices":[{"index":0,"delta":{"content":"hello "}}]}`,
		`{"choices":[{"index":0,"delta":{"content":"<think>second thought</think>world"}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
	})

	openReasoning := map[string]int{} // item_id -> output_index (currently open)
	closedReasoning := map[string]string{}
	var visibleText strings.Builder
	var completed *ResponsesResponse

	for _, e := range events {
		switch e.Type {
		case "response.output_item.added":
			if e.Item != nil && e.Item.Type == "reasoning" {
				_, alreadyClosed := closedReasoning[e.Item.ID]
				require.False(t, alreadyClosed, "new reasoning item must have a unique ID")
				openReasoning[e.Item.ID] = e.OutputIndex
			}
		case "response.reasoning_summary_text.delta":
			idx, isOpen := openReasoning[e.ItemID]
			require.True(t, isOpen, "reasoning delta must never target a closed or unopened item %q", e.ItemID)
			require.Equal(t, idx, e.OutputIndex)
		case "response.output_item.done":
			if e.Item != nil && e.Item.Type == "reasoning" {
				_, isOpen := openReasoning[e.Item.ID]
				require.True(t, isOpen, "reasoning item_done must close an open item")
				delete(openReasoning, e.Item.ID)
				require.NotEmpty(t, e.Item.Content)
				closedReasoning[e.Item.ID] = e.Item.Content[0].Text
			}
		case "response.output_text.delta":
			_, _ = visibleText.WriteString(e.Delta)
		case "response.completed":
			completed = e.Response
		}
	}

	require.Empty(t, openReasoning, "all reasoning items must be closed by finalize")
	require.Len(t, closedReasoning, 2, "must emit two distinct reasoning items")
	require.Equal(t, "hello world", visibleText.String(), "post-ReasoningDone inline thinking must never leak into visible text")
	require.NotNil(t, completed)
	require.Len(t, completed.Output, 3)
	require.Equal(t, "reasoning", completed.Output[0].Type)
	require.Equal(t, "first thought", completed.Output[0].Content[0].Text)
	require.Equal(t, "message", completed.Output[1].Type)
	require.Equal(t, "hello world", completed.Output[1].Content[0].Text)
	require.Equal(t, "reasoning", completed.Output[2].Type)
	require.Equal(t, "second thought", completed.Output[2].Content[0].Text)
	require.NotEqual(t, completed.Output[0].ID, completed.Output[2].ID)
}

// TestStream_InterleavedReasoningContentAfterCloseOpensNewReasoningItem guards
// F1 part 2: late delta.reasoning_content arriving after a reasoning item
// closed must open and close a fresh reasoning item instead of emitting deltas
// onto an already-closed reasoning item.
func TestStream_InterleavedReasoningContentAfterCloseOpensNewReasoningItem(t *testing.T) {
	events := collectStreamEvents(t, []string{
		`{"choices":[{"index":0,"delta":{"reasoning_content":"r1"}}]}`,
		`{"choices":[{"index":0,"delta":{"content":"mid"}}]}`,
		`{"choices":[{"index":0,"delta":{"reasoning_content":"r2"}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
	})

	openReasoning := map[string]int{}
	closedIDs := map[string]bool{}
	var doneTexts []string
	var completed *ResponsesResponse

	for _, e := range events {
		switch e.Type {
		case "response.output_item.added":
			if e.Item != nil && e.Item.Type == "reasoning" {
				require.False(t, closedIDs[e.Item.ID])
				openReasoning[e.Item.ID] = e.OutputIndex
			}
		case "response.reasoning_summary_text.delta":
			require.False(t, closedIDs[e.ItemID], "must never emit delta onto already-closed reasoning item")
			idx, ok := openReasoning[e.ItemID]
			require.True(t, ok, "delta must belong to an open reasoning item")
			require.Equal(t, idx, e.OutputIndex)
		case "response.output_item.done":
			if e.Item != nil && e.Item.Type == "reasoning" {
				delete(openReasoning, e.Item.ID)
				closedIDs[e.Item.ID] = true
				doneTexts = append(doneTexts, e.Item.Content[0].Text)
			}
		case "response.completed":
			completed = e.Response
		}
	}

	require.Empty(t, openReasoning)
	require.Equal(t, []string{"r1", "r2"}, doneTexts)
	require.NotNil(t, completed)
	require.Len(t, completed.Output, 3)
	require.Equal(t, "r1", completed.Output[0].Content[0].Text)
	require.Equal(t, "mid", completed.Output[1].Content[0].Text)
	require.Equal(t, "r2", completed.Output[2].Content[0].Text)
}

// TestStream_InterleavedInlineThinkTruncatedByLengthStaysInReasoning guards
// that an unclosed inline <think> after an earlier reasoning item + text stays
// in a reasoning item on finish_reason="length" rather than leaking into text.
func TestStream_InterleavedInlineThinkTruncatedByLengthStaysInReasoning(t *testing.T) {
	events := collectStreamEvents(t, []string{
		`{"choices":[{"index":0,"delta":{"reasoning_content":"step1"}}]}`,
		`{"choices":[{"index":0,"delta":{"content":"answer so far"}}]}`,
		`{"choices":[{"index":0,"delta":{"content":"<think>cut off thought"}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"length"}]}`,
	})

	var visibleText strings.Builder
	var incomplete *ResponsesResponse
	for _, e := range events {
		if e.Type == "response.output_text.delta" {
			_, _ = visibleText.WriteString(e.Delta)
		}
		if e.Type == "response.incomplete" {
			incomplete = e.Response
		}
	}
	require.Equal(t, "answer so far", visibleText.String())
	require.NotNil(t, incomplete)
	require.Equal(t, "incomplete", incomplete.Status)
	require.Len(t, incomplete.Output, 3)
	require.Equal(t, "step1", incomplete.Output[0].Content[0].Text)
	require.Equal(t, "answer so far", incomplete.Output[1].Content[0].Text)
	require.Equal(t, "cut off thought", incomplete.Output[2].Content[0].Text)
}
