package service

import (
	"strings"
	"unsafe"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func isJSONSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

// jsonSkipValueStrict advances past a single JSON value starting at b[i] (no
// leading whitespace). Unlike jsonSkipValue, it validates primitive literals and
// numbers, rejects '(' / ')' outside strings (to match gjson.parseSquash), and
// verifies a valid JSON delimiter follows primitives.
func jsonSkipValueStrict(b []byte, i int) (int, bool) {
	if i >= len(b) {
		return i, false
	}
	s := jsonView(b)
	switch b[i] {
	case '"':
		return jsonSkipStringNoEsc(s, i)
	case '{', '[':
		depth := 0
		for i < len(b) {
			switch b[i] {
			case '"':
				var ok bool
				i, ok = jsonSkipStringNoEsc(s, i)
				if !ok {
					return len(b), false
				}
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1, true
				}
			case '(', ')':
				return i, false
			}
			i++
		}
		return len(b), false
	case 't':
		if !validJSONLiteral(b, i, "true") {
			return i, false
		}
		i += 4
	case 'f':
		if !validJSONLiteral(b, i, "false") {
			return i, false
		}
		i += 5
	case 'n':
		if !validJSONLiteral(b, i, "null") {
			return i, false
		}
		i += 4
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		var ok bool
		i, ok = validJSONNumber(b, i)
		if !ok {
			return i, false
		}
	default:
		return i, false
	}
	if i >= len(b) {
		return i, false
	}
	switch b[i] {
	case ' ', '\t', '\n', '\r', ',', '}', ']':
		return i, true
	default:
		return i, false
	}
}

// jsonForEachElementSpan walks a JSON array at b[arrStart:arrEnd] without
// allocation, passing each element's [elemStart, elemEnd) offsets in b.
// Returns false on any malformed syntax or unclosed bracket; early stop via
// fn returning false still returns true.
func jsonForEachElementSpan(b []byte, arrStart, arrEnd int, fn func(elemStart, elemEnd int) bool) bool {
	if arrStart < 0 || arrEnd > len(b) || arrEnd-arrStart < 2 || b[arrStart] != '[' || b[arrEnd-1] != ']' {
		return false
	}
	i := skipJSONWhitespace(b[:arrEnd], arrStart+1)
	if i == arrEnd-1 {
		return true
	}
	for {
		elemStart := i
		elemEnd, ok := jsonSkipValueStrict(b, elemStart)
		if !ok || elemEnd >= arrEnd {
			return false
		}
		if !fn(elemStart, elemEnd) {
			return true
		}
		i = skipJSONWhitespace(b[:arrEnd], elemEnd)
		if i == arrEnd-1 {
			return true
		}
		if i >= arrEnd-1 || b[i] != ',' {
			return false
		}
		i = skipJSONWhitespace(b[:arrEnd], i+1)
		if i >= arrEnd-1 {
			return false
		}
	}
}

// jsonForEachMemberSpan walks a JSON object at b[objStart:objEnd] without
// allocation, passing zero-copy key and [valStart, valEnd), [memberStart,
// memberEnd) byte offsets in b. Any escaped key ('\\') or malformed syntax
// aborts with false so callers can fall back to gjson.
func jsonForEachMemberSpan(b []byte, objStart, objEnd int, fn func(key string, valStart, valEnd, memberStart, memberEnd int) bool) bool {
	if objStart < 0 || objEnd > len(b) || objEnd-objStart < 2 || b[objStart] != '{' || b[objEnd-1] != '}' {
		return false
	}
	i := skipJSONWhitespace(b[:objEnd], objStart+1)
	if i == objEnd-1 {
		return true
	}
	s := jsonView(b)
	for {
		if i >= objEnd-1 || b[i] != '"' {
			return false
		}
		memberStart := i
		keyEnd, esc, ok := jsonSkipString(s, i)
		if !ok || esc || keyEnd >= objEnd {
			return false
		}
		key := s[i+1 : keyEnd-1]
		i = skipJSONWhitespace(b[:objEnd], keyEnd)
		if i >= objEnd-1 || b[i] != ':' {
			return false
		}
		i = skipJSONWhitespace(b[:objEnd], i+1)
		if i >= objEnd-1 {
			return false
		}
		valStart := i
		valEnd, ok := jsonSkipValueStrict(b, valStart)
		if !ok || valEnd >= objEnd {
			return false
		}
		if !fn(key, valStart, valEnd, memberStart, valEnd) {
			return true
		}
		i = skipJSONWhitespace(b[:objEnd], valEnd)
		if i == objEnd-1 {
			return true
		}
		if i >= objEnd-1 || b[i] != ',' {
			return false
		}
		i = skipJSONWhitespace(b[:objEnd], i+1)
	}
}

