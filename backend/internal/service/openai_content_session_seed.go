package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
	"unsafe"

	"github.com/cespare/xxhash/v2"
	"github.com/tidwall/gjson"
)

// contentSessionSeedPrefix prevents collisions between content-derived seeds
// and explicit session IDs (e.g. "sess-xxx" or "compat_cc_xxx").
const contentSessionSeedPrefix = "compat_cs_"

// contentStablePrefixSessionSeedPrefix distinguishes cache identities derived
// only from request fields that remain stable across independent prompts.
const contentStablePrefixSessionSeedPrefix = "compat_csp_"

const (
	sessionSeedModelField = iota
	sessionSeedToolsField
	sessionSeedFunctionsField
	sessionSeedInstructionsField
	sessionSeedMessagesField
	sessionSeedInputField
	sessionSeedFieldCount
	allSessionSeedFields = 1<<sessionSeedFieldCount - 1
)

type sessionSeedFieldSpan struct {
	start int
	end   int
}

// findOpenAISessionRoot locates the first root JSON container in body the same
// way gjson.GetBytes does, skipping UTF-8 BOM and any non-JSON prefix.
func findOpenAISessionRoot(body []byte) ([]byte, bool) {
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '{':
			return body[i:], true
		case '[':
			return nil, false
		}
	}
	return nil, false
}

// scanOpenAIRootSessionFields performs a single zero-copy scan of the root JSON
// object to locate the first occurrence of the six session-seed fields. It
// stops at the root object's closing '}' (ignoring any trailing data) and
// returns ok=false on escaped keys, truncated objects, or malformed syntax so
// callers can fall back to gjson with identical semantics.
func scanOpenAIRootSessionFields(root []byte) (spans [sessionSeedFieldCount]sessionSeedFieldSpan, seen uint8, ok bool) {
	n := len(root)
	if n < 2 || root[0] != '{' {
		return spans, 0, false
	}
	i := skipJSONWhitespace(root, 1)
	if i >= n {
		return spans, 0, false
	}
	if root[i] == '}' {
		return spans, 0, true
	}
	s := jsonView(root)
	for {
		if i >= n || root[i] != '"' {
			return spans, 0, false
		}
		keyEnd, esc, keyOK := jsonSkipString(s, i)
		if !keyOK || esc || keyEnd >= n {
			return spans, 0, false
		}
		key := s[i+1 : keyEnd-1]
		i = skipJSONWhitespace(root, keyEnd)
		if i >= n || root[i] != ':' {
			return spans, 0, false
		}
		i = skipJSONWhitespace(root, i+1)
		if i >= n {
			return spans, 0, false
		}
		valStart := i
		valEnd, valOK := jsonSkipValueStrict(root, valStart)
		if !valOK || valEnd > n {
			return spans, 0, false
		}

		field := -1
		switch key {
		case "model":
			field = sessionSeedModelField
		case "tools":
			field = sessionSeedToolsField
		case "functions":
			field = sessionSeedFunctionsField
		case "instructions":
			field = sessionSeedInstructionsField
		case "messages":
			field = sessionSeedMessagesField
		case "input":
			field = sessionSeedInputField
		}
		if field >= 0 {
			mask := uint8(1 << field)
			if seen&mask == 0 {
				spans[field] = sessionSeedFieldSpan{start: valStart, end: valEnd}
				seen |= mask
				if seen == allSessionSeedFields {
					return spans, seen, true
				}
			}
		}

		i = skipJSONWhitespace(root, valEnd)
		if i >= n {
			return spans, 0, false
		}
		if root[i] == '}' {
			return spans, seen, true
		}
		if root[i] != ',' {
			return spans, 0, false
		}
		i = skipJSONWhitespace(root, i+1)
	}
}

func scanOpenAIRootSessionFieldsGJSON(root []byte) (fields [sessionSeedFieldCount]gjson.Result, seen uint8) {
	nextKeyOffset := 1
	parseRawJSONView(root).ForEach(func(key, value gjson.Result) bool {
		if key.Index < nextKeyOffset || key.Index > len(root) {
			return false
		}
		// Result.ForEach can continue after the root '}' on malformed input.
		// The separator range excludes braces inside the preceding parsed value.
		if bytes.IndexByte(root[nextKeyOffset:key.Index], '}') >= 0 {
			return false
		}
		nextKeyOffset = value.Index + len(value.Raw)

		field := -1
		switch key.Str {
		case "model":
			field = sessionSeedModelField
		case "tools":
			field = sessionSeedToolsField
		case "functions":
			field = sessionSeedFunctionsField
		case "instructions":
			field = sessionSeedInstructionsField
		case "messages":
			field = sessionSeedMessagesField
		case "input":
			field = sessionSeedInputField
		}
		if field < 0 {
			return true
		}
		mask := uint8(1 << field)
		if seen&mask == 0 {
			fields[field] = value
			seen |= mask
		}
		return seen != allSessionSeedFields
	})
	return fields, seen
}

func hasJSONControlByte(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 {
			return true
		}
	}
	return false
}

// isSmallCanonicalJSONInteger reports whether raw is a canonical base-10
// integer that round-trips identically through float64 / strconv.FormatFloat
// (matching gjson.Result.String() for Number values).
func isSmallCanonicalJSONInteger(raw string) bool {
	if raw == "0" {
		return true
	}
	i := 0
	if len(raw) == 0 {
		return false
	}
	if raw[0] == '-' {
		i = 1
	}
	digits := len(raw) - i
	if digits < 1 || digits > 15 || raw[i] < '1' || raw[i] > '9' {
		return false
	}
	for i++; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return false
		}
	}
	return true
}

// appendGJSONRawAsString appends the exact output of gjson.Parse(raw).String()
// into dst without intermediate allocations for plain/simple-escape strings,
// booleans, small canonical integers, and JSON containers.
func appendGJSONRawAsString(dst []byte, raw string) []byte {
	if raw == "" || raw == "null" {
		return dst
	}
	switch raw[0] {
	case '"':
		if len(raw) < 2 || raw[len(raw)-1] != '"' {
			return append(dst, gjson.Parse(raw).String()...)
		}
		inner := raw[1 : len(raw)-1]
		firstEsc := strings.IndexByte(inner, '\\')
		if firstEsc < 0 {
			return append(dst, inner...)
		}
		base := len(dst)
		if hasJSONControlByte(inner[:firstEsc]) {
			return append(dst, gjson.Parse(raw).String()...)
		}
		dst = append(dst, inner[:firstEsc]...)
		for i := firstEsc; i < len(inner); {
			c := inner[i]
			if c != '\\' {
				next := strings.IndexByte(inner[i:], '\\')
				if next < 0 {
					if hasJSONControlByte(inner[i:]) {
						return append(dst[:base], gjson.Parse(raw).String()...)
					}
					return append(dst, inner[i:]...)
				}
				if hasJSONControlByte(inner[i : i+next]) {
					return append(dst[:base], gjson.Parse(raw).String()...)
				}
				dst = append(dst, inner[i:i+next]...)
				i += next
				continue
			}
			i++
			if i >= len(inner) {
				return append(dst[:base], gjson.Parse(raw).String()...)
			}
			switch inner[i] {
			case '"', '\\', '/':
				dst = append(dst, inner[i])
			case 'b':
				dst = append(dst, '\b')
			case 'f':
				dst = append(dst, '\f')
			case 'n':
				dst = append(dst, '\n')
			case 'r':
				dst = append(dst, '\r')
			case 't':
				dst = append(dst, '\t')
			default:
				// \uXXXX or non-standard escape: match gjson.unescape exactly.
				return append(dst[:base], gjson.Parse(raw).String()...)
			}
			i++
		}
		return dst
	case 't':
		if raw == "true" {
			return append(dst, "true"...)
		}
	case 'f':
		if raw == "false" {
			return append(dst, "false"...)
		}
	case '{', '[':
		return append(dst, raw...)
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		if isSmallCanonicalJSONInteger(raw) {
			return append(dst, raw...)
		}
	}
	return append(dst, gjson.Parse(raw).String()...)
}

