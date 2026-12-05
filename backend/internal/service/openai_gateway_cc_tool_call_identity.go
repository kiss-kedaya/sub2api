package service

import (
	"bytes"
	"strconv"
	"strings"
	"unsafe"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// stripEmptyChatToolCallIdentityFromSSELine 从 CC 流式 SSE 行中剔除
// choices[*].delta.tool_calls[*] 上的空 id / 空 function.name 字段。
//
// DashScope/DeepSeek 等 OpenAI 兼容上游会把同一个 tool_calls[index]
// 拆成多个 delta：首个 delta 带合法 id + function.name（arguments 可能
// 为空），后续参数 delta 带 id:"" 与 function.name:"" 只追加 arguments
// 碎片。dsh 等客户端按 `!== undefined` 合并字段，空串会被当成有效值
// 覆盖首包合法 id/name，最终得到 {"id":"","name":"",...} 导致
// ToolNotFoundError: unknown tool ""。这里无状态剔除空串字段（缺失
// 即不覆盖），不补写、不记忆首包 id/name，适用于所有走 raw CC 直转
// 路径的账号（不限定 DeepSeek）。
//
// 只处理流式 chunk 的 delta.tool_calls；非流式 message.tool_calls 不属于
// 本 helper 范围。
func stripEmptyChatToolCallIdentityFromSSELine(line string) string {
	payload, ok := extractOpenAISSEDataLine(line)
	if !ok {
		return line
	}
	trimmed := strings.TrimSpace(payload)
	if trimmed == "" || trimmed == "[DONE]" {
		return line
	}
	// Zero-alloc fast exits before touching JSON parsing or byte copies:
	// 1. Most chunks do not contain tool_calls at all.
	// 2. An empty JSON string value is always literally `""` (escape sequences
	//    cannot evaluate to an empty string), so standard argument-delta chunks
	//    without `""` never need rewriting.
	// 3. Without "id", "name", or a unicode-escaped key ("\u"), neither target
	//    field can exist.
	if !strings.Contains(payload, "tool_calls") || !strings.Contains(payload, `""`) {
		return line
	}
	if !strings.Contains(payload, "id") && !strings.Contains(payload, "name") && !strings.Contains(payload, `\u`) {
		return line
	}
	prefixLen := len(line) - len(payload)
	if prefixLen < 0 {
		return line
	}

	// Read-only zero-copy byte view of payload (never mutated).
	payloadBytes := unsafe.Slice(unsafe.StringData(payload), len(payload))
	var editsBuf [8]jsonEdit
	edits, handled := collectEmptyChatToolCallIdentityEdits(payloadBytes, editsBuf[:0])
	if handled {
		if len(edits) == 0 || !gjson.ValidBytes(payloadBytes) {
			return line
		}
		var sb strings.Builder
		size := len(line)
		for _, e := range edits {
			size += len(e.replacement) - (e.end - e.start)
		}
		sb.Grow(size)
		_, _ = sb.WriteString(line[:prefixLen])
		prev := 0
		for _, e := range edits {
			_, _ = sb.WriteString(payload[prev:e.start])
			_, _ = sb.WriteString(e.replacement)
			prev = e.end
		}
		_, _ = sb.WriteString(payload[prev:])
		return sb.String()
	}

	rewritten, changed := stripEmptyChatToolCallIdentityLegacyGJSON([]byte(payload))
	if !changed {
		return line
	}
	return line[:prefixLen] + string(rewritten)
}

// stripEmptyChatToolCallIdentity 从单个 CC 流式 chunk payload 中删除
// choices[*].delta.tool_calls[*] 上存在但为空字符串的 id 与
// function.name 字段；arguments（即使是空串）、index、type 与其它字段
// 一律保留，非空 id/name 不动。多 choice、多 index 都会处理。
//
// 返回 (原始 payload, false) 当：payload 为空、不含 "tool_calls"、
// 非法 JSON、无 choices / delta / tool_calls 数组、或没有需要删除的
// 字段。sjson 删除失败时 fail-closed 返回原始 payload。
func stripEmptyChatToolCallIdentity(payload []byte) ([]byte, bool) {
	if len(payload) == 0 {
		return payload, false
	}
	// 热路径快速失败：绝大多数 chunk 没有 tool_calls 或不含空字符串 ""。
	if !bytes.Contains(payload, []byte("tool_calls")) || !bytes.Contains(payload, []byte(`""`)) {
		return payload, false
	}
	if !bytes.Contains(payload, []byte("id")) && !bytes.Contains(payload, []byte("name")) && !bytes.Contains(payload, []byte(`\u`)) {
		return payload, false
	}

	var editsBuf [8]jsonEdit
	edits, handled := collectEmptyChatToolCallIdentityEdits(payload, editsBuf[:0])
	if handled {
		if len(edits) == 0 || !gjson.ValidBytes(payload) {
			return payload, false
		}
		rewritten, err := applyJSONEdits(payload, edits)
		if err != nil {
			return payload, false
		}
		return rewritten, true
	}

	return stripEmptyChatToolCallIdentityLegacyGJSON(payload)
}

func isEmptyJSONStringLiteral(b []byte, start, end int) bool {
	return end-start == 2 && start >= 0 && end <= len(b) && b[start] == '"' && b[start+1] == '"'
}

// collectEmptyChatToolCallIdentityEdits performs a single-pass zero-allocation
// span scan over choices[*].delta.tool_calls[*] to collect byte-range deletions
// for empty "id":"" and "function":{"name":""} members on compact JSON objects.
// Returns handled=false for escaped keys, duplicate keys, or loose whitespace
// formatting so callers fall back to the exact sjson implementation.
func collectEmptyChatToolCallIdentityEdits(payload []byte, edits []jsonEdit) ([]jsonEdit, bool) {
	start := skipJSONWhitespace(payload, 0)
	if start >= len(payload) || payload[start] != '{' {
		return nil, false
	}
	end := len(payload)
	for end > start && isJSONSpace(payload[end-1]) {
		end--
	}
	if end-start < 2 || payload[end-1] != '}' {
		return nil, false
	}

	var choicesStart, choicesEnd int
	choicesSeen := 0
	topOK := jsonForEachMemberSpan(payload, start, end, func(key string, valStart, valEnd, _, _ int) bool {
		if key == "choices" {
			choicesSeen++
			if choicesSeen == 1 {
				choicesStart, choicesEnd = valStart, valEnd
			}
		}
		return true
	})
	if !topOK || choicesSeen > 1 {
		return nil, false
	}
	if choicesSeen == 0 || payload[choicesStart] != '[' {
		return edits, true
	}

	var (
		tcMembersBuf [12]jsonObjMember
		fnMembersBuf [8]jsonObjMember
		fallback     bool
	)

	choicesOK := jsonForEachElementSpan(payload, choicesStart, choicesEnd, func(choiceStart, choiceEnd int) bool {
		if payload[choiceStart] != '{' {
			return true
		}
		var deltaStart, deltaEnd int
		deltaSeen := 0
		choiceOK := jsonForEachMemberSpan(payload, choiceStart, choiceEnd, func(key string, valStart, valEnd, _, _ int) bool {
			if key == "delta" {
				deltaSeen++
				if deltaSeen == 1 {
					deltaStart, deltaEnd = valStart, valEnd
				}
			}
			return true
		})
		if !choiceOK || deltaSeen > 1 {
			fallback = true
			return false
		}
		if deltaSeen == 0 || payload[deltaStart] != '{' {
			return true
		}

		var tcArrStart, tcArrEnd int
		tcArrSeen := 0
		deltaOK := jsonForEachMemberSpan(payload, deltaStart, deltaEnd, func(key string, valStart, valEnd, _, _ int) bool {
			if key == "tool_calls" {
				tcArrSeen++
				if tcArrSeen == 1 {
					tcArrStart, tcArrEnd = valStart, valEnd
				}
			}
			return true
		})
		if !deltaOK || tcArrSeen > 1 {
			fallback = true
			return false
		}
		if tcArrSeen == 0 || payload[tcArrStart] != '[' {
			return true
		}

		tcArrOK := jsonForEachElementSpan(payload, tcArrStart, tcArrEnd, func(tcStart, tcEnd int) bool {
			if payload[tcStart] != '{' {
				return true
			}
			tcMembers := tcMembersBuf[:0]
			idMember := -1
			idEmpty := false
			idSeen := 0
			fnMember := -1
			fnStart, fnEnd := 0, 0
			fnSeen := 0
			tcOK := jsonForEachMemberSpan(payload, tcStart, tcEnd, func(key string, valStart, valEnd, memberStart, memberEnd int) bool {
				idx := len(tcMembers)
				tcMembers = append(tcMembers, jsonObjMember{start: memberStart, end: memberEnd})
				switch key {
				case "id":
					idSeen++
					if idSeen == 1 {
						idMember = idx
						idEmpty = isEmptyJSONStringLiteral(payload, valStart, valEnd)
					}
				case "function":
					fnSeen++
					if fnSeen == 1 {
						fnMember = idx
						fnStart, fnEnd = valStart, valEnd
					}
				}
				return true
			})
			if !tcOK || idSeen > 1 || fnSeen > 1 {
				fallback = true
				return false
			}

			var fnMembers []jsonObjMember
			fnNameMember := -1
			fnNameEmpty := false
			if fnMember >= 0 && payload[fnStart] == '{' {
				fnMembers = fnMembersBuf[:0]
				fnNameSeen := 0
				fnOK := jsonForEachMemberSpan(payload, fnStart, fnEnd, func(key string, valStart, valEnd, memberStart, memberEnd int) bool {
					idx := len(fnMembers)
					fnMembers = append(fnMembers, jsonObjMember{start: memberStart, end: memberEnd})
					if key == "name" {
						fnNameSeen++
						if fnNameSeen == 1 {
							fnNameMember = idx
							fnNameEmpty = isEmptyJSONStringLiteral(payload, valStart, valEnd)
						}
					}
					return true
				})
				if !fnOK || fnNameSeen > 1 {
					fallback = true
					return false
				}
			}

			if !idEmpty && !fnNameEmpty {
				return true
			}
			if idEmpty && !jsonObjMembersTight(payload, tcStart, tcMembers) {
				fallback = true
				return false
			}
			if fnNameEmpty && !jsonObjMembersTight(payload, fnStart, fnMembers) {
				fallback = true
				return false
			}

			// Emit edits in strictly ascending byte-offset order.
			if idEmpty && fnNameEmpty {
				if idMember < fnMember {
					edits = appendJSONMemberDrops(edits, tcMembers, idMember)
					edits = appendJSONMemberDrops(edits, fnMembers, fnNameMember)
				} else {
					edits = appendJSONMemberDrops(edits, fnMembers, fnNameMember)
					edits = appendJSONMemberDrops(edits, tcMembers, idMember)
				}
			} else if idEmpty {
				edits = appendJSONMemberDrops(edits, tcMembers, idMember)
			} else {
				edits = appendJSONMemberDrops(edits, fnMembers, fnNameMember)
			}
			return true
		})
		if !tcArrOK || fallback {
			fallback = true
			return false
		}
		return true
	})
	if !choicesOK || fallback {
		return nil, false
	}
	return edits, true
}

func stripEmptyChatToolCallIdentityLegacyGJSON(payload []byte) ([]byte, bool) {
	if !gjson.ValidBytes(payload) {
		return payload, false
	}
	choices := gjson.GetBytes(payload, "choices")
	if !choices.Exists() || !choices.IsArray() {
		return payload, false
	}
	updated := payload
	changed := false
	for ci, choice := range choices.Array() {
		delta := choice.Get("delta")
		if !delta.Exists() || !delta.IsObject() {
			continue
		}
		toolCalls := delta.Get("tool_calls")
		if !toolCalls.Exists() || !toolCalls.IsArray() {
			continue
		}
		for ti, tc := range toolCalls.Array() {
			if id := tc.Get("id"); id.Exists() && id.Type == gjson.String && id.Str == "" {
				next, err := sjson.DeleteBytes(updated, "choices."+strconv.Itoa(ci)+".delta.tool_calls."+strconv.Itoa(ti)+".id")
				if err != nil {
					return payload, false
				}
				updated = next
				changed = true
			}
			if name := tc.Get("function.name"); name.Exists() && name.Type == gjson.String && name.Str == "" {
				next, err := sjson.DeleteBytes(updated, "choices."+strconv.Itoa(ci)+".delta.tool_calls."+strconv.Itoa(ti)+".function.name")
				if err != nil {
					return payload, false
				}
				updated = next
				changed = true
			}
		}
	}
	if !changed {
		return payload, false
	}
	return updated, true
}
