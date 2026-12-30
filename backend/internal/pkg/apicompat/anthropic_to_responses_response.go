package apicompat

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
)

const anthropicThinkingEnvelopePrefix = "anthropic-thinking-v1:"

func isClaude55SignedThinkingModel(model string) bool {
	return claude.RequiresAdaptiveThinking(model)
}

func encodeAnthropicThinking(block AnthropicContentBlock) string {
	payload, err := json.Marshal(struct {
		Type      string `json:"type"`
		Thinking  string `json:"thinking"`
		Signature string `json:"signature,omitempty"`
		Data      string `json:"data,omitempty"`
	}{
		Type:      block.Type,
		Thinking:  block.Thinking,
		Signature: block.Signature,
		Data:      block.Data,
	})
	if err != nil {
		return ""
	}
	return anthropicThinkingEnvelopePrefix + base64.RawStdEncoding.EncodeToString(payload)
}

// decodeAnthropicThinking reverses encodeAnthropicThinking. The caller checks
// the envelope prefix; signature validity stays with the upstream.
func decodeAnthropicThinking(encrypted string) (AnthropicContentBlock, error) {
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(encrypted, anthropicThinkingEnvelopePrefix))
	if err != nil {
		return AnthropicContentBlock{}, fmt.Errorf("invalid Anthropic thinking envelope: %w", err)
	}
	var block AnthropicContentBlock
	if err := json.Unmarshal(raw, &block); err != nil {
		return AnthropicContentBlock{}, fmt.Errorf("invalid Anthropic thinking block: %w", err)
	}
	if (block.Type != "thinking" || block.Signature == "") && (block.Type != "redacted_thinking" || block.Data == "") {
		return AnthropicContentBlock{}, fmt.Errorf("invalid Anthropic signed thinking block")
	}
	return block, nil
}

// ---------------------------------------------------------------------------
// Non-streaming: AnthropicResponse → ResponsesResponse
// ---------------------------------------------------------------------------