func appendSessionSeedPrefixedRawString(dst []byte, prefix, raw string) []byte {
	if raw == "" || raw == "null" || raw == `""` {
		return dst
	}
	base := len(dst)
	dst = append(dst, prefix...)
	valBase := len(dst)
	dst = appendGJSONRawAsString(dst, raw)
	if len(dst) == valBase {
		return dst[:base]
	}
	return dst
}

const (
	sessionSeedStreamBufSize       = 4 << 10
	sessionSeedStreamMaxWSOverflow = 4 << 10
	sessionSeedHexDigits           = "0123456789abcdef"
)

type sessionSeedStreamHasher struct {
	h64        xxhash.Digest
	h256       hash.Hash
	prefix     string
	started    bool
	buf        [sessionSeedStreamBufSize]byte
	bufLen     int
	wsBuf      [64]byte
	wsLen      int
	wsOverflow []byte
}

// bodytop-ok: pooled streaming session-seed hashers + 4 KiB chunk buffer; never retains request body byte slices.
var sessionSeedHasherPool = sync.Pool{
	New: func() any {
		return &sessionSeedStreamHasher{
			h256: sha256.New(),
		}
	},
}

func getSessionSeedHasher(prefix string) *sessionSeedStreamHasher {
	var h *sessionSeedStreamHasher
	if v, ok := sessionSeedHasherPool.Get().(*sessionSeedStreamHasher); ok && v != nil {
		h = v
	} else {
		h = &sessionSeedStreamHasher{h256: sha256.New()}
	}
	h.prefix = prefix
	h.started = false
	h.bufLen = 0
	h.wsLen = 0
	h.wsOverflow = h.wsOverflow[:0]
	return h
}

func putSessionSeedHasher(h *sessionSeedStreamHasher) {
	if h == nil {
		return
	}
	h.prefix = ""
	h.started = false
	h.bufLen = 0
	h.wsLen = 0
	if cap(h.wsOverflow) > sessionSeedStreamMaxWSOverflow {
		h.wsOverflow = nil
	} else {
		h.wsOverflow = h.wsOverflow[:0]
	}
	sessionSeedHasherPool.Put(h)
}

func (h *sessionSeedStreamHasher) ensureStarted() {
	if h.started {
		return
	}
	h.started = true
	h.h64.Reset()
	h.h256.Reset()
	if h.prefix != "" {
		h.writeRawString(h.prefix)
	}
	h.writeRawString(contentSessionSeedPrefix)
}

func (h *sessionSeedStreamHasher) flushBuf() {
	if h.bufLen == 0 {
		return
	}
	chunk := h.buf[:h.bufLen]
	_, _ = h.h64.Write(chunk)
	_, _ = h.h256.Write(chunk)
	h.bufLen = 0
}

func (h *sessionSeedStreamHasher) writeRawBytes(p []byte) {
	for len(p) > 0 {
		if h.bufLen == 0 && len(p) >= len(h.buf) {
			_, _ = h.h64.Write(p)
			_, _ = h.h256.Write(p)
			return
		}
		n := copy(h.buf[h.bufLen:], p)
		h.bufLen += n
		p = p[n:]
		if h.bufLen == len(h.buf) {
			h.flushBuf()
		}
	}
}

func (h *sessionSeedStreamHasher) writeRawString(s string) {
	for len(s) > 0 {
		n := copy(h.buf[h.bufLen:], s)
		h.bufLen += n
		s = s[n:]
		if h.bufLen == len(h.buf) {
			h.flushBuf()
		}
	}
}

func (h *sessionSeedStreamHasher) flushPendingWS() {
	if h.wsLen > 0 {
		h.writeRawBytes(h.wsBuf[:h.wsLen])
		h.wsLen = 0
	}
	if len(h.wsOverflow) > 0 {
		h.writeRawBytes(h.wsOverflow)
		h.wsOverflow = h.wsOverflow[:0]
	}
}

func (h *sessionSeedStreamHasher) appendPendingWSBytes(p []byte) {
	if len(h.wsOverflow) == 0 && h.wsLen+len(p) <= len(h.wsBuf) {
		h.wsLen += copy(h.wsBuf[h.wsLen:], p)
		return
	}
	if h.wsLen > 0 {
		h.wsOverflow = append(h.wsOverflow, h.wsBuf[:h.wsLen]...)
		h.wsLen = 0
	}
	h.wsOverflow = append(h.wsOverflow, p...)
}

func trimRightUnicodeSpaceIndex(p []byte) int {
	end := len(p)
	for end > 0 {
		b := p[end-1]
		if b < utf8.RuneSelf {
			switch b {
			case ' ', '\t', '\n', '\v', '\f', '\r':
				end--
				continue
			default:
				return end
			}
		}
		r, size := utf8.DecodeLastRune(p[:end])
		if r == utf8.RuneError && size == 1 {
			return end
		}
		if !unicode.IsSpace(r) {
			return end
		}
		end -= size
	}
	return end
}

// writePayload streams seed bytes while holding trailing Unicode whitespace so
// Finish() produces the exact xxhash64 + sha256 digests of strings.TrimSpace(seed).
func (h *sessionSeedStreamHasher) writePayloadBytes(p []byte) {
	if len(p) == 0 {
		return
	}
	h.ensureStarted()
	last := p[len(p)-1]
	if last < utf8.RuneSelf && last > ' ' {
		h.flushPendingWS()
		h.writeRawBytes(p)
		return
	}
	split := trimRightUnicodeSpaceIndex(p)
	if split > 0 {
		h.flushPendingWS()
		h.writeRawBytes(p[:split])
	}
	if split < len(p) {
		h.appendPendingWSBytes(p[split:])
	}
}

func (h *sessionSeedStreamHasher) writePayloadString(s string) {
	if len(s) == 0 {
		return
	}
	h.ensureStarted()
	last := s[len(s)-1]
	if last < utf8.RuneSelf && last > ' ' {
		h.flushPendingWS()
		h.writeRawString(s)
		return
	}
	h.writePayloadBytes([]byte(s))
}

func (h *sessionSeedStreamHasher) writePrefixedRawString(prefix, raw string, scratch *canonScratch) {
	if raw == "" || raw == "null" || raw == `""` {
		return
	}
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		inner := raw[1 : len(raw)-1]
		if strings.IndexByte(inner, '\\') < 0 {
			if len(inner) > 0 {
				h.writePayloadString(prefix)
				h.writePayloadString(inner)
			}
			return
		}
	}
	decoded := appendGJSONRawAsString(scratch.outBuf[:0], raw)
	scratch.outBuf = decoded
	if len(decoded) == 0 {
		return
	}
	h.writePayloadString(prefix)
	h.writePayloadBytes(decoded)
	scratch.outBuf = scratch.outBuf[:0]
}

