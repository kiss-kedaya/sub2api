package apicompat

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ---------------------------------------------------------------------------
// Non-streaming: ResponsesResponse → AnthropicResponse
// ---------------------------------------------------------------------------

// ResponsesToAnthropic converts a Responses API response directly into an
// Anthropic Messages response. Reasoning output items are mapped to thinking
// blocks; function_call items become tool_use blocks.
func ResponsesToAnthropic(resp *ResponsesResponse, model string) *AnthropicResponse {
	return ResponsesToAnthropicWithOptions(resp, model, false)
}

func ResponsesToAnthropicWithOptions(resp *ResponsesResponse, model string, requireReasoningContent bool) *AnthropicResponse {
	out := &AnthropicResponse{
		ID:    resp.ID,
		Type:  "message",
		Role:  "assistant",
		Model: model,
	}

	isContentFilter := resp != nil && resp.Status == "incomplete" && resp.IncompleteDetails != nil && resp.IncompleteDetails.Reason == "content_filter"
	var blocks []AnthropicContentBlock
	var refusalText strings.Builder
	var refused bool

	for _, item := range resp.Output {
		switch item.Type {
		case "reasoning":
			thinkingText := responsesReasoningTextWithJoiner(&ReasoningJoiner{}, 0, item.Content, item.Summary)
			if requireReasoningContent {
				thinkingText = responsesReasoningContentText(item.Content)
			}
			// Always surface encrypted_content as thinking.signature so Claude
			// Code / multi-turn clients can send it back. Signature-only
			// thinking blocks are valid when the model omits visible content.
			if thinkingText != "" || strings.TrimSpace(item.EncryptedContent) != "" {
				blocks = append(blocks, AnthropicContentBlock{
					Type:      "thinking",
					Thinking:  thinkingText,
					Signature: item.EncryptedContent,
				})
			}
		case "message":
			for _, part := range item.Content {
				switch part.Type {
				case "output_text":
					if part.Text != "" {
						blocks = append(blocks, AnthropicContentBlock{
							Type: "text",
							Text: part.Text,
						})
					}
				case "refusal":
					refused = true
					if part.Refusal != "" {
						_, _ = refusalText.WriteString(part.Refusal)
						// OpenAI Responses refusals carry status="completed" and a refusal
						// message part; Messages clients expect visible explanation text in
						// addition to stop_reason="refusal" and stop_details. DeepSeek
						// content_filter refusals keep StopDetails-only with an empty text block.
						if !isContentFilter {
							blocks = append(blocks, AnthropicContentBlock{
								Type: "text",
								Text: part.Refusal,
							})
						}
					}
				}
			}
		case "function_call":
			blocks = append(blocks, AnthropicContentBlock{
				Type:  "tool_use",
				ID:    fromResponsesCallID(item.CallID),
				Name:  item.Name,
				Input: sanitizeAnthropicToolUseInput(item.Name, item.Arguments),
			})
		case "local_shell_call":
			name := item.Name
			if name == "" {
				name = defaultLocalShellToolName
			}
			raw := item.Arguments
			if strings.TrimSpace(raw) == "" {
				raw = "{}"
			}
			blocks = append(blocks, AnthropicContentBlock{
				Type:  "tool_use",
				ID:    fromResponsesCallID(item.CallID),
				Name:  name,
				Input: sanitizeAnthropicToolUseInput(name, raw),
			})
		case "web_search_call":
			toolUseID := "srvtoolu_" + item.ID
			query := ""
			if item.Action != nil {
				query = item.Action.Query
			}
			inputJSON, _ := json.Marshal(map[string]string{"query": query})
			blocks = append(blocks, AnthropicContentBlock{
				Type:  "server_tool_use",
				ID:    toolUseID,
				Name:  "web_search",
				Input: inputJSON,
			})
			emptyResults, _ := json.Marshal([]struct{}{})
			blocks = append(blocks, AnthropicContentBlock{
				Type:      "web_search_tool_result",
				ToolUseID: toolUseID,
				Content:   emptyResults,
			})
		}
	}

	stopReason := responsesStatusToAnthropicStopReason(resp, containsAnthropicToolUseBlock(blocks), refused)
	if stopReason == "refusal" {
		if !containsAnthropicTextBlock(blocks) {
			blocks = append(blocks, AnthropicContentBlock{Type: "text", Text: ""})
		}
		out.StopDetails = newAnthropicRefusalStopDetails(refusalText.String())
	} else if len(blocks) == 0 {
		blocks = append(blocks, AnthropicContentBlock{Type: "text", Text: ""})
	}
	out.Content = blocks

	out.StopReason = AnthropicStopReasonPtr(stopReason)

	if resp.Usage != nil {
		out.Usage = anthropicUsageFromResponsesUsage(resp.Usage)
	}

	return out
}

