package apicompat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
	"unsafe"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var (
	autoCacheControlKeyBytes = []byte("cache_control")
	autoCacheUnicodeEscBytes = []byte(`\u`)
)

// ApplyAutomaticCacheControl implements Anthropic's automatic prompt caching at
// the gateway boundary.
//
// Recent Anthropic clients may put `cache_control` on the request body itself
// (`{"cache_control":{"type":"ephemeral"}}`) and rely on the API placing the
// breakpoint on the last cacheable block. Anthropic-compatible relays that only
// understand block-level markers silently ignore that field, so the request is
// billed without any cache hit.
//
// This helper converts the top-level intent into an explicit block-level
// breakpoint, but only when the request carries no block-level marker at all:
// explicit client markers always win. It never removes the top-level field, so
// native Anthropic upstreams keep their automatic behavior.
func ApplyAutomaticCacheControl(body []byte) []byte {
	if len(body) == 0 {
		return body
	}
	// Fast skip when body contains neither literal "cache_control" nor any \u
	// unicode escape that could spell the key in escaped form.
	if !bytes.Contains(body, autoCacheControlKeyBytes) && !bytes.Contains(body, autoCacheUnicodeEscBytes) {
		return body
	}
	if out, handled := applyAutomaticCacheControlFast(body); handled {
		return out
	}
	return applyAutomaticCacheControlFallback(body)
}

func applyAutomaticCacheControlFallback(body []byte) []byte {
	top := gjson.GetBytes(body, "cache_control")
	if !top.Exists() || !top.IsObject() || top.Get("type").String() != "ephemeral" {
		return body
	}
	if hasBlockCacheControl(body) {
		return body
	}
	marker := automaticCacheMarker(top.Get("ttl").String())
	if next, ok := injectLastMessageBlock(body, marker); ok {
		return next
	}
	if next, ok := injectSystemBlock(body, marker); ok {
		return next
	}
	if next, ok := injectLastTool(body, marker); ok {
		return next
	}
	return body
}

type byteSpan struct {
	start int
	end   int
}

// applyAutomaticCacheControlFast walks the top-level JSON object once and
// injects the breakpoint via a single byte-offset splice, avoiding multi-pass
// gjson scans, O(N²) reverse message lookups, and sjson full-body copies.
// On any escaped key, duplicate key, or non-standard syntax it returns
// (nil, false) so the caller falls back to the gjson/sjson implementation.
func applyAutomaticCacheControlFast(body []byte) ([]byte, bool) {
	rootStart := autoCacheSkipSpace(body, 0, len(body))
	rootEnd := autoCacheTrimSpaceEnd(body, rootStart, len(body))
	if rootEnd-rootStart < 2 || body[rootStart] != '{' || body[rootEnd-1] != '}' {
		return nil, false
	}

	var topCC, system, tools, messages byteSpan
	var haveTopCC, haveSystem, haveTools, haveMessages bool
	duplicateKey := false

	walkOK := autoCacheForEachMember(body, rootStart, rootEnd, func(key string, vs, ve int) bool {
		switch key {
		case "cache_control":
			if haveTopCC {
				duplicateKey = true
				return false
			}
			haveTopCC = true
			topCC = byteSpan{vs, ve}
		case "system":
			if haveSystem {
				duplicateKey = true
				return false
			}
			haveSystem = true
			system = byteSpan{vs, ve}
		case "tools":
			if haveTools {
				duplicateKey = true
				return false
			}
			haveTools = true
			tools = byteSpan{vs, ve}
		case "messages":
			if haveMessages {
				duplicateKey = true
				return false
			}
			haveMessages = true
			messages = byteSpan{vs, ve}
		}
		return true
	})
	if !walkOK || duplicateKey {
		return nil, false
	}
	if !haveTopCC {
		return body, true
	}

	isEphemeral, ttl, ccOK := parseTopLevelCacheControlFast(body, topCC.start, topCC.end)
	if !ccOK {
		return nil, false
	}
	if !isEphemeral {
		return body, true
	}

	// Check existing block-level cache_control markers and collect spans for
	// splice target selection without re-scanning the entire body.
	var sysSpans []byteSpan
	if haveSystem && body[system.start] == '[' {
		hasCC, ok := scanArrayForCacheControlAndSpans(body, system.start, system.end, &sysSpans)
		if !ok {
			return nil, false
		}
		if hasCC {
			return body, true
		}
	}

	var toolSpans []byteSpan
	if haveTools && body[tools.start] == '[' {
		hasCC, ok := scanArrayForCacheControlAndSpans(body, tools.start, tools.end, &toolSpans)
		if !ok {
			return nil, false
		}
		if hasCC {
			return body, true
		}
	}

	var msgSpans []byteSpan
	if haveMessages && body[messages.start] == '[' {
		hasCC, ok := scanMessagesForCacheControlAndSpans(body, messages.start, messages.end, &msgSpans)
		if !ok {
			return nil, false
		}
		if hasCC {
			return body, true
		}
	}

	marker := automaticCacheMarker(ttl)

	// Priority 1: last cacheable block in messages.
	if len(msgSpans) > 0 {
		out, injected, ok := spliceLastMessageBlock(body, msgSpans, marker)
		if !ok {
			return nil, false
		}
		if injected {
			return out, true
		}
	}

	// Priority 2: system string or last cacheable block in system array.
	if haveSystem {
		out, injected, ok := spliceSystemBlock(body, system, sysSpans, marker)
		if !ok {
			return nil, false
		}
		if injected {
			return out, true
		}
	}

	// Priority 3: last tool in tools array.
	if len(toolSpans) > 0 {
		lastTool := toolSpans[len(toolSpans)-1]
		out, ok := spliceObjectCacheControl(body, lastTool.start, lastTool.end, marker)
		if !ok {
			return nil, false
		}
		return out, true
	}

	return body, true
}