func (h *sessionSeedStreamHasher) writeCompatField(label, raw string, scratch *canonScratch) {
	h.writePayloadString(label)
	if raw == "" {
		return
	}
	if len(raw) >= compatSeedMemoMinItem && len(raw) <= compatSeedMemoMaxItem {
		rawBytes := unsafe.Slice(unsafe.StringData(raw), len(raw))
		if out, ok := compatSeedMemo.get(rawBytes); ok {
			h.writePayloadString(out)
			return
		}
		if isPlainCanonicalJSONString(raw) {
			compatSeedMemo.putBytes(rawBytes, rawBytes)
			h.writePayloadString(raw)
			return
		}
		out := appendCompatSeedJSON(scratch.outBuf[:0], raw, scratch)
		scratch.outBuf = out
		h.writePayloadBytes(out)
		scratch.outBuf = scratch.outBuf[:0]
		return
	}
	streamCompatSeedJSONToSessionHasher(raw, scratch, h)
}

func (h *sessionSeedStreamHasher) finish() (currentHash string, legacyHash string) {
	if !h.started {
		return "", ""
	}
	// Discard pending trailing whitespace to match strings.TrimSpace(seed).
	h.wsLen = 0
	h.wsOverflow = h.wsOverflow[:0]
	h.flushBuf()

	v := h.h64.Sum64()
	var hex64 [16]byte
	for i := 15; i >= 0; i-- {
		hex64[i] = sessionSeedHexDigits[v&0xf]
		v >>= 4
	}
	var sum256 [sha256.Size]byte
	h.h256.Sum(sum256[:0])
	return string(hex64[:]), hex.EncodeToString(sum256[:])
}

// deriveOpenAIContentSessionHashes computes the exact xxhash64 + sha256 session
// hashes of prefix + strings.TrimSpace(deriveOpenAIContentSessionSeed(body)) by
// streaming each canonicalized field through a pooled 4 KiB buffer, avoiding
// both cross-field buffer concatenation and giant heap string allocations.
func deriveOpenAIContentSessionHashes(body []byte, prefix string) (currentHash string, legacyHash string) {
	if len(body) == 0 {
		return "", ""
	}
	root, ok := findOpenAISessionRoot(body)
	if !ok {
		return "", ""
	}

	spans, seen, fastOK := scanOpenAIRootSessionFields(root)
	if !fastOK {
		seed := deriveOpenAIContentSessionSeed(body)
		if seed == "" {
			return "", ""
		}
		if prefix != "" {
			seed = prefix + strings.TrimSpace(seed)
		}
		return deriveOpenAISessionHashes(seed)
	}

	scratch := getCanonScratch()
	defer putCanonScratch(scratch)

	h := getSessionSeedHasher(prefix)
	defer putSessionSeedHasher(h)

	rootStr := jsonView(root)

	if seen&(1<<sessionSeedModelField) != 0 {
		sp := spans[sessionSeedModelField]
		h.writePrefixedRawString("model=", rootStr[sp.start:sp.end], scratch)
	}

	if seen&(1<<sessionSeedToolsField) != 0 {
		sp := spans[sessionSeedToolsField]
		toolsRaw := rootStr[sp.start:sp.end]
		if len(toolsRaw) > 0 && toolsRaw[0] == '[' && toolsRaw != "[]" {
			h.writeCompatField("|tools=", toolsRaw, scratch)
		}
	}

	if seen&(1<<sessionSeedFunctionsField) != 0 {
		sp := spans[sessionSeedFunctionsField]
		funcsRaw := rootStr[sp.start:sp.end]
		if len(funcsRaw) > 0 && funcsRaw[0] == '[' && funcsRaw != "[]" {
			h.writeCompatField("|functions=", funcsRaw, scratch)
		}
	}

	if seen&(1<<sessionSeedInstructionsField) != 0 {
		sp := spans[sessionSeedInstructionsField]
		h.writePrefixedRawString("|instructions=", rootStr[sp.start:sp.end], scratch)
	}

	hasMsgsArray := false
	if seen&(1<<sessionSeedMessagesField) != 0 {
		sp := spans[sessionSeedMessagesField]
		if sp.end > sp.start && root[sp.start] == '[' {
			hasMsgsArray = true
			if !streamSessionSeedMessagesFast(h, root, rootStr, sp.start, sp.end, scratch) {
				// Malformed inner array element: fall back cleanly to exact seed derivation.
				seed := deriveOpenAIContentSessionSeed(body)
				if seed == "" {
					return "", ""
				}
				if prefix != "" {
					seed = prefix + strings.TrimSpace(seed)
				}
				return deriveOpenAISessionHashes(seed)
			}
		}
	}
	if !hasMsgsArray && seen&(1<<sessionSeedInputField) != 0 {
		sp := spans[sessionSeedInputField]
		if sp.end > sp.start {
			switch root[sp.start] {
			case '"':
				raw := rootStr[sp.start:sp.end]
				h.writePayloadString("|input=")
				if len(raw) >= 2 && raw[len(raw)-1] == '"' && strings.IndexByte(raw[1:len(raw)-1], '\\') < 0 {
					h.writePayloadString(raw[1 : len(raw)-1])
				} else {
					decoded := appendGJSONRawAsString(scratch.outBuf[:0], raw)
					scratch.outBuf = decoded
					h.writePayloadBytes(decoded)
					scratch.outBuf = scratch.outBuf[:0]
				}
			case '[':
				if !streamSessionSeedInputFast(h, root, rootStr, sp.start, sp.end, scratch) {
					seed := deriveOpenAIContentSessionSeed(body)
					if seed == "" {
						return "", ""
					}
					if prefix != "" {
						seed = prefix + strings.TrimSpace(seed)
					}
					return deriveOpenAISessionHashes(seed)
				}
			}
		}
	}

	return h.finish()
}

