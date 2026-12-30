package apicompat

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ---------------------------------------------------------------------------
// Non-streaming: ResponsesResponse → ChatCompletionsResponse
// ---------------------------------------------------------------------------

// ResponsesToChatCompletionsOptions carries output choices that depend on the caller.
type ResponsesToChatCompletionsOptions struct {
	// RequireReasoningContent keeps display summaries out of replayable provider
	// reasoning_content on passback-required targets such as DeepSeek.
	RequireReasoningContent bool
	// AnthropicReasoningDetails adds the signed Anthropic thinking blocks of the
	// response as reasoning_details. Set it only where the request direction
	// replays them, so other paths keep their previous output.
	AnthropicReasoningDetails bool
}

// ResponsesToChatCompletions converts a Responses API response into a Chat
// Completions response. Text output items are concatenated into
// choices[0].message.content; function_call items become tool_calls.
func ResponsesToChatCompletions(resp *ResponsesResponse, model string) *ChatCompletionsResponse {
	return ResponsesToChatCompletionsWithConfig(resp, model, ResponsesToChatCompletionsOptions{})
}

// requireReasoningContent keeps display summaries out of replayable provider
// reasoning_content on passback-required targets such as DeepSeek.
func ResponsesToChatCompletionsWithOptions(resp *ResponsesResponse, model string, requireReasoningContent bool) *ChatCompletionsResponse {
	return ResponsesToChatCompletionsWithConfig(resp, model, ResponsesToChatCompletionsOptions{
		RequireReasoningContent: requireReasoningContent,
	})
}

// ResponsesToChatCompletionsWithConfig is ResponsesToChatCompletions with opts applied.
func ResponsesToChatCompletionsWithConfig(resp *ResponsesResponse, model string, opts ResponsesToChatCompletionsOptions) *ChatCompletionsResponse {
	id := resp.ID
	if id == "" {
		id = generateChatCmplID()
	}

	out := &ChatCompletionsResponse{
		ID:          id,
		Object:      "chat.completion",
		Created:     time.Now().Unix(),
		Model:       model,
		ServiceTier: resp.ServiceTier,
	}

	var contentText string
	var refusalText string
	var reasoningText string
	var reasoningDetails []ChatReasoningDetail
	var reasoningJoiner ReasoningJoiner
	var toolCalls []ChatToolCall

	for index, item := range resp.Output {
		switch item.Type {
		case "message":
			for _, part := range item.Content {
				switch {
				case part.Type == "output_text" && part.Text != "":
					contentText += part.Text
				case part.Type == "refusal" && part.Refusal != "":
					refusalText += part.Refusal
				}
			}
		case "function_call":
			toolCalls = append(toolCalls, ChatToolCall{
				ID:   item.CallID,
				Type: "function",
				Function: ChatFunctionCall{
					Name:      item.Name,
					Arguments: item.Arguments,
				},
			})
		case "reasoning":
			if opts.RequireReasoningContent {
				reasoningText += responsesReasoningContentText(item.Content)
			} else {
				reasoningText += responsesReasoningTextWithJoiner(&reasoningJoiner, index, item.Content, item.Summary)
			}
			if opts.AnthropicReasoningDetails {
				if detail, ok := anthropicThinkingReasoningDetail(item.EncryptedContent, len(reasoningDetails)); ok {
					reasoningDetails = append(reasoningDetails, detail)
				}
			}
		case "web_search_call":
			// silently consumed — results already incorporated into text output
		}
	}

	msg := ChatMessage{Role: "assistant", Refusal: refusalText}
	if len(toolCalls) > 0 {
		msg.ToolCalls = toolCalls
	}
	if contentText != "" {
		raw, _ := json.Marshal(contentText)
		msg.Content = raw
	}
	if reasoningText != "" {
		msg.ReasoningContent = reasoningText
	}
	if len(reasoningDetails) > 0 {
		msg.ReasoningDetails, _ = json.Marshal(reasoningDetails)
	}

	finishReason := responsesStatusToChatFinishReason(resp.Status, resp.IncompleteDetails, toolCalls)

	out.Choices = []ChatChoice{{
		Index:        0,
		Message:      msg,
		FinishReason: finishReason,
	}}

	out.Usage = chatUsageFromResponsesUsage(resp.Usage)

	return out
}

const anthropicReasoningDetailFormat = "anthropic-claude-v1"

