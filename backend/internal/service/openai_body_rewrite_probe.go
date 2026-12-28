package service

import (
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
)

// No-op probes for the request pre-processing passes that decode a whole body
// into map[string]any: each answers "could the full pass change this body?".
// A false answer is a proof (the caller returns the body untouched and skips the
// decode); a true answer means "run the original pass", which stays the single
// source of truth for what actually changes. See json_shallow_scan.go for the
// conservative rules (duplicate keys, escapes, malformed text all answer true).

// jsonProbeMaxDepth bounds recursion into nested arrays; deeper bodies are
// left to the decoder.
const jsonProbeMaxDepth = 32

// responsesRewriteScope names which of the decode-based rewrites of
// normalizeDeepSeekResponsesRequestBody / RewriteInboundDeepSeekCallIDs apply.
type responsesRewriteScope struct {
	// dedupe: duplicate call-id cleanup on input and messages.
	dedupe bool
	// reasoning: DeepSeek reasoning repair on input, effective when the account
	// is a DeepSeek account or the body's model is a deepseek model.
	reasoning bool
	// toolOutputMedia: apicompat.LiftResponsesToolOutputMedia on top-level input
	// items, effective when deepSeekAccount is true or the body's model is a
	// deepseek model.
	toolOutputMedia bool
	// deepSeekAccount: the account platform is already known to be DeepSeek.
	deepSeekAccount bool
}

// responsesBodyMayRewrite mirrors, on the raw text, the conditions under which
// apicompat.DedupeResponsesCallIDs, apicompat.DedupeChatToolCallIDs,
// apicompat.LiftResponsesToolOutputMedia,
// apicompat.NormalizeResponsesReasoningForDeepSeek and
// apicompat.InjectResponsesReasoningPlaceholders report a change. The
// probe_test oracle compares it with the real passes.
func responsesBodyMayRewrite(body []byte, scope responsesRewriteScope) bool {
	var input, messages, model string
	var hasInput, hasMessages, hasModel, dup bool
	if !jsonForEachMember(jsonView(body), func(key, val string) bool {
		switch key {
		case "input":
			dup, hasInput, input = dup || hasInput, true, val
		case "messages":
			dup, hasMessages, messages = dup || hasMessages, true, val
		case "model":
			dup, hasModel, model = dup || hasModel, true, val
		}
		return !dup
	}) || dup {
		return true
	}

	deepSeek := scope.deepSeekAccount
	if (scope.reasoning || scope.toolOutputMedia) && !deepSeek && hasModel {
		name, plain := jsonPlainString(model)
		if !plain {
			return true
		}
		deepSeek = strings.HasPrefix(strings.ToLower(strings.TrimSpace(name)), "deepseek")
	}
	needReasoning := deepSeek && scope.reasoning
	needToolMedia := deepSeek && scope.toolOutputMedia

	if hasInput && input[0] == '[' && (scope.dedupe || needReasoning || needToolMedia) {
		st := responsesProbe{
			dedupe:          scope.dedupe,
			deepSeek:        needReasoning,
			toolOutputMedia: needToolMedia,
		}
		if st.items(input, true, 0) {
			return true
		}
		// Inject: tool calls with no reasoning item anywhere in the input.
		if needReasoning && st.hasCall && !st.hasReasoning {
			return true
		}
	}
	if scope.dedupe && hasMessages && messages[0] == '[' && chatMessagesMayRewrite(messages) {
		return true
	}
	return false
}

// responsesBodyMayHaveDuplicateCallIDs reports whether
// apicompat.RenameDuplicateResponsesCallIDs could rewrite body. A false answer
// proves no tracked call_id repeats in either the call or output slot across
// input[], leaving body byte-for-byte unchanged with zero heap allocations on
// typical requests.
func responsesBodyMayHaveDuplicateCallIDs(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	var input string
	var hasInput, dup bool
	if !jsonForEachMember(jsonView(body), func(key, val string) bool {
		if key == "input" {
			dup, hasInput, input = dup || hasInput, true, val
		}
		return !dup
	}) || dup {
		return true
	}
	if !hasInput || input[0] != '[' {
		return false
	}
	var st duplicateCallIDProbe
	return st.items(input, 0)
}

type seenCallIDEntry struct {
	id    string
	slots uint8
}