func streamSessionSeedMessagesFast(h *sessionSeedStreamHasher, root []byte, rootStr string, arrStart, arrEnd int, scratch *canonScratch) bool {
	systemPrefixOpen := true
	firstUserCaptured := false

	return jsonForEachElementSpan(root, arrStart, arrEnd, func(elemStart, elemEnd int) bool {
		if root[elemStart] != '{' {
			systemPrefixOpen = false
			return !firstUserCaptured
		}
		var roleRaw, contentRaw string
		var hasRole, hasContent bool
		mOK := jsonForEachMemberSpan(root, elemStart, elemEnd, func(key string, valStart, valEnd, _, _ int) bool {
			switch key {
			case "role":
				if !hasRole {
					roleRaw = rootStr[valStart:valEnd]
					hasRole = true
					if hasContent {
						return false
					}
					if len(roleRaw) >= 2 && roleRaw[0] == '"' && roleRaw[len(roleRaw)-1] == '"' && strings.IndexByte(roleRaw[1:len(roleRaw)-1], '\\') < 0 {
						switch roleRaw[1 : len(roleRaw)-1] {
						case "system", "developer":
							if !systemPrefixOpen {
								return false
							}
						case "user":
							if firstUserCaptured {
								return false
							}
						default:
							return false
						}
					}
				}
			case "content":
				if !hasContent {
					contentRaw = rootStr[valStart:valEnd]
					hasContent = true
					if hasRole {
						return false
					}
				}
			}
			return true
		})
		if !mOK {
			msg := gjson.Parse(rootStr[elemStart:elemEnd])
			out, nextSys, nextUser := appendSessionSeedMessageGJSON(scratch.outBuf[:0], msg, systemPrefixOpen, firstUserCaptured, scratch)
			scratch.outBuf = out
			h.writePayloadBytes(out)
			scratch.outBuf = scratch.outBuf[:0]
			systemPrefixOpen, firstUserCaptured = nextSys, nextUser
			return systemPrefixOpen || !firstUserCaptured
		}

		role := ""
		if hasRole {
			role = jsonAnyRawStringValue(roleRaw)
		}
		switch role {
		case "system", "developer":
			if systemPrefixOpen {
				if hasContent {
					h.writeCompatField("|system=", contentRaw, scratch)
				} else {
					h.writePayloadString("|system=")
				}
			}
		case "user":
			systemPrefixOpen = false
			if !firstUserCaptured {
				if hasContent {
					h.writeCompatField("|first_user=", contentRaw, scratch)
				} else {
					h.writePayloadString("|first_user=")
				}
				firstUserCaptured = true
			}
		default:
			systemPrefixOpen = false
		}
		return systemPrefixOpen || !firstUserCaptured
	})
}

func streamSessionSeedInputFast(h *sessionSeedStreamHasher, root []byte, rootStr string, arrStart, arrEnd int, scratch *canonScratch) bool {
	systemPrefixOpen := true
	firstUserCaptured := false

	return jsonForEachElementSpan(root, arrStart, arrEnd, func(elemStart, elemEnd int) bool {
		if root[elemStart] != '{' {
			systemPrefixOpen = false
			return !firstUserCaptured
		}
		var roleRaw, contentRaw, typeRaw, textRaw string
		var hasRole, hasContent, hasType, hasText bool
		mOK := jsonForEachMemberSpan(root, elemStart, elemEnd, func(key string, valStart, valEnd, _, _ int) bool {
			switch key {
			case "role":
				if !hasRole {
					roleRaw = rootStr[valStart:valEnd]
					hasRole = true
					if hasContent && hasType && hasText {
						return false
					}
				}
			case "content":
				if !hasContent {
					contentRaw = rootStr[valStart:valEnd]
					hasContent = true
					if hasRole && hasType && hasText {
						return false
					}
				}
			case "type":
				if !firstUserCaptured && !hasType {
					typeRaw = rootStr[valStart:valEnd]
					hasType = true
					if hasRole && hasContent && hasText {
						return false
					}
				}
			case "text":
				if !firstUserCaptured && !hasText {
					textRaw = rootStr[valStart:valEnd]
					hasText = true
					if hasRole && hasContent && hasType {
						return false
					}
				}
			}
			return true
		})
		if !mOK {
			item := gjson.Parse(rootStr[elemStart:elemEnd])
			out, nextSys, nextUser := appendSessionSeedInputItemGJSON(scratch.outBuf[:0], item, systemPrefixOpen, firstUserCaptured, scratch)
			scratch.outBuf = out
			h.writePayloadBytes(out)
			scratch.outBuf = scratch.outBuf[:0]
			systemPrefixOpen, firstUserCaptured = nextSys, nextUser
			return systemPrefixOpen || !firstUserCaptured
		}

		role := ""
		if hasRole {
			role = jsonAnyRawStringValue(roleRaw)
		}
		switch role {
		case "system", "developer":
			if systemPrefixOpen {
				if hasContent {
					h.writeCompatField("|system=", contentRaw, scratch)
				} else {
					h.writePayloadString("|system=")
				}
			}
		case "user":
			systemPrefixOpen = false
			if !firstUserCaptured {
				if hasContent {
					h.writeCompatField("|first_user=", contentRaw, scratch)
				} else {
					h.writePayloadString("|first_user=")
				}
				firstUserCaptured = true
			}
		default:
			systemPrefixOpen = false
		}
		if !firstUserCaptured && hasType && jsonAnyRawStringValue(typeRaw) == "input_text" {
			systemPrefixOpen = false
			h.writePayloadString("|first_user=")
			if hasText {
				if len(textRaw) >= 2 && textRaw[0] == '"' && textRaw[len(textRaw)-1] == '"' && strings.IndexByte(textRaw[1:len(textRaw)-1], '\\') < 0 {
					h.writePayloadString(textRaw[1 : len(textRaw)-1])
				} else {
					decoded := appendGJSONRawAsString(scratch.outBuf[:0], textRaw)
					scratch.outBuf = decoded
					h.writePayloadBytes(decoded)
					scratch.outBuf = scratch.outBuf[:0]
				}
			}
			firstUserCaptured = true
		}
		return systemPrefixOpen || !firstUserCaptured
	})
}

