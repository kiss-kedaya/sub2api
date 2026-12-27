package apicompat

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const testResponsesRefusalText = "I can't help with that."

func testResponsesCreatedEvent() *ResponsesStreamEvent {
	return &ResponsesStreamEvent{
		Type:     "response.created",
		Response: &ResponsesResponse{ID: "resp_refusal", Model: "test-model", Status: "in_progress"},
	}
}

func testResponsesMessageOutput(text string) []ResponsesOutput {
	return []ResponsesOutput{{
		Type: "message",
		Role: "assistant",
		Content: []ResponsesContentPart{{
			Type: "output_text",
			Text: text,
		}},
	}}
}

func feedResponsesAnthropicEvents(input ...*ResponsesStreamEvent) []AnthropicStreamEvent {
	state := NewResponsesEventToAnthropicState()
	var events []AnthropicStreamEvent
	for _, evt := range input {
		events = append(events, ResponsesEventToAnthropicEvents(evt, state)...)
	}
	return events
}

func collectAnthropicText(events []AnthropicStreamEvent) string {
	var text strings.Builder
	for _, evt := range events {
		if evt.Type == "content_block_delta" && evt.Delta != nil && evt.Delta.Type == "text_delta" {
			_, _ = text.WriteString(evt.Delta.Text)
		}
	}
	return text.String()
}

func requireAnthropicBlockLifecycle(t *testing.T, events []AnthropicStreamEvent) {
	t.Helper()
	openIdx := -1
	nextIdx := 0
	for _, evt := range events {
		switch evt.Type {
		case "content_block_start":
			require.Equal(t, -1, openIdx, "previous block must close before next opens")
			require.NotNil(t, evt.Index)
			require.Equal(t, nextIdx, *evt.Index)
			openIdx = *evt.Index
		case "content_block_delta":
			require.NotEqual(t, -1, openIdx, "delta requires an open content block")
			require.NotNil(t, evt.Index)
			require.Equal(t, openIdx, *evt.Index)
		case "content_block_stop":
			require.NotEqual(t, -1, openIdx, "stop requires an open content block")
			require.NotNil(t, evt.Index)
			require.Equal(t, openIdx, *evt.Index)
			openIdx = -1
			nextIdx++
		}
	}
	require.Equal(t, -1, openIdx, "every opened content block must close")
}

func requireMessagesRefusal(t *testing.T, events []AnthropicStreamEvent, wantText string) {
	t.Helper()
	requireAnthropicBlockLifecycle(t, events)
	require.Equal(t, wantText, collectAnthropicText(events))
	require.GreaterOrEqual(t, len(events), 2)
	require.Equal(t, "message_stop", events[len(events)-1].Type)
	delta := events[len(events)-2]
	require.Equal(t, "message_delta", delta.Type)
	require.NotNil(t, delta.Delta)
	require.Equal(t, "refusal", delta.Delta.StopReason)
	require.NotNil(t, delta.Delta.StopDetails)
	require.Equal(t, "refusal", delta.Delta.StopDetails.Type)
}

func TestResponsesToAnthropic_Refusal(t *testing.T) {
	resp := &ResponsesResponse{
		Status: "completed",
		Output: []ResponsesOutput{{Type: "message", Role: "assistant", Content: []ResponsesContentPart{
			{Type: "output_text", Text: "Preface. "},
			{Type: "refusal", Refusal: testResponsesRefusalText},
		}}},
	}

	msg := ResponsesToAnthropic(resp, "test-model")
	require.Equal(t, []AnthropicContentBlock{
		{Type: "text", Text: "Preface. "},
		{Type: "text", Text: testResponsesRefusalText},
	}, msg.Content)
	require.Equal(t, "refusal", AnthropicStopReasonString(msg.StopReason))
	require.NotNil(t, msg.StopDetails)
	require.NotNil(t, msg.StopDetails.Explanation)
	require.Equal(t, testResponsesRefusalText, *msg.StopDetails.Explanation)
}

func TestResponsesToAnthropic_ContentFilter(t *testing.T) {
	resp := &ResponsesResponse{
		Status:            "incomplete",
		IncompleteDetails: &ResponsesIncompleteDetails{Reason: "content_filter"},
		Output:            testResponsesMessageOutput("partial"),
	}

	msg := ResponsesToAnthropic(resp, "test-model")
	require.Len(t, msg.Content, 1)
	require.Equal(t, "partial", msg.Content[0].Text)
	require.Equal(t, "refusal", AnthropicStopReasonString(msg.StopReason))

	events := feedResponsesAnthropicEvents(testResponsesCreatedEvent(), &ResponsesStreamEvent{Type: "response.incomplete", Response: resp})
	requireMessagesRefusal(t, events, "partial")
}