// AnthropicToResponsesResponse converts an Anthropic Messages response into a
// Responses API response. This is the reverse of ResponsesToAnthropic and
// enables Anthropic upstream responses to be returned in OpenAI Responses format.
func AnthropicToResponsesResponse(resp *AnthropicResponse) *ResponsesResponse {
	id := resp.ID
	if id == "" {
		id = generateResponsesID()
	}

	// Anthropic responses carry no creation timestamp, so stamp now — the same
	// synthesize-what-the-client-requires rule the generated id above follows.
	out := &ResponsesResponse{
		ID:        id,
		Object:    "response",
		CreatedAt: unixSeconds(time.Now().Unix()),
		Model:     resp.Model,
	}

	var outputs []ResponsesOutput
	var msgParts []ResponsesContentPart
	stopReason := AnthropicStopReasonString(resp.StopReason)
	isRefusal := stopReason == "refusal"
	preserveThinking := isClaude55SignedThinkingModel(resp.Model)

	for _, block := range resp.Content {
		switch block.Type {
		case "thinking":
			if isRefusal {
				continue
			}
			var encrypted string
			if preserveThinking && block.Signature != "" {
				encrypted = encodeAnthropicThinking(AnthropicContentBlock{
					Type:      "thinking",
					Thinking:  block.Thinking,
					Signature: block.Signature,
				})
			}
			if block.Thinking != "" || encrypted != "" {
				item := ResponsesOutput{
					Type:             "reasoning",
					ID:               generateItemID(),
					EncryptedContent: encrypted,
				}
				if block.Thinking != "" {
					item.Content = []ResponsesContentPart{{
						Type: "reasoning_text",
						Text: block.Thinking,
					}}
					item.Summary = []ResponsesSummary{{
						Type: "summary_text",
						Text: block.Thinking,
					}}
				}
				outputs = append(outputs, item)
			}
		case "redacted_thinking":
			if !isRefusal && preserveThinking && block.Data != "" {
				outputs = append(outputs, ResponsesOutput{
					Type: "reasoning",
					ID:   generateItemID(),
					EncryptedContent: encodeAnthropicThinking(AnthropicContentBlock{
						Type: "redacted_thinking",
						Data: block.Data,
					}),
				})
			}
		case "text":
			if !isRefusal && block.Text != "" {
				msgParts = append(msgParts, ResponsesContentPart{
					Type: "output_text",
					Text: block.Text,
				})
			}
		case "tool_use":
			args := "{}"
			if len(block.Input) > 0 {
				args = string(block.Input)
			}
			outputs = append(outputs, ResponsesOutput{
				Type:      "function_call",
				ID:        generateItemID(),
				CallID:    toResponsesCallID(block.ID),
				Name:      block.Name,
				Arguments: args,
				Status:    "completed",
			})
		case "server_tool_use":
			if block.Name != "web_search" {
				continue
			}
			outputs = append(outputs, ResponsesOutput{
				Type:   "web_search_call",
				ID:     generateItemID(),
				Action: &WebSearchAction{Type: "search", Query: extractWebSearchQuery(block.Input)},
				Status: "completed",
			})
		}
	}

	if isRefusal {
		if resp.StopDetails != nil && resp.StopDetails.Explanation != nil && *resp.StopDetails.Explanation != "" {
			outputs = append(outputs, ResponsesOutput{
				Type:   "message",
				ID:     generateItemID(),
				Role:   "assistant",
				Status: "completed",
				Content: []ResponsesContentPart{{
					Type:    "refusal",
					Refusal: *resp.StopDetails.Explanation,
				}},
			})
		}
		if outputs == nil {
			outputs = []ResponsesOutput{}
		}
	} else {
		// Assemble message output item from text parts
		if len(msgParts) > 0 {
			outputs = append(outputs, ResponsesOutput{
				Type:    "message",
				ID:      generateItemID(),
				Role:    "assistant",
				Content: msgParts,
				Status:  "completed",
			})
		}

		if len(outputs) == 0 {
			outputs = append(outputs, ResponsesOutput{
				Type:    "message",
				ID:      generateItemID(),
				Role:    "assistant",
				Content: []ResponsesContentPart{{Type: "output_text", Text: ""}},
				Status:  "completed",
			})
		}
	}
	out.Output = outputs

	// Map stop_reason → status
	out.Status = anthropicStopReasonToResponsesStatus(stopReason, resp.Content)
	if out.Status == "incomplete" {
		if stopReason == "refusal" {
			out.IncompleteDetails = &ResponsesIncompleteDetails{Reason: "content_filter"}
		} else {
			out.IncompleteDetails = &ResponsesIncompleteDetails{Reason: "max_output_tokens"}
		}
	}

	// Usage
	// Anthropic's input_tokens excludes cache_read/cache_creation, while OpenAI
	// Responses' input_tokens is the total including cached tokens. Add them back
	// when converting so downstream consumers see OpenAI semantics.
	totalInputTokens := resp.Usage.InputTokens +
		resp.Usage.CacheReadInputTokens +
		resp.Usage.CacheCreationInputTokens
	out.Usage = &ResponsesUsage{
		InputTokens:              totalInputTokens,
		OutputTokens:             resp.Usage.OutputTokens,
		TotalTokens:              totalInputTokens + resp.Usage.OutputTokens,
		CacheCreationInputTokens: resp.Usage.CacheCreationInputTokens,
		CacheCreation:            resp.Usage.CacheCreation,
	}
	if resp.Usage.CacheReadInputTokens > 0 {
		out.Usage.InputTokensDetails = &ResponsesInputTokensDetails{
			CachedTokens: resp.Usage.CacheReadInputTokens,
		}
	}
	if d := resp.Usage.OutputTokensDetails; d != nil && (d.ThinkingTokens > 0 || d.SafetyTokens > 0) {
		out.Usage.OutputTokensDetails = &ResponsesOutputTokensDetails{
			ReasoningTokens: d.ThinkingTokens,
			SafetyTokens:    d.SafetyTokens,
		}
	}

	return out
}

// anthropicStopReasonToResponsesStatus maps Anthropic stop_reason to Responses status.
func anthropicStopReasonToResponsesStatus(stopReason string, blocks []AnthropicContentBlock) string {
	switch stopReason {
	case "max_tokens", "refusal":
		return "incomplete"
	case "end_turn", "tool_use", "stop_sequence":
		return "completed"
	default:
		return "completed"
	}
}

// ---------------------------------------------------------------------------
// Streaming: AnthropicStreamEvent → []ResponsesStreamEvent (stateful converter)
// ---------------------------------------------------------------------------

