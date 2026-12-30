// Package apicompat provides type definitions and conversion utilities for
// translating between Anthropic Messages and OpenAI Responses API formats.
// It enables multi-protocol support so that clients using different API
// formats can be served through a unified gateway.
package apicompat

import (
	"bytes"
	"encoding/json"
	"sync/atomic"
)

// ---------------------------------------------------------------------------
// Anthropic Messages API types
// ---------------------------------------------------------------------------

// AnthropicRequest is the request body for POST /v1/messages.
type AnthropicRequest struct {
	CacheControl *AnthropicCacheControl `json:"cache_control,omitempty"`
	Model        string                 `json:"model"`
	MaxTokens    int                    `json:"max_tokens"`
	System       json.RawMessage        `json:"system,omitempty"` // string or []AnthropicContentBlock
	Messages     []AnthropicMessage     `json:"messages"`
	Tools        []AnthropicTool        `json:"tools,omitempty"`
	Stream       bool                   `json:"stream,omitempty"`
	Temperature  *float64               `json:"temperature,omitempty"`
	TopP         *float64               `json:"top_p,omitempty"`
	StopSeqs     []string               `json:"stop_sequences,omitempty"`
	Thinking     *AnthropicThinking     `json:"thinking,omitempty"`
	ToolChoice   json.RawMessage        `json:"tool_choice,omitempty"`
	// Metadata 会被原样透传给上游。OAuth/Claude-Code 路径依赖 metadata.user_id
	// 参与上游的"是否为官方 Claude Code 请求"判定；如果经由本结构体重新序列化
	// 时丢弃该字段，网关侧后续的 metadata 重写(ensureClaudeOAuthMetadataUserID/
	// RewriteUserIDWithMasking) 在 body 里拿不到起点，就无法重建一个合法的
	// user_id，进而导致请求被归类为第三方 app。
	Metadata           json.RawMessage        `json:"metadata,omitempty"`
	OutputConfig       *AnthropicOutputConfig `json:"output_config,omitempty"`
	PromptCacheOptions json.RawMessage        `json:"prompt_cache_options,omitempty"`
	SafetyCheck        json.RawMessage        `json:"safety_check,omitempty"`
}

// AnthropicOutputConfig controls output generation parameters.
type AnthropicOutputConfig struct {
	Effort string `json:"effort,omitempty"` // "low" | "medium" | "high" | "max"
}

// AnthropicThinking configures extended thinking in the Anthropic API.
type AnthropicThinking struct {
	Type         string `json:"type"`                    // "enabled" | "adaptive" | "disabled"
	BudgetTokens int    `json:"budget_tokens,omitempty"` // max thinking tokens
}

// AnthropicMessage is a single message in the Anthropic conversation.
type AnthropicMessage struct {
	Role    string          `json:"role"` // "user" | "assistant"
	Content json.RawMessage `json:"content"`
}

// AnthropicContentBlock is one block inside a message's content array.
type AnthropicContentBlock struct {
	Type string `json:"type"`

	CacheControl *AnthropicCacheControl `json:"cache_control,omitempty"`

	// type=text
	Text string `json:"text,omitempty"`

	// type=thinking
	Thinking string `json:"thinking,omitempty"`
	// Signature carries provider encrypted reasoning (e.g. xAI encrypted_content)
	// so multi-turn Claude clients can round-trip it back on subsequent turns.
	Signature string `json:"signature,omitempty"`

	// type=redacted_thinking
	Data string `json:"data,omitempty"`

	// type=image, video
	Source *AnthropicImageSource `json:"source,omitempty"`

	// type=tool_use
	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`

	// type=tool_result
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"` // string or []AnthropicContentBlock
	IsError   bool            `json:"is_error,omitempty"`
}

func (b AnthropicContentBlock) MarshalJSON() ([]byte, error) {
	type anthropicContentBlock AnthropicContentBlock
	base := struct {
		anthropicContentBlock
	}{anthropicContentBlock: anthropicContentBlock(b)}

	switch b.Type {
	case "text":
		return json.Marshal(struct {
			Text string `json:"text"`
			anthropicContentBlock
		}{Text: b.Text, anthropicContentBlock: anthropicContentBlock(b)})
	case "thinking":
		// Anthropic 的 thinking 块始终带 signature。omitempty 丢掉空键后，Grok Build 会报 missing field signature。
		return json.Marshal(struct {
			Thinking  string `json:"thinking"`
			Signature string `json:"signature"`
			anthropicContentBlock
		}{Thinking: b.Thinking, Signature: b.Signature, anthropicContentBlock: anthropicContentBlock(b)})
	default:
		return json.Marshal(base)
	}
}

// AnthropicImageSource describes the source data for an image content block.
type AnthropicImageSource struct {
	Type      string `json:"type"` // "base64" | "url"
	MediaType string `json:"media_type,omitempty"`
	Data      string `json:"data,omitempty"`
	URL       string `json:"url,omitempty"`
}

// AnthropicTool describes a tool available to the model.
type AnthropicTool struct {
	Type         string                 `json:"type,omitempty"` // e.g. "web_search_20250305" for server tools
	Name         string                 `json:"name"`
	Description  string                 `json:"description,omitempty"`
	InputSchema  json.RawMessage        `json:"input_schema,omitempty"` // JSON Schema object
	CacheControl *AnthropicCacheControl `json:"cache_control,omitempty"`
}

// AnthropicCacheControl 对应 Anthropic API 的 cache_control 字段。
// ttl 默认由调用方决定；本项目策略见 claude.DefaultCacheControlTTL。
type AnthropicCacheControl struct {
	Type string `json:"type"`          // "ephemeral"
	TTL  string `json:"ttl,omitempty"` // "5m" / "1h" / 省略=默认 5m（由 Anthropic 判定）
}

// AnthropicResponse is the non-streaming response from POST /v1/messages.
//
// StopReason is a pointer so streaming message_start can emit JSON null
// (official Anthropic wire format). A plain string zero-value would marshal as
// "" which strict clients treat as invalid mid-stream state.
type AnthropicResponse struct {
	ID           string                  `json:"id"`
	Type         string                  `json:"type"` // "message"
	Role         string                  `json:"role"` // "assistant"
	Content      []AnthropicContentBlock `json:"content"`
	Model        string                  `json:"model"`
	StopReason   *string                 `json:"stop_reason"`
	StopDetails  *AnthropicStopDetails   `json:"stop_details,omitempty"`
	StopSequence *string                 `json:"stop_sequence,omitempty"`
	Usage        AnthropicUsage          `json:"usage"`
}

// AnthropicStopDetails carries structured refusal details when stop_reason="refusal".
type AnthropicStopDetails struct {
	Type        string  `json:"type"`
	Category    *string `json:"category"`
	Explanation *string `json:"explanation"`
}

// AnthropicOutputTokensDetails breaks down Anthropic output tokens (e.g. DeepSeek
// thinking_tokens and safety_tokens).
type AnthropicOutputTokensDetails struct {
	ThinkingTokens int `json:"thinking_tokens,omitempty"`
	SafetyTokens   int `json:"safety_tokens,omitempty"`
}

// AnthropicStopReasonPtr returns a non-nil pointer to s for final stop reasons.
func AnthropicStopReasonPtr(s string) *string {
	return &s
}

// AnthropicStopReasonString returns the stop reason value, or "" when unset/null.
func AnthropicStopReasonString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// AnthropicPromptTokensDetails holds OpenAI-compatible prompt token details
// occasionally included by Anthropic-compatible providers.
type AnthropicPromptTokensDetails struct {
	CachedTokens int `json:"cached_tokens,omitempty"`
}