// deriveOpenAIContentSessionSeed builds a stable session seed from an
// OpenAI-format request body. Only fields constant across conversation turns
// are included: model, tools/functions definitions, the leading system/developer
// prompt prefix in Chat messages, instructions (Responses API), and the first
// user message.
// Supports both Chat Completions (messages) and Responses API (input).
func deriveOpenAIContentSessionSeed(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	root, ok := findOpenAISessionRoot(body)
	if !ok {
		return ""
	}

	spans, seen, fastOK := scanOpenAIRootSessionFields(root)
	if !fastOK {
		scratch := getCanonScratch()
		defer putCanonScratch(scratch)
		out := append(scratch.outBuf[:0], contentSessionSeedPrefix...)
		out = appendOpenAIContentSessionSeedGJSON(out, root, scratch)
		scratch.outBuf = out
		if len(out) == len(contentSessionSeedPrefix) {
			return ""
		}
		return string(out)
	}

	rootStr := jsonView(root)

	// Fast stack-buffered path for scalar-only requests (model/instructions/string input)
	// that never invoke appendCompatSeedJSON: stays completely off the canonScratchPool
	// and avoids escaping a stack buffer into any heap struct.
	const arrayFieldsMask = (1 << sessionSeedToolsField) | (1 << sessionSeedFunctionsField) | (1 << sessionSeedMessagesField)
	needsScratch := seen&arrayFieldsMask != 0
	if !needsScratch && seen&(1<<sessionSeedInputField) != 0 {
		sp := spans[sessionSeedInputField]
		if sp.end > sp.start && root[sp.start] == '[' {
			needsScratch = true
		}
	}
	if !needsScratch {
		var stackBuf [sessionSeedStreamBufSize]byte
		out := append(stackBuf[:0], contentSessionSeedPrefix...)
		if seen&(1<<sessionSeedModelField) != 0 {
			sp := spans[sessionSeedModelField]
			out = appendSessionSeedPrefixedRawString(out, "model=", rootStr[sp.start:sp.end])
		}
		if seen&(1<<sessionSeedInstructionsField) != 0 {
			sp := spans[sessionSeedInstructionsField]
			out = appendSessionSeedPrefixedRawString(out, "|instructions=", rootStr[sp.start:sp.end])
		}
		if seen&(1<<sessionSeedInputField) != 0 {
			sp := spans[sessionSeedInputField]
			if sp.end > sp.start && root[sp.start] == '"' {
				out = append(out, "|input="...)
				out = appendGJSONRawAsString(out, rootStr[sp.start:sp.end])
			}
		}
		if len(out) == len(contentSessionSeedPrefix) {
			return ""
		}
		return string(out)
	}

	scratch := getCanonScratch()
	defer putCanonScratch(scratch)

	out := append(scratch.outBuf[:0], contentSessionSeedPrefix...)

	if seen&(1<<sessionSeedModelField) != 0 {
		sp := spans[sessionSeedModelField]
		out = appendSessionSeedPrefixedRawString(out, "model=", rootStr[sp.start:sp.end])
	}

	if seen&(1<<sessionSeedToolsField) != 0 {
		sp := spans[sessionSeedToolsField]
		toolsRaw := rootStr[sp.start:sp.end]
		if len(toolsRaw) > 0 && toolsRaw[0] == '[' && toolsRaw != "[]" {
			out = append(out, "|tools="...)
			out = appendCompatSeedJSON(out, toolsRaw, scratch)
		}
	}

	if seen&(1<<sessionSeedFunctionsField) != 0 {
		sp := spans[sessionSeedFunctionsField]
		funcsRaw := rootStr[sp.start:sp.end]
		if len(funcsRaw) > 0 && funcsRaw[0] == '[' && funcsRaw != "[]" {
			out = append(out, "|functions="...)
			out = appendCompatSeedJSON(out, funcsRaw, scratch)
		}
	}

	if seen&(1<<sessionSeedInstructionsField) != 0 {
		sp := spans[sessionSeedInstructionsField]
		out = appendSessionSeedPrefixedRawString(out, "|instructions=", rootStr[sp.start:sp.end])
	}

	hasMsgsArray := false
	if seen&(1<<sessionSeedMessagesField) != 0 {
		sp := spans[sessionSeedMessagesField]
		if sp.end > sp.start && root[sp.start] == '[' {
			hasMsgsArray = true
			out = appendSessionSeedMessagesFast(out, root, rootStr, sp.start, sp.end, scratch)
		}
	}
	if !hasMsgsArray && seen&(1<<sessionSeedInputField) != 0 {
		sp := spans[sessionSeedInputField]
		if sp.end > sp.start {
			switch root[sp.start] {
			case '"':
				out = append(out, "|input="...)
				out = appendGJSONRawAsString(out, rootStr[sp.start:sp.end])
			case '[':
				out = appendSessionSeedInputFast(out, root, rootStr, sp.start, sp.end, scratch)
			}
		}
	}

	scratch.outBuf = out
	if len(out) == len(contentSessionSeedPrefix) {
		return ""
	}
	return string(out)
}

func appendSessionSeedMessagesFast(out []byte, root []byte, rootStr string, arrStart, arrEnd int, scratch *canonScratch) []byte {
	base := len(out)
	systemPrefixOpen := true
	firstUserCaptured := false

	walkOK := jsonForEachElementSpan(root, arrStart, arrEnd, func(elemStart, elemEnd int) bool {
		if root[elemStart] != '{' {
			systemPrefixOpen = false
			return !firstUserCaptured
		}
		var roleRaw, contentRaw string
		var hasRole, hasContent bool
		mOK := jsonForEachMemberSpan(root, elemStart, elemEnd, func(key string, valStart, valEnd, _, _ int) bool {
			switch key {
			case "role":
				if !hasRole {
					roleRaw = rootStr[valStart:valEnd]
					hasRole = true
					if hasContent {
						return false
					}
					if len(roleRaw) >= 2 && roleRaw[0] == '"' && roleRaw[len(roleRaw)-1] == '"' && strings.IndexByte(roleRaw[1:len(roleRaw)-1], '\\') < 0 {
						switch roleRaw[1 : len(roleRaw)-1] {
						case "system", "developer":
							if !systemPrefixOpen {
								return false
							}
						case "user":
							if firstUserCaptured {
								return false
							}
						default:
							return false
						}
					}
				}
			case "content":
				if !hasContent {
					contentRaw = rootStr[valStart:valEnd]
					hasContent = true
					if hasRole {
						return false
					}
				}
			}
			return true
		})
		if !mOK {
			msg := gjson.Parse(rootStr[elemStart:elemEnd])
			out, systemPrefixOpen, firstUserCaptured = appendSessionSeedMessageGJSON(out, msg, systemPrefixOpen, firstUserCaptured, scratch)
			return systemPrefixOpen || !firstUserCaptured
		}

		role := ""
		if hasRole {
			role = jsonAnyRawStringValue(roleRaw)
		}
		switch role {
		case "system", "developer":
			if systemPrefixOpen {
				out = append(out, "|system="...)
				if hasContent {
					out = appendCompatSeedJSON(out, contentRaw, scratch)
				}
			}
		case "user":
			systemPrefixOpen = false
			if !firstUserCaptured {
				out = append(out, "|first_user="...)
				if hasContent {
					out = appendCompatSeedJSON(out, contentRaw, scratch)
				}
				firstUserCaptured = true
			}
		default:
			systemPrefixOpen = false
		}
		return systemPrefixOpen || !firstUserCaptured
	})
	if walkOK {
		return out
	}
	return appendSessionSeedMessagesGJSON(out[:base], gjson.Parse(rootStr[arrStart:arrEnd]), scratch)
}

func appendSessionSeedMessageGJSON(out []byte, msg gjson.Result, systemPrefixOpen, firstUserCaptured bool, scratch *canonScratch) ([]byte, bool, bool) {
	switch msg.Get("role").String() {
	case "system", "developer":
		if systemPrefixOpen {
			out = append(out, "|system="...)
			if c := msg.Get("content"); c.Exists() {
				out = appendCompatSeedJSON(out, c.Raw, scratch)
			}
		}
	case "user":
		systemPrefixOpen = false
		if !firstUserCaptured {
			out = append(out, "|first_user="...)
			if c := msg.Get("content"); c.Exists() {
				out = appendCompatSeedJSON(out, c.Raw, scratch)
			}
			firstUserCaptured = true
		}
	default:
		systemPrefixOpen = false
	}
	return out, systemPrefixOpen, firstUserCaptured
}

func appendSessionSeedMessagesGJSON(out []byte, msgs gjson.Result, scratch *canonScratch) []byte {
	systemPrefixOpen := true
	firstUserCaptured := false
	msgs.ForEach(func(_, msg gjson.Result) bool {
		out, systemPrefixOpen, firstUserCaptured = appendSessionSeedMessageGJSON(out, msg, systemPrefixOpen, firstUserCaptured, scratch)
		return systemPrefixOpen || !firstUserCaptured
	})
	return out
}