// maxJSONFallbackDepth bounds container nesting before invoking recursive
// gjson.ValidBytes so adversarial deeply nested JSON cannot overflow the stack.
const maxJSONFallbackDepth = 1024

// jsonDepthWithin iteratively verifies that JSON container nesting ('{' / '[')
// in b stays balanced and never exceeds maxDepth.
func jsonDepthWithin(b []byte, maxDepth int) bool {
	if maxDepth <= 0 {
		return false
	}
	s := jsonView(b)
	depth := 0
	for i := 0; i < len(b); {
		switch b[i] {
		case '"':
			var ok bool
			i, ok = jsonSkipStringNoEsc(s, i)
			if !ok {
				return false
			}
			continue
		case '{', '[':
			depth++
			if depth > maxDepth {
				return false
			}
		case '}', ']':
			depth--
			if depth < 0 {
				return false
			}
		}
		i++
	}
	return depth == 0
}

// jsonForEachMemberSpanAllowEscapes walks a JSON object at b[objStart:objEnd]
// iteratively like jsonForEachMemberSpan, decoding RFC-8259 escaped keys
// (e.g. \uXXXX) via gjson without recursive whole-document validation so deep
// sibling containers cannot trigger stack overflow or zero out estimation.
func jsonForEachMemberSpanAllowEscapes(b []byte, objStart, objEnd int, fn func(key string, valStart, valEnd, keyStart, keyEnd int) bool) bool {
	if objStart < 0 || objEnd > len(b) || objEnd-objStart < 2 || b[objStart] != '{' || b[objEnd-1] != '}' {
		return false
	}
	i := skipJSONWhitespace(b[:objEnd], objStart+1)
	if i == objEnd-1 {
		return true
	}
	s := jsonView(b)
	for {
		if i >= objEnd-1 || b[i] != '"' {
			return false
		}
		keyStart := i
		keyEnd, esc, ok := jsonSkipString(s, i)
		if !ok || keyEnd >= objEnd {
			return false
		}
		var key string
		if esc {
			rawKey := s[keyStart:keyEnd]
			if !gjson.Valid(rawKey) {
				return false
			}
			key = gjson.Parse(rawKey).String()
		} else {
			key = s[keyStart+1 : keyEnd-1]
		}
		i = skipJSONWhitespace(b[:objEnd], keyEnd)
		if i >= objEnd-1 || b[i] != ':' {
			return false
		}
		i = skipJSONWhitespace(b[:objEnd], i+1)
		if i >= objEnd-1 {
			return false
		}
		valStart := i
		valEnd, ok := jsonSkipValueStrict(b, valStart)
		if !ok || valEnd >= objEnd {
			return false
		}
		if !fn(key, valStart, valEnd, keyStart, keyEnd) {
			return true
		}
		i = skipJSONWhitespace(b[:objEnd], valEnd)
		if i == objEnd-1 {
			return true
		}
		if i >= objEnd-1 || b[i] != ',' {
			return false
		}
		i = skipJSONWhitespace(b[:objEnd], i+1)
	}
}

// jsonForEachMemberSpanFallback is the fallback counterpart to jsonForEachMemberSpan
// when the fast zero-alloc walker returned false (e.g. RFC-8259 \uXXXX escaped keys).
// It first tries the iterative escape-decoding walker (O(1) stack even with deeply
// nested sibling values), and if that still fails falls back to depth-bounded gjson.
// onReset (if non-nil) is invoked before the gjson retry so partial state from an
// aborted iterative pass is discarded cleanly.
func jsonForEachMemberSpanFallback(
	b []byte,
	objStart, objEnd int,
	onReset func(),
	fn func(key string, valStart, valEnd, keyStart, keyEnd int) bool,
) bool {
	if jsonForEachMemberSpanAllowEscapes(b, objStart, objEnd, fn) {
		return true
	}
	if onReset != nil {
		onReset()
	}
	if objStart < 0 || objEnd > len(b) || objEnd-objStart < 2 || b[objStart] != '{' || b[objEnd-1] != '}' {
		return false
	}
	sub := b[objStart:objEnd]
	if !jsonDepthWithin(sub, maxJSONFallbackDepth) || !gjson.ValidBytes(sub) {
		return false
	}
	root := parseRawJSONView(sub)
	if !root.IsObject() {
		return false
	}
	root.ForEach(func(k, v gjson.Result) bool {
		vs := objStart + v.Index
		ve := vs + len(v.Raw)
		ks := objStart + k.Index
		ke := ks + len(k.Raw)
		if vs < objStart || ve > objEnd || ve <= vs {
			return true
		}
		if ks < objStart || ke > objEnd || ke <= ks {
			ks, ke = objStart, objStart
		}
		return fn(k.Str, vs, ve, ks, ke)
	})
	return true
}