// AnthropicEventToResponsesState tracks state for converting a sequence of
// Anthropic SSE events into Responses SSE events.
type AnthropicEventToResponsesState struct {
	ResponseID     string
	Model          string
	Created        int64
	SequenceNumber int

	// CreatedSent tracks whether response.created has been emitted.
	CreatedSent bool
	// CompletedSent tracks whether the terminal event has been emitted.
	CompletedSent bool

	// Current output tracking
	OutputIndex     int
	CurrentItemID   string
	CurrentItemType string // "message" | "function_call" | "reasoning"

	// For message output: accumulate text parts
	ContentIndex int
	// TextAccum accumulates the current text part so that output_text.done and
	// content_part.done can carry the full text (deltas carry increments only).
	TextAccum string

	// For function_call: track per-output info
	CurrentCallID string
	CurrentName   string

	// PendingToolInput holds tool arguments that arrived complete on
	// content_block_start instead of as input_json_delta. It is only consumed at
	// content_block_stop, and only when no delta ever arrived, so a canonical
	// Anthropic stream keeps its exact event sequence.
	PendingToolInput string

	// Content of the currently open item, folded into Outputs when it closes.
	CurrentContent         []ResponsesContentPart // message
	CurrentArgs            string                 // function_call
	CurrentSummary         string                 // reasoning
	CurrentSignature       string                 // reasoning signature
	CurrentRedactedData    string                 // redacted_thinking data
	textAccumBuffer        *strings.Builder
	currentArgsBuffer      *strings.Builder
	currentSummaryBuffer   *strings.Builder
	currentSignatureBuffer *strings.Builder

	// PreserveThinkingSignatures encodes signed thinking and redacted_thinking
	// blocks into reasoning items' EncryptedContent when set.
	PreserveThinkingSignatures bool

	// Outputs accumulates every closed output item so that response.completed
	// can carry the full output list. The OpenAI SDK's get_final_response()
	// parses the terminal event's response directly; without this, clients see
	// an empty output_text.
	Outputs []ResponsesOutput

	// Usage from message_start / message_delta. InputTokens here follows
	// Anthropic semantics (excludes cached tokens); they are added back when
	// emitting the OpenAI Responses usage.
	InputTokens              int
	OutputTokens             int
	CacheReadInputTokens     int
	CacheCreationInputTokens int
	Usage                    AnthropicUsage

	StopReason    string
	StopDetails   *AnthropicStopDetails
	SkippingBlock bool
}

// NewAnthropicEventToResponsesState returns an initialised stream state.
func NewAnthropicEventToResponsesState() *AnthropicEventToResponsesState {
	return &AnthropicEventToResponsesState{
		Created: time.Now().Unix(),
	}
}

// AnthropicEventToResponsesEvents converts a single Anthropic SSE event into
// zero or more Responses SSE events, updating state as it goes.
func AnthropicEventToResponsesEvents(
	evt *AnthropicStreamEvent,
	state *AnthropicEventToResponsesState,
) []ResponsesStreamEvent {
	switch evt.Type {
	case "message_start":
		return anthToResHandleMessageStart(evt, state)
	case "content_block_start":
		return anthToResHandleContentBlockStart(evt, state)
	case "content_block_delta":
		return anthToResHandleContentBlockDelta(evt, state)
	case "content_block_stop":
		return anthToResHandleContentBlockStop(evt, state)
	case "message_delta":
		return anthToResHandleMessageDelta(evt, state)
	case "message_stop":
		return anthToResHandleMessageStop(state)
	default:
		return nil
	}
}

// FinalizeAnthropicResponsesStream emits synthetic termination events if the
// stream ended without a proper message_stop.
func FinalizeAnthropicResponsesStream(state *AnthropicEventToResponsesState) []ResponsesStreamEvent {
	if !state.CreatedSent || state.CompletedSent {
		return nil
	}

	var events []ResponsesStreamEvent

	// Close any open item
	events = append(events, closeCurrentResponsesItem(state)...)

	status, incompleteDetails := anthropicResponsesStreamTerminalState(state.StopReason)
	events = append(events, applyAnthropicResponsesRefusalEvents(state, status, incompleteDetails)...)
	events = append(events, makeResponsesCompletedEvent(state, status, incompleteDetails))
	state.CompletedSent = true
	return events
}

// ResponsesEventToSSE formats a ResponsesStreamEvent as an SSE data line.
func ResponsesEventToSSE(evt ResponsesStreamEvent) (string, error) {
	data, err := json.Marshal(evt)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("event: %s\ndata: %s\n\n", evt.Type, data), nil
}

// --- internal handlers ---

func anthToResHandleMessageStart(evt *AnthropicStreamEvent, state *AnthropicEventToResponsesState) []ResponsesStreamEvent {
	if evt.Message != nil {
		state.ResponseID = evt.Message.ID
		if state.Model == "" {
			state.Model = evt.Message.Model
		}
		state.mergeUsage(evt.Message.Usage)
	}

	if state.CreatedSent {
		return nil
	}
	state.CreatedSent = true

	// Emit response.created
	return []ResponsesStreamEvent{makeResponsesCreatedEvent(state)}
}

