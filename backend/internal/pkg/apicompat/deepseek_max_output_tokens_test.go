package apicompat

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResponsesToChatCompletions_UseMaxTokensOption(t *testing.T) {
	limit := 32
	req := &ResponsesRequest{
		Model:           "deepseek-flash",
		Input:           json.RawMessage(`"Write a long essay."`),
		MaxOutputTokens: &limit,
	}

	t.Run("UseMaxTokens maps max_output_tokens to max_tokens", func(t *testing.T) {
		chatReq, err := ResponsesToChatCompletionsRequestWithOptions(req, &ResponsesToChatOptions{
			UseMaxTokens: true,
		})
		require.NoError(t, err)
		require.NotNil(t, chatReq.MaxTokens)
		require.Equal(t, 32, *chatReq.MaxTokens)
		require.Nil(t, chatReq.MaxCompletionTokens)

		raw, err := json.Marshal(chatReq)
		require.NoError(t, err)
		var decoded map[string]any
		require.NoError(t, json.Unmarshal(raw, &decoded))
		require.EqualValues(t, 32, decoded["max_tokens"])
		_, hasMCT := decoded["max_completion_tokens"]
		require.False(t, hasMCT)
	})

	t.Run("default keeps max_completion_tokens for OpenAI-compatible upstreams", func(t *testing.T) {
		chatReq, err := ResponsesToChatCompletionsRequestWithOptions(req, nil)
		require.NoError(t, err)
		require.Nil(t, chatReq.MaxTokens)
		require.NotNil(t, chatReq.MaxCompletionTokens)
		require.Equal(t, 32, *chatReq.MaxCompletionTokens)
	})
}

func TestChatCompletionsToResponses_LengthMapsToIncomplete(t *testing.T) {
	t.Run("non-stream finish_reason length maps to incomplete max_output_tokens", func(t *testing.T) {
		ccResp := &ChatCompletionsResponse{
			ID:      "chatcmpl_ds_len",
			Created: 1797300000,
			Model:   "deepseek-flash",
			Choices: []ChatChoice{{
				Index:        0,
				Message:      ChatMessage{Role: "assistant", Content: json.RawMessage(`"partial text"`), ReasoningContent: "step 1"},
				FinishReason: "length",
			}},
			Usage: &ChatUsage{PromptTokens: 20, CompletionTokens: 32, TotalTokens: 52},
		}
		out := ChatCompletionsResponseToResponses(ccResp, "deepseek-v4.1-flash-1214", nil, nil, false, nil)
		require.Equal(t, "incomplete", out.Status)
		require.NotNil(t, out.IncompleteDetails)
		require.Equal(t, "max_output_tokens", out.IncompleteDetails.Reason)
		require.NotNil(t, out.Usage)
		require.Equal(t, 32, out.Usage.OutputTokens)
	})

	t.Run("stream finish_reason length with trailing usage chunk emits response.incomplete", func(t *testing.T) {
		state := NewChatCompletionsToResponsesStreamState("deepseek-v4.1-flash-1214")
		reasoning := "thinking step 1"
		lengthReason := "length"
		_ = ChatCompletionsChunkToResponsesEvents(&ChatCompletionsChunk{
			ID:    "chatcmpl_ds_stream_len",
			Model: "deepseek-flash",
			Choices: []ChatChunkChoice{{
				Index: 0,
				Delta: ChatDelta{ReasoningContent: &reasoning},
			}},
		}, state)
		_ = ChatCompletionsChunkToResponsesEvents(&ChatCompletionsChunk{
			ID:    "chatcmpl_ds_stream_len",
			Model: "deepseek-flash",
			Choices: []ChatChunkChoice{{
				Index:        0,
				Delta:        ChatDelta{},
				FinishReason: &lengthReason,
			}},
		}, state)
		// Trailing usage-only chunk (empty choices) must not clear FinishReason.
		_ = ChatCompletionsChunkToResponsesEvents(&ChatCompletionsChunk{
			ID:    "chatcmpl_ds_stream_len",
			Model: "deepseek-flash",
			Usage: &ChatUsage{PromptTokens: 20, CompletionTokens: 32, TotalTokens: 52},
		}, state)

		finalEvents := FinalizeChatCompletionsResponsesStream(state)
		require.NotEmpty(t, finalEvents)
		last := finalEvents[len(finalEvents)-1]
		require.Equal(t, "response.incomplete", last.Type)
		require.NotNil(t, last.Response)
		require.Equal(t, "incomplete", last.Response.Status)
		require.NotNil(t, last.Response.IncompleteDetails)
		require.Equal(t, "max_output_tokens", last.Response.IncompleteDetails.Reason)
		require.NotNil(t, last.Response.Usage)
		require.Equal(t, 32, last.Response.Usage.OutputTokens)
	})
}
