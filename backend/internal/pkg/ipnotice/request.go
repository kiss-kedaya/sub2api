package ipnotice

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const noticeFence = "\u2063\u2063"

// RenderNotice retains a reversible boundary without displaying protocol
// metadata. The plain configured notice remains the visible content.
func RenderNotice(notice string) string { return noticeFence + notice + noticeFence + "\n\n" }

// RenderNoticeSuffix closes the same reversible boundary at the end of the
// visible answer. Both boundaries live in the actual text, so clients that use
// final message snapshots see the same notice as streaming clients.
func RenderNoticeSuffix(notice string) string { return "\n\n" + noticeFence + notice + noticeFence }

// WrapOutputText puts the configured text on the first and last visible lines.
func WrapOutputText(text, notice string) string {
	return RenderNotice(notice) + text + RenderNoticeSuffix(notice)
}

func takeNotice(text string) (notice, rest string, ok bool) {
	if !strings.HasPrefix(text, noticeFence) {
		return "", text, false
	}
	end := strings.Index(text[len(noticeFence):], noticeFence)
	if end < 0 {
		return "", text, false
	}
	end += len(noticeFence)
	if end == len(noticeFence) || !strings.HasPrefix(text[end+len(noticeFence):], "\n\n") {
		return "", text, false
	}
	return text[len(noticeFence):end], text[end+len(noticeFence)+2:], true
}

func takeNoticeSuffix(text string) (notice, rest string, ok bool) {
	if !strings.HasSuffix(text, noticeFence) {
		return "", text, false
	}
	end := len(text) - len(noticeFence)
	start := strings.LastIndex(text[:end], noticeFence)
	if start < 2 || text[start-2:start] != "\n\n" || start+len(noticeFence) == end {
		return "", text, false
	}
	return text[start+len(noticeFence) : end], text[:start-2], true
}

// ReplayProtocolForPath includes control/tokenization aliases, where generated
// notice references must also be removed before the request reaches upstream.
func ReplayProtocolForPath(path string) Protocol {
	if strings.Contains(path, "/responses") {
		return Responses
	}
	return ProtocolForPath(strings.TrimSuffix(path, "/count_tokens"))
}

// Protocol identifies the client-facing request and response format.
type Protocol string

const (
	Anthropic Protocol = "anthropic"
	Chat      Protocol = "chat"
	Responses Protocol = "responses"
	Gemini    Protocol = "gemini"
)

// ProtocolForPath selects generation endpoints only. Token counting, media,
// discovery, billing, and compact control endpoints do not carry visible text.
func ProtocolForPath(path string) Protocol {
	switch {
	case strings.HasSuffix(path, "/messages"):
		return Anthropic
	case strings.HasSuffix(path, "/chat/completions"):
		return Chat
	case strings.HasSuffix(path, "/responses"):
		return Responses
	case strings.Contains(path, "/models/") && (strings.HasSuffix(path, ":generateContent") || strings.HasSuffix(path, ":streamGenerateContent")):
		return Gemini
	default:
		return ""
	}
}

func prefix(text, notice string) string {
	if strings.HasPrefix(text, notice) {
		return text
	}
	if text == "" {
		return notice + "\n\n"
	}
	return notice + "\n\n" + text
}

// InjectRequest adds a plain text notice to the current user input. Historical
// messages, function arguments, tool results, signatures, and image data remain
// byte-for-byte intact through targeted JSON edits.
func InjectRequest(body []byte, protocol Protocol, notice string) ([]byte, error) {
	if notice == "" || !gjson.ValidBytes(body) || !gjson.ParseBytes(body).IsObject() {
		return body, nil
	}
	body = NormalizeReplay(body, protocol)
	field, partsField, textType := "messages", "content", "text"
	switch protocol {
	case Responses:
		field, textType = "input", "input_text"
		input := gjson.GetBytes(body, field)
		if input.Type == gjson.String {
			return sjson.SetBytes(body, field, prefix(input.String(), notice))
		}
	case Gemini:
		field, partsField = "contents", "parts"
	case Chat, Anthropic:
	default:
		return body, nil
	}
	items := gjson.GetBytes(body, field).Array()
	// Only the last message belongs to this request's current input. If it is
	// a tool output, append a separate user message rather than alter its JSON.
	if len(items) > 0 && items[len(items)-1].Get("role").String() == "user" {
		path := field + "." + index(len(items)-1) + "." + partsField
		content := gjson.GetBytes(body, path)
		if content.Type == gjson.String {
			return sjson.SetBytes(body, path, prefix(content.String(), notice))
		}
		if content.IsArray() {
			for i, part := range content.Array() {
				kind := part.Get("type").String()
				if (kind == "text" || kind == "input_text" || protocol == Gemini) && part.Get("text").Type == gjson.String {
					return sjson.SetBytes(body, path+"."+index(i)+".text", prefix(part.Get("text").String(), notice))
				}
			}
			part := map[string]any{"text": notice}
			if protocol != Gemini {
				part["type"] = textType
			}
			return sjson.SetBytes(body, path+".-1", part)
		}
	}
	message := map[string]any{"role": "user", partsField: notice}
	switch protocol {
	case Responses:
		message[partsField] = []any{map[string]any{"type": "input_text", "text": notice}}
	case Gemini:
		message[partsField] = []any{map[string]any{"text": notice}}
	}
	if !gjson.GetBytes(body, field).IsArray() {
		return sjson.SetBytes(body, field, []any{message})
	}
	return sjson.SetBytes(body, field+".-1", message)
}

