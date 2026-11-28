package service

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/tidwall/gjson"
)

// dropOrphanDeepSeekToolMessages removes role=tool messages whose
// tool_call_id was never announced by a preceding assistant tool_calls
// message. DeepSeek rejects the whole request with
// "Messages with role 'tool' must be a response to a preceding message with
// 'tool_calls'" and an agent history rewritten by a client can contain such
// orphans (e.g. after a reconnect or a dropped assistant turn).
//
// The scan reads the body in place (no copy of the messages array); the
// rebuilt array is written once, and only when something is dropped.
func dropOrphanDeepSeekToolMessages(body []byte) []byte {
	messages := gjson.Get(openAIWSPayloadStringView(body), "messages")
	if !messages.IsArray() {
		return body
	}
	var announced map[string]struct{}
	var dropped []int
	index := 0
	messages.ForEach(func(_, m gjson.Result) bool {
		switch m.Get("role").String() {
		case "assistant":
			for _, tc := range m.Get("tool_calls").Array() {
				if id := tc.Get("id").String(); id != "" {
					if announced == nil {
						announced = make(map[string]struct{})
					}
					announced[id] = struct{}{}
				}
			}
		case "tool":
			id := m.Get("tool_call_id").String()
			if _, ok := announced[id]; id == "" || !ok {
				dropped = append(dropped, index)
			}
		}
		index++
		return true
	})
	if len(dropped) == 0 {
		return body
	}
	arrayStart, arrayEnd, ok := jsonResultSpan(body, messages)
	if !ok || !gjson.Valid(messages.Raw) {
		return body
	}
	out := make([]byte, 0, len(body))
	out = append(out, body[:arrayStart]...)
	out = append(out, '[')
	index = 0
	next := 0
	intact := true
	messages.ForEach(func(_, m gjson.Result) bool {
		i := index
		index++
		if next < len(dropped) && dropped[next] == i {
			next++
			return true
		}
		start, end, ok := jsonResultSpan(body, m)
		if !ok {
			intact = false
			return false
		}
		if len(out) > arrayStart+1 {
			out = append(out, ',')
		}
		out = append(out, body[start:end]...)
		return true
	})
	if !intact {
		return body
	}
	out = append(out, ']')
	return append(out, body[arrayEnd:]...)
}

// normalizeDeepSeekChatMessages rebuilds tool pairs into the exact order
// DeepSeek requires (assistant tool_calls immediately followed by its tool
// replies). The orphan-only filter is not enough when another message sits
// between the assistant and its replies.
func normalizeDeepSeekChatMessages(body []byte) []byte {
	return normalizeDeepSeekChatMessagesCore(body, false)
}

// normalizeAndDropOrphanDeepSeekChatMessages fuses orphan tool removal and
// tool-pair normalization into a single zero-copy scan over messages.
func normalizeAndDropOrphanDeepSeekChatMessages(body []byte) []byte {
	return normalizeDeepSeekChatMessagesCore(body, true)
}

type chatMsgSpanMeta struct {
	absStart      int
	absEnd        int
	contentStart  int
	contentEnd    int
	tcValStart    int
	tcValEnd      int
	tcMemberStart int
	tcMemberEnd   int
	role          string
	toolCallID    string
	toolIDStart   int
	toolIDCount   int
	hasContent    bool
	hasToolCalls  bool
}

const (
	dsPairingScratchMaxMetas   = 1024
	dsPairingScratchMaxToolIDs = 1024
	dsPairingScratchMaxMapSize = 512
	dsPairingLinearSetCap      = 16
)

type dsPairingScratch struct {
	metas           []chatMsgSpanMeta
	toolIDs         []string
	announcedList   []string
	announcedMap    map[string]struct{}
	announcedUseMap bool
	announcedPeak   int
	seenToolList    []string
	seenToolMap     map[string]struct{}
	seenToolUseMap  bool
	seenToolPeak    int
	replies         map[string]int
	repliesPeak     int
	seenCallList    []string
	seenCallMap     map[string]struct{}
	seenCallUseMap  bool
	seenCallPeak    int
}

// bodytop-ok: pooled scan scratch spans and string sets for DeepSeek tool-pairing; never holds or returns request body byte slices.
var dsPairingScratchPool = sync.Pool{
	New: func() any {
		return &dsPairingScratch{
			metas:         make([]chatMsgSpanMeta, 0, 32),
			toolIDs:       make([]string, 0, 32),
			announcedList: make([]string, 0, dsPairingLinearSetCap),
			seenToolList:  make([]string, 0, dsPairingLinearSetCap),
			seenCallList:  make([]string, 0, dsPairingLinearSetCap),
		}
	},
}

