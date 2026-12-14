package zerooutputdiag

import (
	"bytes"
	"strings"

	"github.com/tidwall/gjson"
)

// internSSEEventTypeBytes returns a static lowercase Go string for all known
// SSE event types with zero heap allocations. Unknown or mixed-case event
// names return ("", false) so callers fall back to SanitizePGText + ToLower.
func internSSEEventTypeBytes(raw []byte) (string, bool) {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || len(b) > MaxSSEEventTypeBytes {
		return "", false
	}
	switch string(b) {
	case "content_block_delta":
		return "content_block_delta", true
	case "content_block_start":
		return "content_block_start", true
	case "content_block_stop":
		return "content_block_stop", true
	case "message_start":
		return "message_start", true
	case "message_delta":
		return "message_delta", true
	case "message_stop":
		return "message_stop", true
	case "ping":
		return "ping", true
	case "error":
		return "error", true
	case "keepalive":
		return "keepalive", true
	case "response.relay_ready":
		return "response.relay_ready", true
	case "codex.client.keepalive":
		return "codex.client.keepalive", true
	case "response.output_text.delta":
		return "response.output_text.delta", true
	case "response.reasoning_text.delta":
		return "response.reasoning_text.delta", true
	case "response.reasoning_summary_text.delta":
		return "response.reasoning_summary_text.delta", true
	case "response.function_call_arguments.delta":
		return "response.function_call_arguments.delta", true
	case "response.refusal.delta":
		return "response.refusal.delta", true
	case "response.custom_tool_call_input.delta":
		return "response.custom_tool_call_input.delta", true
	case "response.mcp_call_arguments.delta":
		return "response.mcp_call_arguments.delta", true
	case "response.code_interpreter_call_code.delta":
		return "response.code_interpreter_call_code.delta", true
	case "response.audio.delta":
		return "response.audio.delta", true
	case "response.output_text.done":
		return "response.output_text.done", true
	case "response.reasoning_text.done":
		return "response.reasoning_text.done", true
	case "response.reasoning_summary_text.done":
		return "response.reasoning_summary_text.done", true
	case "response.function_call_arguments.done":
		return "response.function_call_arguments.done", true
	case "response.custom_tool_call_input.done":
		return "response.custom_tool_call_input.done", true
	case "response.mcp_call_arguments.done":
		return "response.mcp_call_arguments.done", true
	case "response.audio.done":
		return "response.audio.done", true
	case "response.created":
		return "response.created", true
	case "response.in_progress":
		return "response.in_progress", true
	case "response.queued":
		return "response.queued", true
	case "response.output_item.added":
		return "response.output_item.added", true
	case "response.output_item.done":
		return "response.output_item.done", true
	case "response.content_part.added":
		return "response.content_part.added", true
	case "response.content_part.done":
		return "response.content_part.done", true
	case "response.reasoning_summary_part.added":
		return "response.reasoning_summary_part.added", true
	case "response.reasoning_summary_part.done":
		return "response.reasoning_summary_part.done", true
	case "response.completed":
		return "response.completed", true
	case "response.done":
		return "response.done", true
	case "response.incomplete":
		return "response.incomplete", true
	case "response.failed":
		return "response.failed", true
	case "response.cancelled":
		return "response.cancelled", true
	case "response.canceled":
		return "response.canceled", true
	case "turn.completed":
		return "turn.completed", true
	default:
		return "", false
	}
}

func internKnownStopReasonBytes(raw []byte) string {
	b := bytes.TrimSpace(raw)
	switch string(b) {
	case "stop":
		return "stop"
	case "length":
		return "length"
	case "tool_calls":
		return "tool_calls"
	case "content_filter":
		return "content_filter"
	case "function_call":
		return "function_call"
	case "end_turn":
		return "end_turn"
	case "max_tokens":
		return "max_tokens"
	case "stop_sequence":
		return "stop_sequence"
	case "tool_use":
		return "tool_use"
	case "pause_turn":
		return "pause_turn"
	case "refusal":
		return "refusal"
	case "STOP":
		return "STOP"
	case "MAX_TOKENS":
		return "MAX_TOKENS"
	case "SAFETY":
		return "SAFETY"
	default:
		return string(b)
	}
}

var (
	keyFinishReasonSnake = []byte(`"finish_reason"`)
	keyFinishReasonCamel = []byte(`"finishReason"`)
)

// scanNonNullFinishReason is a zero-allocation, regex-free replacement for
// `"(?:finish_reason|finishReason)"\s*:\s*"[^"]+"`. It handles arbitrary ASCII
// whitespace around ':' and skips null/empty values without invoking regexp.
func scanNonNullFinishReason(b []byte) bool {
	return scanNonNullQuotedKeyValue(b, keyFinishReasonSnake) ||
		scanNonNullQuotedKeyValue(b, keyFinishReasonCamel)
}