func anthropicUsageFromResponsesUsage(usage *ResponsesUsage) AnthropicUsage {
	if usage == nil {
		return AnthropicUsage{}
	}

	cachedTokens := 0
	if usage.InputTokensDetails != nil {
		cachedTokens = usage.InputTokensDetails.CachedTokens
	}

	inputTokens := usage.InputTokens - cachedTokens - usage.CacheCreationInputTokens
	if inputTokens < 0 {
		inputTokens = 0
	}

	out := AnthropicUsage{
		InputTokens:              inputTokens,
		OutputTokens:             usage.OutputTokens,
		CacheReadInputTokens:     cachedTokens,
		CacheCreationInputTokens: usage.CacheCreationInputTokens,
		CacheCreation:            usage.CacheCreation,
	}
	if usage.OutputTokensDetails != nil && usage.OutputTokensDetails.SafetyTokens > 0 {
		out.OutputTokensDetails = &AnthropicOutputTokensDetails{
			SafetyTokens: usage.OutputTokensDetails.SafetyTokens,
		}
	}
	return out
}

func responsesStatusToAnthropicStopReason(resp *ResponsesResponse, hasToolCall, refused bool) string {
	if resp != nil && resp.Status == "incomplete" && resp.IncompleteDetails != nil {
		switch resp.IncompleteDetails.Reason {
		case "max_output_tokens":
			return "max_tokens"
		case "content_filter":
			return "refusal"
		}
	}
	if refused {
		return "refusal"
	}
	if resp != nil && resp.Status == "completed" && hasToolCall {
		return "tool_use"
	}
	return "end_turn"
}

func containsAnthropicTextBlock(blocks []AnthropicContentBlock) bool {
	for _, block := range blocks {
		if block.Type == "text" {
			return true
		}
	}
	return false
}

func containsAnthropicToolUseBlock(blocks []AnthropicContentBlock) bool {
	for _, block := range blocks {
		if block.Type == "tool_use" {
			return true
		}
	}
	return false
}

func sanitizeAnthropicToolUseInput(name string, raw string) json.RawMessage {
	if name != "Read" || raw == "" {
		return json.RawMessage(raw)
	}
	if !strings.Contains(raw, `"pages"`) && !strings.Contains(raw, `\u`) {
		return json.RawMessage(raw)
	}

	var input map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &input); err != nil {
		return json.RawMessage(raw)
	}

	if pages, ok := input["pages"]; !ok || string(pages) != `""` {
		return json.RawMessage(raw)
	}

	delete(input, "pages")
	sanitized, err := json.Marshal(input)
	if err != nil {
		return json.RawMessage(raw)
	}
	return sanitized
}

// jsonChunkTracker incrementally tracks string state and container nesting depth
// across streaming argument deltas so Read tool buffering only invokes json.Valid
// once the top-level JSON object/array closes (O(N) instead of O(N²)).
type jsonChunkTracker struct {
	started     bool
	isContainer bool
	inString    bool
	escaped     bool
	malformed   bool
	depth       int
}

func (t *jsonChunkTracker) feed(delta string) {
	for i := 0; i < len(delta); i++ {
		b := delta[i]
		if !t.started {
			switch b {
			case ' ', '\t', '\r', '\n':
				continue
			case '{', '[':
				t.started = true
				t.isContainer = true
				t.depth = 1
			default:
				t.started = true
				t.isContainer = false
			}
			continue
		}
		if !t.isContainer || t.malformed {
			continue
		}
		if t.inString {
			if t.escaped {
				t.escaped = false
			} else if b == '\\' {
				t.escaped = true
			} else if b == '"' {
				t.inString = false
			}
			continue
		}
		switch b {
		case '"':
			t.inString = true
		case '{', '[':
			t.depth++
		case '}', ']':
			t.depth--
			if t.depth < 0 {
				t.malformed = true
			}
		}
	}
}

func (t *jsonChunkTracker) maybeComplete() bool {
	if !t.started || t.malformed {
		return false
	}
	if !t.isContainer {
		return true
	}
	return !t.inString && t.depth == 0
}

// ---------------------------------------------------------------------------
// Streaming: ResponsesStreamEvent → []AnthropicStreamEvent (stateful converter)
// ---------------------------------------------------------------------------

// responsesTextPart identifies one output_text or refusal part of a streamed response.
type responsesTextPart struct {
	OutputIndex  int
	ContentIndex int
	Refusal      bool
}

// ResponsesEventToAnthropicState tracks state for converting a sequence of
// Responses SSE events directly into Anthropic SSE events.
type ResponsesEventToAnthropicState struct {
	MessageStartSent bool
	MessageStopSent  bool
	SawText          bool

	ContentBlockIndex   int
	ContentBlockOpen    bool
	CurrentBlockType    string // "text" | "thinking" | "tool_use"
	CurrentToolName     string
	CurrentToolArgs     string
	CurrentToolHadDelta bool
	currentToolArgsBuf  strings.Builder
	currentToolArgsTrk  jsonChunkTracker
	thinkingJoiners     map[int]ReasoningJoiner // by content block index
	// PendingThinkingSignature is filled from reasoning.encrypted_content and
	// emitted as signature_delta before the thinking block is closed.
	PendingThinkingSignature string
	CurrentThinkingHadDelta  bool
	RequireReasoningContent  bool
	ReasoningPartsSeen       map[string]bool
	HasToolCall              bool

	// OutputIndexToBlockIdx maps Responses output_index → Anthropic content block index.
	OutputIndexToBlockIdx map[int]int

	InputTokens              int
	OutputTokens             int
	CacheReadInputTokens     int
	CacheCreationInputTokens int
	OutputSafetyTokens       int
	RefusalText              strings.Builder
	refusalByPart            map[responsesTextPart]*strings.Builder
	refusalDelivered         bool
	Refused                  bool

	ResponseID string
	Model      string
	Created    int64
}