// anthropicThinkingReasoningDetail exposes a bridged Anthropic thinking block
// as a reasoning_details entry. The block travels as its opaque envelope: the
// signature covers the thinking text, and a client-visible copy of that text can
// be rewritten on its way out, which would invalidate the signature on replay.
func anthropicThinkingReasoningDetail(encrypted string, index int) (ChatReasoningDetail, bool) {
	if !strings.HasPrefix(encrypted, anthropicThinkingEnvelopePrefix) {
		return ChatReasoningDetail{}, false
	}
	if _, err := decodeAnthropicThinking(encrypted); err != nil {
		return ChatReasoningDetail{}, false
	}
	return ChatReasoningDetail{Type: "reasoning.encrypted", Data: encrypted, Format: anthropicReasoningDetailFormat, Index: index}, true
}

func responsesStatusToChatFinishReason(status string, details *ResponsesIncompleteDetails, toolCalls []ChatToolCall) string {
	switch status {
	case "incomplete":
		if details != nil {
			switch details.Reason {
			case "max_output_tokens":
				return "length"
			case "content_filter":
				return "content_filter"
			}
		}
		return "stop"
	case "completed":
		if len(toolCalls) > 0 {
			return "tool_calls"
		}
		return "stop"
	default:
		return "stop"
	}
}

// ---------------------------------------------------------------------------
// Streaming: ResponsesStreamEvent → []ChatCompletionsChunk (stateful converter)
// ---------------------------------------------------------------------------

// ResponsesEventToChatState tracks state for converting a sequence of Responses
// SSE events into Chat Completions SSE chunks.
type ResponsesEventToChatState struct {
	ID                        string
	Model                     string
	Created                   int64
	ServiceTier               string // upstream tier observed on response events; echoed on chunks
	SentRole                  bool
	SawToolCall               bool
	SawText                   bool
	SawRefusal                bool
	SawReasoningByOutputIndex map[int]bool
	RequireReasoningContent   bool
	ReasoningPartsSeen        map[string]bool
	Finalized                 bool        // true after finish chunk has been emitted
	NextToolCallIndex         int         // next sequential tool_call index to assign
	OutputIndexToToolIndex    map[int]int // Responses output_index → Chat tool_calls index
	OutputIndexToArguments    map[int]string
	argumentBuffers           map[int]*strings.Builder
	reasoningJoiner           ReasoningJoiner
	ToolCallIDToOutputIndex   map[string]int
	IncludeUsage              bool
	Usage                     *ChatUsage
	// AnthropicReasoningDetails emits signed Anthropic thinking blocks as
	// reasoning_details; see ResponsesToChatCompletionsOptions.
	AnthropicReasoningDetails bool
	NextReasoningIndex        int // next reasoning_details index to assign
}

// NewResponsesEventToChatState returns an initialised stream state.
func NewResponsesEventToChatState() *ResponsesEventToChatState {
	return &ResponsesEventToChatState{
		ID:                        generateChatCmplID(),
		Created:                   time.Now().Unix(),
		OutputIndexToToolIndex:    make(map[int]int),
		OutputIndexToArguments:    make(map[int]string),
		ToolCallIDToOutputIndex:   make(map[string]int),
		SawReasoningByOutputIndex: make(map[int]bool),
	}
}

// ResponsesEventToChatChunks converts a single Responses SSE event into zero
// or more Chat Completions chunks, updating state as it goes.
func ResponsesEventToChatChunks(evt *ResponsesStreamEvent, state *ResponsesEventToChatState) []ChatCompletionsChunk {
	if state.Finalized {
		return nil
	}
	switch evt.Type {
	case "response.created":
		return resToChatHandleCreated(evt, state)
	case "response.output_text.delta":
		return resToChatHandleTextDelta(evt, state)
	case "response.refusal.delta":
		return resToChatHandleRefusalDelta(evt, state)
	case "response.output_item.added":
		if evt.OutputIndex == state.reasoningJoiner.item {
			state.reasoningJoiner.item = -1 // the index now belongs to another item
		}
		return resToChatHandleOutputItemAdded(evt, state)
	case "response.output_item.done":
		chunks := resToChatHandleReasoningSnapshot(evt, state)
		chunks = append(chunks, resToChatHandleOutputItemDone(evt, state)...)
		return append(chunks, resToChatHandleToolSnapshot(evt, state)...)
	case "response.function_call_arguments.delta",
		// custom/freeform 工具（如新版 apply_patch）的输入增量与 function_call 参数增量同形，
		// 均按 OutputIndex 累加到对应工具调用。
		"response.custom_tool_call_input.delta":
		return resToChatHandleFuncArgsDelta(evt, state)
	case "response.function_call_arguments.done", "response.custom_tool_call_input.done":
		return resToChatHandleFuncArgsDone(evt, state)
	case "response.reasoning_summary_text.delta",
		// 原始推理文本增量（真实 Codex 客户端消费的 reasoning_text.delta），
		// 与 reasoning summary 一样映射为 reasoning_content。
		"response.reasoning_text.delta":
		return resToChatHandleReasoningDelta(evt, state)
	case "response.reasoning_summary_text.done",
		"response.reasoning_text.done":
		return resToChatHandleReasoningDone(evt, state)
	// response.done 是 Realtime/WS 与项目透传路径使用的终止别名；
	// 普通 Responses HTTP SSE 的公开终止事件仍以 response.completed 为主。
	case "response.completed", "response.done", "response.incomplete", "response.failed", "response.cancelled", "response.canceled":
		return resToChatHandleCompleted(evt, state)
	default:
		return nil
	}
}