func getDSPairingScratch() *dsPairingScratch {
	if s, ok := dsPairingScratchPool.Get().(*dsPairingScratch); ok && s != nil {
		return s
	}
	return &dsPairingScratch{
		metas:         make([]chatMsgSpanMeta, 0, 32),
		toolIDs:       make([]string, 0, 32),
		announcedList: make([]string, 0, dsPairingLinearSetCap),
		seenToolList:  make([]string, 0, dsPairingLinearSetCap),
		seenCallList:  make([]string, 0, dsPairingLinearSetCap),
	}
}

func putDSPairingScratch(s *dsPairingScratch) {
	if s == nil {
		return
	}
	// Zero every string header across the entire backing capacity before
	// returning to the pool so zero-copy jsonView slices never pin caller
	// request bodies, and unconditionally clear every non-nil map (even on
	// early fallback returns where peak counters were not updated).
	if cap(s.metas) > dsPairingScratchMaxMetas {
		s.metas = make([]chatMsgSpanMeta, 0, 32)
	} else {
		clear(s.metas[:cap(s.metas)])
		s.metas = s.metas[:0]
	}

	if cap(s.toolIDs) > dsPairingScratchMaxToolIDs {
		s.toolIDs = make([]string, 0, 32)
	} else {
		clear(s.toolIDs[:cap(s.toolIDs)])
		s.toolIDs = s.toolIDs[:0]
	}

	clear(s.announcedList[:cap(s.announcedList)])
	s.announcedList = s.announcedList[:0]
	if s.announcedMap != nil {
		if len(s.announcedMap) > dsPairingScratchMaxMapSize || s.announcedPeak > dsPairingScratchMaxMapSize {
			s.announcedMap = nil
		} else {
			clear(s.announcedMap)
		}
	}
	s.announcedUseMap = false
	s.announcedPeak = 0

	clear(s.seenToolList[:cap(s.seenToolList)])
	s.seenToolList = s.seenToolList[:0]
	if s.seenToolMap != nil {
		if len(s.seenToolMap) > dsPairingScratchMaxMapSize || s.seenToolPeak > dsPairingScratchMaxMapSize {
			s.seenToolMap = nil
		} else {
			clear(s.seenToolMap)
		}
	}
	s.seenToolUseMap = false
	s.seenToolPeak = 0

	if s.replies != nil {
		if len(s.replies) > dsPairingScratchMaxMapSize || s.repliesPeak > dsPairingScratchMaxMapSize {
			s.replies = nil
		} else {
			clear(s.replies)
		}
	}
	s.repliesPeak = 0

	clear(s.seenCallList[:cap(s.seenCallList)])
	s.seenCallList = s.seenCallList[:0]
	if s.seenCallMap != nil {
		if len(s.seenCallMap) > dsPairingScratchMaxMapSize || s.seenCallPeak > dsPairingScratchMaxMapSize {
			s.seenCallMap = nil
		} else {
			clear(s.seenCallMap)
		}
	}
	s.seenCallUseMap = false
	s.seenCallPeak = 0

	dsPairingScratchPool.Put(s)
}

func addDSStringSetPooled(list []string, m *map[string]struct{}, useMap *bool, peak *int, val string) ([]string, bool) {
	if *useMap {
		if _, exists := (*m)[val]; exists {
			return list, false
		}
		(*m)[val] = struct{}{}
		if n := len(*m); n > *peak {
			*peak = n
		}
		return list, true
	}
	if slices.Contains(list, val) {
		return list, false
	}
	if len(list) < dsPairingLinearSetCap {
		return append(list, val), true
	}
	if *m == nil {
		*m = make(map[string]struct{}, dsPairingLinearSetCap*2)
	}
	for _, k := range list {
		(*m)[k] = struct{}{}
	}
	(*m)[val] = struct{}{}
	*useMap = true
	if n := len(*m); n > *peak {
		*peak = n
	}
	return list, true
}

func inDSStringSetPooled(list []string, m map[string]struct{}, useMap bool, val string) bool {
	if useMap {
		_, ok := m[val]
		return ok
	}
	return slices.Contains(list, val)
}

func locateDeepSeekMessagesArray(body []byte) (int, int, bool) {
	if len(body) == 0 {
		return 0, 0, false
	}
	offset := 0
	if len(body) >= 3 && body[0] == 0xef && body[1] == 0xbb && body[2] == 0xbf {
		offset = 3
	}
	s := jsonView(body[offset:])
	var messagesVal string
	var hasMessages bool
	ok := jsonForEachMember(s, func(key, val string) bool {
		if key == "messages" {
			messagesVal = val
			hasMessages = true
			return false
		}
		return true
	})
	if !ok {
		raw := gjson.Get(jsonView(body), "messages")
		if !raw.IsArray() {
			return 0, 0, false
		}
		return jsonResultSpan(body, raw)
	}
	if !hasMessages || len(messagesVal) < 2 || messagesVal[0] != '[' {
		return 0, 0, false
	}
	start := int(uintptr(unsafe.Pointer(unsafe.StringData(messagesVal))) - uintptr(unsafe.Pointer(unsafe.SliceData(body))))
	end := start + len(messagesVal)
	if start < 0 || end > len(body) || body[start] != '[' || body[end-1] != ']' {
		return 0, 0, false
	}
	return start, end, true
}

