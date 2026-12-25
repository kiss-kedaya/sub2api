package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

const (
	codexSelectedPagePartPrefix      = "codex_apps_selected_page_part_"
	codexWritingBlockEditsPartPrefix = "codex_apps_writing_block_edits_part_"
	codexAppConnectorReconnectedName = "connector_reconnected"
	maxCodexUntrustedContextNameLen  = 128
)

// Codex 桌面端/IDE（untrusted_as_tool_output）会把外部上下文或连接器事件作为
// “没有对应模型工具调用”的 function_call_output 直接塞进 input（namespace=agent
// 的任意 snake_case 上下文源，以及 namespace=codex_app 的 connector_reconnected）。
// 这些条目不是工具结果，HTTP Responses 的工具续链校验会把它们当成缺 call_id 的
// 工具输出而整单 400（#8609 / #766 / 工单 #535）。
// 这里把已识别的上下文还原成历史版本使用的 user 文本形式：保留内容与顺序，
// 也不静默丢弃；真正无 namespace / 未知 namespace / 带 call_id 的工具输出与
// 畸形条目仍走原有校验。
func normalizeCodexUntrustedContext(body []byte) ([]byte, bool) {
	if !mayContainCodexUntrustedContext(body) || !hasUniqueJSONMembers(body) {
		return body, false
	}
	var request map[string]json.RawMessage
	if json.Unmarshal(body, &request) != nil {
		return body, false
	}
	var input []json.RawMessage
	if json.Unmarshal(request["input"], &input) != nil {
		return body, false
	}
	changed := false
	for i, raw := range input {
		var item map[string]json.RawMessage
		if json.Unmarshal(raw, &item) != nil {
			continue
		}
		readString := func(key string) string {
			var value string
			_ = json.Unmarshal(item[key], &value)
			return value
		}
		namespace := readString("namespace")
		name := readString("name")
		if readString("type") != "function_call_output" || !isCodexUntrustedContextCandidate(namespace, name) {
			continue
		}
		// 只有完全不带 call_id（或空串）的条目才是上下文注入；已配对的真实
		// 工具输出一律不动，交给工具续链校验。
		if callID, exists := item["call_id"]; exists {
			var value string
			if bytes.Equal(bytes.TrimSpace(callID), []byte("null")) || json.Unmarshal(callID, &value) != nil || strings.TrimSpace(value) != "" {
				continue
			}
		}
		var output *string
		if json.Unmarshal(item["output"], &output) != nil || output == nil || !validCodexUntrustedContext(namespace, name, *output) {
			continue
		}
		text := "<external_" + name + ">" + *output + "</external_" + name + ">"
		if isCodexPageContextName(name) {
			text = "<external_" + name + ">\n" + *output + "\n</external_" + name + ">"
		}
		message := map[string]any{
			"type": "message",
			"role": "user",
			"content": []map[string]string{{
				"type": "input_text",
				"text": text,
			}},
		}
		encoded, err := json.Marshal(message)
		if err != nil {
			return body, false
		}
		input[i] = encoded
		changed = true
	}
	if !changed {
		return body, false
	}
	encodedInput, err := json.Marshal(input)
	if err != nil {
		return body, false
	}
	request["input"] = encodedInput
	encoded, err := json.Marshal(request)
	if err != nil {
		return body, false
	}
	return encoded, true
}

func isCodexPageContextName(name string) bool {
	return name == "codex_apps_open_page" || strings.HasPrefix(name, codexSelectedPagePartPrefix)
}

// isValidCodexUntrustedContextName 限制为规范的小写 ASCII snake_case 标识符，
// 防止注入非法标签字符、空白、控制字符或混入畸形名称。
func isValidCodexUntrustedContextName(name string) bool {
	if len(name) == 0 || len(name) > maxCodexUntrustedContextNameLen {
		return false
	}
	if name[0] < 'a' || name[0] > 'z' {
		return false
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func isCodexUntrustedContextCandidate(namespace, name string) bool {
	switch namespace {
	case "agent":
		if !isValidCodexUntrustedContextName(name) {
			return false
		}
		if strings.HasPrefix(name, codexSelectedPagePartPrefix) {
			_, _, ok := parseCodexPartRange(name, codexSelectedPagePartPrefix)
			return ok
		}
		if strings.HasPrefix(name, codexWritingBlockEditsPartPrefix) {
			_, _, ok := parseCodexPartRange(name, codexWritingBlockEditsPartPrefix)
			return ok
		}
		return true
	case "codex_app":
		return name == codexAppConnectorReconnectedName
	default:
		return false
	}
}

// mayContainCodexUntrustedContext 是归一化的必要前置条件，先做零解码扫描：
// 类型与命名空间/工具名都是 JSON 字符串，除非被 \u 转义，否则在正文里原样出现。
func mayContainCodexUntrustedContext(body []byte) bool {
	if bytes.Contains(body, []byte(`\u`)) {
		return true
	}
	if !bytes.Contains(body, []byte("function_call_output")) {
		return false
	}
	return bytes.Contains(body, []byte(`"agent"`)) || bytes.Contains(body, []byte(codexAppConnectorReconnectedName))
}

func validCodexUntrustedContext(namespace, name, output string) bool {
	if namespace == "agent" && isCodexPageContextName(name) {
		return validCodexPageContext(name, output)
	}
	// 文本类外部上下文（含 codex_git_state / chatgpt_project_instructions /
	// automation_run / connector_reconnected / 未来扩展名）允许空串或纯空白输出，
	// 避免该条目滞留在对话历史里导致后续轮次持续 400 卡死。
	return true
}

func validCodexPageContext(name, output string) bool {
	if name == "codex_apps_open_page" {
		return validCodexPageSnapshot(output)
	}
	part, total, ok := parseCodexPartRange(name, codexSelectedPagePartPrefix)
	if !ok {
		return false
	}
	header, snapshot, ok := strings.Cut(output, "\n")
	if !ok || strings.TrimSuffix(header, "\r") != fmt.Sprintf("Companion Page snapshot part %d of %d:", part, total) || strings.TrimSpace(snapshot) == "" {
		return false
	}
	// 多段快照可能从 JSON 字符串中间切开，各段原样保留。
	return total > 1 || validCodexPageSnapshot(snapshot)
}

func parseCodexPartRange(name, prefix string) (part, total int, ok bool) {
	rest, hasPrefix := strings.CutPrefix(name, prefix)
	if !hasPrefix {
		return 0, 0, false
	}
	partStr, totalStr, hasSep := strings.Cut(rest, "_of_")
	if !hasSep {
		return 0, 0, false
	}
	part, ok = parsePositiveCanonicalInt(partStr)
	if !ok {
		return 0, 0, false
	}
	total, ok = parsePositiveCanonicalInt(totalStr)
	if !ok || part > total {
		return 0, 0, false
	}
	return part, total, true
}

func parsePositiveCanonicalInt(s string) (int, bool) {
	if len(s) == 0 || s[0] < '1' || s[0] > '9' {
		return 0, false
	}
	for i := 1; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, false
	}
	return n, true
}

func validCodexPageSnapshot(text string) bool {
	if !hasUniqueJSONMembers([]byte(text)) {
		return false
	}
	var snapshot map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &snapshot) != nil {
		return false
	}
	id, exists := snapshot["page_id"]
	if !exists {
		return false
	}
	if bytes.Equal(bytes.TrimSpace(id), []byte("null")) {
		return true
	}
	var value string
	return json.Unmarshal(id, &value) == nil && strings.TrimSpace(value) != ""
}
