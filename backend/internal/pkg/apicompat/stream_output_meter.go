package apicompat

import (
	"bytes"
	"encoding/binary"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
	"unsafe"
)

// ---------------------------------------------------------------------------
// Zero-allocation SWAR rune / ASCII / JSON-string token meters
// ---------------------------------------------------------------------------

const (
	swarLo8     uint64 = 0x0101010101010101
	swarHi8     uint64 = 0x8080808080808080
	swarQuot8   uint64 = 0x2222222222222222 // '"'
	swarBs8     uint64 = 0x5c5c5c5c5c5c5c5c // '\\'
	swarLBrace8 uint64 = 0x7b7b7b7b7b7b7b7b // '{'
	swarLBrack8 uint64 = 0x5b5b5b5b5b5b5b5b // '['
)

// hasBraceBracketOrBackslash reports in one 8-byte SWAR pass whether b contains
// any '{', '[', or '\\' byte.
func hasBraceBracketOrBackslash(b []byte) bool {
	i, n := 0, len(b)
	for i+8 <= n {
		w := binary.LittleEndian.Uint64(b[i:])
		x1 := w ^ swarLBrace8
		x2 := w ^ swarLBrack8
		x3 := w ^ swarBs8
		if ((((x1 - swarLo8) & ^x1) | ((x2 - swarLo8) & ^x2) | ((x3 - swarLo8) & ^x3)) & swarHi8) != 0 {
			return true
		}
		i += 8
	}
	for i < n {
		c := b[i]
		if c == '{' || c == '[' || c == '\\' {
			return true
		}
		i++
	}
	return false
}

var (
	jsonDeltaKeyNeedle          = []byte(`"delta"`)
	jsonBackslashUNeedle        = []byte(`\u`)
	anthropicMessageDeltaNeedle = []byte("message_delta")
	geminiFinishReasonNeedle    = []byte("finishReason")

	// Sound structural fast-path needles (<sep>"<letter> with <sep> in {',','{','['}
	// cannot appear inside a valid RFC 8259 JSON string literal).
	needleRespDeltaStr          = []byte(`,"delta":"`)
	needleChatChoicesArr        = []byte(`"choices":[{`)
	needleChatDeltaContent      = []byte(`,"delta":{"content":"`)
	needleAnthropicCBDelta      = []byte(`{"type":"content_block_delta",`)
	needleAnthropicTextD        = []byte(`,"delta":{"type":"text_delta","text":"`)
	needleAnthropicThinkD       = []byte(`,"delta":{"type":"thinking_delta","thinking":"`)
	needleAnthropicToolD        = []byte(`,"delta":{"type":"input_json_delta","partial_json":"`)
	needleGeminiWrapPrefix      = []byte(`{"response":{"candidates":[{"content":{"parts":[{"text":"`)
	needleGeminiWrapRolePrefix  = []byte(`{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"`)
	needleGeminiPlainPrefix     = []byte(`{"candidates":[{"content":{"parts":[{"text":"`)
	needleGeminiPlainRolePrefix = []byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"`)
	needleTypePrefix            = []byte(`{"type":"`)
	needleTypeKey               = []byte(`"type"`)
	needleOutputIndex           = []byte(`"output_index"`)
)

func isJSONSpaceByte(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

func isASCIISpaceByte(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\v' || c == '\f' || c == '\r'
}

func unsafeBytesView(s string) []byte {
	if s == "" {
		return nil
	}
	return unsafe.Slice(unsafe.StringData(s), len(s))
}

func unsafeStringView(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return unsafe.String(unsafe.SliceData(b), len(b))
}

func parseHex4(b []byte) (uint32, bool) {
	if len(b) < 4 {
		return 0, false
	}
	var out uint32
	for i := 0; i < 4; i++ {
		c := b[i]
		var d uint32
		switch {
		case c >= '0' && c <= '9':
			d = uint32(c - '0')
		case c >= 'a' && c <= 'f':
			d = uint32(c-'a') + 10
		case c >= 'A' && c <= 'F':
			d = uint32(c-'A') + 10
		default:
			return 0, false
		}
		out = (out << 4) | d
	}
	return out, true
}

// decodeJSONEscape decodes one escape sequence starting at b[bsPos] == '\\'.
// Returns the decoded rune, its UTF-8 byte length, the next byte index in b,
// and whether the escape conforms strictly to RFC 8259.
func decodeJSONEscape(b []byte, bsPos int) (r rune, utf8Len int, nextPos int, strictOK bool) {
	if bsPos+1 >= len(b) {
		return 0, 0, len(b), false
	}
	esc := b[bsPos+1]
	switch esc {
	case '"':
		return '"', 1, bsPos + 2, true
	case '\\':
		return '\\', 1, bsPos + 2, true
	case '/':
		return '/', 1, bsPos + 2, true
	case 'b':
		return '\b', 1, bsPos + 2, true
	case 'f':
		return '\f', 1, bsPos + 2, true
	case 'n':
		return '\n', 1, bsPos + 2, true
	case 'r':
		return '\r', 1, bsPos + 2, true
	case 't':
		return '\t', 1, bsPos + 2, true
	case 'u':
		if bsPos+6 <= len(b) {
			if u, ok := parseHex4(b[bsPos+2 : bsPos+6]); ok {
				if u >= 0xD800 && u <= 0xDBFF {
					if bsPos+12 <= len(b) && b[bsPos+6] == '\\' && b[bsPos+7] == 'u' {
						if u2, ok2 := parseHex4(b[bsPos+8 : bsPos+12]); ok2 && u2 >= 0xDC00 && u2 <= 0xDFFF {
							cp := rune(0x10000 + ((u - 0xD800) << 10) + (u2 - 0xDC00))
							return cp, 4, bsPos + 12, true
						}
					}
					return utf8.RuneError, 3, bsPos + 6, true
				}
				if u >= 0xDC00 && u <= 0xDFFF {
					return utf8.RuneError, 3, bsPos + 6, true
				}
				switch {
				case u <= 0x7F:
					return rune(u), 1, bsPos + 6, true
				case u <= 0x7FF:
					return rune(u), 2, bsPos + 6, true
				default:
					return rune(u), 3, bsPos + 6, true
				}
			}
		}
		return 'u', 1, bsPos + 2, false
	default:
		if esc < 0x80 {
			return rune(esc), 1, bsPos + 2, false
		}
		dr, sz := utf8.DecodeRune(b[bsPos+1:])
		return dr, sz, bsPos + 1 + sz, false
	}
}

// decodeJSONStringInto decodes a JSON string literal starting at b[quotePos] == '"'
// into dst without heap allocation. When the decoded string exceeds len(dst),
// truncated is set to true while scanning continues to the closing quote.
func decodeJSONStringInto(dst []byte, b []byte, quotePos int) (endPos int, n int, truncated bool, ok bool) {
	if quotePos >= len(b) || b[quotePos] != '"' {
		return quotePos, 0, false, false
	}
	i := quotePos + 1
	limit := len(b)
	var encBuf [4]byte
	for i < limit {
		c := b[i]
		if c == '"' {
			return i + 1, n, truncated, true
		}
		if c < 0x20 {
			return i, 0, false, false
		}
		if c == '\\' {
			r, _, next, strictOK := decodeJSONEscape(b, i)
			if !strictOK {
				return i, 0, false, false
			}
			if !truncated {
				k := utf8.EncodeRune(encBuf[:], r)
				if n+k > len(dst) {
					truncated = true
				} else {
					copy(dst[n:], encBuf[:k])
					n += k
				}
			}
			i = next
			continue
		}
		if !truncated {
			if n < len(dst) {
				dst[n] = c
				n++
			} else {
				truncated = true
			}
		}
		i++
	}
	return limit, 0, false, false
}

// countRunesAndASCII counts UTF-8 runes and ASCII runes (r <= 0x7f) in b using
// a 32-byte unrolled SWAR ASCII loop and a fast 3-byte CJK branch, falling back
// to utf8.DecodeRune for exact parity with `for _, r := range`.
func countRunesAndASCII(b []byte) (runes, ascii int) {
	i, n := 0, len(b)
	for i < n {
		for i+32 <= n {
			w0 := binary.LittleEndian.Uint64(b[i:])
			w1 := binary.LittleEndian.Uint64(b[i+8:])
			w2 := binary.LittleEndian.Uint64(b[i+16:])
			w3 := binary.LittleEndian.Uint64(b[i+24:])
			if ((w0 | w1 | w2 | w3) & swarHi8) != 0 {
				break
			}
			runes += 32
			ascii += 32
			i += 32
		}
		for i+8 <= n {
			if (binary.LittleEndian.Uint64(b[i:]) & swarHi8) != 0 {
				break
			}
			runes += 8
			ascii += 8
			i += 8
		}
		if i >= n {
			break
		}
		c := b[i]
		if c < 0x80 {
			runes++
			ascii++
			i++
			continue
		}
		if c >= 0xE1 && c <= 0xEF && c != 0xED && i+3 <= n && (b[i+1]&0xC0) == 0x80 && (b[i+2]&0xC0) == 0x80 {
			runes++
			i += 3
			continue
		}
		_, size := utf8.DecodeRune(b[i:])
		runes++
		i += size
	}
	return runes, ascii
}

func tokensFromRuneCounts(runes, ascii int) int {
	if runes <= 0 {
		return 0
	}
	if int64(ascii)*5 >= int64(runes)*4 {
		return (runes + 3) / 4
	}
	return runes
}

// EstimateTokensForTextFast is a zero-allocation equivalent of estimateTokensForText
// (Unicode whitespace trim + 4 chars/token for >=80% ASCII else 1 rune/token).
func EstimateTokensForTextFast(s string) int {
	if s == "" {
		return 0
	}
	b := unsafeBytesView(s)
	start, end := trimSpaceBounds(b)
	if start >= end {
		return 0
	}
	r, a := countRunesAndASCII(b[start:end])
	return tokensFromRuneCounts(r, a)
}

func trimSpaceBounds(b []byte) (start, end int) {
	end = len(b)
	for start < end {
		c := b[start]
		if c < 0x80 {
			if !isASCIISpaceByte(c) {
				break
			}
			start++
			continue
		}
		r, sz := utf8.DecodeRune(b[start:end])
		if !unicode.IsSpace(r) {
			break
		}
		start += sz
	}
	for end > start {
		c := b[end-1]
		if c < 0x80 {
			if !isASCIISpaceByte(c) {
				break
			}
			end--
			continue
		}
		r, sz := utf8.DecodeLastRune(b[start:end])
		if !unicode.IsSpace(r) {
			break
		}
		end -= sz
	}
	return start, end
}

// EstimateEncryptedBlobTokens returns a conservative lower-bound token estimate
// for opaque encrypted reasoning/compaction blobs (OpenAI encrypted_content,
// Anthropic redacted_thinking.data, Gemini thoughtSignature): 1 token per 16
// bytes (rounded up, min 1 when non-empty).
func EstimateEncryptedBlobTokens(decodedLen int) int {
	if decodedLen <= 0 {
		return 0
	}
	return (decodedLen + 15) / 16
}

// swarScanPlainASCIIJSONString advances i while all bytes are pure ASCII (<0x80)
// and neither '"' nor '\\'.
func swarScanPlainASCIIJSONString(b []byte, i int) int {
	n := len(b)
	for i+8 <= n {
		w := binary.LittleEndian.Uint64(b[i:])
		xq := w ^ swarQuot8
		xb := w ^ swarBs8
		if ((w | ((xq - swarLo8) & ^xq) | ((xb - swarLo8) & ^xb)) & swarHi8) != 0 {
			break
		}
		i += 8
	}
	for i < n {
		c := b[i]
		if c == '"' || c == '\\' || c >= 0x80 {
			break
		}
		i++
	}
	return i
}

// JSONStringDecodedLenFrom scans a JSON string starting at b[quotePos] == '"'
// in ONE SWAR pass and returns (endPosPastQuote, decodedUTF8Bytes, ok).
func JSONStringDecodedLenFrom(b []byte, quotePos int) (int, int, bool) {
	return (*TextTokenMeter)(nil).AddJSONStringFrom(b, quotePos)
}

// JSONStringDecodedLen returns the decoded UTF-8 byte length of a raw JSON
// string literal (including enclosing double quotes) with zero allocation.
func JSONStringDecodedLen(raw []byte) int {
	if len(raw) <= 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return 0
	}
	end, dec, ok := (*TextTokenMeter)(nil).AddJSONStringFrom(raw, 0)
	if !ok || end != len(raw) {
		return 0
	}
	return dec
}