func filterOrphanDeepSeekChatMessages(messages []apicompat.ChatMessage) []apicompat.ChatMessage {
	var announced map[string]struct{}
	var out []apicompat.ChatMessage
	for i, m := range messages {
		drop := false
		switch m.Role {
		case "assistant":
			for _, tc := range m.ToolCalls {
				if tc.ID != "" {
					if announced == nil {
						announced = make(map[string]struct{})
					}
					announced[tc.ID] = struct{}{}
				}
			}
		case "tool":
			if m.ToolCallID == "" {
				drop = true
			} else if _, ok := announced[m.ToolCallID]; !ok {
				drop = true
			}
		}
		if drop {
			if out == nil {
				out = make([]apicompat.ChatMessage, i, len(messages)-1)
				copy(out, messages[:i])
			}
			continue
		}
		if out != nil {
			out = append(out, m)
		}
	}
	if out == nil {
		return messages
	}
	return out
}

// normalizeDeepSeekChatMessagesGoFallback handles messages arrays containing
// case-variant, escaped, or duplicate JSON keys using Go's encoding/json
// semantics for both orphan filtering and tool-call pairing (avoiding gjson's
// case-sensitive key matching and surrogate unescape differences).
func normalizeDeepSeekChatMessagesGoFallback(body []byte, start, end int, dropOrphans bool) []byte {
	var messages []apicompat.ChatMessage
	if err := json.Unmarshal(body[start:end], &messages); err != nil {
		return body
	}
	if dropOrphans {
		messages = filterOrphanDeepSeekChatMessages(messages)
	}
	normalized := apicompat.NormalizeChatMessages(messages)
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return body
	}
	if bytes.Equal(encoded, body[start:end]) {
		return body
	}
	out := make([]byte, 0, len(body)-(end-start)+len(encoded))
	out = append(out, body[:start]...)
	out = append(out, encoded...)
	return append(out, body[end:]...)
}

// decodeJSONOptionalString extracts a string from a JSON field that encoding/json
// unmarshals into a Go string field: accepts JSON strings and null (empty string),
// rejecting all other JSON types. Plain ASCII strings without escapes stay
// zero-alloc; escaped or non-ASCII strings delegate to encoding/json so surrogate
// and invalid-UTF-8 decoding match Go's decoder identically.
func decodeJSONOptionalString(raw string) (string, bool) {
	if raw == "null" {
		return "", true
	}
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return "", false
	}
	inner := raw[1 : len(raw)-1]
	plainASCII := true
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if c == '\\' || c < 0x20 || c >= utf8.RuneSelf {
			plainASCII = false
			break
		}
	}
	if plainASCII {
		return inner, true
	}
	var decoded string
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return "", false
	}
	return decoded, true
}