// duplicateCallIDProbe tracks seen (call_id, slot) pairs using a stack-allocated
// open-addressing table so realistic requests with <=384 unique call IDs incur
// zero heap allocations, spilling to a map only for very large sessions.
type duplicateCallIDProbe struct {
	table [512]seenCallIDEntry
	used  int
	spill map[string]uint8
}

func (p *duplicateCallIDProbe) mark(id string, slot uint8) (duplicate bool) {
	if p.spill != nil {
		if p.spill[id]&slot != 0 {
			return true
		}
		p.spill[id] |= slot
		return false
	}
	const mask = len(p.table) - 1
	h := fnv1aString(id)
	idx := int(h) & mask
	for {
		e := &p.table[idx]
		if e.slots == 0 {
			if p.used >= 384 {
				p.spill = make(map[string]uint8, p.used*2)
				for i := range p.table {
					if p.table[i].slots != 0 {
						p.spill[p.table[i].id] = p.table[i].slots
					}
				}
				p.spill[id] = slot
				return false
			}
			e.id = id
			e.slots = slot
			p.used++
			return false
		}
		if e.id == id {
			if e.slots&slot != 0 {
				return true
			}
			e.slots |= slot
			return false
		}
		idx = (idx + 1) & mask
	}
}

func fnv1aString(s string) uint64 {
	var h uint64 = 14695981039346656037
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	return h
}

func (p *duplicateCallIDProbe) items(arr string, depth int) (mayChange bool) {
	if depth > jsonProbeMaxDepth {
		return true
	}
	ok := jsonForEachElement(arr, func(elem string) bool {
		switch elem[0] {
		case '[':
			if p.items(elem, depth+1) {
				mayChange = true
			}
		case '{':
			if p.item(elem, depth) {
				mayChange = true
			}
		}
		return !mayChange
	})
	return mayChange || !ok
}

func (p *duplicateCallIDProbe) item(obj string, depth int) bool {
	var typ, callID, id, content string
	var seenType, seenCall, seenID, seenContent, bad bool
	ok := jsonForEachMember(obj, func(key, val string) bool {
		var plain bool
		switch key {
		case "type":
			bad = bad || seenType
			seenType = true
			typ, plain = jsonPlainString(val)
			bad = bad || !plain
		case "call_id":
			bad = bad || seenCall
			seenCall = true
			callID, plain = jsonPlainString(val)
			bad = bad || !plain
		case "id":
			bad = bad || seenID
			seenID = true
			id, plain = jsonPlainString(val)
			bad = bad || !plain
		case "content":
			bad = bad || seenContent
			seenContent = true
			content = val
		}
		return !bad
	})
	if !ok || bad {
		return true
	}
	kind := strings.TrimSpace(typ)
	if kind != "" && kind != "message" && kind != "reasoning" {
		tracked := strings.TrimSpace(callID)
		if tracked == "" {
			if itemID := strings.TrimSpace(id); strings.HasPrefix(itemID, "call_") {
				tracked = itemID
			}
		}
		if tracked != "" {
			slot := uint8(1)
			if strings.Contains(kind, "output") {
				slot = 2
			}
			if p.mark(tracked, slot) {
				return true
			}
		}
	}
	if seenContent && content[0] == '[' {
		return p.items(content, depth+1)
	}
	return false
}

// responsesBodyMayHaveToolOutputMedia reports whether
// apicompat.LiftResponsesToolOutputMedia could rewrite body. A false answer
// proves the full decode+lift pass would leave body byte-for-byte unchanged,
// with zero allocations.
func responsesBodyMayHaveToolOutputMedia(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	var input string
	var hasInput, dup bool
	if !jsonForEachMember(jsonView(body), func(key, val string) bool {
		if key == "input" {
			dup, hasInput, input = dup || hasInput, true, val
		}
		return !dup
	}) || dup {
		return true
	}
	if !hasInput || input[0] != '[' {
		return false
	}
	mayChange := false
	ok := jsonForEachObject(input, func(elem string) bool {
		if responsesItemMayHaveToolOutputMedia(elem) {
			mayChange = true
			return false
		}
		return true
	})
	return mayChange || !ok
}

