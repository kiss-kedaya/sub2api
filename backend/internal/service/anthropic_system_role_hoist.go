package service

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// hoistAnthropicSystemRoleMessages provides a compatibility fallback for
// Anthropic Messages API upstreams that reject role="system" inside messages[]
// ("messages: Unexpected role \"system\". The Messages API accepts a top-level
// system parameter, not \"system\" as an input message role.").
//
// Design invariants:
//   - Zero-allocation fast path: requests with no role="system" in messages[]
//     return (body, false) untouched without decoding JSON.
//   - Beta preservation: when anthropic-beta authorizes
//     mid-conversation-output-config-2026-07-01, system-role control messages
//     carrying output_config stay in messages[] intact.
//   - Prompt-cache prefix preservation: hoisted blocks are APPENDED after any
//     existing top-level system content (never prepended), keeping existing
//     system[0..] prefix cache breakpoints and billing attribution intact.
//   - Empty system messages (missing/null/""/[]/only empty text blocks) are
//     dropped from messages[] without emitting invalid empty text blocks.
//   - Lossless guard: a system-role message containing non-text blocks
//     (e.g. image/document/tool_use) that cannot legally live in top-level
//     system is left untouched rather than silently discarded.
//   - Never mutates body in place.
func hoistAnthropicSystemRoleMessages(body []byte, anthropicBetaHeader string) ([]byte, bool) {
	if !messagesMayHaveSystemRole(body) {
		return body, false
	}

	work := stripUTF8BOM(body)
	msgsRes := gjson.GetBytes(work, "messages")
	if !msgsRes.Exists() || !msgsRes.IsArray() {
		return body, false
	}

	var messages []json.RawMessage
	if err := json.Unmarshal([]byte(msgsRes.Raw), &messages); err != nil {
		return body, false
	}

	keepMidConversationOutputConfig := anthropicBetaTokensContains(
		anthropicBetaHeader, claude.BetaMidConversationOutputConfig,
	)

	changed := false
	rebuiltMessages := make([]json.RawMessage, 0, len(messages))
	var hoistedBlocks []json.RawMessage

	for _, rawMsg := range messages {
		var meta struct {
			Role         string          `json:"role"`
			Content      json.RawMessage `json:"content"`
			OutputConfig json.RawMessage `json:"output_config"`
			CacheControl json.RawMessage `json:"cache_control"`
		}
		if err := json.Unmarshal(rawMsg, &meta); err != nil {
			rebuiltMessages = append(rebuiltMessages, rawMsg)
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(meta.Role), "system") {
			rebuiltMessages = append(rebuiltMessages, rawMsg)
			continue
		}
		if keepMidConversationOutputConfig && hasNonNullRawJSON(meta.OutputConfig) {
			rebuiltMessages = append(rebuiltMessages, rawMsg)
			continue
		}

		blocks, hoistable := extractAnthropicSystemBlocksFromMessage(meta.Content, meta.CacheControl)
		if !hoistable {
			rebuiltMessages = append(rebuiltMessages, rawMsg)
			continue
		}
		changed = true
		hoistedBlocks = append(hoistedBlocks, blocks...)
	}

	if !changed {
		return body, false
	}

	var mergedSystem []json.RawMessage
	if len(hoistedBlocks) > 0 {
		var ok bool
		mergedSystem, ok = mergeAnthropicTopLevelSystem(work, hoistedBlocks)
		if !ok {
			return body, false
		}
	}

	rebuiltMsgsBytes, err := json.Marshal(rebuiltMessages)
	if err != nil {
		return body, false
	}
	out, err := sjson.SetRawBytes(work, "messages", rebuiltMsgsBytes)
	if err != nil {
		return body, false
	}

	if len(mergedSystem) > 0 {
		mergedSysBytes, err := json.Marshal(mergedSystem)
		if err != nil {
			return body, false
		}
		out, err = sjson.SetRawBytes(out, "system", mergedSysBytes)
		if err != nil {
			return body, false
		}
	}

	return out, true
}

// messagesMayHaveSystemRole checks with zero allocations whether body's
// top-level "messages" array could contain any object whose "role" is "system"
// (case-insensitive). Returns true conservatively on escapes, duplicate
// "messages" keys, or unwalkable JSON so the exact decoder remains authoritative.
func messagesMayHaveSystemRole(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	work := stripUTF8BOM(body)
	if len(work) == 0 {
		return false
	}

	messages, haveMessages, dupMessages := "", false, false
	complete := jsonForEachMember(jsonView(work), func(key, val string) bool {
		if key == "messages" {
			if haveMessages {
				dupMessages = true
				return false
			}
			messages, haveMessages = val, true
		}
		return true
	})
	if dupMessages || !complete {
		return true
	}
	if !haveMessages {
		return false
	}
	if messages == "" || messages[0] != '[' {
		return false
	}

	may := false
	walkedMsgs := jsonForEachElement(messages, func(elem string) bool {
		if elem == "" || elem[0] != '{' {
			return true
		}
		walkedObj := jsonForEachMember(elem, func(key, val string) bool {
			if key == "role" && isQuotedSystemRoleOrEscaped(val) {
				may = true
				return false
			}
			return true
		})
		if !walkedObj {
			may = true
		}
		return !may
	})
	return may || !walkedMsgs
}