// TextTokenMeter counts streamed runes and ASCII runes without retaining text
// or trimming whitespace, matching anthropicOutputMeter and geminiOutputMeter.
type TextTokenMeter struct {
	runes int
	ascii int
}

func (m *TextTokenMeter) Reset() {
	if m != nil {
		*m = TextTokenMeter{}
	}
}

func (m *TextTokenMeter) AddBytes(b []byte) {
	if m == nil || len(b) == 0 {
		return
	}
	r, a := countRunesAndASCII(b)
	m.runes += r
	m.ascii += a
}

func (m *TextTokenMeter) AddString(s string) {
	if m == nil || s == "" {
		return
	}
	r, a := countRunesAndASCII(unsafeBytesView(s))
	m.runes += r
	m.ascii += a
}

func (m *TextTokenMeter) AddRune(r rune) {
	if m == nil {
		return
	}
	m.runes++
	if r <= 0x7f {
		m.ascii++
	}
}

func (m *TextTokenMeter) addTrimmed(src TrimmedTextTokenMeter) {
	if m == nil || src.runes <= 0 {
		return
	}
	m.runes += src.runes
	m.ascii += src.ascii
}

// AddJSONStringFrom scans a JSON string starting at b[quotePos] == '"' in ONE
// single SWAR pass (zero re-scan, zero allocation), updating m when non-nil and
// returning (endPosPastQuote, decodedUTF8Bytes, ok).
func (m *TextTokenMeter) AddJSONStringFrom(b []byte, quotePos int) (int, int, bool) {
	if quotePos < 0 || quotePos >= len(b) || b[quotePos] != '"' {
		return quotePos, 0, false
	}
	start := quotePos + 1
	i := swarScanPlainASCIIJSONString(b, start)
	if i < len(b) && b[i] == '"' {
		n := i - start
		if m != nil && n > 0 {
			m.runes += n
			m.ascii += n
		}
		return i + 1, n, true
	}
	runes := i - start
	ascii := runes
	decoded := runes
	n := len(b)
	for i < n {
		c := b[i]
		if c == '"' {
			if m != nil {
				m.runes += runes
				m.ascii += ascii
			}
			return i + 1, decoded, true
		}
		if c == '\\' {
			if i+1 >= n {
				return n, 0, false
			}
			r, ulen, next, _ := decodeJSONEscape(b, i)
			runes++
			if r <= 0x7F {
				ascii++
			}
			decoded += ulen
			i = next
			continue
		}
		if c < 0x80 {
			next := swarScanPlainASCIIJSONString(b, i)
			seg := next - i
			runes += seg
			ascii += seg
			decoded += seg
			i = next
			continue
		}
		if c >= 0xE1 && c <= 0xEF && c != 0xED && i+3 <= n && (b[i+1]&0xC0) == 0x80 && (b[i+2]&0xC0) == 0x80 {
			runes++
			decoded += 3
			i += 3
			continue
		}
		_, sz := utf8.DecodeRune(b[i:])
		runes++
		decoded += sz
		i += sz
	}
	return n, 0, false
}

func (m *TextTokenMeter) AddJSONStringRaw(raw []byte) int {
	if len(raw) <= 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return 0
	}
	_, dec, _ := m.AddJSONStringFrom(raw, 0)
	return dec
}

func (m *TextTokenMeter) AddAnthropicObservation(obs AnthropicOutputObservation) int {
	if len(obs.RawJSONString) > 0 {
		return m.AddJSONStringRaw(obs.RawJSONString)
	}
	if obs.DecodedText != "" {
		m.AddString(obs.DecodedText)
		return len(obs.DecodedText)
	}
	return 0
}

func (m *TextTokenMeter) Tokens() int {
	if m == nil {
		return 0
	}
	return tokensFromRuneCounts(m.runes, m.ascii)
}

func (m *TextTokenMeter) BPEApproxTokens() int {
	if m == nil || m.runes <= 0 {
		return 0
	}
	nonASCII := m.runes - m.ascii
	if nonASCII < 0 {
		nonASCII = 0
	}
	return (m.ascii+3)/4 + nonASCII
}

// TrimmedTextTokenMeter incrementally counts runes and ASCII runes of a streamed
// concatenation after trimming leading and trailing Unicode whitespace, matching
// estimateTokensForText(concat) in O(1) memory and zero allocations.
type TrimmedTextTokenMeter struct {
	started           bool
	runes             int
	ascii             int
	pendingSpaceRunes int
	pendingSpaceASCII int
}

func (m *TrimmedTextTokenMeter) Reset() {
	if m != nil {
		*m = TrimmedTextTokenMeter{}
	}
}

func (m *TrimmedTextTokenMeter) HasContent() bool {
	return m != nil && m.runes > 0
}

func (m *TrimmedTextTokenMeter) AddRune(r rune) {
	if m == nil {
		return
	}
	if unicode.IsSpace(r) {
		if m.started {
			m.pendingSpaceRunes++
			if r <= 0x7f {
				m.pendingSpaceASCII++
			}
		}
		return
	}
	m.started = true
	if m.pendingSpaceRunes > 0 {
		m.runes += m.pendingSpaceRunes
		m.ascii += m.pendingSpaceASCII
		m.pendingSpaceRunes = 0
		m.pendingSpaceASCII = 0
	}
	m.runes++
	if r <= 0x7f {
		m.ascii++
	}
}

func (m *TrimmedTextTokenMeter) addPureASCIIBytes(b []byte) {
	if m == nil || len(b) == 0 {
		return
	}
	start := 0
	if !m.started {
		for start < len(b) && isASCIISpaceByte(b[start]) {
			start++
		}
		if start >= len(b) {
			return
		}
		m.started = true
	}
	end := len(b)
	for end > start && isASCIISpaceByte(b[end-1]) {
		end--
	}
	if end == start {
		sp := len(b) - start
		m.pendingSpaceRunes += sp
		m.pendingSpaceASCII += sp
		return
	}
	if m.pendingSpaceRunes > 0 {
		m.runes += m.pendingSpaceRunes
		m.ascii += m.pendingSpaceASCII
		m.pendingSpaceRunes = 0
		m.pendingSpaceASCII = 0
	}
	core := end - start
	m.runes += core
	m.ascii += core
	if trail := len(b) - end; trail > 0 {
		m.pendingSpaceRunes = trail
		m.pendingSpaceASCII = trail
	}
}

func (m *TrimmedTextTokenMeter) AddBytes(b []byte) {
	if m == nil || len(b) == 0 {
		return
	}
	start := 0
	if !m.started {
		for start < len(b) {
			c := b[start]
			if c < 0x80 {
				if !isASCIISpaceByte(c) {
					break
				}
				start++
				continue
			}
			r, sz := utf8.DecodeRune(b[start:])
			if !unicode.IsSpace(r) {
				break
			}
			start += sz
		}
		if start >= len(b) {
			return
		}
		m.started = true
		b = b[start:]
	}
	end := len(b)
	for end > 0 {
		c := b[end-1]
		if c < 0x80 {
			if !isASCIISpaceByte(c) {
				break
			}
			end--
			continue
		}
		r, sz := utf8.DecodeLastRune(b[:end])
		if !unicode.IsSpace(r) {
			break
		}
		end -= sz
	}
	if end == 0 {
		tr, ta := countRunesAndASCII(b)
		m.pendingSpaceRunes += tr
		m.pendingSpaceASCII += ta
		return
	}
	if m.pendingSpaceRunes > 0 {
		m.runes += m.pendingSpaceRunes
		m.ascii += m.pendingSpaceASCII
		m.pendingSpaceRunes = 0
		m.pendingSpaceASCII = 0
	}
	pr, pa := countRunesAndASCII(b[:end])
	m.runes += pr
	m.ascii += pa
	if end < len(b) {
		tr, ta := countRunesAndASCII(b[end:])
		m.pendingSpaceRunes = tr
		m.pendingSpaceASCII = ta
	}
}

func (m *TrimmedTextTokenMeter) AddString(s string) {
	if m == nil || s == "" {
		return
	}
	m.AddBytes(unsafeBytesView(s))
}

// AddJSONStringFrom scans a JSON string starting at b[quotePos] == '"' in ONE
// single SWAR pass (zero re-scan on pure ASCII, zero allocation). When m is nil
// it still returns (endPosPastQuote, decodedUTF8Bytes, ok).
func (m *TrimmedTextTokenMeter) AddJSONStringFrom(b []byte, quotePos int) (int, int, bool) {
	if m == nil {
		return (*TextTokenMeter)(nil).AddJSONStringFrom(b, quotePos)
	}
	if quotePos < 0 || quotePos >= len(b) || b[quotePos] != '"' {
		return quotePos, 0, false
	}
	start := quotePos + 1
	i := swarScanPlainASCIIJSONString(b, start)
	if i < len(b) && b[i] == '"' {
		inner := b[start:i]
		if len(inner) > 0 {
			m.addPureASCIIBytes(inner)
		}
		return i + 1, len(inner), true
	}
	end, ok := skipJSONStringFastFrom(b, quotePos, i)
	if !ok {
		return len(b), 0, false
	}
	return end, m.AddJSONStringRaw(b[quotePos:end]), true
}

func (m *TrimmedTextTokenMeter) AddJSONStringRaw(raw []byte) int {
	if len(raw) <= 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return 0
	}
	if m == nil {
		return JSONStringDecodedLen(raw)
	}
	inner := raw[1 : len(raw)-1]
	if bytes.IndexByte(inner, '\\') < 0 {
		m.AddBytes(inner)
		return len(inner)
	}
	decodedBytes := 0
	for i := 0; i < len(inner); {
		rel := bytes.IndexByte(inner[i:], '\\')
		if rel < 0 {
			seg := inner[i:]
			m.AddBytes(seg)
			decodedBytes += len(seg)
			break
		}
		if rel > 0 {
			seg := inner[i : i+rel]
			m.AddBytes(seg)
			decodedBytes += rel
		}
		p := i + rel
		if p+1 >= len(inner) {
			break
		}
		r, ulen, next, _ := decodeJSONEscape(inner, p)
		m.AddRune(r)
		decodedBytes += ulen
		i = next
	}
	return decodedBytes
}

func (m *TrimmedTextTokenMeter) AddAnthropicObservation(obs AnthropicOutputObservation) int {
	if len(obs.RawJSONString) > 0 {
		return m.AddJSONStringRaw(obs.RawJSONString)
	}
	if obs.DecodedText != "" {
		m.AddString(obs.DecodedText)
		return len(obs.DecodedText)
	}
	return 0
}

func (m *TrimmedTextTokenMeter) Tokens() int {
	if m == nil {
		return 0
	}
	return tokensFromRuneCounts(m.runes, m.ascii)
}

// EstimateTokensForJSONString computes trimmed token count of one raw JSON
// string literal (including quotes) with zero heap allocations.
func EstimateTokensForJSONString(raw []byte) int {
	var m TrimmedTextTokenMeter
	m.AddJSONStringRaw(raw)
	return m.Tokens()
}

// ---------------------------------------------------------------------------
// Compact zero-allocation single-pass jsonCursor (native escaped-key support)
// ---------------------------------------------------------------------------

type jsonCursor struct {
	b   []byte
	pos int
	err bool
}

func (c *jsonCursor) skipWS() {
	for c.pos < len(c.b) && isJSONSpaceByte(c.b[c.pos]) {
		c.pos++
	}
}

func (c *jsonCursor) peek() byte {
	if c.pos < len(c.b) {
		return c.b[c.pos]
	}
	return 0
}

// enterObj consumes '{' and leading whitespace. Returns false for empty '{}'
// (leaving c.pos past '}' with c.err==false) or non-object (c.err==true).
func (c *jsonCursor) enterObj() bool {
	c.skipWS()
	if c.pos >= len(c.b) || c.b[c.pos] != '{' {
		c.err = true
		return false
	}
	c.pos++
	c.skipWS()
	if c.pos < len(c.b) && c.b[c.pos] == '}' {
		c.pos++
		return false
	}
	return true
}