func scanNonNullQuotedKeyValue(b []byte, quotedKey []byte) bool {
	offset := 0
	for offset < len(b) {
		idx := bytes.Index(b[offset:], quotedKey)
		if idx < 0 {
			return false
		}
		keyStart := offset + idx
		pos := keyStart + len(quotedKey)
		// Skip escaped quotes inside JSON strings (e.g. \"finish_reason\":\"stop\").
		if hasOddLeadingBackslashes(b, keyStart) {
			offset = pos
			continue
		}
		pos = skipASCIISpace(b, pos)
		if pos >= len(b) || b[pos] != ':' {
			offset = pos
			continue
		}
		pos = skipASCIISpace(b, pos+1)
		if pos < len(b) && b[pos] == '"' {
			// Match non-empty quoted string ("[^"]+").
			valStart := pos + 1
			if valStart < len(b) && b[valStart] != '"' {
				endQuote := bytes.IndexByte(b[valStart:], '"')
				if endQuote > 0 {
					return true
				}
			}
		}
		offset = pos
	}
	return false
}

func hasOddLeadingBackslashes(b []byte, pos int) bool {
	count := 0
	for i := pos - 1; i >= 0 && b[i] == '\\'; i-- {
		count++
	}
	return count&1 == 1
}

func skipASCIISpace(b []byte, i int) int {
	for i < len(b) {
		switch b[i] {
		case ' ', '\t', '\n', '\r', '\f':
			i++
		default:
			return i
		}
	}
	return i
}

func skipJSONSpace(b []byte, i int) int {
	for i < len(b) {
		switch b[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

func skipJSONString(b []byte, i int) (end int, hasEscape bool, ok bool) {
	if i >= len(b) || b[i] != '"' {
		return i, false, false
	}
	start := i + 1
	j := start
	for {
		k := bytes.IndexByte(b[j:], '"')
		if k < 0 {
			return len(b), hasEscape, false
		}
		q := j + k
		bs := 0
		for p := q - 1; p >= start && b[p] == '\\'; p-- {
			bs++
		}
		if bs&1 == 0 {
			if !hasEscape {
				hasEscape = bytes.IndexByte(b[start:q], '\\') >= 0
			}
			return q + 1, hasEscape, true
		}
		hasEscape = true
		j = q + 1
	}
}

func skipJSONValue(b []byte, i int) (end int, ok bool) {
	i = skipJSONSpace(b, i)
	if i >= len(b) {
		return i, false
	}
	switch b[i] {
	case '"':
		end, _, ok = skipJSONString(b, i)
		return end, ok
	case '{', '[':
		depth := 0
		for i < len(b) {
			switch b[i] {
			case '"':
				end, _, ok = skipJSONString(b, i)
				if !ok {
					return end, false
				}
				i = end
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1, true
				}
			}
			i++
		}
		return i, false
	default:
		j := i
		for j < len(b) {
			switch b[j] {
			case ',', '}', ']', ' ', '\t', '\n', '\r':
				return j, j > i
			}
			j++
		}
		return j, j > i
	}
}

// forEachJSONObjectMember walks a JSON object's members without allocations.
// Returns false on malformed JSON or any escaped object key so callers can fall
// back to gjson for full escape/duplicate handling.
func forEachJSONObjectMember(b []byte, fn func(key, rawVal []byte) bool) bool {
	i := skipJSONSpace(b, 0)
	if i >= len(b) || b[i] != '{' {
		return false
	}
	i++
	for {
		i = skipJSONSpace(b, i)
		if i >= len(b) {
			return false
		}
		switch b[i] {
		case '}':
			return true
		case ',':
			i++
			continue
		case '"':
		default:
			return false
		}
		end, hasEsc, ok := skipJSONString(b, i)
		if !ok || hasEsc {
			return false
		}
		key := b[i+1 : end-1]
		i = skipJSONSpace(b, end)
		if i >= len(b) || b[i] != ':' {
			return false
		}
		i = skipJSONSpace(b, i+1)
		vend, ok := skipJSONValue(b, i)
		if !ok {
			return false
		}
		if !fn(key, b[i:vend]) {
			return true
		}
		i = vend
	}
}

func forEachJSONArrayElement(b []byte, fn func(elem []byte) bool) bool {
	i := skipJSONSpace(b, 0)
	if i >= len(b) || b[i] != '[' {
		return false
	}
	i++
	for {
		i = skipJSONSpace(b, i)
		if i >= len(b) {
			return false
		}
		switch b[i] {
		case ']':
			return true
		case ',':
			i++
			continue
		}
		end, ok := skipJSONValue(b, i)
		if !ok {
			return false
		}
		if !fn(b[i:end]) {
			return true
		}
		i = end
	}
}

// deliveredJSONStringBytes returns deliveredTextBytes of a raw JSON string
// literal ("...") with zero heap allocations on unescaped strings and simple
// ASCII escapes (\" \\ \/ \b \f \n \r \t). Falls back to gjson for \u escapes
// or long escaped strings so Unicode whitespace & surrogates match 100%.
func deliveredJSONStringBytes(raw []byte) int64 {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return 0
	}
	inner := raw[1 : len(raw)-1]
	if len(inner) == 0 {
		return 0
	}
	if bytes.IndexByte(inner, '\\') < 0 {
		trimmed := bytes.TrimSpace(inner)
		return int64(len(trimmed))
	}
	if len(inner) <= 256 && !bytes.Contains(inner, []byte(`\u`)) {
		var buf [256]byte
		n := 0
		for i := 0; i < len(inner); i++ {
			c := inner[i]
			if c != '\\' {
				buf[n] = c
				n++
				continue
			}
			i++
			if i >= len(inner) {
				return deliveredTextBytes(gjson.ParseBytes(raw).String())
			}
			switch inner[i] {
			case '"', '\\', '/':
				buf[n] = inner[i]
			case 'b':
				buf[n] = '\b'
			case 'f':
				buf[n] = '\f'
			case 'n':
				buf[n] = '\n'
			case 'r':
				buf[n] = '\r'
			case 't':
				buf[n] = '\t'
			default:
				return deliveredTextBytes(gjson.ParseBytes(raw).String())
			}
			n++
		}
		return int64(len(bytes.TrimSpace(buf[:n])))
	}
	return deliveredTextBytes(gjson.ParseBytes(raw).String())
}

func decodeJSONStringTrimmed(raw []byte) string {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return ""
	}
	inner := raw[1 : len(raw)-1]
	if bytes.IndexByte(inner, '\\') < 0 {
		trimmed := bytes.TrimSpace(inner)
		if len(trimmed) == 0 {
			return ""
		}
		return internKnownStopReasonBytes(trimmed)
	}
	return strings.TrimSpace(gjson.ParseBytes(raw).String())
}