// FinalizeResponsesChatStream emits a final chunk with finish_reason if the
// stream ended without a proper completion event (e.g. upstream disconnect).
// It is idempotent: if a completion event already emitted the finish chunk,
// this returns nil.
func FinalizeResponsesChatStream(state *ResponsesEventToChatState) []ChatCompletionsChunk {
	if state.Finalized {
		return nil
	}
	state.Finalized = true

	finishReason := "stop"
	if state.SawToolCall {
		finishReason = "tool_calls"
	}

	chunks := []ChatCompletionsChunk{makeChatFinishChunk(state, finishReason)}

	if state.IncludeUsage && state.Usage != nil {
		chunks = append(chunks, ChatCompletionsChunk{
			ID:          state.ID,
			Object:      "chat.completion.chunk",
			Created:     state.Created,
			Model:       state.Model,
			ServiceTier: state.ServiceTier,
			Choices:     []ChatChunkChoice{},
			Usage:       state.Usage,
		})
	}

	return chunks
}

// ChatChunkToSSE formats a ChatCompletionsChunk as an SSE data line.
func ChatChunkToSSE(chunk ChatCompletionsChunk) (string, error) {
	data, err := json.Marshal(chunk)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("data: %s\n\n", data), nil
}

// --- internal handlers ---

func resToChatHandleCreated(evt *ResponsesStreamEvent, state *ResponsesEventToChatState) []ChatCompletionsChunk {
	if evt.Response != nil {
		if evt.Response.ID != "" {
			state.ID = evt.Response.ID
		}
		if state.Model == "" && evt.Response.Model != "" {
			state.Model = evt.Response.Model
		}
		if evt.Response.ServiceTier != "" {
			state.ServiceTier = evt.Response.ServiceTier
		}
	}
	// Emit the role chunk.
	if state.SentRole {
		return nil
	}
	state.SentRole = true

	role := "assistant"
	return []ChatCompletionsChunk{makeChatDeltaChunk(state, ChatDelta{Role: role})}
}

func resToChatHandleTextDelta(evt *ResponsesStreamEvent, state *ResponsesEventToChatState) []ChatCompletionsChunk {
	if evt.Delta == "" {
		return nil
	}
	state.SawText = true
	content := evt.Delta
	return []ChatCompletionsChunk{makeChatDeltaChunk(state, ChatDelta{Content: &content})}
}

func resToChatHandleRefusalDelta(evt *ResponsesStreamEvent, state *ResponsesEventToChatState) []ChatCompletionsChunk {
	if evt.Delta == "" {
		return nil
	}
	state.SawRefusal = true
	refusal := evt.Delta
	return []ChatCompletionsChunk{makeChatDeltaChunk(state, ChatDelta{Refusal: &refusal})}
}

func resToChatHandleOutputItemAdded(evt *ResponsesStreamEvent, state *ResponsesEventToChatState) []ChatCompletionsChunk {
	// function_call 与 custom_tool_call（custom/freeform 工具）均按工具调用注册，
	// 以便后续 *_input.delta / *_arguments.delta 能映射到正确的工具索引。
	if evt.Item == nil || (evt.Item.Type != "function_call" && evt.Item.Type != "custom_tool_call") {
		return nil
	}
	if _, exists := state.OutputIndexToToolIndex[evt.OutputIndex]; exists {
		return nil
	}

	state.SawToolCall = true
	idx := state.NextToolCallIndex
	state.OutputIndexToToolIndex[evt.OutputIndex] = idx
	if evt.Item.CallID != "" {
		if state.ToolCallIDToOutputIndex == nil {
			state.ToolCallIDToOutputIndex = make(map[string]int)
		}
		state.ToolCallIDToOutputIndex[evt.Item.CallID] = evt.OutputIndex
	}
	state.NextToolCallIndex++

	return []ChatCompletionsChunk{makeChatDeltaChunk(state, ChatDelta{
		ToolCalls: []ChatToolCall{{
			Index: &idx,
			ID:    evt.Item.CallID,
			Type:  "function",
			Function: ChatFunctionCall{
				Name: evt.Item.Name,
			},
		}},
	})}
}