// nextKey reads an object key (decoding \u/escaped keys into keyBuf with zero
// heap allocation) plus ':' and advances c.pos to the value start.
func (c *jsonCursor) nextKey(first *bool, keyBuf *[64]byte) ([]byte, bool) {
	if c.err {
		return nil, false
	}
	if !*first {
		c.skipWS()
		if c.pos >= len(c.b) {
			c.err = true
			return nil, false
		}
		switch c.b[c.pos] {
		case '}':
			c.pos++
			return nil, false
		case ',':
			c.pos++
			c.skipWS()
		default:
			c.err = true
			return nil, false
		}
	}
	*first = false
	if c.pos >= len(c.b) || c.b[c.pos] != '"' {
		c.err = true
		return nil, false
	}
	quotePos := c.pos
	ks := quotePos + 1
	i := ks
	n := len(c.b)
	var key []byte
	for {
		if i >= n {
			c.err = true
			return nil, false
		}
		ch := c.b[i]
		if ch == '"' {
			key = c.b[ks:i]
			i++
			break
		}
		if ch == '\\' {
			endPos, dn, truncated, ok := decodeJSONStringInto(keyBuf[:], c.b, quotePos)
			if !ok {
				c.err = true
				return nil, false
			}
			if !truncated {
				key = keyBuf[:dn]
			}
			i = endPos
			break
		}
		if ch < 0x20 {
			c.err = true
			return nil, false
		}
		i++
	}
	for i < n && isJSONSpaceByte(c.b[i]) {
		i++
	}
	if i >= n || c.b[i] != ':' {
		c.err = true
		return nil, false
	}
	i++
	for i < n && isJSONSpaceByte(c.b[i]) {
		i++
	}
	if i >= n {
		c.err = true
		return nil, false
	}
	c.pos = i
	return key, true
}

// enterArr consumes '[' and leading whitespace. Returns false for empty '[]'.
func (c *jsonCursor) enterArr() bool {
	c.skipWS()
	if c.pos >= len(c.b) || c.b[c.pos] != '[' {
		c.err = true
		return false
	}
	c.pos++
	c.skipWS()
	if c.pos < len(c.b) && c.b[c.pos] == ']' {
		c.pos++
		return false
	}
	return true
}

func (c *jsonCursor) nextElem(first *bool) bool {
	if c.err {
		return false
	}
	if !*first {
		c.skipWS()
		if c.pos >= len(c.b) {
			c.err = true
			return false
		}
		switch c.b[c.pos] {
		case ']':
			c.pos++
			return false
		case ',':
			c.pos++
			c.skipWS()
			if c.pos >= len(c.b) || c.b[c.pos] == ']' {
				c.err = true
				return false
			}
		default:
			c.err = true
			return false
		}
	}
	*first = false
	return c.pos < len(c.b)
}

func (c *jsonCursor) skipVal() {
	if c.err {
		return
	}
	end, ok := skipJSONValue(c.b, c.pos)
	if !ok {
		c.err = true
		return
	}
	c.pos = end
}

func (c *jsonCursor) readSpan() (start, end int) {
	start = c.pos
	c.skipVal()
	return start, c.pos
}

// readShortString reads a JSON string value (for short protocol enum values
// like event/block/delta/item types) with zero allocation, decoding escapes
// into valBuf when present. Non-string values are skipped and return ok=false.
func (c *jsonCursor) readShortString(valBuf *[64]byte) (string, bool) {
	if c.peek() != '"' {
		c.skipVal()
		return "", false
	}
	vs, ve := c.readSpan()
	if c.err || ve-vs < 2 {
		return "", false
	}
	inner := c.b[vs+1 : ve-1]
	if bytes.IndexByte(inner, '\\') < 0 {
		return unsafeStringView(inner), true
	}
	_, dn, truncated, ok := decodeJSONStringInto(valBuf[:], c.b, vs)
	if !ok {
		c.err = true
		return "", false
	}
	if truncated {
		return "", false
	}
	return unsafeStringView(valBuf[:dn]), true
}

func (c *jsonCursor) readText(m *TextTokenMeter) int {
	if c.peek() != '"' {
		c.skipVal()
		return 0
	}
	end, dec, ok := m.AddJSONStringFrom(c.b, c.pos)
	if !ok {
		c.err = true
		return 0
	}
	c.pos = end
	return dec
}

func (c *jsonCursor) readTrimmed(m *TrimmedTextTokenMeter) int {
	if c.peek() != '"' {
		c.skipVal()
		return 0
	}
	end, dec, ok := m.AddJSONStringFrom(c.b, c.pos)
	if !ok {
		c.err = true
		return 0
	}
	c.pos = end
	return dec
}

func (c *jsonCursor) readInt() (int, bool) {
	val, end, ok := parseJSONIntAt(c.b, c.pos)
	if ok {
		c.pos = end
		return val, true
	}
	c.skipVal()
	return 0, false
}

func skipJSONStringFastFrom(b []byte, quotePos, pos int) (int, bool) {
	for pos < len(b) {
		rel := bytes.IndexByte(b[pos:], '"')
		if rel < 0 {
			return len(b), false
		}
		q := pos + rel
		bs := 0
		for k := q - 1; k > quotePos && b[k] == '\\'; k-- {
			bs++
		}
		if bs&1 == 0 {
			return q + 1, true
		}
		pos = q + 1
	}
	return len(b), false
}

func skipJSONStringFast(b []byte, i int) (int, bool) {
	if i >= len(b) || b[i] != '"' {
		return i, false
	}
	pos := swarScanPlainASCIIJSONString(b, i+1)
	if pos < len(b) && b[pos] == '"' {
		return pos + 1, true
	}
	return skipJSONStringFastFrom(b, i, pos)
}

func skipJSONValue(b []byte, i int) (int, bool) {
	if i >= len(b) {
		return i, false
	}
	switch b[i] {
	case '"':
		return skipJSONStringFast(b, i)
	case '{', '[':
		depth := 0
		for i < len(b) {
			switch b[i] {
			case '"':
				var ok bool
				i, ok = skipJSONStringFast(b, i)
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
			}
			i++
		}
		return len(b), false
	case 't':
		if i+4 <= len(b) && string(b[i:i+4]) == "true" {
			return i + 4, true
		}
		return i, false
	case 'f':
		if i+5 <= len(b) && string(b[i:i+5]) == "false" {
			return i + 5, true
		}
		return i, false
	case 'n':
		if i+4 <= len(b) && string(b[i:i+4]) == "null" {
			return i + 4, true
		}
		return i, false
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		i++
		for i < len(b) {
			ch := b[i]
			if (ch >= '0' && ch <= '9') || ch == '.' || ch == 'e' || ch == 'E' || ch == '+' || ch == '-' {
				i++
				continue
			}
			break
		}
		return i, true
	default:
		return i, false
	}
}

func parseJSONIntAt(b []byte, pos int) (val int, endPos int, ok bool) {
	n := len(b)
	if pos >= n {
		return 0, pos, false
	}
	neg := false
	i := pos
	if b[i] == '-' {
		neg = true
		i++
		if i >= n {
			return 0, pos, false
		}
	}
	if b[i] < '0' || b[i] > '9' {
		return 0, pos, false
	}
	for i < n {
		c := b[i]
		if c < '0' || c > '9' {
			break
		}
		val = val*10 + int(c-'0')
		i++
	}
	if neg {
		val = -val
	}
	return val, i, true
}

func parsePositiveJSONNumberSpan(b []byte, start, end int) bool {
	for start < end && isJSONSpaceByte(b[start]) {
		start++
	}
	for end > start && isJSONSpaceByte(b[end-1]) {
		end--
	}
	if start >= end {
		return false
	}
	if b[start] == '"' {
		if end-start < 3 || b[end-1] != '"' {
			return false
		}
		inner := b[start+1 : end-1]
		var escBuf [32]byte
		if bytes.IndexByte(inner, '\\') >= 0 {
			endPos, n, truncated, ok := decodeJSONStringInto(escBuf[:], b, start)
			if !ok || truncated || endPos != end {
				return false
			}
			inner = escBuf[:n]
		}
		lo, hi := 0, len(inner)
		for lo < hi && isASCIISpaceByte(inner[lo]) {
			lo++
		}
		for hi > lo && isASCIISpaceByte(inner[hi-1]) {
			hi--
		}
		if lo >= hi || inner[lo] < '0' || inner[lo] > '9' {
			return false
		}
		hasNonZero := false
		for i := lo; i < hi; i++ {
			c := inner[i]
			if c < '0' || c > '9' {
				return false
			}
			if c > '0' {
				hasNonZero = true
			}
		}
		return hasNonZero
	}
	if b[start] < '0' || b[start] > '9' {
		return false
	}
	hasNonZero, isFloat := false, false
	for i := start; i < end; i++ {
		c := b[i]
		if c >= '0' && c <= '9' {
			if !isFloat && c > '0' {
				hasNonZero = true
			}
			continue
		}
		if c == '.' || c == 'e' || c == 'E' {
			isFloat = true
			break
		}
		return false
	}
	if !isFloat {
		return hasNonZero
	}
	f, err := strconv.ParseFloat(unsafeStringView(b[start:end]), 64)
	return err == nil && !math.IsNaN(f) && f >= 1
}

// ---------------------------------------------------------------------------
// Unified Anthropic SSE Output Extractor
// ---------------------------------------------------------------------------

type AnthropicOutputKind uint8

const (
	AnthropicOutputNone AnthropicOutputKind = iota
	AnthropicOutputText
	AnthropicOutputThinking
	AnthropicOutputTool
	AnthropicOutputEncrypted // redacted_thinking.data
)

// AnthropicOutputObservation is the single-pass zero-allocation result of
// inspecting one Anthropic SSE JSON payload.
type AnthropicOutputObservation struct {
	Kind           AnthropicOutputKind
	RawJSONString  []byte
	DecodedText    string
	SawFinalOutput bool
}

func (o AnthropicOutputObservation) EncryptedTokens() int {
	if o.Kind != AnthropicOutputEncrypted {
		return 0
	}
	if len(o.RawJSONString) > 0 {
		return EstimateEncryptedBlobTokens(JSONStringDecodedLen(o.RawJSONString))
	}
	return EstimateEncryptedBlobTokens(len(o.DecodedText))
}

// AnthropicSSEPayloadHasFinalOutput reports whether an Anthropic SSE data
// payload is a message_delta carrying a numeric positive usage.output_tokens.
func AnthropicSSEPayloadHasFinalOutput(payload []byte) bool {
	if len(payload) == 0 {
		return false
	}
	if !bytes.Contains(payload, anthropicMessageDeltaNeedle) && !bytes.Contains(payload, jsonBackslashUNeedle) {
		return false
	}
	return ObserveAnthropicSSEPayload(payload).SawFinalOutput
}