// hasReplayMarker reports whether body holds any of the three strings that mark a
// gateway-written notice: the notice fence as UTF-8, the same fence as JSON escapes, or
// a gateway notice message id. Its truth value is that of the three bytes.Contains calls
// it stands for. Almost every request holds none of them, so each needle uses an adaptive
// two-anchor AVX2 bytes.IndexByte scan that starts on an anchor absent from base64/prose
// (0xA3, '\\', '_') and immediately switches to a complementary rare anchor (0xE2, '6', 'w')
// whenever the active anchor trips densely (e.g. CJK continuations, escaped code, snake_case).
func hasReplayMarker(body []byte) bool {
	if len(body) < len(replayFence) {
		return false
	}
	return containsAdaptive(body, replayFence, 2, 0) ||
		containsAdaptive(body, replayEscapedFence, 6, 4) ||
		containsAdaptive(body, replayNoticeID, 11, 8)
}

// containsAdaptive reports whether needle occurs in body by scanning with
// bytes.IndexByte on anchor offset offA and swapping to offB whenever false
// stops arrive too densely (< minStridePerFail bytes apart on average).
func containsAdaptive(body, needle []byte, offA, offB int) bool {
	nLen := len(needle)
	if len(body) < nLen {
		return false
	}
	maxStart := len(body) - nLen
	pos := 0
	off := offA
	ch := needle[offA]
	altOff := offB
	altCh := needle[offB]

	const (
		switchCheckFails = 8
		minStridePerFail = 128
	)
	fails := 0
	windowStart := 0

	for pos <= maxStart {
		idx := bytes.IndexByte(body[pos+off:maxStart+off+1], ch)
		if idx < 0 {
			return false
		}
		start := pos + idx
		if body[start+altOff] == altCh && bytes.Equal(body[start:start+nLen], needle) {
			return true
		}
		pos = start + 1
		fails++
		if fails == switchCheckFails {
			if pos-windowStart < switchCheckFails*minStridePerFail {
				off, altOff = altOff, off
				ch, altCh = altCh, ch
			}
			fails = 0
			windowStart = pos
		}
	}
	return false
}

var (
	replayFence        = []byte(noticeFence)
	replayEscapedFence = []byte(`\u2063\u2063`)
	replayNoticeID     = []byte("msg_gateway_notice_")
)

// NormalizeReplay reverses only gateway-created assistant/model notice blocks.
// Each marker identifies a response boundary. Replaying the same input edit on
// the preceding request prefix restores the original upstream conversation,
// including synthetic user input after a tool result. It does not store prompts
// or inspect user/tool/signature text for notices. Run this before IP matching,
// including after an IP change or after the operator disables/edits the policy.
func NormalizeReplay(body []byte, protocol Protocol) []byte {
	if protocol == "" || !hasReplayMarker(body) {
		return body
	}
	if !gjson.ValidBytes(body) {
		return body
	}
	field := "messages"
	if protocol == Responses {
		field = "input"
	}
	if protocol == Gemini {
		field = "contents"
	}
	items := gjson.GetBytes(body, field)
	if !items.IsArray() {
		return body
	}
	// Fast zero-allocation pass: a body can hit hasReplayMarker from user text,
	// tool results, thinking blocks, or malformed fences without requiring any
	// assistant message rewrite. Return body untouched without invoking sjson.
	needsEdit := false
	items.ForEach(func(_, item gjson.Result) bool {
		if protocol == Responses && item.Get("type").String() == "item_reference" && strings.HasPrefix(item.Get("id").String(), "msg_gateway_notice_") {
			needsEdit = true
			return false
		}
		role := item.Get("role").String()
		if role != "assistant" && role != "model" {
			return true
		}
		if protocol == Responses && strings.HasPrefix(item.Get("id").String(), "msg_gateway_notice_") {
			needsEdit = true
			return false
		}
		if assistantItemHasCleanableNotice(item, protocol) {
			needsEdit = true
			return false
		}
		return true
	})
	if !needsEdit {
		return body
	}

	itemList := items.Array()
	projected := make([]json.RawMessage, 0, len(itemList))
	modified := false
	for _, item := range itemList {
		if protocol == Responses && item.Get("type").String() == "item_reference" && strings.HasPrefix(item.Get("id").String(), "msg_gateway_notice_") {
			modified = true
			continue
		}
		role := item.Get("role").String()
		if role != "assistant" && role != "model" {
			projected = append(projected, json.RawMessage(item.Raw))
			continue
		}
		cleaned, notices := cleanAssistantNotice([]byte(item.Raw), protocol)
		if len(notices) > 0 {
			modified = true
		}
		for _, notice := range notices {
			// Input injection touches only the final message or appends one.
			// Rebuild that tail, avoiding a quadratic scan of long histories.
			responseStart := len(projected)
			if protocol == Responses {
				// A real Responses text message can follow reasoning or tool-call
				// items from the same response. Rebuild its preceding INPUT tail,
				// leaving those output items in their original order.
				for responseStart > 0 {
					prior := gjson.ParseBytes(projected[responseStart-1])
					kind := prior.Get("type").String()
					role := prior.Get("role").String()
					if role == "assistant" || kind == "reasoning" || (strings.HasSuffix(kind, "_call") && !strings.HasSuffix(kind, "_call_output")) {
						responseStart--
						continue
					}
					break
				}
			}
			tail := responseStart
			if tail > 0 {
				tail--
			}
			prefixBody := set([]byte(`{}`), field, projected[tail:responseStart])
			if injected, err := InjectRequest(prefixBody, protocol, notice); err == nil {
				responseItems := append([]json.RawMessage(nil), projected[responseStart:]...)
				projected = projected[:tail]
				for _, prior := range gjson.GetBytes(injected, field).Array() {
					projected = append(projected, json.RawMessage(prior.Raw))
				}
				projected = append(projected, responseItems...)
			}
		}
		if protocol == Responses && strings.HasPrefix(item.Get("id").String(), "msg_gateway_notice_") {
			modified = true
			continue
		}
		projected = append(projected, json.RawMessage(cleaned))
	}
	if !modified {
		return body
	}
	return set(body, field, projected)
}

