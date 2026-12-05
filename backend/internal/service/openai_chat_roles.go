package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

func requiresSystemChatRole(account *Account, targetURL string) bool {
	if account == nil || account.Type != AccountTypeAPIKey {
		return false
	}
	switch account.Platform {
	case PlatformDeepseek, PlatformKimi, PlatformZhipu:
		return true
	}
	// OpenAI-compatible accounts can point at the same strict providers. Match
	// the selected destination's exact hostname, never the requested model ID.
	u, err := url.Parse(targetURL)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "api.deepseek.com", "api.kimi.com", "api.moonshot.cn", "api.moonshot.ai", "open.bigmodel.cn", "api.z.ai":
		return true
	}
	return false
}

// normalizeStrictChatDeveloperRoles adapts native Chat requests only after an
// account and destination have been selected. Unlike the Responses bridge, it
// does not reorder/merge messages or downgrade instructions to user messages.
// RawMessage preserves unknown fields and numeric precision. The input remains
// untouched so a retry on another account sees the original developer roles.
func normalizeStrictChatDeveloperRoles(account *Account, targetURL string, body []byte) ([]byte, error) {
	if !requiresSystemChatRole(account, targetURL) {
		return body, nil
	}
	// Nearly every body has no developer message; prove that on the raw text
	// instead of unmarshalling the body, the messages and every message.
	if !strictChatRolesMayChange(body) {
		return body, nil
	}
	// Fast span-patch rewrite when messages[] are well-formed and developer
	// roles are unescaped: replaces only the "developer" spans in a single
	// allocation instead of unmarshalling/marshalling the entire conversation.
	if out, ok := tryNormalizeStrictChatDeveloperRolesFast(body); ok {
		return out, nil
	}
	var root map[string]json.RawMessage
	if json.Unmarshal(body, &root) != nil || root == nil {
		return nil, errors.New("chat role normalization: invalid request object")
	}
	raw, exists := root["messages"]
	if !exists {
		return body, nil
	}
	var messages []json.RawMessage
	if json.Unmarshal(raw, &messages) != nil {
		return nil, errors.New("chat role normalization: invalid messages array")
	}
	changed := false
	for i, raw := range messages {
		var message map[string]json.RawMessage
		if json.Unmarshal(raw, &message) != nil || message == nil {
			return nil, errors.New("chat role normalization: invalid message object")
		}
		var role string
		if json.Unmarshal(message["role"], &role) != nil {
			return nil, errors.New("chat role normalization: invalid message role")
		}
		if role != "developer" {
			continue
		}
		message["role"] = json.RawMessage(`"system"`)
		updated, err := json.Marshal(message)
		if err != nil {
			return nil, errors.New("chat role normalization: cannot encode message")
		}
		messages[i] = updated
		changed = true
	}
	if !changed {
		return body, nil
	}
	updated, err := json.Marshal(messages)
	if err != nil {
		return nil, errors.New("chat role normalization: cannot encode messages")
	}
	root["messages"] = updated
	return json.Marshal(root)
}

func tryNormalizeStrictChatDeveloperRolesFast(body []byte) ([]byte, bool) {
	if !validJSON(body) {
		return nil, false
	}
	objStart := skipJSONWhitespace(body, 0)
	objEnd := len(body)
	for objEnd > objStart && isJSONSpace(body[objEnd-1]) {
		objEnd--
	}
	if objStart >= objEnd || body[objStart] != '{' || body[objEnd-1] != '}' {
		return nil, false
	}
	var msgArrStart, msgArrEnd int
	var hasMessages, dup bool
	if !jsonForEachMemberSpan(body, objStart, objEnd, func(key string, valStart, valEnd, _, _ int) bool {
		if key == "messages" {
			dup, hasMessages = dup || hasMessages, true
			msgArrStart, msgArrEnd = valStart, valEnd
		}
		return !dup
	}) || dup {
		return nil, false
	}
	if !hasMessages || (msgArrEnd-msgArrStart == 4 && string(body[msgArrStart:msgArrEnd]) == "null") {
		return body, true
	}
	if body[msgArrStart] != '[' {
		return nil, false
	}

	patch := newJSONSpanPatcher(body)
	fallback := false
	elemOK := jsonForEachElementSpan(body, msgArrStart, msgArrEnd, func(msgStart, msgEnd int) bool {
		if body[msgStart] != '{' {
			fallback = true
			return false
		}
		var roleStart, roleEnd int
		seenRole := false
		memOK := jsonForEachMemberSpan(body, msgStart, msgEnd, func(key string, valStart, valEnd, _, _ int) bool {
			if key == "role" {
				if seenRole {
					fallback = true
					return false
				}
				seenRole = true
				roleStart, roleEnd = valStart, valEnd
			}
			return true
		})
		if !memOK || !seenRole || fallback {
			fallback = true
			return false
		}
		roleRaw := body[roleStart:roleEnd]
		switch roleRaw[0] {
		case '"':
			if bytes.IndexByte(roleRaw, '\\') >= 0 {
				fallback = true
				return false
			}
			if string(roleRaw) == `"developer"` {
				patch.add(roleStart, roleEnd, false, `"system"`)
			}
		case 'n':
			if string(roleRaw) != "null" {
				fallback = true
				return false
			}
		default:
			fallback = true
			return false
		}
		return true
	})
	if !elemOK || fallback {
		return nil, false
	}
	if !patch.dirty() {
		return body, true
	}
	out, changed := patch.apply()
	if !changed {
		return nil, false
	}
	return out, true
}