// ObserveAnthropicSSEPayload parses one Anthropic SSE JSON payload with a
// sound SIMD fast path for canonical content_block_delta frames and a compact
// single-pass jsonCursor parser for all other shapes (including escaped keys).
func ObserveAnthropicSSEPayload(payload []byte) AnthropicOutputObservation {
	if bytes.HasPrefix(payload, needleAnthropicCBDelta) && len(payload) > len(needleAnthropicCBDelta)+4 && payload[len(payload)-1] == '}' && payload[len(payload)-2] == '}' {
		rest := payload[len(needleAnthropicCBDelta):]
		var (
			idx  int
			nLen int
			kind AnthropicOutputKind
		)
		if idx = bytes.Index(rest, needleAnthropicTextD); idx >= 0 {
			nLen, kind = len(needleAnthropicTextD), AnthropicOutputText
		} else if idx = bytes.Index(rest, needleAnthropicThinkD); idx >= 0 {
			nLen, kind = len(needleAnthropicThinkD), AnthropicOutputThinking
		} else if idx = bytes.Index(rest, needleAnthropicToolD); idx >= 0 {
			nLen, kind = len(needleAnthropicToolD), AnthropicOutputTool
		}
		if kind != AnthropicOutputNone && !hasBraceBracketOrBackslash(rest[:idx]) {
			valQuote := len(needleAnthropicCBDelta) + idx + nLen - 1
			if end, ok := skipJSONStringFast(payload, valQuote); ok && end+2 == len(payload) {
				if end-valQuote > 2 {
					return AnthropicOutputObservation{Kind: kind, RawJSONString: payload[valQuote:end]}
				}
				return AnthropicOutputObservation{}
			}
		}
	}

	c := jsonCursor{b: payload}
	if !c.enterObj() {
		return AnthropicOutputObservation{}
	}
	var keyBuf, typeBuf [64]byte
	evType := ""
	var out AnthropicOutputObservation
	defDelta, defBlock, defUsage := -1, -1, -1
	first := true
	for key, ok := c.nextKey(&first, &keyBuf); ok; key, ok = c.nextKey(&first, &keyBuf) {
		switch string(key) {
		case "type":
			s, strOK := c.readShortString(&typeBuf)
			if c.err || !strOK {
				return AnthropicOutputObservation{}
			}
			evType = s
		case "delta":
			if evType == "content_block_delta" && c.peek() == '{' {
				out = parseAnthropicDelta(&c)
			} else {
				if evType == "" && c.peek() == '{' {
					defDelta = c.pos
				}
				c.skipVal()
			}
		case "content_block":
			if evType == "content_block_start" && c.peek() == '{' {
				out = parseAnthropicBlock(&c)
			} else {
				if evType == "" && c.peek() == '{' {
					defBlock = c.pos
				}
				c.skipVal()
			}
		case "usage":
			if evType == "message_delta" && c.peek() == '{' {
				out.SawFinalOutput = parseAnthropicUsagePositive(&c)
			} else {
				if evType == "" && c.peek() == '{' {
					defUsage = c.pos
				}
				c.skipVal()
			}
		default:
			c.skipVal()
		}
	}
	if c.err {
		return AnthropicOutputObservation{}
	}
	if evType == "content_block_delta" && defDelta >= 0 {
		sub := jsonCursor{b: payload, pos: defDelta}
		res := parseAnthropicDelta(&sub)
		if sub.err {
			return AnthropicOutputObservation{}
		}
		return res
	}
	if evType == "content_block_start" && defBlock >= 0 {
		sub := jsonCursor{b: payload, pos: defBlock}
		res := parseAnthropicBlock(&sub)
		if sub.err {
			return AnthropicOutputObservation{}
		}
		return res
	}
	if evType == "message_delta" && defUsage >= 0 {
		sub := jsonCursor{b: payload, pos: defUsage}
		saw := parseAnthropicUsagePositive(&sub)
		if sub.err {
			return AnthropicOutputObservation{}
		}
		return AnthropicOutputObservation{SawFinalOutput: saw}
	}
	return out
}

func parseAnthropicDelta(c *jsonCursor) AnthropicOutputObservation {
	if !c.enterObj() {
		return AnthropicOutputObservation{}
	}
	var keyBuf, typeBuf [64]byte
	dt := ""
	var textRaw, thRaw, partRaw, ctRaw []byte
	first := true
	for key, ok := c.nextKey(&first, &keyBuf); ok; key, ok = c.nextKey(&first, &keyBuf) {
		switch string(key) {
		case "type":
			s, strOK := c.readShortString(&typeBuf)
			if strOK {
				dt = s
			}
		case "text":
			vs, ve := c.readSpan()
			if !c.err && ve > vs && c.b[vs] == '"' {
				textRaw = c.b[vs:ve]
			}
		case "thinking":
			vs, ve := c.readSpan()
			if !c.err && ve > vs && c.b[vs] == '"' {
				thRaw = c.b[vs:ve]
			}
		case "partial_json":
			vs, ve := c.readSpan()
			if !c.err && ve > vs && c.b[vs] == '"' {
				partRaw = c.b[vs:ve]
			}
		case "content":
			vs, ve := c.readSpan()
			if !c.err && ve > vs && c.b[vs] == '"' {
				ctRaw = c.b[vs:ve]
			}
		default:
			c.skipVal()
		}
	}
	if c.err {
		return AnthropicOutputObservation{}
	}
	switch dt {
	case "text_delta":
		if len(textRaw) > 2 {
			return AnthropicOutputObservation{Kind: AnthropicOutputText, RawJSONString: textRaw}
		}
	case "thinking_delta":
		if len(thRaw) > 2 {
			return AnthropicOutputObservation{Kind: AnthropicOutputThinking, RawJSONString: thRaw}
		}
	case "input_json_delta":
		if len(partRaw) > 2 {
			return AnthropicOutputObservation{Kind: AnthropicOutputTool, RawJSONString: partRaw}
		}
	case "compaction_delta":
		if len(ctRaw) > 2 {
			return AnthropicOutputObservation{Kind: AnthropicOutputText, RawJSONString: ctRaw}
		}
	case "signature_delta":
		return AnthropicOutputObservation{}
	case "":
		if len(textRaw) > 2 {
			return AnthropicOutputObservation{Kind: AnthropicOutputText, RawJSONString: textRaw}
		}
		if len(thRaw) > 2 {
			return AnthropicOutputObservation{Kind: AnthropicOutputThinking, RawJSONString: thRaw}
		}
		if len(partRaw) > 2 {
			return AnthropicOutputObservation{Kind: AnthropicOutputTool, RawJSONString: partRaw}
		}
	}
	return AnthropicOutputObservation{}
}

func parseAnthropicBlock(c *jsonCursor) AnthropicOutputObservation {
	if !c.enterObj() {
		return AnthropicOutputObservation{}
	}
	var keyBuf, typeBuf [64]byte
	bt := ""
	var textRaw, thRaw, nameRaw, ctRaw, dataRaw []byte
	first := true
	for key, ok := c.nextKey(&first, &keyBuf); ok; key, ok = c.nextKey(&first, &keyBuf) {
		switch string(key) {
		case "type":
			s, strOK := c.readShortString(&typeBuf)
			if strOK {
				bt = s
			}
		case "text":
			vs, ve := c.readSpan()
			if !c.err && ve > vs && c.b[vs] == '"' {
				textRaw = c.b[vs:ve]
			}
		case "thinking":
			vs, ve := c.readSpan()
			if !c.err && ve > vs && c.b[vs] == '"' {
				thRaw = c.b[vs:ve]
			}
		case "name":
			vs, ve := c.readSpan()
			if !c.err && ve > vs && c.b[vs] == '"' {
				nameRaw = c.b[vs:ve]
			}
		case "content":
			vs, ve := c.readSpan()
			if !c.err && ve > vs && c.b[vs] == '"' {
				ctRaw = c.b[vs:ve]
			}
		case "data":
			vs, ve := c.readSpan()
			if !c.err && ve > vs && c.b[vs] == '"' {
				dataRaw = c.b[vs:ve]
			}
		default:
			c.skipVal()
		}
	}
	if c.err {
		return AnthropicOutputObservation{}
	}
	switch bt {
	case "text":
		if len(textRaw) > 2 {
			return AnthropicOutputObservation{Kind: AnthropicOutputText, RawJSONString: textRaw}
		}
	case "thinking":
		if len(thRaw) > 2 {
			return AnthropicOutputObservation{Kind: AnthropicOutputThinking, RawJSONString: thRaw}
		}
	case "tool_use", "server_tool_use", "mcp_tool_use":
		if len(nameRaw) > 2 {
			return AnthropicOutputObservation{Kind: AnthropicOutputTool, RawJSONString: nameRaw}
		}
	case "compaction":
		if len(ctRaw) > 2 {
			return AnthropicOutputObservation{Kind: AnthropicOutputText, RawJSONString: ctRaw}
		}
	case "redacted_thinking":
		if len(dataRaw) > 2 {
			return AnthropicOutputObservation{Kind: AnthropicOutputEncrypted, RawJSONString: dataRaw}
		}
	}
	return AnthropicOutputObservation{}
}

func parseAnthropicUsagePositive(c *jsonCursor) bool {
	if !c.enterObj() {
		return false
	}
	var keyBuf [64]byte
	positive, first := false, true
	for key, ok := c.nextKey(&first, &keyBuf); ok; key, ok = c.nextKey(&first, &keyBuf) {
		vs, ve := c.readSpan()
		if string(key) == "output_tokens" {
			positive = parsePositiveJSONNumberSpan(c.b, vs, ve)
		}
	}
	return !c.err && positive
}

// ---------------------------------------------------------------------------
// ChatCompletionsOutputMeter (single-pass SIMD+SWAR replacement for compatChatTally)
// ---------------------------------------------------------------------------

// ChatCompletionsOutputMeter accumulates Chat Completions streaming output
// (content, refusal, reasoning_content/reasoning, tool_calls/function_call)
// in O(1) memory with zero heap allocations.
type ChatCompletionsOutputMeter struct {
	Text      TrimmedTextTokenMeter
	Refusal   TrimmedTextTokenMeter
	Reasoning TrimmedTextTokenMeter
	Tools     TrimmedTextTokenMeter
}

func (m *ChatCompletionsOutputMeter) Reset() {
	if m != nil {
		*m = ChatCompletionsOutputMeter{}
	}
}

// ObservePayloadBytes scans one raw Chat Completions SSE data payload and
// returns the decoded output bytes added.
func (m *ChatCompletionsOutputMeter) ObservePayloadBytes(data []byte) int {
	if m == nil || len(data) == 0 {
		return 0
	}
	if dec, handled := tryFastChatSingleContentDelta(data, &m.Text, false); handled {
		return dec
	}
	if !bytes.Contains(data, jsonDeltaKeyNeedle) && !bytes.Contains(data, jsonBackslashUNeedle) {
		return 0
	}
	c := jsonCursor{b: data}
	if !c.enterObj() {
		return 0
	}
	saved := *m
	var keyBuf [64]byte
	added, first := 0, true
	for key, ok := c.nextKey(&first, &keyBuf); ok; key, ok = c.nextKey(&first, &keyBuf) {
		if string(key) == "choices" && c.peek() == '[' {
			added += observeChatChoices(&c, &m.Text, &m.Refusal, &m.Reasoning, &m.Tools)
		} else {
			c.skipVal()
		}
	}
	if c.err {
		*m = saved
		return 0
	}
	return added
}

func tryFastChatSingleContentDelta(data []byte, target *TrimmedTextTokenMeter, rejectTopLevelType bool) (int, bool) {
	if len(data) < 32 || data[0] != '{' || data[len(data)-1] != '}' {
		return 0, false
	}
	idx := bytes.Index(data, needleChatDeltaContent)
	if idx < 0 {
		return 0, false
	}
	choicesIdx := bytes.Index(data[:idx], needleChatChoicesArr)
	if choicesIdx < 1 || (data[choicesIdx-1] != ',' && data[choicesIdx-1] != '{') {
		return 0, false
	}
	// Single-pass SWAR proof: no nested objects/arrays or escapes before
	// "choices":[{ or between "choices":[{ and ,"delta":{"content":".
	head := data[1:choicesIdx]
	if hasBraceBracketOrBackslash(head) || hasBraceBracketOrBackslash(data[choicesIdx+len(needleChatChoicesArr):idx]) {
		return 0, false
	}
	if rejectTopLevelType && bytes.Contains(head, needleTypeKey) {
		return 0, false
	}
	valQuote := idx + len(needleChatDeltaContent) - 1
	var saved TrimmedTextTokenMeter
	if target != nil {
		saved = *target
	}
	end, dec, ok := target.AddJSONStringFrom(data, valQuote)
	if !ok || end >= len(data) || data[end] != '}' {
		if target != nil {
			*target = saved
		}
		return 0, false
	}
	tail := data[end+1:]
	if hasBraceBracketOrBackslash(tail) || (rejectTopLevelType && bytes.Contains(tail, needleTypeKey)) {
		if target != nil {
			*target = saved
		}
		return 0, false
	}
	return dec, true
}

// observeChatChoices walks choices[].delta in ONE pass. All four meters may be
// nil to count decoded output bytes only (reused by ResponsesSSEDataOutputBytesFast).
func observeChatChoices(c *jsonCursor, text, refusal, reasoning, tools *TrimmedTextTokenMeter) int {
	if !c.enterArr() {
		return 0
	}
	var keyBuf [64]byte
	added, first := 0, true
	for c.nextElem(&first) {
		if c.peek() != '{' {
			c.skipVal()
			continue
		}
		if c.enterObj() {
			cf := true
			for key, ok := c.nextKey(&cf, &keyBuf); ok; key, ok = c.nextKey(&cf, &keyBuf) {
				if string(key) == "delta" && c.peek() == '{' {
					added += observeChatDelta(c, text, refusal, reasoning, tools)
				} else {
					c.skipVal()
				}
			}
		}
	}
	return added
}

