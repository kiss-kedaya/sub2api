package apicompat

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStreamStringAnthropicSnapshots(t *testing.T) {
	for _, tc := range []struct {
		block string
		delta AnthropicDelta
		field func(*AnthropicEventToResponsesState) *string
	}{
		{"text", AnthropicDelta{Type: "text_delta", Text: "字"}, func(s *AnthropicEventToResponsesState) *string { return &s.TextAccum }},
		{"thinking", AnthropicDelta{Type: "thinking_delta", Thinking: "字"}, func(s *AnthropicEventToResponsesState) *string { return &s.CurrentSummary }},
		{"tool_use", AnthropicDelta{Type: "input_json_delta", PartialJSON: "字"}, func(s *AnthropicEventToResponsesState) *string { return &s.CurrentArgs }},
	} {
		t.Run(tc.block, func(t *testing.T) {
			s := NewAnthropicEventToResponsesState()
			start := &AnthropicStreamEvent{Type: "content_block_start", ContentBlock: &AnthropicContentBlock{Type: tc.block, ID: "tool_1", Name: "read"}}
			delta := &AnthropicStreamEvent{Type: "content_block_delta", Delta: &tc.delta}
			AnthropicEventToResponsesEvents(start, s)
			field := tc.field(s)
			*field = "旧"
			AnthropicEventToResponsesEvents(delta, s)
			first := *field
			require.Equal(t, "旧字", first)
			fork := *s
			AnthropicEventToResponsesEvents(delta, s)
			AnthropicEventToResponsesEvents(delta, &fork)
			require.Equal(t, "旧字字", *tc.field(&fork))
			require.Equal(t, "旧字字", *field)
			*field = "同长度"
			AnthropicEventToResponsesEvents(delta, s)
			require.Equal(t, "同长度字", *field)
			*field = ""
			AnthropicEventToResponsesEvents(delta, s)
			require.Equal(t, "字", *field)
			AnthropicEventToResponsesEvents(&AnthropicStreamEvent{Type: "content_block_stop"}, s)
			require.Empty(t, *field)
			AnthropicEventToResponsesEvents(start, s)
			AnthropicEventToResponsesEvents(delta, s)
			require.Equal(t, "字", *field)
			require.Equal(t, "旧字", first)
		})
	}
}

func TestStreamStringResponsesToolSnapshots(t *testing.T) {
	s := NewResponsesEventToChatState()
	for _, idx := range []int{2, 5} {
		ResponsesEventToChatChunks(&ResponsesStreamEvent{Type: "response.output_item.added", OutputIndex: idx, Item: &ResponsesOutput{Type: "function_call", CallID: fmt.Sprintf("call_%d", idx), Name: "read"}}, s)
	}
	delta := func(idx int, text string) {
		ResponsesEventToChatChunks(&ResponsesStreamEvent{Type: "response.function_call_arguments.delta", OutputIndex: idx, Delta: text}, s)
	}
	delta(2, "{")
	delta(2, "\"a\":")
	first := s.OutputIndexToArguments[2]
	delta(5, "{")
	delta(5, "}")
	done := &ResponsesStreamEvent{Type: "response.function_call_arguments.done", OutputIndex: 2, Arguments: "{\"a\":1}"}
	chunks := ResponsesEventToChatChunks(done, s)
	require.Len(t, chunks, 1)
	require.Equal(t, "1}", chunks[0].Choices[0].Delta.ToolCalls[0].Function.Arguments)
	require.Empty(t, ResponsesEventToChatChunks(done, s))
	delta(2, " ")
	require.Equal(t, done.Arguments+" ", s.OutputIndexToArguments[2])
	require.Equal(t, "{\"a\":", first)
	require.Equal(t, "{}", s.OutputIndexToArguments[5])
	delete(s.OutputIndexToArguments, 5)
	delta(5, "[]")
	require.Equal(t, "[]", s.OutputIndexToArguments[5])
}