func parseTopLevelCacheControlFast(body []byte, start, end int) (ephemeral bool, ttl string, ok bool) {
	if end-start < 2 || body[start] != '{' || body[end-1] != '}' {
		return false, "", true
	}
	var typeSpan, ttlSpan byteSpan
	var haveType, haveTTL bool
	walkOK := autoCacheForEachMember(body, start, end, func(key string, vs, ve int) bool {
		switch key {
		case "type":
			if !haveType {
				haveType = true
				typeSpan = byteSpan{vs, ve}
			}
		case "ttl":
			if !haveTTL {
				haveTTL = true
				ttlSpan = byteSpan{vs, ve}
			}
		}
		return true
	})
	if !walkOK {
		return false, "", false
	}
	if !haveType {
		return false, "", true
	}
	typeStr, plain := autoCachePlainString(body[typeSpan.start:typeSpan.end])
	if !plain {
		return false, "", false
	}
	if typeStr != "ephemeral" {
		return false, "", true
	}
	if haveTTL {
		if body[ttlSpan.start] == '"' {
			ttlStr, ttlPlain := autoCachePlainString(body[ttlSpan.start:ttlSpan.end])
			if !ttlPlain {
				return false, "", false
			}
			ttl = ttlStr
		} else {
			// Non-string ttl (rare) — defer to gjson.Result.String() parity.
			return false, "", false
		}
	}
	return true, ttl, true
}

func scanArrayForCacheControlAndSpans(body []byte, arrStart, arrEnd int, spans *[]byteSpan) (hasCC bool, ok bool) {
	mayContainCC := bytes.Contains(body[arrStart:arrEnd], autoCacheControlKeyBytes) ||
		bytes.Contains(body[arrStart:arrEnd], autoCacheUnicodeEscBytes)

	failed := false
	walkOK := autoCacheForEachElement(body, arrStart, arrEnd, func(es, ee int) bool {
		*spans = append(*spans, byteSpan{es, ee})
		if !mayContainCC || body[es] != '{' {
			return true
		}
		elemSlice := body[es:ee]
		if !bytes.Contains(elemSlice, autoCacheControlKeyBytes) && !bytes.Contains(elemSlice, autoCacheUnicodeEscBytes) {
			return true
		}
		found := false
		mOK := autoCacheForEachMember(body, es, ee, func(key string, _, _ int) bool {
			if key == "cache_control" {
				found = true
				return false
			}
			return true
		})
		if !mOK {
			failed = true
			return false
		}
		if found {
			hasCC = true
			return false
		}
		return true
	})
	if !walkOK || failed {
		return false, false
	}
	return hasCC, true
}

