package service

import (
	"bytes"
	"strings"
	"unsafe"

	"github.com/tidwall/gjson"
)

var (
	anthropicUsageKeyBytes             = []byte(`"usage"`)
	anthropicUsageTriggerBillingUsage  = []byte(`"billing_usage"`)
	anthropicUsageTriggerClaudeCache   = []byte(`"claude_cache_creation_`)
	anthropicUsageTriggerUsageSemantic = []byte(`"usage_semantic"`)
	anthropicUsageTriggerUsageSource   = []byte(`"usage_source"`)
	anthropicUsageUnicodeEscapeBytes   = []byte(`\u`)
)

// sanitizeAnthropicMessagesUsageJSON strips leaked upstream relay-internal
// usage fields (billing_usage, usage_semantic, usage_source,
// claude_cache_creation_*) from top-level usage objects in a non-streaming
// Anthropic /v1/messages JSON response body. Clean or non-JSON payloads are
// returned untouched with zero allocations.
func sanitizeAnthropicMessagesUsageJSON(body []byte) []byte {
	if !anthropicUsagePayloadMayNeedSanitization(body) {
		return body
	}
	out, changed := sanitizeAnthropicMessagesUsagePayload(body, false)
	if !changed {
		return body
	}
	return out
}

// sanitizeAnthropicMessagesUsageSSEData strips leaked upstream relay-internal
// usage fields from a single Anthropic /v1/messages SSE JSON event payload
// (message_start -> message.usage, message_delta -> usage). Clean payloads,
// non-lifecycle events, and malformed JSON are returned untouched with zero
// allocations.
func sanitizeAnthropicMessagesUsageSSEData(data []byte) []byte {
	if !anthropicUsagePayloadMayNeedSanitization(data) {
		return data
	}
	out, changed := sanitizeAnthropicMessagesUsagePayload(data, true)
	if !changed {
		return data
	}
	return out
}

// sanitizeAnthropicMessagesUsageSSELine strips leaked upstream relay-internal
// usage fields from a single Anthropic /v1/messages SSE `data:` line while
// preserving its exact upstream `data:` prefix, spacing, and line endings.
// Non-data lines, `[DONE]`, malformed JSON, non-lifecycle events, and clean
// payloads are returned untouched with zero allocations.
func sanitizeAnthropicMessagesUsageSSELine(line string) string {
	out, _ := sanitizeAnthropicMessagesUsageSSELineChanged(line)
	return out
}

func sanitizeAnthropicMessagesUsageSSELineChanged(line string) (string, bool) {
	payload, ok := extractAnthropicSSEDataLine(line)
	if !ok {
		return line, false
	}
	trimmed := strings.TrimSpace(payload)
	if trimmed == "" || trimmed == "[DONE]" {
		return line, false
	}
	payloadBytes := unsafe.Slice(unsafe.StringData(payload), len(payload))
	if !anthropicUsagePayloadMayNeedSanitization(payloadBytes) {
		return line, false
	}
	prefixLen := len(line) - len(payload)
	if prefixLen < 0 {
		return line, false
	}
	rewritten, changed := sanitizeAnthropicMessagesUsagePayload(payloadBytes, true)
	if !changed {
		return line, false
	}
	var sb strings.Builder
	sb.Grow(prefixLen + len(rewritten))
	_, _ = sb.WriteString(line[:prefixLen])
	_, _ = sb.Write(rewritten)
	return sb.String(), true
}

func anthropicUsageBytesHaveLiteralTrigger(b []byte) bool {
	return bytes.Contains(b, anthropicUsageTriggerBillingUsage) ||
		bytes.Contains(b, anthropicUsageTriggerClaudeCache) ||
		bytes.Contains(b, anthropicUsageTriggerUsageSemantic) ||
		bytes.Contains(b, anthropicUsageTriggerUsageSource)
}

func anthropicUsageBytesHaveTrigger(b []byte) bool {
	return anthropicUsageBytesHaveLiteralTrigger(b) ||
		bytes.Contains(b, anthropicUsageUnicodeEscapeBytes)
}

func anthropicUsagePayloadMayNeedSanitization(payload []byte) bool {
	if len(payload) == 0 {
		return false
	}
	if !bytes.Contains(payload, anthropicUsageKeyBytes) {
		return bytes.Contains(payload, anthropicUsageUnicodeEscapeBytes) &&
			anthropicUsageBytesHaveLiteralTrigger(payload)
	}
	return anthropicUsageBytesHaveLiteralTrigger(payload) ||
		bytes.Contains(payload, anthropicUsageUnicodeEscapeBytes)
}

type anthropicUsageSpan struct {
	start int
	end   int
}

type anthropicUsageMember struct {
	key      string
	keyStart int
	keyEnd   int
	valStart int
	valEnd   int
}

func isAnthropicUsageStripKey(key string) bool {
	switch key {
	case "billing_usage",
		"usage_semantic",
		"usage_source",
		"claude_cache_creation_5_m_tokens",
		"claude_cache_creation_1_h_tokens":
		return true
	default:
		return strings.HasPrefix(key, "claude_cache_creation_")
	}
}