// Exercise complete converter lifecycles, excluding wire parsing and network I/O.
func BenchmarkStreamStringLifecycle(b *testing.B) {
	const piece = "0123456789abcdef0123456789abcdef"
	for _, count := range []int{8, 1024, 8192} {
		body := strings.Repeat(piece, count)
		b.Run(fmt.Sprintf("AnthropicText/%d", count), func(b *testing.B) {
			start := &AnthropicStreamEvent{Type: "message_start", Message: &AnthropicResponse{ID: "msg_1"}}
			block := &AnthropicStreamEvent{Type: "content_block_start", ContentBlock: &AnthropicContentBlock{Type: "text"}}
			delta := &AnthropicStreamEvent{Type: "content_block_delta", Delta: &AnthropicDelta{Type: "text_delta", Text: piece}}
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for b.Loop() {
				s := NewAnthropicEventToResponsesState()
				AnthropicEventToResponsesEvents(start, s)
				AnthropicEventToResponsesEvents(block, s)
				for range count {
					AnthropicEventToResponsesEvents(delta, s)
				}
				AnthropicEventToResponsesEvents(&AnthropicStreamEvent{Type: "content_block_stop"}, s)
				AnthropicEventToResponsesEvents(&AnthropicStreamEvent{Type: "message_delta", Delta: &AnthropicDelta{StopReason: "end_turn"}}, s)
				end := AnthropicEventToResponsesEvents(&AnthropicStreamEvent{Type: "message_stop"}, s)
				if end[len(end)-1].Response.Output[0].Content[0].Text != body {
					b.Fatal("wrong terminal text")
				}
			}
		})
		b.Run(fmt.Sprintf("ResponsesArgs/%d", count), func(b *testing.B) {
			item := ResponsesOutput{Type: "function_call", CallID: "call_1", Name: "read"}
			start := &ResponsesStreamEvent{Type: "response.output_item.added", Item: &item}
			prefix := &ResponsesStreamEvent{Type: "response.function_call_arguments.delta", Delta: "{\"text\":\""}
			delta := &ResponsesStreamEvent{Type: "response.function_call_arguments.delta", Delta: piece}
			suffix := &ResponsesStreamEvent{Type: "response.function_call_arguments.delta", Delta: "\"}"}
			done := &ResponsesStreamEvent{Type: "response.function_call_arguments.done", Arguments: prefix.Delta + body + suffix.Delta}
			end := &ResponsesStreamEvent{Type: "response.completed", Response: &ResponsesResponse{Status: "completed"}}
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for b.Loop() {
				s := NewResponsesEventToChatState()
				ResponsesEventToChatChunks(&ResponsesStreamEvent{Type: "response.created"}, s)
				ResponsesEventToChatChunks(start, s)
				ResponsesEventToChatChunks(prefix, s)
				for range count {
					ResponsesEventToChatChunks(delta, s)
				}
				ResponsesEventToChatChunks(suffix, s)
				extra := ResponsesEventToChatChunks(done, s)
				final := ResponsesEventToChatChunks(end, s)
				if len(extra) != 0 || len(final) != 1 || s.OutputIndexToArguments[0] != done.Arguments {
					b.Fatal("wrong completed arguments or repeated deltas")
				}
			}
		})
		b.Run(fmt.Sprintf("ChatDeferredTool/%d", count), func(b *testing.B) {
			chunk := func(name, args string) *ChatCompletionsChunk {
				call := ChatToolCall{ID: "call_1", Function: ChatFunctionCall{Name: name, Arguments: args}}
				return &ChatCompletionsChunk{Choices: []ChatChunkChoice{{Delta: ChatDelta{ToolCalls: []ChatToolCall{call}}}}}
			}
			start, delta, end := chunk("", "{\"text\":\""), chunk("", piece), chunk("read", "\"}")
			want := "{\"text\":\"" + body
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for b.Loop() {
				s := NewChatCompletionsToAnthropicStreamState("model")
				ChatCompletionsChunkToAnthropicEvents(start, s)
				for range count {
					ChatCompletionsChunkToAnthropicEvents(delta, s)
				}
				out := ChatCompletionsChunkToAnthropicEvents(end, s)
				final := FinalizeChatCompletionsAnthropicStream(s)
				if len(out) != 3 || out[1].Delta.PartialJSON != want || out[2].Delta.PartialJSON != "\"}" || final[len(final)-1].Type != "message_stop" {
					b.Fatal("wrong deferred arguments or terminal event")
				}
			}
		})
	}
}