func isQuotedSystemRoleOrEscaped(val string) bool {
	if len(val) < 2 || val[0] != '"' || val[len(val)-1] != '"' {
		return false
	}
	inner := val[1 : len(val)-1]
	if strings.IndexByte(inner, '\\') >= 0 {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(inner), "system")
}

func stripUTF8BOM(body []byte) []byte {
	if len(body) >= 3 && body[0] == 0xef && body[1] == 0xbb && body[2] == 0xbf {
		return body[3:]
	}
	return body
}

func hasNonNullRawJSON(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

// extractAnthropicSystemBlocksFromMessage converts a role="system" message's
// content (and optional message-level cache_control) into Anthropic top-level
// system text blocks. Returns (blocks, true) on success (blocks may be empty
// when the system message has no body), or (nil, false) if content contains
// non-text blocks or unsupported JSON types that must not be silently dropped.
func extractAnthropicSystemBlocksFromMessage(contentRaw, msgCacheControl json.RawMessage) ([]json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(contentRaw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, true
	}

	switch trimmed[0] {
	case '"':
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return nil, false
		}
		if text == "" {
			return nil, true
		}
		block, ok := marshalHoistedAnthropicSystemTextBlock(text, msgCacheControl)
		if !ok {
			return nil, false
		}
		return []json.RawMessage{block}, true

	case '[':
		var rawBlocks []json.RawMessage
		if err := json.Unmarshal(trimmed, &rawBlocks); err != nil {
			return nil, false
		}
		out := make([]json.RawMessage, 0, len(rawBlocks))
		for _, rb := range rawBlocks {
			rbTrimmed := bytes.TrimSpace(rb)
			if len(rbTrimmed) == 0 || rbTrimmed[0] != '{' {
				return nil, false
			}
			var hdr struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}
			if err := json.Unmarshal(rbTrimmed, &hdr); err != nil {
				return nil, false
			}
			switch hdr.Type {
			case "text":
				if hdr.Text == "" {
					continue
				}
				out = append(out, rbTrimmed)
			case "input_text":
				if hdr.Text == "" {
					continue
				}
				rewritten, err := sjson.SetBytes(rbTrimmed, "type", "text")
				if err != nil {
					return nil, false
				}
				out = append(out, json.RawMessage(rewritten))
			default:
				return nil, false
			}
		}
		if len(out) > 0 && hasNonNullRawJSON(msgCacheControl) {
			lastIdx := len(out) - 1
			if !gjson.GetBytes(out[lastIdx], "cache_control").Exists() {
				attached, err := sjson.SetRawBytes(out[lastIdx], "cache_control", bytes.TrimSpace(msgCacheControl))
				if err != nil {
					return nil, false
				}
				out[lastIdx] = json.RawMessage(attached)
			}
		}
		return out, true

	default:
		return nil, false
	}
}

func marshalHoistedAnthropicSystemTextBlock(text string, cacheControl json.RawMessage) (json.RawMessage, bool) {
	if hasNonNullRawJSON(cacheControl) {
		var block struct {
			Type         string          `json:"type"`
			Text         string          `json:"text"`
			CacheControl json.RawMessage `json:"cache_control"`
		}
		block.Type = "text"
		block.Text = text
		block.CacheControl = bytes.TrimSpace(cacheControl)
		raw, err := json.Marshal(block)
		if err != nil {
			return nil, false
		}
		return json.RawMessage(raw), true
	}
	var block struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	block.Type = "text"
	block.Text = text
	raw, err := json.Marshal(block)
	if err != nil {
		return nil, false
	}
	return json.RawMessage(raw), true
}

func mergeAnthropicTopLevelSystem(work []byte, hoisted []json.RawMessage) ([]json.RawMessage, bool) {
	sysRes := gjson.GetBytes(work, "system")
	switch {
	case !sysRes.Exists() || sysRes.Type == gjson.Null:
		return hoisted, true
	case sysRes.Type == gjson.String:
		var existing string
		if err := json.Unmarshal([]byte(sysRes.Raw), &existing); err != nil {
			return nil, false
		}
		if existing == "" {
			return hoisted, true
		}
		first, ok := marshalHoistedAnthropicSystemTextBlock(existing, nil)
		if !ok {
			return nil, false
		}
		merged := make([]json.RawMessage, 0, 1+len(hoisted))
		merged = append(merged, first)
		merged = append(merged, hoisted...)
		return merged, true
	case sysRes.IsArray():
		var existing []json.RawMessage
		if err := json.Unmarshal([]byte(sysRes.Raw), &existing); err != nil {
			return nil, false
		}
		merged := make([]json.RawMessage, 0, len(existing)+len(hoisted))
		merged = append(merged, existing...)
		merged = append(merged, hoisted...)
		return merged, true
	default:
		return nil, false
	}
}
