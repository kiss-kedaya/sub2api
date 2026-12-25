package apicompat

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runInlineThink(deltas ...string) (string, string) {
	var splitter InlineThinkSplitter
	var thinking, text strings.Builder
	collect := func(th, tx string) {
		_, _ = thinking.WriteString(th)
		_, _ = text.WriteString(tx)
	}
	for _, delta := range deltas {
		collect(splitter.Push(delta))
	}
	collect(splitter.Flush())
	return thinking.String(), text.String()
}

func TestInlineThink_SplitsBothTagsAndMismatch(t *testing.T) {
	thinking, text := runInlineThink("<think>a</think>b")
	assert.Equal(t, "a", thinking)
	assert.Equal(t, "b", text)

	thinking, text = runInlineThink("<thinking>a</thinking>b")
	assert.Equal(t, "a", thinking)
	assert.Equal(t, "b", text)

	thinking, text = runInlineThink("<think>a</thinking>b")
	assert.Equal(t, "a", thinking)
	assert.Equal(t, "b", text)
}

func TestInlineThink_EmitsReasoningBeforeCloseTag(t *testing.T) {
	var splitter InlineThinkSplitter
	thinking, text := splitter.Push("<think>")
	assert.Equal(t, "", thinking)
	assert.Equal(t, "", text)
	thinking, text = splitter.Push("step one")
	assert.Equal(t, "step one", thinking)
	assert.Equal(t, "", text)
	thinking, text = splitter.Push(" two</th")
	assert.Equal(t, " two", thinking)
	assert.Equal(t, "", text)
	thinking, text = splitter.Push("ink>done")
	assert.Equal(t, "", thinking)
	assert.Equal(t, "done", text)
}

func TestInlineThink_ChunkIndependent(t *testing.T) {
	response := "  \n<think>\r\nrea\nson\n</think>\r\n\n    return 42\n"
	wantThink, wantText := "rea\nson", "    return 42\n"
	thinking, text := runInlineThink(response)
	assert.Equal(t, wantThink, thinking)
	assert.Equal(t, wantText, text)

	runes := []rune(response)
	for chunkLen := 1; chunkLen < len(runes); chunkLen++ {
		var parts []string
		for i := 0; i < len(runes); i += chunkLen {
			end := i + chunkLen
			if end > len(runes) {
				end = len(runes)
			}
			parts = append(parts, string(runes[i:end]))
		}
		thinking, text = runInlineThink(parts...)
		if thinking != wantThink || text != wantText {
			t.Fatalf("chunk_len %d got (%q,%q)", chunkLen, thinking, text)
		}
	}
}

func TestInlineThink_FlushReleasesHoldback(t *testing.T) {
	thinking, text := runInlineThink("<thi")
	assert.Equal(t, "", thinking)
	assert.Equal(t, "<thi", text)

	thinking, text = runInlineThink("<think>partial</th")
	assert.Equal(t, "partial</th", thinking)
	assert.Equal(t, "", text)

	thinking, text = runInlineThink("<think>a </th", "ree> b</think>c")
	assert.Equal(t, "a </three> b", thinking)
	assert.Equal(t, "c", text)

	thinking, text = runInlineThink("<think>a\n", "\n</th", "ree>b\n", "</think>c")
	assert.Equal(t, "a\n\n</three>b", thinking)
	assert.Equal(t, "c", text)

	thinking, text = runInlineThink("<", "div>hi <think>x</think>")
	assert.Equal(t, "", thinking)
	assert.Equal(t, "<div>hi <think>x</think>", text)

	thinking, text = runInlineThink("\n\n", "hi")
	assert.Equal(t, "", thinking)
	assert.Equal(t, "\n\nhi", text)
}

func TestSplitLeadingThinkBlock(t *testing.T) {
	thinking, answer, ok := splitLeadingThinkBlock(" <thinking>\nrea\nson\n</thinking>\n\n    answer")
	require.True(t, ok)
	assert.Equal(t, "rea\nson", thinking)
	assert.Equal(t, "    answer", answer)

	thinking, answer, ok = splitLeadingThinkBlock("<think>a</thinking>b")
	require.True(t, ok)
	assert.Equal(t, "a", thinking)
	assert.Equal(t, "b", answer)

	_, _, ok = splitLeadingThinkBlock("<think>unclosed")
	assert.False(t, ok)
	_, _, ok = splitLeadingThinkBlock("hi <think>a</think>")
	assert.False(t, ok)
}