func observeChatDelta(c *jsonCursor, text, refusal, reasoning, tools *TrimmedTextTokenMeter) int {
	if !c.enterObj() {
		return 0
	}
	var keyBuf, tkeyBuf [64]byte
	added, hasRC, first := 0, false, true
	fbStart, fbEnd := 0, 0
	thinkStart, thinkEnd := 0, 0
	rdStart, rdEnd := 0, 0
	for key, ok := c.nextKey(&first, &keyBuf); ok; key, ok = c.nextKey(&first, &keyBuf) {
		switch string(key) {
		case "content":
			added += c.readTrimmed(text)
		case "refusal":
			added += c.readTrimmed(refusal)
		case "reasoning_content":
			if c.peek() == '"' {
				added += c.readTrimmed(reasoning)
				hasRC = true
			} else {
				c.skipVal()
			}
		case "reasoning":
			vs, ve := c.readSpan()
			if !hasRC && vs < ve && c.b[vs] == '"' {
				fbStart, fbEnd = vs, ve
			}
		case "thinking":
			vs, ve := c.readSpan()
			if !hasRC && vs < ve && c.b[vs] == '"' {
				thinkStart, thinkEnd = vs, ve
			}
		case "reasoning_details":
			vs, ve := c.readSpan()
			if !hasRC && vs < ve && (c.b[vs] == '"' || c.b[vs] == '[') {
				rdStart, rdEnd = vs, ve
			}
		case "tool_calls":
			if c.peek() == '[' && c.enterArr() {
				tf := true
				for c.nextElem(&tf) {
					if c.peek() == '{' && c.enterObj() {
						ff := true
						for tkey, tok := c.nextKey(&ff, &tkeyBuf); tok; tkey, tok = c.nextKey(&ff, &tkeyBuf) {
							if string(tkey) == "function" && c.peek() == '{' {
								added += observeChatFuncObj(c, tools)
							} else {
								c.skipVal()
							}
						}
					} else {
						c.skipVal()
					}
				}
			} else {
				c.skipVal()
			}
		case "function_call":
			if c.peek() == '{' {
				added += observeChatFuncObj(c, tools)
			} else {
				c.skipVal()
			}
		default:
			c.skipVal()
		}
	}
	if !c.err && !hasRC {
		switch {
		case fbEnd > fbStart:
			added += reasoning.AddJSONStringRaw(c.b[fbStart:fbEnd])
		case thinkEnd > thinkStart:
			added += reasoning.AddJSONStringRaw(c.b[thinkStart:thinkEnd])
		case rdEnd > rdStart:
			added += observeReasoningDetailsSpan(c.b[rdStart:rdEnd], reasoning)
		}
	}
	return added
}

func observeReasoningDetailsSpan(raw []byte, reasoning *TrimmedTextTokenMeter) int {
	if len(raw) == 0 {
		return 0
	}
	if raw[0] == '"' {
		sub := jsonCursor{b: raw}
		return sub.readTrimmed(reasoning)
	}
	if raw[0] != '[' {
		return 0
	}
	sub := jsonCursor{b: raw}
	if !sub.enterArr() {
		return 0
	}
	var keyBuf [64]byte
	added, first := 0, true
	for sub.nextElem(&first) {
		switch sub.peek() {
		case '"':
			added += sub.readTrimmed(reasoning)
		case '{':
			if sub.enterObj() {
				of := true
				for k, ok := sub.nextKey(&of, &keyBuf); ok; k, ok = sub.nextKey(&of, &keyBuf) {
					switch string(k) {
					case "text", "thinking", "summary":
						added += sub.readTrimmed(reasoning)
					default:
						sub.skipVal()
					}
				}
			}
		default:
			sub.skipVal()
		}
	}
	return added
}

func observeChatFuncObj(c *jsonCursor, tools *TrimmedTextTokenMeter) int {
	if !c.enterObj() {
		return 0
	}
	var keyBuf [64]byte
	added, first := 0, true
	for key, ok := c.nextKey(&first, &keyBuf); ok; key, ok = c.nextKey(&first, &keyBuf) {
		k := string(key)
		if k == "name" || k == "arguments" {
			added += c.readTrimmed(tools)
		} else {
			c.skipVal()
		}
	}
	return added
}

func (m *ChatCompletionsOutputMeter) ObserveChunk(chunk *ChatCompletionsChunk) {
	if m == nil || chunk == nil {
		return
	}
	for _, choice := range chunk.Choices {
		delta := choice.Delta
		if delta.Content != nil {
			m.Text.AddString(*delta.Content)
		}
		if delta.Refusal != nil {
			m.Refusal.AddString(*delta.Refusal)
		}
		switch {
		case delta.ReasoningContent != nil:
			m.Reasoning.AddString(*delta.ReasoningContent)
		case delta.Reasoning != nil:
			m.Reasoning.AddString(*delta.Reasoning)
		}
		for _, call := range delta.ToolCalls {
			m.Tools.AddString(call.Function.Name)
			m.Tools.AddString(call.Function.Arguments)
		}
	}
}

func (m *ChatCompletionsOutputMeter) Tokens() int {
	if m == nil {
		return 0
	}
	return m.Text.Tokens() + m.Refusal.Tokens() + m.Reasoning.Tokens() + m.Tools.Tokens()
}

// ---------------------------------------------------------------------------
// ResponsesOutputMeter (unified SIMD+SWAR+jsonCursor meter for Responses & CC)
// ---------------------------------------------------------------------------

type responsesItemKind uint8

const (
	responsesKindText responsesItemKind = iota + 1
	responsesKindRefusal
	responsesKindReasoning
	responsesKindCompaction
	responsesKindTool
	responsesKindCodeInterp
	responsesKindAction
	responsesKindCount
)

type responsesNameChannel uint8

const (
	responsesNameAdded responsesNameChannel = iota
	responsesNameLeafDone
	responsesNameItemDone
)

type responsesItemSlot struct {
	outputIndex     int
	kind            responsesItemKind
	isOverflow      bool
	delta           TrimmedTextTokenMeter
	nameTokens      int
	added           TextTokenMeter
	leafDone        TextTokenMeter
	partDone        TextTokenMeter
	itemAddedTokens int
	itemDoneTokens  int
	encAddedTokens  int
	encDoneTokens   int
}

func (s *responsesItemSlot) tokens() int {
	return s.nameTokens + max(
		s.delta.Tokens(),
		s.added.Tokens(),
		s.leafDone.Tokens(),
		s.partDone.Tokens(),
		s.itemAddedTokens,
		s.itemDoneTokens,
		s.encAddedTokens,
		s.encDoneTokens,
	)
}

func (s *responsesItemSlot) observeLeafDoneSingle(tm TrimmedTextTokenMeter) {
	if !tm.HasContent() {
		return
	}
	if s.isOverflow {
		s.leafDone.addTrimmed(tm)
		return
	}
	if tm.Tokens() > s.leafDone.Tokens() {
		s.leafDone = TextTokenMeter{runes: tm.runes, ascii: tm.ascii}
	}
}

func (s *responsesItemSlot) observeItemTokens(tokens int, isDone bool) {
	if tokens <= 0 {
		return
	}
	if s.isOverflow {
		if isDone {
			s.itemDoneTokens += tokens
		} else {
			s.itemAddedTokens += tokens
		}
		return
	}
	if isDone {
		if tokens > s.itemDoneTokens {
			s.itemDoneTokens = tokens
		}
	} else if tokens > s.itemAddedTokens {
		s.itemAddedTokens = tokens
	}
}

func (s *responsesItemSlot) observeEncTokens(tokens int, isDone bool) {
	if tokens <= 0 {
		return
	}
	if s.isOverflow {
		if isDone {
			s.encDoneTokens += tokens
		} else {
			s.encAddedTokens += tokens
		}
		return
	}
	if isDone {
		if tokens > s.encDoneTokens {
			s.encDoneTokens = tokens
		}
	} else if tokens > s.encAddedTokens {
		s.encAddedTokens = tokens
	}
}

func (s *responsesItemSlot) observeReasoningTokens(visToks, encToks int, isDone bool) {
	if s.isOverflow {
		// Reconcile visible vs encrypted per reasoning item before summing across
		// distinct overflow items so one item's encrypted blob never masks another's text.
		s.observeItemTokens(max(visToks, encToks), isDone)
		return
	}
	s.observeItemTokens(visToks, isDone)
	s.observeEncTokens(encToks, isDone)
}

type responsesOverflowBucket struct {
	slot         responsesItemSlot
	nameAdded    int
	nameLeafDone int
	nameItemDone int
}

func (b *responsesOverflowBucket) tokens() int {
	return max(b.nameAdded, b.nameLeafDone, b.nameItemDone) + b.slot.tokens()
}

// ResponsesOutputMeter tracks billable output tokens across all OpenAI Responses
// streaming events (text, refusal, reasoning summary/text/encrypted_content,
// message/compaction/tool/code_interpreter/shell/apply_patch/web_search items)
// as well as Chat Completions streaming chunks proxied through passthrough paths.
// Observations are reconciled per (output_index, item_kind) so channels describing
// the same item (delta/added/leaf-done/part-done/item-done/encrypted) never
// double-count while distinct items always sum accurately, in O(1) stack memory
// (0 allocations for <=8 output items per turn).
type ResponsesOutputMeter struct {
	chat            ChatCompletionsOutputMeter
	inlineItems     [8]responsesItemSlot
	inlineCount     int
	overflowItems   []responsesItemSlot
	overflowBuckets *[responsesKindCount]responsesOverflowBucket
}

func (m *ResponsesOutputMeter) Reset() {
	if m != nil {
		overflow := m.overflowItems[:0]
		*m = ResponsesOutputMeter{overflowItems: overflow}
	}
}

const maxResponsesOverflowItems = 64

func (m *ResponsesOutputMeter) overflowBucket(kind responsesItemKind) *responsesOverflowBucket {
	if m.overflowBuckets == nil {
		m.overflowBuckets = new([responsesKindCount]responsesOverflowBucket)
		for i := range m.overflowBuckets {
			m.overflowBuckets[i].slot.kind = responsesItemKind(i)
			m.overflowBuckets[i].slot.isOverflow = true
		}
	}
	if int(kind) < 0 || int(kind) >= len(m.overflowBuckets) {
		return &m.overflowBuckets[0]
	}
	return &m.overflowBuckets[kind]
}

func (m *ResponsesOutputMeter) observeSlotName(slot *responsesItemSlot, ch responsesNameChannel, tokens int) {
	if tokens <= 0 {
		return
	}
	if !slot.isOverflow {
		if tokens > slot.nameTokens {
			slot.nameTokens = tokens
		}
		return
	}
	b := m.overflowBucket(slot.kind)
	switch ch {
	case responsesNameAdded:
		b.nameAdded += tokens
	case responsesNameLeafDone:
		b.nameLeafDone += tokens
	case responsesNameItemDone:
		b.nameItemDone += tokens
	}
}

func (m *ResponsesOutputMeter) itemSlot(outputIndex int, kind responsesItemKind) *responsesItemSlot {
	for i := 0; i < m.inlineCount; i++ {
		if m.inlineItems[i].outputIndex == outputIndex && m.inlineItems[i].kind == kind {
			return &m.inlineItems[i]
		}
	}
	for i := range m.overflowItems {
		if m.overflowItems[i].outputIndex == outputIndex && m.overflowItems[i].kind == kind {
			return &m.overflowItems[i]
		}
	}
	if m.inlineCount < len(m.inlineItems) {
		idx := m.inlineCount
		m.inlineCount++
		m.inlineItems[idx] = responsesItemSlot{outputIndex: outputIndex, kind: kind}
		return &m.inlineItems[idx]
	}
	if len(m.overflowItems) < maxResponsesOverflowItems {
		m.overflowItems = append(m.overflowItems, responsesItemSlot{outputIndex: outputIndex, kind: kind})
		return &m.overflowItems[len(m.overflowItems)-1]
	}
	return &m.overflowBucket(kind).slot
}