// Completed snapshots can be the only source of a call or its full arguments.
// Reuse the normal registration and suffix logic so deltas are never replayed.
func resToChatHandleToolSnapshot(evt *ResponsesStreamEvent, state *ResponsesEventToChatState) []ChatCompletionsChunk {
	if evt.Item == nil || (evt.Item.Type != "function_call" && evt.Item.Type != "custom_tool_call") {
		return nil
	}
	// Some compatible upstreams omit reasoning items from the terminal output.
	// Match an existing call by identity before using the compacted array index.
	if outputIndex, exists := state.ToolCallIDToOutputIndex[evt.Item.CallID]; exists {
		copy := *evt
		copy.OutputIndex = outputIndex
		evt = &copy
	}
	var chunks []ChatCompletionsChunk
	if !state.SentRole {
		chunks = append(chunks, resToChatHandleCreated(evt, state)...)
	}
	chunks = append(chunks, resToChatHandleOutputItemAdded(evt, state)...)
	arguments := evt.Item.Arguments
	if evt.Item.Type == "custom_tool_call" {
		arguments = evt.Item.Input
	}
	return append(chunks, resToChatHandleFuncArgsDone(&ResponsesStreamEvent{
		Type: "response.function_call_arguments.done", OutputIndex: evt.OutputIndex, Arguments: arguments,
	}, state)...)
}

// resToChatHandleOutputItemDone emits a reasoning item only once it is done,
// because the signature is complete only then.
func resToChatHandleOutputItemDone(evt *ResponsesStreamEvent, state *ResponsesEventToChatState) []ChatCompletionsChunk {
	if !state.AnthropicReasoningDetails || evt.Item == nil || evt.Item.Type != "reasoning" {
		return nil
	}
	detail, ok := anthropicThinkingReasoningDetail(evt.Item.EncryptedContent, state.NextReasoningIndex)
	if !ok {
		return nil
	}
	state.NextReasoningIndex++
	raw, err := json.Marshal([]ChatReasoningDetail{detail})
	if err != nil {
		return nil
	}
	return []ChatCompletionsChunk{makeChatDeltaChunk(state, ChatDelta{ReasoningDetails: raw})}
}

func resToChatHandleFuncArgsDelta(evt *ResponsesStreamEvent, state *ResponsesEventToChatState) []ChatCompletionsChunk {
	if evt.Delta == "" {
		return nil
	}

	idx, ok := state.OutputIndexToToolIndex[evt.OutputIndex]
	if !ok {
		return nil
	}
	state.OutputIndexToArguments[evt.OutputIndex] = appendIndexedStreamString(&state.argumentBuffers, evt.OutputIndex, state.OutputIndexToArguments[evt.OutputIndex], evt.Delta)

	return []ChatCompletionsChunk{makeChatDeltaChunk(state, ChatDelta{
		ToolCalls: []ChatToolCall{{
			Index: &idx,
			Function: ChatFunctionCall{
				Arguments: evt.Delta,
			},
		}},
	})}
}

func resToChatHandleFuncArgsDone(evt *ResponsesStreamEvent, state *ResponsesEventToChatState) []ChatCompletionsChunk {
	idx, ok := state.OutputIndexToToolIndex[evt.OutputIndex]
	if !ok {
		return nil
	}

	completed := evt.Arguments
	if evt.Type == "response.custom_tool_call_input.done" {
		completed = evt.Input
	}
	current := state.OutputIndexToArguments[evt.OutputIndex]
	if completed == "" || !strings.HasPrefix(completed, current) || completed == current {
		return nil
	}

	remainder := completed[len(current):]
	state.OutputIndexToArguments[evt.OutputIndex] = completed
	delete(state.argumentBuffers, evt.OutputIndex)
	return []ChatCompletionsChunk{makeChatDeltaChunk(state, ChatDelta{
		ToolCalls: []ChatToolCall{{
			Index: &idx,
			Function: ChatFunctionCall{
				Arguments: remainder,
			},
		}},
	})}
}

func resToChatHandleReasoningDelta(evt *ResponsesStreamEvent, state *ResponsesEventToChatState) []ChatCompletionsChunk {
	if evt.Delta == "" {
		return nil
	}
	if state.RequireReasoningContent && strings.Contains(evt.Type, "reasoning_summary") {
		return nil
	}
	state.markReasoningPart(evt)
	state.SawReasoningByOutputIndex[evt.OutputIndex] = true
	part := evt.SummaryIndex
	if evt.Type == "response.reasoning_text.delta" {
		part = 0
	}
	reasoning := state.reasoningJoiner.Join(evt.OutputIndex, part, evt.Delta)
	return []ChatCompletionsChunk{makeChatDeltaChunk(state, ChatDelta{ReasoningContent: &reasoning})}
}