// jsonForEachElementSpanFallback is the depth-bounded gjson fallback counterpart
// to jsonForEachElementSpan when the fast walker returns false.
func jsonForEachElementSpanFallback(
	b []byte,
	arrStart, arrEnd int,
	fn func(elemStart, elemEnd int) bool,
) bool {
	if arrStart < 0 || arrEnd > len(b) || arrEnd-arrStart < 2 || b[arrStart] != '[' || b[arrEnd-1] != ']' {
		return false
	}
	sub := b[arrStart:arrEnd]
	if !jsonDepthWithin(sub, maxJSONFallbackDepth) || !gjson.ValidBytes(sub) {
		return false
	}
	root := parseRawJSONView(sub)
	if !root.IsArray() {
		return false
	}
	root.ForEach(func(_, v gjson.Result) bool {
		es := arrStart + v.Index
		ee := es + len(v.Raw)
		if es < arrStart || ee > arrEnd || ee <= es {
			return true
		}
		return fn(es, ee)
	})
	return true
}

// locateJSONInputArraySpan finds the top-level "input" array byte span [start, end)
// in body, reusing RequestBodyTop when available and falling back to gjson when
// keys are escaped or top-level framing is non-standard.
func locateJSONInputArraySpan(c *gin.Context, body []byte) (start, end int, isArray, ok bool) {
	if len(body) == 0 {
		return 0, 0, false, true
	}
	if c != nil {
		top := RequestBodyTop(c, body)
		if top.idx != nil {
			res, handled := top.idx.get("input")
			if handled {
				if !res.Exists() || res.Type != gjson.JSON || len(res.Raw) == 0 || res.Raw[0] != '[' {
					return 0, 0, false, true
				}
				if res.Index < 0 || res.Index+len(res.Raw) > len(body) ||
					unsafe.StringData(res.Raw) != unsafe.SliceData(body[res.Index:]) {
					return 0, 0, false, false
				}
				return res.Index, res.Index + len(res.Raw), true, true
			}
		}
	}
	i := skipJSONWhitespace(body, 0)
	if i >= len(body) {
		return 0, 0, false, true
	}
	if body[i] == '{' {
		endWs := len(body)
		for endWs > i && isJSONSpace(body[endWs-1]) {
			endWs--
		}
		if endWs > i+1 && body[endWs-1] == '}' {
			var foundStart, foundEnd int
			var found bool
			walkOK := jsonForEachMemberSpan(body, i, endWs, func(key string, valStart, valEnd, _, _ int) bool {
				if key == "input" {
					foundStart, foundEnd = valStart, valEnd
					found = true
					return false
				}
				return true
			})
			if walkOK {
				if !found {
					return 0, 0, false, true
				}
				if body[foundStart] != '[' {
					return 0, 0, false, true
				}
				return foundStart, foundEnd, true, true
			}
		}
	}
	input := parseRawJSONView(body).Get("input")
	if !input.IsArray() {
		return 0, 0, false, true
	}
	if input.Index < 0 || input.Index+len(input.Raw) > len(body) ||
		unsafe.StringData(input.Raw) != unsafe.SliceData(body[input.Index:]) {
		return 0, 0, false, false
	}
	return input.Index, input.Index + len(input.Raw), true, true
}

func asciiEqualFoldStr(a, lower string) bool {
	if len(a) != len(lower) {
		return false
	}
	for i := 0; i < len(lower); i++ {
		c := a[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lower[i] {
			return false
		}
	}
	return true
}

// containsASCIIFoldAdditionalTools checks whether s contains "additional_tools"
// ASCII case-insensitively by anchoring on SIMD IndexByte('_').
func containsASCIIFoldAdditionalTools(s string) bool {
	const prefixLen = len("additional") // 10
	const totalLen = len("additional_tools")
	i := 0
	for i < len(s) {
		k := strings.IndexByte(s[i:], '_')
		if k < 0 {
			return false
		}
		pos := i + k
		if pos >= prefixLen && pos-prefixLen+totalLen <= len(s) {
			if asciiEqualFoldStr(s[pos-prefixLen:pos-prefixLen+totalLen], "additional_tools") {
				return true
			}
		}
		i = pos + 1
	}
	return false
}

// extractJSONMemberString reads a raw JSON value span the way gjson.Result.String()
// does, returning an independent (body-detached) string when clone is true.
func extractJSONMemberString(raw string, clone bool) string {
	if raw == "" || raw == "null" {
		return ""
	}
	if raw[0] == '"' && len(raw) >= 2 && raw[len(raw)-1] == '"' && strings.IndexByte(raw[1:len(raw)-1], '\\') < 0 {
		s := raw[1 : len(raw)-1]
		if clone {
			return strings.Clone(s)
		}
		return s
	}
	s := gjson.Parse(raw).String()
	if clone {
		return strings.Clone(s)
	}
	return s
}