func hasCanonicalJSONTypePrefix(data []byte, eventType string) bool {
	n := len(needleTypePrefix) + len(eventType)
	return len(data) > n &&
		bytes.HasPrefix(data, needleTypePrefix) &&
		bytes.HasPrefix(data[len(needleTypePrefix):], unsafeBytesView(eventType)) &&
		data[n] == '"'
}

// tryFastTopLevelDeltaStr extracts the top-level `"delta":"..."` string on a
// known Responses delta event in ~25ns via SIMD Index + one SWAR pass.
// Guarantees matching `"type"`, depth-1 uniqueness, accurate `output_index`,
// and no escaped/duplicate keys; falls through to jsonCursor otherwise.
func tryFastTopLevelDeltaStr(data []byte, wantType string, m *ResponsesOutputMeter, kind responsesItemKind) (int, bool) {
	if len(data) < len(needleTypePrefix)+len(wantType)+len(needleRespDeltaStr)+3 || data[0] != '{' || data[len(data)-1] != '}' {
		return 0, false
	}
	if wantType != "" && !hasCanonicalJSONTypePrefix(data, wantType) {
		return 0, false
	}
	idx := bytes.Index(data, needleRespDeltaStr)
	if idx < 0 {
		return 0, false
	}
	head := data[1:idx]
	if hasBraceBracketOrBackslash(head) {
		return 0, false
	}
	outputIndex := 0
	if m != nil {
		if oi := bytes.Index(head, needleOutputIndex); oi >= 0 {
			if oi > 0 && head[oi-1] != ',' {
				return 0, false
			}
			colonPos := oi + len(needleOutputIndex)
			if colonPos >= len(head) || head[colonPos] != ':' {
				return 0, false
			}
			valStart := colonPos + 1
			v, endPos, ok := parseJSONIntAt(head, valStart)
			if !ok || (endPos < len(head) && head[endPos] != ',') || bytes.Contains(head[endPos:], needleOutputIndex) {
				return 0, false
			}
			outputIndex = v
		}
	}
	valQuote := idx + len(needleRespDeltaStr) - 1
	var target *TrimmedTextTokenMeter
	var saved TrimmedTextTokenMeter
	if m != nil {
		target = &m.itemSlot(outputIndex, kind).delta
		saved = *target
	}
	end, dec, ok := target.AddJSONStringFrom(data, valQuote)
	if !ok || end >= len(data) {
		if target != nil {
			*target = saved
		}
		return 0, false
	}
	if data[end] == '}' && end == len(data)-1 {
		return dec, true
	}
	if data[end] == ',' {
		tail := data[end+1:]
		if !bytes.Contains(tail, jsonDeltaKeyNeedle) &&
			!bytes.Contains(tail, jsonBackslashUNeedle) &&
			(wantType == "" || !bytes.Contains(tail, needleTypeKey)) &&
			(m == nil || !bytes.Contains(tail, needleOutputIndex)) {
			return dec, true
		}
	}
	if target != nil {
		*target = saved
	}
	return 0, false
}

// ObserveEvent parses one raw SSE data payload (OpenAI Responses OR Chat
// Completions) with zero heap allocations and updates the meter.
func (m *ResponsesOutputMeter) ObserveEvent(eventType string, data []byte) {
	if m == nil || len(data) == 0 {
		return
	}
	if eventType != "" {
		switch eventType {
		case "response.created",
			"response.in_progress",
			"response.completed",
			"response.done",
			"response.failed",
			"response.incomplete",
			"response.queued",
			"response.output_text.annotation.added",
			"response.image_generation_call.in_progress",
			"response.image_generation_call.generating",
			"response.image_generation_call.partial_image",
			"response.image_generation_call.completed",
			"keepalive",
			"error":
			if hasCanonicalJSONTypePrefix(data, eventType) {
				return
			}
		case "response.output_text.delta":
			if _, ok := tryFastTopLevelDeltaStr(data, eventType, m, responsesKindText); ok {
				return
			}
		case "response.refusal.delta":
			if _, ok := tryFastTopLevelDeltaStr(data, eventType, m, responsesKindRefusal); ok {
				return
			}
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			if _, ok := tryFastTopLevelDeltaStr(data, eventType, m, responsesKindReasoning); ok {
				return
			}
		case "response.code_interpreter_call_code.delta":
			if _, ok := tryFastTopLevelDeltaStr(data, eventType, m, responsesKindCodeInterp); ok {
				return
			}
		}
	} else if _, ok := tryFastChatSingleContentDelta(data, &m.chat.Text, true); ok {
		return
	}

	c := jsonCursor{b: data}
	if !c.enterObj() {
		return
	}
	var keyBuf, typeBuf [64]byte
	et := ""
	if strings.HasPrefix(eventType, "response.") {
		et = eventType
	}
	var (
		deltaStart, deltaEnd     int
		textStart, textEnd       int
		refusalStart, refusalEnd int
		nameStart, nameEnd       int
		argsStart, argsEnd       int
		inputStart, inputEnd     int
		codeStart, codeEnd       int
		partPos, itemPos         = -1, -1
		choicesPos               = -1
		outputIndex              int
	)
	first := true
	for key, ok := c.nextKey(&first, &keyBuf); ok; key, ok = c.nextKey(&first, &keyBuf) {
		switch string(key) {
		case "type":
			if s, strOK := c.readShortString(&typeBuf); strOK {
				et = s
			}
		case "delta":
			deltaStart, deltaEnd = c.readSpan()
		case "text":
			textStart, textEnd = c.readSpan()
		case "refusal":
			refusalStart, refusalEnd = c.readSpan()
		case "name":
			nameStart, nameEnd = c.readSpan()
		case "arguments":
			argsStart, argsEnd = c.readSpan()
		case "input":
			inputStart, inputEnd = c.readSpan()
		case "code":
			codeStart, codeEnd = c.readSpan()
		case "output_index":
			if idx, parsed := c.readInt(); parsed {
				outputIndex = idx
			}
		case "part":
			if c.peek() == '{' {
				partPos = c.pos
			}
			c.skipVal()
		case "item":
			if c.peek() == '{' {
				itemPos = c.pos
			}
			c.skipVal()
		case "choices":
			if c.peek() == '[' {
				choicesPos = c.pos
			}
			c.skipVal()
		default:
			c.skipVal()
		}
	}
	if c.err {
		return
	}
	if et == "" {
		et = strings.TrimSpace(eventType)
	}

	switch et {
	case "response.output_text.delta":
		if deltaEnd > deltaStart && data[deltaStart] == '"' {
			m.itemSlot(outputIndex, responsesKindText).delta.AddJSONStringRaw(data[deltaStart:deltaEnd])
		}
	case "response.output_text.done":
		if textEnd > textStart && data[textStart] == '"' {
			var tm TrimmedTextTokenMeter
			tm.AddJSONStringRaw(data[textStart:textEnd])
			if tm.HasContent() {
				m.itemSlot(outputIndex, responsesKindText).leafDone.addTrimmed(tm)
			}
		}
	case "response.refusal.delta":
		if deltaEnd > deltaStart && data[deltaStart] == '"' {
			m.itemSlot(outputIndex, responsesKindRefusal).delta.AddJSONStringRaw(data[deltaStart:deltaEnd])
		}
	case "response.refusal.done":
		if refusalEnd > refusalStart && data[refusalStart] == '"' {
			var tm TrimmedTextTokenMeter
			tm.AddJSONStringRaw(data[refusalStart:refusalEnd])
			if tm.HasContent() {
				m.itemSlot(outputIndex, responsesKindRefusal).leafDone.addTrimmed(tm)
			}
		}
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		if deltaEnd > deltaStart && data[deltaStart] == '"' {
			m.itemSlot(outputIndex, responsesKindReasoning).delta.AddJSONStringRaw(data[deltaStart:deltaEnd])
		}
	case "response.reasoning_summary_text.done", "response.reasoning_text.done":
		if textEnd > textStart && data[textStart] == '"' {
			var tm TrimmedTextTokenMeter
			tm.AddJSONStringRaw(data[textStart:textEnd])
			if tm.HasContent() {
				m.itemSlot(outputIndex, responsesKindReasoning).leafDone.addTrimmed(tm)
			}
		}
	case "response.content_part.added":
		if partPos >= 0 {
			var tm, rm TrimmedTextTokenMeter
			if m.observeContentPart(data, partPos, &tm, &rm) {
				if tm.HasContent() {
					m.itemSlot(outputIndex, responsesKindText).added.addTrimmed(tm)
				}
				if rm.HasContent() {
					m.itemSlot(outputIndex, responsesKindRefusal).added.addTrimmed(rm)
				}
			}
		}
	case "response.content_part.done":
		if partPos >= 0 {
			var tm, rm TrimmedTextTokenMeter
			if m.observeContentPart(data, partPos, &tm, &rm) {
				if tm.HasContent() {
					m.itemSlot(outputIndex, responsesKindText).partDone.addTrimmed(tm)
				}
				if rm.HasContent() {
					m.itemSlot(outputIndex, responsesKindRefusal).partDone.addTrimmed(rm)
				}
			}
		}
	case "response.reasoning_summary_part.added":
		if partPos >= 0 {
			var rm TrimmedTextTokenMeter
			if m.observeReasoningPart(data, partPos, &rm) {
				if rm.HasContent() {
					m.itemSlot(outputIndex, responsesKindReasoning).added.addTrimmed(rm)
				}
			}
		}
	case "response.reasoning_summary_part.done":
		if partPos >= 0 {
			var rm TrimmedTextTokenMeter
			if m.observeReasoningPart(data, partPos, &rm) {
				if rm.HasContent() {
					m.itemSlot(outputIndex, responsesKindReasoning).partDone.addTrimmed(rm)
				}
			}
		}
	case "response.function_call_arguments.delta", "response.custom_tool_call_input.delta", "response.mcp_call_arguments.delta":
		if deltaEnd > deltaStart && data[deltaStart] == '"' {
			m.itemSlot(outputIndex, responsesKindTool).delta.AddJSONStringRaw(data[deltaStart:deltaEnd])
		}
	case "response.function_call_arguments.done", "response.mcp_call_arguments.done":
		slot := m.itemSlot(outputIndex, responsesKindTool)
		if nameEnd > nameStart && data[nameStart] == '"' {
			m.observeSlotName(slot, responsesNameLeafDone, EstimateTokensForJSONString(data[nameStart:nameEnd]))
		}
		if argsEnd > argsStart && data[argsStart] == '"' {
			var tm TrimmedTextTokenMeter
			tm.AddJSONStringRaw(data[argsStart:argsEnd])
			slot.observeLeafDoneSingle(tm)
		}
	case "response.custom_tool_call_input.done":
		if inputEnd > inputStart && data[inputStart] == '"' {
			slot := m.itemSlot(outputIndex, responsesKindTool)
			var tm TrimmedTextTokenMeter
			tm.AddJSONStringRaw(data[inputStart:inputEnd])
			slot.observeLeafDoneSingle(tm)
		}
	case "response.code_interpreter_call_code.delta":
		if deltaEnd > deltaStart && data[deltaStart] == '"' {
			m.itemSlot(outputIndex, responsesKindCodeInterp).delta.AddJSONStringRaw(data[deltaStart:deltaEnd])
		}
	case "response.code_interpreter_call_code.done":
		if codeEnd > codeStart && data[codeStart] == '"' {
			slot := m.itemSlot(outputIndex, responsesKindCodeInterp)
			var tm TrimmedTextTokenMeter
			tm.AddJSONStringRaw(data[codeStart:codeEnd])
			slot.observeLeafDoneSingle(tm)
		}
	case "response.output_item.added", "response.output_item.done":
		if itemPos >= 0 {
			m.observeOutputItem(data, itemPos, outputIndex, et == "response.output_item.done")
		}
	default:
		if !strings.HasPrefix(et, "response.") && choicesPos >= 0 {
			savedChat := m.chat
			sub := jsonCursor{b: data, pos: choicesPos}
			observeChatChoices(&sub, &m.chat.Text, &m.chat.Refusal, &m.chat.Reasoning, &m.chat.Tools)
			if sub.err {
				m.chat = savedChat
			}
		}
	}
}