func TestResponsesToAnthropic_RefusalWithoutExplanation(t *testing.T) {
	resp := &ResponsesResponse{
		Status: "completed",
		Output: []ResponsesOutput{{Type: "message", Role: "assistant", Content: []ResponsesContentPart{{Type: "refusal"}}}},
	}

	msg := ResponsesToAnthropic(resp, "test-model")
	require.Equal(t, "refusal", AnthropicStopReasonString(msg.StopReason))
	require.NotNil(t, msg.StopDetails)
	require.Nil(t, msg.StopDetails.Explanation)
	events := feedResponsesAnthropicEvents(testResponsesCreatedEvent(), &ResponsesStreamEvent{Type: "response.completed", Response: resp})
	requireMessagesRefusal(t, events, "")
}

func TestResponsesEventToAnthropicEvents_Refusal(t *testing.T) {
	terminal := &ResponsesStreamEvent{Type: "response.completed", Response: &ResponsesResponse{
		Status: "completed",
		Output: []ResponsesOutput{{Type: "message", Role: "assistant", Content: []ResponsesContentPart{
			{Type: "refusal", Refusal: testResponsesRefusalText},
		}}},
	}}
	delta := &ResponsesStreamEvent{Type: "response.refusal.delta", Delta: "I can't "}
	done := &ResponsesStreamEvent{Type: "response.refusal.done", Refusal: testResponsesRefusalText}
	emptyTerminal := &ResponsesStreamEvent{Type: "response.completed", Response: &ResponsesResponse{Status: "completed"}}
	for _, tc := range []struct {
		name  string
		input []*ResponsesStreamEvent
		want  string
	}{
		{"deltas and repeated final payloads", []*ResponsesStreamEvent{
			delta, {Type: "response.refusal.delta", Delta: "help with that."}, done, terminal,
		}, testResponsesRefusalText},
		{"missing suffix", []*ResponsesStreamEvent{delta, done, emptyTerminal}, testResponsesRefusalText},
		{"done only", []*ResponsesStreamEvent{done, emptyTerminal}, testResponsesRefusalText},
		{"empty done", []*ResponsesStreamEvent{{Type: "response.refusal.done"}, emptyTerminal}, ""},
		{"empty done before terminal", []*ResponsesStreamEvent{{Type: "response.refusal.done"}, terminal}, testResponsesRefusalText},
		{"terminal only", []*ResponsesStreamEvent{terminal}, testResponsesRefusalText},
		{"refusal after text", []*ResponsesStreamEvent{
			{Type: "response.output_text.delta", Delta: "Preface. "},
			{Type: "response.refusal.done", ContentIndex: 1, Refusal: testResponsesRefusalText}, emptyTerminal,
		}, "Preface. " + testResponsesRefusalText},
		{"terminal refusal after text", []*ResponsesStreamEvent{
			{Type: "response.output_text.delta", Delta: "Preface. "}, terminal,
		}, "Preface. " + testResponsesRefusalText},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := append([]*ResponsesStreamEvent{testResponsesCreatedEvent()}, tc.input...)
			requireMessagesRefusal(t, feedResponsesAnthropicEvents(input...), tc.want)
		})
	}
}

func TestFinalizeResponsesAnthropicStream_Refusal(t *testing.T) {
	state := NewResponsesEventToAnthropicState()
	ResponsesEventToAnthropicEvents(testResponsesCreatedEvent(), state)
	events := ResponsesEventToAnthropicEvents(&ResponsesStreamEvent{Type: "response.refusal.delta", Delta: testResponsesRefusalText}, state)
	events = append(events, FinalizeResponsesAnthropicStream(state)...)
	requireMessagesRefusal(t, events, testResponsesRefusalText)
	require.Empty(t, ResponsesEventToAnthropicEvents(&ResponsesStreamEvent{Type: "response.refusal.done", Refusal: testResponsesRefusalText}, state))
}

