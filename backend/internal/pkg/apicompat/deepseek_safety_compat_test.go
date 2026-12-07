//go:build unit

package apicompat

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDeepSeekSafetyCheckRequestGateAcrossAllBridges(t *testing.T) {
	safetyRaw := json.RawMessage(`{"level":"high"}`)

	t.Run("AnthropicToResponses forwards safety_check only when opt-in", func(t *testing.T) {
		req := &AnthropicRequest{
			Model:       "deepseek-v4.1-flash",
			MaxTokens:   128,
			Messages:    []AnthropicMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
			SafetyCheck: safetyRaw,
		}
		strictOut, err := AnthropicToResponses(req)
		require.NoError(t, err)
		require.Empty(t, strictOut.SafetyCheck)

		dsOut, err := AnthropicToResponsesWithOptions(req, &AnthropicToResponsesOptions{PreserveSafetyCheck: true})
		require.NoError(t, err)
		require.JSONEq(t, `{"level":"high"}`, string(dsOut.SafetyCheck))
	})

	t.Run("AnthropicToChatCompletions forwards safety_check only when opt-in", func(t *testing.T) {
		req := &AnthropicRequest{
			Model:       "deepseek-v4.1-flash",
			MaxTokens:   128,
			Messages:    []AnthropicMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
			SafetyCheck: safetyRaw,
		}
		strictOut, err := AnthropicToChatCompletionsRequest(req)
		require.NoError(t, err)
		require.Empty(t, strictOut.SafetyCheck)

		dsOut, err := AnthropicToChatCompletionsRequestWithOptions(req, &AnthropicToChatCompletionsOptions{PreserveSafetyCheck: true})
		require.NoError(t, err)
		require.JSONEq(t, `{"level":"high"}`, string(dsOut.SafetyCheck))
	})

	t.Run("ChatCompletionsToResponses and ChatCompletionsToAnthropic gate safety_check", func(t *testing.T) {
		req := &ChatCompletionsRequest{
			Model:       "deepseek-v4.1-flash",
			Messages:    []ChatMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
			SafetyCheck: safetyRaw,
		}
		strictResp, err := ChatCompletionsToResponses(req)
		require.NoError(t, err)
		require.Empty(t, strictResp.SafetyCheck)

		dsResp, err := ChatCompletionsToResponsesWithOptions(req, &ChatCompletionsToResponsesOptions{PreserveSafetyCheck: true})
		require.NoError(t, err)
		require.JSONEq(t, `{"level":"high"}`, string(dsResp.SafetyCheck))

		strictAnth, err := ChatCompletionsToAnthropicRequest(req)
		require.NoError(t, err)
		require.Empty(t, strictAnth.SafetyCheck)

		dsAnth, err := ChatCompletionsToAnthropicRequestWithOptions(req, &ChatCompletionsToResponsesOptions{PreserveSafetyCheck: true})
		require.NoError(t, err)
		require.JSONEq(t, `{"level":"high"}`, string(dsAnth.SafetyCheck))
	})

	t.Run("ResponsesToChatCompletions gates safety_check", func(t *testing.T) {
		req := &ResponsesRequest{
			Model:       "deepseek-v4.1-flash",
			Input:       json.RawMessage(`"hi"`),
			SafetyCheck: safetyRaw,
		}
		strictOut, err := ResponsesToChatCompletionsRequest(req)
		require.NoError(t, err)
		require.Empty(t, strictOut.SafetyCheck)

		dsOut, err := ResponsesToChatCompletionsRequestWithOptions(req, &ResponsesToChatOptions{PreserveSafetyCheck: true})
		require.NoError(t, err)
		require.JSONEq(t, `{"level":"high"}`, string(dsOut.SafetyCheck))
	})

	t.Run("ResponsesToAnthropic gates safety_check and blocks strict default passthrough", func(t *testing.T) {
		rawBody := []byte(`{"model":"claude-sonnet-4-5","input":"hi","safety_check":{"level":"high"}}`)
		var req ResponsesRequest
		require.NoError(t, json.Unmarshal(rawBody, &req))

		strictOut, strictFields, err := ResponsesToAnthropicRequestWithPassthrough(&req, rawBody, nil)
		require.NoError(t, err)
		require.Empty(t, strictOut.SafetyCheck)
		_, leaked := strictFields["safety_check"]
		require.False(t, leaked, "strict official Anthropic must never receive safety_check")

		dsOut, dsFields, err := ResponsesToAnthropicRequestWithPassthrough(&req, rawBody, &ResponsesToAnthropicOptions{PreserveSafetyCheck: true})
		require.NoError(t, err)
		require.JSONEq(t, `{"level":"high"}`, string(dsOut.SafetyCheck))
		_, dup := dsFields["safety_check"]
		require.False(t, dup, "converted safety_check must not be duplicated in passthrough fields")

		ptOut, _, err := ResponsesToAnthropicRequestWithPassthrough(&req, rawBody, &ResponsesToAnthropicOptions{PassthroughUnmappedFields: true})
		require.NoError(t, err)
		require.JSONEq(t, `{"level":"high"}`, string(ptOut.SafetyCheck))
	})
}