func (m *ResponsesOutputMeter) observeContentPart(b []byte, pos int, textMeter, refusalMeter *TrimmedTextTokenMeter) bool {
	c := jsonCursor{b: b, pos: pos}
	if !c.enterObj() {
		return !c.err
	}
	savedT, savedR := *textMeter, *refusalMeter
	var keyBuf [64]byte
	first := true
	for key, ok := c.nextKey(&first, &keyBuf); ok; key, ok = c.nextKey(&first, &keyBuf) {
		switch string(key) {
		case "text":
			c.readTrimmed(textMeter)
		case "refusal":
			c.readTrimmed(refusalMeter)
		default:
			c.skipVal()
		}
	}
	if c.err {
		*textMeter, *refusalMeter = savedT, savedR
		return false
	}
	return true
}

func (m *ResponsesOutputMeter) observeReasoningPart(b []byte, pos int, rMeter *TrimmedTextTokenMeter) bool {
	c := jsonCursor{b: b, pos: pos}
	if !c.enterObj() {
		return !c.err
	}
	saved := *rMeter
	var keyBuf [64]byte
	first := true
	for key, ok := c.nextKey(&first, &keyBuf); ok; key, ok = c.nextKey(&first, &keyBuf) {
		if string(key) == "text" {
			c.readTrimmed(rMeter)
		} else {
			c.skipVal()
		}
	}
	if c.err {
		*rMeter = saved
		return false
	}
	return true
}

func (m *ResponsesOutputMeter) observeOutputItem(b []byte, pos, outputIndex int, isDone bool) bool {
	c := jsonCursor{b: b, pos: pos}
	if !c.enterObj() {
		return !c.err
	}
	var keyBuf, typeBuf [64]byte
	itemType := ""
	var (
		nameS, nameE   int
		argsS, argsE   int
		inputS, inputE int
		codeS, codeE   int
		encS, encE     int
		contentPos     = -1
		summaryPos     = -1
		actionPos      = -1
		opPos          = -1
	)
	first := true
	for key, ok := c.nextKey(&first, &keyBuf); ok; key, ok = c.nextKey(&first, &keyBuf) {
		switch string(key) {
		case "type":
			if s, strOK := c.readShortString(&typeBuf); strOK {
				itemType = s
			}
		case "name":
			nameS, nameE = c.readSpan()
		case "arguments":
			argsS, argsE = c.readSpan()
		case "input":
			inputS, inputE = c.readSpan()
		case "code":
			codeS, codeE = c.readSpan()
		case "encrypted_content":
			encS, encE = c.readSpan()
		case "content":
			if c.peek() == '[' {
				contentPos = c.pos
			}
			c.skipVal()
		case "summary":
			if c.peek() == '[' {
				summaryPos = c.pos
			}
			c.skipVal()
		case "action":
			if c.peek() == '{' {
				actionPos = c.pos
			}
			c.skipVal()
		case "operation":
			if c.peek() == '{' {
				opPos = c.pos
			}
			c.skipVal()
		default:
			c.skipVal()
		}
	}
	if c.err || itemType == "" {
		return !c.err
	}

	nameCh := responsesNameAdded
	if isDone {
		nameCh = responsesNameItemDone
	}
	switch itemType {
	case "function_call", "mcp_call":
		slot := m.itemSlot(outputIndex, responsesKindTool)
		if nameE > nameS && b[nameS] == '"' {
			m.observeSlotName(slot, nameCh, EstimateTokensForJSONString(b[nameS:nameE]))
		}
		if argsE > argsS && b[argsS] == '"' {
			slot.observeItemTokens(EstimateTokensForJSONString(b[argsS:argsE]), isDone)
		}
	case "custom_tool_call":
		slot := m.itemSlot(outputIndex, responsesKindTool)
		if nameE > nameS && b[nameS] == '"' {
			m.observeSlotName(slot, nameCh, EstimateTokensForJSONString(b[nameS:nameE]))
		}
		if inputE > inputS && b[inputS] == '"' {
			slot.observeItemTokens(EstimateTokensForJSONString(b[inputS:inputE]), isDone)
		}
	case "reasoning":
		var localR TrimmedTextTokenMeter
		for _, arrPos := range [2]int{summaryPos, contentPos} {
			if arrPos >= 0 {
				sub := jsonCursor{b: b, pos: arrPos}
				if sub.enterArr() {
					ef := true
					for sub.nextElem(&ef) {
						if sub.peek() == '{' {
							if !m.observeReasoningPart(b, sub.pos, &localR) {
								return false
							}
						}
						sub.skipVal()
					}
				}
				if sub.err {
					return false
				}
			}
		}
		visToks := localR.Tokens()
		encToks := 0
		if encE > encS && b[encS] == '"' {
			encToks = EstimateEncryptedBlobTokens(JSONStringDecodedLen(b[encS:encE]))
		}
		if visToks > 0 || encToks > 0 {
			slot := m.itemSlot(outputIndex, responsesKindReasoning)
			slot.observeReasoningTokens(visToks, encToks, isDone)
		}
	case "message":
		var localT, localRef TrimmedTextTokenMeter
		if contentPos >= 0 {
			sub := jsonCursor{b: b, pos: contentPos}
			if sub.enterArr() {
				ef := true
				for sub.nextElem(&ef) {
					if sub.peek() == '{' {
						if !m.observeContentPart(b, sub.pos, &localT, &localRef) {
							return false
						}
					}
					sub.skipVal()
				}
			}
			if sub.err {
				return false
			}
		}
		if t := localT.Tokens(); t > 0 {
			slot := m.itemSlot(outputIndex, responsesKindText)
			slot.observeItemTokens(t, isDone)
		}
		if r := localRef.Tokens(); r > 0 {
			slot := m.itemSlot(outputIndex, responsesKindRefusal)
			slot.observeItemTokens(r, isDone)
		}
	case "compaction", "compaction_summary":
		if encE > encS && b[encS] == '"' {
			if toks := EstimateEncryptedBlobTokens(JSONStringDecodedLen(b[encS:encE])); toks > 0 {
				slot := m.itemSlot(outputIndex, responsesKindCompaction)
				slot.observeEncTokens(toks, isDone)
			}
		}
	case "code_interpreter_call":
		if codeE > codeS && b[codeS] == '"' {
			if t := EstimateTokensForJSONString(b[codeS:codeE]); t > 0 {
				slot := m.itemSlot(outputIndex, responsesKindCodeInterp)
				slot.observeItemTokens(t, isDone)
			}
		}
	case "local_shell_call", "shell_call":
		if actionPos >= 0 {
			var localA TrimmedTextTokenMeter
			if !observeStringOrArrayFields(b, actionPos, "command", "", &localA) {
				return false
			}
			if t := localA.Tokens(); t > 0 {
				slot := m.itemSlot(outputIndex, responsesKindAction)
				slot.observeItemTokens(t, isDone)
			}
		}
	case "apply_patch_call":
		if opPos >= 0 {
			var localA TrimmedTextTokenMeter
			if !observeStringOrArrayFields(b, opPos, "diff", "path", &localA) {
				return false
			}
			if t := localA.Tokens(); t > 0 {
				slot := m.itemSlot(outputIndex, responsesKindAction)
				slot.observeItemTokens(t, isDone)
			}
		}
	case "web_search_call":
		if actionPos >= 0 {
			var localA TrimmedTextTokenMeter
			if !observeStringOrArrayFields(b, actionPos, "query", "queries", &localA) {
				return false
			}
			if t := localA.Tokens(); t > 0 {
				slot := m.itemSlot(outputIndex, responsesKindAction)
				slot.observeItemTokens(t, isDone)
			}
		}
	case "image_generation_call":
		return true
	}
	return true
}

func observeStringOrArrayFields(b []byte, objPos int, k1, k2 string, meter *TrimmedTextTokenMeter) bool {
	c := jsonCursor{b: b, pos: objPos}
	if !c.enterObj() {
		return !c.err
	}
	saved := *meter
	var keyBuf [64]byte
	first := true
	for key, ok := c.nextKey(&first, &keyBuf); ok; key, ok = c.nextKey(&first, &keyBuf) {
		k := string(key)
		if k == k1 || (k2 != "" && k == k2) {
			if c.peek() == '"' {
				c.readTrimmed(meter)
			} else if c.peek() == '[' && c.enterArr() {
				ef := true
				for c.nextElem(&ef) {
					c.readTrimmed(meter)
				}
			} else {
				c.skipVal()
			}
		} else {
			c.skipVal()
		}
	}
	if c.err {
		*meter = saved
		return false
	}
	return true
}

func (m *ResponsesOutputMeter) Tokens() int {
	if m == nil {
		return 0
	}
	total := m.chat.Tokens()
	for i := 0; i < m.inlineCount; i++ {
		total += m.inlineItems[i].tokens()
	}
	for i := range m.overflowItems {
		total += m.overflowItems[i].tokens()
	}
	if m.overflowBuckets != nil {
		for i := range m.overflowBuckets {
			total += m.overflowBuckets[i].tokens()
		}
	}
	return total
}

func (m *ResponsesOutputMeter) HasOutput() bool {
	return m != nil && m.Tokens() > 0
}

// ---------------------------------------------------------------------------
// ResponsesSSEDataOutputBytesFast (balance-guard delta byte counter)
// ---------------------------------------------------------------------------

// ResponsesSSEDataOutputBytesFast returns the decoded billable output byte delta
// carried by a raw OpenAI Responses or Chat Completions SSE data payload with
// zero heap allocations.
func ResponsesSSEDataOutputBytesFast(eventType string, data []byte) int {
	rawET := strings.TrimSpace(eventType)
	et := ""
	if strings.HasPrefix(rawET, "response.") {
		et = rawET
		switch et {
		case "response.output_text.delta",
			"response.refusal.delta",
			"response.function_call_arguments.delta",
			"response.custom_tool_call_input.delta",
			"response.reasoning_summary_text.delta",
			"response.reasoning_text.delta",
			"response.code_interpreter_call_code.delta",
			"response.mcp_call_arguments.delta":
			if dec, ok := tryFastTopLevelDeltaStr(data, et, nil, 0); ok {
				return dec
			}
		case "response.content_part.added", "response.output_item.added":
		default:
			if hasCanonicalJSONTypePrefix(data, et) {
				return 0
			}
		}
	} else if dec, ok := tryFastChatSingleContentDelta(data, nil, true); ok {
		return dec
	}

	c := jsonCursor{b: data}
	if !c.enterObj() {
		return 0
	}
	var keyBuf, typeBuf [64]byte
	var deltaS, deltaE int
	partPos, itemPos, choicesPos := -1, -1, -1
	first := true
	for key, ok := c.nextKey(&first, &keyBuf); ok; key, ok = c.nextKey(&first, &keyBuf) {
		switch string(key) {
		case "type":
			if s, strOK := c.readShortString(&typeBuf); strOK {
				et = strings.TrimSpace(s)
			}
		case "delta":
			deltaS, deltaE = c.readSpan()
		case "part":
			if c.peek() == '{' {
				partPos = c.pos
			}
			c.skipVal()
		case "item":
			if c.peek() == '{' {
				itemPos = c.pos
			}
			c.skipVal()
		case "choices":
			if c.peek() == '[' {
				choicesPos = c.pos
			}
			c.skipVal()
		default:
			c.skipVal()
		}
	}
	if c.err {
		return 0
	}
	switch et {
	case "response.output_text.delta", "response.refusal.delta",
		"response.function_call_arguments.delta", "response.custom_tool_call_input.delta",
		"response.reasoning_summary_text.delta", "response.reasoning_text.delta",
		"response.code_interpreter_call_code.delta", "response.mcp_call_arguments.delta":
		if deltaE > deltaS && data[deltaS] == '"' {
			return JSONStringDecodedLen(data[deltaS:deltaE])
		}
		return 0
	case "response.content_part.added":
		if partPos < 0 {
			return 0
		}
		sub := jsonCursor{b: data, pos: partPos}
		var pkBuf [64]byte
		total := 0
		if sub.enterObj() {
			pf := true
			for key, ok := sub.nextKey(&pf, &pkBuf); ok; key, ok = sub.nextKey(&pf, &pkBuf) {
				k := string(key)
				if k == "text" || k == "refusal" {
					total += sub.readText(nil)
				} else {
					sub.skipVal()
				}
			}
		}
		if sub.err {
			return 0
		}
		return total
	case "response.output_item.added":
		if itemPos < 0 {
			return 0
		}
		sub := jsonCursor{b: data, pos: itemPos}
		var ikBuf, pkBuf [64]byte
		total := 0
		if sub.enterObj() {
			itf := true
			for key, ok := sub.nextKey(&itf, &ikBuf); ok; key, ok = sub.nextKey(&itf, &ikBuf) {
				switch string(key) {
				case "name", "arguments":
					total += sub.readText(nil)
				case "content", "summary":
					wantRefusal := string(key) == "content"
					if sub.peek() == '[' && sub.enterArr() {
						ef := true
						for sub.nextElem(&ef) {
							if sub.peek() == '{' && sub.enterObj() {
								pf := true
								for pkey, pok := sub.nextKey(&pf, &pkBuf); pok; pkey, pok = sub.nextKey(&pf, &pkBuf) {
									pk := string(pkey)
									if pk == "text" || (wantRefusal && pk == "refusal") {
										total += sub.readText(nil)
									} else {
										sub.skipVal()
									}
								}
							} else {
								sub.skipVal()
							}
						}
					} else {
						sub.skipVal()
					}
				default:
					sub.skipVal()
				}
			}
		}
		if sub.err {
			return 0
		}
		return total
	}
	if strings.HasPrefix(et, "response.") {
		return 0
	}
	if choicesPos >= 0 {
		sub := jsonCursor{b: data, pos: choicesPos}
		total := observeChatChoices(&sub, nil, nil, nil, nil)
		if sub.err {
			return 0
		}
		return total
	}
	return 0
}