func scanMessagesForCacheControlAndSpans(body []byte, arrStart, arrEnd int, msgSpans *[]byteSpan) (hasCC bool, ok bool) {
	mayContainCC := bytes.Contains(body[arrStart:arrEnd], autoCacheControlKeyBytes) ||
		bytes.Contains(body[arrStart:arrEnd], autoCacheUnicodeEscBytes)

	failed := false
	walkOK := autoCacheForEachElement(body, arrStart, arrEnd, func(es, ee int) bool {
		*msgSpans = append(*msgSpans, byteSpan{es, ee})
		if !mayContainCC || body[es] != '{' {
			return true
		}
		msgSlice := body[es:ee]
		if !bytes.Contains(msgSlice, autoCacheControlKeyBytes) && !bytes.Contains(msgSlice, autoCacheUnicodeEscBytes) {
			return true
		}
		var contentSpan byteSpan
		haveContent := false
		mOK := autoCacheForEachMember(body, es, ee, func(key string, vs, ve int) bool {
			if key == "content" && !haveContent {
				haveContent = true
				contentSpan = byteSpan{vs, ve}
				return false
			}
			return true
		})
		if !mOK {
			failed = true
			return false
		}
		if !haveContent || body[contentSpan.start] != '[' {
			return true
		}
		cSlice := body[contentSpan.start:contentSpan.end]
		if !bytes.Contains(cSlice, autoCacheControlKeyBytes) && !bytes.Contains(cSlice, autoCacheUnicodeEscBytes) {
			return true
		}
		blockWalkOK := autoCacheForEachElement(body, contentSpan.start, contentSpan.end, func(bs, be int) bool {
			if body[bs] != '{' {
				return true
			}
			bSlice := body[bs:be]
			if !bytes.Contains(bSlice, autoCacheControlKeyBytes) && !bytes.Contains(bSlice, autoCacheUnicodeEscBytes) {
				return true
			}
			bOK := autoCacheForEachMember(body, bs, be, func(key string, _, _ int) bool {
				if key == "cache_control" {
					hasCC = true
					return false
				}
				return true
			})
			if !bOK {
				failed = true
				return false
			}
			return !hasCC
		})
		if !blockWalkOK {
			failed = true
			return false
		}
		return !hasCC
	})
	if !walkOK || failed {
		return false, false
	}
	return hasCC, true
}

func spliceLastMessageBlock(body []byte, msgSpans []byteSpan, marker string) (out []byte, injected bool, ok bool) {
	for i := len(msgSpans) - 1; i >= 0; i-- {
		ms := msgSpans[i]
		if body[ms.start] != '{' {
			continue
		}
		var contentSpan byteSpan
		haveContent := false
		mOK := autoCacheForEachMember(body, ms.start, ms.end, func(key string, vs, ve int) bool {
			if key == "content" && !haveContent {
				haveContent = true
				contentSpan = byteSpan{vs, ve}
				return false
			}
			return true
		})
		if !mOK {
			return nil, false, false
		}
		if !haveContent {
			continue
		}
		if body[contentSpan.start] == '"' {
			spliced, spliceOK := spliceStringToTextBlock(body, contentSpan.start, contentSpan.end, marker)
			if !spliceOK {
				return nil, false, false
			}
			return spliced, true, true
		}
		if body[contentSpan.start] != '[' {
			continue
		}
		var blocks []byteSpan
		walkOK := autoCacheForEachElement(body, contentSpan.start, contentSpan.end, func(bs, be int) bool {
			blocks = append(blocks, byteSpan{bs, be})
			return true
		})
		if !walkOK {
			return nil, false, false
		}
		for j := len(blocks) - 1; j >= 0; j-- {
			bs := blocks[j]
			if body[bs.start] != '{' {
				return nil, false, false
			}
			cacheable, checkOK := objectBlockIsCacheable(body, bs.start, bs.end)
			if !checkOK {
				return nil, false, false
			}
			if !cacheable {
				continue
			}
			spliced, spliceOK := spliceObjectCacheControl(body, bs.start, bs.end, marker)
			if !spliceOK {
				return nil, false, false
			}
			return spliced, true, true
		}
	}
	return body, false, true
}

