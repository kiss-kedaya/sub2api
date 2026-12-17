package apicompat

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestChatStreamTerminalIdentity(t *testing.T) {
	for _, tc := range []struct {
		name   string
		chunks []string
		want   []string
	}{
		{"reasoning and tool", []string{
			`{"choices":[{"delta":{"reasoning_content":"plan"}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"name":"read","arguments":"{}"}}]}}]}`,
		}, []string{"reasoning", "function_call"}},
		{"sparse and reordered", []string{
			`{"choices":[{"delta":{"tool_calls":[{"index":8,"id":"call_a","function":{"name":"read","arguments":"{"}}]}}]}`,
			`{"choices":[{"delta":{"content":"progress"}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":2,"id":"call_b","function":{"name":"list","arguments":"{}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":8,"function":{"arguments":"}"}}]},"finish_reason":"length"}]}`,
		}, []string{"function_call", "message", "function_call"}},
		{"indexless replay", []string{
			`{"choices":[{"delta":{"tool_calls":[{"id":"call_a","function":{"name":"read","arguments":"{}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"id":"call_b","function":{"name":"list","arguments":"{}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"id":"call_a","function":{"name":"read","arguments":"{}"}}]}}]}`,
		}, []string{"function_call", "function_call"}},
		{"sparse then indexless", []string{
			`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_a","function":{"name":"read","arguments":"{"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"function":{"arguments":"}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"id":"call_b","function":{"name":"list","arguments":"{}"}}]}}]}`,
		}, []string{"function_call", "function_call"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := NewChatCompletionsToResponsesStreamState("model")
			events := feedChatChunks(t, state, tc.chunks)
			require.NoError(t, state.ValidateToolCallArguments())
			events = append(events, FinalizeChatCompletionsResponsesStream(state)...)
			require.Empty(t, FinalizeChatCompletionsResponsesStream(state))
			last := events[len(events)-1]
			require.NotNil(t, last.Response)
			output := last.Response.Output
			require.Len(t, output, len(tc.want))
			added, done := map[int]string{}, map[int]string{}
			for _, event := range events {
				switch event.Type {
				case "response.output_item.added":
					added[event.OutputIndex] = event.Item.ID
				case "response.output_item.done":
					done[event.OutputIndex] = event.Item.ID
				}
			}
			require.Len(t, added, len(tc.want))
			require.Equal(t, added, done)
			for i, kind := range tc.want {
				require.Equal(t, kind, output[i].Type)
				require.NotEmpty(t, added[i])
				require.Equal(t, added[i], output[i].ID)
				if kind == "function_call" {
					require.Equal(t, "{}", output[i].Arguments)
				}
			}
		})
	}
}

func TestChatStreamParallelToolPrefixes(t *testing.T) {
	events := collectStreamEvents(t, []string{
		`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_a","function":{"name":"read","arguments":"{\"x\":"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_b","function":{"name":"read","arguments":"{\"x\":"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"2}"}}]}}]}`,
	})
	args := map[string]string{}
	for _, event := range events {
		if event.Type == "response.function_call_arguments.delta" {
			args[event.CallID] += event.Delta
		}
	}
	require.Equal(t, map[string]string{"call_a": `{"x":2}`, "call_b": `{"x":1}`}, args)
	require.Len(t, doneFunctionCalls(events), 2)
}

func TestChatStreamLateNameDuplicateClosesAnnouncedItem(t *testing.T) {
	state := NewChatCompletionsToResponsesStreamState("model")
	state.FunctionTools = map[string]bool{"read": true}
	events := feedChatChunks(t, state, []string{
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"name":"read","arguments":"{\"x\":1}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_b","function":{"arguments":"{\"x\":1}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"name":"read"}}]}}]}`,
	})
	events = append(events, FinalizeChatCompletionsResponsesStream(state)...)
	var added, done []string
	for _, event := range events {
		switch event.Type {
		case "response.output_item.added":
			if event.Item != nil && event.Item.Type == "function_call" {
				added = append(added, event.Item.CallID)
			}
		case "response.output_item.done":
			if event.Item != nil && event.Item.Type == "function_call" {
				done = append(done, event.Item.CallID)
			}
		}
	}
	require.Equal(t, []string{"call_a", "call_b"}, added)
	require.Equal(t, added, done)
	last := events[len(events)-1]
	require.NotNil(t, last.Response)
	require.Len(t, last.Response.Output, 2)
	require.Equal(t, "call_b", last.Response.Output[1].CallID)
}

// Time conversion and finalization, not HTTP, token generation or SSE decoding.
func BenchmarkChatStreamCustomTool(b *testing.B) {
	const piece = "0123456789abcdef0123456789abcdef"
	idx := 0
	fragment := func(id, name, args string) *ChatCompletionsChunk {
		call := ChatToolCall{Index: &idx, ID: id, Function: ChatFunctionCall{Name: name, Arguments: args}}
		return &ChatCompletionsChunk{Choices: []ChatChunkChoice{{Delta: ChatDelta{ToolCalls: []ChatToolCall{call}}}}}
	}
	start, delta, end := fragment("call_a", "write", `{"input":"`), fragment("", "", piece), fragment("", "", `"}`)
	for _, count := range []int{8, 1024, 8192} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			want := strings.Repeat(piece, count)
			b.ReportAllocs()
			b.SetBytes(int64(len(want)))
			for b.Loop() {
				state := NewChatCompletionsToResponsesStreamState("model")
				state.CustomTools = map[string]bool{"write": true}
				ChatCompletionsChunkToResponsesEvents(start, state)
				for range count {
					ChatCompletionsChunkToResponsesEvents(delta, state)
				}
				ChatCompletionsChunkToResponsesEvents(end, state)
				events := FinalizeChatCompletionsResponsesStream(state)
				output := events[len(events)-1].Response.Output
				if len(output) != 1 || output[0].Input != want {
					b.Fatal("incorrect tool input")
				}
			}
		})
	}
}