func responsesItemMayHaveToolOutputMedia(obj string) bool {
	var rawType, output string
	var seenType, seenOutput, dup bool
	if !jsonForEachMember(obj, func(key, val string) bool {
		switch key {
		case "type":
			dup, seenType, rawType = dup || seenType, true, val
		case "output":
			dup, seenOutput, output = dup || seenOutput, true, val
		}
		return !dup
	}) || dup {
		return true
	}
	if !seenType || !seenOutput {
		return false
	}
	typ, plain := jsonPlainString(rawType)
	if !plain {
		return true
	}
	if !isResponsesToolOutputType(strings.TrimSpace(typ)) {
		return false
	}
	return responsesToolOutputMayHaveMedia(output)
}

func isResponsesToolOutputType(typ string) bool {
	switch typ {
	case "function_call_output", "custom_tool_call_output",
		"tool_search_output", "tool_search_call_output", "mcp_tool_call_output":
		return true
	default:
		return false
	}
}

// responsesToolOutputMayHaveMedia mirrors apicompat.extractToolOutputMedia on
// raw JSON text for a tool output item's "output" field.
func responsesToolOutputMayHaveMedia(raw string) bool {
	if len(raw) == 0 {
		return true
	}
	switch raw[0] {
	case '"':
		return responsesToolOutputStringMayHaveMedia(raw)
	case '[', '{':
		return responsesToolOutputNodeMayHaveMedia(raw, 0)
	case 'n', 't', 'f', '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		return false
	default:
		return true
	}
}

// responsesToolOutputStringMayHaveMedia mirrors the string branch of
// apicompat.extractToolOutputMedia: either a raw "data:image/<type>;base64,..."
// data URL, or a JSON-encoded array/object containing a recognized image node.
func responsesToolOutputStringMayHaveMedia(raw string) bool {
	if len(raw) < 2 || raw[len(raw)-1] != '"' {
		return true
	}
	content := raw[1 : len(raw)-1]
	if len(content) == 0 {
		return false
	}
	// Raw data URLs are matched with strict HasPrefix("data:image/") and no leading space.
	if content[0] == 'd' {
		const prefix = "data:image/"
		for i := 0; i < len(prefix) && i < len(content); i++ {
			if content[i] == '\\' {
				return true
			}
			if content[i] != prefix[i] {
				return false
			}
		}
		return len(content) > len(prefix)
	}
	i := 0
	for i < len(content) && content[i] == ' ' {
		i++
	}
	if i >= len(content) {
		return false
	}
	switch content[i] {
	case '[', '{', '\\':
		// Any recognized image node in nested JSON must carry the "image_url"
		// key; \u escapes could spell "image_url" or a leading "data:image/".
		return strings.Contains(content[i:], "image_url") || strings.Contains(content[i:], `\u`)
	default:
		return false
	}
}

// responsesToolOutputNodeMayHaveMedia mirrors apicompat.rewriteToolOutputMediaValue
// on a raw JSON array or object node.
func responsesToolOutputNodeMayHaveMedia(raw string, depth int) bool {
	if depth > jsonProbeMaxDepth || len(raw) == 0 {
		return true
	}
	switch raw[0] {
	case '[':
		mayChange := false
		ok := jsonForEachElement(raw, func(elem string) bool {
			if elem[0] == '[' || elem[0] == '{' {
				if responsesToolOutputNodeMayHaveMedia(elem, depth+1) {
					mayChange = true
					return false
				}
			}
			return true
		})
		return mayChange || !ok
	case '{':
		var rawType, rawImageURL, rawContent string
		var seenType, seenImageURL, seenContent, dup bool
		if !jsonForEachMember(raw, func(key, val string) bool {
			switch key {
			case "type":
				dup, seenType, rawType = dup || seenType, true, val
			case "image_url":
				dup, seenImageURL, rawImageURL = dup || seenImageURL, true, val
			case "content":
				dup, seenContent, rawContent = dup || seenContent, true, val
			}
			return !dup
		}) || dup {
			return true
		}
		if seenType && seenImageURL {
			typ, plain := jsonPlainString(rawType)
			if !plain {
				return true
			}
			if typ == "input_image" || typ == "image_url" {
				if responsesImageURLValueMayBeNonEmpty(rawImageURL) {
					return true
				}
			}
		}
		if seenContent && (rawContent[0] == '[' || rawContent[0] == '{') {
			return responsesToolOutputNodeMayHaveMedia(rawContent, depth+1)
		}
		return false
	default:
		return false
	}
}