func spliceSystemBlock(body []byte, system byteSpan, sysSpans []byteSpan, marker string) (out []byte, injected bool, ok bool) {
	if body[system.start] == '"' {
		spliced, spliceOK := spliceStringToTextBlock(body, system.start, system.end, marker)
		if !spliceOK {
			return nil, false, false
		}
		return spliced, true, true
	}
	if body[system.start] != '[' {
		return body, false, true
	}
	for i := len(sysSpans) - 1; i >= 0; i-- {
		bs := sysSpans[i]
		if body[bs.start] != '{' {
			return nil, false, false
		}
		cacheable, checkOK := objectBlockIsCacheable(body, bs.start, bs.end)
		if !checkOK {
			return nil, false, false
		}
		if !cacheable {
			continue
		}
		spliced, spliceOK := spliceObjectCacheControl(body, bs.start, bs.end, marker)
		if !spliceOK {
			return nil, false, false
		}
		return spliced, true, true
	}
	return body, false, true
}

func objectBlockIsCacheable(body []byte, start, end int) (cacheable bool, ok bool) {
	var typeSpan byteSpan
	haveType := false
	walkOK := autoCacheForEachMember(body, start, end, func(key string, vs, ve int) bool {
		if key == "type" && !haveType {
			haveType = true
			typeSpan = byteSpan{vs, ve}
			return false
		}
		return true
	})
	if !walkOK {
		return false, false
	}
	if !haveType {
		return true, true
	}
	if body[typeSpan.start] != '"' {
		return true, true
	}
	typeStr, plain := autoCachePlainString(body[typeSpan.start:typeSpan.end])
	if !plain {
		return false, false
	}
	return cacheableBlockType(typeStr), true
}

func spliceStringToTextBlock(body []byte, strStart, strEnd int, marker string) ([]byte, bool) {
	rawStr := body[strStart:strEnd]
	if !json.Valid(rawStr) {
		return nil, false
	}
	const prefix = `[{"type":"text","text":`
	const mid = `,"cache_control":`
	const suffix = `}]`
	out := make([]byte, 0, len(body)-(strEnd-strStart)+len(prefix)+len(rawStr)+len(mid)+len(marker)+len(suffix))
	out = append(out, body[:strStart]...)
	out = append(out, prefix...)
	out = append(out, rawStr...)
	out = append(out, mid...)
	out = append(out, marker...)
	out = append(out, suffix...)
	out = append(out, body[strEnd:]...)
	return out, true
}

func spliceObjectCacheControl(body []byte, objStart, objEnd int, marker string) ([]byte, bool) {
	if objEnd-objStart < 2 || body[objStart] != '{' || body[objEnd-1] != '}' {
		return nil, false
	}
	inner := autoCacheSkipSpace(body, objStart+1, objEnd-1)
	nonEmpty := inner < objEnd-1
	insertPos := objEnd - 1
	fieldPrefix := `"cache_control":`
	if nonEmpty {
		fieldPrefix = `,"cache_control":`
	}
	out := make([]byte, 0, len(body)+len(fieldPrefix)+len(marker))
	out = append(out, body[:insertPos]...)
	out = append(out, fieldPrefix...)
	out = append(out, marker...)
	out = append(out, body[insertPos:]...)
	return out, true
}

// --- Zero-alloc JSON span walking helpers local to apicompat ---

func autoCacheView(b []byte) string {
	return unsafe.String(unsafe.SliceData(b), len(b))
}