// scanDeepSeekChatMessageDirect inspects a single chat message element starting
// at body[elemStart] (no leading whitespace) in a single linear pass and returns
// its end index in body. Nested tool_calls are parsed inline so every byte of
// the messages array is scanned at most once.
// Returns ok=false on escaped keys, case-variant tracked keys, duplicate tracked
// keys, type mismatches, or malformed syntax so the caller can fall back to the
// full encoding/json decoder.
func scanDeepSeekChatMessageDirect(body []byte, bodyStr string, elemStart, limit int, toolIDs []string, borrowed *dsPairingScratch) (meta chatMsgSpanMeta, elemEnd int, nextToolIDs []string, outBorrowed *dsPairingScratch, ok bool) {
	outBorrowed = borrowed
	if elemStart >= limit {
		return meta, elemStart, toolIDs, outBorrowed, false
	}
	meta.absStart = elemStart

	if body[elemStart] == 'n' {
		if elemStart+4 <= limit && bodyStr[elemStart:elemStart+4] == "null" {
			meta.absEnd = elemStart + 4
			return meta, elemStart + 4, toolIDs, outBorrowed, true
		}
		return meta, elemStart, toolIDs, outBorrowed, false
	}
	if body[elemStart] != '{' {
		return meta, elemStart, toolIDs, outBorrowed, false
	}

	i := skipJSONWhitespace(body[:limit], elemStart+1)
	if i >= limit {
		return meta, elemStart, toolIDs, outBorrowed, false
	}
	if body[i] == '}' {
		meta.absEnd = i + 1
		return meta, i + 1, toolIDs, outBorrowed, true
	}

	const (
		seenRoleKey = 1 << iota
		seenContentKey
		seenToolCallsKey
		seenToolCallIDKey
	)
	var seenKeys uint8
	origToolIDsLen := len(toolIDs)

	for {
		if i >= limit || body[i] != '"' {
			return meta, elemStart, toolIDs[:origToolIDsLen], outBorrowed, false
		}
		memberStart := i
		keyEnd, esc, keyOK := jsonSkipString(bodyStr, i)
		if !keyOK || esc || keyEnd >= limit {
			return meta, elemStart, toolIDs[:origToolIDsLen], outBorrowed, false
		}
		key := bodyStr[i+1 : keyEnd-1]
		i = skipJSONWhitespace(body[:limit], keyEnd)
		if i >= limit || body[i] != ':' {
			return meta, elemStart, toolIDs[:origToolIDsLen], outBorrowed, false
		}
		i = skipJSONWhitespace(body[:limit], i+1)
		if i >= limit {
			return meta, elemStart, toolIDs[:origToolIDsLen], outBorrowed, false
		}
		valStart := i
		var valEnd int

		if key == "tool_calls" {
			if seenKeys&seenToolCallsKey != 0 {
				return meta, elemStart, toolIDs[:origToolIDsLen], outBorrowed, false
			}
			seenKeys |= seenToolCallsKey
			switch body[valStart] {
			case '[':
				var tcOK bool
				valEnd, toolIDs, outBorrowed, tcOK = scanDeepSeekToolCallsDirect(body, bodyStr, valStart, limit, toolIDs, outBorrowed)
				if !tcOK {
					return meta, elemStart, toolIDs[:origToolIDsLen], outBorrowed, false
				}
				if len(toolIDs) > origToolIDsLen {
					meta.hasToolCalls = true
					meta.toolIDStart = origToolIDsLen
					meta.toolIDCount = len(toolIDs) - origToolIDsLen
					meta.tcValStart = valStart
					meta.tcValEnd = valEnd
					meta.tcMemberStart = memberStart
					meta.tcMemberEnd = valEnd
				}
			case 'n':
				if valStart+4 > limit || bodyStr[valStart:valStart+4] != "null" {
					return meta, elemStart, toolIDs[:origToolIDsLen], outBorrowed, false
				}
				valEnd = valStart + 4
			default:
				return meta, elemStart, toolIDs[:origToolIDsLen], outBorrowed, false
			}
		} else {
			var valOK bool
			valEnd, valOK = jsonSkipValueStrict(body, valStart)
			if !valOK || valEnd >= limit {
				return meta, elemStart, toolIDs[:origToolIDsLen], outBorrowed, false
			}
			raw := bodyStr[valStart:valEnd]
			switch key {
			case "role":
				if seenKeys&seenRoleKey != 0 {
					return meta, elemStart, toolIDs[:origToolIDsLen], outBorrowed, false
				}
				seenKeys |= seenRoleKey
				role, sOK := decodeJSONOptionalString(raw)
				if !sOK {
					return meta, elemStart, toolIDs[:origToolIDsLen], outBorrowed, false
				}
				meta.role = role
			case "content":
				if seenKeys&seenContentKey != 0 {
					return meta, elemStart, toolIDs[:origToolIDsLen], outBorrowed, false
				}
				seenKeys |= seenContentKey
				meta.hasContent = true
				meta.contentStart = valStart
				meta.contentEnd = valEnd
			case "tool_call_id":
				if seenKeys&seenToolCallIDKey != 0 {
					return meta, elemStart, toolIDs[:origToolIDsLen], outBorrowed, false
				}
				seenKeys |= seenToolCallIDKey
				id, sOK := decodeJSONOptionalString(raw)
				if !sOK {
					return meta, elemStart, toolIDs[:origToolIDsLen], outBorrowed, false
				}
				meta.toolCallID = id
			case "reasoning_content", "reasoning", "name", "cache_control", "refusal", "function_call", "audio", "annotations":
				// Fast-skip common non-tracked exact keys without case folding.
			default:
				// encoding/json matches struct tags case-insensitively; fall back
				// whenever a non-exact key matches a tracked message field.
				if strings.EqualFold(key, "role") ||
					strings.EqualFold(key, "content") ||
					strings.EqualFold(key, "tool_calls") ||
					strings.EqualFold(key, "tool_call_id") {
					return meta, elemStart, toolIDs[:origToolIDsLen], outBorrowed, false
				}
			}
		}

		i = skipJSONWhitespace(body[:limit], valEnd)
		if i >= limit {
			return meta, elemStart, toolIDs[:origToolIDsLen], outBorrowed, false
		}
		if body[i] == '}' {
			meta.absEnd = i + 1
			return meta, i + 1, toolIDs, outBorrowed, true
		}
		if body[i] != ',' {
			return meta, elemStart, toolIDs[:origToolIDsLen], outBorrowed, false
		}
		i = skipJSONWhitespace(body[:limit], i+1)
	}
}