// extractResponsesDeltaBytesFast parses a top-level string "delta" in a single
// zero-alloc pass. Returns ok=false on escaped keys, duplicate "delta" keys, or
// malformed JSON so caller falls back to gjson.
func extractResponsesDeltaBytesFast(payload []byte) (delivered int64, ok bool) {
	seenDelta := false
	ambiguous := false
	walked := forEachJSONObjectMember(payload, func(key, rawVal []byte) bool {
		if len(key) == 5 && string(key) == "delta" {
			if seenDelta {
				ambiguous = true
				return false
			}
			seenDelta = true
			if len(rawVal) >= 2 && rawVal[0] == '"' {
				delivered = deliveredJSONStringBytes(rawVal)
			}
		}
		return true
	})
	if !walked || ambiguous {
		return 0, false
	}
	return delivered, true
}

// extractAnthropicContentBlockDeltaFast extracts delta.text + delta.thinking +
// delta.partial_json in a single pass with zero allocations.
func extractAnthropicContentBlockDeltaFast(payload []byte) (delivered int64, ok bool) {
	var deltaRaw []byte
	seenDelta := false
	ambiguous := false
	walked := forEachJSONObjectMember(payload, func(key, rawVal []byte) bool {
		if len(key) == 5 && string(key) == "delta" {
			if seenDelta {
				ambiguous = true
				return false
			}
			seenDelta = true
			deltaRaw = rawVal
		}
		return true
	})
	if !walked || ambiguous {
		return 0, false
	}
	if len(deltaRaw) < 2 || deltaRaw[0] != '{' {
		return 0, true
	}
	var seenText, seenThinking, seenPartial bool
	deltaOK := forEachJSONObjectMember(deltaRaw, func(key, rawVal []byte) bool {
		switch string(key) {
		case "text":
			if seenText {
				ambiguous = true
				return false
			}
			seenText = true
			if len(rawVal) >= 2 && rawVal[0] == '"' {
				delivered += deliveredJSONStringBytes(rawVal)
			}
		case "thinking":
			if seenThinking {
				ambiguous = true
				return false
			}
			seenThinking = true
			if len(rawVal) >= 2 && rawVal[0] == '"' {
				delivered += deliveredJSONStringBytes(rawVal)
			}
		case "partial_json":
			if seenPartial {
				ambiguous = true
				return false
			}
			seenPartial = true
			if len(rawVal) >= 2 && rawVal[0] == '"' {
				delivered += deliveredJSONStringBytes(rawVal)
			}
		}
		return true
	})
	if !deltaOK || ambiguous {
		return 0, false
	}
	return delivered, true
}