func resToChatHandleReasoningDone(evt *ResponsesStreamEvent, state *ResponsesEventToChatState) []ChatCompletionsChunk {
	if evt.Text == "" || (state.RequireReasoningContent && strings.Contains(evt.Type, "reasoning_summary")) || state.reasoningPartSeen(evt) {
		return nil
	}
	state.markReasoningPart(evt)
	state.SawReasoningByOutputIndex[evt.OutputIndex] = true
	part := evt.SummaryIndex
	if evt.Type == "response.reasoning_text.done" {
		part = 0
	}
	reasoning := state.reasoningJoiner.Join(evt.OutputIndex, part, evt.Text)
	return []ChatCompletionsChunk{makeChatDeltaChunk(state, ChatDelta{ReasoningContent: &reasoning})}
}

func resToChatHandleReasoningSnapshot(evt *ResponsesStreamEvent, state *ResponsesEventToChatState) []ChatCompletionsChunk {
	if evt.Item == nil || evt.Item.Type != "reasoning" {
		return nil
	}
	if state.RequireReasoningContent {
		var chunks []ChatCompletionsChunk
		for index, part := range evt.Item.Content {
			if part.Type != "reasoning_text" || part.Text == "" {
				continue
			}
			chunks = append(chunks, resToChatHandleReasoningDone(&ResponsesStreamEvent{
				Type: "response.reasoning_text.done", OutputIndex: evt.OutputIndex, ContentIndex: index, Text: part.Text,
			}, state)...)
		}
		return chunks
	}
	if state.SawReasoningByOutputIndex[evt.OutputIndex] {
		return nil
	}
	text := responsesReasoningTextWithJoiner(&state.reasoningJoiner, evt.OutputIndex, evt.Item.Content, evt.Item.Summary)
	if text == "" {
		return nil
	}
	state.SawReasoningByOutputIndex[evt.OutputIndex] = true
	return []ChatCompletionsChunk{makeChatDeltaChunk(state, ChatDelta{ReasoningContent: &text})}
}

func (state *ResponsesEventToChatState) reasoningPartKey(evt *ResponsesStreamEvent) string {
	kind, index := "content", evt.ContentIndex
	if strings.Contains(evt.Type, "reasoning_summary") {
		kind, index = "summary", evt.SummaryIndex
	}
	return fmt.Sprintf("%d:%s:%d", evt.OutputIndex, kind, index)
}

func (state *ResponsesEventToChatState) reasoningPartSeen(evt *ResponsesStreamEvent) bool {
	return state.ReasoningPartsSeen[state.reasoningPartKey(evt)]
}

func (state *ResponsesEventToChatState) markReasoningPart(evt *ResponsesStreamEvent) {
	if state.ReasoningPartsSeen == nil {
		state.ReasoningPartsSeen = make(map[string]bool)
	}
	if state.SawReasoningByOutputIndex == nil {
		state.SawReasoningByOutputIndex = make(map[int]bool)
	}
	state.ReasoningPartsSeen[state.reasoningPartKey(evt)] = true
}

func resToChatHandleCompleted(evt *ResponsesStreamEvent, state *ResponsesEventToChatState) []ChatCompletionsChunk {
	var chunks []ChatCompletionsChunk
	if evt.Response != nil && (evt.Type == "response.completed" || evt.Type == "response.done" || evt.Type == "response.incomplete") &&
		(evt.Response.Status == "completed" || evt.Response.Status == "incomplete" || evt.Response.Status == "") {
		for outputIndex := range evt.Response.Output {
			// Terminal array positions can differ from streamed output indices.
			// Existing calls match by call_id; reserve negative internal slots for
			// newly recovered calls so they cannot overwrite a streamed sibling.
			chunks = append(chunks, resToChatHandleToolSnapshot(&ResponsesStreamEvent{
				OutputIndex: -outputIndex - 1, Item: &evt.Response.Output[outputIndex],
			}, state)...)
		}
	}
	state.Finalized = true
	finishReason := "stop"

	if evt.Usage != nil {
		state.Usage = chatUsageFromResponsesUsage(evt.Usage)
	}
	if evt.Response != nil {
		if evt.Response.Usage != nil {
			state.Usage = chatUsageFromResponsesUsage(evt.Response.Usage)
		}
		if evt.Response.ServiceTier != "" {
			state.ServiceTier = evt.Response.ServiceTier
		}

		switch evt.Response.Status {
		case "incomplete":
			if evt.Response.IncompleteDetails != nil {
				switch evt.Response.IncompleteDetails.Reason {
				case "max_output_tokens":
					finishReason = "length"
				case "content_filter":
					finishReason = "content_filter"
				}
			}
		case "completed":
			if state.SawToolCall {
				finishReason = "tool_calls"
			}
		}
	} else if state.SawToolCall {
		finishReason = "tool_calls"
	}

	if !state.SawText {
		if text := responsesTerminalText(evt); text != "" {
			chunks = append(chunks, resToChatHandleCreated(evt, state)...)
			chunks = append(chunks, resToChatHandleTextDelta(&ResponsesStreamEvent{Delta: text}, state)...)
		}
	}
	if !state.SawRefusal {
		if refusal := responsesTerminalRefusal(evt); refusal != "" {
			chunks = append(chunks, resToChatHandleCreated(evt, state)...)
			chunks = append(chunks, resToChatHandleRefusalDelta(&ResponsesStreamEvent{Delta: refusal}, state)...)
		}
	}
	chunks = append(chunks, makeChatFinishChunk(state, finishReason))

	if state.IncludeUsage && state.Usage != nil {
		chunks = append(chunks, ChatCompletionsChunk{
			ID:          state.ID,
			Object:      "chat.completion.chunk",
			Created:     state.Created,
			Model:       state.Model,
			ServiceTier: state.ServiceTier,
			Choices:     []ChatChunkChoice{},
			Usage:       state.Usage,
		})
	}

	return chunks
}