func hasCleanableNoticeText(text string) bool {
	if _, _, ok := takeNotice(text); ok {
		return true
	}
	_, _, ok := takeNoticeSuffix(text)
	return ok
}

func assistantItemHasCleanableNotice(item gjson.Result, protocol Protocol) bool {
	if !strings.Contains(item.Raw, "\u2063") && !strings.Contains(item.Raw, `\u2063`) {
		return false
	}
	field, textField := "content", "text"
	if protocol == Gemini {
		field = "parts"
	}
	content := item.Get(field)
	if content.Type == gjson.String {
		return hasCleanableNoticeText(content.String())
	}
	if !content.IsArray() {
		return false
	}
	found := false
	content.ForEach(func(_, part gjson.Result) bool {
		if protocol == Gemini && (part.Get("thought").Bool() || part.Get("thoughtSignature").Exists()) {
			return true
		}
		kind := part.Get("type").String()
		if kind != "text" && kind != "output_text" && (protocol != Gemini || part.Get("text").Type != gjson.String) {
			return true
		}
		if hasCleanableNoticeText(part.Get(textField).String()) {
			found = true
			return false
		}
		return true
	})
	return found
}

func cleanAssistantNotice(body []byte, protocol Protocol) ([]byte, []string) {
	if !bytes.Contains(body, []byte("\u2063")) && !bytes.Contains(body, []byte(`\u2063`)) {
		return body, nil
	}
	var notices []string
	cleanText := func(text string) (string, bool) {
		changed := false
		remember := func(notice string) {
			for _, prior := range notices {
				if prior == notice {
					return
				}
			}
			notices = append(notices, notice)
		}
		if notice, rest, ok := takeNotice(text); ok {
			remember(notice)
			text, changed = rest, true
		}
		if notice, rest, ok := takeNoticeSuffix(text); ok {
			remember(notice)
			text, changed = rest, true
		}
		return text, changed
	}
	field, textField := "content", "text"
	if protocol == Gemini {
		field = "parts"
	}
	content := gjson.GetBytes(body, field)
	if content.Type == gjson.String {
		if rest, ok := cleanText(content.String()); ok {
			return set(body, field, rest), notices
		}
		return body, nil
	}
	if !content.IsArray() {
		return body, nil
	}
	partList := content.Array()
	parts := make([]json.RawMessage, 0, len(partList))
	for _, part := range partList {
		kind := part.Get("type").String()
		if protocol == Gemini && (part.Get("thought").Bool() || part.Get("thoughtSignature").Exists()) {
			parts = append(parts, json.RawMessage(part.Raw))
			continue
		}
		if kind != "text" && kind != "output_text" && (protocol != Gemini || part.Get("text").Type != gjson.String) {
			parts = append(parts, json.RawMessage(part.Raw))
			continue
		}
		if rest, ok := cleanText(part.Get(textField).String()); ok {
			if rest != "" {
				parts = append(parts, json.RawMessage(set([]byte(part.Raw), textField, rest)))
			}
		} else {
			parts = append(parts, json.RawMessage(part.Raw))
		}
	}
	if len(notices) == 0 {
		return body, nil
	}
	return set(body, field, parts), notices
}