func anthToResHandleContentBlockStart(evt *AnthropicStreamEvent, state *AnthropicEventToResponsesState) []ResponsesStreamEvent {
	if evt.ContentBlock == nil {
		return nil
	}
	state.SkippingBlock = false

	var events []ResponsesStreamEvent

	switch evt.ContentBlock.Type {
	case "thinking":
		// 开新 item 前必须先关掉在开的那个，与下面的 tool_use 分支一致。
		// 一个 message item 在它的 text 块 content_block_stop 时是刻意保持打开的
		// （同一 item 里可能还有后续 text 块），所以 thinking 块到来时它仍然开着：
		// 不关就直接被 CurrentItemType/CurrentItemID 覆盖，累积在 CurrentContent
		// 里的助手文本既不会进 state.Outputs，也拿不到 output_item.done，
		// response.completed 于是只带 reasoning——客户端看到的是「成功但无输出」。
		// 交错思考（interleaved-thinking，本仓库在 anthropic-beta 透传里明确支持）
		// 会稳定产生 text → thinking 这个顺序。
		events = append(events, closeCurrentResponsesItem(state)...)

		state.CurrentItemID = generateItemID()
		state.CurrentItemType = "reasoning"
		state.ContentIndex = 0
		state.CurrentSummary = evt.ContentBlock.Thinking
		state.currentSummaryBuffer = nil
		state.CurrentSignature = evt.ContentBlock.Signature
		state.currentSignatureBuffer = nil
		state.CurrentRedactedData = ""

		events = append(events, makeResponsesEvent(state, "response.output_item.added", &ResponsesStreamEvent{
			OutputIndex: state.OutputIndex,
			Item: &ResponsesOutput{
				Type: "reasoning",
				ID:   state.CurrentItemID,
			},
		}))

	case "redacted_thinking":
		if !state.PreserveThinkingSignatures || evt.ContentBlock.Data == "" {
			state.SkippingBlock = true
			return nil
		}
		events = append(events, closeCurrentResponsesItem(state)...)

		state.CurrentItemID = generateItemID()
		state.CurrentItemType = "reasoning"
		state.ContentIndex = 0
		state.CurrentSummary = ""
		state.currentSummaryBuffer = nil
		state.CurrentSignature = ""
		state.currentSignatureBuffer = nil
		state.CurrentRedactedData = evt.ContentBlock.Data

		events = append(events, makeResponsesEvent(state, "response.output_item.added", &ResponsesStreamEvent{
			OutputIndex: state.OutputIndex,
			Item: &ResponsesOutput{
				Type: "reasoning",
				ID:   state.CurrentItemID,
			},
		}))

	case "text":
		// If we don't have an open message item, open one
		if state.CurrentItemType != "message" {
			// 走到这里时 CurrentItemType 只可能是 ""（前一个 reasoning/function_call
			// 已在自己的 content_block_stop 里关闭）；保留这次关闭是为了让三个分支
			// 的「开新 item 前先关旧的」保持同一条不变式，而不是留一个仅 text 例外。
			events = append(events, closeCurrentResponsesItem(state)...)

			state.CurrentItemID = generateItemID()
			state.CurrentItemType = "message"
			state.ContentIndex = 0

			events = append(events, makeResponsesEvent(state, "response.output_item.added", &ResponsesStreamEvent{
				OutputIndex: state.OutputIndex,
				Item: &ResponsesOutput{
					Type:   "message",
					ID:     state.CurrentItemID,
					Role:   "assistant",
					Status: "in_progress",
				},
			}))
		}

		// response.content_part.added must precede the output_text.delta events
		// for that part. The message item is added with content: [], and the
		// OpenAI SDK's accumulating stream helper (client.responses.stream) only
		// appends a content part when it sees content_part.added. Without it the
		// following output_text.delta indexes output.content[content_index] and
		// raises IndexError. Raw event iteration
		// (responses.create(stream=True)) does not accumulate, which is why this
		// went unnoticed.
		events = append(events, makeResponsesEvent(state, "response.content_part.added", &ResponsesStreamEvent{
			OutputIndex:  state.OutputIndex,
			ContentIndex: state.ContentIndex,
			ItemID:       state.CurrentItemID,
			Part:         &ResponsesContentPart{Type: "output_text", Text: ""},
		}))
		state.TextAccum = ""
		state.textAccumBuffer = nil

	case "tool_use":
		// Close previous item if any
		events = append(events, closeCurrentResponsesItem(state)...)

		state.CurrentItemID = generateItemID()
		state.CurrentItemType = "function_call"
		state.CurrentCallID = toResponsesCallID(evt.ContentBlock.ID)
		state.CurrentName = evt.ContentBlock.Name
		// The canonical Anthropic stream leaves input empty here and streams the
		// arguments as input_json_delta, but Anthropic-compatible relays may put
		// the complete arguments on this event and never send a delta. Keep them
		// as a seed rather than emitting now: a delta, if one follows, is
		// authoritative and must not be concatenated onto this JSON.
		state.PendingToolInput = seedToolArguments(evt.ContentBlock.Input)

		events = append(events, makeResponsesEvent(state, "response.output_item.added", &ResponsesStreamEvent{
			OutputIndex: state.OutputIndex,
			Item: &ResponsesOutput{
				Type:   "function_call",
				ID:     state.CurrentItemID,
				CallID: state.CurrentCallID,
				Name:   state.CurrentName,
				Status: "in_progress",
			},
		}))

	case "server_tool_use", "web_search_tool_result":
		// 服务器侧工具块（web_search）：OpenAI Responses 没有对应类型，把
		// server_tool_use 映射为 web_search_call output item（action 携带 query），
		// 配套的 web_search_tool_result 块静默消费（结果已并入文本输出）。回程与
		// Responses→Anthropic 的 resToAnthHandleWebSearchDone 双向对称，claude 客户端
		// 回放会话时搜索历史不再被剥掉。
		if evt.ContentBlock.Type == "web_search_tool_result" || evt.ContentBlock.Name != "web_search" {
			state.SkippingBlock = true
			return nil
		}
		events = append(events, closeCurrentResponsesItem(state)...)

		state.CurrentItemID = generateItemID()
		state.CurrentItemType = "web_search_call"
		state.CurrentCallID = evt.ContentBlock.ID
		state.CurrentName = evt.ContentBlock.Name
		// Input 是 server_tool_use 的 query 载荷（{"query": "..."}）。
		state.CurrentSummary = extractWebSearchQuery(evt.ContentBlock.Input)

	default:
		// Any unrecognized block type is skipped as a unit so its subsequent
		// deltas and content_block_stop never disturb an open prior item.
		state.SkippingBlock = true
		return nil
	}

	return events
}