// Some upstreams send text only in the terminal snapshot. Callers use this
// only when no text delta was emitted, so normal streams are never replayed.
func responsesTerminalText(evt *ResponsesStreamEvent) string {
	if evt.Response == nil {
		return ""
	}
	switch evt.Type {
	case "response.completed", "response.done", "response.incomplete":
	default:
		return ""
	}
	var text strings.Builder
	for _, item := range evt.Response.Output {
		if item.Type != "message" {
			continue
		}
		for _, part := range item.Content {
			if part.Type == "output_text" {
				_, _ = text.WriteString(part.Text)
			}
		}
	}
	return text.String()
}

func responsesTerminalRefusal(evt *ResponsesStreamEvent) string {
	if evt.Response == nil {
		return ""
	}
	switch evt.Type {
	case "response.completed", "response.done", "response.incomplete":
	default:
		return ""
	}
	var refusal strings.Builder
	for _, item := range evt.Response.Output {
		if item.Type != "message" {
			continue
		}
		for _, part := range item.Content {
			if part.Type == "refusal" {
				_, _ = refusal.WriteString(part.Refusal)
			}
		}
	}
	return refusal.String()
}

func chatUsageFromResponsesUsage(u *ResponsesUsage) *ChatUsage {
	if u == nil {
		return nil
	}
	usage := &ChatUsage{
		PromptTokens:     u.InputTokens,
		CompletionTokens: u.OutputTokens,
		TotalTokens:      u.InputTokens + u.OutputTokens,
		CacheCreation:    u.CacheCreation,
	}
	usage.PromptTokensDetails = promptDetailsFromResponses(u.InputTokensDetails)
	if u.CacheCreationInputTokens > 0 {
		if usage.PromptTokensDetails == nil {
			usage.PromptTokensDetails = &ChatTokenDetails{}
		}
		if usage.PromptTokensDetails.CacheWriteTokens == 0 && usage.PromptTokensDetails.CacheCreationTokens == 0 {
			usage.PromptTokensDetails.CacheCreationTokens = u.CacheCreationInputTokens
		}
	}
	usage.CompletionTokensDetails = completionDetailsFromResponses(u.OutputTokensDetails)
	return usage
}

// promptDetailsFromResponses maps Responses-API input_tokens_details into a
// Chat-Completions prompt_tokens_details. Returns nil when nothing would be
// emitted, so upstreams that do not break down prompt usage stay clean.
func promptDetailsFromResponses(src *ResponsesInputTokensDetails) *ChatTokenDetails {
	if src == nil {
		return nil
	}
	if src.CachedTokens == 0 && src.AudioTokens == 0 && src.CacheCreationTokens == 0 && src.CacheWriteTokens == 0 {
		return nil
	}
	return &ChatTokenDetails{
		CachedTokens:        src.CachedTokens,
		AudioTokens:         src.AudioTokens,
		CacheCreationTokens: src.CacheCreationTokens,
		CacheWriteTokens:    src.CacheWriteTokens,
	}
}

// completionDetailsFromResponses maps Responses-API output_tokens_details
// into a Chat-Completions completion_tokens_details. Mirrors the OpenAI
// official CompletionUsage schema: reasoning_tokens, audio_tokens, and
// the predicted-outputs accepted/rejected counts. Returns nil when nothing
// would be emitted so non-reasoning, non-audio responses stay clean.
func completionDetailsFromResponses(src *ResponsesOutputTokensDetails) *ChatTokenDetails {
	if src == nil {
		return nil
	}
	if src.ReasoningTokens == 0 && src.AudioTokens == 0 &&
		src.AcceptedPredictionTokens == 0 && src.RejectedPredictionTokens == 0 &&
		src.SafetyTokens == 0 {
		return nil
	}
	return &ChatTokenDetails{
		ReasoningTokens:          src.ReasoningTokens,
		AudioTokens:              src.AudioTokens,
		AcceptedPredictionTokens: src.AcceptedPredictionTokens,
		RejectedPredictionTokens: src.RejectedPredictionTokens,
		SafetyTokens:             src.SafetyTokens,
	}
}