func scanDeepSeekToolCallsDirect(body []byte, bodyStr string, arrStart, limit int, dst []string, borrowed *dsPairingScratch) (int, []string, *dsPairingScratch, bool) {
	origLen := len(dst)
	useBorrowed := borrowed != nil && dst != nil
	i := skipJSONWhitespace(body[:limit], arrStart+1)
	if i >= limit {
		return arrStart, dst[:origLen], borrowed, false
	}
	if body[i] == ']' {
		return i + 1, dst, borrowed, true
	}
	for {
		var elemEnd int
		var id string
		switch body[i] {
		case 'n':
			if i+4 > limit || bodyStr[i:i+4] != "null" {
				if useBorrowed {
					borrowed.toolIDs = borrowed.toolIDs[:origLen]
					return arrStart, borrowed.toolIDs, borrowed, false
				}
				return arrStart, dst[:origLen], borrowed, false
			}
			elemEnd = i + 4
		case '{':
			var idOK bool
			id, elemEnd, idOK = scanDeepSeekToolCallIDDirect(body, bodyStr, i, limit)
			if !idOK {
				if useBorrowed {
					borrowed.toolIDs = borrowed.toolIDs[:origLen]
					return arrStart, borrowed.toolIDs, borrowed, false
				}
				return arrStart, dst[:origLen], borrowed, false
			}
		default:
			if useBorrowed {
				borrowed.toolIDs = borrowed.toolIDs[:origLen]
				return arrStart, borrowed.toolIDs, borrowed, false
			}
			return arrStart, dst[:origLen], borrowed, false
		}
		if useBorrowed {
			borrowed.toolIDs = append(borrowed.toolIDs, id)
		} else if dst != nil && len(dst) == cap(dst) && borrowed == nil {
			borrowed = getDSPairingScratch()
			borrowed.toolIDs = borrowed.toolIDs[:0]
			for _, existing := range dst {
				borrowed.toolIDs = append(borrowed.toolIDs, existing)
			}
			borrowed.toolIDs = append(borrowed.toolIDs, id)
			useBorrowed = true
		} else {
			dst = append(dst, id)
		}

		i = skipJSONWhitespace(body[:limit], elemEnd)
		if i >= limit {
			if useBorrowed {
				borrowed.toolIDs = borrowed.toolIDs[:origLen]
				return arrStart, borrowed.toolIDs, borrowed, false
			}
			return arrStart, dst[:origLen], borrowed, false
		}
		if body[i] == ']' {
			if useBorrowed {
				return i + 1, borrowed.toolIDs, borrowed, true
			}
			return i + 1, dst, borrowed, true
		}
		if body[i] != ',' {
			if useBorrowed {
				borrowed.toolIDs = borrowed.toolIDs[:origLen]
				return arrStart, borrowed.toolIDs, borrowed, false
			}
			return arrStart, dst[:origLen], borrowed, false
		}
		i = skipJSONWhitespace(body[:limit], i+1)
		if i >= limit {
			if useBorrowed {
				borrowed.toolIDs = borrowed.toolIDs[:origLen]
				return arrStart, borrowed.toolIDs, borrowed, false
			}
			return arrStart, dst[:origLen], borrowed, false
		}
	}
}

func scanDeepSeekToolCallIDDirect(body []byte, bodyStr string, objStart, limit int) (string, int, bool) {
	i := skipJSONWhitespace(body[:limit], objStart+1)
	if i >= limit {
		return "", objStart, false
	}
	if body[i] == '}' {
		return "", i + 1, true
	}
	var id string
	seenID := false
	for {
		if i >= limit || body[i] != '"' {
			return "", objStart, false
		}
		keyEnd, esc, keyOK := jsonSkipString(bodyStr, i)
		if !keyOK || esc || keyEnd >= limit {
			return "", objStart, false
		}
		key := bodyStr[i+1 : keyEnd-1]
		i = skipJSONWhitespace(body[:limit], keyEnd)
		if i >= limit || body[i] != ':' {
			return "", objStart, false
		}
		i = skipJSONWhitespace(body[:limit], i+1)
		if i >= limit {
			return "", objStart, false
		}
		valStart := i
		valEnd, valOK := jsonSkipValueStrict(body, valStart)
		if !valOK || valEnd >= limit {
			return "", objStart, false
		}
		switch key {
		case "id":
			if seenID {
				return "", objStart, false
			}
			seenID = true
			decoded, sOK := decodeJSONOptionalString(bodyStr[valStart:valEnd])
			if !sOK {
				return "", objStart, false
			}
			id = decoded
		case "type", "function", "index", "cache_control":
			// Fast-skip common non-tracked exact keys without case folding.
		default:
			if strings.EqualFold(key, "id") {
				return "", objStart, false
			}
		}

		i = skipJSONWhitespace(body[:limit], valEnd)
		if i >= limit {
			return "", objStart, false
		}
		if body[i] == '}' {
			return id, i + 1, true
		}
		if body[i] != ',' {
			return "", objStart, false
		}
		i = skipJSONWhitespace(body[:limit], i+1)
	}
}