func anthToResHandleContentBlockDelta(evt *AnthropicStreamEvent, state *AnthropicEventToResponsesState) []ResponsesStreamEvent {
	if state.SkippingBlock || evt.Delta == nil {
		return nil
	}

	switch evt.Delta.Type {
	case "text_delta":
		if evt.Delta.Text == "" {
			return nil
		}
		state.TextAccum = appendStreamString(&state.textAccumBuffer, state.TextAccum, evt.Delta.Text)
		return []ResponsesStreamEvent{makeResponsesEvent(state, "response.output_text.delta", &ResponsesStreamEvent{
			OutputIndex:  state.OutputIndex,
			ContentIndex: state.ContentIndex,
			Delta:        evt.Delta.Text,
			ItemID:       state.CurrentItemID,
		})}

	case "thinking_delta":
		if evt.Delta.Thinking == "" {
			return nil
		}
		state.CurrentSummary = appendStreamString(&state.currentSummaryBuffer, state.CurrentSummary, evt.Delta.Thinking)
		return []ResponsesStreamEvent{makeResponsesEvent(state, "response.reasoning_summary_text.delta", &ResponsesStreamEvent{
			OutputIndex:  state.OutputIndex,
			SummaryIndex: 0,
			Delta:        evt.Delta.Thinking,
			ItemID:       state.CurrentItemID,
		})}

	case "input_json_delta":
		if evt.Delta.PartialJSON == "" || state.CurrentItemType != "function_call" {
			return nil
		}
		// A real delta supersedes whatever content_block_start carried; keeping
		// both would splice two complete JSON documents together.
		state.PendingToolInput = ""
		state.CurrentArgs = appendStreamString(&state.currentArgsBuffer, state.CurrentArgs, evt.Delta.PartialJSON)
		return []ResponsesStreamEvent{makeResponsesEvent(state, "response.function_call_arguments.delta", &ResponsesStreamEvent{
			OutputIndex: state.OutputIndex,
			Delta:       evt.Delta.PartialJSON,
			ItemID:      state.CurrentItemID,
			CallID:      state.CurrentCallID,
			Name:        state.CurrentName,
		})}

	case "signature_delta":
		if state.PreserveThinkingSignatures && state.CurrentItemType == "reasoning" && evt.Delta.Signature != "" {
			state.CurrentSignature = appendStreamString(&state.currentSignatureBuffer, state.CurrentSignature, evt.Delta.Signature)
		}
		return nil
	}

	return nil
}