func makeChatDeltaChunk(state *ResponsesEventToChatState, delta ChatDelta) ChatCompletionsChunk {
	return ChatCompletionsChunk{
		ID:          state.ID,
		Object:      "chat.completion.chunk",
		Created:     state.Created,
		Model:       state.Model,
		ServiceTier: state.ServiceTier,
		Choices: []ChatChunkChoice{{
			Index:        0,
			Delta:        delta,
			FinishReason: nil,
		}},
	}
}

func makeChatFinishChunk(state *ResponsesEventToChatState, finishReason string) ChatCompletionsChunk {
	empty := ""
	return ChatCompletionsChunk{
		ID:          state.ID,
		Object:      "chat.completion.chunk",
		Created:     state.Created,
		Model:       state.Model,
		ServiceTier: state.ServiceTier,
		Choices: []ChatChunkChoice{{
			Index:        0,
			Delta:        ChatDelta{Content: &empty},
			FinishReason: &finishReason,
		}},
	}
}

// generateChatCmplID returns a "chatcmpl-" prefixed random hex ID.
func generateChatCmplID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "chatcmpl-" + hex.EncodeToString(b)
}

// ---------------------------------------------------------------------------
// BufferedResponseAccumulator: accumulates SSE delta events for non-streaming
// paths where the terminal event may have empty output.
// ---------------------------------------------------------------------------

type bufferedFuncCall struct {
	OutputIndex int
	CallID      string
	Name        string
	Args        strings.Builder
}

// BufferedResponseAccumulator collects content from Responses SSE delta events
// so that non-streaming handlers can reconstruct output when the terminal event
// (response.completed / response.done) carries an empty output array.
type BufferedResponseAccumulator struct {
	text                   strings.Builder
	refusal                strings.Builder
	reasoningContent       strings.Builder
	reasoningContentJoiner ReasoningJoiner
	reasoningSummary       strings.Builder
	reasoningSummaryJoiner ReasoningJoiner
	funcCalls              []*bufferedFuncCall // pointers keep strings.Builder from being copied on growth
	outputIndexToFuncIdx   map[int]int
}

// NewBufferedResponseAccumulator returns an initialised accumulator.
func NewBufferedResponseAccumulator() *BufferedResponseAccumulator {
	return &BufferedResponseAccumulator{
		outputIndexToFuncIdx: make(map[int]int),
	}
}

// ProcessEvent inspects a single Responses SSE event and accumulates any
// content it carries. Only delta events that contribute to the final output
// are handled; all other event types are silently ignored.
func (a *BufferedResponseAccumulator) ProcessEvent(event *ResponsesStreamEvent) {
	switch event.Type {
	case "response.output_text.delta":
		if event.Delta != "" {
			_, _ = a.text.WriteString(event.Delta)
		}
	case "response.refusal.delta":
		if event.Delta != "" {
			_, _ = a.refusal.WriteString(event.Delta)
		}
	case "response.output_item.added", "response.output_item.done":
		if event.Type == "response.output_item.added" {
			if event.OutputIndex == a.reasoningSummaryJoiner.item {
				a.reasoningSummaryJoiner.item = -1
			}
			if event.OutputIndex == a.reasoningContentJoiner.item {
				a.reasoningContentJoiner.item = -1
			}
		}
		if event.Item != nil && (event.Item.Type == "function_call" || event.Item.Type == "custom_tool_call") {
			idx, exists := a.outputIndexToFuncIdx[event.OutputIndex]
			if !exists {
				idx = len(a.funcCalls)
				a.outputIndexToFuncIdx[event.OutputIndex] = idx
				a.funcCalls = append(a.funcCalls, &bufferedFuncCall{OutputIndex: event.OutputIndex})
			}
			call := a.funcCalls[idx]
			if event.Item.CallID != "" {
				call.CallID = event.Item.CallID
			}
			if event.Item.Name != "" {
				call.Name = event.Item.Name
			}
			arguments := event.Item.Arguments
			if event.Item.Type == "custom_tool_call" {
				arguments = event.Item.Input
			}
			if event.Type == "response.output_item.done" && arguments != "" {
				call.Args.Reset()
				_, _ = call.Args.WriteString(arguments)
			}
		}
	case "response.function_call_arguments.delta", "response.custom_tool_call_input.delta":
		if event.Delta != "" {
			if idx, ok := a.outputIndexToFuncIdx[event.OutputIndex]; ok {
				_, _ = a.funcCalls[idx].Args.WriteString(event.Delta)
			}
		}
	case "response.function_call_arguments.done", "response.custom_tool_call_input.done":
		completed := event.Arguments
		if event.Type == "response.custom_tool_call_input.done" {
			completed = event.Input
		}
		if completed != "" {
			if idx, ok := a.outputIndexToFuncIdx[event.OutputIndex]; ok {
				a.funcCalls[idx].Args.Reset()
				_, _ = a.funcCalls[idx].Args.WriteString(completed)
			}
		}
	case "response.reasoning_text.delta":
		if event.Delta != "" {
			_, _ = a.reasoningContent.WriteString(a.reasoningContentJoiner.Join(event.OutputIndex, 0, event.Delta))
		}
	case "response.reasoning_summary_text.delta":
		if event.Delta != "" {
			_, _ = a.reasoningSummary.WriteString(a.reasoningSummaryJoiner.Join(event.OutputIndex, event.SummaryIndex, event.Delta))
		}
	}
}