// AnthropicUsage holds token counts in Anthropic format.
type AnthropicUsage struct {
	InputTokens                     int                     `json:"input_tokens"`
	OutputTokens                    int                     `json:"output_tokens"`
	CacheCreationInputTokens        int                     `json:"cache_creation_input_tokens"`
	CacheReadInputTokens            int                     `json:"cache_read_input_tokens"`
	CacheCreation                   *AnthropicCacheCreation `json:"cache_creation,omitempty"`
	inputTokensPresent              bool
	outputTokensPresent             bool
	cacheCreationInputTokensPresent bool
	cacheReadInputTokensPresent     bool
	// Anthropic-compatible providers can also expose their native OpenAI-style
	// total/cache fields. Preserve them so callers can normalize provider totals
	// into Anthropic's mutually-exclusive billing buckets.
	PromptTokens          int                           `json:"prompt_tokens,omitempty"`
	CachedTokens          int                           `json:"cached_tokens,omitempty"`
	PromptTokensDetails   *AnthropicPromptTokensDetails `json:"prompt_tokens_details,omitempty"`
	PromptCacheHitTokens  *int                          `json:"prompt_cache_hit_tokens,omitempty"`
	PromptCacheMissTokens *int                          `json:"prompt_cache_miss_tokens,omitempty"`
	// ServerToolUse 承载 Anthropic 内置服务端工具的累计调用计数。目前只有
	// web_search 参与按次计费（usage.server_tool_use.web_search_requests），
	// 它是 token 计费之外的叠加项，不能替代 token 计量（issue #491）。
	ServerToolUse       *AnthropicServerToolUse       `json:"server_tool_use,omitempty"`
	OutputTokensDetails *AnthropicOutputTokensDetails `json:"output_tokens_details,omitempty"`
}

// AnthropicServerToolUse 是 Anthropic usage 里的服务端内置工具计数块。
type AnthropicServerToolUse struct {
	WebSearchRequests *int `json:"web_search_requests,omitempty"`
}

// AnthropicCacheCreation retains the upstream TTL buckets. Pointers distinguish
// omitted streaming fields from explicit zeroes that replace an earlier value.
type AnthropicCacheCreation struct {
	Ephemeral5mInputTokens *int `json:"ephemeral_5m_input_tokens,omitempty"`
	Ephemeral1hInputTokens *int `json:"ephemeral_1h_input_tokens,omitempty"`
}