func anthToResHandleContentBlockStop(evt *AnthropicStreamEvent, state *AnthropicEventToResponsesState) []ResponsesStreamEvent {
	if state.SkippingBlock {
		state.SkippingBlock = false
		return nil
	}
	switch state.CurrentItemType {
	case "reasoning":
		// Emit reasoning summary done (for non-redacted thinking) + output item done
		var events []ResponsesStreamEvent
		if state.CurrentRedactedData == "" {
			events = append(events, makeResponsesEvent(state, "response.reasoning_summary_text.done", &ResponsesStreamEvent{
				OutputIndex:  state.OutputIndex,
				SummaryIndex: 0,
				ItemID:       state.CurrentItemID,
			}))
		}
		events = append(events, closeCurrentResponsesItem(state)...)
		return events

	case "function_call":
		var events []ResponsesStreamEvent
		// No delta ever arrived, so the arguments the upstream put on
		// content_block_start are all there is. Emit them as one delta here so
		// the done event below still repeats exactly what the deltas streamed.
		if state.CurrentArgs == "" && state.PendingToolInput != "" {
			state.CurrentArgs = state.PendingToolInput
			state.currentArgsBuffer = nil
			events = append(events, makeResponsesEvent(state, "response.function_call_arguments.delta", &ResponsesStreamEvent{
				OutputIndex: state.OutputIndex,
				Delta:       state.PendingToolInput,
				ItemID:      state.CurrentItemID,
				CallID:      state.CurrentCallID,
				Name:        state.CurrentName,
			}))
		}
		state.PendingToolInput = ""

		// Emit function_call_arguments.done + output item done.
		events = append(events, makeResponsesEvent(state, "response.function_call_arguments.done", &ResponsesStreamEvent{
			OutputIndex: state.OutputIndex,
			ItemID:      state.CurrentItemID,
			CallID:      state.CurrentCallID,
			Name:        state.CurrentName,
			Arguments:   state.CurrentArgs,
		}))
		events = append(events, closeCurrentResponsesItem(state)...)
		return events

	case "web_search_call":
		// 服务器侧搜索块结束：直接关掉当前 item（状态已在 closeCurrentResponsesItem
		// 里折进 Outputs），不发参数 done（web_search_call 没有参数增量）。
		events := append([]ResponsesStreamEvent(nil), closeCurrentResponsesItem(state)...)
		return events

	case "message":
		// Text block is done: emit output_text.done then content_part.done (the
		// order OpenAI uses), both carrying the part's full text. The message
		// item itself stays open since more blocks may follow.
		text := state.TextAccum
		state.TextAccum = ""
		state.textAccumBuffer = nil
		contentIndex := state.ContentIndex
		state.CurrentContent = append(state.CurrentContent, ResponsesContentPart{Type: "output_text", Text: text})
		// 关掉一个 part 就推进 content_index：上面那句注释说的「item 保持打开，
		// 因为后面可能还有块」正是这里的触发条件。不推进的话，同一 item 里第二个
		// text 块会再发一次 content_part.added(content_index=0)，与第一个 part 撞在
		// 同一下标上——SDK 的累积式 stream helper 按 content[content_index] 写入，
		// 后一个 part 直接覆盖前一个，可见文本丢失。
		// 只在这里推进：新 item 的 content_index 由 closeCurrentResponsesItem 归 0。
		state.ContentIndex++
		return []ResponsesStreamEvent{
			makeResponsesEvent(state, "response.output_text.done", &ResponsesStreamEvent{
				OutputIndex:  state.OutputIndex,
				ContentIndex: contentIndex,
				ItemID:       state.CurrentItemID,
				Text:         text,
			}),
			makeResponsesEvent(state, "response.content_part.done", &ResponsesStreamEvent{
				OutputIndex:  state.OutputIndex,
				ContentIndex: contentIndex,
				ItemID:       state.CurrentItemID,
				Part:         &ResponsesContentPart{Type: "output_text", Text: text},
			}),
		}
	}

	return nil
}

func anthToResHandleMessageDelta(evt *AnthropicStreamEvent, state *AnthropicEventToResponsesState) []ResponsesStreamEvent {
	if evt.Usage != nil {
		state.mergeUsage(*evt.Usage)
	}
	if evt.Delta != nil {
		if evt.Delta.StopReason != "" {
			state.StopReason = evt.Delta.StopReason
		}
		if evt.Delta.StopDetails != nil {
			state.StopDetails = evt.Delta.StopDetails
		}
	}

	return nil
}

func (state *AnthropicEventToResponsesState) mergeUsage(usage AnthropicUsage) {
	state.Usage.InputTokens = state.InputTokens
	state.Usage.OutputTokens = state.OutputTokens
	state.Usage.CacheReadInputTokens = state.CacheReadInputTokens
	state.Usage.CacheCreationInputTokens = state.CacheCreationInputTokens
	state.Usage.Merge(usage)
	state.InputTokens = state.Usage.InputTokens
	state.OutputTokens = state.Usage.OutputTokens
	state.CacheReadInputTokens = state.Usage.CacheReadInputTokens
	state.CacheCreationInputTokens = state.Usage.CacheCreationInputTokens
}

func anthToResHandleMessageStop(state *AnthropicEventToResponsesState) []ResponsesStreamEvent {
	if state.CompletedSent {
		return nil
	}

	var events []ResponsesStreamEvent
	events = append(events, closeCurrentResponsesItem(state)...)

	status, incompleteDetails := anthropicResponsesStreamTerminalState(state.StopReason)
	events = append(events, applyAnthropicResponsesRefusalEvents(state, status, incompleteDetails)...)
	events = append(events, makeResponsesCompletedEvent(state, status, incompleteDetails))
	state.CompletedSent = true
	return events
}

// --- helper functions ---

func anthropicResponsesStreamTerminalState(stopReason string) (string, *ResponsesIncompleteDetails) {
	switch stopReason {
	case "max_tokens":
		return "incomplete", &ResponsesIncompleteDetails{Reason: "max_output_tokens"}
	case "refusal":
		return "incomplete", &ResponsesIncompleteDetails{Reason: "content_filter"}
	default:
		return "completed", nil
	}
}