// responsesImageURLValueMayBeNonEmpty mirrors the image_url switch in
// apicompat.recognizedToolOutputImageURL.
func responsesImageURLValueMayBeNonEmpty(raw string) bool {
	if len(raw) == 0 {
		return true
	}
	switch raw[0] {
	case '"':
		url, plain := jsonPlainString(raw)
		return !plain || strings.TrimSpace(url) != ""
	case '{':
		var rawURL string
		var seenURL, dup bool
		if !jsonForEachMember(raw, func(key, val string) bool {
			if key == "url" {
				dup, seenURL, rawURL = dup || seenURL, true, val
			}
			return !dup
		}) || dup {
			return true
		}
		if !seenURL {
			return false
		}
		url, plain := jsonPlainString(rawURL)
		return !plain || strings.TrimSpace(url) != ""
	default:
		return false
	}
}

type responsesProbe struct {
	dedupe, deepSeek, toolOutputMedia bool
	// seen maps a call id to the slots ("call" = 1, "output" = 2) already used.
	seen                  map[string]uint8
	hasCall, hasReasoning bool
}

// items walks an input array. top marks the request's own input array (the
// DeepSeek reasoning rules only look at it); nested arrays are only relevant to
// the call-id dedupe.
func (st *responsesProbe) items(arr string, top bool, depth int) (mayChange bool) {
	if depth > jsonProbeMaxDepth {
		return true
	}
	ok := jsonForEachElement(arr, func(elem string) bool {
		switch elem[0] {
		case '[':
			if st.dedupe && st.items(elem, false, depth+1) {
				mayChange = true
			}
		case '{':
			if st.item(elem, top, depth) {
				mayChange = true
			}
		}
		return !mayChange
	})
	return mayChange || !ok
}

func (st *responsesProbe) item(obj string, top bool, depth int) bool {
	var typ, callID, id, content, output string
	var seenType, seenCall, seenID, seenContent, seenEncrypted, seenOutput, bad bool
	ok := jsonForEachMember(obj, func(key, val string) bool {
		var plain bool
		switch key {
		case "type":
			bad = bad || seenType
			seenType = true
			typ, plain = jsonPlainString(val)
			bad = bad || !plain
		case "call_id":
			bad = bad || seenCall
			seenCall = true
			callID, plain = jsonPlainString(val)
			bad = bad || !plain
		case "id":
			bad = bad || seenID
			seenID = true
			id, plain = jsonPlainString(val)
			bad = bad || !plain
		case "content":
			bad = bad || seenContent
			seenContent = true
			content = val
		case "encrypted_content":
			seenEncrypted = true
		case "output":
			if st.toolOutputMedia && top {
				bad = bad || seenOutput
				seenOutput = true
				output = val
			}
		}
		return !bad
	})
	if !ok || bad {
		return true
	}

	if st.dedupe {
		// apicompat.responsesCallIDSlot
		kind := strings.TrimSpace(typ)
		if kind != "" && kind != "message" && kind != "reasoning" {
			call := strings.TrimSpace(callID)
			itemID := strings.TrimSpace(id)
			tracked := call
			if tracked == "" && strings.HasPrefix(itemID, "call_") {
				tracked = itemID
			}
			if tracked != "" {
				// separateCollidingCallItemID rewrites such an item even when
				// its call id is unique.
				if call == "" || itemID == call {
					return true
				}
				slot := uint8(1)
				if strings.Contains(kind, "output") {
					slot = 2
				}
				if st.seen == nil {
					st.seen = make(map[string]uint8, 16)
				}
				if st.seen[tracked]&slot != 0 {
					return true
				}
				st.seen[tracked] |= slot
			}
		}
	}
	if st.deepSeek && top {
		switch typ {
		case "function_call", "custom_tool_call", "local_shell_call":
			st.hasCall = true
		case "reasoning":
			st.hasReasoning = true
			// NormalizeResponsesReasoningForDeepSeek: drops encrypted_content
			// and fills in a missing id.
			if seenEncrypted || strings.TrimSpace(id) == "" {
				return true
			}
		}
	}
	if st.toolOutputMedia && top && seenOutput && isResponsesToolOutputType(strings.TrimSpace(typ)) {
		if responsesToolOutputMayHaveMedia(output) {
			return true
		}
	}
	if st.dedupe && seenContent && content[0] == '[' {
		return st.items(content, false, depth+1)
	}
	return false
}