// NewResponsesEventToAnthropicState returns an initialised stream state.
func NewResponsesEventToAnthropicState() *ResponsesEventToAnthropicState {
	return &ResponsesEventToAnthropicState{
		OutputIndexToBlockIdx: make(map[int]int),
		thinkingJoiners:       make(map[int]ReasoningJoiner),
		refusalByPart:         make(map[responsesTextPart]*strings.Builder),
		Created:               time.Now().Unix(),
	}
}

// ResponsesEventToAnthropicEvents converts a single Responses SSE event into
// zero or more Anthropic SSE events, updating state as it goes.
func ResponsesEventToAnthropicEvents(
	evt *ResponsesStreamEvent,
	state *ResponsesEventToAnthropicState,
) []AnthropicStreamEvent {
	switch evt.Type {
	case "response.created":
		return resToAnthHandleCreated(evt, state)
	case "response.output_item.added":
		return resToAnthHandleOutputItemAdded(evt, state)
	case "response.output_text.delta":
		return resToAnthHandleTextDelta(evt, state)
	case "response.refusal.delta":
		resToAnthRecordRefusalDelta(state, evt.OutputIndex, evt.ContentIndex, evt.Delta)
		return nil
	case "response.refusal.done":
		resToAnthRecoverRefusal(state, evt.OutputIndex, evt.ContentIndex, evt.Refusal)
		return nil
	case "response.content_part.done":
		if evt.Part != nil && evt.Part.Type == "refusal" {
			resToAnthRecoverRefusal(state, evt.OutputIndex, evt.ContentIndex, evt.Part.Refusal)
		}
		return nil
	case "response.output_text.done":
		return resToAnthHandleBlockDone(state)
	case "response.function_call_arguments.delta",
		// custom/freeform 工具的输入增量与 function_call 参数增量同形。
		"response.custom_tool_call_input.delta":
		return resToAnthHandleFuncArgsDelta(evt, state)
	case "response.function_call_arguments.done":
		return resToAnthHandleFuncArgsDone(evt, state)
	case "response.output_item.done":
		return resToAnthHandleOutputItemDone(evt, state)
	case "response.reasoning_summary_text.delta",
		// 原始推理文本增量，与 reasoning summary 一样映射为 thinking。
		"response.reasoning_text.delta":
		return resToAnthHandleReasoningDelta(evt, state)
	case "response.reasoning_summary_text.done",
		"response.reasoning_text.done":
		return resToAnthHandleReasoningDone(evt, state)
	// response.done 是 Realtime/WS 与项目透传路径使用的终止别名；
	// 普通 Responses HTTP SSE 的公开终止事件仍以 response.completed 为主。
	case "response.completed", "response.done", "response.incomplete", "response.failed", "response.cancelled", "response.canceled":
		return resToAnthHandleCompleted(evt, state)
	default:
		return nil
	}
}

// FinalizeResponsesAnthropicStream emits synthetic termination events if the
// stream ended without a proper completion event.
func FinalizeResponsesAnthropicStream(state *ResponsesEventToAnthropicState) []AnthropicStreamEvent {
	if !state.MessageStartSent || state.MessageStopSent {
		return nil
	}

	var events []AnthropicStreamEvent
	events = append(events, closeCurrentBlock(state)...)

	stopReason := "end_turn"
	var stopDetails *AnthropicStopDetails
	if state.Refused {
		stopReason = "refusal"
		refusalStr := state.RefusalText.String()
		stopDetails = newAnthropicRefusalStopDetails(refusalStr)
		if refusalStr != "" {
			events = append(events, resToAnthHandleTextDelta(&ResponsesStreamEvent{Delta: refusalStr}, state)...)
			events = append(events, closeCurrentBlock(state)...)
		} else if !state.SawText {
			idx := state.ContentBlockIndex
			state.ContentBlockIndex++
			state.SawText = true
			events = append(events,
				AnthropicStreamEvent{
					Type:  "content_block_start",
					Index: &idx,
					ContentBlock: &AnthropicContentBlock{
						Type: "text",
						Text: "",
					},
				},
				AnthropicStreamEvent{
					Type:  "content_block_stop",
					Index: &idx,
				},
			)
		}
	} else if state.HasToolCall {
		stopReason = "tool_use"
	}

	events = append(events,
		AnthropicStreamEvent{
			Type: "message_delta",
			Delta: &AnthropicDelta{
				StopReason:  stopReason,
				StopDetails: stopDetails,
			},
			Usage: &AnthropicUsage{
				InputTokens:              state.InputTokens,
				OutputTokens:             state.OutputTokens,
				CacheReadInputTokens:     state.CacheReadInputTokens,
				CacheCreationInputTokens: state.CacheCreationInputTokens,
			},
		},
		AnthropicStreamEvent{Type: "message_stop"},
	)
	state.MessageStopSent = true
	return events
}