// applyAnthropicResponsesRefusalEvents prepares terminal output items when an
// Anthropic stream ends with stop_reason="refusal": cleared text/reasoning items
// are removed (executed tool items stay), and any refusal explanation is emitted
// as a Responses refusal message item so both delta readers and final-response
// consumers observe it without forging empty output_text.
func applyAnthropicResponsesRefusalEvents(
	state *AnthropicEventToResponsesState,
	status string,
	incompleteDetails *ResponsesIncompleteDetails,
) []ResponsesStreamEvent {
	if status != "incomplete" || incompleteDetails == nil || incompleteDetails.Reason != "content_filter" {
		return nil
	}
	preserved := make([]ResponsesOutput, 0, len(state.Outputs))
	for _, item := range state.Outputs {
		if item.Type == "message" || item.Type == "reasoning" {
			continue
		}
		preserved = append(preserved, item)
	}
	state.Outputs = preserved

	explanation := ""
	if state.StopDetails != nil && state.StopDetails.Explanation != nil {
		explanation = *state.StopDetails.Explanation
	}
	if explanation == "" {
		return nil
	}
	itemID := generateItemID()
	outIdx := state.OutputIndex
	state.OutputIndex++
	part := ResponsesContentPart{Type: "refusal", Refusal: explanation}
	item := ResponsesOutput{
		Type:    "message",
		ID:      itemID,
		Role:    "assistant",
		Content: []ResponsesContentPart{part},
		Status:  "completed",
	}
	state.Outputs = append(state.Outputs, item)
	return []ResponsesStreamEvent{
		makeResponsesEvent(state, "response.output_item.added", &ResponsesStreamEvent{
			OutputIndex: outIdx,
			Item: &ResponsesOutput{
				Type:   "message",
				ID:     itemID,
				Role:   "assistant",
				Status: "in_progress",
			},
		}),
		makeResponsesEvent(state, "response.content_part.added", &ResponsesStreamEvent{
			OutputIndex:  outIdx,
			ContentIndex: 0,
			ItemID:       itemID,
			Part:         &ResponsesContentPart{Type: "refusal", Refusal: ""},
		}),
		makeResponsesEvent(state, "response.refusal.delta", &ResponsesStreamEvent{
			OutputIndex:  outIdx,
			ContentIndex: 0,
			ItemID:       itemID,
			Delta:        explanation,
		}),
		makeResponsesEvent(state, "response.refusal.done", &ResponsesStreamEvent{
			OutputIndex:  outIdx,
			ContentIndex: 0,
			ItemID:       itemID,
			Refusal:      explanation,
		}),
		makeResponsesEvent(state, "response.content_part.done", &ResponsesStreamEvent{
			OutputIndex:  outIdx,
			ContentIndex: 0,
			ItemID:       itemID,
			Part:         &part,
		}),
		makeResponsesEvent(state, "response.output_item.done", &ResponsesStreamEvent{
			OutputIndex: outIdx,
			Item:        &item,
		}),
	}
}

// seedToolArguments normalizes a tool_use content block's inline input into a
// seed for the streaming converter. Empty, absent and no-argument payloads
// return "" so the existing "{}" fallback still applies and no empty delta is
// synthesized.
func seedToolArguments(input json.RawMessage) string {
	trimmed := strings.TrimSpace(string(input))
	switch trimmed {
	case "", "{}", "null":
		return ""
	}
	return trimmed
}