// chatMessagesMayRewrite mirrors apicompat.DedupeChatToolCallIDs, which changes
// the history exactly when a tool call id repeats among assistant tool_calls or
// among tool messages.
func chatMessagesMayRewrite(arr string) bool {
	var calls, outputs map[string]struct{}
	mayChange := false
	ok := jsonForEachObject(arr, func(msg string) bool {
		var toolCalls, toolCallID string
		var seenCalls, seenID bool
		if !jsonForEachMember(msg, func(key, val string) bool {
			switch key {
			case "tool_calls":
				mayChange = mayChange || seenCalls
				seenCalls, toolCalls = true, val
			case "tool_call_id":
				mayChange = mayChange || seenID
				seenID, toolCallID = true, val
			}
			return !mayChange
		}) || mayChange {
			mayChange = true
			return false
		}
		if seenCalls && toolCalls[0] == '[' {
			if !jsonForEachElement(toolCalls, func(call string) bool {
				if call[0] != '{' {
					return true
				}
				var id string
				seen := false
				if !jsonForEachMember(call, func(key, val string) bool {
					if key != "id" {
						return true
					}
					var plain bool
					id, plain = jsonPlainString(val)
					mayChange = mayChange || seen || !plain
					seen = true
					return !mayChange
				}) || mayChange {
					mayChange = true
					return false
				}
				if id = strings.TrimSpace(id); id == "" {
					return true
				}
				if calls == nil {
					calls = make(map[string]struct{}, 8)
				}
				if _, dup := calls[id]; dup {
					mayChange = true
					return false
				}
				calls[id] = struct{}{}
				return true
			}) || mayChange {
				mayChange = true
				return false
			}
		}
		if seenID {
			id, plain := jsonPlainString(toolCallID)
			if !plain {
				mayChange = true
				return false
			}
			if id = strings.TrimSpace(id); id != "" {
				if outputs == nil {
					outputs = make(map[string]struct{}, 8)
				}
				if _, dup := outputs[id]; dup {
					mayChange = true
					return false
				}
				outputs[id] = struct{}{}
			}
		}
		return true
	})
	return mayChange || !ok
}

// jsonForEachObject is jsonForEachElement restricted to object elements:
// elements that are not objects are skipped, the way the dedupe passes skip
// entries that are not map[string]any.
func jsonForEachObject(arr string, fn func(obj string) bool) bool {
	return jsonForEachElement(arr, func(elem string) bool {
		if elem[0] != '{' {
			return true
		}
		return fn(elem)
	})
}

// strictChatRolesMayChange reports whether normalizeStrictChatDeveloperRoles has
// to run its decoder: when a message is a developer message, and also for every
// body shape the decoder rejects, so the caller still sees the same error. A
// false answer means the decoder would return the body as is.
func strictChatRolesMayChange(body []byte) bool {
	if !validJSON(body) {
		return true
	}
	var messages string
	var hasMessages, dup bool
	if !jsonForEachMember(jsonView(body), func(key, val string) bool {
		if key == "messages" {
			dup, hasMessages, messages = dup || hasMessages, true, val
		}
		return !dup
	}) || dup {
		return true
	}
	if !hasMessages || messages == "null" {
		return false
	}
	if messages[0] != '[' {
		return true
	}
	mayChange := false
	ok := jsonForEachElement(messages, func(msg string) bool {
		var role string
		seen := false
		if msg[0] != '{' || !jsonForEachMember(msg, func(key, val string) bool {
			if key == "role" {
				mayChange = mayChange || seen
				seen, role = true, val
			}
			return !mayChange
		}) || !seen || mayChange {
			mayChange = true
			return false
		}
		switch role[0] {
		case '"':
			// An escaped role could spell "developer".
			mayChange = strings.IndexByte(role, '\\') >= 0 || role == `"developer"`
		case 'n':
			// null leaves the role empty.
			mayChange = role != "null"
		default:
			mayChange = true
		}
		return !mayChange
	})
	return mayChange || !ok
}