// ResponsesAnthropicEventToSSE formats an AnthropicStreamEvent as an SSE line pair.
func ResponsesAnthropicEventToSSE(evt AnthropicStreamEvent) (string, error) {
	data, err := json.Marshal(evt)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("event: %s\ndata: %s\n\n", evt.Type, data), nil
}

// --- internal handlers ---

func resToAnthHandleCreated(evt *ResponsesStreamEvent, state *ResponsesEventToAnthropicState) []AnthropicStreamEvent {
	if evt.Response != nil {
		state.ResponseID = evt.Response.ID
		// Only use upstream model if no override was set (e.g. originalModel)
		if state.Model == "" {
			state.Model = evt.Response.Model
		}
	}

	if state.MessageStartSent {
		return nil
	}
	state.MessageStartSent = true

	// Official Anthropic message_start uses stop_reason: null and usage with
	// input_tokens when known. We leave StopReason nil (JSON null) and usage
	// zeros until response.completed; never emit stop_reason:"" which breaks
	// strict clients' turn-finalization / session usage accounting.
	return []AnthropicStreamEvent{{
		Type: "message_start",
		Message: &AnthropicResponse{
			ID:         state.ResponseID,
			Type:       "message",
			Role:       "assistant",
			Content:    []AnthropicContentBlock{},
			Model:      state.Model,
			StopReason: nil,
			Usage: AnthropicUsage{
				InputTokens:  0,
				OutputTokens: 0,
			},
		},
	}}
}

func resToAnthHandleOutputItemAdded(evt *ResponsesStreamEvent, state *ResponsesEventToAnthropicState) []AnthropicStreamEvent {
	if evt.Item == nil {
		return nil
	}

	switch evt.Item.Type {
	// function_call 与 custom_tool_call（custom/freeform 工具，如新版 apply_patch）
	// 同样映射为 Anthropic 的 tool_use 块。
	case "function_call", "custom_tool_call", "local_shell_call":
		var events []AnthropicStreamEvent
		events = append(events, closeCurrentBlock(state)...)

		idx := state.ContentBlockIndex
		state.OutputIndexToBlockIdx[evt.OutputIndex] = idx
		state.ContentBlockOpen = true
		state.CurrentBlockType = "tool_use"
		name := evt.Item.Name
		if evt.Item.Type == "local_shell_call" && name == "" {
			name = defaultLocalShellToolName
		}
		state.CurrentToolName = name
		state.resetCurrentToolArgs()
		state.CurrentToolHadDelta = false
		state.HasToolCall = true

		events = append(events, AnthropicStreamEvent{
			Type:  "content_block_start",
			Index: &idx,
			ContentBlock: &AnthropicContentBlock{
				Type:  "tool_use",
				ID:    fromResponsesCallID(evt.Item.CallID),
				Name:  name,
				Input: json.RawMessage("{}"),
			},
		})
		return events

	case "reasoning":
		var events []AnthropicStreamEvent
		events = append(events, closeCurrentBlock(state)...)

		idx := state.ContentBlockIndex
		state.OutputIndexToBlockIdx[evt.OutputIndex] = idx
		state.ContentBlockOpen = true
		state.CurrentBlockType = "thinking"
		state.PendingThinkingSignature = strings.TrimSpace(evt.Item.EncryptedContent)
		state.CurrentThinkingHadDelta = false

		events = append(events, AnthropicStreamEvent{
			Type:  "content_block_start",
			Index: &idx,
			ContentBlock: &AnthropicContentBlock{
				Type:     "thinking",
				Thinking: "",
			},
		})
		return events

	case "message":
		return nil
	}

	return nil
}

func resToAnthRecordRefusalDelta(state *ResponsesEventToAnthropicState, outputIndex, contentIndex int, delta string) {
	if state.MessageStopSent {
		return
	}
	state.Refused = true
	if delta == "" {
		return
	}
	part := responsesTextPart{OutputIndex: outputIndex, ContentIndex: contentIndex, Refusal: true}
	if state.refusalByPart == nil {
		state.refusalByPart = make(map[responsesTextPart]*strings.Builder)
	}
	b := state.refusalByPart[part]
	if b == nil {
		b = &strings.Builder{}
		state.refusalByPart[part] = b
	}
	_, _ = b.WriteString(delta)
	_, _ = state.RefusalText.WriteString(delta)
	state.refusalDelivered = true
}

func resToAnthRecoverRefusal(state *ResponsesEventToAnthropicState, outputIndex, contentIndex int, text string) {
	if state.MessageStopSent {
		return
	}
	state.Refused = true
	if text == "" {
		return
	}
	part := responsesTextPart{OutputIndex: outputIndex, ContentIndex: contentIndex, Refusal: true}
	if b, known := state.refusalByPart[part]; known {
		prev := b.String()
		if strings.HasPrefix(text, prev) && len(text) > len(prev) {
			suffix := text[len(prev):]
			_, _ = b.WriteString(suffix)
			_, _ = state.RefusalText.WriteString(suffix)
			state.refusalDelivered = true
		}
		return
	}
	if state.refusalDelivered {
		return
	}
	if state.refusalByPart == nil {
		state.refusalByPart = make(map[responsesTextPart]*strings.Builder)
	}
	b := &strings.Builder{}
	_, _ = b.WriteString(text)
	state.refusalByPart[part] = b
	_, _ = state.RefusalText.WriteString(text)
	state.refusalDelivered = true
}