func closeCurrentResponsesItem(state *AnthropicEventToResponsesState) []ResponsesStreamEvent {
	if state.CurrentItemType == "" {
		return nil
	}

	// Assemble the full item: both output_item.done and response.completed must
	// carry its content. Emitting only {type,id,status} makes SDK-side
	// accumulation produce an empty output.
	item := ResponsesOutput{
		Type:   state.CurrentItemType,
		ID:     state.CurrentItemID,
		Status: "completed",
	}
	switch state.CurrentItemType {
	case "message":
		item.Role = "assistant"
		item.Content = state.CurrentContent
	case "function_call":
		item.CallID = state.CurrentCallID
		item.Name = state.CurrentName
		args := state.CurrentArgs
		if args == "" {
			args = "{}"
		}
		item.Arguments = args
	case "web_search_call":
		item.Action = &WebSearchAction{Type: "search", Query: state.CurrentSummary}
	case "reasoning":
		if state.CurrentSummary != "" {
			item.Content = []ResponsesContentPart{{Type: "reasoning_text", Text: state.CurrentSummary}}
			item.Summary = []ResponsesSummary{{Type: "summary_text", Text: state.CurrentSummary}}
		}
		if state.PreserveThinkingSignatures {
			if state.CurrentRedactedData != "" {
				item.EncryptedContent = encodeAnthropicThinking(AnthropicContentBlock{
					Type: "redacted_thinking",
					Data: state.CurrentRedactedData,
				})
			} else if state.CurrentSignature != "" {
				item.EncryptedContent = encodeAnthropicThinking(AnthropicContentBlock{
					Type:      "thinking",
					Thinking:  state.CurrentSummary,
					Signature: state.CurrentSignature,
				})
			}
		}
	}
	state.Outputs = append(state.Outputs, item)

	// Reset
	state.CurrentItemType = ""
	state.CurrentItemID = ""
	state.CurrentCallID = ""
	state.CurrentName = ""
	state.CurrentContent = nil
	state.CurrentArgs = ""
	state.currentArgsBuffer = nil
	state.PendingToolInput = ""
	state.CurrentSummary = ""
	state.currentSummaryBuffer = nil
	state.CurrentSignature = ""
	state.currentSignatureBuffer = nil
	state.CurrentRedactedData = ""
	state.TextAccum = ""
	state.textAccumBuffer = nil
	state.OutputIndex++
	state.ContentIndex = 0

	return []ResponsesStreamEvent{makeResponsesEvent(state, "response.output_item.done", &ResponsesStreamEvent{
		OutputIndex: state.OutputIndex - 1, // Use the index before increment
		Item:        &item,
	})}
}

func makeResponsesCreatedEvent(state *AnthropicEventToResponsesState) ResponsesStreamEvent {
	seq := state.SequenceNumber
	state.SequenceNumber++
	return ResponsesStreamEvent{
		Type:           "response.created",
		SequenceNumber: seq,
		Response: &ResponsesResponse{
			ID:        state.ResponseID,
			Object:    "response",
			CreatedAt: unixSeconds(state.Created),
			Model:     state.Model,
			Status:    "in_progress",
			Output:    []ResponsesOutput{},
		},
	}
}

func makeResponsesCompletedEvent(
	state *AnthropicEventToResponsesState,
	status string,
	incompleteDetails *ResponsesIncompleteDetails,
) ResponsesStreamEvent {
	seq := state.SequenceNumber
	state.SequenceNumber++

	// Anthropic's input_tokens excludes cache_read/cache_creation; add them
	// back to match OpenAI Responses semantics where input_tokens is the total.
	totalInputTokens := state.InputTokens + state.CacheReadInputTokens + state.CacheCreationInputTokens
	usage := &ResponsesUsage{
		InputTokens:              totalInputTokens,
		OutputTokens:             state.OutputTokens,
		TotalTokens:              totalInputTokens + state.OutputTokens,
		CacheCreationInputTokens: state.CacheCreationInputTokens,
		CacheCreation:            state.Usage.CacheCreation,
	}
	if state.CacheReadInputTokens > 0 {
		usage.InputTokensDetails = &ResponsesInputTokensDetails{
			CachedTokens: state.CacheReadInputTokens,
		}
	}
	if d := state.Usage.OutputTokensDetails; d != nil && (d.ThinkingTokens > 0 || d.SafetyTokens > 0) {
		usage.OutputTokensDetails = &ResponsesOutputTokensDetails{
			ReasoningTokens: d.ThinkingTokens,
			SafetyTokens:    d.SafetyTokens,
		}
	}

	eventType := "response.completed"
	if status == "incomplete" {
		eventType = "response.incomplete"
	}

	// Carry the output items accumulated over the stream. The SDK's
	// get_final_response() reads them straight from the terminal event, so an
	// empty list leaves clients with an empty result.
	outputs := state.Outputs
	if outputs == nil {
		outputs = []ResponsesOutput{}
	}

	return ResponsesStreamEvent{
		Type:           eventType,
		SequenceNumber: seq,
		Response: &ResponsesResponse{
			ID:                state.ResponseID,
			Object:            "response",
			CreatedAt:         unixSeconds(state.Created),
			Model:             state.Model,
			Status:            status,
			Output:            outputs,
			Usage:             usage,
			IncompleteDetails: incompleteDetails,
		},
	}
}

func makeResponsesEvent(state *AnthropicEventToResponsesState, eventType string, template *ResponsesStreamEvent) ResponsesStreamEvent {
	seq := state.SequenceNumber
	state.SequenceNumber++

	evt := *template
	evt.Type = eventType
	evt.SequenceNumber = seq
	return evt
}

func generateResponsesID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "resp_" + hex.EncodeToString(b)
}

func generateItemID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "item_" + hex.EncodeToString(b)
}

// extractWebSearchQuery 从 server_tool_use 块的 Input（{"query": "..."}）里取
// query；形状不符时返回空串（web_search_call 的 action 为空是合法形态）。
func extractWebSearchQuery(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var obj struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return ""
	}
	return obj.Query
}