func TestDeepSeekSafetyRefusalAndSafetyTokensMatrix(t *testing.T) {
	const imageRefusal = "The following images were blocked by content moderation: messages.1.content.0"

	t.Run("Responses -> Anthropic non-streaming & streaming refusal + safety_tokens", func(t *testing.T) {
		resp := &ResponsesResponse{
			ID:                "resp_ds_1",
			Object:            "response",
			Model:             "deepseek-v4.1-flash",
			Status:            "incomplete",
			IncompleteDetails: &ResponsesIncompleteDetails{Reason: "content_filter"},
			Output: []ResponsesOutput{{
				Type:    "message",
				Role:    "assistant",
				Content: []ResponsesContentPart{{Type: "refusal", Refusal: imageRefusal}},
			}},
			Usage: &ResponsesUsage{
				InputTokens:         120,
				OutputTokens:        45,
				TotalTokens:         165,
				OutputTokensDetails: &ResponsesOutputTokensDetails{ReasoningTokens: 10, SafetyTokens: 15},
			},
		}
		anth := ResponsesToAnthropic(resp, "deepseek-v4.1-flash")
		require.Equal(t, "refusal", AnthropicStopReasonString(anth.StopReason))
		require.NotNil(t, anth.StopDetails)
		require.Equal(t, "refusal", anth.StopDetails.Type)
		require.Nil(t, anth.StopDetails.Category)
		require.NotNil(t, anth.StopDetails.Explanation)
		require.Equal(t, imageRefusal, *anth.StopDetails.Explanation)
		require.True(t, containsAnthropicTextBlock(anth.Content))
		require.NotNil(t, anth.Usage.OutputTokensDetails)
		require.Equal(t, 15, anth.Usage.OutputTokensDetails.SafetyTokens)
		// Wire JSON must serialize category: null explicitly.
		wire, err := json.Marshal(anth.StopDetails)
		require.NoError(t, err)
		require.JSONEq(t, `{"type":"refusal","category":null,"explanation":"The following images were blocked by content moderation: messages.1.content.0"}`, string(wire))

		// Streaming without prior text block emits empty text block before message_delta.
		st := NewResponsesEventToAnthropicState()
		ev1 := ResponsesEventToAnthropicEvents(&ResponsesStreamEvent{
			Type:     "response.created",
			Response: &ResponsesResponse{ID: "resp_ds_stream", Model: "deepseek-v4.1-flash", Status: "in_progress"},
		}, st)
		require.Len(t, ev1, 1)
		ev2 := ResponsesEventToAnthropicEvents(&ResponsesStreamEvent{
			Type:  "response.refusal.delta",
			Delta: imageRefusal,
		}, st)
		require.Empty(t, ev2)
		ev3 := ResponsesEventToAnthropicEvents(&ResponsesStreamEvent{
			Type: "response.incomplete",
			Response: &ResponsesResponse{
				ID:                "resp_ds_stream",
				Model:             "deepseek-v4.1-flash",
				Status:            "incomplete",
				IncompleteDetails: &ResponsesIncompleteDetails{Reason: "content_filter"},
				Output:            []ResponsesOutput{},
				Usage: &ResponsesUsage{
					InputTokens:         100,
					OutputTokens:        30,
					OutputTokensDetails: &ResponsesOutputTokensDetails{SafetyTokens: 12},
				},
			},
		}, st)
		// Expect empty text content_block_start, content_block_stop, message_delta, message_stop.
		require.Len(t, ev3, 4)
		require.Equal(t, "content_block_start", ev3[0].Type)
		require.Equal(t, "text", ev3[0].ContentBlock.Type)
		require.Equal(t, "", ev3[0].ContentBlock.Text)
		require.Equal(t, "content_block_stop", ev3[1].Type)
		require.Equal(t, "message_delta", ev3[2].Type)
		require.Equal(t, "refusal", ev3[2].Delta.StopReason)
		require.NotNil(t, ev3[2].Delta.StopDetails)
		require.Equal(t, imageRefusal, *ev3[2].Delta.StopDetails.Explanation)
		require.NotNil(t, ev3[2].Usage.OutputTokensDetails)
		require.Equal(t, 12, ev3[2].Usage.OutputTokensDetails.SafetyTokens)
		require.Equal(t, "message_stop", ev3[3].Type)
	})

	t.Run("Chat -> Anthropic non-streaming & streaming refusal + safety_tokens", func(t *testing.T) {
		ccResp := &ChatCompletionsResponse{
			ID:    "chatcmpl-ds-refusal",
			Model: "deepseek-v4.1-flash",
			Choices: []ChatChoice{{
				Index:        0,
				Message:      ChatMessage{Role: "assistant", Content: json.RawMessage(`""`), Refusal: imageRefusal},
				FinishReason: "content_filter",
			}},
			Usage: &ChatUsage{
				PromptTokens:            80,
				CompletionTokens:        25,
				TotalTokens:             105,
				CompletionTokensDetails: &ChatTokenDetails{ReasoningTokens: 5, SafetyTokens: 9},
			},
		}
		anth := ChatCompletionsResponseToAnthropic(ccResp, "deepseek-v4.1-flash")
		require.Equal(t, "refusal", AnthropicStopReasonString(anth.StopReason))
		require.NotNil(t, anth.StopDetails)
		require.NotNil(t, anth.StopDetails.Explanation)
		require.Equal(t, imageRefusal, *anth.StopDetails.Explanation)
		require.NotNil(t, anth.Usage.OutputTokensDetails)
		require.Equal(t, 9, anth.Usage.OutputTokensDetails.SafetyTokens)

		// Streaming
		st := NewChatCompletionsToAnthropicStreamState("deepseek-v4.1-flash")
		refDelta := imageRefusal
		cf := "content_filter"
		_ = ChatCompletionsChunkToAnthropicEvents(&ChatCompletionsChunk{
			ID:      "chatcmpl-ds-stream",
			Model:   "deepseek-v4.1-flash",
			Choices: []ChatChunkChoice{{Index: 0, Delta: ChatDelta{Refusal: &refDelta}, FinishReason: &cf}},
			Usage: &ChatUsage{
				PromptTokens:            80,
				CompletionTokens:        25,
				CompletionTokensDetails: &ChatTokenDetails{SafetyTokens: 9},
			},
		}, st)
		final := FinalizeChatCompletionsAnthropicStream(st)
		// Empty text block start+stop, message_delta, message_stop
		require.Len(t, final, 4)
		require.Equal(t, "content_block_start", final[0].Type)
		require.Equal(t, "content_block_stop", final[1].Type)
		require.Equal(t, "message_delta", final[2].Type)
		require.Equal(t, "refusal", final[2].Delta.StopReason)
		require.NotNil(t, final[2].Delta.StopDetails)
		require.Equal(t, imageRefusal, *final[2].Delta.StopDetails.Explanation)
		require.NotNil(t, final[2].Usage.OutputTokensDetails)
		require.Equal(t, 9, final[2].Usage.OutputTokensDetails.SafetyTokens)
	})

	t.Run("Anthropic -> Responses non-streaming & streaming refusal preserves tools and avoids forged output_text", func(t *testing.T) {
		exp := imageRefusal
		anthNoExp := &AnthropicResponse{
			ID:          "msg_ds_1",
			Type:        "message",
			Role:        "assistant",
			Model:       "deepseek-v4.1-flash",
			Content:     []AnthropicContentBlock{{Type: "thinking", Thinking: "secret"}, {Type: "text", Text: ""}},
			StopReason:  AnthropicStopReasonPtr("refusal"),
			StopDetails: &AnthropicStopDetails{Type: "refusal", Category: nil, Explanation: nil},
			Usage: AnthropicUsage{
				InputTokens:         50,
				OutputTokens:        20,
				OutputTokensDetails: &AnthropicOutputTokensDetails{ThinkingTokens: 4, SafetyTokens: 11},
			},
		}
		resNoExp := AnthropicToResponsesResponse(anthNoExp)
		require.Equal(t, "incomplete", resNoExp.Status)
		require.NotNil(t, resNoExp.IncompleteDetails)
		require.Equal(t, "content_filter", resNoExp.IncompleteDetails.Reason)
		require.Empty(t, resNoExp.Output, "must not forge empty output_text on refusal")
		require.NotNil(t, resNoExp.Output, "output must serialize as [] not null")
		require.NotNil(t, resNoExp.Usage.OutputTokensDetails)
		require.Equal(t, 11, resNoExp.Usage.OutputTokensDetails.SafetyTokens)

		anthWithExpAndTool := &AnthropicResponse{
			ID:    "msg_ds_2",
			Type:  "message",
			Role:  "assistant",
			Model: "deepseek-v4.1-flash",
			Content: []AnthropicContentBlock{
				{Type: "server_tool_use", ID: "srv_1", Name: "web_search", Input: json.RawMessage(`{"query":"test"}`)},
				{Type: "text", Text: ""},
			},
			StopReason:  AnthropicStopReasonPtr("refusal"),
			StopDetails: &AnthropicStopDetails{Type: "refusal", Category: nil, Explanation: &exp},
			Usage:       AnthropicUsage{InputTokens: 50, OutputTokens: 20},
		}
		resWithExp := AnthropicToResponsesResponse(anthWithExpAndTool)
		require.Equal(t, "incomplete", resWithExp.Status)
		require.Equal(t, "content_filter", resWithExp.IncompleteDetails.Reason)
		require.Len(t, resWithExp.Output, 2)
		require.Equal(t, "web_search_call", resWithExp.Output[0].Type)
		require.Equal(t, "message", resWithExp.Output[1].Type)
		require.Len(t, resWithExp.Output[1].Content, 1)
		require.Equal(t, "refusal", resWithExp.Output[1].Content[0].Type)
		require.Equal(t, imageRefusal, resWithExp.Output[1].Content[0].Refusal)

		// Streaming Anthropic -> Responses
		st := NewAnthropicEventToResponsesState()
		_ = AnthropicEventToResponsesEvents(&AnthropicStreamEvent{
			Type:    "message_start",
			Message: &AnthropicResponse{ID: "msg_stream_1", Model: "deepseek-v4.1-flash", Usage: AnthropicUsage{InputTokens: 60}},
		}, st)
		_ = AnthropicEventToResponsesEvents(&AnthropicStreamEvent{
			Type:         "content_block_start",
			ContentBlock: &AnthropicContentBlock{Type: "text", Text: ""},
		}, st)
		_ = AnthropicEventToResponsesEvents(&AnthropicStreamEvent{
			Type:  "content_block_delta",
			Delta: &AnthropicDelta{Type: "text_delta", Text: "should be cleared"},
		}, st)
		_ = AnthropicEventToResponsesEvents(&AnthropicStreamEvent{Type: "content_block_stop"}, st)
		_ = AnthropicEventToResponsesEvents(&AnthropicStreamEvent{
			Type:  "message_delta",
			Delta: &AnthropicDelta{StopReason: "refusal", StopDetails: &AnthropicStopDetails{Type: "refusal", Explanation: &exp}},
			Usage: &AnthropicUsage{OutputTokens: 22, OutputTokensDetails: &AnthropicOutputTokensDetails{SafetyTokens: 8}},
		}, st)
		stopEvts := AnthropicEventToResponsesEvents(&AnthropicStreamEvent{Type: "message_stop"}, st)
		terminal := stopEvts[len(stopEvts)-1]
		require.Equal(t, "response.incomplete", terminal.Type)
		require.Equal(t, "incomplete", terminal.Response.Status)
		require.Equal(t, "content_filter", terminal.Response.IncompleteDetails.Reason)
		require.Len(t, terminal.Response.Output, 1)
		require.Equal(t, "refusal", terminal.Response.Output[0].Content[0].Type)
		require.Equal(t, imageRefusal, terminal.Response.Output[0].Content[0].Refusal)
		require.NotNil(t, terminal.Response.Usage.OutputTokensDetails)
		require.Equal(t, 8, terminal.Response.Usage.OutputTokensDetails.SafetyTokens)
	})

	t.Run("Chat -> Responses non-streaming & streaming content_filter + refusal + safety_tokens", func(t *testing.T) {
		ccResp := &ChatCompletionsResponse{
			ID:    "chatcmpl-ds-2",
			Model: "deepseek-v4.1-flash",
			Choices: []ChatChoice{{
				Message:      ChatMessage{Role: "assistant", Content: json.RawMessage(`""`), Refusal: imageRefusal},
				FinishReason: "content_filter",
			}},
			Usage: &ChatUsage{
				PromptTokens:            40,
				CompletionTokens:        18,
				CompletionTokensDetails: &ChatTokenDetails{SafetyTokens: 7},
			},
		}
		res := ChatCompletionsResponseToResponses(ccResp, "deepseek-v4.1-flash", nil, nil, false, nil)
		require.Equal(t, "incomplete", res.Status)
		require.Equal(t, "content_filter", res.IncompleteDetails.Reason)
		require.Len(t, res.Output, 1)
		require.Equal(t, "refusal", res.Output[0].Content[0].Type)
		require.Equal(t, imageRefusal, res.Output[0].Content[0].Refusal)
		require.NotNil(t, res.Usage.OutputTokensDetails)
		require.Equal(t, 7, res.Usage.OutputTokensDetails.SafetyTokens)

		// Without refusal text -> empty output [] (no forged empty output_text)
		ccEmpty := &ChatCompletionsResponse{
			ID:    "chatcmpl-ds-3",
			Model: "deepseek-v4.1-flash",
			Choices: []ChatChoice{{
				Message:      ChatMessage{Role: "assistant", Content: json.RawMessage(`""`)},
				FinishReason: "content_filter",
			}},
		}
		resEmpty := ChatCompletionsResponseToResponses(ccEmpty, "deepseek-v4.1-flash", nil, nil, false, nil)
		require.Equal(t, "incomplete", resEmpty.Status)
		require.Equal(t, "content_filter", resEmpty.IncompleteDetails.Reason)
		require.Empty(t, resEmpty.Output)

		// Streaming Chat -> Responses
		st := NewChatCompletionsToResponsesStreamState("deepseek-v4.1-flash")
		partial := "leaked draft"
		ref := imageRefusal
		cf := "content_filter"
		_ = ChatCompletionsChunkToResponsesEvents(&ChatCompletionsChunk{
			ID:      "chatcmpl-ds-s2",
			Choices: []ChatChunkChoice{{Delta: ChatDelta{Content: &partial}}},
		}, st)
		_ = ChatCompletionsChunkToResponsesEvents(&ChatCompletionsChunk{
			ID:      "chatcmpl-ds-s2",
			Choices: []ChatChunkChoice{{Delta: ChatDelta{Refusal: &ref}, FinishReason: &cf}},
			Usage:   &ChatUsage{PromptTokens: 40, CompletionTokens: 18, CompletionTokensDetails: &ChatTokenDetails{SafetyTokens: 7}},
		}, st)
		final := FinalizeChatCompletionsResponsesStream(st)
		terminal := final[len(final)-1]
		require.Equal(t, "response.incomplete", terminal.Type)
		require.Equal(t, "incomplete", terminal.Response.Status)
		require.Equal(t, "content_filter", terminal.Response.IncompleteDetails.Reason)
		require.Len(t, terminal.Response.Output, 1)
		require.Equal(t, "refusal", terminal.Response.Output[0].Content[0].Type)
		require.Equal(t, imageRefusal, terminal.Response.Output[0].Content[0].Refusal)
		require.NotNil(t, terminal.Response.Usage.OutputTokensDetails)
		require.Equal(t, 7, terminal.Response.Usage.OutputTokensDetails.SafetyTokens)
	})

	t.Run("Responses -> Chat passes safety_tokens and backfills terminal refusal when no prior delta", func(t *testing.T) {
		st := NewResponsesEventToChatState()
		st.IncludeUsage = true
		chunks := ResponsesEventToChatChunks(&ResponsesStreamEvent{
			Type: "response.incomplete",
			Response: &ResponsesResponse{
				ID:                "resp_ds_cf",
				Model:             "deepseek-v4.1-flash",
				Status:            "incomplete",
				IncompleteDetails: &ResponsesIncompleteDetails{Reason: "content_filter"},
				Output: []ResponsesOutput{{
					Type:    "message",
					Role:    "assistant",
					Content: []ResponsesContentPart{{Type: "refusal", Refusal: imageRefusal}},
				}},
				Usage: &ResponsesUsage{
					InputTokens:         50,
					OutputTokens:        20,
					OutputTokensDetails: &ResponsesOutputTokensDetails{SafetyTokens: 6},
				},
			},
		}, st)
		var sawRefusal string
		var finishReason string
		var safetyTokens int
		for _, ch := range chunks {
			for _, c := range ch.Choices {
				if c.Delta.Refusal != nil {
					sawRefusal += *c.Delta.Refusal
				}
				if c.FinishReason != nil {
					finishReason = *c.FinishReason
				}
			}
			if ch.Usage != nil && ch.Usage.CompletionTokensDetails != nil {
				safetyTokens = ch.Usage.CompletionTokensDetails.SafetyTokens
			}
		}
		require.Equal(t, imageRefusal, sawRefusal)
		require.Equal(t, "content_filter", finishReason)
		require.Equal(t, 6, safetyTokens)
	})
}

func TestBufferedResponseAccumulatorNeverReinjectsOnContentFilter(t *testing.T) {
	acc := NewBufferedResponseAccumulator()
	acc.ProcessEvent(&ResponsesStreamEvent{Type: "response.reasoning_text.delta", Delta: "hidden chain"})
	acc.ProcessEvent(&ResponsesStreamEvent{Type: "response.output_text.delta", Delta: "blocked sensitive output"})
	require.True(t, acc.HasContent())

	resp := &ResponsesResponse{
		ID:                "resp_cf",
		Status:            "incomplete",
		IncompleteDetails: &ResponsesIncompleteDetails{Reason: "content_filter"},
		Output:            []ResponsesOutput{},
	}
	acc.SupplementResponseOutput(resp)
	require.Empty(t, resp.Output, "SupplementResponseOutput must NEVER re-inject cleared text/thinking on content_filter")
}