// isBlankChatContentRaw matches apicompat.isBlankChatContent semantics without
// unmarshaling plain strings or missing/null values.
func isBlankChatContentRaw(content []byte) bool {
	content = bytes.TrimSpace(content)
	if len(content) == 0 || string(content) == "null" || string(content) == `""` {
		return true
	}
	switch content[0] {
	case '"':
		// Any valid JSON string other than `""` unmarshals to a non-empty string
		// (whitespace-only strings like `"  "` are intentionally non-blank in
		// apicompat.isBlankChatContent).
		var text string
		if err := json.Unmarshal(content, &text); err == nil {
			return text == ""
		}
		return true
	case '[':
		var parts []apicompat.ChatContentPart
		if err := json.Unmarshal(content, &parts); err == nil {
			for _, part := range parts {
				if part.Type == "text" && part.Text != "" {
					return false
				}
			}
		}
		return true
	default:
		return true
	}
}

// appendObjectWithoutMember appends the JSON object body[objStart:objEnd] into
// dst with the single member at [memberStart, memberEnd) and its adjacent comma
// excised, preserving all other members and raw formatting untouched.
func appendObjectWithoutMember(dst, body []byte, objStart, objEnd, memberStart, memberEnd int) []byte {
	delStart := memberStart
	delEnd := memberEnd

	after := skipJSONWhitespace(body[:objEnd], memberEnd)
	if after < objEnd-1 && body[after] == ',' {
		delEnd = after + 1
	} else {
		before := memberStart - 1
		for before > objStart && isJSONSpace(body[before]) {
			before--
		}
		if before > objStart && body[before] == ',' {
			delStart = before
		}
	}

	dst = append(dst, body[objStart:delStart]...)
	return append(dst, body[delEnd:objEnd]...)
}

type dsScanOutcome uint8

const (
	dsScanClean dsScanOutcome = iota
	dsScanNeedsRewrite
	dsScanFallbackLegacy
)

// checkDeepSeekChatMessagesNoop performs a single linear zero-copy scan of the
// messages array without recording message spans. Requests with <=16 tool calls
// stay completely on stack buffers (0 allocs even under -race); larger requests
// lazily borrow pooled maps so steady-state clean traffic does 0 allocs.
// It returns immediately on the first orphan, out-of-order message, or syntax
// fallback condition.
func checkDeepSeekChatMessagesNoop(body []byte, bodyStr string, start, end int, dropOrphans bool) dsScanOutcome {
	arrLimit := end - 1
	i := skipJSONWhitespace(body[:end], start+1)
	if i == arrLimit {
		return dsScanClean
	}

	var pendingBuf [dsPairingLinearSetCap]string
	pendingIDs := pendingBuf[:0]
	var announcedBuf [dsPairingLinearSetCap]string
	announcedList := announcedBuf[:0]
	var seenToolBuf [dsPairingLinearSetCap]string
	seenToolList := seenToolBuf[:0]

	var pooled *dsPairingScratch
	defer func() {
		if pooled != nil {
			putDSPairingScratch(pooled)
		}
	}()
	ensurePool := func() *dsPairingScratch {
		if pooled == nil {
			pooled = getDSPairingScratch()
		}
		return pooled
	}

	pendingIdx := 0
	for {
		var scratchIDs []string
		if pendingIdx < len(pendingIDs) {
			// While expecting replies for the current assistant turn, any
			// subsequent message with tool_calls violates ordering anyway;
			// pass nil only to inspect its fields cleanly.
			scratchIDs = nil
		} else if pooled != nil {
			pooled.toolIDs = pooled.toolIDs[:0]
			scratchIDs = pooled.toolIDs
		} else {
			pendingIDs = pendingIDs[:0]
			scratchIDs = pendingIDs
		}

		var meta chatMsgSpanMeta
		var elemEnd int
		var nextToolIDs []string
		var elemOK bool
		meta, elemEnd, nextToolIDs, pooled, elemOK = scanDeepSeekChatMessageDirect(body, bodyStr, i, end, scratchIDs, pooled)
		if !elemOK || elemEnd > arrLimit {
			return dsScanFallbackLegacy
		}

		if dropOrphans {
			switch meta.role {
			case "assistant":
				if meta.hasToolCalls {
					for k := 0; k < meta.toolIDCount; k++ {
						id := nextToolIDs[meta.toolIDStart+k]
						if id == "" {
							continue
						}
						if pooled != nil && pooled.announcedUseMap {
							if _, exists := pooled.announcedMap[id]; !exists {
								pooled.announcedMap[id] = struct{}{}
								if n := len(pooled.announcedMap); n > pooled.announcedPeak {
									pooled.announcedPeak = n
								}
							}
						} else if !slices.Contains(announcedList, id) {
							if len(announcedList) < dsPairingLinearSetCap {
								announcedList = append(announcedList, id)
							} else {
								p := ensurePool()
								if p.announcedMap == nil {
									p.announcedMap = make(map[string]struct{}, dsPairingLinearSetCap*2)
								}
								for _, existing := range announcedList {
									p.announcedMap[existing] = struct{}{}
								}
								p.announcedMap[id] = struct{}{}
								p.announcedUseMap = true
								p.announcedPeak = len(p.announcedMap)
							}
						}
					}
				}
			case "tool":
				if meta.toolCallID == "" {
					return dsScanNeedsRewrite
				}
				var known bool
				if pooled != nil && pooled.announcedUseMap {
					_, known = pooled.announcedMap[meta.toolCallID]
				} else {
					known = slices.Contains(announcedList, meta.toolCallID)
				}
				if !known {
					return dsScanNeedsRewrite
				}
			}
		}

		if pendingIdx < len(pendingIDs) {
			if meta.role != "tool" || meta.toolCallID == "" || meta.toolCallID != pendingIDs[pendingIdx] {
				return dsScanNeedsRewrite
			}
			if pooled != nil && pooled.seenToolUseMap {
				if _, exists := pooled.seenToolMap[meta.toolCallID]; exists {
					return dsScanNeedsRewrite
				}
				pooled.seenToolMap[meta.toolCallID] = struct{}{}
				if n := len(pooled.seenToolMap); n > pooled.seenToolPeak {
					pooled.seenToolPeak = n
				}
			} else if slices.Contains(seenToolList, meta.toolCallID) {
				return dsScanNeedsRewrite
			} else if len(seenToolList) < dsPairingLinearSetCap {
				seenToolList = append(seenToolList, meta.toolCallID)
			} else {
				p := ensurePool()
				if p.seenToolMap == nil {
					p.seenToolMap = make(map[string]struct{}, dsPairingLinearSetCap*2)
				}
				for _, existing := range seenToolList {
					p.seenToolMap[existing] = struct{}{}
				}
				p.seenToolMap[meta.toolCallID] = struct{}{}
				p.seenToolUseMap = true
				p.seenToolPeak = len(p.seenToolMap)
			}
			pendingIdx++
		} else {
			if meta.role == "tool" {
				if meta.toolCallID != "" {
					return dsScanNeedsRewrite
				}
			} else if meta.hasToolCalls {
				pendingIDs = nextToolIDs
				pendingIdx = 0
				for k := 0; k < len(pendingIDs); k++ {
					if pendingIDs[k] == "" {
						return dsScanNeedsRewrite
					}
				}
			}
		}

		i = skipJSONWhitespace(body[:end], elemEnd)
		if i == arrLimit {
			break
		}
		if i >= arrLimit || body[i] != ',' {
			return dsScanFallbackLegacy
		}
		i = skipJSONWhitespace(body[:end], i+1)
		if i >= arrLimit {
			return dsScanFallbackLegacy
		}
	}

	if pendingIdx != len(pendingIDs) {
		return dsScanNeedsRewrite
	}
	return dsScanClean
}