func appendSessionSeedInputFast(out []byte, root []byte, rootStr string, arrStart, arrEnd int, scratch *canonScratch) []byte {
	base := len(out)
	systemPrefixOpen := true
	firstUserCaptured := false

	walkOK := jsonForEachElementSpan(root, arrStart, arrEnd, func(elemStart, elemEnd int) bool {
		if root[elemStart] != '{' {
			systemPrefixOpen = false
			return !firstUserCaptured
		}
		var roleRaw, contentRaw, typeRaw, textRaw string
		var hasRole, hasContent, hasType, hasText bool
		mOK := jsonForEachMemberSpan(root, elemStart, elemEnd, func(key string, valStart, valEnd, _, _ int) bool {
			switch key {
			case "role":
				if !hasRole {
					roleRaw = rootStr[valStart:valEnd]
					hasRole = true
					if hasContent && hasType && hasText {
						return false
					}
				}
			case "content":
				if !hasContent {
					contentRaw = rootStr[valStart:valEnd]
					hasContent = true
					if hasRole && hasType && hasText {
						return false
					}
				}
			case "type":
				if !firstUserCaptured && !hasType {
					typeRaw = rootStr[valStart:valEnd]
					hasType = true
					if hasRole && hasContent && hasText {
						return false
					}
				}
			case "text":
				if !firstUserCaptured && !hasText {
					textRaw = rootStr[valStart:valEnd]
					hasText = true
					if hasRole && hasContent && hasType {
						return false
					}
				}
			}
			return true
		})
		if !mOK {
			item := gjson.Parse(rootStr[elemStart:elemEnd])
			out, systemPrefixOpen, firstUserCaptured = appendSessionSeedInputItemGJSON(out, item, systemPrefixOpen, firstUserCaptured, scratch)
			return systemPrefixOpen || !firstUserCaptured
		}

		role := ""
		if hasRole {
			role = jsonAnyRawStringValue(roleRaw)
		}
		switch role {
		case "system", "developer":
			if systemPrefixOpen {
				out = append(out, "|system="...)
				if hasContent {
					out = appendCompatSeedJSON(out, contentRaw, scratch)
				}
			}
		case "user":
			systemPrefixOpen = false
			if !firstUserCaptured {
				out = append(out, "|first_user="...)
				if hasContent {
					out = appendCompatSeedJSON(out, contentRaw, scratch)
				}
				firstUserCaptured = true
			}
		default:
			systemPrefixOpen = false
		}
		if !firstUserCaptured && hasType && jsonAnyRawStringValue(typeRaw) == "input_text" {
			systemPrefixOpen = false
			out = append(out, "|first_user="...)
			if hasText {
				out = appendGJSONRawAsString(out, textRaw)
			}
			firstUserCaptured = true
		}
		return systemPrefixOpen || !firstUserCaptured
	})
	if walkOK {
		return out
	}
	return appendSessionSeedInputGJSON(out[:base], gjson.Parse(rootStr[arrStart:arrEnd]), scratch)
}

func appendSessionSeedInputItemGJSON(out []byte, item gjson.Result, systemPrefixOpen, firstUserCaptured bool, scratch *canonScratch) ([]byte, bool, bool) {
	switch item.Get("role").String() {
	case "system", "developer":
		if systemPrefixOpen {
			out = append(out, "|system="...)
			if c := item.Get("content"); c.Exists() {
				out = appendCompatSeedJSON(out, c.Raw, scratch)
			}
		}
	case "user":
		systemPrefixOpen = false
		if !firstUserCaptured {
			out = append(out, "|first_user="...)
			if c := item.Get("content"); c.Exists() {
				out = appendCompatSeedJSON(out, c.Raw, scratch)
			}
			firstUserCaptured = true
		}
	default:
		systemPrefixOpen = false
	}
	if !firstUserCaptured && item.Get("type").String() == "input_text" {
		systemPrefixOpen = false
		out = append(out, "|first_user="...)
		if text := item.Get("text").String(); text != "" {
			out = append(out, text...)
		}
		firstUserCaptured = true
	}
	return out, systemPrefixOpen, firstUserCaptured
}

func appendSessionSeedInputGJSON(out []byte, inp gjson.Result, scratch *canonScratch) []byte {
	systemPrefixOpen := true
	firstUserCaptured := false
	inp.ForEach(func(_, item gjson.Result) bool {
		out, systemPrefixOpen, firstUserCaptured = appendSessionSeedInputItemGJSON(out, item, systemPrefixOpen, firstUserCaptured, scratch)
		return systemPrefixOpen || !firstUserCaptured
	})
	return out
}

func appendOpenAIContentSessionSeedGJSON(out []byte, root []byte, scratch *canonScratch) []byte {
	fields, _ := scanOpenAIRootSessionFieldsGJSON(root)

	if model := fields[sessionSeedModelField].String(); model != "" {
		out = append(out, "model="...)
		out = append(out, model...)
	}

	if tools := fields[sessionSeedToolsField]; tools.Exists() && tools.IsArray() && tools.Raw != "[]" {
		out = append(out, "|tools="...)
		out = appendCompatSeedJSON(out, tools.Raw, scratch)
	}

	if funcs := fields[sessionSeedFunctionsField]; funcs.Exists() && funcs.IsArray() && funcs.Raw != "[]" {
		out = append(out, "|functions="...)
		out = appendCompatSeedJSON(out, funcs.Raw, scratch)
	}

	if instr := fields[sessionSeedInstructionsField].String(); instr != "" {
		out = append(out, "|instructions="...)
		out = append(out, instr...)
	}

	msgs := fields[sessionSeedMessagesField]
	if msgs.Exists() && msgs.IsArray() {
		out = appendSessionSeedMessagesGJSON(out, msgs, scratch)
	} else if inp := fields[sessionSeedInputField]; inp.Exists() {
		if inp.Type == gjson.String {
			out = append(out, "|input="...)
			out = append(out, inp.String()...)
		} else if inp.IsArray() {
			out = appendSessionSeedInputGJSON(out, inp, scratch)
		}
	}
	return out
}

// deriveOpenAIAnchoredContentSessionSeed returns the legacy content-derived
// seed only when it contains a meaningful user/input anchor. This preserves
// the existing session derivation while preventing model-only requests from
// becoming a tenant-wide cache routing identity.
func deriveOpenAIAnchoredContentSessionSeed(body []byte) string {
	if !hasOpenAIContentSessionUserAnchor(body) {
		return ""
	}
	return deriveOpenAIContentSessionSeed(body)
}