func (u *AnthropicUsage) UnmarshalJSON(data []byte) error {
	type usageAlias AnthropicUsage
	var wire struct {
		usageAlias
		InputTokens              *int `json:"input_tokens"`
		OutputTokens             *int `json:"output_tokens"`
		CacheCreationInputTokens *int `json:"cache_creation_input_tokens"`
		CacheReadInputTokens     *int `json:"cache_read_input_tokens"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*u = AnthropicUsage(wire.usageAlias)
	if wire.InputTokens != nil {
		u.InputTokens = *wire.InputTokens
		u.inputTokensPresent = true
	}
	if wire.OutputTokens != nil {
		u.OutputTokens = *wire.OutputTokens
		u.outputTokensPresent = true
	}
	if wire.CacheCreationInputTokens != nil {
		u.CacheCreationInputTokens = *wire.CacheCreationInputTokens
		u.cacheCreationInputTokensPresent = true
	}
	if wire.CacheReadInputTokens != nil {
		u.CacheReadInputTokens = *wire.CacheReadInputTokens
		u.cacheReadInputTokensPresent = true
	}
	return nil
}

func (u AnthropicUsage) HasInputTokens() bool {
	return u.inputTokensPresent || u.InputTokens != 0
}

func (u AnthropicUsage) HasOutputTokens() bool {
	return u.outputTokensPresent || u.OutputTokens != 0
}

func (u AnthropicUsage) HasCacheCreationInputTokens() bool {
	return u.cacheCreationInputTokensPresent || u.CacheCreationInputTokens != 0
}

func (u AnthropicUsage) HasCacheReadInputTokens() bool {
	return u.cacheReadInputTokensPresent || u.CacheReadInputTokens != 0
}

// HasPositiveCacheTokens reports whether this usage event itself carries a
// positive cache bucket (including OpenAI-style aliases used by
// Anthropic-compatible providers).
//
// It separates a cumulative message_delta restatement from a placeholder zero:
// a provider that reports the final split in message_delta also reports the
// cached portion, so an explicit input_tokens=0 in the same event is
// authoritative (upstream issue #8407: message_start only carried a pre-cache
// estimate). A delta that merely re-serializes usage with a zero value for
// input_tokens - while reporting no cache tokens at all - must not erase the
// message_start input, which would drop the whole uncached-input bucket from
// billing.
func (u AnthropicUsage) HasPositiveCacheTokens() bool {
	if u.CacheReadInputTokens > 0 || u.CacheCreationInputTokens > 0 || u.CachedTokens > 0 {
		return true
	}
	if u.CacheCreation != nil {
		if u.CacheCreation.Ephemeral5mInputTokens != nil && *u.CacheCreation.Ephemeral5mInputTokens > 0 {
			return true
		}
		if u.CacheCreation.Ephemeral1hInputTokens != nil && *u.CacheCreation.Ephemeral1hInputTokens > 0 {
			return true
		}
	}
	if u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens > 0 {
		return true
	}
	if u.PromptCacheHitTokens != nil && *u.PromptCacheHitTokens > 0 {
		return true
	}
	return false
}

// Merge applies cumulative usage from a streaming event. Missing fields retain
// their preceding values; explicit zeroes clear them rather than double billing.
// An explicit input_tokens=0 only replaces the earlier input value when the same
// event also carries a positive cache bucket (see HasPositiveCacheTokens).
func (u *AnthropicUsage) Merge(src AnthropicUsage) {
	hasPositiveInput := src.InputTokens > 0 || src.HasPositiveCacheTokens()
	if src.HasInputTokens() && (src.InputTokens != 0 || src.HasPositiveCacheTokens()) {
		u.InputTokens, u.inputTokensPresent = src.InputTokens, true
	}
	if src.HasOutputTokens() {
		u.OutputTokens, u.outputTokensPresent = src.OutputTokens, true
	}
	if src.HasCacheCreationInputTokens() && (src.CacheCreationInputTokens != 0 || hasPositiveInput) {
		u.CacheCreationInputTokens, u.cacheCreationInputTokensPresent = src.CacheCreationInputTokens, true
		if src.CacheCreationInputTokens == 0 && src.CacheCreation == nil {
			u.CacheCreation = nil
		}
	}
	if src.HasCacheReadInputTokens() && (src.CacheReadInputTokens != 0 || hasPositiveInput) {
		u.CacheReadInputTokens, u.cacheReadInputTokensPresent = src.CacheReadInputTokens, true
	}
	if src.CacheCreation != nil {
		placeholderZeroTTL := !hasPositiveInput &&
			(src.HasInputTokens() || src.HasCacheCreationInputTokens() || src.HasCacheReadInputTokens())
		var detail AnthropicCacheCreation
		if u.CacheCreation != nil {
			detail = *u.CacheCreation
		}
		updatedDetail := false
		if src.CacheCreation.Ephemeral5mInputTokens != nil && (*src.CacheCreation.Ephemeral5mInputTokens > 0 || !placeholderZeroTTL) {
			detail.Ephemeral5mInputTokens = src.CacheCreation.Ephemeral5mInputTokens
			updatedDetail = true
		}
		if src.CacheCreation.Ephemeral1hInputTokens != nil && (*src.CacheCreation.Ephemeral1hInputTokens > 0 || !placeholderZeroTTL) {
			detail.Ephemeral1hInputTokens = src.CacheCreation.Ephemeral1hInputTokens
			updatedDetail = true
		}
		if updatedDetail {
			u.CacheCreation = &detail
		}
		if !src.HasCacheCreationInputTokens() && updatedDetail {
			u.CacheCreationInputTokens = 0
			if detail.Ephemeral5mInputTokens != nil {
				u.CacheCreationInputTokens += max(*detail.Ephemeral5mInputTokens, 0)
			}
			if detail.Ephemeral1hInputTokens != nil {
				u.CacheCreationInputTokens += max(*detail.Ephemeral1hInputTokens, 0)
			}
		}
	}
	// server_tool_use.web_search_requests 是累计值：message_start 与
	// message_delta 都可能带，取最大而不是累加，避免把同一批检索计成两倍。
	if src.ServerToolUse != nil && src.ServerToolUse.WebSearchRequests != nil {
		incoming := max(*src.ServerToolUse.WebSearchRequests, 0)
		current := 0
		if u.ServerToolUse != nil && u.ServerToolUse.WebSearchRequests != nil {
			current = max(*u.ServerToolUse.WebSearchRequests, 0)
		}
		merged := max(incoming, current)
		u.ServerToolUse = &AnthropicServerToolUse{WebSearchRequests: &merged}
	}
	if src.OutputTokensDetails != nil {
		var detail AnthropicOutputTokensDetails
		if u.OutputTokensDetails != nil {
			detail = *u.OutputTokensDetails
		}
		if src.OutputTokensDetails.ThinkingTokens > 0 {
			detail.ThinkingTokens = src.OutputTokensDetails.ThinkingTokens
		}
		if src.OutputTokensDetails.SafetyTokens > 0 {
			detail.SafetyTokens = src.OutputTokensDetails.SafetyTokens
		}
		u.OutputTokensDetails = &detail
	}
}

// WebSearchRequests 返回内置检索工具（web_search）的累计调用次数，缺省 0。
func (u AnthropicUsage) WebSearchRequests() int {
	if u.ServerToolUse == nil || u.ServerToolUse.WebSearchRequests == nil {
		return 0
	}
	return max(*u.ServerToolUse.WebSearchRequests, 0)
}

// ---------------------------------------------------------------------------
// Anthropic SSE event types
// ---------------------------------------------------------------------------

// AnthropicStreamEvent is a single SSE event in the Anthropic streaming protocol.
type AnthropicStreamEvent struct {
	Type string `json:"type"`

	// message_start
	Message *AnthropicResponse `json:"message,omitempty"`

	// content_block_start
	Index        *int                   `json:"index,omitempty"`
	ContentBlock *AnthropicContentBlock `json:"content_block,omitempty"`

	// content_block_delta
	Delta *AnthropicDelta `json:"delta,omitempty"`

	// message_delta
	Usage *AnthropicUsage `json:"usage,omitempty"`
}

// AnthropicDelta carries incremental content in streaming events.
type AnthropicDelta struct {
	Type string `json:"type,omitempty"` // "text_delta" | "input_json_delta" | "thinking_delta" | "signature_delta"

	// text_delta
	Text string `json:"text,omitempty"`

	// input_json_delta
	PartialJSON string `json:"partial_json,omitempty"`

	// thinking_delta
	Thinking string `json:"thinking,omitempty"`

	// signature_delta
	Signature string `json:"signature,omitempty"`

	// compaction_delta
	Content string `json:"content,omitempty"`

	// message_delta fields
	StopReason   string                `json:"stop_reason,omitempty"`
	StopDetails  *AnthropicStopDetails `json:"stop_details,omitempty"`
	StopSequence *string               `json:"stop_sequence,omitempty"`
}

// ---------------------------------------------------------------------------
// OpenAI Responses API types
// ---------------------------------------------------------------------------

// ResponsesRequest is the request body for POST /v1/responses.
type ResponsesRequest struct {
	CacheControl       *AnthropicCacheControl `json:"cache_control,omitempty"`
	Model              string                 `json:"model"`
	Instructions       string                 `json:"instructions,omitempty"`
	Input              json.RawMessage        `json:"input"` // string or []ResponsesInputItem
	MaxOutputTokens    *int                   `json:"max_output_tokens,omitempty"`
	Temperature        *float64               `json:"temperature,omitempty"`
	TopP               *float64               `json:"top_p,omitempty"`
	Stream             bool                   `json:"stream,omitempty"`
	Tools              []ResponsesTool        `json:"tools,omitempty"`
	Include            []string               `json:"include,omitempty"`
	Store              *bool                  `json:"store,omitempty"`
	Background         *bool                  `json:"background,omitempty"`
	ParallelToolCalls  *bool                  `json:"parallel_tool_calls,omitempty"`
	Reasoning          *ResponsesReasoning    `json:"reasoning,omitempty"`
	Text               *ResponsesText         `json:"text,omitempty"`
	ToolChoice         json.RawMessage        `json:"tool_choice,omitempty"`
	ServiceTier        string                 `json:"service_tier,omitempty"`
	PromptCacheOptions json.RawMessage        `json:"prompt_cache_options,omitempty"`
	PromptCacheKey     string                 `json:"prompt_cache_key,omitempty"`
	PreviousResponseID string                 `json:"previous_response_id,omitempty"`
	SafetyCheck        json.RawMessage        `json:"safety_check,omitempty"`
}

// ResponsesReasoning configures reasoning effort in the Responses API.
type ResponsesReasoning struct {
	Effort       string          `json:"effort,omitempty"`       // "low" | "medium" | "high" | "xhigh" | "max" | "disabled"
	Summary      string          `json:"summary,omitempty"`      // "auto" | "concise" | "detailed"
	Experimental json.RawMessage `json:"experimental,omitempty"` // e.g. {"persistent":{"deadline":"24h"}}
	Context      string          `json:"context,omitempty"`
}

// ResponsesText configures text output options in the Responses API.
type ResponsesText struct {
	Format    json.RawMessage `json:"format,omitempty"`
	Verbosity string          `json:"verbosity,omitempty"` // "low" | "medium" | "high"
}

// ResponsesInputItem is one item in the Responses API input array.
// The Type field determines which other fields are populated.
type ResponsesInputItem struct {
	CacheControl *AnthropicCacheControl `json:"cache_control,omitempty"`
	// Common
	Type string `json:"type,omitempty"` // "message" for role-based messages

	// Role-based messages (developer/system/user/assistant)
	Role    string          `json:"role,omitempty"`
	Content json.RawMessage `json:"content,omitempty"` // string or []ResponsesContentPart

	// type=reasoning (multi-turn replay of encrypted reasoning)
	EncryptedContent string `json:"encrypted_content,omitempty"`
	// Summary carries plaintext thinking for relays that have no encrypted
	// reasoning blob. It must not be folded into the assistant message body.
	Summary []ResponsesSummary `json:"summary,omitempty"`

	// type=function_call or type=custom_tool_call
	CallID    string `json:"call_id,omitempty"`
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
	Input     string `json:"input,omitempty"`
	ID        string `json:"id,omitempty"`

	// type=function_call_output
	Output    string `json:"output,omitempty"`
	outputRaw json.RawMessage

	// type=web_search_call：线上 action 对象（{type, query}），保留原文供
	// Responses→Anthropic 回放合成 server_tool_use 块。
	actionRaw json.RawMessage
}

func (i *ResponsesInputItem) UnmarshalJSON(data []byte) error {
	type alias ResponsesInputItem
	var wire struct {
		*alias
		Arguments json.RawMessage `json:"arguments"`
		Output    json.RawMessage `json:"output"`
		Action    json.RawMessage `json:"action"`
	}

	*i = ResponsesInputItem{}
	wire.alias = (*alias)(i)
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}

	if args := bytes.TrimSpace(wire.Arguments); len(args) > 0 && !bytes.Equal(args, []byte("null")) {
		if err := json.Unmarshal(args, &i.Arguments); err != nil {
			i.Arguments = string(args)
		}
	}

	if action := bytes.TrimSpace(wire.Action); len(action) > 0 && !bytes.Equal(action, []byte("null")) {
		i.actionRaw = append(i.actionRaw[:0], action...)
	}

	output := bytes.TrimSpace(wire.Output)
	if len(output) == 0 || bytes.Equal(output, []byte("null")) {
		return nil
	}
	if err := json.Unmarshal(output, &i.Output); err == nil {
		return nil
	}

	i.outputRaw = append(i.outputRaw[:0], output...)
	i.Output = string(output)
	return nil
}

func (i ResponsesInputItem) MarshalJSON() ([]byte, error) {
	type alias ResponsesInputItem
	if len(i.outputRaw) == 0 {
		return json.Marshal(alias(i))
	}
	return json.Marshal(struct {
		alias
		Output json.RawMessage `json:"output"`
	}{alias: alias(i), Output: i.outputRaw})
}

// ResponsesContentPart is a typed content part in a Responses message.
type ResponsesContentPart struct {
	CacheControl          *AnthropicCacheControl `json:"cache_control,omitempty"`
	PromptCacheBreakpoint json.RawMessage        `json:"prompt_cache_breakpoint,omitempty"`
	Type                  string                 `json:"type"` // "input_text" | "output_text" | "refusal" | "input_image" | "input_video" | "input_video_reference" | "input_audio" | "input_file"
	Text                  string                 `json:"text,omitempty"`
	Refusal               string                 `json:"refusal,omitempty"`
	ImageURL              string                 `json:"image_url,omitempty"` // data URI or HTTP(S) URL for input_image
	VideoURL              string                 `json:"video_url,omitempty"` // data URI or HTTP(S) URL for input_video
	AudioURL              string                 `json:"audio_url,omitempty"` // data URI or HTTP(S) URL for input_audio
	Execution             string                 `json:"execution,omitempty"` // "server" | "client" for input_video_reference
	VideoID               string                 `json:"video_id,omitempty"`  // client-side video handle for input_video_reference

	// input_file / media file reference fields.
	Filename string `json:"filename,omitempty"`
	FileData string `json:"file_data,omitempty"` // data URI
	FileID   string `json:"file_id,omitempty"`
}

// MarshalJSON preserves explicit "text":"" on empty output_text parts required
// by strict OpenAI Responses clients (for example reasoning-only completions),
// while keeping omitempty for all other content part types.
func (p ResponsesContentPart) MarshalJSON() ([]byte, error) {
	type alias ResponsesContentPart
	if p.Type == "output_text" && p.Text == "" {
		return json.Marshal(struct {
			alias
			Text string `json:"text"`
		}{alias: alias(p), Text: ""})
	}
	return json.Marshal(alias(p))
}

// UnmarshalJSON accepts both string and {"url": "..."} forms of image_url/video_url/audio_url so
// multimodal input_image/input_video/input_audio parts from OpenAI-compatible SDKs are never dropped.
func (p *ResponsesContentPart) UnmarshalJSON(data []byte) error {
	type alias ResponsesContentPart
	var wire struct {
		*alias
		ImageURL json.RawMessage `json:"image_url,omitempty"`
		VideoURL json.RawMessage `json:"video_url,omitempty"`
		AudioURL json.RawMessage `json:"audio_url,omitempty"`
	}
	*p = ResponsesContentPart{}
	wire.alias = (*alias)(p)
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	p.ImageURL = parseResponsesMediaURL(wire.ImageURL)
	p.VideoURL = parseResponsesMediaURL(wire.VideoURL)
	p.AudioURL = parseResponsesMediaURL(wire.AudioURL)
	return nil
}

func parseResponsesMediaURL(raw json.RawMessage) string {
	rawURL := bytes.TrimSpace(raw)
	if len(rawURL) == 0 || bytes.Equal(rawURL, []byte("null")) {
		return ""
	}
	var asString string
	if err := json.Unmarshal(rawURL, &asString); err == nil {
		return asString
	}
	var asObj struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(rawURL, &asObj); err == nil && asObj.URL != "" {
		return asObj.URL
	}
	return ""
}

// ResponsesTool describes a tool in the Responses API.
type ResponsesTool struct {
	CacheControl *AnthropicCacheControl `json:"cache_control,omitempty"`
	Type         string                 `json:"type"` // "function" | "custom" | "web_search" | "x_search" | "local_shell" etc.
	Name         string                 `json:"name,omitempty"`
	Description  string                 `json:"description,omitempty"`
	Parameters   json.RawMessage        `json:"parameters,omitempty"`
	Strict       *bool                  `json:"strict,omitempty"`

	// type=namespace 的子工具列表（tools 与 children 二选一，语义相同）。
	Tools    []ResponsesTool `json:"tools,omitempty"`
	Children []ResponsesTool `json:"children,omitempty"`

	// type=x_search
	AllowedXHandles          []string `json:"allowed_x_handles,omitempty"`
	ExcludedXHandles         []string `json:"excluded_x_handles,omitempty"`
	FromDate                 string   `json:"from_date,omitempty"`
	ToDate                   string   `json:"to_date,omitempty"`
	EnableImageUnderstanding *bool    `json:"enable_image_understanding,omitempty"`
	EnableVideoUnderstanding *bool    `json:"enable_video_understanding,omitempty"`
}

// UnmarshalJSON 容忍字符串形式的工具声明：codex 会以 "name" 简写声明 custom 工具，
func (t *ResponsesTool) UnmarshalJSON(data []byte) error {
	var name string
	if err := json.Unmarshal(data, &name); err == nil {
		*t = ResponsesTool{Type: "custom", Name: name}
		return nil
	}
	type alias ResponsesTool
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	*t = ResponsesTool(a)
	return nil
}

// unixSeconds 是 unix 秒时间戳，序列化成 JSON 整数，但反序列化同时接受
// 整数和浮点。部分 OpenAI 兼容上游把 created_at 写成 1790892388.0，
// 裸 int64 会让整帧 Unmarshal 失败。
type unixSeconds int64

func (u *unixSeconds) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || string(data) == "null" {
		*u = 0
		return nil
	}
	var n int64
	if err := json.Unmarshal(data, &n); err == nil {
		*u = unixSeconds(n)
		return nil
	}
	var f float64
	if err := json.Unmarshal(data, &f); err != nil {
		return err
	}
	*u = unixSeconds(f)
	return nil
}

func (u unixSeconds) MarshalJSON() ([]byte, error) {
	return json.Marshal(int64(u))
}

// ResponsesResponse is the non-streaming response from POST /v1/responses.
type ResponsesResponse struct {
	ID     string `json:"id"`
	Object string `json:"object"` // "response"
	// CreatedAt is the unix creation timestamp. Strict Responses clients declare
	// it non-optional and abort with `missing field 'created_at'` when it is
	// absent, so it is always emitted — no omitempty. Same rule as ID (see the
	// "clients treat it as required" fallback in ChatCompletionsResponseToAnthropic).
	// 类型用 unixSeconds：部分 OpenAI 兼容上游（如 deepseek 中转）把 created_at 序列化成
	// 带小数的 JSON 数字（1790892388.0）。裸 int64 会让整帧 Unmarshal 失败，
	// /v1/messages 回程因此跳过 usage 解析，使用记录变成 0 入 0 出。
	CreatedAt   unixSeconds       `json:"created_at"`
	Model       string            `json:"model"`
	Status      string            `json:"status"` // "completed" | "incomplete" | "failed"
	Output      []ResponsesOutput `json:"output"`
	Usage       *ResponsesUsage   `json:"usage,omitempty"`
	ServiceTier string            `json:"service_tier,omitempty"` // upstream tier, echoed back verbatim

	// incomplete_details is present when status="incomplete"
	IncompleteDetails *ResponsesIncompleteDetails `json:"incomplete_details,omitempty"`

	// Error is present when status="failed"
	Error *ResponsesError `json:"error,omitempty"`
}

// ResponsesError describes an error in a failed response.
type ResponsesError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ResponsesIncompleteDetails explains why a response is incomplete.
type ResponsesIncompleteDetails struct {
	Reason string `json:"reason"` // "max_output_tokens" | "content_filter"
}

// ResponsesOutput is one output item in a Responses API response.
type ResponsesOutput struct {
	Type string `json:"type"` // "message" | "reasoning" | "function_call" | "web_search_call"

	// type=message
	ID      string                 `json:"id,omitempty"`
	Role    string                 `json:"role,omitempty"`
	Content []ResponsesContentPart `json:"content,omitempty"`
	Status  string                 `json:"status,omitempty"`

	// type=reasoning
	EncryptedContent string             `json:"encrypted_content,omitempty"`
	Summary          []ResponsesSummary `json:"summary,omitempty"`

	// type=function_call
	CallID    string `json:"call_id,omitempty"`
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
	// 来源为 namespace 子工具时的归属命名空间（codex 按 namespace+name 路由该调用）。
	Namespace string `json:"namespace,omitempty"`

	// type=custom_tool_call（custom/freeform 工具，input 为自由文本）
	Input string `json:"input,omitempty"`

	// type=web_search_call
	Action *WebSearchAction `json:"action,omitempty"`
}

// MarshalJSON 处理 tool_search_call 项的线上形态（复用 CallID/Arguments 字段）：
// execution 固定为 "client"（codex 的必填字段，非 client 的调用会被静默忽略），
// arguments 是 JSON 对象而非 function_call 语义下的字符串。其余类型走默认结构体
// 序列化，输出逐字节不变。
func (o ResponsesOutput) MarshalJSON() ([]byte, error) {
	type responsesOutputAlias ResponsesOutput
	if o.Type == "local_shell_call" {
		m := map[string]any{
			"type":    o.Type,
			"id":      o.ID,
			"call_id": o.CallID,
			"action":  localShellCallActionJSON(o.Arguments),
		}
		if o.Status != "" {
			m["status"] = o.Status
		}
		return json.Marshal(m)
	}
	if o.Type != "tool_search_call" {
		return json.Marshal(responsesOutputAlias(o))
	}
	m := map[string]any{
		"type":      o.Type,
		"id":        o.ID,
		"call_id":   o.CallID,
		"execution": "client",
		"arguments": toolSearchCallArgumentsJSON(o.Arguments),
	}
	if o.Status != "" {
		m["status"] = o.Status
	}
	return json.Marshal(m)
}

// UnmarshalJSON accepts both the Responses function-call string form and the
// tool_search_call object form for arguments. The bridge stores arguments as a
// string internally, so object arguments are retained as their raw JSON.
func (o *ResponsesOutput) UnmarshalJSON(data []byte) error {
	type responsesOutputAlias ResponsesOutput

	var kind struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &kind); err != nil {
		return err
	}
	if kind.Type != "tool_search_call" {
		if kind.Type == "local_shell_call" {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(data, &fields); err != nil {
				return err
			}
			action, hasAction := fields["action"]
			arguments, hasArguments := fields["arguments"]
			delete(fields, "action")
			delete(fields, "arguments")
			normalized, err := json.Marshal(fields)
			if err != nil {
				return err
			}
			var decoded responsesOutputAlias
			if err := json.Unmarshal(normalized, &decoded); err != nil {
				return err
			}
			*o = ResponsesOutput(decoded)
			switch {
			case hasAction && string(action) != "null":
				o.Arguments = string(action)
			case hasArguments && string(arguments) != "null":
				var argumentString string
				if err := json.Unmarshal(arguments, &argumentString); err == nil {
					o.Arguments = argumentString
				} else {
					o.Arguments = string(arguments)
				}
			}
			return nil
		}
		var decoded responsesOutputAlias
		if err := json.Unmarshal(data, &decoded); err != nil {
			return err
		}
		*o = ResponsesOutput(decoded)
		return nil
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	arguments, hasArguments := fields["arguments"]
	delete(fields, "arguments")
	normalized, err := json.Marshal(fields)
	if err != nil {
		return err
	}

	var decoded responsesOutputAlias
	if err := json.Unmarshal(normalized, &decoded); err != nil {
		return err
	}
	*o = ResponsesOutput(decoded)
	if !hasArguments || string(arguments) == "null" {
		return nil
	}

	var argumentString string
	if err := json.Unmarshal(arguments, &argumentString); err == nil {
		o.Arguments = argumentString
	} else {
		o.Arguments = string(arguments)
	}
	return nil
}

// WebSearchAction describes the search action in a web_search_call output item.
type WebSearchAction struct {
	Type  string `json:"type,omitempty"`  // "search"
	Query string `json:"query,omitempty"` // primary search query
}

// ResponsesSummary is a summary text block inside a reasoning output.
type ResponsesSummary struct {
	Type string `json:"type"` // "summary_text"
	Text string `json:"text"`
}

// ResponsesUsage holds token counts in Responses API format.
type ResponsesUsage struct {
	InputTokens              int                     `json:"input_tokens"`
	OutputTokens             int                     `json:"output_tokens"`
	TotalTokens              int                     `json:"total_tokens"`
	CacheCreationInputTokens int                     `json:"cache_creation_input_tokens,omitempty"`
	CacheCreation            *AnthropicCacheCreation `json:"cache_creation,omitempty"`

	// Optional detailed breakdown
	InputTokensDetails  *ResponsesInputTokensDetails  `json:"input_tokens_details,omitempty"`
	OutputTokensDetails *ResponsesOutputTokensDetails `json:"output_tokens_details,omitempty"`
}

func (u *ResponsesUsage) UnmarshalJSON(data []byte) error {
	type responsesUsageAlias ResponsesUsage
	type cacheTokenPresence struct {
		CachedTokens        json.RawMessage `json:"cached_tokens"`
		CacheCreationTokens json.RawMessage `json:"cache_creation_tokens"`
		CacheWriteTokens    json.RawMessage `json:"cache_write_tokens"`
	}
	var aux struct {
		responsesUsageAlias
		PromptTokens            int                           `json:"prompt_tokens"`
		CompletionTokens        int                           `json:"completion_tokens"`
		CacheCreationTokens     int                           `json:"cache_creation_tokens"`
		CacheWriteInputTokens   int                           `json:"cache_write_input_tokens"`
		CacheWriteTokens        int                           `json:"cache_write_tokens"`
		CacheReadInputTokens    int                           `json:"cache_read_input_tokens"`
		CacheReadTokens         int                           `json:"cache_read_tokens"`
		CachedTokens            int                           `json:"cached_tokens"`
		PromptTokensDetails     *ResponsesInputTokensDetails  `json:"prompt_tokens_details,omitempty"`
		CompletionTokensDetails *ResponsesOutputTokensDetails `json:"completion_tokens_details,omitempty"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	var nestedPresence struct {
		InputTokensDetails  *cacheTokenPresence `json:"input_tokens_details"`
		PromptTokensDetails *cacheTokenPresence `json:"prompt_tokens_details"`
	}
	if err := json.Unmarshal(data, &nestedPresence); err != nil {
		return err
	}
	*u = ResponsesUsage(aux.responsesUsageAlias)
	if u.InputTokens == 0 && aux.PromptTokens != 0 {
		u.InputTokens = aux.PromptTokens
	}
	if u.OutputTokens == 0 && aux.CompletionTokens != 0 {
		u.OutputTokens = aux.CompletionTokens
	}
	switch {
	case aux.CacheWriteTokens > 0:
		u.CacheCreationInputTokens = aux.CacheWriteTokens
	case u.CacheCreationInputTokens > 0:
	case aux.CacheWriteInputTokens > 0:
		u.CacheCreationInputTokens = aux.CacheWriteInputTokens
	case aux.CacheCreationTokens > 0:
		u.CacheCreationInputTokens = aux.CacheCreationTokens
	default:
		u.CacheCreationInputTokens = 0
	}
	if u.InputTokensDetails == nil && aux.PromptTokensDetails != nil {
		u.InputTokensDetails = aux.PromptTokensDetails
	}
	if u.OutputTokensDetails == nil && aux.CompletionTokensDetails != nil {
		u.OutputTokensDetails = aux.CompletionTokensDetails
	}
	// Match gateway usage parsing: explicit nested cache counts (including
	// zero/null) outrank compatibility aliases. Preserve this count through
	// Responses-to-Chat and Responses-to-Messages conversions.
	cacheReadTokens := 0
	switch {
	case nestedPresence.InputTokensDetails != nil && len(nestedPresence.InputTokensDetails.CachedTokens) > 0:
		cacheReadTokens = max(aux.InputTokensDetails.CachedTokens, 0)
	case nestedPresence.PromptTokensDetails != nil && len(nestedPresence.PromptTokensDetails.CachedTokens) > 0:
		cacheReadTokens = max(aux.PromptTokensDetails.CachedTokens, 0)
	case aux.CacheReadInputTokens > 0:
		cacheReadTokens = aux.CacheReadInputTokens
	case aux.CacheReadTokens > 0:
		cacheReadTokens = aux.CacheReadTokens
	case aux.CachedTokens > 0:
		cacheReadTokens = aux.CachedTokens
	}
	if u.InputTokensDetails != nil {
		u.InputTokensDetails.CachedTokens = cacheReadTokens
	} else if cacheReadTokens > 0 {
		u.InputTokensDetails = &ResponsesInputTokensDetails{CachedTokens: cacheReadTokens}
	}
	var canonicalCacheCreationTokens *int
	canonicalCacheWrite := false
	switch {
	case nestedPresence.InputTokensDetails != nil && len(nestedPresence.InputTokensDetails.CacheWriteTokens) > 0:
		canonicalCacheCreationTokens = &aux.InputTokensDetails.CacheWriteTokens
		canonicalCacheWrite = true
	case nestedPresence.PromptTokensDetails != nil && len(nestedPresence.PromptTokensDetails.CacheWriteTokens) > 0:
		canonicalCacheCreationTokens = &aux.PromptTokensDetails.CacheWriteTokens
		canonicalCacheWrite = true
	case nestedPresence.InputTokensDetails != nil && len(nestedPresence.InputTokensDetails.CacheCreationTokens) > 0:
		canonicalCacheCreationTokens = &aux.InputTokensDetails.CacheCreationTokens
	case nestedPresence.PromptTokensDetails != nil && len(nestedPresence.PromptTokensDetails.CacheCreationTokens) > 0:
		canonicalCacheCreationTokens = &aux.PromptTokensDetails.CacheCreationTokens
	}
	if canonicalCacheCreationTokens != nil {
		u.CacheCreationInputTokens = max(*canonicalCacheCreationTokens, 0)
		// Normalize the detail aliases too: the next Chat bridge reads these,
		// and omitempty would otherwise resurrect a lower-priority positive alias.
		if canonicalCacheWrite {
			u.InputTokensDetails.CacheWriteTokens = u.CacheCreationInputTokens
		}
		if u.InputTokensDetails.CacheCreationTokens != 0 || !canonicalCacheWrite {
			u.InputTokensDetails.CacheCreationTokens = u.CacheCreationInputTokens
		}
	}
	if u.TotalTokens == 0 && (u.InputTokens != 0 || u.OutputTokens != 0) {
		u.TotalTokens = u.InputTokens + u.OutputTokens
	}
	return nil
}

// ResponsesInputTokensDetails breaks down input token usage.
type ResponsesInputTokensDetails struct {
	CachedTokens        int `json:"cached_tokens,omitempty"`
	AudioTokens         int `json:"audio_tokens,omitempty"`
	CacheCreationTokens int `json:"cache_creation_tokens,omitempty"`
	CacheWriteTokens    int `json:"cache_write_tokens,omitempty"`
}

// ResponsesOutputTokensDetails breaks down output token usage.
type ResponsesOutputTokensDetails struct {
	ReasoningTokens          int `json:"reasoning_tokens,omitempty"`
	AudioTokens              int `json:"audio_tokens,omitempty"`
	AcceptedPredictionTokens int `json:"accepted_prediction_tokens,omitempty"`
	RejectedPredictionTokens int `json:"rejected_prediction_tokens,omitempty"`
	SafetyTokens             int `json:"safety_tokens,omitempty"`
}

// ---------------------------------------------------------------------------
// Responses SSE event types
// ---------------------------------------------------------------------------

// ResponsesStreamEvent is a single SSE event in the Responses streaming protocol.
// The Type field corresponds to the "type" in the JSON payload.
type ResponsesStreamEvent struct {
	Type string `json:"type"`

	// response.created / response.completed / response.done / response.failed / response.incomplete
	Response *ResponsesResponse `json:"response,omitempty"`
	// 部分 OpenAI 兼容上游会把 usage 放在终止事件顶层，而不是 response.usage。
	Usage *ResponsesUsage `json:"usage,omitempty"`

	// response.output_item.added / response.output_item.done
	Item *ResponsesOutput `json:"item,omitempty"`

	// response.output_text.delta / response.output_text.done
	OutputIndex  int    `json:"output_index,omitempty"`
	ContentIndex int    `json:"content_index,omitempty"`
	Delta        string `json:"delta,omitempty"`
	Text         string `json:"text,omitempty"`
	Refusal      string `json:"refusal,omitempty"`
	ItemID       string `json:"item_id,omitempty"`

	// response.function_call_arguments.delta / done
	CallID    string `json:"call_id,omitempty"`
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`

	// response.custom_tool_call_input.done
	Input string `json:"input,omitempty"`

	// response.reasoning_summary_text.delta / done
	// Reuses Text/Delta fields above, SummaryIndex identifies which summary part
	SummaryIndex int `json:"summary_index,omitempty"`

	// response.content_part.added / done and
	// response.reasoning_summary_part.added / done
	Part *ResponsesContentPart `json:"part,omitempty"`

	// error event fields
	Code  string `json:"code,omitempty"`
	Param string `json:"param,omitempty"`

	// Sequence number for ordering events
	SequenceNumber int `json:"sequence_number"`
}

// ---------------------------------------------------------------------------
// OpenAI Chat Completions API types
// ---------------------------------------------------------------------------

// ChatCompletionsRequest is the request body for POST /v1/chat/completions.
type ChatCompletionsRequest struct {
	CacheControl        *AnthropicCacheControl `json:"cache_control,omitempty"`
	Model               string                 `json:"model"`
	Messages            []ChatMessage          `json:"messages"`
	Instructions        string                 `json:"instructions,omitempty"` // OpenAI Responses API compat
	MaxTokens           *int                   `json:"max_tokens,omitempty"`
	MaxCompletionTokens *int                   `json:"max_completion_tokens,omitempty"`
	Temperature         *float64               `json:"temperature,omitempty"`
	TopP                *float64               `json:"top_p,omitempty"`
	Stream              bool                   `json:"stream,omitempty"`
	StreamOptions       *ChatStreamOptions     `json:"stream_options,omitempty"`
	Tools               []ChatTool             `json:"tools,omitempty"`
	ParallelToolCalls   *bool                  `json:"parallel_tool_calls,omitempty"`
	ToolChoice          json.RawMessage        `json:"tool_choice,omitempty"`
	ReasoningEffort     string                 `json:"reasoning_effort,omitempty"` // "none" | "minimal" | "low" | "medium" | "high" | "xhigh" | "max"
	Reasoning           *ResponsesReasoning    `json:"reasoning,omitempty"`        // nested OpenAI/OpenRouter compat form: {"effort":"high"}
	Thinking            *AnthropicThinking     `json:"thinking,omitempty"`         // DeepSeek native thinking toggle / Anthropic compat thinking config
	ServiceTier         string                 `json:"service_tier,omitempty"`
	PromptCacheOptions  json.RawMessage        `json:"prompt_cache_options,omitempty"`
	Stop                json.RawMessage        `json:"stop,omitempty"` // string or []string
	ResponseFormat      json.RawMessage        `json:"response_format,omitempty"`
	SafetyCheck         json.RawMessage        `json:"safety_check,omitempty"`

	// Legacy function calling (deprecated but still supported)
	Functions    []ChatFunction  `json:"functions,omitempty"`
	FunctionCall json.RawMessage `json:"function_call,omitempty"`
}

// ChatStreamOptions configures streaming behavior.
type ChatStreamOptions struct {
	IncludeUsage bool `json:"include_usage,omitempty"`
}

// ChatMessage is a single message in the Chat Completions conversation.
type ChatMessage struct {
	CacheControl     *AnthropicCacheControl `json:"cache_control,omitempty"`
	Role             string                 `json:"role"` // "system" | "user" | "assistant" | "tool" | "function"
	Content          json.RawMessage        `json:"content,omitempty"`
	Refusal          string                 `json:"refusal,omitempty"`
	ReasoningContent string                 `json:"reasoning_content,omitempty"`
	Reasoning        string                 `json:"reasoning,omitempty"`
	ReasoningDetails json.RawMessage        `json:"reasoning_details,omitempty"`
	Name             string                 `json:"name,omitempty"`
	ToolCalls        []ChatToolCall         `json:"tool_calls,omitempty"`
	ToolCallID       string                 `json:"tool_call_id,omitempty"`

	// Legacy function calling
	FunctionCall *ChatFunctionCall `json:"function_call,omitempty"`
}

// ChatContentPart is a typed content part in a multi-modal message.
type ChatContentPart struct {
	CacheControl          *AnthropicCacheControl `json:"cache_control,omitempty"`
	PromptCacheBreakpoint json.RawMessage        `json:"prompt_cache_breakpoint,omitempty"`
	Type                  string                 `json:"type"` // "text" | "image_url" | "video_url" | "input_audio" | "audio_url" | "file"
	Text                  string                 `json:"text,omitempty"`
	ImageURL              *ChatImageURL          `json:"image_url,omitempty"`
	VideoURL              *ChatVideoURL          `json:"video_url,omitempty"`
	InputAudio            *ChatInputAudio        `json:"input_audio,omitempty"`
	AudioURL              *ChatVideoURL          `json:"audio_url,omitempty"`
	FileID                string                 `json:"file_id,omitempty"`
	File                  *ChatFile              `json:"file,omitempty"`
}

// ChatInputAudio contains base64-encoded audio data and its format for Chat Completions input_audio parts.
type ChatInputAudio struct {
	Data   string `json:"data"`
	Format string `json:"format"`
}

// ChatImageURL contains the URL for an image content part.
type ChatImageURL struct {
	URL    string `json:"url"`
	Detail string `json:"detail,omitempty"` // "auto" | "low" | "high"
}

// ChatVideoURL contains the URL for a video content part.
type ChatVideoURL struct {
	URL string `json:"url"`
}

// UnmarshalJSON tolerates plain string video_url values in addition to the
// canonical {"url": "..."} object form.
func (u *ChatVideoURL) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err == nil {
		*u = ChatVideoURL{URL: raw}
		return nil
	}
	type alias ChatVideoURL
	var decoded alias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*u = ChatVideoURL(decoded)
	return nil
}

// UnmarshalJSON tolerates plain string image_url values in addition to the
// canonical {"url": "...", "detail": "..."} object form.
func (u *ChatImageURL) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err == nil {
		*u = ChatImageURL{URL: raw}
		return nil
	}
	type alias ChatImageURL
	var decoded alias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*u = ChatImageURL(decoded)
	return nil
}

// ChatFile contains the payload of a "file" content part (e.g. PDF input).
type ChatFile struct {
	Filename string `json:"filename,omitempty"`
	FileData string `json:"file_data,omitempty"` // data URI
	FileID   string `json:"file_id,omitempty"`
}

// ChatTool describes a tool available to the model.
type ChatTool struct {
	CacheControl *AnthropicCacheControl `json:"cache_control,omitempty"`
	Type         string                 `json:"type"` // "function" | "web_search" | "code_execution" | "x_search"
	Function     *ChatFunction          `json:"function,omitempty"`

	// type=x_search
	AllowedXHandles          []string `json:"allowed_x_handles,omitempty"`
	ExcludedXHandles         []string `json:"excluded_x_handles,omitempty"`
	FromDate                 string   `json:"from_date,omitempty"`
	ToDate                   string   `json:"to_date,omitempty"`
	EnableImageUnderstanding *bool    `json:"enable_image_understanding,omitempty"`
	EnableVideoUnderstanding *bool    `json:"enable_video_understanding,omitempty"`
}

// ChatFunction describes a function tool definition.
type ChatFunction struct {
	CacheControl *AnthropicCacheControl `json:"cache_control,omitempty"`
	Name         string                 `json:"name"`
	Description  string                 `json:"description,omitempty"`
	Parameters   json.RawMessage        `json:"parameters,omitempty"`
	Strict       *bool                  `json:"strict,omitempty"`
}

// ChatToolCall represents a tool call made by the assistant.
// Index is only populated in streaming chunks (omitted in non-streaming responses).
type ChatToolCall struct {
	CacheControl *AnthropicCacheControl `json:"cache_control,omitempty"`
	Index        *int                   `json:"index,omitempty"`
	ID           string                 `json:"id,omitempty"`
	Type         string                 `json:"type,omitempty"` // "function"
	Function     ChatFunctionCall       `json:"function"`
}

// ChatFunctionCall contains the function name and arguments.
type ChatFunctionCall struct {
	// Empty name is omitted so streamed arguments-only deltas never overwrite
	// the tool name a client accumulated from the first delta.
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments"`
}

// ChatCompletionsResponse is the non-streaming response from POST /v1/chat/completions.
type ChatCompletionsResponse struct {
	ID                string       `json:"id"`
	Object            string       `json:"object"` // "chat.completion"
	Created           int64        `json:"created"`
	Model             string       `json:"model"`
	Choices           []ChatChoice `json:"choices"`
	Usage             *ChatUsage   `json:"usage,omitempty"`
	SystemFingerprint string       `json:"system_fingerprint,omitempty"`
	ServiceTier       string       `json:"service_tier,omitempty"`
}

// ChatChoice is a single completion choice.
type ChatChoice struct {
	Index        int         `json:"index"`
	Message      ChatMessage `json:"message"`
	FinishReason string      `json:"finish_reason"` // "stop" | "length" | "tool_calls" | "content_filter"
}

// ChatUsage holds token counts in Chat Completions format.
type ChatUsage struct {
	PromptTokens            int                     `json:"prompt_tokens"`
	CompletionTokens        int                     `json:"completion_tokens"`
	TotalTokens             int                     `json:"total_tokens"`
	PromptTokensDetails     *ChatTokenDetails       `json:"prompt_tokens_details,omitempty"`
	CompletionTokensDetails *ChatTokenDetails       `json:"completion_tokens_details,omitempty"`
	CacheCreation           *AnthropicCacheCreation `json:"cache_creation,omitempty"`
}

func (u *ChatUsage) UnmarshalJSON(data []byte) error {
	type chatUsageAlias ChatUsage
	var decoded chatUsageAlias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	// Use the same cache precedence as Responses, including split detail
	// objects and explicit zero/null. Keep Chat's other token details intact.
	var normalized ResponsesUsage
	if err := json.Unmarshal(data, &normalized); err != nil {
		return err
	}
	*u = ChatUsage(decoded)
	cacheDetails := promptDetailsFromResponses(normalized.InputTokensDetails)
	if cacheDetails != nil || normalized.CacheCreationInputTokens > 0 {
		if u.PromptTokensDetails == nil {
			u.PromptTokensDetails = &ChatTokenDetails{}
		}
	}
	if u.PromptTokensDetails != nil {
		u.PromptTokensDetails.CachedTokens = 0
		u.PromptTokensDetails.CacheWriteTokens = 0
		u.PromptTokensDetails.CacheCreationTokens = 0
		if cacheDetails != nil {
			u.PromptTokensDetails.CachedTokens = cacheDetails.CachedTokens
			u.PromptTokensDetails.CacheWriteTokens = cacheDetails.CacheWriteTokens
			u.PromptTokensDetails.CacheCreationTokens = cacheDetails.CacheCreationTokens
		}
		if u.PromptTokensDetails.CacheWriteTokens == 0 {
			u.PromptTokensDetails.CacheCreationTokens = normalized.CacheCreationInputTokens
		}
	}
	return nil
}

// ChatTokenDetails provides a breakdown of token usage. The same type is
// reused for both prompt_tokens_details and completion_tokens_details;
// unset fields are omitted so each side only emits the fields that apply.
//
// Field set mirrors OpenAI's official CompletionUsage schema:
//   - prompt_tokens_details: cached_tokens, audio_tokens
//   - completion_tokens_details: reasoning_tokens, audio_tokens,
//     accepted_prediction_tokens, rejected_prediction_tokens
type ChatTokenDetails struct {
	CachedTokens             int `json:"cached_tokens,omitempty"`
	AudioTokens              int `json:"audio_tokens,omitempty"`
	CacheCreationTokens      int `json:"cache_creation_tokens,omitempty"`
	CacheWriteTokens         int `json:"cache_write_tokens,omitempty"`
	ReasoningTokens          int `json:"reasoning_tokens,omitempty"`
	AcceptedPredictionTokens int `json:"accepted_prediction_tokens,omitempty"`
	RejectedPredictionTokens int `json:"rejected_prediction_tokens,omitempty"`
	SafetyTokens             int `json:"safety_tokens,omitempty"`
}

// ChatCompletionsChunk is a single streaming chunk from POST /v1/chat/completions.
type ChatCompletionsChunk struct {
	ID                string            `json:"id"`
	Object            string            `json:"object"` // "chat.completion.chunk"
	Created           int64             `json:"created"`
	Model             string            `json:"model"`
	Choices           []ChatChunkChoice `json:"choices"`
	Usage             *ChatUsage        `json:"usage,omitempty"`
	SystemFingerprint string            `json:"system_fingerprint,omitempty"`
	ServiceTier       string            `json:"service_tier,omitempty"`
}

// ChatChunkChoice is a single choice in a streaming chunk.
type ChatChunkChoice struct {
	Index        int       `json:"index"`
	Delta        ChatDelta `json:"delta"`
	FinishReason *string   `json:"finish_reason"` // pointer: null when not final
}

// ChatDelta carries incremental content in a streaming chunk.
type ChatDelta struct {
	Role             string          `json:"role,omitempty"`
	Content          *string         `json:"content,omitempty"` // pointer: omit when not present, null vs "" matters
	Refusal          *string         `json:"refusal,omitempty"`
	ReasoningContent *string         `json:"reasoning_content,omitempty"`
	Reasoning        *string         `json:"reasoning,omitempty"`
	ReasoningDetails json.RawMessage `json:"reasoning_details,omitempty"`
	ToolCalls        []ChatToolCall  `json:"tool_calls,omitempty"`
}

// ChatReasoningDetail is one OpenRouter-style reasoning_details entry. Chat
// messages and deltas keep the field as raw JSON so a malformed value from a
// client or upstream is ignored; this type is for entries this package writes
// and for the lenient per-entry decode on replay.
type ChatReasoningDetail struct {
	Type   string `json:"type"`
	Data   string `json:"data,omitempty"`
	Format string `json:"format,omitempty"`
	Index  int    `json:"index"`
}

func (m ChatMessage) reasoningText() string {
	if m.ReasoningContent != "" {
		return m.ReasoningContent
	}
	return m.Reasoning
}

func (d ChatDelta) reasoningText() *string {
	if d.ReasoningContent != nil {
		return d.ReasoningContent
	}
	return d.Reasoning
}

// ---------------------------------------------------------------------------
// Shared constants
// ---------------------------------------------------------------------------

// DefaultMinMaxOutputTokens is the built-in floor for max_output_tokens in a
// Responses / Chat Completions request. Very small values may cause upstream API
// errors, so conversions never emit less than this (upstream 0.2.17 made the
// floor configurable through gateway.min_output_tokens).
const DefaultMinMaxOutputTokens = 128

// MinAllowedOutputTokens is the hard lower bound for a configured floor.
const MinAllowedOutputTokens = 16

// minMaxOutputTokens keeps the historical unexported name for tests.
const minMaxOutputTokens = DefaultMinMaxOutputTokens

// minOutputTokens is the process-wide floor. It is set once at bootstrap from
// gateway.min_output_tokens; reads on the conversion hot path stay lock-free.
var minOutputTokens atomic.Int64

func init() {
	minOutputTokens.Store(DefaultMinMaxOutputTokens)
}

// SetMinOutputTokens configures the floor. Values below MinAllowedOutputTokens
// are clamped instead of rejected: a bad config must not turn into tiny upstream
// max_output_tokens and 400s on every request.
func SetMinOutputTokens(n int) {
	if n < MinAllowedOutputTokens {
		n = MinAllowedOutputTokens
	}
	minOutputTokens.Store(int64(n))
}

// MinOutputTokens returns the current floor.
func MinOutputTokens() int { return int(minOutputTokens.Load()) }

// cloneRawSafetyCheck returns a trimmed copy of safety_check when present and
// non-null, or nil otherwise.
func cloneRawSafetyCheck(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	cp := make(json.RawMessage, len(trimmed))
	copy(cp, trimmed)
	return cp
}

func newAnthropicRefusalStopDetails(explanation string) *AnthropicStopDetails {
	var exp *string
	if explanation != "" {
		v := explanation
		exp = &v
	}
	return &AnthropicStopDetails{
		Type:        "refusal",
		Category:    nil,
		Explanation: exp,
	}
}