func normalizeDeepSeekChatMessagesCore(body []byte, dropOrphans bool) []byte {
	start, end, ok := locateDeepSeekMessagesArray(body)
	if !ok {
		return body
	}
	if end-start == 2 {
		return body
	}

	bodyStr := jsonView(body)
	switch checkDeepSeekChatMessagesNoop(body, bodyStr, start, end, dropOrphans) {
	case dsScanClean:
		return body
	case dsScanFallbackLegacy:
		return normalizeDeepSeekChatMessagesGoFallback(body, start, end, dropOrphans)
	}

	// Phase 2: rewrite path. Validate full RFC 8259 JSON syntax only here so
	// corrupt payloads return untouched without penalizing clean no-op traffic.
	if !validJSON(body[start:end]) {
		return body
	}

	s := getDSPairingScratch()
	defer putDSPairingScratch(s)

	arrLimit := end - 1
	i := skipJSONWhitespace(body[:end], start+1)
	if i != arrLimit {
		for {
			meta, elemEnd, nextToolIDs, _, elemOK := scanDeepSeekChatMessageDirect(body, bodyStr, i, end, s.toolIDs, s)
			if !elemOK || elemEnd > arrLimit {
				return normalizeDeepSeekChatMessagesGoFallback(body, start, end, dropOrphans)
			}
			s.toolIDs = nextToolIDs

			dropped := false
			if dropOrphans {
				switch meta.role {
				case "assistant":
					if meta.hasToolCalls {
						for k := 0; k < meta.toolIDCount; k++ {
							id := s.toolIDs[meta.toolIDStart+k]
							if id != "" {
								s.announcedList, _ = addDSStringSetPooled(s.announcedList, &s.announcedMap, &s.announcedUseMap, &s.announcedPeak, id)
							}
						}
					}
				case "tool":
					if meta.toolCallID == "" || !inDSStringSetPooled(s.announcedList, s.announcedMap, s.announcedUseMap, meta.toolCallID) {
						dropped = true
					}
				}
			}

			if !dropped {
				idx := len(s.metas)
				s.metas = append(s.metas, meta)
				if meta.role == "tool" && meta.toolCallID != "" {
					if s.replies == nil {
						s.replies = make(map[string]int, 16)
					}
					s.replies[meta.toolCallID] = idx
				}
			}

			i = skipJSONWhitespace(body[:end], elemEnd)
			if i == arrLimit {
				break
			}
			if i >= arrLimit || body[i] != ',' {
				return normalizeDeepSeekChatMessagesGoFallback(body, start, end, dropOrphans)
			}
			i = skipJSONWhitespace(body[:end], i+1)
			if i >= arrLimit {
				return normalizeDeepSeekChatMessagesGoFallback(body, start, end, dropOrphans)
			}
		}
	}
	s.repliesPeak = len(s.replies)

	// Single-pass span-preserving rebuild: write directly into one output buffer
	// without unmarshaling or re-marshaling untouched messages.
	out := make([]byte, 0, len(body))
	out = append(out, body[:start]...)
	out = append(out, '[')
	arrContentStart := len(out)

	appendElem := func(b []byte) {
		if len(out) > arrContentStart {
			out = append(out, ',')
		}
		out = append(out, b...)
	}

	resetSeenCall := func() {
		clear(s.seenCallList)
		s.seenCallList = s.seenCallList[:0]
		if s.seenCallUseMap && s.seenCallMap != nil {
			clear(s.seenCallMap)
		}
		s.seenCallUseMap = false
	}

	for i := range s.metas {
		m := &s.metas[i]
		switch {
		case m.role == "tool":
			if m.toolCallID == "" {
				appendElem(body[m.absStart:m.absEnd])
			}
			continue
		case m.hasToolCalls:
			resetSeenCall()
			allCallsKept := true
			keptCount := 0
			for k := 0; k < m.toolIDCount; k++ {
				id := s.toolIDs[m.toolIDStart+k]
				if id == "" {
					allCallsKept = false
					continue
				}
				if _, hasReply := s.replies[id]; !hasReply {
					allCallsKept = false
					continue
				}
				var added bool
				s.seenCallList, added = addDSStringSetPooled(s.seenCallList, &s.seenCallMap, &s.seenCallUseMap, &s.seenCallPeak, id)
				if !added {
					allCallsKept = false
					continue
				}
				keptCount++
			}
			if keptCount == 0 {
				var contentRaw []byte
				if m.hasContent {
					contentRaw = body[m.contentStart:m.contentEnd]
				}
				if isBlankChatContentRaw(contentRaw) {
					continue
				}
				if len(out) > arrContentStart {
					out = append(out, ',')
				}
				out = appendObjectWithoutMember(out, body, m.absStart, m.absEnd, m.tcMemberStart, m.tcMemberEnd)
				continue
			}
			if allCallsKept {
				appendElem(body[m.absStart:m.absEnd])
				for k := 0; k < m.toolIDCount; k++ {
					id := s.toolIDs[m.toolIDStart+k]
					rep := &s.metas[s.replies[id]]
					appendElem(body[rep.absStart:rep.absEnd])
				}
				continue
			}

			// Partial tool_calls pruning: splice only the kept raw tool-call spans
			// inside this message's tool_calls array.
			if len(out) > arrContentStart {
				out = append(out, ',')
			}
			out = append(out, body[m.absStart:m.tcValStart]...)
			out = append(out, '[')
			tcContentStart := len(out)
			resetSeenCall()
			tcIdx := 0
			_ = jsonForEachElementSpan(body, m.tcValStart, m.tcValEnd, func(tcStart, tcEnd int) bool {
				id := s.toolIDs[m.toolIDStart+tcIdx]
				tcIdx++
				if id == "" {
					return true
				}
				if _, hasReply := s.replies[id]; !hasReply {
					return true
				}
				var added bool
				s.seenCallList, added = addDSStringSetPooled(s.seenCallList, &s.seenCallMap, &s.seenCallUseMap, &s.seenCallPeak, id)
				if !added {
					return true
				}
				if len(out) > tcContentStart {
					out = append(out, ',')
				}
				out = append(out, body[tcStart:tcEnd]...)
				return true
			})
			out = append(out, ']')
			out = append(out, body[m.tcValEnd:m.absEnd]...)

			resetSeenCall()
			for k := 0; k < m.toolIDCount; k++ {
				id := s.toolIDs[m.toolIDStart+k]
				if id == "" {
					continue
				}
				repIdx, hasReply := s.replies[id]
				if !hasReply {
					continue
				}
				var added bool
				s.seenCallList, added = addDSStringSetPooled(s.seenCallList, &s.seenCallMap, &s.seenCallUseMap, &s.seenCallPeak, id)
				if !added {
					continue
				}
				rep := &s.metas[repIdx]
				appendElem(body[rep.absStart:rep.absEnd])
			}
		default:
			appendElem(body[m.absStart:m.absEnd])
		}
	}
	out = append(out, ']')
	out = append(out, body[end:]...)

	if bytes.Equal(out, body) {
		return body
	}
	return out
}