func resToAnthHandleTextDelta(evt *ResponsesStreamEvent, state *ResponsesEventToAnthropicState) []AnthropicStreamEvent {
	if evt.Delta == "" {
		return nil
	}
	state.SawText = true

	var events []AnthropicStreamEvent

	if !state.ContentBlockOpen || state.CurrentBlockType != "text" {
		events = append(events, closeCurrentBlock(state)...)

		idx := state.ContentBlockIndex
		state.ContentBlockOpen = true
		state.CurrentBlockType = "text"

		events = append(events, AnthropicStreamEvent{
			Type:  "content_block_start",
			Index: &idx,
			ContentBlock: &AnthropicContentBlock{
				Type: "text",
				Text: "",
			},
		})
	}

	idx := state.ContentBlockIndex
	events = append(events, AnthropicStreamEvent{
		Type:  "content_block_delta",
		Index: &idx,
		Delta: &AnthropicDelta{
			Type: "text_delta",
			Text: evt.Delta,
		},
	})
	return events
}

func resToAnthHandleFuncArgsDelta(evt *ResponsesStreamEvent, state *ResponsesEventToAnthropicState) []AnthropicStreamEvent {
	if evt.Delta == "" {
		return nil
	}

	if state.CurrentBlockType == "tool_use" && state.CurrentToolName == "Read" {
		if state.currentToolArgsBuf.Len() == 0 && state.CurrentToolArgs != "" {
			_, _ = state.currentToolArgsBuf.WriteString(state.CurrentToolArgs)
			state.currentToolArgsTrk.feed(state.CurrentToolArgs)
		}
		_, _ = state.currentToolArgsBuf.WriteString(evt.Delta)
		if state.CurrentToolHadDelta {
			return nil
		}
		state.currentToolArgsTrk.feed(evt.Delta)
		if !state.currentToolArgsTrk.maybeComplete() {
			return nil
		}
		args := state.currentToolArgsBuf.String()
		if !json.Valid([]byte(args)) {
			return nil
		}
		state.CurrentToolArgs = args

		blockIdx, ok := state.OutputIndexToBlockIdx[evt.OutputIndex]
		if !ok {
			return nil
		}
		state.CurrentToolHadDelta = true
		sanitized := sanitizeAnthropicToolUseInput(state.CurrentToolName, args)
		return []AnthropicStreamEvent{{
			Type:  "content_block_delta",
			Index: &blockIdx,
			Delta: &AnthropicDelta{
				Type:        "input_json_delta",
				PartialJSON: string(sanitized),
			},
		}}
	}

	if state.CurrentBlockType == "tool_use" {
		state.CurrentToolHadDelta = true
	}

	blockIdx, ok := state.OutputIndexToBlockIdx[evt.OutputIndex]
	if !ok {
		return nil
	}

	return []AnthropicStreamEvent{{
		Type:  "content_block_delta",
		Index: &blockIdx,
		Delta: &AnthropicDelta{
			Type:        "input_json_delta",
			PartialJSON: evt.Delta,
		},
	}}
}

func resToAnthHandleFuncArgsDone(evt *ResponsesStreamEvent, state *ResponsesEventToAnthropicState) []AnthropicStreamEvent {
	if !state.ContentBlockOpen {
		return nil
	}
	if state.CurrentBlockType != "tool_use" {
		return resToAnthHandleBlockDone(state)
	}

	raw := evt.Arguments
	if raw == "" {
		raw = state.currentToolArgsValue()
	}
	if raw == "" || state.CurrentToolHadDelta {
		return closeCurrentBlock(state)
	}
	if state.CurrentToolName == "Read" {
		sanitized := sanitizeAnthropicToolUseInput(state.CurrentToolName, raw)
		if len(sanitized) == 0 {
			return closeCurrentBlock(state)
		}
		raw = string(sanitized)
	}

	// 从事件的 OutputIndex 解析正确的 block index，与 resToAnthHandleFuncArgsDelta 对齐
	blockIdx, ok := state.OutputIndexToBlockIdx[evt.OutputIndex]
	if !ok {
		blockIdx = state.ContentBlockIndex
	}

	// 如果 block 已关闭（ContentBlockIndex 已越过它），说明 arguments 已通过 delta 流式发完，不再补发
	if !state.ContentBlockOpen || blockIdx != state.ContentBlockIndex {
		return nil
	}

	events := []AnthropicStreamEvent{{
		Type:  "content_block_delta",
		Index: &blockIdx,
		Delta: &AnthropicDelta{
			Type:        "input_json_delta",
			PartialJSON: raw,
		},
	}}
	events = append(events, closeCurrentBlock(state)...)
	return events
}