type chatChoicesScanResult struct {
	delivered         int64
	hasChoice         bool
	firstFinishReason string
	firstRefusal      bool
	anyFinishReason   bool
}

// extractChatChoicesFast scans OpenAI Chat Completions "choices" in a single
// zero-alloc pass, extracting delivered delta bytes, finish_reason, and refusal
// simultaneously. Falls back (ok=false) when choices contains "message" objects,
// escaped keys, duplicate keys, or malformed JSON.
func extractChatChoicesFast(payload []byte) (res chatChoicesScanResult, ok bool) {
	var choicesRaw []byte
	seenChoices := false
	ambiguous := false
	walked := forEachJSONObjectMember(payload, func(key, rawVal []byte) bool {
		if len(key) == 7 && string(key) == "choices" {
			if seenChoices {
				ambiguous = true
				return false
			}
			seenChoices = true
			choicesRaw = rawVal
		}
		return true
	})
	if !walked || ambiguous {
		return res, false
	}
	if len(choicesRaw) < 2 || choicesRaw[0] != '[' {
		return res, true
	}

	choiceIdx := 0
	arrOK := forEachJSONArrayElement(choicesRaw, func(choiceRaw []byte) bool {
		res.hasChoice = true
		idx := choiceIdx
		choiceIdx++
		if len(choiceRaw) < 2 || choiceRaw[0] != '{' {
			return true
		}
		var deltaRaw []byte
		var seenDelta, seenFR bool
		choiceOK := forEachJSONObjectMember(choiceRaw, func(key, rawVal []byte) bool {
			switch string(key) {
			case "delta":
				if seenDelta {
					ambiguous = true
					return false
				}
				seenDelta = true
				deltaRaw = rawVal
			case "message":
				// Defer non-stream / message-bearing choices to gjson helper.
				ambiguous = true
				return false
			case "finish_reason":
				if seenFR {
					ambiguous = true
					return false
				}
				seenFR = true
				if len(rawVal) >= 2 && rawVal[0] == '"' {
					if len(rawVal) > 2 {
						res.anyFinishReason = true
					}
					if idx == 0 {
						if sr := decodeJSONStringTrimmed(rawVal); sr != "" {
							res.firstFinishReason = sr
						}
					}
				}
			}
			return true
		})
		if !choiceOK || ambiguous {
			ambiguous = true
			return false
		}
		if len(deltaRaw) >= 2 && deltaRaw[0] == '{' {
			var seenContent, seenRC, seenReasoning, seenRefusal, seenTC bool
			deltaOK := forEachJSONObjectMember(deltaRaw, func(key, rawVal []byte) bool {
				switch string(key) {
				case "content":
					if seenContent {
						ambiguous = true
						return false
					}
					seenContent = true
					if len(rawVal) >= 2 && rawVal[0] == '"' {
						res.delivered += deliveredJSONStringBytes(rawVal)
					}
				case "reasoning_content":
					if seenRC {
						ambiguous = true
						return false
					}
					seenRC = true
					if len(rawVal) >= 2 && rawVal[0] == '"' {
						res.delivered += deliveredJSONStringBytes(rawVal)
					}
				case "reasoning":
					if seenReasoning {
						ambiguous = true
						return false
					}
					seenReasoning = true
					if len(rawVal) >= 2 && rawVal[0] == '"' {
						res.delivered += deliveredJSONStringBytes(rawVal)
					}
				case "refusal":
					if seenRefusal {
						ambiguous = true
						return false
					}
					seenRefusal = true
					if len(rawVal) >= 2 && rawVal[0] == '"' {
						n := deliveredJSONStringBytes(rawVal)
						res.delivered += n
						if idx == 0 && n > 0 {
							res.firstRefusal = true
						}
					}
				case "tool_calls":
					if seenTC {
						ambiguous = true
						return false
					}
					seenTC = true
					if len(rawVal) >= 2 && rawVal[0] == '[' {
						tcBytes, tcOK := extractChatDeltaToolCallBytesFast(rawVal)
						if !tcOK {
							ambiguous = true
							return false
						}
						res.delivered += tcBytes
					}
				}
				return true
			})
			if !deltaOK || ambiguous {
				ambiguous = true
				return false
			}
		}
		return true
	})
	if !arrOK || ambiguous {
		return chatChoicesScanResult{}, false
	}
	return res, true
}