func autoCacheSkipSpace(b []byte, i, limit int) int {
	for i < limit {
		switch b[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

func autoCacheTrimSpaceEnd(b []byte, start, end int) int {
	for end > start {
		switch b[end-1] {
		case ' ', '\t', '\n', '\r':
			end--
		default:
			return end
		}
	}
	return end
}

func autoCacheSkipString(s string, i int) (end int, esc bool, ok bool) {
	start := i + 1
	j := start
	for {
		k := strings.IndexByte(s[j:], '"')
		if k < 0 {
			return len(s), esc, false
		}
		q := j + k
		backslashes := 0
		for p := q - 1; p >= start && s[p] == '\\'; p-- {
			backslashes++
		}
		if backslashes&1 == 0 {
			if !esc {
				esc = strings.IndexByte(s[start:q], '\\') >= 0
			}
			return q + 1, esc, true
		}
		esc = true
		j = q + 1
	}
}

func autoCacheSkipStringNoEsc(s string, i int) (end int, ok bool) {
	start := i + 1
	j := start
	for {
		k := strings.IndexByte(s[j:], '"')
		if k < 0 {
			return len(s), false
		}
		q := j + k
		backslashes := 0
		for p := q - 1; p >= start && s[p] == '\\'; p-- {
			backslashes++
		}
		if backslashes&1 == 0 {
			return q + 1, true
		}
		j = q + 1
	}
}

func autoCacheSkipValue(b []byte, i, limit int) (int, bool) {
	if i >= limit {
		return i, false
	}
	s := autoCacheView(b[:limit])
	switch b[i] {
	case '"':
		return autoCacheSkipStringNoEsc(s, i)
	case '{', '[':
		depth := 0
		for i < limit {
			switch b[i] {
			case '"':
				var ok bool
				i, ok = autoCacheSkipStringNoEsc(s, i)
				if !ok {
					return limit, false
				}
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
		return limit, false
	default:
		j := i
		for j < limit {
			switch b[j] {
			case ',', '}', ']', ' ', '\t', '\n', '\r':
				return j, j > i
			}
			j++
		}
		return j, j > i
	}
}

func autoCacheForEachMember(b []byte, objStart, objEnd int, fn func(key string, vs, ve int) bool) bool {
	if objStart < 0 || objEnd > len(b) || objEnd-objStart < 2 || b[objStart] != '{' || b[objEnd-1] != '}' {
		return false
	}
	i := autoCacheSkipSpace(b, objStart+1, objEnd)
	if i == objEnd-1 {
		return true
	}
	s := autoCacheView(b[:objEnd])
	for {
		if i >= objEnd-1 || b[i] != '"' {
			return false
		}
		keyEnd, esc, ok := autoCacheSkipString(s, i)
		if !ok || esc || keyEnd >= objEnd {
			return false
		}
		key := s[i+1 : keyEnd-1]
		i = autoCacheSkipSpace(b, keyEnd, objEnd)
		if i >= objEnd-1 || b[i] != ':' {
			return false
		}
		i = autoCacheSkipSpace(b, i+1, objEnd)
		if i >= objEnd-1 {
			return false
		}
		valStart := i
		valEnd, ok := autoCacheSkipValue(b, valStart, objEnd)
		if !ok || valEnd >= objEnd {
			return false
		}
		if !fn(key, valStart, valEnd) {
			return true
		}
		i = autoCacheSkipSpace(b, valEnd, objEnd)
		if i == objEnd-1 {
			return true
		}
		if i >= objEnd-1 || b[i] != ',' {
			return false
		}
		i = autoCacheSkipSpace(b, i+1, objEnd)
	}
}

func autoCacheForEachElement(b []byte, arrStart, arrEnd int, fn func(es, ee int) bool) bool {
	if arrStart < 0 || arrEnd > len(b) || arrEnd-arrStart < 2 || b[arrStart] != '[' || b[arrEnd-1] != ']' {
		return false
	}
	i := autoCacheSkipSpace(b, arrStart+1, arrEnd)
	if i == arrEnd-1 {
		return true
	}
	for {
		elemStart := i
		elemEnd, ok := autoCacheSkipValue(b, elemStart, arrEnd)
		if !ok || elemEnd >= arrEnd {
			return false
		}
		if !fn(elemStart, elemEnd) {
			return true
		}
		i = autoCacheSkipSpace(b, elemEnd, arrEnd)
		if i == arrEnd-1 {
			return true
		}
		if i >= arrEnd-1 || b[i] != ',' {
			return false
		}
		i = autoCacheSkipSpace(b, i+1, arrEnd)
		if i >= arrEnd-1 {
			return false
		}
	}
}

func autoCachePlainString(raw []byte) (string, bool) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return "", false
	}
	inner := raw[1 : len(raw)-1]
	for i := 0; i < len(inner); i++ {
		if inner[i] == '\\' || inner[i] >= utf8.RuneSelf {
			return "", false
		}
	}
	return autoCacheView(inner), true
}

func automaticCacheMarker(ttl string) string {
	if ttl == "" {
		return `{"type":"ephemeral"}`
	}
	return fmt.Sprintf(`{"type":"ephemeral","ttl":%s}`, mustJSONString(ttl))
}

func mustJSONString(s string) string {
	encoded, _ := json.Marshal(s)
	return string(encoded)
}

// hasBlockCacheControl reports whether any cacheable block already carries an
// explicit marker (system, tools or message content).
func hasBlockCacheControl(body []byte) bool {
	system := gjson.GetBytes(body, "system")
	if system.IsArray() {
		found := false
		system.ForEach(func(_, block gjson.Result) bool {
			if block.Get("cache_control").Exists() {
				found = true
				return false
			}
			return true
		})
		if found {
			return true
		}
	}
	tools := gjson.GetBytes(body, "tools")
	if tools.IsArray() {
		found := false
		tools.ForEach(func(_, tool gjson.Result) bool {
			if tool.Get("cache_control").Exists() {
				found = true
				return false
			}
			return true
		})
		if found {
			return true
		}
	}
	messages := gjson.GetBytes(body, "messages")
	if !messages.IsArray() {
		return false
	}
	found := false
	messages.ForEach(func(_, msg gjson.Result) bool {
		content := msg.Get("content")
		if !content.IsArray() {
			return true
		}
		content.ForEach(func(_, block gjson.Result) bool {
			if block.Get("cache_control").Exists() {
				found = true
				return false
			}
			return true
		})
		return !found
	})
	return found
}

func cacheableBlockType(t string) bool {
	switch t {
	case "thinking", "redacted_thinking":
		return false
	default:
		return true
	}
}

// injectLastMessageBlock marks the last cacheable content block of the final
// message, which matches Anthropic automatic caching for conversational turns.
func injectLastMessageBlock(body []byte, marker string) ([]byte, bool) {
	messages := gjson.GetBytes(body, "messages")
	if !messages.IsArray() {
		return body, false
	}
	idx := -1
	messages.ForEach(func(_, _ gjson.Result) bool {
		idx++
		return true
	})
	for ; idx >= 0; idx-- {
		msg := messages.Get(fmt.Sprintf("%d", idx))
		content := msg.Get("content")
		if content.Type == gjson.String {
			raw := fmt.Sprintf(`[{"type":"text","text":%s,"cache_control":%s}]`, mustJSONString(content.String()), marker)
			if next, err := sjson.SetRawBytes(body, fmt.Sprintf("messages.%d.content", idx), []byte(raw)); err == nil {
				return next, true
			}
			return body, false
		}
		if !content.IsArray() {
			continue
		}
		blocks := content.Array()
		for i := len(blocks) - 1; i >= 0; i-- {
			if !cacheableBlockType(blocks[i].Get("type").String()) {
				continue
			}
			path := fmt.Sprintf("messages.%d.content.%d.cache_control", idx, i)
			if next, err := sjson.SetRawBytes(body, path, []byte(marker)); err == nil {
				return next, true
			}
			return body, false
		}
	}
	return body, false
}

func injectSystemBlock(body []byte, marker string) ([]byte, bool) {
	system := gjson.GetBytes(body, "system")
	if !system.Exists() {
		return body, false
	}
	if system.Type == gjson.String {
		raw := fmt.Sprintf(`[{"type":"text","text":%s,"cache_control":%s}]`, mustJSONString(system.String()), marker)
		if next, err := sjson.SetRawBytes(body, "system", []byte(raw)); err == nil {
			return next, true
		}
		return body, false
	}
	if !system.IsArray() {
		return body, false
	}
	blocks := system.Array()
	for i := len(blocks) - 1; i >= 0; i-- {
		if !cacheableBlockType(blocks[i].Get("type").String()) {
			continue
		}
		path := fmt.Sprintf("system.%d.cache_control", i)
		if next, err := sjson.SetRawBytes(body, path, []byte(marker)); err == nil {
			return next, true
		}
		return body, false
	}
	return body, false
}

func injectLastTool(body []byte, marker string) ([]byte, bool) {
	tools := gjson.GetBytes(body, "tools")
	if !tools.IsArray() || len(tools.Array()) == 0 {
		return body, false
	}
	path := fmt.Sprintf("tools.%d.cache_control", len(tools.Array())-1)
	if next, err := sjson.SetRawBytes(body, path, []byte(marker)); err == nil {
		return next, true
	}
	return body, false
}