func resToAnthHandleReasoningDelta(evt *ResponsesStreamEvent, state *ResponsesEventToAnthropicState) []AnthropicStreamEvent {
	if evt.Delta == "" {
		return nil
	}
	if state.RequireReasoningContent && strings.Contains(evt.Type, "reasoning_summary") {
		return nil
	}

	blockIdx, ok := state.OutputIndexToBlockIdx[evt.OutputIndex]
	if !ok {
		return nil
	}
	state.markReasoningPart(evt)
	state.CurrentThinkingHadDelta = true

	if state.thinkingJoiners == nil {
		state.thinkingJoiners = make(map[int]ReasoningJoiner)
	}
	part := evt.SummaryIndex
	if evt.Type == "response.reasoning_text.delta" {
		part = 0
	}
	joiner := state.thinkingJoiners[blockIdx]
	thinking := joiner.Join(evt.OutputIndex, part, evt.Delta)
	state.thinkingJoiners[blockIdx] = joiner

	return []AnthropicStreamEvent{{
		Type:  "content_block_delta",
		Index: &blockIdx,
		Delta: &AnthropicDelta{
			Type:     "thinking_delta",
			Thinking: thinking,
		},
	}}
}

// resToAnthHandleReasoningDone covers providers that send only a reasoning
// done/text event without incremental deltas. It preserves the real
// reasoning_text on the same thinking block as the delta path.
func resToAnthHandleReasoningDone(evt *ResponsesStreamEvent, state *ResponsesEventToAnthropicState) []AnthropicStreamEvent {
	if evt.Text == "" || (state.RequireReasoningContent && strings.Contains(evt.Type, "reasoning_summary")) || state.reasoningPartSeen(evt) {
		return nil
	}
	blockIdx, ok := state.OutputIndexToBlockIdx[evt.OutputIndex]
	if !ok {
		return nil
	}
	state.markReasoningPart(evt)
	state.CurrentThinkingHadDelta = true

	if state.thinkingJoiners == nil {
		state.thinkingJoiners = make(map[int]ReasoningJoiner)
	}
	part := evt.SummaryIndex
	if evt.Type == "response.reasoning_text.done" {
		part = 0
	}
	joiner := state.thinkingJoiners[blockIdx]
	thinking := joiner.Join(evt.OutputIndex, part, evt.Text)
	state.thinkingJoiners[blockIdx] = joiner

	return []AnthropicStreamEvent{{
		Type:  "content_block_delta",
		Index: &blockIdx,
		Delta: &AnthropicDelta{
			Type:     "thinking_delta",
			Thinking: thinking,
		},
	}}
}

func resToAnthHandleBlockDone(state *ResponsesEventToAnthropicState) []AnthropicStreamEvent {
	if !state.ContentBlockOpen {
		return nil
	}
	return closeCurrentBlock(state)
}

func resToAnthHandleOutputItemDone(evt *ResponsesStreamEvent, state *ResponsesEventToAnthropicState) []AnthropicStreamEvent {
	if evt.Item == nil {
		return nil
	}

	// Handle web_search_call → synthesize server_tool_use + web_search_tool_result blocks.
	if evt.Item.Type == "web_search_call" && evt.Item.Status == "completed" {
		return resToAnthHandleWebSearchDone(evt, state)
	}
	if evt.Item.Type == "local_shell_call" {
		return resToAnthFinishLocalShell(evt, state)
	}

	if evt.Item.Type == "reasoning" {
		var events []AnthropicStreamEvent
		if _, ok := state.OutputIndexToBlockIdx[evt.OutputIndex]; !ok {
			events = append(events, resToAnthHandleOutputItemAdded(evt, state)...)
		}
		if state.RequireReasoningContent {
			for index, part := range evt.Item.Content {
				if part.Type != "reasoning_text" || part.Text == "" {
					continue
				}
				events = append(events, resToAnthHandleReasoningDone(&ResponsesStreamEvent{
					Type: "response.reasoning_text.done", OutputIndex: evt.OutputIndex, ContentIndex: index, Text: part.Text,
				}, state)...)
			}
		} else if !state.CurrentThinkingHadDelta {
			if text := responsesReasoningText(evt.Item.Content, evt.Item.Summary); text != "" {
				if blockIdx, ok := state.OutputIndexToBlockIdx[evt.OutputIndex]; ok {
					events = append(events, AnthropicStreamEvent{
						Type:  "content_block_delta",
						Index: &blockIdx,
						Delta: &AnthropicDelta{Type: "thinking_delta", Thinking: text},
					})
					state.CurrentThinkingHadDelta = true
				}
			}
		}
		if sig := strings.TrimSpace(evt.Item.EncryptedContent); sig != "" {
			state.PendingThinkingSignature = sig
		}
		if state.ContentBlockOpen {
			events = append(events, closeCurrentBlock(state)...)
		}
		return events
	}

	if evt.Item.Type == "message" {
		for contentIndex, part := range evt.Item.Content {
			if part.Type == "refusal" {
				resToAnthRecoverRefusal(state, evt.OutputIndex, contentIndex, part.Refusal)
			}
		}
	}

	if state.ContentBlockOpen {
		return closeCurrentBlock(state)
	}
	return nil
}

func (state *ResponsesEventToAnthropicState) reasoningPartKey(evt *ResponsesStreamEvent) string {
	kind, index := "content", evt.ContentIndex
	if strings.Contains(evt.Type, "reasoning_summary") {
		kind, index = "summary", evt.SummaryIndex
	}
	return fmt.Sprintf("%d:%s:%d", evt.OutputIndex, kind, index)
}