func hasOpenAIContentSessionUserAnchor(body []byte) bool {
	if len(body) == 0 {
		return false
	}

	var messagesRaw string
	var hasMessages bool
	var inputRaw string
	var hasInput bool
	ok := jsonForEachMember(jsonView(body), func(key, val string) bool {
		switch key {
		case "messages":
			if !hasMessages {
				messagesRaw = val
				hasMessages = true
			}
		case "input":
			if !hasInput {
				inputRaw = val
				hasInput = true
			}
		}
		return true
	})
	if !ok {
		return hasOpenAIContentSessionUserAnchorGJSON(body)
	}

	scratch := getCanonScratch()
	defer putCanonScratch(scratch)
	canonBuf := scratch.outBuf[:0]
	defer func() {
		scratch.outBuf = canonBuf
	}()

	if hasMessages && len(messagesRaw) > 0 && messagesRaw[0] == '[' {
		anchored := false
		walkOK := jsonForEachElement(messagesRaw, func(msgRaw string) bool {
			if len(msgRaw) == 0 || msgRaw[0] != '{' {
				return true
			}
			var roleRaw, contentRaw string
			var hasContent bool
			mOK := jsonForEachMember(msgRaw, func(k, v string) bool {
				switch k {
				case "role":
					if roleRaw == "" {
						roleRaw = v
					}
				case "content":
					if !hasContent {
						contentRaw = v
						hasContent = true
					}
				}
				return true
			})
			if !mOK {
				msg := gjson.Parse(msgRaw)
				if strings.TrimSpace(msg.Get("role").String()) != "user" {
					return true
				}
				anchored = hasMeaningfulOpenAIContent(msg.Get("content"))
				return false
			}
			if strings.TrimSpace(jsonAnyRawStringValue(roleRaw)) != "user" {
				return true
			}
			anchored = hasMeaningfulOpenAIContentRaw(contentRaw, hasContent, &canonBuf, scratch)
			return false
		})
		if walkOK {
			return anchored
		}
		return hasOpenAIContentSessionUserAnchorGJSON(body)
	}

	if !hasInput || len(inputRaw) == 0 {
		return false
	}
	if inputRaw[0] == '"' {
		return strings.TrimSpace(jsonRawStringValue(inputRaw)) != ""
	}
	if inputRaw[0] != '[' {
		return false
	}

	anchored := false
	walkOK := jsonForEachElement(inputRaw, func(itemRaw string) bool {
		if len(itemRaw) == 0 || itemRaw[0] != '{' {
			return true
		}
		var roleRaw, typeRaw, contentRaw, textRaw string
		var hasContent bool
		mOK := jsonForEachMember(itemRaw, func(k, v string) bool {
			switch k {
			case "role":
				if roleRaw == "" {
					roleRaw = v
				}
			case "type":
				if typeRaw == "" {
					typeRaw = v
				}
			case "content":
				if !hasContent {
					contentRaw = v
					hasContent = true
				}
			case "text":
				if textRaw == "" {
					textRaw = v
				}
			}
			return true
		})
		if !mOK {
			item := gjson.Parse(itemRaw)
			if strings.TrimSpace(item.Get("role").String()) == "user" {
				anchored = hasMeaningfulOpenAIContent(item.Get("content"))
				return false
			}
			if strings.TrimSpace(item.Get("type").String()) == "input_text" {
				anchored = strings.TrimSpace(item.Get("text").String()) != ""
				return false
			}
			return true
		}
		if strings.TrimSpace(jsonAnyRawStringValue(roleRaw)) == "user" {
			anchored = hasMeaningfulOpenAIContentRaw(contentRaw, hasContent, &canonBuf, scratch)
			return false
		}
		if strings.TrimSpace(jsonAnyRawStringValue(typeRaw)) == "input_text" {
			anchored = strings.TrimSpace(jsonAnyRawStringValue(textRaw)) != ""
			return false
		}
		return true
	})
	if walkOK {
		return anchored
	}
	return hasOpenAIContentSessionUserAnchorGJSON(body)
}

func hasOpenAIContentSessionUserAnchorGJSON(body []byte) bool {
	root := parseRawJSONView(body)
	if messages := root.Get("messages"); messages.Exists() && messages.IsArray() {
		anchored := false
		messages.ForEach(func(_, message gjson.Result) bool {
			if strings.TrimSpace(message.Get("role").String()) != "user" {
				return true
			}
			anchored = hasMeaningfulOpenAIContent(message.Get("content"))
			return false
		})
		return anchored
	}

	input := root.Get("input")
	if !input.Exists() {
		return false
	}
	if input.Type == gjson.String {
		return strings.TrimSpace(input.String()) != ""
	}
	if !input.IsArray() {
		return false
	}

	anchored := false
	input.ForEach(func(_, item gjson.Result) bool {
		if strings.TrimSpace(item.Get("role").String()) == "user" {
			anchored = hasMeaningfulOpenAIContent(item.Get("content"))
			return false
		}
		if strings.TrimSpace(item.Get("type").String()) == "input_text" {
			anchored = strings.TrimSpace(item.Get("text").String()) != ""
			return false
		}
		return true
	})
	return anchored
}

func hasMeaningfulOpenAIContentRaw(contentRaw string, hasContent bool, canonBuf *[]byte, scratch *canonScratch) bool {
	if !hasContent || contentRaw == "" || contentRaw == "null" {
		return false
	}
	if contentRaw[0] == '"' {
		return strings.TrimSpace(jsonRawStringValue(contentRaw)) != ""
	}
	if contentRaw[0] != '[' {
		*canonBuf = appendCompatSeedJSON((*canonBuf)[:0], contentRaw, scratch)
		return isNonEmptyCompatSeedBytes(*canonBuf) && len(bytes.TrimSpace(*canonBuf)) > 0
	}

	meaningful := false
	walkOK := jsonForEachElement(contentRaw, func(itemRaw string) bool {
		if len(itemRaw) > 0 && itemRaw[0] == '"' {
			meaningful = strings.TrimSpace(jsonRawStringValue(itemRaw)) != ""
		} else if len(itemRaw) > 0 && itemRaw[0] == '{' {
			var textRaw string
			var hasText bool
			mOK := jsonForEachMember(itemRaw, func(k, v string) bool {
				if k == "text" && !hasText {
					textRaw = v
					hasText = true
					return false
				}
				return true
			})
			if !mOK {
				item := gjson.Parse(itemRaw)
				if text := item.Get("text"); text.Exists() {
					meaningful = strings.TrimSpace(text.String()) != ""
				} else {
					_, meaningful = normalizeNonEmptyCompatSeedJSON(item)
				}
			} else if hasText {
				meaningful = strings.TrimSpace(jsonAnyRawStringValue(textRaw)) != ""
			} else {
				*canonBuf = appendCompatSeedJSON((*canonBuf)[:0], itemRaw, scratch)
				meaningful = isNonEmptyCompatSeedBytes(*canonBuf)
			}
		} else {
			*canonBuf = appendCompatSeedJSON((*canonBuf)[:0], itemRaw, scratch)
			meaningful = isNonEmptyCompatSeedBytes(*canonBuf)
		}
		return !meaningful
	})
	if walkOK {
		return meaningful
	}
	return hasMeaningfulOpenAIContent(gjson.Parse(contentRaw))
}

func isNonEmptyCompatSeedBytes(b []byte) bool {
	switch string(b) {
	case "", `""`, "[]", "{}", "null":
		return false
	default:
		return true
	}
}

func hasMeaningfulOpenAIContent(content gjson.Result) bool {
	if !content.Exists() || content.Type == gjson.Null {
		return false
	}
	if content.Type == gjson.String {
		return strings.TrimSpace(content.String()) != ""
	}
	if !content.IsArray() {
		normalized, ok := normalizeNonEmptyCompatSeedJSON(content)
		return ok && strings.TrimSpace(normalized) != ""
	}

	meaningful := false
	content.ForEach(func(_, item gjson.Result) bool {
		if item.Type == gjson.String {
			meaningful = strings.TrimSpace(item.String()) != ""
		} else if text := item.Get("text"); text.Exists() {
			meaningful = strings.TrimSpace(text.String()) != ""
		} else {
			_, meaningful = normalizeNonEmptyCompatSeedJSON(item)
		}
		return !meaningful
	})
	return meaningful
}