// HasContent reports whether any content has been accumulated.
func (a *BufferedResponseAccumulator) HasContent() bool {
	return a.text.Len() > 0 || a.refusal.Len() > 0 || len(a.funcCalls) > 0 ||
		a.reasoningContent.Len() > 0 || a.reasoningSummary.Len() > 0
}

// BuildMessageOutput builds an assistant message output item from accumulated
// output_text / refusal deltas when any were observed.
func (a *BufferedResponseAccumulator) BuildMessageOutput() (ResponsesOutput, bool) {
	if a == nil || (a.text.Len() == 0 && a.refusal.Len() == 0) {
		return ResponsesOutput{}, false
	}
	var content []ResponsesContentPart
	if a.text.Len() > 0 {
		content = append(content, ResponsesContentPart{Type: "output_text", Text: a.text.String()})
	}
	if a.refusal.Len() > 0 {
		content = append(content, ResponsesContentPart{Type: "refusal", Refusal: a.refusal.String()})
	}
	return ResponsesOutput{
		Type:    "message",
		Role:    "assistant",
		Content: content,
	}, true
}

// BuildOutput constructs a []ResponsesOutput from the accumulated delta
// content. The order matches what ResponsesToChatCompletions expects:
// reasoning → message → function_calls.
func (a *BufferedResponseAccumulator) BuildOutput() []ResponsesOutput {
	var out []ResponsesOutput

	if a.reasoningContent.Len() > 0 || a.reasoningSummary.Len() > 0 {
		item := ResponsesOutput{Type: "reasoning"}
		if a.reasoningContent.Len() > 0 {
			item.Content = []ResponsesContentPart{{
				Type: "reasoning_text",
				Text: a.reasoningContent.String(),
			}}
		}
		if a.reasoningSummary.Len() > 0 {
			item.Summary = []ResponsesSummary{{
				Type: "summary_text",
				Text: a.reasoningSummary.String(),
			}}
		}
		out = append(out, item)
	}

	if msg, ok := a.BuildMessageOutput(); ok {
		out = append(out, msg)
	}

	for i := range a.funcCalls {
		out = append(out, ResponsesOutput{
			Type:      "function_call",
			CallID:    a.funcCalls[i].CallID,
			Name:      a.funcCalls[i].Name,
			Arguments: a.funcCalls[i].Args.String(),
		})
	}

	return out
}

// SupplementResponseOutput fills resp.Output from accumulated stream content
// when the terminal event delivered an empty output array. It also fills empty
// function-call arguments from authoritative argument-done events.
func (a *BufferedResponseAccumulator) SupplementResponseOutput(resp *ResponsesResponse) {
	if resp == nil {
		return
	}
	if len(resp.Output) == 0 {
		if resp.Status == "incomplete" && resp.IncompleteDetails != nil && resp.IncompleteDetails.Reason == "content_filter" {
			return
		}
		if a.HasContent() {
			resp.Output = a.BuildOutput()
		}
		return
	}

	for outputIndex := range resp.Output {
		item := &resp.Output[outputIndex]
		if item.Type != "function_call" || item.Arguments != "" {
			continue
		}
		for funcIndex := range a.funcCalls {
			call := a.funcCalls[funcIndex]
			matchesCallID := item.CallID != "" && item.CallID == call.CallID
			if !matchesCallID && call.OutputIndex != outputIndex {
				continue
			}
			if call.Args.Len() > 0 {
				item.Arguments = call.Args.String()
			}
			break
		}
	}
}