// thinkingFilterMayChange reports whether filterThinkingBlocksInternal could
// drop a block: a thinking block that is not an assistant block with a real
// signature, a redacted_thinking block that is not an assistant block with
// non-empty data, or an untyped block with a "thinking" key.
func thinkingFilterMayChange(body []byte) bool {
	var messages string
	var hasMessages, dup bool
	if !jsonForEachMember(jsonView(body), func(key, val string) bool {
		if key == "messages" {
			dup, hasMessages, messages = dup || hasMessages, true, val
		}
		return !dup
	}) || dup {
		return true
	}
	if !hasMessages || messages[0] != '[' {
		return false
	}
	mayChange := false
	ok := jsonForEachObject(messages, func(msg string) bool {
		var role, content string
		var seenRole, seenContent, plainRole bool
		if !jsonForEachMember(msg, func(key, val string) bool {
			switch key {
			case "role":
				mayChange = mayChange || seenRole
				seenRole = true
				role, plainRole = jsonPlainString(val)
				mayChange = mayChange || !plainRole
			case "content":
				mayChange = mayChange || seenContent
				seenContent, content = true, val
			}
			return !mayChange
		}) || mayChange {
			mayChange = true
			return false
		}
		if !seenContent || content[0] != '[' {
			return true
		}
		assistant := role == "assistant"
		if !jsonForEachObject(content, func(block string) bool {
			var typ, signature, data string
			var seenType, seenSig, seenData, seenThinking, plainType bool
			if !jsonForEachMember(block, func(key, val string) bool {
				switch key {
				case "type":
					mayChange = mayChange || seenType
					seenType = true
					typ, plainType = jsonPlainString(val)
					mayChange = mayChange || !plainType
				case "signature":
					mayChange = mayChange || seenSig
					seenSig = true
					signature = val
				case "data":
					mayChange = mayChange || seenData
					seenData = true
					data = val
				case "thinking":
					mayChange = mayChange || seenThinking
					seenThinking = true
				}
				return !mayChange
			}) || mayChange {
				mayChange = true
				return false
			}
			switch typ {
			case "thinking":
				mayChange = !assistant || !jsonSignatureKept(signature)
			case "redacted_thinking":
				mayChange = !assistant || !jsonRedactedDataKept(data)
			case "":
				mayChange = seenThinking
			}
			return !mayChange
		}) {
			mayChange = true
		}
		return !mayChange
	})
	return mayChange || !ok
}

// jsonSignatureKept reports whether a raw "signature" value is a non-empty
// string other than the dummy placeholder, i.e. a signature the filter keeps.
// Anything it cannot decide on the raw text (escapes) counts as not kept.
func jsonSignatureKept(raw string) bool {
	if len(raw) < 3 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return false // absent, non-string or empty
	}
	content := raw[1 : len(raw)-1]
	if strings.IndexByte(content, '\\') >= 0 {
		return false
	}
	return content != antigravity.DummyThoughtSignature
}

// jsonRedactedDataKept reports whether a raw "data" value on a redacted_thinking
// block is a non-empty unescaped JSON string that the filter keeps. Escaped
// strings conservatively fall back to the full decoder (which still preserves
// them byte-for-byte when unescaped data is non-empty).
func jsonRedactedDataKept(raw string) bool {
	if len(raw) < 3 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return false // absent, non-string or empty
	}
	return strings.IndexByte(raw[1:len(raw)-1], '\\') < 0
}

// geminiEmptyPartsMayChange reports whether filterEmptyPartsFromGeminiRequest has
// to run its decoder: a contents entry with an empty parts array, and every body
// the decoder rejects (so the caller still sees its error). A false answer means
// the decoder would hand the body back unchanged.
func geminiEmptyPartsMayChange(body []byte) bool {
	if !validJSON(body) {
		return true
	}
	var contents string
	var hasContents, dup bool
	if !jsonForEachMember(jsonView(body), func(key, val string) bool {
		if key == "contents" {
			dup, hasContents, contents = dup || hasContents, true, val
		}
		return !dup
	}) || dup {
		return true
	}
	if !hasContents || contents[0] != '[' {
		return false
	}
	mayChange := false
	ok := jsonForEachObject(contents, func(content string) bool {
		var parts string
		seen := false
		if !jsonForEachMember(content, func(key, val string) bool {
			if key == "parts" {
				mayChange = mayChange || seen
				seen, parts = true, val
			}
			return !mayChange
		}) || mayChange {
			mayChange = true
			return false
		}
		if seen && parts[0] == '[' {
			empty := true
			if !jsonForEachElement(parts, func(string) bool {
				empty = false
				return false
			}) {
				mayChange = true
			}
			mayChange = mayChange || empty
		}
		return !mayChange
	})
	return mayChange || !ok
}