// deriveOpenAIStablePrefixSessionSeed builds a seed from the reusable prefix
// of an OpenAI-format request. User and assistant content are deliberately
// excluded so independent prompts with the same system/tool prefix can share
// an upstream prompt-cache routing identity.
//
// An empty result means the request has no meaningful stable prefix. Callers
// must then use a narrower fallback instead of grouping all requests by tenant
// and model alone.
func deriveOpenAIStablePrefixSessionSeed(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	root, ok := findOpenAISessionRoot(body)
	if !ok {
		return ""
	}

	scratch := getCanonScratch()
	defer putCanonScratch(scratch)

	out := append(scratch.outBuf[:0], contentStablePrefixSessionSeedPrefix...)
	hasStablePrefix := false

	appendNonEmptyRaw := func(label, raw string, exists bool) {
		if !exists || raw == "" || raw == "null" {
			return
		}
		fieldBase := len(out)
		out = append(out, '|')
		out = append(out, label...)
		out = append(out, '=')
		valBase := len(out)
		out = appendCompatSeedJSON(out, raw, scratch)
		if !isNonEmptyCompatSeedBytes(out[valBase:]) {
			out = out[:fieldBase]
			return
		}
		hasStablePrefix = true
	}

	spans, seen, fastOK := scanOpenAIRootSessionFields(root)
	if !fastOK {
		out, hasStablePrefix = appendOpenAIStablePrefixGJSON(out, root, scratch)
		scratch.outBuf = out
		if !hasStablePrefix {
			return ""
		}
		return string(out)
	}

	rootStr := jsonView(root)

	if seen&(1<<sessionSeedToolsField) != 0 {
		sp := spans[sessionSeedToolsField]
		raw := rootStr[sp.start:sp.end]
		if len(raw) > 0 && raw[0] == '[' {
			appendNonEmptyRaw("tools", raw, true)
		}
	}
	if seen&(1<<sessionSeedFunctionsField) != 0 {
		sp := spans[sessionSeedFunctionsField]
		raw := rootStr[sp.start:sp.end]
		if len(raw) > 0 && raw[0] == '[' {
			appendNonEmptyRaw("functions", raw, true)
		}
	}
	if seen&(1<<sessionSeedInstructionsField) != 0 {
		sp := spans[sessionSeedInstructionsField]
		raw := rootStr[sp.start:sp.end]
		if strings.TrimSpace(jsonAnyRawStringValue(raw)) != "" {
			appendNonEmptyRaw("instructions", raw, true)
		}
	}

	appendSystemArray := func(arrStart, arrEnd int) {
		arrBase := len(out)
		prevHas := hasStablePrefix
		walkOK := jsonForEachElementSpan(root, arrStart, arrEnd, func(elemStart, elemEnd int) bool {
			if root[elemStart] != '{' {
				return true
			}
			var roleRaw, contentRaw string
			var hasRole, hasContent bool
			mOK := jsonForEachMemberSpan(root, elemStart, elemEnd, func(key string, valStart, valEnd, _, _ int) bool {
				switch key {
				case "role":
					if !hasRole {
						roleRaw = rootStr[valStart:valEnd]
						hasRole = true
						if hasContent {
							return false
						}
						if len(roleRaw) >= 2 && roleRaw[0] == '"' && roleRaw[len(roleRaw)-1] == '"' && strings.IndexByte(roleRaw[1:len(roleRaw)-1], '\\') < 0 {
							r := strings.TrimSpace(roleRaw[1 : len(roleRaw)-1])
							if r != "system" && r != "developer" {
								return false
							}
						}
					}
				case "content":
					if !hasContent {
						contentRaw = rootStr[valStart:valEnd]
						hasContent = true
						if hasRole {
							return false
						}
					}
				}
				return true
			})
			if !mOK {
				item := gjson.Parse(rootStr[elemStart:elemEnd])
				role := strings.TrimSpace(item.Get("role").String())
				if role == "system" || role == "developer" {
					c := item.Get("content")
					appendNonEmptyRaw(role, c.Raw, c.Exists() && c.Type != gjson.Null)
				}
				return true
			}
			if !hasRole {
				return true
			}
			role := strings.TrimSpace(jsonAnyRawStringValue(roleRaw))
			if role == "system" || role == "developer" {
				appendNonEmptyRaw(role, contentRaw, hasContent)
			}
			return true
		})
		if !walkOK {
			out = out[:arrBase]
			hasStablePrefix = prevHas
			gjson.Parse(rootStr[arrStart:arrEnd]).ForEach(func(_, item gjson.Result) bool {
				role := strings.TrimSpace(item.Get("role").String())
				if role == "system" || role == "developer" {
					c := item.Get("content")
					appendNonEmptyRaw(role, c.Raw, c.Exists() && c.Type != gjson.Null)
				}
				return true
			})
		}
	}

	if seen&(1<<sessionSeedMessagesField) != 0 && spans[sessionSeedMessagesField].end > spans[sessionSeedMessagesField].start && root[spans[sessionSeedMessagesField].start] == '[' {
		sp := spans[sessionSeedMessagesField]
		appendSystemArray(sp.start, sp.end)
	} else if seen&(1<<sessionSeedInputField) != 0 && spans[sessionSeedInputField].end > spans[sessionSeedInputField].start && root[spans[sessionSeedInputField].start] == '[' {
		sp := spans[sessionSeedInputField]
		appendSystemArray(sp.start, sp.end)
	}

	scratch.outBuf = out
	if !hasStablePrefix {
		return ""
	}
	return string(out)
}

func appendOpenAIStablePrefixGJSON(out []byte, root []byte, scratch *canonScratch) ([]byte, bool) {
	fields, _ := scanOpenAIRootSessionFieldsGJSON(root)
	hasStablePrefix := false

	appendJSON := func(label string, value gjson.Result) {
		if !value.Exists() || value.Type == gjson.Null {
			return
		}
		fieldBase := len(out)
		out = append(out, '|')
		out = append(out, label...)
		out = append(out, '=')
		valBase := len(out)
		out = appendCompatSeedJSON(out, value.Raw, scratch)
		if !isNonEmptyCompatSeedBytes(out[valBase:]) {
			out = out[:fieldBase]
			return
		}
		hasStablePrefix = true
	}

	if tools := fields[sessionSeedToolsField]; tools.Exists() && tools.IsArray() {
		appendJSON("tools", tools)
	}
	if funcs := fields[sessionSeedFunctionsField]; funcs.Exists() && funcs.IsArray() {
		appendJSON("functions", funcs)
	}
	if instructions := fields[sessionSeedInstructionsField]; strings.TrimSpace(instructions.String()) != "" {
		appendJSON("instructions", instructions)
	}

	appendSystemMessages := func(items gjson.Result) {
		items.ForEach(func(_, item gjson.Result) bool {
			role := strings.TrimSpace(item.Get("role").String())
			switch role {
			case "system", "developer":
				appendJSON(role, item.Get("content"))
			}
			return true
		})
	}

	if messages := fields[sessionSeedMessagesField]; messages.Exists() && messages.IsArray() {
		appendSystemMessages(messages)
	} else if input := fields[sessionSeedInputField]; input.Exists() && input.IsArray() {
		appendSystemMessages(input)
	}
	return out, hasStablePrefix
}

func normalizeNonEmptyCompatSeedJSON(value gjson.Result) (string, bool) {
	if !value.Exists() || value.Type == gjson.Null {
		return "", false
	}
	scratch := getCanonScratch()
	defer putCanonScratch(scratch)
	out := appendCompatSeedJSON(scratch.outBuf[:0], value.Raw, scratch)
	scratch.outBuf = out
	if !isNonEmptyCompatSeedBytes(out) {
		return "", false
	}
	return string(out), true
}