func (state *ResponsesEventToAnthropicState) reasoningPartSeen(evt *ResponsesStreamEvent) bool {
	return state.ReasoningPartsSeen[state.reasoningPartKey(evt)]
}

func (state *ResponsesEventToAnthropicState) markReasoningPart(evt *ResponsesStreamEvent) {
	if state.ReasoningPartsSeen == nil {
		state.ReasoningPartsSeen = make(map[string]bool)
	}
	state.ReasoningPartsSeen[state.reasoningPartKey(evt)] = true
}

// resToAnthFinishLocalShell emits the shell action on output_item.done.
// Chat-bridged local_shell_call does not stream function_call_arguments deltas.
func resToAnthFinishLocalShell(evt *ResponsesStreamEvent, state *ResponsesEventToAnthropicState) []AnthropicStreamEvent {
	var events []AnthropicStreamEvent
	if _, ok := state.OutputIndexToBlockIdx[evt.OutputIndex]; !ok {
		events = append(events, resToAnthHandleOutputItemAdded(evt, state)...)
	}
	if !state.ContentBlockOpen || state.CurrentBlockType != "tool_use" || state.CurrentToolHadDelta {
		events = append(events, closeCurrentBlock(state)...)
		return events
	}
	raw := "{}"
	if evt.Item != nil && strings.TrimSpace(evt.Item.Arguments) != "" {
		raw = evt.Item.Arguments
	}
	name := state.CurrentToolName
	if name == "" {
		name = defaultLocalShellToolName
	}
	if raw != "{}" {
		blockIdx, ok := state.OutputIndexToBlockIdx[evt.OutputIndex]
		if !ok {
			blockIdx = state.ContentBlockIndex
		}
		events = append(events, AnthropicStreamEvent{
			Type:  "content_block_delta",
			Index: &blockIdx,
			Delta: &AnthropicDelta{
				Type:        "input_json_delta",
				PartialJSON: string(sanitizeAnthropicToolUseInput(name, raw)),
			},
		})
	}
	events = append(events, closeCurrentBlock(state)...)
	return events
}

// resToAnthHandleWebSearchDone converts an OpenAI web_search_call output item
// into Anthropic server_tool_use + web_search_tool_result content block pairs.
// This allows Claude Code to count the searches performed.
func resToAnthHandleWebSearchDone(evt *ResponsesStreamEvent, state *ResponsesEventToAnthropicState) []AnthropicStreamEvent {
	var events []AnthropicStreamEvent
	events = append(events, closeCurrentBlock(state)...)

	toolUseID := "srvtoolu_" + evt.Item.ID
	query := ""
	if evt.Item.Action != nil {
		query = evt.Item.Action.Query
	}
	inputJSON, _ := json.Marshal(map[string]string{"query": query})

	// Emit server_tool_use block (start + stop).
	idx1 := state.ContentBlockIndex
	events = append(events, AnthropicStreamEvent{
		Type:  "content_block_start",
		Index: &idx1,
		ContentBlock: &AnthropicContentBlock{
			Type:  "server_tool_use",
			ID:    toolUseID,
			Name:  "web_search",
			Input: inputJSON,
		},
	})
	events = append(events, AnthropicStreamEvent{
		Type:  "content_block_stop",
		Index: &idx1,
	})
	state.ContentBlockIndex++

	// Emit web_search_tool_result block (start + stop).
	// Content is empty because OpenAI does not expose individual search results;
	// the model consumes them internally and produces text output.
	emptyResults, _ := json.Marshal([]struct{}{})
	idx2 := state.ContentBlockIndex
	events = append(events, AnthropicStreamEvent{
		Type:  "content_block_start",
		Index: &idx2,
		ContentBlock: &AnthropicContentBlock{
			Type:      "web_search_tool_result",
			ToolUseID: toolUseID,
			Content:   emptyResults,
		},
	})
	events = append(events, AnthropicStreamEvent{
		Type:  "content_block_stop",
		Index: &idx2,
	})
	state.ContentBlockIndex++

	return events
}