func TestStream_InlineThinkingTagNotInBody(t *testing.T) {
	events := collectStreamEvents(t, []string{
		`{"choices":[{"index":0,"delta":{"content":"<thinking>tool call</thinking>\npong"}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
	})
	var thinking, text strings.Builder
	for _, event := range events {
		switch event.Type {
		case "response.reasoning_summary_text.delta":
			_, _ = thinking.WriteString(event.Delta)
			assert.NotContains(t, event.Delta, "thinking>")
		case "response.output_text.delta":
			_, _ = text.WriteString(event.Delta)
			assert.NotContains(t, event.Delta, "thinking>")
		}
	}
	assert.Equal(t, "tool call", thinking.String())
	assert.Equal(t, "pong", text.String())
}

func TestChatCompletionsResponseToResponses_InlineThinkingTag(t *testing.T) {
	resp := &ChatCompletionsResponse{
		Choices: []ChatChoice{{
			Message: ChatMessage{
				Role:    "assistant",
				Content: json.RawMessage("\"<thinking>tool call</thinking>\\npong\""),
			},
		}},
	}
	out := ChatCompletionsResponseToResponses(resp, "deepseek-v4", nil, nil, false, nil)
	require.GreaterOrEqual(t, len(out.Output), 2)
	assert.Equal(t, "reasoning", out.Output[0].Type)
	require.NotEmpty(t, out.Output[0].Summary)
	assert.Equal(t, "tool call", out.Output[0].Summary[0].Text)
	assert.Equal(t, "message", out.Output[1].Type)
	require.NotEmpty(t, out.Output[1].Content)
	assert.Equal(t, "pong", out.Output[1].Content[0].Text)
	assert.NotContains(t, out.Output[1].Content[0].Text, "thinking>")
}

func TestAnthropicStream_InlineThinkingTagNotInBody(t *testing.T) {
	state := NewChatCompletionsToAnthropicStreamState("deepseek-v4")
	payloads := []string{
		`{"choices":[{"index":0,"delta":{"content":"<thinking>tool call</thinking>\npong"}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
	}
	var events []AnthropicStreamEvent
	for _, payload := range payloads {
		var chunk ChatCompletionsChunk
		require.NoError(t, json.Unmarshal([]byte(payload), &chunk))
		events = append(events, ChatCompletionsChunkToAnthropicEvents(&chunk, state)...)
	}
	events = append(events, FinalizeChatCompletionsAnthropicStream(state)...)
	var thinking, text strings.Builder
	for _, event := range events {
		if event.Delta == nil {
			continue
		}
		switch event.Delta.Type {
		case "thinking_delta":
			_, _ = thinking.WriteString(event.Delta.Thinking)
			assert.NotContains(t, event.Delta.Thinking, "thinking>")
		case "text_delta":
			_, _ = text.WriteString(event.Delta.Text)
			assert.NotContains(t, event.Delta.Text, "thinking>")
		}
	}
	assert.Equal(t, "tool call", thinking.String())
	assert.Equal(t, "pong", text.String())
}

func TestResponsesToAnthropic_LocalShellCall(t *testing.T) {
	resp := &ResponsesResponse{
		ID:     "resp_1",
		Status: "completed",
		Output: []ResponsesOutput{{
			Type:      "local_shell_call",
			CallID:    "call_sh",
			Name:      "local_shell",
			Arguments: `{"command":["pwd"]}`,
		}},
	}
	out := ResponsesToAnthropic(resp, "gpt-5.4")
	require.Len(t, out.Content, 1)
	assert.Equal(t, "tool_use", out.Content[0].Type)
	assert.Equal(t, "local_shell", out.Content[0].Name)
	assert.Equal(t, "call_sh", out.Content[0].ID)
	assert.JSONEq(t, `{"command":["pwd"]}`, string(out.Content[0].Input))
	require.NotNil(t, out.StopReason)
	assert.Equal(t, "tool_use", *out.StopReason)
}

func TestResponsesEventToAnthropic_LocalShellCallCarriesAction(t *testing.T) {
	state := NewResponsesEventToAnthropicState()
	incoming := []ResponsesStreamEvent{
		{Type: "response.output_item.added", OutputIndex: 0, Item: &ResponsesOutput{Type: "local_shell_call", CallID: "call_sh", Name: "local_shell"}},
		{Type: "response.output_item.done", OutputIndex: 0, Item: &ResponsesOutput{Type: "local_shell_call", CallID: "call_sh", Name: "local_shell", Arguments: `{"command":["pwd"]}`, Status: "completed"}},
	}
	var sawName, sawArgs bool
	for _, evt := range incoming {
		for _, out := range ResponsesEventToAnthropicEvents(&evt, state) {
			if out.ContentBlock != nil && out.ContentBlock.Type == "tool_use" {
				assert.Equal(t, "local_shell", out.ContentBlock.Name)
				sawName = true
			}
			if out.Delta != nil && out.Delta.Type == "input_json_delta" {
				assert.JSONEq(t, `{"command":["pwd"]}`, out.Delta.PartialJSON)
				sawArgs = true
			}
		}
	}
	assert.True(t, sawName)
	assert.True(t, sawArgs)
}

func TestChatCompletionsResponseToAnthropic_TruncatedLeadingThinkRoutedToThinking(t *testing.T) {
	t.Run("finish_reason=length routes unclosed leading think block into thinking", func(t *testing.T) {
		resp := &ChatCompletionsResponse{
			ID:    "chatcmpl-trunc-think",
			Model: "deepseek-v4.1-flash",
			Choices: []ChatChoice{{
				Index: 0,
				Message: ChatMessage{
					Role:    "assistant",
					Content: json.RawMessage(`"<think>\npartial reasoning cut off by max_tokens"`),
				},
				FinishReason: "length",
			}},
		}
		out := ChatCompletionsResponseToAnthropic(resp, "deepseek-v4.1-flash")
		require.Equal(t, "max_tokens", AnthropicStopReasonString(out.StopReason))
		require.Len(t, out.Content, 2)
		assert.Equal(t, "thinking", out.Content[0].Type)
		assert.Equal(t, "partial reasoning cut off by max_tokens", out.Content[0].Thinking)
		assert.Equal(t, "text", out.Content[1].Type)
		assert.Equal(t, "", out.Content[1].Text)
	})

	t.Run("finish_reason=stop keeps unclosed literal think tag intact in text", func(t *testing.T) {
		resp := &ChatCompletionsResponse{
			ID:    "chatcmpl-stop-literal",
			Model: "gpt-5.4",
			Choices: []ChatChoice{{
				Index: 0,
				Message: ChatMessage{
					Role:    "assistant",
					Content: json.RawMessage(`"<think>unclosed literal"`),
				},
				FinishReason: "stop",
			}},
		}
		out := ChatCompletionsResponseToAnthropic(resp, "gpt-5.4")
		require.Equal(t, "end_turn", AnthropicStopReasonString(out.StopReason))
		require.Len(t, out.Content, 1)
		assert.Equal(t, "text", out.Content[0].Type)
		assert.Equal(t, "<think>unclosed literal", out.Content[0].Text)
	})

	t.Run("non-leading unclosed think tag stays in text even on finish_reason=length", func(t *testing.T) {
		resp := &ChatCompletionsResponse{
			ID:    "chatcmpl-nonleading",
			Model: "gpt-5.4",
			Choices: []ChatChoice{{
				Index: 0,
				Message: ChatMessage{
					Role:    "assistant",
					Content: json.RawMessage(`"prefix <think>unclosed"`),
				},
				FinishReason: "length",
			}},
		}
		out := ChatCompletionsResponseToAnthropic(resp, "gpt-5.4")
		require.Len(t, out.Content, 1)
		assert.Equal(t, "text", out.Content[0].Type)
		assert.Equal(t, "prefix <think>unclosed", out.Content[0].Text)
	})
}

func TestBufferedResponseAccumulator_SplitsReasoningContentAndSummary(t *testing.T) {
	t.Run("reasoning_text.delta populates Content so RequireReasoningContent preserves thinking", func(t *testing.T) {
		acc := NewBufferedResponseAccumulator()
		acc.ProcessEvent(&ResponsesStreamEvent{Type: "response.reasoning_text.delta", Delta: "step 1 "})
		acc.ProcessEvent(&ResponsesStreamEvent{Type: "response.reasoning_text.delta", Delta: "step 2"})
		acc.ProcessEvent(&ResponsesStreamEvent{Type: "response.output_text.delta", Delta: "answer"})

		resp := &ResponsesResponse{ID: "resp_1", Status: "completed"}
		acc.SupplementResponseOutput(resp)
		require.Len(t, resp.Output, 2)
		assert.Equal(t, "reasoning", resp.Output[0].Type)
		require.Len(t, resp.Output[0].Content, 1)
		assert.Equal(t, "reasoning_text", resp.Output[0].Content[0].Type)
		assert.Equal(t, "step 1 step 2", resp.Output[0].Content[0].Text)
		assert.Empty(t, resp.Output[0].Summary)

		cc := ResponsesToChatCompletionsWithOptions(resp, "deepseek-v4.1-flash", true)
		require.Len(t, cc.Choices, 1)
		assert.Equal(t, "step 1 step 2", cc.Choices[0].Message.ReasoningContent)

		anth := ResponsesToAnthropicWithOptions(resp, "deepseek-v4.1-flash", true)
		require.Len(t, anth.Content, 2)
		assert.Equal(t, "thinking", anth.Content[0].Type)
		assert.Equal(t, "step 1 step 2", anth.Content[0].Thinking)
		assert.Equal(t, "answer", anth.Content[1].Text)
	})

	t.Run("reasoning_summary_text.delta never fabricates reasoning_text Content", func(t *testing.T) {
		acc := NewBufferedResponseAccumulator()
		acc.ProcessEvent(&ResponsesStreamEvent{Type: "response.reasoning_summary_text.delta", Delta: "display summary"})
		acc.ProcessEvent(&ResponsesStreamEvent{Type: "response.output_text.delta", Delta: "answer"})

		resp := &ResponsesResponse{ID: "resp_2", Status: "completed"}
		acc.SupplementResponseOutput(resp)
		require.Len(t, resp.Output, 2)
		assert.Equal(t, "reasoning", resp.Output[0].Type)
		assert.Empty(t, resp.Output[0].Content, "summary deltas must never be fabricated into reasoning_text Content")
		require.Len(t, resp.Output[0].Summary, 1)
		assert.Equal(t, "display summary", resp.Output[0].Summary[0].Text)

		// DeepSeek RequireReasoningContent=true must not replay display summary as CoT.
		ccStrict := ResponsesToChatCompletionsWithOptions(resp, "deepseek-v4.1-flash", true)
		assert.Equal(t, "", ccStrict.Choices[0].Message.ReasoningContent)

		anthStrict := ResponsesToAnthropicWithOptions(resp, "deepseek-v4.1-flash", true)
		require.Len(t, anthStrict.Content, 1)
		assert.Equal(t, "text", anthStrict.Content[0].Type)

		// Non-strict targets still surface the display summary.
		ccRelaxed := ResponsesToChatCompletionsWithOptions(resp, "gpt-5.4", false)
		assert.Equal(t, "display summary", ccRelaxed.Choices[0].Message.ReasoningContent)
	})

	t.Run("mixed reasoning_text and summary deltas stay independent", func(t *testing.T) {
		acc := NewBufferedResponseAccumulator()
		acc.ProcessEvent(&ResponsesStreamEvent{Type: "response.reasoning_text.delta", Delta: "raw cot"})
		acc.ProcessEvent(&ResponsesStreamEvent{Type: "response.reasoning_summary_text.delta", Delta: "short sum"})

		out := acc.BuildOutput()
		require.Len(t, out, 1)
		require.Len(t, out[0].Content, 1)
		require.Len(t, out[0].Summary, 1)
		assert.Equal(t, "raw cot", out[0].Content[0].Text)
		assert.Equal(t, "short sum", out[0].Summary[0].Text)
	})
}