func sanitizeAnthropicMessagesUsagePayload(body []byte, sseEventOnly bool) ([]byte, bool) {
	start := 0
	if len(body) >= 3 && body[0] == 0xEF && body[1] == 0xBB && body[2] == 0xBF {
		start = 3
	}
	start = skipJSONWhitespace(body, start)
	if start >= len(body) || body[start] != '{' {
		return body, false
	}
	end := len(body)
	for end > start && isJSONSpace(body[end-1]) {
		end--
	}
	if end-start < 2 || body[end-1] != '}' {
		return body, false
	}

	var (
		topType    string
		topObject  string
		usageBuf   [2]anthropicUsageSpan
		usageSpans = usageBuf[:0]
		msgBuf     [2]anthropicUsageSpan
		msgSpans   = msgBuf[:0]
	)
	walkOK := jsonForEachMemberSpanAllowEscapes(body, start, end, func(key string, valStart, valEnd, _, _ int) bool {
		switch key {
		case "type":
			topType = extractJSONMemberString(jsonView(body[valStart:valEnd]), false)
		case "object":
			topObject = extractJSONMemberString(jsonView(body[valStart:valEnd]), false)
		case "usage":
			if valStart < valEnd && body[valStart] == '{' {
				usageSpans = append(usageSpans, anthropicUsageSpan{start: valStart, end: valEnd})
			}
		case "message":
			if sseEventOnly && valStart < valEnd && body[valStart] == '{' {
				msgSpans = append(msgSpans, anthropicUsageSpan{start: valStart, end: valEnd})
			}
		}
		return true
	})
	if !walkOK {
		return body, false
	}
	// Never mutate error envelopes or OpenAI Responses API envelopes.
	if topType == "error" || strings.HasPrefix(topType, "response.") || topObject == "response" {
		return body, false
	}
	if sseEventOnly {
		switch topType {
		case "message_start":
			for _, msgSpan := range msgSpans {
				msgRaw := body[msgSpan.start:msgSpan.end]
				if !bytes.Contains(msgRaw, anthropicUsageKeyBytes) && !bytes.Contains(msgRaw, anthropicUsageUnicodeEscapeBytes) {
					continue
				}
				if !jsonForEachMemberSpanAllowEscapes(body, msgSpan.start, msgSpan.end, func(key string, valStart, valEnd, _, _ int) bool {
					if key == "usage" && valStart < valEnd && body[valStart] == '{' {
						usageSpans = append(usageSpans, anthropicUsageSpan{start: valStart, end: valEnd})
					}
					return true
				}) {
					return body, false
				}
			}
		case "message_delta":
			// Only top-level "usage" applies.
		default:
			return body, false
		}
	}
	if len(usageSpans) == 0 {
		return body, false
	}
	if len(usageSpans) > 1 {
		for i := 1; i < len(usageSpans); i++ {
			cur := usageSpans[i]
			j := i - 1
			for j >= 0 && usageSpans[j].start > cur.start {
				usageSpans[j+1] = usageSpans[j]
				j--
			}
			usageSpans[j+1] = cur
		}
	}

	var editsBuf [2]jsonEdit
	edits := editsBuf[:0]
	for _, span := range usageSpans {
		usageRaw := body[span.start:span.end]
		if !anthropicUsageBytesHaveTrigger(usageRaw) {
			continue
		}
		if !jsonDepthWithin(usageRaw, maxJSONFallbackDepth) || !gjson.ValidBytes(usageRaw) {
			return body, false
		}
		sanitized, changed := sanitizeAnthropicUsageObject(usageRaw)
		if changed {
			edits = append(edits, jsonEdit{
				start:       span.start,
				end:         span.end,
				replacement: string(sanitized),
			})
		}
	}
	if len(edits) == 0 {
		return body, false
	}
	if !jsonDepthWithin(body[start:end], maxJSONFallbackDepth) || !gjson.ValidBytes(body[start:end]) {
		return body, false
	}
	rewritten, err := applyJSONEdits(body, edits)
	if err != nil {
		return body, false
	}
	return rewritten, true
}

func sanitizeAnthropicUsageObject(usageRaw []byte) ([]byte, bool) {
	if len(usageRaw) < 2 || usageRaw[0] != '{' || usageRaw[len(usageRaw)-1] != '}' {
		return usageRaw, false
	}

	var (
		membersBuf [16]anthropicUsageMember
		members    = membersBuf[:0]
		changed    bool
	)
	walkOK := jsonForEachMemberSpanAllowEscapes(usageRaw, 0, len(usageRaw), func(key string, valStart, valEnd, keyStart, keyEnd int) bool {
		if isAnthropicUsageStripKey(key) {
			changed = true
		}
		members = append(members, anthropicUsageMember{
			key:      key,
			keyStart: keyStart,
			keyEnd:   keyEnd,
			valStart: valStart,
			valEnd:   valEnd,
		})
		return true
	})
	if !walkOK || !changed || len(members) == 0 {
		return usageRaw, false
	}

	var buf bytes.Buffer
	buf.Grow(len(usageRaw))
	_ = buf.WriteByte('{')
	wrote := false
	for _, m := range members {
		if isAnthropicUsageStripKey(m.key) {
			continue
		}
		if wrote {
			_ = buf.WriteByte(',')
		}
		wrote = true
		_, _ = buf.Write(usageRaw[m.keyStart:m.keyEnd])
		_ = buf.WriteByte(':')
		_, _ = buf.Write(usageRaw[m.valStart:m.valEnd])
	}
	_ = buf.WriteByte('}')
	return buf.Bytes(), true
}