func extractChatDeltaToolCallBytesFast(toolCallsRaw []byte) (int64, bool) {
	var total int64
	ambiguous := false
	ok := forEachJSONArrayElement(toolCallsRaw, func(tcRaw []byte) bool {
		if len(tcRaw) < 2 || tcRaw[0] != '{' {
			return true
		}
		var fnRaw []byte
		seenFn := false
		tcOK := forEachJSONObjectMember(tcRaw, func(key, rawVal []byte) bool {
			if len(key) == 8 && string(key) == "function" {
				if seenFn {
					ambiguous = true
					return false
				}
				seenFn = true
				fnRaw = rawVal
			}
			return true
		})
		if !tcOK || ambiguous {
			ambiguous = true
			return false
		}
		if len(fnRaw) < 2 || fnRaw[0] != '{' {
			return true
		}
		seenArgs := false
		fnOK := forEachJSONObjectMember(fnRaw, func(key, rawVal []byte) bool {
			if len(key) == 9 && string(key) == "arguments" {
				if seenArgs {
					ambiguous = true
					return false
				}
				seenArgs = true
				if len(rawVal) >= 2 && rawVal[0] == '"' {
					total += deliveredJSONStringBytes(rawVal)
				}
			}
			return true
		})
		if !fnOK || ambiguous {
			ambiguous = true
			return false
		}
		return true
	})
	if !ok || ambiguous {
		return 0, false
	}
	return total, true
}

// extractUsageObjectFast locates the highest-priority non-empty usage JSON
// object across response.usage, message.usage, usage, usageMetadata, and
// response.usageMetadata in a single zero-allocation walk. Returns ok=false on
// escaped/duplicate keys or malformed JSON so the caller falls back to gjson.
func extractUsageObjectFast(payload []byte) ([]byte, bool) {
	var responseRaw, messageRaw, usageRaw, usageMetaRaw []byte
	var seenResponse, seenMessage, seenUsage, seenUsageMeta bool
	ambiguous := false
	walked := forEachJSONObjectMember(payload, func(key, rawVal []byte) bool {
		switch string(key) {
		case "response":
			if seenResponse {
				ambiguous = true
				return false
			}
			seenResponse = true
			responseRaw = rawVal
		case "message":
			if seenMessage {
				ambiguous = true
				return false
			}
			seenMessage = true
			messageRaw = rawVal
		case "usage":
			if seenUsage {
				ambiguous = true
				return false
			}
			seenUsage = true
			usageRaw = rawVal
		case "usageMetadata":
			if seenUsageMeta {
				ambiguous = true
				return false
			}
			seenUsageMeta = true
			usageMetaRaw = rawVal
		}
		return true
	})
	if !walked || ambiguous {
		return nil, false
	}

	var respUsageRaw, respUsageMetaRaw []byte
	if len(responseRaw) >= 2 && responseRaw[0] == '{' {
		var seenRU, seenRM bool
		ok := forEachJSONObjectMember(responseRaw, func(key, rawVal []byte) bool {
			switch string(key) {
			case "usage":
				if seenRU {
					ambiguous = true
					return false
				}
				seenRU = true
				respUsageRaw = rawVal
			case "usageMetadata":
				if seenRM {
					ambiguous = true
					return false
				}
				seenRM = true
				respUsageMetaRaw = rawVal
			}
			return true
		})
		if !ok || ambiguous {
			return nil, false
		}
	}
	if len(respUsageRaw) > 2 && respUsageRaw[0] == '{' {
		return respUsageRaw, true
	}

	if len(messageRaw) >= 2 && messageRaw[0] == '{' {
		var msgUsageRaw []byte
		seenMU := false
		ok := forEachJSONObjectMember(messageRaw, func(key, rawVal []byte) bool {
			if len(key) == 5 && string(key) == "usage" {
				if seenMU {
					ambiguous = true
					return false
				}
				seenMU = true
				msgUsageRaw = rawVal
			}
			return true
		})
		if !ok || ambiguous {
			return nil, false
		}
		if len(msgUsageRaw) > 2 && msgUsageRaw[0] == '{' {
			return msgUsageRaw, true
		}
	}

	if len(usageRaw) > 2 && usageRaw[0] == '{' {
		return usageRaw, true
	}
	if len(usageMetaRaw) > 2 && usageMetaRaw[0] == '{' {
		return usageMetaRaw, true
	}
	if len(respUsageMetaRaw) > 2 && respUsageMetaRaw[0] == '{' {
		return respUsageMetaRaw, true
	}
	return nil, true
}