// ---------------------------------------------------------------------------
// Unified Gemini Output & FinishReason Extractor
// ---------------------------------------------------------------------------

func isNonEmptyTrimmedJSONString(b []byte, start, end int) bool {
	if end-start <= 2 || b[start] != '"' || b[end-1] != '"' {
		return false
	}
	inner := b[start+1 : end-1]
	for i := 0; i < len(inner); {
		c := inner[i]
		if c == '\\' {
			r, _, next, _ := decodeJSONEscape(inner, i)
			if !unicode.IsSpace(r) {
				return true
			}
			i = next
			continue
		}
		if c < 0x80 {
			if !isASCIISpaceByte(c) {
				return true
			}
			i++
			continue
		}
		r, sz := utf8.DecodeRune(inner[i:])
		if !unicode.IsSpace(r) {
			return true
		}
		i += sz
	}
	return false
}

func isNonDummyThoughtSignature(raw []byte, dummy string) bool {
	if len(raw) <= 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return false
	}
	inner := raw[1 : len(raw)-1]
	if bytes.IndexByte(inner, '\\') < 0 {
		return len(inner) > 0 && string(inner) != dummy
	}
	// Zero-allocation unescape comparison against dummy signature.
	var encBuf [4]byte
	matched := 0
	mismatch := false
	total := 0
	for i := 0; i < len(inner); {
		c := inner[i]
		if c == '\\' {
			r, _, next, _ := decodeJSONEscape(inner, i)
			k := utf8.EncodeRune(encBuf[:], r)
			for j := 0; j < k; j++ {
				if !mismatch {
					if matched < len(dummy) && dummy[matched] == encBuf[j] {
						matched++
					} else {
						mismatch = true
					}
				}
				total++
			}
			i = next
			continue
		}
		if !mismatch {
			if matched < len(dummy) && dummy[matched] == c {
				matched++
			} else {
				mismatch = true
			}
		}
		total++
		i++
	}
	return total > 0 && (mismatch || matched != len(dummy))
}

// ObserveGeminiChunk scans one Gemini JSON chunk (optionally unwrapping a Code
// Assist {"response": {...}} envelope) with a sound SIMD fast path for single
// text-part chunks and a single-pass jsonCursor parser for all other shapes.
func ObserveGeminiChunk(meter *TextTokenMeter, encryptedTokens *int, chunk []byte, unwrapResponse bool, dummyThoughtSignature string) int {
	if meter == nil || len(chunk) == 0 {
		return 0
	}
	if dec, ok := tryFastGeminiSingleTextPart(chunk, meter, unwrapResponse); ok {
		return dec
	}
	c := jsonCursor{b: chunk}
	savedMeter := *meter
	savedEnc := 0
	if encryptedTokens != nil {
		savedEnc = *encryptedTokens
	}
	added := observeGeminiObj(&c, meter, encryptedTokens, unwrapResponse, dummyThoughtSignature)
	if c.err {
		*meter = savedMeter
		if encryptedTokens != nil {
			*encryptedTokens = savedEnc
		}
		return 0
	}
	return added
}

func tryFastGeminiSingleTextPart(chunk []byte, meter *TextTokenMeter, unwrapResponse bool) (int, bool) {
	if len(chunk) < 48 || chunk[0] != '{' || chunk[len(chunk)-1] != '}' {
		return 0, false
	}
	prefixLen := 0
	if unwrapResponse && len(chunk) > 12 && chunk[2] == 'r' {
		if bytes.HasPrefix(chunk, needleGeminiWrapPrefix) {
			prefixLen = len(needleGeminiWrapPrefix)
		} else if bytes.HasPrefix(chunk, needleGeminiWrapRolePrefix) {
			prefixLen = len(needleGeminiWrapRolePrefix)
		}
	}
	if prefixLen == 0 {
		if bytes.HasPrefix(chunk, needleGeminiPlainPrefix) {
			prefixLen = len(needleGeminiPlainPrefix)
		} else if bytes.HasPrefix(chunk, needleGeminiPlainRolePrefix) {
			prefixLen = len(needleGeminiPlainRolePrefix)
		} else {
			return 0, false
		}
	}
	valQuote := prefixLen - 1
	saved := *meter
	end, dec, ok := meter.AddJSONStringFrom(chunk, valQuote)
	if !ok || end+2 > len(chunk) || chunk[end] != '}' || chunk[end+1] != ']' || hasBraceBracketOrBackslash(chunk[end+2:]) {
		*meter = saved
		return 0, false
	}
	return dec, true
}

func observeGeminiObj(c *jsonCursor, meter *TextTokenMeter, encryptedTokens *int, unwrapResponse bool, dummySig string) int {
	if !c.enterObj() {
		return 0
	}
	var keyBuf, ckeyBuf, ctkeyBuf [64]byte
	added, first := 0, true
	for key, ok := c.nextKey(&first, &keyBuf); ok; key, ok = c.nextKey(&first, &keyBuf) {
		switch string(key) {
		case "response":
			if unwrapResponse && c.peek() == '{' {
				added += observeGeminiObj(c, meter, encryptedTokens, false, dummySig)
			} else {
				c.skipVal()
			}
		case "candidates":
			if c.peek() == '[' && c.enterArr() {
				cf := true
				for c.nextElem(&cf) {
					if c.peek() == '{' && c.enterObj() {
						kf := true
						for ckey, cok := c.nextKey(&kf, &ckeyBuf); cok; ckey, cok = c.nextKey(&kf, &ckeyBuf) {
							if string(ckey) == "content" && c.peek() == '{' && c.enterObj() {
								ctf := true
								for ctkey, ctok := c.nextKey(&ctf, &ctkeyBuf); ctok; ctkey, ctok = c.nextKey(&ctf, &ctkeyBuf) {
									if string(ctkey) == "parts" && c.peek() == '[' && c.enterArr() {
										pf := true
										for c.nextElem(&pf) {
											if c.peek() == '{' {
												added += observeGeminiPart(c, meter, encryptedTokens, dummySig)
											} else {
												c.skipVal()
											}
										}
									} else {
										c.skipVal()
									}
								}
							} else {
								c.skipVal()
							}
						}
					} else {
						c.skipVal()
					}
				}
			} else {
				c.skipVal()
			}
		default:
			c.skipVal()
		}
	}
	return added
}

func observeGeminiPart(c *jsonCursor, meter *TextTokenMeter, encryptedTokens *int, dummySig string) int {
	if !c.enterObj() {
		return 0
	}
	var keyBuf, fkeyBuf [64]byte
	added, visible, first := 0, false, true
	sigS, sigE := 0, 0
	for key, ok := c.nextKey(&first, &keyBuf); ok; key, ok = c.nextKey(&first, &keyBuf) {
		switch string(key) {
		case "text", "thought":
			if n := c.readText(meter); n > 0 {
				added += n
				visible = true
			}
		case "functionCall":
			if c.peek() == '{' && c.enterObj() {
				ff := true
				for fkey, fok := c.nextKey(&ff, &fkeyBuf); fok; fkey, fok = c.nextKey(&ff, &fkeyBuf) {
					switch string(fkey) {
					case "name":
						if n := c.readText(meter); n > 0 {
							added += n
							visible = true
						}
					case "args":
						vs, ve := c.readSpan()
						if !c.err && ve > vs {
							meter.AddBytes(c.b[vs:ve])
							added += ve - vs
							visible = true
						}
					default:
						c.skipVal()
					}
				}
			} else {
				c.skipVal()
			}
		case "executableCode":
			if n := readNestedSingleStringField(c, meter, "code"); n > 0 {
				added += n
				visible = true
			}
		case "codeExecutionResult":
			if n := readNestedSingleStringField(c, meter, "output"); n > 0 {
				added += n
				visible = true
			}
		case "thoughtSignature", "thought_signature":
			vs, ve := c.readSpan()
			if vs < ve && c.b[vs] == '"' {
				sigS, sigE = vs, ve
			}
		default:
			c.skipVal()
		}
	}
	if !c.err && !visible && encryptedTokens != nil && sigE > sigS && isNonDummyThoughtSignature(c.b[sigS:sigE], dummySig) {
		if toks := EstimateEncryptedBlobTokens(JSONStringDecodedLen(c.b[sigS:sigE])); toks > 0 {
			*encryptedTokens += toks
			added += toks * 4
		}
	}
	return added
}

func readNestedSingleStringField(c *jsonCursor, meter *TextTokenMeter, wantKey string) int {
	if c.peek() != '{' {
		c.skipVal()
		return 0
	}
	if !c.enterObj() {
		return 0
	}
	var keyBuf [64]byte
	added, first := 0, true
	for key, ok := c.nextKey(&first, &keyBuf); ok; key, ok = c.nextKey(&first, &keyBuf) {
		if string(key) == wantKey {
			added += c.readText(meter)
		} else {
			c.skipVal()
		}
	}
	return added
}

// GeminiChunkHasFinishReason reports whether a raw Gemini JSON chunk (optionally
// wrapped in a Code Assist {"response":...} envelope) carries a non-empty
// finishReason on any candidate, with a SIMD fast-skip when absent.
func GeminiChunkHasFinishReason(chunk []byte, unwrapResponse bool) bool {
	if len(chunk) == 0 {
		return false
	}
	if !bytes.Contains(chunk, geminiFinishReasonNeedle) && !bytes.Contains(chunk, jsonBackslashUNeedle) {
		return false
	}
	c := jsonCursor{b: chunk}
	found := geminiObjHasFinishReason(&c, unwrapResponse)
	return !c.err && found
}

func geminiObjHasFinishReason(c *jsonCursor, unwrapResponse bool) bool {
	if !c.enterObj() {
		return false
	}
	var keyBuf, mkeyBuf [64]byte
	first := true
	for key, ok := c.nextKey(&first, &keyBuf); ok; key, ok = c.nextKey(&first, &keyBuf) {
		switch string(key) {
		case "response":
			if unwrapResponse && c.peek() == '{' {
				if geminiObjHasFinishReason(c, false) {
					return true
				}
			} else {
				c.skipVal()
			}
		case "candidates":
			if c.peek() == '[' && c.enterArr() {
				cf := true
				for c.nextElem(&cf) {
					if c.peek() == '{' && c.enterObj() {
						mf := true
						for mkey, mok := c.nextKey(&mf, &mkeyBuf); mok; mkey, mok = c.nextKey(&mf, &mkeyBuf) {
							vs, ve := c.readSpan()
							if !c.err && string(mkey) == "finishReason" && isNonEmptyTrimmedJSONString(c.b, vs, ve) {
								return true
							}
						}
					} else {
						c.skipVal()
					}
				}
			} else {
				c.skipVal()
			}
		default:
			c.skipVal()
		}
	}
	return false
}
