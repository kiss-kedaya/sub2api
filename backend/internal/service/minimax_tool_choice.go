package service

import (
	"bytes"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	minimaxToolChoiceProtocolChatCompletions = "chat_completions"
	minimaxToolChoiceProtocolResponses       = "responses"
	minimaxToolChoiceProtocolMessages        = "messages"
)

// enforceMiniMaxToolChoice hardens tool_choice compliance for PlatformMiniMax
// upstreams where the model/relay may ignore tool_choice="none" or invoke a
// sibling tool despite an explicit named tool_choice:
//
//   - tool_choice="none" (OpenAI) or tool_choice={"type":"none"} (Anthropic):
//     strips tools, legacy functions, and tool_choice so the upstream physically
//     cannot emit any tool call.
//   - named function/tool choice: narrows the tools array to only the target
//     tool when multiple tools are declared and the target exists in tools.
//     If the named target is absent from tools, body is left untouched so
//     upstream returns its normal validation error.
func enforceMiniMaxToolChoice(account *Account, body []byte, protocol string) ([]byte, bool) {
	if account == nil || account.Platform != PlatformMiniMax || len(body) == 0 {
		return body, false
	}
	if !bytes.Contains(body, []byte(`"tool_choice"`)) {
		return body, false
	}
	tc := gjson.GetBytes(body, "tool_choice")
	if !tc.Exists() || tc.Type == gjson.Null {
		return body, false
	}

	// 1. tool_choice = none -> strip tools/functions/tool_choice completely.
	isNone := false
	switch protocol {
	case minimaxToolChoiceProtocolMessages:
		isNone = tc.IsObject() && strings.EqualFold(strings.TrimSpace(tc.Get("type").String()), "none")
	default:
		isNone = (tc.Type == gjson.String && strings.EqualFold(strings.TrimSpace(tc.String()), "none")) ||
			(tc.IsObject() && strings.EqualFold(strings.TrimSpace(tc.Get("type").String()), "none"))
	}
	if isNone {
		updated := body
		if gjson.GetBytes(updated, "tools").Exists() {
			if next, err := sjson.DeleteBytes(updated, "tools"); err == nil {
				updated = next
			}
		}
		if protocol == minimaxToolChoiceProtocolChatCompletions && gjson.GetBytes(updated, "functions").Exists() {
			if next, err := sjson.DeleteBytes(updated, "functions"); err == nil {
				updated = next
			}
		}
		if next, err := sjson.DeleteBytes(updated, "tool_choice"); err == nil {
			updated = next
		}
		return updated, !bytes.Equal(updated, body)
	}

	// 2. Named function/tool target -> narrow tools array to only that target.
	targetName := ""
	switch protocol {
	case minimaxToolChoiceProtocolChatCompletions:
		if tc.IsObject() && strings.EqualFold(strings.TrimSpace(tc.Get("type").String()), "function") {
			targetName = strings.TrimSpace(tc.Get("function.name").String())
		}
	case minimaxToolChoiceProtocolResponses:
		if tc.IsObject() && strings.EqualFold(strings.TrimSpace(tc.Get("type").String()), "function") {
			targetName = strings.TrimSpace(tc.Get("name").String())
		}
	case minimaxToolChoiceProtocolMessages:
		if tc.IsObject() && strings.EqualFold(strings.TrimSpace(tc.Get("type").String()), "tool") {
			targetName = strings.TrimSpace(tc.Get("name").String())
		}
	}
	if targetName == "" {
		return body, false
	}

	tools := gjson.GetBytes(body, "tools")
	if !tools.Exists() || !tools.IsArray() {
		return body, false
	}
	items := tools.Array()
	if len(items) <= 1 {
		return body, false
	}

	var matched []string
	for _, item := range items {
		name := ""
		switch protocol {
		case minimaxToolChoiceProtocolChatCompletions:
			if strings.EqualFold(strings.TrimSpace(item.Get("type").String()), "function") {
				name = strings.TrimSpace(item.Get("function.name").String())
			}
		case minimaxToolChoiceProtocolResponses:
			if strings.EqualFold(strings.TrimSpace(item.Get("type").String()), "function") {
				name = strings.TrimSpace(item.Get("name").String())
			}
		case minimaxToolChoiceProtocolMessages:
			name = strings.TrimSpace(item.Get("name").String())
		}
		if name == targetName {
			matched = append(matched, item.Raw)
		}
	}
	if len(matched) == 0 || len(matched) == len(items) {
		return body, false
	}

	narrowed := "[" + strings.Join(matched, ",") + "]"
	updated, err := sjson.SetRawBytes(body, "tools", []byte(narrowed))
	if err != nil {
		return body, false
	}
	return updated, true
}