func resToAnthHandleCompleted(evt *ResponsesStreamEvent, state *ResponsesEventToAnthropicState) []AnthropicStreamEvent {
	if state.MessageStopSent {
		return nil
	}

	var events []AnthropicStreamEvent
	if !state.SawText {
		if text := responsesTerminalText(evt); text != "" {
			events = append(events, resToAnthHandleCreated(evt, state)...)
			events = append(events, resToAnthHandleTextDelta(&ResponsesStreamEvent{Delta: text}, state)...)
		}
	}
	events = append(events, closeCurrentBlock(state)...)

	if evt.Response != nil {
		var terminalRefusal strings.Builder
		hasTerminalRefusal := false
		for _, item := range evt.Response.Output {
			if item.Type != "message" {
				continue
			}
			for _, part := range item.Content {
				if part.Type == "refusal" {
					hasTerminalRefusal = true
					if part.Refusal != "" {
						_, _ = terminalRefusal.WriteString(part.Refusal)
					}
				}
			}
		}
		if hasTerminalRefusal {
			state.Refused = true
			if !state.refusalDelivered && terminalRefusal.Len() > 0 {
				_, _ = state.RefusalText.WriteString(terminalRefusal.String())
				state.refusalDelivered = true
			}
		}
	}

	isContentFilter := evt.Response != nil && evt.Response.Status == "incomplete" && evt.Response.IncompleteDetails != nil && evt.Response.IncompleteDetails.Reason == "content_filter"
	stopReason := responsesStatusToAnthropicStopReason(evt.Response, state.HasToolCall, state.Refused)
	var stopDetails *AnthropicStopDetails
	if evt.Usage != nil {
		usage := anthropicUsageFromResponsesUsage(evt.Usage)
		state.InputTokens = usage.InputTokens
		state.OutputTokens = usage.OutputTokens
		state.CacheReadInputTokens = usage.CacheReadInputTokens
		state.CacheCreationInputTokens = usage.CacheCreationInputTokens
		if usage.OutputTokensDetails != nil && usage.OutputTokensDetails.SafetyTokens > 0 {
			state.OutputSafetyTokens = usage.OutputTokensDetails.SafetyTokens
		}
	}
	if evt.Response != nil && evt.Response.Usage != nil {
		usage := anthropicUsageFromResponsesUsage(evt.Response.Usage)
		state.InputTokens = usage.InputTokens
		state.OutputTokens = usage.OutputTokens
		state.CacheReadInputTokens = usage.CacheReadInputTokens
		state.CacheCreationInputTokens = usage.CacheCreationInputTokens
		if usage.OutputTokensDetails != nil && usage.OutputTokensDetails.SafetyTokens > 0 {
			state.OutputSafetyTokens = usage.OutputTokensDetails.SafetyTokens
		}
	}

	if stopReason == "refusal" {
		refusalStr := state.RefusalText.String()
		stopDetails = newAnthropicRefusalStopDetails(refusalStr)
		if !isContentFilter && refusalStr != "" {
			events = append(events, resToAnthHandleCreated(evt, state)...)
			events = append(events, resToAnthHandleTextDelta(&ResponsesStreamEvent{Delta: refusalStr}, state)...)
			events = append(events, closeCurrentBlock(state)...)
		} else if !state.SawText {
			events = append(events, resToAnthHandleCreated(evt, state)...)
			idx := state.ContentBlockIndex
			state.ContentBlockIndex++
			state.SawText = true
			events = append(events,
				AnthropicStreamEvent{
					Type:  "content_block_start",
					Index: &idx,
					ContentBlock: &AnthropicContentBlock{
						Type: "text",
						Text: "",
					},
				},
				AnthropicStreamEvent{
					Type:  "content_block_stop",
					Index: &idx,
				},
			)
		}
	}

	deltaUsage := &AnthropicUsage{
		InputTokens:              state.InputTokens,
		OutputTokens:             state.OutputTokens,
		CacheReadInputTokens:     state.CacheReadInputTokens,
		CacheCreationInputTokens: state.CacheCreationInputTokens,
	}
	if state.OutputSafetyTokens > 0 {
		deltaUsage.OutputTokensDetails = &AnthropicOutputTokensDetails{
			SafetyTokens: state.OutputSafetyTokens,
		}
	}

	events = append(events,
		AnthropicStreamEvent{
			Type: "message_delta",
			Delta: &AnthropicDelta{
				StopReason:  stopReason,
				StopDetails: stopDetails,
			},
			Usage: deltaUsage,
		},
		AnthropicStreamEvent{Type: "message_stop"},
	)
	state.MessageStopSent = true
	return events
}

func closeCurrentBlock(state *ResponsesEventToAnthropicState) []AnthropicStreamEvent {
	if !state.ContentBlockOpen {
		return nil
	}
	idx := state.ContentBlockIndex
	var events []AnthropicStreamEvent
	// Emit signature_delta before stop so Claude clients retain encrypted
	// reasoning for the next turn (required for Grok multi-turn cache).
	if state.CurrentBlockType == "thinking" {
		if sig := strings.TrimSpace(state.PendingThinkingSignature); sig != "" {
			events = append(events, AnthropicStreamEvent{
				Type:  "content_block_delta",
				Index: &idx,
				Delta: &AnthropicDelta{
					Type:      "signature_delta",
					Signature: sig,
				},
			})
		}
		state.PendingThinkingSignature = ""
	}
	state.ContentBlockOpen = false
	state.ContentBlockIndex++
	state.CurrentToolName = ""
	state.resetCurrentToolArgs()
	state.CurrentToolHadDelta = false
	events = append(events, AnthropicStreamEvent{
		Type:  "content_block_stop",
		Index: &idx,
	})
	return events
}

func (state *ResponsesEventToAnthropicState) resetCurrentToolArgs() {
	state.CurrentToolArgs = ""
	state.currentToolArgsBuf.Reset()
	state.currentToolArgsTrk = jsonChunkTracker{}
}

func (state *ResponsesEventToAnthropicState) currentToolArgsValue() string {
	if state.currentToolArgsBuf.Len() > 0 {
		state.CurrentToolArgs = state.currentToolArgsBuf.String()
	}
	return state.CurrentToolArgs
}