func TestReasoningJoiner_SummaryPartsAreParagraphs(t *testing.T) {
	t.Run("non-streaming summary parts separated with blank line unless whitespace", func(t *testing.T) {
		resp := &ResponsesResponse{
			Status: "completed",
			Output: []ResponsesOutput{
				{
					Type: "reasoning",
					Summary: []ResponsesSummary{
						{Type: "summary_text", Text: "first"},
						{Type: "summary_text", Text: ""},
						{Type: "summary_text", Text: "second"},
					},
				},
				{
					Type: "reasoning",
					Summary: []ResponsesSummary{
						{Type: "summary_text", Text: "third "},
						{Type: "summary_text", Text: "fourth"},
					},
				},
			},
		}

		anth := ResponsesToAnthropic(resp, "test-model")
		require.Len(t, anth.Content, 2)
		require.Equal(t, "first\n\nsecond", anth.Content[0].Thinking)
		require.Equal(t, "third fourth", anth.Content[1].Thinking)

		chat := ResponsesToChatCompletions(resp, "test-model")
		require.Len(t, chat.Choices, 1)
		require.Equal(t, "first\n\nsecond\n\nthird fourth", chat.Choices[0].Message.ReasoningContent)
	})

	t.Run("streaming anthropic and chat join summary parts and separate items", func(t *testing.T) {
		anthState := NewResponsesEventToAnthropicState()
		chatState := NewResponsesEventToChatState()
		acc := NewBufferedResponseAccumulator()

		stream := []*ResponsesStreamEvent{
			testResponsesCreatedEvent(),
			{Type: "response.output_item.added", OutputIndex: 0, Item: &ResponsesOutput{Type: "reasoning", ID: "rs_1"}},
			{Type: "response.reasoning_summary_text.delta", OutputIndex: 0, SummaryIndex: 0, Delta: "Al"},
			{Type: "response.reasoning_summary_text.delta", OutputIndex: 0, SummaryIndex: 0, Delta: "pha"},
			{Type: "response.reasoning_summary_text.delta", OutputIndex: 0, SummaryIndex: 1, Delta: ""},
			{Type: "response.reasoning_summary_text.delta", OutputIndex: 0, SummaryIndex: 1, Delta: "Beta\n"},
			{Type: "response.reasoning_summary_text.delta", OutputIndex: 0, SummaryIndex: 2, Delta: "Gamma"},
			{Type: "response.output_item.done", OutputIndex: 0, Item: &ResponsesOutput{Type: "reasoning", ID: "rs_1"}},
			// Second reasoning item reusing output_index=0
			{Type: "response.output_item.added", OutputIndex: 0, Item: &ResponsesOutput{Type: "reasoning", ID: "rs_2"}},
			{Type: "response.reasoning_summary_text.delta", OutputIndex: 0, SummaryIndex: 0, Delta: "Delta"},
			{Type: "response.output_item.done", OutputIndex: 0, Item: &ResponsesOutput{Type: "reasoning", ID: "rs_2"}},
		}

		var anthThinkingByBlock []strings.Builder
		var chatThinking strings.Builder
		for _, evt := range stream {
			acc.ProcessEvent(evt)
			for _, ae := range ResponsesEventToAnthropicEvents(evt, anthState) {
				if ae.Type == "content_block_start" && ae.ContentBlock != nil && ae.ContentBlock.Type == "thinking" {
					anthThinkingByBlock = append(anthThinkingByBlock, strings.Builder{})
				}
				if ae.Type == "content_block_delta" && ae.Delta != nil && ae.Delta.Type == "thinking_delta" && ae.Index != nil {
					_, _ = anthThinkingByBlock[*ae.Index].WriteString(ae.Delta.Thinking)
				}
			}
			for _, chunk := range ResponsesEventToChatChunks(evt, chatState) {
				for _, ch := range chunk.Choices {
					if ch.Delta.ReasoningContent != nil {
						_, _ = chatThinking.WriteString(*ch.Delta.ReasoningContent)
					}
				}
			}
		}

		require.Len(t, anthThinkingByBlock, 2)
		require.Equal(t, "Alpha\n\nBeta\nGamma", anthThinkingByBlock[0].String())
		require.Equal(t, "Delta", anthThinkingByBlock[1].String())
		require.Equal(t, "Alpha\n\nBeta\nGamma\n\nDelta", chatThinking.String())

		built := acc.BuildOutput()
		require.Len(t, built, 1)
		require.Len(t, built[0].Summary, 1)
		require.Equal(t, "Alpha\n\nBeta\nGamma\n\nDelta", built[0].Summary[0].Text)
	})
}
